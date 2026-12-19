package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunStatusAllAppsPartialFailureIsClassified(t *testing.T) {
	tests := []struct {
		name        string
		statusCode  int
		body        string
		wantOutcome telemetry.OutcomeKind
	}{
		{
			name:        "500 builds facet keeps exit 1 and reports api server error",
			statusCode:  http.StatusInternalServerError,
			body:        `{"errors":[{"status":"500","code":"INTERNAL_ERROR","title":"Builds unavailable","detail":"Builds unavailable"}]}`,
			wantOutcome: telemetry.OutcomeAPIServerError,
		},
		{
			name:        "403 builds facet keeps exit 1 and reports auth error",
			statusCode:  http.StatusForbidden,
			body:        `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden","detail":"Forbidden"}]}`,
			wantOutcome: telemetry.OutcomeAuthError,
		},
		{
			name:        "404 builds facet for a listed app keeps exit 1 without pointing at --app",
			statusCode:  http.StatusNotFound,
			body:        `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'apps' with id 'app-2'"}]}`,
			wantOutcome: telemetry.OutcomeNotFound,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.URL.Path == "/v1/apps":
					fmt.Fprint(w, `{"data":[
						{"type":"apps","id":"app-1","attributes":{"name":"Alpha","bundleId":"com.example.alpha"}},
						{"type":"apps","id":"app-2","attributes":{"name":"Bravo","bundleId":"com.example.bravo"}}
					]}`)
				case req.URL.Path == "/v1/builds" && req.URL.Query().Get("filter[app]") == "app-2":
					w.WriteHeader(test.statusCode)
					fmt.Fprint(w, test.body)
				default:
					fmt.Fprint(w, `{"data":[]}`)
				}
			}))
			defer server.Close()
			useOutcomeTestClient(t, server.URL)
			gotExit, gotContext := captureOutcomeTelemetry(t)

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run([]string{"status", "--all-apps", "--output", "json"}, "5.15.0"); code != ExitError {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
				}
			})

			var report struct {
				AppCount int `json:"appCount"`
				Apps     []struct {
					ID     string `json:"id"`
					Errors []struct {
						Facet string `json:"facet"`
					} `json:"errors"`
				} `json:"apps"`
			}
			if err := json.Unmarshal([]byte(stdout), &report); err != nil {
				t.Fatalf("stdout = %q, want JSON report: %v", stdout, err)
			}
			if report.AppCount != 2 || len(report.Apps) != 2 || len(report.Apps[1].Errors) != 1 || report.Apps[1].Errors[0].Facet != "builds" {
				t.Fatalf("unexpected report: %s", stdout)
			}
			if want := "Error: status: 1 of 2 apps have facets that could not be read\n"; !strings.HasPrefix(stderr, want) || strings.Count(stderr, "Error:") != 1 || strings.Contains(stderr, "ASC_APP_ID") {
				t.Fatalf("stderr = %q, want prefix %q with one error line and no --app hint", stderr, want)
			}
			if *gotExit != ExitError ||
				gotContext.FailureStage != telemetry.FailureStageRequest ||
				gotContext.OutcomeKind != test.wantOutcome ||
				gotContext.DiagnosticCode != string(shared.DiagnosticRequestFailed) ||
				gotContext.HTTPStatus != test.statusCode {
				t.Fatalf("exit=%d context=%+v, want exit=%d stage=%q outcome=%q diagnostic=%q status=%d",
					*gotExit, *gotContext, ExitError, telemetry.FailureStageRequest, test.wantOutcome, shared.DiagnosticRequestFailed, test.statusCode)
			}
		})
	}
}
