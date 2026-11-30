package cmd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunAppSelectorWithoutMatchIsResourceNotFound(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		envApp     string
		wantStderr string
	}{
		{
			name:       "app name matches no app",
			args:       []string{"builds", "list", "--app", "Missing App"},
			wantStderr: `app "Missing App" not found (expected app ID, exact bundle ID, or exact app name); use asc apps list to discover apps`,
		},
		{
			name:       "configured bundle ID matches no app",
			args:       []string{"review", "details-get", "--version-id", "version-1"},
			envApp:     "com.example.missing",
			wantStderr: `no app found for bundle ID "com.example.missing" (exact match required); use asc apps list to discover apps`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", test.envApp)

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if req.Method == http.MethodGet && req.URL.Path == "/v1/apps" {
					_, _ = w.Write([]byte(`{"data":[],"links":{}}`))
					return
				}
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
				w.WriteHeader(http.StatusNotFound)
			}))
			defer server.Close()

			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "4.0.0"); code != ExitError {
					t.Errorf("Run() exit code = %d, want %d", code, ExitError)
				}
			})

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if gotContext.OutcomeKind != telemetry.OutcomeExpectedNegative ||
				gotContext.FailureStage != telemetry.FailureStageValidation ||
				gotContext.DiagnosticCode != string(shared.DiagnosticResourceNotFound) ||
				gotContext.FailureParameter != "--app" {
				t.Fatalf("telemetry context=%+v, want expected_negative validation resource_not_found on --app", gotContext)
			}
		})
	}
}
