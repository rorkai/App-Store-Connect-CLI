package cmd

import (
	"cmp"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

type webAuthImportSessionTransport func(*http.Request) (*http.Response, error)

func (f webAuthImportSessionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRunWebAuthImportAndStatusFailuresAreClassified(t *testing.T) {
	const liveCookie = `{"url":"https://appstoreconnect.apple.com/","name":"myacinfo","value":"fixture-value"}`
	const expiredCookie = `{"url":"https://appstoreconnect.apple.com/","name":"myacinfo","value":"fixture-value","expires":"2020-01-01T00:00:00Z"}`
	bundle := func(cookie string) string {
		return `{"kind":"asc-web-session","version":1,"exportedAt":"2026-09-02T10:00:00Z","appleId":"user@example.com","cookies":[` + cookie + `]}`
	}
	tests := []struct {
		name           string
		cookie         string
		validate       bool
		checkStatus    bool
		cacheFile      string
		status         int
		body           string
		transportErr   error
		timeout        string
		wantStderr     string
		wantHint       string
		wantExit       int
		wantOutcome    telemetry.OutcomeKind
		wantDiagnostic shared.DiagnosticCode
	}{
		{name: "validate unauthorized", cookie: liveCookie, validate: true, wantStderr: "web auth import failed: live session validation: web session bundle could not be validated: cached web session expired", wantHint: "asc web auth export --output-path FILE", wantOutcome: telemetry.OutcomeExpectedNegative, wantDiagnostic: shared.DiagnosticAuthenticationRejected},
		{name: "all cookies expired", cookie: expiredCookie, wantStderr: "web auth import failed: web session bundle has no unexpired cookies", wantHint: "asc web auth export --output-path FILE", wantOutcome: telemetry.OutcomeExpectedNegative, wantDiagnostic: shared.DiagnosticAuthenticationRejected},
		{name: "validate network failure", cookie: liveCookie, validate: true, transportErr: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, wantStderr: "web auth import failed: live session validation: web session bundle could not be validated: cached web session could not be validated: ", wantHint: "Check your network connection", wantOutcome: telemetry.OutcomeTransportError},
		{name: "validate server error", cookie: liveCookie, validate: true, status: http.StatusBadGateway, wantStderr: "failed to get session info with status 502", wantHint: "Nothing was imported", wantExit: ExitHTTPBadGateway, wantOutcome: telemetry.OutcomeAPIServerError, wantDiagnostic: shared.DiagnosticRequestFailed},
		{name: "validate unreadable reply", cookie: liveCookie, validate: true, status: http.StatusOK, body: "<html>", wantStderr: "failed to decode session info", wantHint: "Nothing was imported", wantOutcome: telemetry.OutcomeTransportError, wantDiagnostic: shared.DiagnosticRequestFailed},
		{name: "validate another account", cookie: liveCookie, validate: true, status: http.StatusOK, body: `{"user":{"emailAddress":"other@example.com"}}`, wantStderr: "Apple session account does not match the bundle", wantHint: "appleId", wantOutcome: telemetry.OutcomeExpectedNegative, wantDiagnostic: shared.DiagnosticInvalidInput},
		{name: "cache directory is unusable", cookie: liveCookie, cacheFile: ".", wantStderr: "web auth import failed: ", wantHint: "ASC_WEB_SESSION_CACHE_DIR", wantOutcome: telemetry.OutcomeExpectedNegative, wantDiagnostic: shared.DiagnosticDependencyFailed},
		{name: "status unreadable reply", cookie: liveCookie, checkStatus: true, status: http.StatusOK, body: "<html>", wantStderr: "web auth status failed: ", wantHint: "asc web auth status", wantOutcome: telemetry.OutcomeTransportError, wantDiagnostic: shared.DiagnosticRequestFailed},
		{name: "status another account", cookie: liveCookie, checkStatus: true, status: http.StatusOK, body: `{"user":{"emailAddress":"other@example.com"}}`, wantStderr: "Apple session account does not match the cached account", wantHint: "asc web auth logout --apple-id EMAIL", wantOutcome: telemetry.OutcomeExpectedNegative, wantDiagnostic: shared.DiagnosticStateNotReady},
		{name: "status malformed cache", cookie: liveCookie, cacheFile: "last.json", checkStatus: true, wantStderr: "web auth status failed: ", wantHint: "asc web auth import --file FILE --overwrite", wantOutcome: telemetry.OutcomeExpectedNegative, wantDiagnostic: shared.DiagnosticFileInvalidFormat},
		{name: "status timeout", cookie: liveCookie, checkStatus: true, timeout: "20ms", wantStderr: "web auth status failed: context deadline exceeded", wantHint: "ASC_TIMEOUT", wantOutcome: telemetry.OutcomeTransportError},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			tempDir := t.TempDir()
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_WEB_SESSION_CACHE", "1")
			t.Setenv("ASC_WEB_SESSION_CACHE_BACKEND", "file")
			cacheDir := filepath.Join(tempDir, "web-sessions")
			t.Setenv("ASC_WEB_SESSION_CACHE_DIR", cacheDir)

			bundlePath := filepath.Join(tempDir, "session.json")
			if err := os.WriteFile(bundlePath, []byte(bundle(test.cookie)), 0o600); err != nil {
				t.Fatalf("WriteFile() error: %v", err)
			}

			importArgs := []string{"web", "auth", "import", "--file", bundlePath}
			if test.cacheFile == "." {
				if err := os.WriteFile(cacheDir, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			} else if test.checkStatus {
				captureCommandOutput(t, func() { Run(append(importArgs, "--output", "json"), "7.21.2") })
				if test.cacheFile != "" {
					if err := os.WriteFile(filepath.Join(cacheDir, test.cacheFile), []byte("{"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}

			previousTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = previousTransport })
			http.DefaultTransport = webAuthImportSessionTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Host != "appstoreconnect.apple.com" || req.URL.Path != "/olympus/v1/session" {
					t.Errorf("unexpected Apple request %s %s", req.Method, req.URL)
					return nil, errors.New("unexpected request")
				}
				if test.timeout != "" {
					<-req.Context().Done()
					return nil, req.Context().Err()
				}
				if test.transportErr != nil {
					return nil, test.transportErr
				}
				status := cmp.Or(test.status, http.StatusUnauthorized)
				return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(cmp.Or(test.body, "{}"))), Request: req}, nil
			})

			if test.timeout != "" {
				t.Setenv("ASC_TIMEOUT", test.timeout)
			}

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			args := importArgs
			if test.checkStatus {
				args = []string{"web", "auth", "status"}
			} else if test.validate {
				args = append(args, "--validate")
			}
			var code int
			_, stderr := captureCommandOutput(t, func() {
				code = Run(args, "7.21.2")
			})

			if wantExit := cmp.Or(test.wantExit, ExitError); code != wantExit {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, wantExit, stderr)
			}
			if !strings.Contains(stderr, test.wantStderr) || !strings.Contains(stderr, test.wantHint) {
				t.Fatalf("stderr = %q, want %q and hint %q", stderr, test.wantStderr, test.wantHint)
			}
			if strings.Contains(stderr, "fixture-value") {
				t.Fatalf("stderr leaked a cookie value: %q", stderr)
			}
			if gotContext.OutcomeKind != test.wantOutcome || gotContext.DiagnosticCode != string(test.wantDiagnostic) {
				t.Fatalf("telemetry context = %+v, want %s %q", gotContext, test.wantOutcome, test.wantDiagnostic)
			}
		})
	}
}
