package cmdtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestAnalyticsSalesAllowMissingReturnsStructuredResultWithoutFile(t *testing.T) {
	t.Run("no sales", func(t *testing.T) {
		assertSalesReportUnavailable(t, "SALES", "There were no sales for the date specified.", false)
	})
	t.Run("no pre-orders", func(t *testing.T) {
		assertSalesReportUnavailable(t, "PRE_ORDER", "There were no pre-orders for the date specified.", false)
	})
	t.Run("not published yet", func(t *testing.T) {
		assertSalesReportUnavailable(t, "SALES", "Report is not available yet. Daily reports for the Americas are available by 5 am Pacific Time.", false)
	})
	t.Run("not published yet with existing output file", func(t *testing.T) {
		assertSalesReportUnavailable(t, "SALES", "Report is not available yet. Daily reports for the Americas are available by 5 am Pacific Time.", true)
	})
}

func assertSalesReportUnavailable(t *testing.T, reportType, detail string, existing bool) {
	t.Helper()
	client, requestCount := newSalesReportNotFoundTestClient(t, detail)

	outputPath := filepath.Join(t.TempDir(), "missing.tsv.gz")
	if existing {
		if err := os.WriteFile(outputPath, []byte("saved"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stdout, stderr, runErr := runRootWithDeps(t, client,
		"analytics", "sales",
		"--vendor", "12345678",
		"--type", reportType,
		"--subtype", "SUMMARY",
		"--frequency", "DAILY",
		"--date", "2026-08-18",
		"--output", outputPath,
		"--output-format", "json",
		"--allow-missing",
	)
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	if *requestCount != 1 {
		t.Fatalf("request count = %d, want 1", *requestCount)
	}
	if existing {
		if data, err := os.ReadFile(outputPath); err != nil || string(data) != "saved" {
			t.Fatalf("existing output file = %q, %v; want unchanged", data, err)
		}
	} else if _, err := os.Stat(outputPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("output file stat error = %v, want not-exist", err)
	}

	var result struct {
		VendorNumber  string `json:"vendorNumber"`
		ReportType    string `json:"reportType"`
		ReportSubType string `json:"reportSubType"`
		Frequency     string `json:"frequency"`
		ReportDate    string `json:"reportDate"`
		Version       string `json:"version"`
		Available     *bool  `json:"available"`
		FilePath      string `json:"filePath"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse JSON output: %v; stdout=%q", err, stdout)
	}
	if result.Available == nil || *result.Available {
		t.Fatalf("available = %v, want false", result.Available)
	}
	if result.VendorNumber != "12345678" || result.ReportType != reportType || result.ReportSubType != "SUMMARY" || result.Frequency != "DAILY" || result.ReportDate != "2026-08-18" || result.Version != "1_0" {
		t.Fatalf("unexpected result metadata: %+v", result)
	}
	if result.FilePath != "" {
		t.Fatalf("filePath = %q, want empty", result.FilePath)
	}
}

func TestAnalyticsSalesMissingReportFailsByDefault(t *testing.T) {
	client, _ := newMissingSalesReportTestClient(t)

	outputPath := filepath.Join(t.TempDir(), "missing.tsv.gz")
	stdout, _, runErr := runRootWithDeps(t, client,
		"analytics", "sales",
		"--vendor", "12345678",
		"--type", "SALES",
		"--subtype", "SUMMARY",
		"--frequency", "DAILY",
		"--date", "2026-08-18",
		"--output", outputPath,
		"--output-format", "json",
	)
	if runErr == nil || !strings.Contains(runErr.Error(), "There were no sales for the date specified") {
		t.Fatalf("run error = %v, want missing-report API error", runErr)
	}
	if diag, ok := shared.DiagnosticFromError(runErr); !ok || diag.Code != shared.DiagnosticResourceNotFound || diag.Parameter != "" {
		t.Fatalf("diagnostic = %+v (ok=%v), want resource_not_found with empty parameter on zero sales", diag, ok)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if _, err := os.Stat(outputPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("output file stat error = %v, want not-exist", err)
	}

	_, _, futureErr := runRootWithDeps(t, client,
		"analytics", "sales",
		"--vendor", "12345678",
		"--type", "SALES",
		"--subtype", "SUMMARY",
		"--frequency", "DAILY",
		"--date", "2099-01-01",
		"--output", filepath.Join(t.TempDir(), "future.tsv.gz"),
		"--output-format", "json",
	)
	if diag, ok := shared.DiagnosticFromError(futureErr); !ok || diag.Code != shared.DiagnosticResourceNotFound || diag.Parameter != "--date" {
		t.Fatalf("diagnostic = %+v (ok=%v), want resource_not_found on --date for unpublished period", diag, ok)
	}
}

func TestAnalyticsSalesAllowMissingDoesNotSwallowUnrelatedNotFound(t *testing.T) {
	client, _ := newSalesReportNotFoundTestClient(t, "The requested vendor account was not found.")

	stdout, _, runErr := runRootWithDeps(t, client,
		"analytics", "sales",
		"--vendor", "12345678",
		"--type", "SALES",
		"--subtype", "SUMMARY",
		"--frequency", "DAILY",
		"--date", "2026-08-18",
		"--output-format", "json",
		"--allow-missing",
	)
	if runErr == nil || !strings.Contains(runErr.Error(), "requested vendor account was not found") {
		t.Fatalf("run error = %v, want unrelated not-found error", runErr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
}

func TestAnalyticsSalesJSONReportFailureHints(t *testing.T) {
	for _, test := range []struct {
		name   string
		detail string
		hint   string
	}{
		{"no sales", "There were no sales for the date specified. private-detail", "no sales"},
		{"unavailable", "Report is not available yet. private-detail", "daily reports appear the day after, weekly reports on the Monday after the week, monthly reports five days after the month ends and yearly reports six days after the year ends, by about 8 a.m. Pacific"},
		{"unrelated", "The requested vendor was not found. private-detail", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, requests := newSalesReportNotFoundTestClient(t, test.detail)
			output := filepath.Join(t.TempDir(), "report.tsv.gz")
			stdout, stderr, code := runWithDeps(t, client, "--error-format=json", "analytics", "sales",
				"--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "DAILY", "--date", "2026-08-18", "--output", output)
			if code != cmd.ExitNotFound || stdout != "" || *requests != 1 {
				t.Fatalf("exit=%d stdout=%q stderr=%q requests=%d", code, stdout, stderr, *requests)
			}
			if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("output stat error = %v, want not-exist", err)
			}
			var envelope struct {
				Error struct {
					Type       string `json:"type"`
					HTTPStatus int    `json:"http_status"`
					Hint       string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("decode stderr %q: %v", stderr, err)
			}
			if envelope.Error.Type != "resource_not_found" || envelope.Error.HTTPStatus != http.StatusNotFound || strings.Contains(stderr, "12345678") || strings.Contains(stderr, "private-detail") {
				t.Fatalf("unexpected JSON error: %s", stderr)
			}
			hint := envelope.Error.Hint
			if test.hint == "" {
				if strings.Contains(hint, "--allow-missing") {
					t.Fatalf("unrelated 404 gave unavailable-report guidance: %s", hint)
				}
			} else if !strings.Contains(hint, test.hint) || !strings.Contains(hint, "--allow-missing") || !strings.Contains(hint, "available=false") {
				t.Fatalf("missing sales availability guidance: %s", hint)
			}
		})
	}
}

func TestAnalyticsSalesJSONReportFailureHintUsesPublishSchedule(t *testing.T) {
	for _, test := range []struct {
		name        string
		date        string
		wantNoSales bool
	}{
		{name: "published period", date: "2026-11-01", wantNoSales: true},
		{name: "pre-publication period", date: "2026-11-22"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, _ := newSalesReportNotFoundTestClient(t, "There were no sales for the date specified.")
			d, stdoutBuf, stderrBuf := newTestDeps(t, client)
			d.Now = func() time.Time { return time.Date(2026, 11, 23, 3, 0, 0, 0, time.UTC) }
			outputPath := filepath.Join(t.TempDir(), "report.tsv.gz")
			code := cmd.RunWithDeps([]string{
				"--error-format", "json",
				"analytics", "sales",
				"--vendor", "12345678",
				"--type", "SALES",
				"--subtype", "SUMMARY",
				"--frequency", "DAILY",
				"--date", test.date,
				"--output", outputPath,
			}, "1.2.3", d)
			if code != cmd.ExitNotFound {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, cmd.ExitNotFound, stderrBuf.String())
			}
			if stdoutBuf.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdoutBuf.String())
			}
			var envelope struct {
				Error struct {
					Hint string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal(stderrBuf.Bytes(), &envelope); err != nil {
				t.Fatalf("decode stderr %q: %v", stderrBuf.String(), err)
			}
			if gotNoSales := strings.Contains(envelope.Error.Hint, "no sales"); gotNoSales != test.wantNoSales {
				t.Fatalf("hint = %q, no-sales classification = %t, want %t", envelope.Error.Hint, gotNoSales, test.wantNoSales)
			}
			if !test.wantNoSales && !strings.Contains(envelope.Error.Hint, "not available yet") {
				t.Fatalf("hint = %q, want pre-publication guidance", envelope.Error.Hint)
			}
		})
	}
}

func TestAnalyticsSalesReportFailureHints(t *testing.T) {
	const (
		noSales      = "There were no sales for the date specified."
		notPublished = "Report is not available yet. Daily reports for the Americas are available by 5 am Pacific Time."
	)
	// 2026-11-23 03:00 UTC is 2026-11-22 19:00 Pacific: Apple has published
	// the DAILY report for 2026-11-21 but not the one for 2026-11-22.
	now := time.Date(2026, 11, 23, 3, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		status    int
		detail    string
		frequency string
		date      string
		extraArgs []string
		wantCode  int
		wantHint  string
	}{
		{
			name:      "no sales in a published day",
			status:    http.StatusNotFound,
			detail:    noSales,
			frequency: "DAILY",
			date:      "2026-11-01",
			wantCode:  cmd.ExitNotFound,
			wantHint:  "Apple publishes no DAILY report for a period without sales, so 2026-11-01 had no sales (for example, it is before the first sale); count it as zero, re-running will not change it. When looping over dates, add --allow-missing to get available=false with exit 0 for such periods.",
		},
		{
			name:      "month that has not been published",
			status:    http.StatusNotFound,
			detail:    noSales,
			frequency: "MONTHLY",
			date:      "2026-11",
			extraArgs: []string{"--decompress"},
			wantCode:  cmd.ExitNotFound,
			wantHint:  "Apple has not published the MONTHLY report for 2026-11 yet: MONTHLY reports appear five days after the month ends, by about 8 a.m. Pacific, so this one should appear on 2026-12-05. The latest MONTHLY report that should be published is 2026-10: asc analytics sales --vendor 12345678 --type SALES --subtype SUMMARY --frequency MONTHLY --date 2026-10 --decompress",
		},
		{
			name:      "today has not been published",
			status:    http.StatusNotFound,
			detail:    notPublished,
			frequency: "DAILY",
			date:      "2026-11-22",
			wantCode:  cmd.ExitNotFound,
			wantHint:  "Apple has not published the DAILY report for 2026-11-22 yet: DAILY reports appear the day after, by about 8 a.m. Pacific, so this one should appear on 2026-11-23. The latest DAILY report that should be published is 2026-11-21: asc analytics sales --vendor 12345678 --type SALES --subtype SUMMARY --frequency DAILY --date 2026-11-21",
		},
		{
			name:      "week that has not ended",
			status:    http.StatusNotFound,
			detail:    noSales,
			frequency: "WEEKLY",
			date:      "2026-11-16",
			wantCode:  cmd.ExitNotFound,
			wantHint:  "Apple has not published the WEEKLY report for 2026-11-22 yet: WEEKLY reports appear on the Monday after the week, by about 8 a.m. Pacific, so this one should appear on 2026-11-23. The latest WEEKLY report that should be published is 2026-11-15: asc analytics sales --vendor 12345678 --type SALES --subtype SUMMARY --frequency WEEKLY --date 2026-11-15",
		},
		{
			name:      "year that has not ended",
			status:    http.StatusNotFound,
			detail:    noSales,
			frequency: "YEARLY",
			date:      "2026",
			wantCode:  cmd.ExitNotFound,
			wantHint:  "Apple has not published the YEARLY report for 2026 yet: YEARLY reports appear six days after the year ends, by about 8 a.m. Pacific, so this one should appear on 2027-01-06. The latest YEARLY report that should be published is 2025: asc analytics sales --vendor 12345678 --type SALES --subtype SUMMARY --frequency YEARLY --date 2025",
		},
		{
			name:      "published day that Apple is late with",
			status:    http.StatusNotFound,
			detail:    notPublished,
			frequency: "DAILY",
			date:      "2026-11-21",
			wantCode:  cmd.ExitNotFound,
			wantHint:  "Apple has not published the DAILY report for 2026-11-21 yet, although it is usually out by now; re-running will not help until it is. The period before is 2026-11-20: asc analytics sales --vendor 12345678 --type SALES --subtype SUMMARY --frequency DAILY --date 2026-11-20, or add --allow-missing to get available=false instead of an error.",
		},
		{
			name:      "vendor number of another team",
			status:    http.StatusInternalServerError,
			detail:    "An unexpected error occurred on the server side.",
			frequency: "DAILY",
			date:      "2026-11-01",
			wantCode:  cmd.ExitHTTPInternalServer,
			wantHint:  "App Store Connect also answers this way when --vendor is not a vendor number of this API key's team. Check it first: the vendor number is below the legal entity name in the Reports section of App Store Connect, and the API cannot look it up. If it is right, check Apple's service health with `asc system-status --service \"App Store Connect\"`.",
		},
		{
			name:      "server error for a month that has not ended",
			status:    http.StatusInternalServerError,
			detail:    "An unexpected error occurred on the server side.",
			frequency: "MONTHLY",
			date:      "2026-11",
			wantCode:  cmd.ExitHTTPInternalServer,
			wantHint:  "App Store Connect also answers this way when --vendor is not a vendor number of this API key's team. Check it first: the vendor number is below the legal entity name in the Reports section of App Store Connect, and the API cannot look it up. If it is right, check Apple's service health with `asc system-status --service \"App Store Connect\"`. Apple has not published the MONTHLY report for 2026-11 yet: MONTHLY reports appear five days after the month ends, by about 8 a.m. Pacific, so this one should appear on 2026-12-05. The latest MONTHLY report that should be published is 2026-10: asc analytics sales --vendor 12345678 --type SALES --subtype SUMMARY --frequency MONTHLY --date 2026-10",
		},
		{
			name:      "malformed vendor number",
			status:    http.StatusBadRequest,
			detail:    "Invalid vendor number specified. Try again.",
			frequency: "DAILY",
			date:      "2026-11-01",
			wantCode:  cmd.ExitHTTPBadRequest,
			wantHint:  "Check --vendor: the vendor number is below the legal entity name in the Reports section of App Store Connect, and the API cannot look it up. Apple also answers this way for a report type that this vendor does not have, such as NEWSSTAND.",
		},
		{
			name:      "unrelated not found",
			status:    http.StatusNotFound,
			detail:    "The requested vendor account was not found.",
			frequency: "DAILY",
			date:      "2026-11-01",
			wantCode:  cmd.ExitNotFound,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_MAX_RETRIES", "0")
			client, _ := newSalesReportErrorTestClient(t, test.status, test.detail)
			outputPath := filepath.Join(t.TempDir(), "report.tsv.gz")
			args := []string{
				"analytics", "sales",
				"--vendor", "12345678",
				"--type", "SALES",
				"--subtype", "SUMMARY",
				"--frequency", test.frequency,
				"--date", test.date,
				"--output", outputPath,
				"--output-format", "json",
			}
			args = append(args, test.extraArgs...)

			d, stdoutBuf, stderrBuf := newTestDeps(t, client)
			d.Now = func() time.Time { return now }
			code := cmd.RunWithDeps(args, "1.2.3", d)
			stdout, stderr := stdoutBuf.String(), stderrBuf.String()
			if code != test.wantCode {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, test.wantCode, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, test.detail) {
				t.Fatalf("stderr = %q, want Apple's detail %q", stderr, test.detail)
			}
			if test.wantHint == "" && strings.Contains(stderr, "Hint:") {
				t.Fatalf("stderr = %q, want no hint", stderr)
			}
			if want := "Hint: " + test.wantHint + "\n"; test.wantHint != "" && (!strings.HasSuffix(stderr, want) || strings.Count(stderr, "Hint:") != 1) {
				t.Fatalf("stderr = %q, want one hint line %q", stderr, want)
			}
			if _, err := os.Stat(outputPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("output file stat error = %v, want not-exist", err)
			}
		})
	}
}

func TestAnalyticsSalesWithoutDateDownloadsTheLatestPublishedDay(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	var dates []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		date := req.URL.Query().Get("filter[reportDate]")
		dates = append(dates, date)
		if date == "" {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The request expected results but none were found","detail":"Report is not available yet. Daily reports for the Americas are available by 5 am Pacific Time."}]}`)
			return
		}
		fmt.Fprint(w, "report")
	}))
	t.Cleanup(server.Close)
	for _, test := range []struct {
		now  time.Time
		want string
	}{
		{time.Date(2026, 12, 28, 0, 11, 0, 0, time.UTC), "2026-12-26"}, // 16:11 PST on 2026-12-27
		{time.Date(2026, 7, 6, 15, 30, 0, 0, time.UTC), "2026-07-05"},  // 08:30 PDT on 2026-07-06
	} {
		dates = nil
		d, stdout, stderr := newTestDeps(t, stubServerClient(t, server))
		d.Now = func() time.Time { return test.now }
		code := cmd.RunWithDeps([]string{
			"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "DAILY",
			"--output", filepath.Join(t.TempDir(), "report.tsv.gz"), "--output-format", "json",
		}, "1.2.3", d)
		if code != cmd.ExitSuccess || strings.Join(dates, ",") != ","+test.want || !strings.Contains(stdout.String(), `"reportDate":"`+test.want+`"`) || !strings.Contains(stderr.String(), "reading the report for "+test.want) {
			t.Fatalf("exit = %d, requested dates = %q, stdout = %q, stderr = %q; want the %s report", code, dates, stdout, stderr, test.want)
		}
	}
}

func newMissingSalesReportTestClient(t *testing.T) (func() (*asc.Client, error), *int) {
	return newSalesReportNotFoundTestClient(t, "There were no sales for the date specified.")
}

func newSalesReportNotFoundTestClient(t *testing.T, detail string) (func() (*asc.Client, error), *int) {
	t.Helper()
	return newSalesReportErrorTestClient(t, http.StatusNotFound, detail)
}

func newSalesReportErrorTestClient(t *testing.T, status int, detail string) (func() (*asc.Client, error), *int) {
	t.Helper()
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requestCount++
		if req.Method != http.MethodGet || req.URL.Path != "/v1/salesReports" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"errors":[{"status":"%d","code":"%s","title":"%s","detail":"%s"}]}`, status, strings.ToUpper(strings.ReplaceAll(http.StatusText(status), " ", "_")), http.StatusText(status), detail)
	}))
	t.Cleanup(server.Close)
	return stubServerClient(t, server), &requestCount
}
