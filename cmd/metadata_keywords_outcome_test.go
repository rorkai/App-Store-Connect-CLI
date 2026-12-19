package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunMetadataKeywordIssuesAreClassified(t *testing.T) {
	longKeyword := strings.Repeat("keywordtoolong", 12)
	tests := []struct {
		name       string
		args       func(dir, input string) []string
		wantStderr string
	}{
		{
			name: "import",
			args: func(dir, input string) []string {
				return []string{"metadata", "keywords", "import", "--dir", dir, "--version", "1.0", "--input", input, "--format", "text", "--locale", "en-US", "--dry-run", "--output", "json"}
			},
			wantStderr: "Error: metadata keywords import: found 1 issue(s)\n",
		},
		{
			name: "sync",
			args: func(dir, input string) []string {
				return []string{"metadata", "keywords", "sync", "--app", "123456789", "--dir", dir, "--version", "1.0", "--input", input, "--format", "text", "--locale", "en-US", "--dry-run", "--output", "json"}
			},
			wantStderr: "Error: metadata keywords sync: found 1 import issue(s)\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			tempDir := t.TempDir()
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
			dir := filepath.Join(tempDir, "metadata")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			input := filepath.Join(tempDir, "keywords.txt")
			if err := os.WriteFile(input, []byte(longKeyword+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			gotExit, gotContext := captureOutcomeTelemetry(t)
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args(dir, input), "5.15.0"); code != ExitError {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
				}
			})
			if !strings.HasPrefix(stdout, "{") || stderr != test.wantStderr {
				t.Fatalf("stdout=%q stderr=%q, want JSON result and %q", stdout, stderr, test.wantStderr)
			}
			if *gotExit != ExitError ||
				gotContext.OutcomeKind != telemetry.OutcomeExpectedNegative ||
				gotContext.DiagnosticCode != string(shared.DiagnosticInvalidInput) ||
				gotContext.FailureParameter != "--input" {
				t.Fatalf("exit=%d context=%+v, want expected_negative/invalid_input/--input", *gotExit, *gotContext)
			}
		})
	}
}
