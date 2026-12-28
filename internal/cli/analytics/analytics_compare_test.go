package analytics

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"io"
	"math/big"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/insights"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestAnalyticsCompareValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_VENDOR_NUMBER", "")
	t.Setenv("ASC_ANALYTICS_VENDOR_NUMBER", "")

	tests := []struct {
		name      string
		args      []string
		wantErr   string
		wantParam string
		wantHint  string
	}{
		{
			name:    "missing source",
			args:    []string{"analytics", "compare", "--app", "123", "--from", "2026-01-01", "--to", "2026-02-01", "--frequency", "DAILY"},
			wantErr: "--source is required",
		},
		{
			name:    "invalid source",
			args:    []string{"analytics", "compare", "--source", "invalid", "--app", "123", "--from", "2026-01-01", "--to", "2026-02-01", "--frequency", "DAILY"},
			wantErr: "--source must be sales",
		},
		{
			name:    "missing app",
			args:    []string{"analytics", "compare", "--source", "sales", "--vendor", "V", "--from", "2026-01-01", "--to", "2026-02-01", "--frequency", "DAILY"},
			wantErr: "--app is required",
		},
		{
			name:    "missing vendor",
			args:    []string{"analytics", "compare", "--source", "sales", "--app", "123", "--from", "2026-01-01", "--to", "2026-02-01", "--frequency", "DAILY"},
			wantErr: "--vendor is required",
		},
		{
			name:    "missing from",
			args:    []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--to", "2026-02-01", "--frequency", "DAILY"},
			wantErr: "--from is required",
		},
		{
			name:    "missing to",
			args:    []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--from", "2026-01-01", "--frequency", "DAILY"},
			wantErr: "--to is required",
		},
		{
			name:    "missing frequency",
			args:    []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--from", "2026-01-01", "--to", "2026-02-01"},
			wantErr: "--frequency is required",
		},
		{
			name:    "invalid frequency",
			args:    []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--from", "2026-01-01", "--to", "2026-02-01", "--frequency", "BIWEEKLY"},
			wantErr: "--frequency must be",
		},
		{
			name:    "sales-only report type",
			args:    []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--from", "2026-01-01", "--to", "2026-02-01", "--frequency", "DAILY", "--type", "WIN_BACK_ELIGIBILITY"},
			wantErr: "--type for analytics compare must be",
		},
		{
			name:    "report type without the compared columns",
			args:    []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--from", "2026-01-01", "--to", "2026-02-01", "--frequency", "DAILY", "--type", "SUBSCRIPTION"},
			wantErr: "--type for analytics compare must be SALES, PRE_ORDER, or NEWSSTAND",
		},
		{
			name:    "sales-only report subtype",
			args:    []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--from", "2026-01-01", "--to", "2026-02-01", "--frequency", "DAILY", "--subtype", "SUMMARY_CHANNEL"},
			wantErr: "--subtype for analytics compare must be",
		},
		{
			name:    "currency breakdown requires summary sales reports",
			args:    []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--from", "2026-01-01", "--to", "2026-02-01", "--frequency", "DAILY", "--type", "PRE_ORDER", "--by-currency"},
			wantErr: "--by-currency requires --type SALES and --subtype SUMMARY",
		},
		{
			name:      "invalid weekly comparison boundary",
			args:      []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--from", "2026-01-05", "--to", "2026-01-06", "--frequency", "WEEKLY"},
			wantErr:   "Error: --to 2026-01-06 is a Tuesday; weekly reports use the week's Monday 2026-01-05 or its Sunday 2026-01-11\n",
			wantParam: "--to",
			wantHint:  "Pass --to 2026-01-05 or 2026-01-11 for the Monday-to-Sunday week containing 2026-01-06.",
		},
		{
			name:      "monthly comparison boundary with a day",
			args:      []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--from", "2026-01-15", "--to", "2026-02", "--frequency", "MONTHLY"},
			wantErr:   "Error: --from must be in YYYY-MM format for monthly reports\n",
			wantParam: "--from",
			wantHint:  "Pass --from as YYYY-MM for --frequency MONTHLY.",
		},
		{
			name:    "from-end before from",
			args:    []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--from", "2026-02-01", "--from-end", "2026-01-01", "--to", "2026-03-01", "--frequency", "DAILY"},
			wantErr: "--from-end must not be before --from",
		},
		{
			name:    "to-end before to",
			args:    []string{"analytics", "compare", "--source", "sales", "--app", "123", "--vendor", "V", "--from", "2026-01-01", "--to", "2026-03-01", "--to-end", "2026-02-01", "--frequency", "DAILY"},
			wantErr: "--to-end must not be before --to",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, err := runAnalyticsCommand(t, test.args)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected ErrHelp, got %v", err)
			}

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected error %q, got %q", test.wantErr, stderr)
			}
			if test.wantParam != "" {
				if diagnostic, _ := shared.DiagnosticFromError(err); diagnostic.Code != shared.DiagnosticInvalidInput || diagnostic.Parameter != test.wantParam {
					t.Fatalf("diagnostic = %+v, want invalid_input for %s", diagnostic, test.wantParam)
				}
				if hint := shared.JSONRecoveryHint(err); hint != test.wantHint {
					t.Fatalf("hint = %q, want %q", hint, test.wantHint)
				}
			}
		})
	}
}

func TestGenerateReportDates_Daily(t *testing.T) {
	dates, err := generateReportDates("2026-01-01", "2026-01-03", asc.SalesReportFrequencyDaily)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"2026-01-01", "2026-01-02", "2026-01-03"}
	if len(dates) != len(want) {
		t.Fatalf("expected %d dates, got %d: %v", len(want), len(dates), dates)
	}
	for i, d := range dates {
		if d != want[i] {
			t.Fatalf("date[%d] = %q, want %q", i, d, want[i])
		}
	}
}

func TestGenerateReportDates_Monthly(t *testing.T) {
	dates, err := generateReportDates("2026-01", "2026-03", asc.SalesReportFrequencyMonthly)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"2026-01", "2026-02", "2026-03"}
	if len(dates) != len(want) {
		t.Fatalf("expected %d dates, got %d: %v", len(want), len(dates), dates)
	}
	for i, d := range dates {
		if d != want[i] {
			t.Fatalf("date[%d] = %q, want %q", i, d, want[i])
		}
	}
}

func TestGenerateReportDates_Yearly(t *testing.T) {
	dates, err := generateReportDates("2024", "2026", asc.SalesReportFrequencyYearly)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"2024", "2025", "2026"}
	if len(dates) != len(want) {
		t.Fatalf("expected %d dates, got %d: %v", len(want), len(dates), dates)
	}
	for i, d := range dates {
		if d != want[i] {
			t.Fatalf("date[%d] = %q, want %q", i, d, want[i])
		}
	}
}

func TestGenerateReportDates_SingleDate(t *testing.T) {
	dates, err := generateReportDates("2026-03-01", "2026-03-01", asc.SalesReportFrequencyDaily)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(dates) != 1 || dates[0] != "2026-03-01" {
		t.Fatalf("expected single date [2026-03-01], got %v", dates)
	}
}

func TestNormalizeCompareDateRange_EndBeforeStart(t *testing.T) {
	_, _, err := normalizeCompareDateRange("2026-03-01", "2026-01-01", asc.SalesReportFrequencyDaily, "--from", "--from-end")
	if err == nil {
		t.Fatal("expected error when end is before start")
	}
	if !strings.Contains(err.Error(), "--from-end must not be before --from") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNormalizeCompareDateRange_MonthlyEndBeforeStart(t *testing.T) {
	_, _, err := normalizeCompareDateRange("2026-03", "2026-01", asc.SalesReportFrequencyMonthly, "--from", "--from-end")
	if err == nil {
		t.Fatal("expected error when end is before start")
	}
}

func TestNormalizeCompareDateRange_DefaultsEndToStart(t *testing.T) {
	start, end, err := normalizeCompareDateRange("2026-05-01", "", asc.SalesReportFrequencyDaily, "--from", "--from-end")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if start != "2026-05-01" || end != "2026-05-01" {
		t.Fatalf("expected start=end=2026-05-01, got start=%q end=%q", start, end)
	}
}

func TestNormalizeCompareDateRange_WeeklyNormalizesMondayToSunday(t *testing.T) {
	start, end, err := normalizeCompareDateRange("2026-01-05", "2026-01-18", asc.SalesReportFrequencyWeekly, "--from", "--from-end")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if start != "2026-01-11" || end != "2026-01-18" {
		t.Fatalf("expected normalized weekly range 2026-01-11 to 2026-01-18, got %q to %q", start, end)
	}
}

func TestNormalizeCompareDateRange_WeeklyRejectsMidweekBoundary(t *testing.T) {
	_, _, err := normalizeCompareDateRange("2026-01-06", "", asc.SalesReportFrequencyWeekly, "--from", "--from-end")
	if err == nil {
		t.Fatal("expected error for midweek weekly boundary")
	}
	if err.Error() != "--from 2026-01-06 is a Tuesday; weekly reports use the week's Monday 2026-01-05 or its Sunday 2026-01-11" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGenerateReportDates_Weekly(t *testing.T) {
	dates, err := generateReportDates("2026-01-04", "2026-01-18", asc.SalesReportFrequencyWeekly)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"2026-01-04", "2026-01-11", "2026-01-18"}
	if len(dates) != len(want) {
		t.Fatalf("expected %d dates, got %d: %v", len(want), len(dates), dates)
	}
	for i, d := range dates {
		if d != want[i] {
			t.Fatalf("date[%d] = %q, want %q", i, d, want[i])
		}
	}
}

func TestAggregateSalesMetrics(t *testing.T) {
	a := insights.SalesMetrics{
		RowCount:                       2,
		UnitsColumnPresent:             true,
		DownloadUnitsAvailable:         true,
		DeveloperProceedsColumnPresent: true,
		CustomerPriceColumnPresent:     true,
		SubscriptionColumnPresent:      true,
		UnitsTotal:                     10,
		DownloadUnitsTotal:             5,
		MonetizedUnitsTotal:            3,
		DeveloperProceeds:              insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(17, 2)}}},
		CustomerPrice:                  insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(12, 1)}}},
		SubscriptionRows:               1,
		SubscriptionUnitsTotal:         2,
		RenewalRows:                    1,
		RenewalUnitsTotal:              1,
		RenewalDeveloperProceeds:       insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(3, 4)}}},
	}
	b := insights.SalesMetrics{
		RowCount:                       3,
		UnitsColumnPresent:             true,
		DownloadUnitsAvailable:         true,
		DeveloperProceedsColumnPresent: true,
		CustomerPriceColumnPresent:     true,
		SubscriptionColumnPresent:      true,
		UnitsTotal:                     20,
		DownloadUnitsTotal:             10,
		MonetizedUnitsTotal:            7,
		DeveloperProceeds:              insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(15, 1)}, "JPY": {Total: big.NewRat(900, 1)}}},
		CustomerPrice:                  insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(25, 1)}}},
		SubscriptionRows:               2,
		SubscriptionUnitsTotal:         4,
		RenewalRows:                    1,
		RenewalUnitsTotal:              2,
		RenewalDeveloperProceeds:       insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(3, 2)}}},
	}

	result := aggregateSalesMetrics(a, b)
	if result.RowCount != 5 {
		t.Fatalf("expected RowCount=5, got %d", result.RowCount)
	}
	if result.UnitsTotal != 30 {
		t.Fatalf("expected UnitsTotal=30, got %.2f", result.UnitsTotal)
	}
	if result.DownloadUnitsTotal != 15 {
		t.Fatalf("expected DownloadUnitsTotal=15, got %.2f", result.DownloadUnitsTotal)
	}
	if want := (insights.CurrencyAmounts{"USD": {Total: big.NewRat(47, 2)}, "JPY": {Total: big.NewRat(900, 1)}}); !reflect.DeepEqual(result.DeveloperProceeds.ByCurrency, want) {
		t.Fatalf("expected DeveloperProceedsByCurrency=%v, got %v", want, result.DeveloperProceeds.ByCurrency)
	}
	if a.DeveloperProceeds.ByCurrency["USD"].Total.Cmp(big.NewRat(17, 2)) != 0 {
		t.Fatalf("aggregation modified its input: %v", a.DeveloperProceeds.ByCurrency)
	}
	if result.RenewalRows != 2 {
		t.Fatalf("expected RenewalRows=2, got %d", result.RenewalRows)
	}
	if got, _ := result.RenewalDeveloperProceeds.ByCurrency["USD"].Total.Float64(); got != 2.25 {
		t.Fatalf("expected USD renewal developer proceeds=2.25, got %.2f", got)
	}
}

func TestAggregateSalesMetrics_RequiresFullColumnCoverage(t *testing.T) {
	a := insights.SalesMetrics{
		RowCount:                       2,
		UnitsColumnPresent:             true,
		DeveloperProceedsColumnPresent: true,
		CustomerPriceColumnPresent:     true,
		SubscriptionColumnPresent:      true,
		UnitsTotal:                     10,
		DeveloperProceeds:              insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(17, 2)}}},
		CustomerPrice:                  insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(12, 1)}}},
	}
	b := insights.SalesMetrics{
		RowCount:                       3,
		UnitsColumnPresent:             true,
		DeveloperProceedsColumnPresent: false,
		CustomerPriceColumnPresent:     false,
		SubscriptionColumnPresent:      false,
		UnitsTotal:                     20,
	}

	result := aggregateSalesMetrics(a, b)
	if !result.UnitsColumnPresent {
		t.Fatal("expected units column to remain available when every report includes it")
	}
	if result.DeveloperProceedsColumnPresent {
		t.Fatal("expected developer proceeds column to be unavailable when a report is missing it")
	}
	if result.CustomerPriceColumnPresent {
		t.Fatal("expected customer price column to be unavailable when a report is missing it")
	}
	if result.SubscriptionColumnPresent {
		t.Fatal("expected subscription column to be unavailable when a report is missing it")
	}
}

func TestBuildCompareMetrics(t *testing.T) {
	baseline := insights.SalesMetrics{
		RowCount:                       5,
		UnitsColumnPresent:             true,
		DownloadUnitsAvailable:         true,
		DeveloperProceedsColumnPresent: true,
		CustomerPriceColumnPresent:     true,
		SubscriptionColumnPresent:      true,
		UnitsTotal:                     100,
		DownloadUnitsTotal:             50,
		MonetizedUnitsTotal:            30,
		DeveloperProceeds:              insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(200, 1)}}},
		CustomerPrice:                  insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(300, 1)}, "EUR": {Total: big.NewRat(90, 1)}}},
	}
	comparison := insights.SalesMetrics{
		RowCount:                       8,
		UnitsColumnPresent:             true,
		DownloadUnitsAvailable:         true,
		DeveloperProceedsColumnPresent: true,
		CustomerPriceColumnPresent:     true,
		SubscriptionColumnPresent:      true,
		UnitsTotal:                     150,
		DownloadUnitsTotal:             80,
		MonetizedUnitsTotal:            50,
		DeveloperProceeds:              insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(300, 1)}}},
		CustomerPrice:                  insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(450, 1)}}},
	}

	metrics := buildCompareMetrics(baseline, comparison, true)
	// One currency keeps a single total; several currencies are never summed.
	assertCompareMetricJSON(t, metrics, "developer_proceeds", `{"name":"developer_proceeds","unit":"currency","currency":"USD",
		"baseline":200,"comparison":300,"delta":100,"deltaPercent":50,"status":"ok",
		"byCurrency":[{"currency":"USD","baseline":200,"comparison":300,"delta":100,"deltaPercent":50}]}`)
	assertCompareMetricJSON(t, metrics, "customer_price", `{"name":"customer_price","unit":"currency","status":"unavailable",
		"reason":"customer price totals are in multiple currencies (EUR, USD) and cannot be summed; totals are reported per currency",
		"byCurrency":[{"currency":"EUR","baseline":90,"comparison":0,"delta":-90,"deltaPercent":-100},
			{"currency":"USD","baseline":300,"comparison":450,"delta":150,"deltaPercent":50}]}`)

	found := false
	for _, m := range metrics {
		if m.Name == "download_units" {
			found = true
			if m.Status != "ok" {
				t.Fatalf("expected status ok, got %q", m.Status)
			}
			if m.Baseline == nil || *m.Baseline != 50 {
				t.Fatalf("expected baseline=50, got %v", m.Baseline)
			}
			if m.Comparison == nil || *m.Comparison != 80 {
				t.Fatalf("expected comparison=80, got %v", m.Comparison)
			}
			if m.Delta == nil || *m.Delta != 30 {
				t.Fatalf("expected delta=30, got %v", m.Delta)
			}
			if m.DeltaPercent == nil || *m.DeltaPercent != 60 {
				t.Fatalf("expected deltaPercent=60, got %v", m.DeltaPercent)
			}
		}
	}
	if !found {
		t.Fatal("expected download_units metric in output")
	}
}

func TestBuildCompareMetrics_MoneyIsWholeCentsAndBlankCurrencyIsUnavailable(t *testing.T) {
	// Two daily reports of 0.10 and 0.20 sum to 0.30000000000000004 in float64.
	baseline := aggregateSalesMetrics(
		insights.SalesMetrics{
			UnitsColumnPresent: true, DeveloperProceedsColumnPresent: true, CustomerPriceColumnPresent: true,
			DeveloperProceeds: insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(1, 10)}}},
			CustomerPrice:     insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(1, 10)}}},
		},
		insights.SalesMetrics{
			UnitsColumnPresent: true, DeveloperProceedsColumnPresent: true, CustomerPriceColumnPresent: true,
			DeveloperProceeds: insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(1, 5)}}},
			CustomerPrice:     insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"": {Reason: "a sales report row is missing a currency code"}}},
		},
	)
	comparison := insights.SalesMetrics{
		UnitsColumnPresent: true, DeveloperProceedsColumnPresent: true, CustomerPriceColumnPresent: true,
		DeveloperProceeds: insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(2, 5)}}},
		CustomerPrice:     insights.SalesMoney{ByCurrency: insights.CurrencyAmounts{"USD": {Total: big.NewRat(2, 5)}}},
	}

	metrics := buildCompareMetrics(baseline, comparison, true)
	assertCompareMetricJSON(t, metrics, "developer_proceeds", `{"name":"developer_proceeds","unit":"currency","currency":"USD",
		"baseline":0.3,"comparison":0.4,"delta":0.1,"deltaPercent":33.333333333333336,"status":"ok",
		"byCurrency":[{"currency":"USD","baseline":0.3,"comparison":0.4,"delta":0.1,"deltaPercent":33.333333333333336}]}`)
	assertCompareMetricJSON(t, metrics, "customer_price", `{"name":"customer_price","unit":"currency","status":"unavailable",
		"reason":"a sales report row is missing a currency code","byCurrency":[{"currency":"USD","comparison":0.4,
		"status":"unavailable","reason":"a sales report row is missing a currency code"}]}`)
}

func TestBuildCompareMetrics_ExplainsMissingColumns(t *testing.T) {
	baseline := insights.SalesMetrics{}
	comparison := insights.SalesMetrics{UnitsColumnPresent: true, DownloadUnitsAvailable: true}

	metrics := buildCompareMetrics(baseline, comparison, false)
	for _, m := range metrics {
		if m.Name != "download_units" {
			continue
		}
		if m.Status != "unavailable" {
			t.Fatalf("expected unavailable status, got %q", m.Status)
		}
		if !strings.Contains(m.Reason, "baseline period") {
			t.Fatalf("expected baseline reason, got %q", m.Reason)
		}
		return
	}
	t.Fatal("expected download_units metric in output")
}

func TestBuildCompareMetrics_ExplainsZeroBaselineDeltaPercent(t *testing.T) {
	baseline := insights.SalesMetrics{
		UnitsColumnPresent:     true,
		DownloadUnitsAvailable: true,
		DownloadUnitsTotal:     0,
	}
	comparison := insights.SalesMetrics{
		UnitsColumnPresent:     true,
		DownloadUnitsAvailable: true,
		DownloadUnitsTotal:     12,
	}

	metrics := buildCompareMetrics(baseline, comparison, false)
	for _, m := range metrics {
		if m.Name != "download_units" {
			continue
		}
		if m.Status != "ok" {
			t.Fatalf("expected ok status, got %q", m.Status)
		}
		if m.DeltaPercent != nil {
			t.Fatalf("expected nil delta percent, got %v", m.DeltaPercent)
		}
		if !strings.Contains(m.Reason, "baseline is zero") {
			t.Fatalf("expected zero-baseline reason, got %q", m.Reason)
		}
		return
	}
	t.Fatal("expected download_units metric in output")
}

func TestFetchAndAggregate_SingleReportKeepsAvailableColumns(t *testing.T) {
	client := newCompareTestClient(t, func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(gzipCompareText(t, compareSalesReportTSV()))),
			Request:    req,
		}, nil
	})

	period := fetchAndAggregate(context.Background(), shared.DefaultDeps(), client, "V", insights.SalesScope{AppID: "123", AppSKU: "APP"},
		[][]string{{"2026-01-01"}}, asc.SalesReportTypeSales, asc.SalesReportSubTypeSummary, asc.SalesReportFrequencyDaily, true)[0]
	metrics, found, err := period.metrics, period.found, period.err
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if found != 1 {
		t.Fatalf("expected 1 found report, got %d", found)
	}
	if !metrics.UnitsColumnPresent {
		t.Fatal("expected units column to be available")
	}
	if !metrics.DownloadUnitsAvailable {
		t.Fatal("expected download units to be available")
	}
	if !metrics.DeveloperProceedsColumnPresent {
		t.Fatal("expected developer proceeds column to be available")
	}
	if !metrics.CustomerPriceColumnPresent {
		t.Fatal("expected customer price column to be available")
	}
	// The fixture row is 2 units at 3.00 proceeds and 4.00 customer price each.
	if got, _ := metrics.DeveloperProceeds.ByCurrency["USD"].Total.Float64(); got != 6 {
		t.Fatalf("expected USD developer proceeds=6, got %v", metrics.DeveloperProceeds.ByCurrency)
	}
	if got, _ := metrics.CustomerPrice.ByCurrency["USD"].Total.Float64(); got != 8 {
		t.Fatalf("expected USD customer price=8, got %v", metrics.CustomerPrice.ByCurrency)
	}
}

func TestFetchAndAggregate_UsesSubscriptionVersion1_4(t *testing.T) {
	client := newCompareTestClient(t, func(req *http.Request) (*http.Response, error) {
		if got := req.URL.Query().Get("filter[version]"); got != "1_4" {
			t.Fatalf("filter[version] = %q, want 1_4", got)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(gzipCompareText(t, compareSalesReportTSV()))),
			Request:    req,
		}, nil
	})

	_, found, err := fetchAndAggregateOne(
		context.Background(),
		client,
		[]string{"2026-01-01"},
		asc.SalesReportTypeSubscription,
	)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if found != 1 {
		t.Fatalf("expected 1 found report, got %d", found)
	}
}

func TestFetchAndAggregate_ReturnsParseError(t *testing.T) {
	client := newCompareTestClient(t, func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("not-a-gzip-stream")),
			Request:    req,
		}, nil
	})

	_, _, err := fetchAndAggregateOne(
		context.Background(),
		client,
		[]string{"2026-01-01"},
		asc.SalesReportTypeSales,
	)
	if err == nil {
		t.Fatal("expected parse error")
	}
	if !strings.Contains(err.Error(), "parse report 2026-01-01") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestFetchAndAggregate_ReturnsIncompleteRangeError(t *testing.T) {
	client := newCompareTestClient(t, func(req *http.Request) (*http.Response, error) {
		reportDate := req.URL.Query().Get("filter[reportDate]")
		if reportDate == "2026-01-02" {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(
					`{"errors":[{"code":"NOT_FOUND","title":"Not Found","detail":"report not found"}]}`,
				)),
				Request: req,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(gzipCompareText(t, compareSalesReportTSV()))),
			Request:    req,
		}, nil
	})

	_, found, err := fetchAndAggregateOne(
		context.Background(),
		client,
		[]string{"2026-01-01", "2026-01-02"},
		asc.SalesReportTypeSales,
	)
	if err == nil {
		t.Fatal("expected incomplete-range error")
	}
	if found != 1 {
		t.Fatalf("expected 1 found report, got %d", found)
	}
	if !strings.Contains(err.Error(), "requested range is incomplete: found 1 of 2 reports") {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(err.Error(), "2026-01-02") {
		t.Fatalf("expected missing report date in error, got %v", err)
	}
}

func TestCompareResponseJSONStructure(t *testing.T) {
	resp := &compareResponse{
		AppID: "123456789",
		Source: compareSource{
			Name:         "sales",
			VendorNumber: "V",
			ReportType:   "SALES",
		},
		Baseline:   comparePeriod{Start: "2026-01-01", End: "2026-01-01", ReportsFound: 1},
		Comparison: comparePeriod{Start: "2026-02-01", End: "2026-02-01", ReportsFound: 1},
		Metrics: []compareMetric{
			{Name: "units", Unit: "count", Status: "ok"},
		},
		GeneratedAt: "2026-03-23T10:00:00Z",
	}

	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("json.Marshal error: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("json.Unmarshal error: %v", err)
	}

	if parsed["appId"] != "123456789" {
		t.Fatalf("unexpected appId: %v", parsed["appId"])
	}
	metrics, ok := parsed["metrics"].([]any)
	if !ok || len(metrics) != 1 {
		t.Fatalf("expected 1 metric, got %v", parsed["metrics"])
	}
}

func assertCompareMetricJSON(t *testing.T, metrics []compareMetric, name, wantJSON string) {
	t.Helper()
	for _, m := range metrics {
		if m.Name != name {
			continue
		}
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("json.Marshal error: %v", err)
		}
		var got, want any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("json.Unmarshal error: %v", err)
		}
		if err := json.Unmarshal([]byte(wantJSON), &want); err != nil {
			t.Fatalf("unmarshal want: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s mismatch\n got: %s\nwant: %s", name, data, wantJSON)
		}
		return
	}
	t.Fatalf("expected %s metric in output", name)
}

func gzipCompareText(t *testing.T, value string) []byte {
	t.Helper()
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	if _, err := zw.Write([]byte(value)); err != nil {
		t.Fatalf("gzip write error: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close error: %v", err)
	}
	return out.Bytes()
}

type compareRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn compareRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func newCompareTestClient(t *testing.T, fn compareRoundTripFunc) *asc.Client {
	t.Helper()
	oldTransport := http.DefaultTransport
	http.DefaultTransport = fn
	t.Cleanup(func() {
		http.DefaultTransport = oldTransport
	})

	client, err := asc.NewClientFromPEM("KEY_ID", "ISSUER_ID", string(compareTestPrivateKeyPEM(t)))
	if err != nil {
		t.Fatalf("failed to create ASC client: %v", err)
	}
	return client
}

func compareTestPrivateKeyPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate private key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal private key: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func compareSalesReportTSV() string {
	return strings.Join([]string{
		"Provider\tProvider Country\tSKU\tDeveloper\tTitle\tVersion\tProduct Type Identifier\tUnits\tDeveloper Proceeds\tBegin Date\tEnd Date\tCustomer Currency\tCountry Code\tCurrency of Proceeds\tApple Identifier\tCustomer Price\tPromo Code\tParent Identifier\tSubscription\tPeriod",
		"Provider\tUS\tAPP\tDeveloper\tApp\t1.0\t1\t2\t3.00\t2026-01-01\t2026-01-01\tUSD\tUS\tUSD\t123\t4.00\t\t123\t\t",
	}, "\n")
}
