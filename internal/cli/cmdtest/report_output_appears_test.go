package cmdtest

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestReportDownloadNamesOutputWhenFileAppearsDuringDownload(t *testing.T) {
	const (
		notSaved    = "The downloaded report was not saved, and the existing file was left unchanged."
		notInflated = "The compressed report was saved, but its decompressed copy was not"
	)
	sales := []string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "DAILY", "--date", "2026-10-01"}
	for _, test := range []struct {
		name     string
		args     []string
		appears  string
		wantHint string
	}{
		{"sales", sales, "report.gz", notSaved},
		{"sales decompressed copy", append(sales[:len(sales):len(sales)], "--decompress"), "report", notInflated},
		{"analytics", []string{"analytics", "download", "--request-id", analyticsViewRequestID, "--instance-id", "33333333-3333-3333-3333-333333333333"}, "report.gz", notSaved},
		{"performance", []string{"performance", "download", "--build-id", "44444444-4444-4444-4444-444444444444"}, "report.gz", notSaved},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAnalyticsResourceIDAuth(t)
			dir := t.TempDir()
			existing := filepath.Join(dir, test.appears)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if strings.HasSuffix(req.URL.Path, "/segments") {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"data":[{"type":"analyticsReportSegments","id":"segment-1","attributes":{"url":"https://mzstatic.com/report.gz"}}],"links":{}}`)
					return
				}
				if err := os.WriteFile(existing, []byte("other run"), 0o600); err != nil {
					t.Errorf("write existing file: %v", err)
				}
				var report bytes.Buffer
				gz := gzip.NewWriter(&report)
				_, _ = io.WriteString(gz, "report")
				_ = gz.Close()
				_, _ = w.Write(report.Bytes())
			}))
			t.Cleanup(server.Close)

			_, _, err := runRootWithDeps(t, stubServerClient(t, server), append(test.args, "--output", filepath.Join(dir, "report.gz"))...)
			diagnostic, _ := shared.DiagnosticFromError(err)
			if diagnostic.Code != shared.DiagnosticResourceConflict || diagnostic.Parameter != "--output" {
				t.Fatalf("diagnostic = %+v for %v, want resource_conflict on --output", diagnostic, err)
			}
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !ok || !strings.HasPrefix(hinted.Hint, test.wantHint) {
				t.Fatalf("error = %v, want hint %q", err, test.wantHint)
			}
			if data, err := os.ReadFile(existing); err != nil || string(data) != "other run" {
				t.Fatalf("existing file = %q, %v; want it unchanged", data, err)
			}
		})
	}
}
