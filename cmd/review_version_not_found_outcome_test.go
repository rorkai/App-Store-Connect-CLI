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

func TestRunReviewVersionMatchingNothingIsNotFound(t *testing.T) {
	const existing = `{"data":[{"type":"appStoreVersions","id":"ver-1","attributes":{"versionString":"1.0.0","platform":"IOS","appStoreState":"READY_FOR_SALE","createdDate":"2026-01-01T00:00:00Z"}}],"links":{}}`
	for _, command := range []string{"status", "doctor"} {
		t.Run(command, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/123456789/appStoreVersions" {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
				}
				w.Header().Set("Content-Type", "application/json")
				if req.URL.Query().Get("filter[versionString]") == "9.9.9" {
					_, _ = w.Write([]byte(`{"data":[],"links":{}}`))
					return
				}
				_, _ = w.Write([]byte(existing))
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

			_, stderr := captureCommandOutput(t, func() {
				if code := Run([]string{"review", command, "--app", "123456789", "--version", "9.9.9"}, "4.0.0"); code != ExitNotFound {
					t.Errorf("Run() exit code = %d, want %d", code, ExitNotFound)
				}
			})

			if !strings.Contains(stderr, `app store version not found for version "9.9.9"`) ||
				!strings.Contains(stderr, `1.0.0`) {
				t.Fatalf("stderr = %q, want the missing version and the existing ones", stderr)
			}
			if gotContext.OutcomeKind != telemetry.OutcomeNotFound ||
				gotContext.DiagnosticCode != string(shared.DiagnosticResourceNotFound) ||
				gotContext.FailureParameter != "--version" {
				t.Fatalf("telemetry context = %+v, want not_found resource_not_found on --version", gotContext)
			}
		})
	}
}
