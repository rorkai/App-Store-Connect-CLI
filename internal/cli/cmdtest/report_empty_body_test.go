package cmdtest

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

// An empty answer is not a report, and a file made from it would pass for one.
func TestReportDownloadsRefuseEmptyBody(t *testing.T) {
	client := stubClient(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
	}))
	for _, args := range [][]string{
		{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "DAILY", "--date", "2026-11-20"},
		{"finance", "reports", "--vendor", "12345678", "--report-type", "FINANCIAL", "--region", "US", "--date", "2025-12"},
		{"performance", "download", "--app", "123456789"},
	} {
		t.Run(args[0], func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			stdout, _, err := runRootWithDeps(t, client, args...)
			if err == nil || !strings.Contains(err.Error(), "empty report from App Store Connect; no file was saved") || stdout != "" {
				t.Fatalf("error = %v, stdout = %q; want the empty report refused", err, stdout)
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatalf("files = %v, err = %v; want none", files, err)
			}
		})
	}
}
