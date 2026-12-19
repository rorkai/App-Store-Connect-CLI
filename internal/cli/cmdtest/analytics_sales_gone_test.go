package cmdtest

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestAnalyticsSalesGoneNamesRetentionWindowOnDate(t *testing.T) {
	for _, test := range []struct {
		frequency, date, wantHint string
	}{
		{"DAILY", "2023-01-01", "Apple keeps DAILY reports for one year after they become available and does not regenerate expired ones, so repeating this request cannot succeed. Pass a --date inside that window."},
		{"YEARLY", "2010", "Apple keeps YEARLY reports for ten years after they become available and does not regenerate expired ones, so repeating this request cannot succeed. Pass a --date inside that window."},
	} {
		t.Run(test.frequency, func(t *testing.T) {
			client, _ := newSalesReportErrorTestClient(t, http.StatusGone, "The requested report is no longer available.")
			args := []string{
				"analytics", "sales",
				"--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", test.frequency, "--date", test.date,
				"--output", filepath.Join(t.TempDir(), "gone.tsv.gz"),
			}

			_, _, runErr := runRootWithDeps(t, client, args...)
			if diag, ok := shared.DiagnosticFromError(runErr); !ok || diag.Code != shared.DiagnosticResourceNotFound || diag.Parameter != "--date" {
				t.Fatalf("diagnostic = %+v (ok=%v), want resource_not_found on --date; err=%v", diag, ok, runErr)
			}

			stdout, stderr, code := runWithDeps(t, client, append([]string{"--error-format", "json"}, args...)...)
			if code != 20 || stdout != "" {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want exit 20 and empty stdout", code, stdout, stderr)
			}
			var got struct {
				Error struct {
					Type       string `json:"type"`
					Hint       string `json:"hint"`
					HTTPStatus int    `json:"http_status"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &got); err != nil {
				t.Fatalf("parse JSON error %q: %v", stderr, err)
			}
			if got.Error.Type != "resource_not_found" || got.Error.HTTPStatus != http.StatusGone || got.Error.Hint != test.wantHint {
				t.Fatalf("error = %+v, want resource_not_found, 410 and hint %q", got.Error, test.wantHint)
			}
		})
	}
}

func TestAnalyticsSalesLocalOutputFailuresAreTyped(t *testing.T) {
	var report bytes.Buffer
	writer := gzip.NewWriter(&report)
	if _, err := writer.Write([]byte("Provider\tSKU\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		body      []byte
		output    func(t *testing.T, dir string) string
		extra     []string
		wantCode  shared.DiagnosticCode
		wantParam string
	}{
		{
			name: "symlinked output directory",
			body: report.Bytes(),
			output: func(t *testing.T, dir string) string {
				if err := os.Mkdir(filepath.Join(dir, "real"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")); err != nil {
					t.Skipf("symlink: %v", err)
				}
				return filepath.Join(dir, "link", "report.tsv.gz")
			},
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--output",
		},
		{
			name: "unwritable output directory",
			body: report.Bytes(),
			output: func(t *testing.T, dir string) string {
				if runtime.GOOS == "windows" || os.Geteuid() == 0 {
					t.Skip("directory permissions do not deny writes here")
				}
				readOnly := filepath.Join(dir, "read-only")
				if err := os.Mkdir(readOnly, 0o500); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(readOnly, "report.tsv.gz")
			},
			wantCode:  shared.DiagnosticFilePermissionDenied,
			wantParam: "--output",
		},
		{
			name:      "report that is not gzip",
			body:      []byte("Provider\tSKU\n"),
			output:    func(t *testing.T, dir string) string { return filepath.Join(dir, "report.tsv.gz") },
			extra:     []string{"--decompress"},
			wantCode:  shared.DiagnosticFileInvalidFormat,
			wantParam: "--decompress",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || req.URL.Path != "/v1/salesReports" {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				}
				w.Header().Set("Content-Type", "application/a-gzip")
				_, _ = w.Write(test.body)
			}))
			t.Cleanup(server.Close)

			args := append([]string{
				"analytics", "sales",
				"--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "DAILY", "--date", "2026-12-01",
				"--output", test.output(t, t.TempDir()),
			}, test.extra...)
			_, _, runErr := runRootWithDeps(t, stubServerClient(t, server), args...)
			if diag, ok := shared.DiagnosticFromError(runErr); !ok || diag.Code != test.wantCode || diag.Parameter != test.wantParam {
				t.Fatalf("diagnostic = %+v (ok=%v), want %s on %s; err=%v", diag, ok, test.wantCode, test.wantParam, runErr)
			}
			if !shared.IsValidationError(runErr) {
				t.Fatalf("error %v is not a validation failure", runErr)
			}
		})
	}
}
