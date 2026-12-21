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

func TestRunWebAppRemovalFailuresAreClassified(t *testing.T) {
	const (
		app = `{"data": {"type": "apps", "id": "1234567890",
			"attributes": {"name": "Throwaway", "bundleId": "com.example.throwaway", "removed": false, "appStoreLegacyStatus": "PREPARE_FOR_SUBMISSION", "marketplace": "APP_STORE"},
			"relationships": {"displayableVersions": {"data": []}}}}`
		offSale = `{"data": {"id": "avail-1", "type": "appAvailabilities",
			"attributes": {"availableInNewTerritories": false},
			"relationships": {"availableTerritories": {"data": []}}}}`
	)
	tests := []struct {
		name           string
		app            string
		command        []string
		args           []string
		wantStderr     []string
		wantOutcome    telemetry.OutcomeKind
		wantDiagnostic shared.DiagnosticCode
		wantParameter  string
	}{
		{
			name:           "expected bundle ID differs",
			app:            app,
			args:           []string{"--expected-bundle-id", "com.example.other"},
			wantStderr:     []string{`expected bundle ID "com.example.other", got "com.example.throwaway"`, `asc apps view --id "1234567890"`},
			wantOutcome:    telemetry.OutcomeExpectedNegative,
			wantDiagnostic: shared.DiagnosticConflictingInput,
			wantParameter:  "--expected-bundle-id",
		},
		{
			name: "Apple omits the version linkage",
			app: `{"data": {"type": "apps", "id": "1234567890",
				"attributes": {"name": "Throwaway", "bundleId": "com.example.throwaway", "removed": false, "appStoreLegacyStatus": "PREPARE_FOR_SUBMISSION", "marketplace": "APP_STORE"}}}`,
			wantStderr:     []string{"could not confirm displayableVersions"},
			wantOutcome:    telemetry.OutcomeTransportError,
			wantDiagnostic: shared.DiagnosticRequestFailed,
		},
		{
			name:           "Apple does not confirm the removal",
			app:            app,
			wantStderr:     []string{"did not confirm", `asc web apps delete --app "1234567890" --dry-run`},
			wantOutcome:    telemetry.OutcomeExpectedNegative,
			wantDiagnostic: shared.DiagnosticStateNotReady,
			wantParameter:  "--app",
		},
		{
			name:           "Apple returns an undecodable app",
			app:            `<html>`,
			wantStderr:     []string{"failed to parse app response"},
			wantOutcome:    telemetry.OutcomeTransportError,
			wantDiagnostic: shared.DiagnosticRequestFailed,
		},
		{
			name:           "Apple returns another app",
			app:            strings.Replace(app, `"id": "1234567890"`, `"id": "999"`, 1),
			wantStderr:     []string{`returned id "999"`},
			wantOutcome:    telemetry.OutcomeTransportError,
			wantDiagnostic: shared.DiagnosticRequestFailed,
		},
		{
			name:           "Apple does not confirm the restore",
			app:            strings.Replace(app, `"removed": false`, `"removed": true`, 1),
			command:        []string{"web", "removed-apps", "restore", "--app", "1234567890", "--access", "full", "--confirm"},
			wantStderr:     []string{"did not confirm", "asc web removed-apps list --paginate", `asc web removed-apps restore --app "1234567890" --access full --confirm`},
			wantOutcome:    telemetry.OutcomeExpectedNegative,
			wantDiagnostic: shared.DiagnosticStateNotReady,
			wantParameter:  "--app",
		},
		{
			name:           "Apple omits the removed state after a restore",
			app:            strings.Replace(app, `"removed": false, `, ``, 1),
			command:        []string{"web", "removed-apps", "restore", "--app", "1234567890", "--access", "full", "--confirm"},
			wantStderr:     []string{"did not confirm"},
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
					body := ""
					switch {
					case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890":
						body = test.app
					case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890/appAvailabilityV2":
						body = offSale
					case req.Method == http.MethodPatch && req.URL.Path == "/iris/v1/apps/1234567890":
						body = `{}`
					default:
						t.Errorf("unexpected Apple request %s %s", req.Method, req.URL)
						return nil, http.ErrNotSupported
					}
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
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
				command = []string{"web", "apps", "delete", "--app", "1234567890", "--confirm"}
			}
			args := append(command, test.args...)
			var code int
			_, stderr := captureCommandOutput(t, func() {
				synctest.Test(t, func(*testing.T) { code = Run(args, "7.21.2") })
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
