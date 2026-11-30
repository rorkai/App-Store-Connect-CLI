package cmdtest

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestReportInputErrorsNameEveryRecovery(t *testing.T) {
	t.Setenv("ASC_VENDOR_NUMBER", "")
	t.Setenv("ASC_ANALYTICS_VENDOR_NUMBER", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	vendorSources := []string{"--vendor", "ASC_VENDOR_NUMBER", "ASC_ANALYTICS_VENDOR_NUMBER", "vendor_number", "analytics_vendor_number", "ASC_CONFIG_PATH"}
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "sales missing vendor json",
			args: []string{"--error-format", "json", "analytics", "sales", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "DAILY"},
			want: vendorSources,
		},
		{
			name: "finance missing vendor text",
			args: []string{"finance", "reports", "--report-type", "FINANCIAL", "--region", "US", "--date", "2025-12"},
			want: vendorSources,
		},
		{
			name: "finance missing vendor json",
			args: []string{"--error-format", "json", "finance", "reports", "--report-type", "FINANCIAL", "--region", "US", "--date", "2025-12"},
			want: vendorSources,
		},
		{
			name: "sales malformed version text",
			args: []string{"analytics", "sales", "--vendor", "12345678", "--type", "SUBSCRIPTION", "--subtype", "SUMMARY", "--frequency", "DAILY", "--version", "1.3"},
			want: []string{"1_3, 1_4"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, nil, test.args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2 (stderr %q)", code, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			for _, want := range test.want {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr %q does not name %s", stderr, want)
				}
			}
		})
	}
}
