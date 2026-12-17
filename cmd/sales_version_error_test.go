package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRun_SalesVersionRecoveryHint(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("DO_NOT_TRACK", "1")

	tests := []struct {
		name       string
		reportType string
		subtype    string
		version    string
		allowed    string
		kind       string
	}{
		{"malformed version", "SALES", "SUMMARY", "1.0", "1_0", "usage_error"},
		{"unsupported version", "SUBSCRIPTION", "SUMMARY", "1_9999", "1_3, 1_4", "usage_error"},
		{"unsupported tuple", "SALES", "DETAILED", "1_0", "", "invalid_input"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := captureCommandOutput(t, func() {
				args := []string{
					"--error-format", "json", "analytics", "sales", "--vendor", "12345678",
					"--type", test.reportType, "--subtype", test.subtype, "--frequency", "DAILY", "--version", test.version,
				}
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
			if stdout != "" || strings.Contains(stderr, "12345678") || strings.Contains(stderr, "1_9999") ||
				failure.Type != test.kind || failure.ExitCode != ExitUsage {
				t.Fatalf("unexpected output: stdout=%q stderr=%q", stdout, stderr)
			}
			namesDefault := strings.Contains(failure.Hint, "Omit --version")
			if test.allowed != "" && (!namesDefault || !strings.Contains(failure.Hint, test.allowed)) ||
				test.allowed == "" && namesDefault {
				t.Fatalf("unexpected version recovery hint: %q", failure.Hint)
			}
		})
	}
}
