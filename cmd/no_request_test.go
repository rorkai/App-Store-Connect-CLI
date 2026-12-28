package cmd

import (
	"net/http"
	"strings"
	"testing"
)

// Asking for help, or ending flag parsing before --confirm, must never send a
// request.
func TestRunSendsNoRequestForHelpOrTerminatedConfirm(t *testing.T) {
	const versionID = "11111111-1111-4111-8111-111111111111"
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name:       "help before a flag without its value",
			args:       []string{"help", "versions", "update", "--version-id", versionID, "--copyright"},
			wantCode:   ExitSuccess,
			wantStdout: "asc versions update",
		},
		{
			name:       "help before an empty payload",
			args:       []string{"help", "snitch", "--dry-run", "--repro", "--", ""},
			wantCode:   ExitSuccess,
			wantStdout: "asc snitch [flags]",
		},
		{
			name:       "confirm after the terminator",
			args:       []string{"api", "--", "DELETE", "/v1/betaGroups/" + versionID, "--confirm"},
			wantCode:   ExitUsage,
			wantStderr: "`--confirm` comes after `--`",
		},
		{
			name:       "confirm after a second terminator",
			args:       []string{"--", "api", "--", "/v1/betaGroups/" + versionID, "--method", "DELETE", "--confirm"},
			wantCode:   ExitUsage,
			wantStderr: "comes after `--`",
		},
		{
			name:       "body after the terminator",
			args:       []string{"api", "--", "POST", "/v1/betaGroups", "--body", "{}", "--confirm"},
			wantCode:   ExitUsage,
			wantStderr: "`--body` comes after `--`",
		},
		{
			name:       "terminator as a flag value",
			args:       []string{"api", "POST", "/v1/betaGroups", "--body-file", "--", "--confirm"},
			wantCode:   ExitUsage,
			wantStderr: "open --",
		},
		{
			name:       "schema flag after the terminator",
			args:       []string{"schema", "--", "GET", "/v1/apps", "--pretty"},
			wantCode:   ExitSuccess,
			wantStdout: "[]\n",
			wantStderr: "Note: `--pretty` comes after `--`",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupBuildFailureOutcomeTest(t, func(req *http.Request) (*http.Response, error) {
				t.Errorf("sent %s %s", req.Method, req.URL.Path)
				return buildFailureJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"`+versionID+`"}}`)
			})
			var code int
			stdout, stderr := captureCommandOutput(t, func() { code = Run(test.args, "1.0.0") })
			if code != test.wantCode {
				t.Fatalf("Run() = %d, want %d; stderr %q", code, test.wantCode, stderr)
			}
			if !strings.Contains(stdout, test.wantStdout) || !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stdout = %q, stderr = %q", stdout, stderr)
			}
		})
	}
}
