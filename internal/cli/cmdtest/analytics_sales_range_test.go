package cmdtest

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const (
	salesRangeNoSales      = "There were no sales for the date specified."
	salesRangeNotPublished = "Report is not available yet. Daily reports for the Americas are available by 5 am Pacific Time."
)

// salesRangeFake answers /v1/salesReports with a gzip report that names its
// date, unless answers holds a scripted response for that date.
type salesRangeFake struct {
	answers map[string]func(http.ResponseWriter)
	now     time.Time
	dates   []string
	waits   []time.Duration
}

func salesRangeError(status int, detail string, headers ...string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		for i := 0; i < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"errors":[{"status":"%d","code":"ERROR","title":"Error","detail":%q}]}`, status, detail)
	}
}

func salesRangeGzip(t *testing.T, content string) []byte {
	t.Helper()
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

// run downloads a range at f.now, by default 2026-11-23 19:00 Pacific, and returns the dates
// requested, each report's status by date, stderr, and the exit code.
func (f *salesRangeFake) run(t *testing.T, args ...string) ([]string, map[string]string, string, int) {
	t.Helper()
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		date := req.URL.Query().Get("filter[reportDate]")
		if req.Method != http.MethodGet || req.URL.Path != "/v1/salesReports" || req.URL.Query().Get("filter[vendorNumber]") != "12345678" {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL)
		}
		f.dates = append(f.dates, date)
		if answer := f.answers[date]; answer != nil {
			answer(w)
			return
		}
		w.Header().Set("Content-Type", "application/a-gzip")
		_, _ = w.Write(salesRangeGzip(t, "report "+date))
	}))
	defer server.Close()

	f.dates = nil
	d, stdout, stderr := newTestDeps(t, stubServerClient(t, server))
	now := f.now
	if now.IsZero() {
		now = time.Date(2026, 11, 24, 3, 0, 0, 0, time.UTC)
	}
	d.Now = func() time.Time { return now }
	d.After = func(wait time.Duration) <-chan time.Time {
		f.waits = append(f.waits, wait)
		fired := make(chan time.Time, 1)
		fired <- time.Time{}
		return fired
	}
	args = append([]string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--output-format", "json"}, args...)
	code := cmd.RunWithDeps(args, "1.2.3", d)

	statuses := map[string]string{}
	if stdout.Len() > 0 {
		var receipt asc.SalesReportRangeResult
		if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil {
			t.Fatalf("decode receipt %q: %v", stdout, err)
		}
		for _, report := range receipt.Reports {
			statuses[report.ReportDate] = report.Status
			for _, path := range []string{report.FilePath, report.DecompressedPath} {
				if path == "" {
					continue
				}
				if _, err := os.Stat(path); err != nil {
					t.Errorf("receipt names a file that is not there: %v", err)
				}
			}
		}
	}
	return f.dates, statuses, stderr.String(), code
}

func assertSalesRangeFiles(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	got := []string{}
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	if !slices.Equal(got, want) {
		t.Fatalf("files = %q, want %q", got, want)
	}
}

func assertSalesRangeStatuses(t *testing.T, got map[string]string, want ...string) {
	t.Helper()
	wanted := map[string]string{}
	for i := 0; i < len(want); i += 2 {
		wanted[want[i]] = want[i+1]
	}
	if fmt.Sprint(got) != fmt.Sprint(wanted) {
		t.Fatalf("statuses = %v, want %v", got, wanted)
	}
}

func TestAnalyticsSalesRangeStopsAndResumes(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	dir := filepath.Join(t.TempDir(), "sales", "daily")
	args := []string{"--frequency", "DAILY", "--since", "2026-11-19", "--until", "2026-11-23", "--output-dir", dir}
	truncated := func(w http.ResponseWriter) {
		body := salesRangeGzip(t, "report")
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		_, _ = w.Write(body[:len(body)/2])
	}
	fake := &salesRangeFake{answers: map[string]func(http.ResponseWriter){
		"2026-11-20": salesRangeError(http.StatusNotFound, salesRangeNoSales),
		"2026-11-21": truncated,
		"2026-11-23": salesRangeError(http.StatusNotFound, salesRangeNotPublished),
	}}

	dates, statuses, stderr, code := fake.run(t, args...)
	if code != cmd.ExitError || !strings.Contains(stderr, "Error: analytics sales: 2026-11-21: ") || !strings.Contains(stderr, "--since 2026-11-21 --until 2026-11-23 to continue") {
		t.Fatalf("interrupted run: code=%d stderr=%q", code, stderr)
	}
	if want := []string{"2026-11-19", "2026-11-20", "2026-11-21"}; !slices.Equal(dates, want) {
		t.Fatalf("requested %q, want %q", dates, want)
	}
	assertSalesRangeStatuses(t, statuses, "2026-11-19", "downloaded", "2026-11-20", "noSales", "2026-11-21", "missing", "2026-11-22", "missing", "2026-11-23", "missing")
	assertSalesRangeFiles(t, dir, "sales_report_2026-11-19_SALES.tsv.gz")

	// An unrelated 404 is not a date without a report.
	fake.answers["2026-11-21"] = salesRangeError(http.StatusNotFound, "The requested vendor account was not found.")
	if _, statuses, stderr, code = fake.run(t, args...); code != cmd.ExitNotFound || statuses["2026-11-21"] != "missing" {
		t.Fatalf("unrelated 404: code=%d statuses=%v stderr=%q", code, statuses, stderr)
	}

	// An empty answer is not a report, and saving it would block the next run.
	fake.answers["2026-11-21"] = func(w http.ResponseWriter) { w.WriteHeader(http.StatusOK) }
	if _, statuses, stderr, code = fake.run(t, args...); code == cmd.ExitSuccess || statuses["2026-11-21"] != "missing" || !strings.Contains(stderr, "empty report") {
		t.Fatalf("empty report: code=%d statuses=%v stderr=%q", code, statuses, stderr)
	}
	assertSalesRangeFiles(t, dir, "sales_report_2026-11-19_SALES.tsv.gz")

	delete(fake.answers, "2026-11-21")
	saved := filepath.Join(dir, "sales_report_2026-11-19_SALES.tsv.gz")
	before, err := os.Stat(saved)
	if err != nil {
		t.Fatal(err)
	}
	dates, statuses, stderr, code = fake.run(t, append(args, "--decompress")...)
	if code != cmd.ExitSuccess || !strings.Contains(stderr, "a later run may find them: 2026-11-23.") {
		t.Fatalf("resumed run: code=%d stderr=%q", code, stderr)
	}
	if slices.Contains(dates, "2026-11-19") {
		t.Fatalf("requested %q again, want the saved report kept", dates)
	}
	assertSalesRangeStatuses(t, statuses, "2026-11-19", "existing", "2026-11-20", "noSales", "2026-11-21", "downloaded", "2026-11-22", "downloaded", "2026-11-23", "unavailable")
	assertSalesRangeFiles(t, dir,
		"sales_report_2026-11-19_SALES.tsv", "sales_report_2026-11-19_SALES.tsv.gz",
		"sales_report_2026-11-21_SALES.tsv", "sales_report_2026-11-21_SALES.tsv.gz",
		"sales_report_2026-11-22_SALES.tsv", "sales_report_2026-11-22_SALES.tsv.gz")
	if after, err := os.Stat(saved); err != nil || !os.SameFile(before, after) {
		t.Fatalf("saved report was replaced: %v", err)
	}
	if content, err := os.ReadFile(filepath.Join(dir, "sales_report_2026-11-19_SALES.tsv")); err != nil || string(content) != "report 2026-11-19" {
		t.Fatalf("decompressed report = %q, %v", content, err)
	}
}

func TestAnalyticsSalesRangeRateLimits(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	args := []string{"--frequency", "DAILY", "--since", "2026-11-20", "--until", "2026-11-22"}

	dir := t.TempDir()
	rejected := 0
	fake := &salesRangeFake{}
	fake.answers = map[string]func(http.ResponseWriter){"2026-11-21": func(w http.ResponseWriter) {
		if rejected++; rejected == 3 {
			delete(fake.answers, "2026-11-21")
		}
		salesRangeError(http.StatusTooManyRequests, "Slow down.")(w)
	}}
	if _, _, stderr, code := fake.run(t, append(args, "--output-dir", dir)...); code != cmd.ExitSuccess || !slices.Equal(fake.waits, []time.Duration{30 * time.Second}) {
		t.Fatalf("short limit: code=%d waits=%v stderr=%q", code, fake.waits, stderr)
	}

	dir = t.TempDir()
	fake = &salesRangeFake{answers: map[string]func(http.ResponseWriter){
		"2026-11-21": salesRangeError(http.StatusTooManyRequests, "Hourly limit.", "X-Rate-Limit", "user-hour-lim:3600;user-hour-rem:0;"),
	}}
	dates, statuses, stderr, code := fake.run(t, append(args, "--output-dir", dir)...)
	if code == cmd.ExitSuccess || len(fake.waits) != 0 || !slices.Equal(dates, []string{"2026-11-20", "2026-11-21"}) || !strings.Contains(stderr, "hourly request limit") {
		t.Fatalf("hourly limit: code=%d waits=%v dates=%q stderr=%q", code, fake.waits, dates, stderr)
	}
	assertSalesRangeStatuses(t, statuses, "2026-11-20", "downloaded", "2026-11-21", "missing", "2026-11-22", "missing")
}

func TestAnalyticsSalesRangeUsesEachFrequencysDates(t *testing.T) {
	for _, test := range []struct {
		frequency, since, until, status string
		want                            []string
	}{
		{"DAILY", "2d", "", "noSales", []string{"2026-11-21", "2026-11-22"}},
		{"WEEKLY", "2026-11-02", "", "noSales", []string{"2026-11-08", "2026-11-15", "2026-11-22"}},
		{"MONTHLY", "2025-12", "2026-02", "unavailable", []string{"2025-12", "2026-01", "2026-02"}},
		{"YEARLY", "2024", "", "unavailable", []string{"2024", "2025"}},
	} {
		t.Run(test.frequency, func(t *testing.T) {
			fake := &salesRangeFake{answers: map[string]func(http.ResponseWriter){}}
			for _, date := range test.want {
				fake.answers[date] = salesRangeError(http.StatusNotFound, salesRangeNoSales)
			}
			dir := filepath.Join(t.TempDir(), "reports")
			args := []string{"--frequency", test.frequency, "--since", test.since, "--output-dir", dir}
			if test.until != "" {
				args = append(args, "--until", test.until)
			}
			dates, statuses, stderr, code := fake.run(t, args...)
			if code != cmd.ExitSuccess || !slices.Equal(dates, test.want) || !strings.Contains(stderr, "no files were saved") {
				t.Fatalf("code=%d dates=%q stderr=%q, want %q and a note that nothing was saved", code, dates, stderr, test.want)
			}
			for date, status := range statuses {
				if status != test.status {
					t.Errorf("%s = %s, want %s", date, status, test.status)
				}
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("output directory stat = %v, want not created", err)
			}
		})
	}
}

func TestAnalyticsSalesRangeCountsDaysBeforeTheDailyReportIsOut(t *testing.T) {
	// 05:00 Pacific on 2026-11-23: the report for 2026-11-22 is due at 08:00.
	fake := &salesRangeFake{now: time.Date(2026, 11, 23, 13, 0, 0, 0, time.UTC)}
	dates, _, stderr, code := fake.run(t, "--frequency", "DAILY", "--since", "1d", "--output-dir", t.TempDir())
	if code != cmd.ExitSuccess || !slices.Equal(dates, []string{"2026-11-21"}) {
		t.Fatalf("code=%d dates=%q stderr=%q, want the latest published day", code, dates, stderr)
	}
}

func TestAnalyticsSalesRangeExpiredReportNamesSince(t *testing.T) {
	fake := &salesRangeFake{answers: map[string]func(http.ResponseWriter){
		"2024-01-01": salesRangeError(http.StatusGone, "The requested report is no longer available."),
	}}
	_, _, stderr, code := fake.run(t, "--frequency", "DAILY", "--since", "2024-01-01", "--until", "2024-01-02", "--output-dir", t.TempDir())
	if code == cmd.ExitSuccess || !strings.Contains(stderr, "Pass a --since inside that window.") || strings.Contains(stderr, "to continue") {
		t.Fatalf("code=%d stderr=%q, want the retention window and no advice to rerun", code, stderr)
	}
}

func TestAnalyticsSalesRangeRefusesSymlinkedReport(t *testing.T) {
	dir, target := t.TempDir(), filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Symlink(target, filepath.Join(dir, "sales_report_2026-11-20_SALES.tsv.gz")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	fake := &salesRangeFake{}
	dates, _, stderr, code := fake.run(t, "--frequency", "DAILY", "--since", "2026-11-20", "--until", "2026-11-20", "--output-dir", dir)
	if code == cmd.ExitSuccess || len(dates) != 0 || !strings.Contains(stderr, "symlink") {
		t.Fatalf("code=%d dates=%q stderr=%q, want a refusal before any request", code, dates, stderr)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("symlink target stat = %v, want not created", err)
	}
}

func TestAnalyticsSalesRangeKeepsLocalFilesConsistent(t *testing.T) {
	dir := t.TempDir()
	args := []string{"--frequency", "DAILY", "--since", "2026-11-20", "--until", "2026-11-20", "--output-dir", dir}
	fake := &salesRangeFake{}
	saved := filepath.Join(dir, "sales_report_2026-11-20_SALES.tsv.gz")

	for _, test := range []struct{ name, content, want string }{
		{"sales_report_2026-11-20_SALES.tsv", "other", "exists without"},
		{filepath.Base(saved), "", "is empty"},
	} {
		path := filepath.Join(dir, test.name)
		if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if dates, _, stderr, code := fake.run(t, args...); code == cmd.ExitSuccess || len(dates) != 0 || !strings.Contains(stderr, test.want) {
			t.Fatalf("%s: code=%d dates=%q stderr=%q, want a refusal before any request", test.name, code, dates, stderr)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}

	// Decompressing saved reports sends no request that would notice Ctrl-C.
	if err := os.WriteFile(saved, salesRangeGzip(t, "report"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, stdout, _ := newTestDeps(t, nil)
	args = append([]string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--decompress"}, args...)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, ctx := range []context.Context{canceled, canceledWhileWriting{t.Context(), dir}} {
		stdout.Reset()
		root := cmd.RootCommandForArgs("1.2.3", d, args)
		if err := root.Parse(args); err != nil {
			t.Fatal(err)
		}
		if err := root.Run(ctx); !errors.Is(err, context.Canceled) || !strings.Contains(stdout.String(), `"status":"missing"`) {
			t.Fatalf("canceled run: err=%v stdout=%q", err, stdout)
		}
		assertSalesRangeFiles(t, dir, "sales_report_2026-11-20_SALES.tsv.gz")
	}
}

// A body whose first read fails is not a whole report, even when that read also
// returns bytes and the body ends right after.
func TestAnalyticsSalesRangeKeepsFirstReadError(t *testing.T) {
	for _, data := range []string{"", "partial"} {
		t.Run(data, func(t *testing.T) {
			dir := t.TempDir()
			d, _, stderr := newTestDeps(t, stubClient(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(&failsOnce{data: data})}, nil
			})))
			code := cmd.RunWithDeps([]string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "DAILY", "--since", "2026-11-20", "--until", "2026-11-20", "--output-dir", dir}, "1.2.3", d)
			if code == cmd.ExitSuccess || !strings.Contains(stderr.String(), "connection reset") || strings.Contains(stderr.String(), "empty report") {
				t.Fatalf("code=%d stderr=%q, want the read error", code, stderr)
			}
			assertSalesRangeFiles(t, dir)
		})
	}
}

// failsOnce returns data and an error from its first read and io.EOF after it.
type failsOnce struct {
	data   string
	failed bool
}

func (r *failsOnce) Read(p []byte) (int, error) {
	if r.failed {
		return 0, io.EOF
	}
	r.failed = true
	return copy(p, r.data), errors.New("connection reset")
}

// canceledWhileWriting is canceled once dir holds a second file, which is the
// unfinished decompressed copy.
type canceledWhileWriting struct {
	context.Context
	dir string
}

func (c canceledWhileWriting) Err() error {
	if entries, err := os.ReadDir(c.dir); err != nil || len(entries) > 1 {
		return context.Canceled
	}
	return nil
}

func TestAnalyticsSalesRangeValidation(t *testing.T) {
	for _, test := range []struct {
		name  string
		args  []string
		want  string
		param string
		code  shared.DiagnosticCode
	}{
		{"end before start", []string{"--frequency", "DAILY", "--since", "2026-11-10", "--until", "2026-11-09", "--output-dir", "r"}, "--until 2026-11-09 must not be before --since 2026-11-10", "--until", shared.DiagnosticInvalidInput},
		{"future day", []string{"--frequency", "DAILY", "--since", "2026-11-10", "--until", "2026-11-24", "--output-dir", "r"}, "--until 2026-11-24 is in the future", "--until", shared.DiagnosticInvalidInput},
		{"unfinished week", []string{"--frequency", "WEEKLY", "--since", "2026-11-02", "--until", "2026-11-23", "--output-dir", "r"}, "--until 2026-11-29 is in the future", "--until", shared.DiagnosticInvalidInput},
		{"unfinished month", []string{"--frequency", "MONTHLY", "--since", "2026-11", "--output-dir", "r"}, "--since 2026-11 is in the future", "--since", shared.DiagnosticInvalidInput},
		{"unpublished start", []string{"--frequency", "DAILY", "--since", "2026-11-23", "--output-dir", "r"}, "is after the latest published DAILY report, 2026-11-22", "--since", shared.DiagnosticInvalidInput},
		{"week from a Wednesday", []string{"--frequency", "WEEKLY", "--since", "2026-11-04", "--output-dir", "r"}, "--since 2026-11-04 is a Wednesday", "--since", shared.DiagnosticInvalidInput},
		{"day in a month range", []string{"--frequency", "MONTHLY", "--since", "2026-01-15", "--output-dir", "r"}, "--since must be in YYYY-MM format", "--since", shared.DiagnosticInvalidInput},
		{"date with a range", []string{"--frequency", "DAILY", "--since", "2026-11-10", "--date", "2026-11-10", "--output-dir", "r"}, "--date cannot be combined", "--date", shared.DiagnosticConflictingInput},
		{"allow-missing with a range", []string{"--frequency", "DAILY", "--since", "2026-11-10", "--allow-missing=false", "--output-dir", "r"}, "--allow-missing cannot be combined", "--allow-missing", shared.DiagnosticConflictingInput},
		{"output with a range", []string{"--frequency", "DAILY", "--since", "2026-11-10", "--output", "r.gz", "--output-dir", "r"}, "--output cannot be combined", "--output", shared.DiagnosticConflictingInput},
		{"directory without a range", []string{"--frequency", "DAILY", "--output-dir", "r"}, "--since is required", "--since", shared.DiagnosticRequiredInputMissing},
		{"range without a directory", []string{"--frequency", "DAILY", "--since", "2026-11-10"}, "--output-dir is required", "--output-dir", shared.DiagnosticRequiredInputMissing},
		{"blank end", []string{"--frequency", "DAILY", "--since", "2026-11-10", "--until", "", "--output-dir", "r"}, "--until must not be empty", "--until", shared.DiagnosticInvalidInput},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, stdout, stderr := newTestDeps(t, func() (*asc.Client, error) {
				t.Error("invalid flags requested an authenticated client")
				return nil, nil
			})
			d.Now = func() time.Time { return time.Date(2026, 11, 24, 3, 0, 0, 0, time.UTC) }
			args := append([]string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY"}, test.args...)
			root := cmd.RootCommandForArgs("1.2.3", d, args)
			if err := root.Parse(args); err != nil {
				t.Fatal(err)
			}
			err := root.Run(t.Context())
			if diag, ok := shared.DiagnosticFromError(err); !ok || diag.Code != test.code || diag.Parameter != test.param {
				t.Fatalf("diagnostic = %+v (ok=%v), want %s on %s", diag, ok, test.code, test.param)
			}
			if code := cmd.ExitCodeFromError(err); code != cmd.ExitUsage || stdout.Len() != 0 || !strings.Contains(stderr.String(), test.want) {
				t.Fatalf("code=%d stdout=%q stderr=%q, want usage error %q", code, stdout, stderr, test.want)
			}
		})
	}
}
