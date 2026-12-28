package cmd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestRunWebAuthLoginSignInFailuresAreClassified(t *testing.T) {
	signinInit := `{"iteration":1,"salt":"` + base64.StdEncoding.EncodeToString([]byte("salt")) + `","protocol":"s2k","b":"` + base64.StdEncoding.EncodeToString([]byte{2}) + `","c":"challenge"}`
	tests := []struct {
		name          string
		args          []string
		responses     map[string]string
		promptOnly    bool
		persistErr    error
		wantExit      int
		wantStderr    string
		wantJSONHint  string
		wantOutcome   telemetry.OutcomeKind
		wantStatus    int
		wantDiagnosis shared.DiagnosticCode
	}{
		{
			name:          "rejected password",
			responses:     map[string]string{"POST /appleauth/auth/signin/complete": `401 {"serviceErrors":[{"code":"-20101"}]}`},
			wantExit:      ExitAuth,
			wantStderr:    "incorrect Apple Account email or password; Apple rejected the password for this Apple Account: set ASC_WEB_PASSWORD to the correct password and run the command again",
			wantJSONHint:  "Set ASC_WEB_PASSWORD to the correct password",
			wantOutcome:   telemetry.OutcomeAuthError,
			wantStatus:    http.StatusUnauthorized,
			wantDiagnosis: shared.DiagnosticAuthenticationRejected,
		},
		{
			name:          "rejected password in another web command",
			args:          []string{"web", "teams", "list", "--apple-id", "user@example.com"},
			responses:     map[string]string{"POST /appleauth/auth/signin/complete": `401 {"serviceErrors":[{"code":"-20101"}]}`},
			wantExit:      ExitAuth,
			wantStderr:    "set ASC_WEB_PASSWORD to the correct password and run the command again",
			wantJSONHint:  "Set ASC_WEB_PASSWORD to the correct password",
			wantOutcome:   telemetry.OutcomeAuthError,
			wantStatus:    http.StatusUnauthorized,
			wantDiagnosis: shared.DiagnosticAuthenticationRejected,
		},
		{
			name:          "locked account",
			responses:     map[string]string{"POST /appleauth/auth/signin/complete": `403 {"serviceErrors":[{"code":"-20209"}]}`},
			wantExit:      ExitAuth,
			wantStderr:    "Unlock the account at https://iforgot.apple.com",
			wantJSONHint:  "unlock it at https://iforgot.apple.com",
			wantOutcome:   telemetry.OutcomeAuthError,
			wantStatus:    http.StatusForbidden,
			wantDiagnosis: shared.DiagnosticStateNotReady,
		},
		{
			name:          "password check unavailable",
			responses:     map[string]string{"POST /appleauth/auth/signin/complete": "503 "},
			wantExit:      ExitHTTPServiceUnavailable,
			wantStderr:    "Wait several minutes before retrying",
			wantJSONHint:  "Wait several minutes",
			wantOutcome:   telemetry.OutcomeAPIServerError,
			wantStatus:    http.StatusServiceUnavailable,
			wantDiagnosis: shared.DiagnosticRequestFailed,
		},
		{
			name:          "login configuration unavailable",
			responses:     map[string]string{"HEAD /logout": "200 ", "GET /olympus/v1/app/config": "503 "},
			wantExit:      ExitHTTPServiceUnavailable,
			wantStderr:    "failed to fetch auth service key (status 503)\nHint: Apple's sign-in service is unavailable",
			wantJSONHint:  "Wait several minutes",
			wantOutcome:   telemetry.OutcomeAPIServerError,
			wantStatus:    http.StatusServiceUnavailable,
			wantDiagnosis: shared.DiagnosticRequestFailed,
		},
		{
			name:          "hashcash challenge unavailable",
			responses:     map[string]string{"GET /appleauth/auth/signin": "503 "},
			wantExit:      ExitHTTPServiceUnavailable,
			wantStderr:    "failed to fetch hashcash challenge (status 503)\nHint: Apple's sign-in service is unavailable",
			wantJSONHint:  "Wait several minutes",
			wantOutcome:   telemetry.OutcomeAPIServerError,
			wantStatus:    http.StatusServiceUnavailable,
			wantDiagnosis: shared.DiagnosticRequestFailed,
		},
		{
			name:          "unreadable sign-in challenge",
			responses:     map[string]string{"POST /appleauth/auth/signin/init": "200 {}"},
			wantExit:      ExitError,
			wantStderr:    "signin init response missing challenge",
			wantOutcome:   telemetry.OutcomeInternalError,
			wantDiagnosis: shared.DiagnosticRequestFailed,
		},
		{
			name:          "password prompt without a usable terminal",
			promptOnly:    true,
			wantExit:      ExitError,
			wantStderr:    "set ASC_WEB_PASSWORD to supply the password without a prompt",
			wantOutcome:   telemetry.OutcomeExpectedNegative,
			wantDiagnosis: shared.DiagnosticRequiredInputMissing,
		},
		{
			name:          "session cache write failure",
			persistErr:    errors.New("disk full"),
			wantExit:      ExitError,
			wantStderr:    "failed to cache session: disk full; make the web session cache writable",
			wantOutcome:   telemetry.OutcomeInternalError,
			wantDiagnosis: shared.DiagnosticDependencyFailed,
		},
		{
			name:          "session keychain needs approval",
			persistErr:    auth.WrapKeychainAccessError(auth.ErrKeychainInteractionNotAllowed, "asc web auth login", "ASC_BYPASS_KEYCHAIN"),
			wantExit:      ExitAuth,
			wantStderr:    "failed to cache session: keychain interaction not allowed; run `asc web auth login` once in Terminal and choose \"Always Allow\", or set ASC_BYPASS_KEYCHAIN=1 to bypass the keychain\n",
			wantOutcome:   telemetry.OutcomeAuthError,
			wantDiagnosis: shared.DiagnosticDependencyFailed,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			tempDir := t.TempDir()
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_WEB_SESSION_CACHE", "1")
			t.Setenv("ASC_WEB_SESSION_CACHE_BACKEND", "file")
			t.Setenv("ASC_WEB_SESSION_CACHE_DIR", filepath.Join(tempDir, "web-sessions"))
			t.Setenv("ASC_WEB_DONT_STORE_PASSWORD", "1")
			t.Setenv(strings.Join([]string{"ASC", "WEB", "APPLE", "ID"}, "_"), "")
			t.Setenv(strings.Join([]string{"ASC", "WEB", "PASSWORD"}, "_"), "secret")
			t.Setenv("ASC_WEB_2FA_CODE_COMMAND", "echo 000000")
			t.Cleanup(webcli.DisableControllingTTYForTesting())
			if test.promptOnly {
				// A pipe opens like a terminal but cannot enter raw mode, as when
				// the caller's controlling terminal is not interactive.
				t.Setenv(strings.Join([]string{"ASC", "WEB", "PASSWORD"}, "_"), "")
				reader, writer, err := os.Pipe()
				if err != nil {
					t.Fatalf("os.Pipe() error: %v", err)
				}
				t.Cleanup(func() { _ = reader.Close() })
				t.Cleanup(webcli.SetControllingTTYForTesting(func() (*os.File, error) { return writer, nil }))
			}
			t.Cleanup(webcli.SetPersistWebSession(func(*webcore.AuthSession) error { return test.persistErr }))

			defaults := map[string]string{
				"HEAD /logout":                         "302 ",
				"POST /appleauth/auth/signin/init":     "200 " + signinInit,
				"GET /appleauth/auth/signin":           "200 ",
				"POST /appleauth/auth/signin/complete": "200 {}",
				"GET /olympus/v1/session":              `200 {"provider":{"providerId":7,"publicProviderId":"TEAM7","name":"Example Team"},"user":{"emailAddress":"user@example.com"}}`,
			}
			jar, err := cookiejar.New(nil)
			if err != nil {
				t.Fatalf("cookiejar.New() error: %v", err)
			}
			client := &http.Client{Jar: jar, Transport: metadataUsageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				key := req.Method + " " + req.URL.Path
				response, ok := test.responses[key]
				if !ok {
					response, ok = defaults[key]
				}
				if !ok {
					t.Errorf("unexpected Apple request %s %s", req.Method, req.URL)
					response = "500 "
				}
				statusText, body, _ := strings.Cut(response, " ")
				status := map[string]int{"200": 200, "302": 302, "401": 401, "403": 403, "503": 503}[statusText]
				header := http.Header{"Content-Type": []string{"application/json"}}
				if status == http.StatusFound {
					header.Set("Location", "https://idmsa.apple.com/appleauth/signout?widgetKey=widget-key")
				}
				return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})}
			t.Cleanup(webcli.SetWebLogin(func(ctx context.Context, creds webcore.LoginCredentials) (*webcore.AuthSession, error) {
				return webcore.LoginWithClient(ctx, client, creds)
			}))

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			args := test.args
			if args == nil {
				args = []string{"web", "auth", "login", "--apple-id", "user@example.com"}
			}
			if test.wantJSONHint != "" {
				_, jsonStderr := captureCommandOutput(t, func() {
					Run(append([]string{"--error-format", "json"}, args...), "5.10.0")
				})
				var envelope struct {
					Error struct {
						Hint string `json:"hint"`
					} `json:"error"`
				}
				if err := json.Unmarshal([]byte(jsonStderr), &envelope); err != nil || !strings.Contains(envelope.Error.Hint, test.wantJSONHint) {
					t.Fatalf("JSON stderr = %q, want error.hint %q", jsonStderr, test.wantJSONHint)
				}
			}

			var code int
			_, stderr := captureCommandOutput(t, func() {
				code = Run(args, "5.10.0")
			})

			if code != test.wantExit {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, test.wantExit, stderr)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, test.wantStderr)
			}
			if gotContext.OutcomeKind != test.wantOutcome ||
				gotContext.HTTPStatus != test.wantStatus ||
				gotContext.DiagnosticCode != string(test.wantDiagnosis) {
				t.Fatalf("telemetry context = %+v, want outcome %q, status %d, diagnostic %q", gotContext, test.wantOutcome, test.wantStatus, test.wantDiagnosis)
			}
		})
	}
}
