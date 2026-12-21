package cmd

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcmd "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestRunWebSignInKeyReadFailuresAreClassified(t *testing.T) {
	const (
		teams = `{"resultCode": 0, "teams": [{"teamId": "TEAM123456", "name": "Example", "status": "active"}]}`
		key   = `{"resultCode": 0, "keys": [{"keyId": "ABC123", "keyName": "Key", "canDownload": true}]}`
	)
	type reply struct {
		status int
		body   string
	}
	tests := []struct {
		name           string
		teams          reply
		keys           reply
		command        []string
		wantStderr     []string
		wantOutcome    telemetry.OutcomeKind
		wantDiagnostic shared.DiagnosticCode
		wantParameter  string
	}{
		{
			name:           "Apple returns undecodable teams",
			teams:          reply{200, `<html>`},
			wantStderr:     []string{"failed to parse Developer Portal teams response"},
			wantOutcome:    telemetry.OutcomeTransportError,
			wantDiagnostic: shared.DiagnosticRequestFailed,
		},
		{
			name:           "account has no Developer Portal team",
			teams:          reply{200, `{"resultCode": 0, "teams": []}`},
			wantStderr:     []string{"has no Developer Portal team"},
			wantOutcome:    telemetry.OutcomeAuthError,
			wantDiagnostic: shared.DiagnosticAuthenticationRejected,
		},
		{
			name:           "developer team matches no team",
			teams:          reply{200, teams},
			command:        []string{"web", "sign-in-keys", "list", "--developer-team", "OTHER"},
			wantStderr:     []string{`unknown Developer Portal team "OTHER"`},
			wantOutcome:    telemetry.OutcomeExpectedNegative,
			wantDiagnostic: shared.DiagnosticInvalidInput,
			wantParameter:  "--developer-team",
		},
		{
			name:           "several teams and none selected",
			teams:          reply{200, `{"resultCode": 0, "teams": [{"teamId": "TEAM123456"}, {"teamId": "TEAM654321"}]}`},
			wantStderr:     []string{"pass --developer-team with one of: TEAM123456, TEAM654321"},
			wantOutcome:    telemetry.OutcomeExpectedNegative,
			wantDiagnostic: shared.DiagnosticRequiredInputMissing,
			wantParameter:  "--developer-team",
		},
		{
			name:           "Apple returns undecodable keys",
			teams:          reply{200, teams},
			keys:           reply{200, `<html>`},
			wantStderr:     []string{"invalid Developer Portal key response"},
			wantOutcome:    telemetry.OutcomeTransportError,
			wantDiagnostic: shared.DiagnosticRequestFailed,
		},
		{
			name:           "Apple omits the result code",
			teams:          reply{200, teams},
			keys:           reply{200, `{"keys": []}`},
			wantStderr:     []string{"missing result code"},
			wantOutcome:    telemetry.OutcomeTransportError,
			wantDiagnostic: shared.DiagnosticRequestFailed,
		},
		{
			name:           "Apple refuses the key list",
			teams:          reply{200, teams},
			keys:           reply{200, `{"resultCode": 1200, "userString": "You are not allowed to perform this operation."}`},
			wantStderr:     []string{"result code 1200", "You are not allowed to perform this operation."},
			wantOutcome:    telemetry.OutcomeInternalError,
			wantDiagnostic: shared.DiagnosticRequestFailed,
		},
		{
			name:           "Apple returns another key",
			teams:          reply{200, teams},
			keys:           reply{200, strings.Replace(key, "ABC123", "XYZ789", 1)},
			command:        []string{"web", "sign-in-keys", "view", "--key-id", "ABC123"},
			wantStderr:     []string{"mismatched key"},
			wantOutcome:    telemetry.OutcomeTransportError,
			wantDiagnostic: shared.DiagnosticRequestFailed,
		},
	}

	// The command registers for interrupts; the first registration in the
	// process must happen outside the synctest bubble.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	signal.Stop(signals)

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_TIMEOUT", "")
			t.Setenv("ASC_TIMEOUT_SECONDS", "")

			restoreSession := webcmd.SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
				return &webcore.AuthSession{Client: &http.Client{Transport: webAuthImportSessionTransport(func(req *http.Request) (*http.Response, error) {
					var r reply
					switch {
					case req.URL.Path == "/services-account/QH65B2/account/listTeams.action":
						r = test.teams
					case req.URL.Path == "/services-account/QH65B2/account/auth/key/list", req.URL.Path == "/services-account/QH65B2/account/auth/key/get":
						r = test.keys
					default:
						t.Errorf("unexpected Apple request %s %s", req.Method, req.URL)
						return nil, http.ErrNotSupported
					}
					return &http.Response{StatusCode: r.status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(r.body)), Request: req}, nil
				})}}, "cache", nil
			})
			t.Cleanup(restoreSession)

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			command := test.command
			if command == nil {
				command = []string{"web", "sign-in-keys", "list"}
			}
			var code int
			_, stderr := captureCommandOutput(t, func() {
				synctest.Test(t, func(*testing.T) { code = Run(command, "7.21.2") })
			})
			if code != ExitError {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, ExitError, stderr)
			}
			for _, want := range test.wantStderr {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want %q", stderr, want)
				}
			}
			if gotContext.OutcomeKind != test.wantOutcome || gotContext.DiagnosticCode != string(test.wantDiagnostic) || gotContext.FailureParameter != test.wantParameter {
				t.Fatalf("telemetry context = %+v, want %s %q on %q", gotContext, test.wantOutcome, test.wantDiagnostic, test.wantParameter)
			}
		})
	}
}
