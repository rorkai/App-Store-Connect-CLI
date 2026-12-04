package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunNotFoundNamesFlagAndDiscoveryCommand(t *testing.T) {
	const buildIDHint = "Hint: --build-id takes the build's ID, not its build number. Find it with asc builds list --app APP_ID --paginate --output json and pass the matching build's data[].id, or select the build with --app APP_ID --build-number BUILD_NUMBER --platform PLATFORM.\n"
	tests := []struct {
		name          string
		args          []string
		path          string
		lookupPath    string
		missingType   string
		wantHint      string
		wantParameter string
	}{
		{
			name:          "performance diagnostics list",
			args:          []string{"performance", "diagnostics", "list", "--build-id", "build-1"},
			path:          "/v1/builds/build-1/diagnosticSignatures",
			lookupPath:    "/v1/builds/build-1",
			missingType:   "/v1/builds/{id}/diagnosticSignatures",
			wantHint:      "Hint: No build has ID \"build-1\". --build-id takes the build's ID, not its build number. Find it with `asc builds list --app APP_ID --output json` and pass the matching build's data[].id.\n",
			wantParameter: "--build-id",
		},
		{
			name:          "versions list",
			args:          []string{"versions", "list", "--app", "100000001"},
			path:          "/v1/apps/100000001/appStoreVersions",
			missingType:   "apps",
			wantHint:      "Hint: --app takes the app's numeric ID, bundle ID or exact name. List your apps with asc apps list --output json and use a data[].id.\n",
			wantParameter: "--app",
		},
		{
			name:          "builds add-groups",
			args:          []string{"builds", "add-groups", "--build-id", "42", "--group", "group-1"},
			path:          "/v1/builds/42/app",
			missingType:   "builds",
			wantHint:      buildIDHint,
			wantParameter: "--build-id",
		},
		{
			name:          "builds info",
			args:          []string{"builds", "info", "--build-id", "42"},
			path:          "/v1/builds/42",
			missingType:   "builds",
			wantHint:      buildIDHint,
			wantParameter: "--build-id",
		},
		{
			name:          "testflight crashes log",
			args:          []string{"testflight", "crashes", "log", "--submission-id", "submission-1"},
			path:          "/v1/betaFeedbackCrashSubmissions/submission-1/crashLog",
			missingType:   "betaFeedbackCrashSubmissions",
			wantHint:      "Hint: Crash logs are fetched by crash submission ID: list them with `asc testflight crashes list --app APP_ID` and pass one to --submission-id.\n",
			wantParameter: "--submission-id",
		},
		{
			name:          "subscriptions pricing prices list --id",
			args:          []string{"subscriptions", "pricing", "prices", "list", "--id", "123456789"},
			path:          "/v1/subscriptions/123456789/prices",
			missingType:   "subscriptions",
			wantHint:      "Hint: --subscription-id (or --id) takes the subscription's ID, product ID or exact name. Find it with asc subscriptions list --app APP_ID --paginate --output json and use its data[].id. If the value is a price point ID, filter by it instead: asc subscriptions pricing prices list --subscription-id SUB_ID --price-point-id PRICE_POINT_ID.\n",
			wantParameter: "--subscription-id",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || (req.URL.Path != test.path && req.URL.Path != test.lookupPath) {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprintf(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type '%s' with id 'x'"}]}`, test.missingType)
			}))
			defer server.Close()

			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				gotExitCode = exitCode
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "7.9.0"); code != ExitNotFound {
					t.Errorf("Run() exit code = %d, want %d", code, ExitNotFound)
				}
			})

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.HasSuffix(stderr, test.wantHint) || strings.Count(stderr, "Hint:") != 1 {
				t.Fatalf("stderr = %q, want one hint line %q", stderr, test.wantHint)
			}
			if gotExitCode != ExitNotFound ||
				gotContext.OutcomeKind != telemetry.OutcomeNotFound ||
				gotContext.HTTPStatus != http.StatusNotFound ||
				gotContext.DiagnosticCode != string(shared.DiagnosticResourceNotFound) ||
				gotContext.FailureParameter != test.wantParameter {
				t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
			}
		})
	}
}
