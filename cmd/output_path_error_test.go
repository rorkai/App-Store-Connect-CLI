package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRun_OutputPathFormatHint(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("DO_NOT_TRACK", "1")

	tests := []struct {
		name       string
		args       []string
		formatHint string
	}{
		{"screenshot", []string{"screenshots", "download", "--id", "shot-fixture", "--output", "JSON"}, "--format json"},
		{"performance", []string{"performance", "download", "--output", "md"}, "--output-format markdown"},
		{"testflight", []string{"testflight", "config", "export", "--output", "table"}, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := captureCommandOutput(t, func() {
				args := append([]string{"--error-format", "json"}, test.args...)
				if code := Run(args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("invalid JSON error: %v", err)
			}
			failure := envelope.Error
			if stdout != "" || strings.Contains(stderr, "shot-fixture") || failure.Type != "invalid_input" || failure.ExitCode != ExitUsage {
				t.Fatalf("unexpected command output: stdout=%q stderr=%q", stdout, stderr)
			}
			if !strings.Contains(failure.Hint, "--output") || !strings.Contains(failure.Hint, "file path") {
				t.Fatalf("hint does not explain the path flag: %q", failure.Hint)
			}
			hasFormatFlag := strings.Contains(failure.Hint, "--format ") || strings.Contains(failure.Hint, "--output-format ")
			if test.formatHint != "" && !strings.Contains(failure.Hint, test.formatHint) ||
				test.formatHint == "" && hasFormatFlag {
				t.Fatalf("unexpected format advice: %q", failure.Hint)
			}
		})
	}
}
