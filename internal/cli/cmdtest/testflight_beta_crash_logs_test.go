package cmdtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestTestFlightCrashesLogNotFoundPointsToCrashSubmissions(t *testing.T) {
	const hint = "Hint: Crash logs are fetched by crash submission ID: list them with `asc testflight crashes list --app APP_ID` and pass one to --submission-id.\n"
	const noLogHint = "Hint: App Store Connect has no crash log for this submission. Apple may have removed the log because the report is old, so retrying will not help. `asc testflight crashes view --submission-id missing` shows the rest of the report.\n"
	tests := []struct {
		name      string
		args      []string
		path      string
		kind      string
		hint      string
		wantParam string
	}{
		{name: "submission id", args: []string{"--submission-id", "missing"}, path: "/v1/betaFeedbackCrashSubmissions/missing/crashLog", kind: "betaFeedbackCrashSubmissions", hint: hint, wantParam: "--submission-id"},
		{name: "submission without crash log", args: []string{"--submission-id", "missing"}, path: "/v1/betaFeedbackCrashSubmissions/missing/crashLog", kind: "betaCrashLogs", hint: noLogHint, wantParam: ""},
		{name: "crash log id", args: []string{"--crash-log-id", "missing"}, path: "/v1/betaCrashLogs/missing", kind: "betaCrashLogs", hint: hint, wantParam: "--crash-log-id"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			detail := "There is no resource of type '" + test.kind + "' with id 'missing'"
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET(test.path),
				asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"`+detail+`"}]}`))

			stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), append([]string{"testflight", "crashes", "log"}, test.args...)...)
			if got := rootcmd.ExitCodeFromError(runErr); got != rootcmd.ExitNotFound || stdout != "" {
				t.Fatalf("exit code = %d, want %d; stdout=%q err=%v stderr=%q", got, rootcmd.ExitNotFound, stdout, runErr, stderr)
			}
			diag, ok := shared.DiagnosticFromError(runErr)
			if !ok || diag.Code != shared.DiagnosticResourceNotFound || diag.Parameter != test.wantParam {
				t.Fatalf("diagnostic = %+v (ok=%v), want resource_not_found on %q", diag, ok, test.wantParam)
			}

			reg.Register(asctest.GET(test.path),
				asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"`+detail+`"}]}`))

			var code int
			stdout, stderr, code = runWithDeps(t, stubClient(t, reg), append([]string{"testflight", "crashes", "log"}, test.args...)...)
			if code != rootcmd.ExitNotFound {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, rootcmd.ExitNotFound, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, detail) || !strings.HasSuffix(stderr, test.hint) {
				t.Fatalf("stderr = %q, want Apple's detail and hint %q", stderr, test.hint)
			}

			reg.Register(asctest.GET(test.path),
				asctest.JSON(http.StatusNotFound, `{"errors":[{"code":"NOT_FOUND","detail":"`+detail+`"}]}`))
			args := append([]string{"--error-format", "json", "testflight", "crashes", "log"}, test.args...)
			stdout, stderr, code = runWithDeps(t, stubClient(t, reg), args...)
			if code != rootcmd.ExitNotFound || stdout != "" || len(reg.Requests()) != 3 {
				t.Fatalf("exit=%d stdout=%q stderr=%q requests=%d", code, stdout, stderr, len(reg.Requests()))
			}
			var envelope struct {
				Error struct {
					Type       string `json:"type"`
					ExitCode   int    `json:"exit_code"`
					HTTPStatus int    `json:"http_status"`
					Hint       string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("decode stderr %q: %v", stderr, err)
			}
			if envelope.Error.Type != "resource_not_found" || envelope.Error.ExitCode != rootcmd.ExitNotFound || envelope.Error.HTTPStatus != http.StatusNotFound || strings.Contains(stderr, "missing") || strings.Contains(stderr, test.kind) {
				t.Fatalf("unexpected JSON error: %s", stderr)
			}
			want := "asc testflight crashes list --app APP_ID --output json"
			if test.hint == noLogHint {
				want = "Apple may have removed the log because the report is old. Inspect the report with asc testflight crashes view --submission-id SUBMISSION_ID"
			}
			if !strings.Contains(envelope.Error.Hint, want) {
				t.Fatalf("missing crash-log recovery guidance: %s", envelope.Error.Hint)
			}
		})
	}
}
