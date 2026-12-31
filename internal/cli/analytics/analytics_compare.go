package analytics

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/insights"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type compareResponse struct {
	AppID       string          `json:"appId"`
	Source      compareSource   `json:"source"`
	Baseline    comparePeriod   `json:"baseline"`
	Comparison  comparePeriod   `json:"comparison"`
	Metrics     []compareMetric `json:"metrics"`
	GeneratedAt string          `json:"generatedAt"`
}

type compareSource struct {
	Name          string `json:"name"`
	VendorNumber  string `json:"vendorNumber,omitempty"`
	AppSKU        string `json:"appSku,omitempty"`
	ReportType    string `json:"reportType,omitempty"`
	ReportSubType string `json:"reportSubType,omitempty"`
	Frequency     string `json:"frequency,omitempty"`
}

type comparePeriod struct {
	Start        string `json:"start"`
	End          string `json:"end"`
	ReportsFound int    `json:"reportsFound"`
	// NoSalesDates are published days or weeks for which Apple has no report
	// because nothing was sold. They count as zero.
	NoSalesDates []string `json:"noSalesDates,omitempty"`
}

type compareMetric struct {
	Name         string                  `json:"name"`
	Unit         string                  `json:"unit,omitempty"`
	Currency     string                  `json:"currency,omitempty"`
	Baseline     *float64                `json:"baseline,omitempty"`
	Comparison   *float64                `json:"comparison,omitempty"`
	Delta        *float64                `json:"delta,omitempty"`
	DeltaPercent *float64                `json:"deltaPercent,omitempty"`
	Status       string                  `json:"status"`
	Reason       string                  `json:"reason,omitempty"`
	ByCurrency   []compareCurrencyAmount `json:"byCurrency,omitempty"`
}

// compareCurrencyAmount is one currency's share of a monetary compare metric.
type compareCurrencyAmount struct {
	Currency     string   `json:"currency,omitempty"`
	Baseline     *float64 `json:"baseline,omitempty"`
	Comparison   *float64 `json:"comparison,omitempty"`
	Delta        *float64 `json:"delta,omitempty"`
	DeltaPercent *float64 `json:"deltaPercent,omitempty"`
	Status       string   `json:"status,omitempty"`
	Reason       string   `json:"reason,omitempty"`
}

// newAnalyticsCompareCommand returns the compare subcommand for analytics.
func newAnalyticsCompareCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("compare", flag.ExitOnError)

	source := fs.String("source", "", "Data source: sales")
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	vendor := fs.String("vendor", "", "Vendor number (or ASC_VENDOR_NUMBER env)")
	from := fs.String("from", "", "Baseline period start (YYYY-MM-DD, YYYY-MM, or YYYY)")
	fromEnd := fs.String("from-end", "", "Baseline period end (defaults to --from)")
	to := fs.String("to", "", "Comparison period start")
	toEnd := fs.String("to-end", "", "Comparison period end (defaults to --to)")
	frequency := fs.String("frequency", "", "Report frequency: DAILY, WEEKLY, MONTHLY, YEARLY")
	reportType := fs.String("type", "SALES", "Report type: SALES, PRE_ORDER, NEWSSTAND")
	reportSubType := fs.String("subtype", "SUMMARY", "Report subtype: SUMMARY, DETAILED")
	byCurrency := fs.Bool("by-currency", false, "Compare money by currency using per-unit amounts (SALES SUMMARY only)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "compare",
		ShortUsage: "asc analytics compare [flags]",
		ShortHelp:  "Compare sales metrics between two date ranges.",
		LongHelp: `Compare sales metrics between two date ranges.

Fetches reports for each date in both ranges, aggregates metrics, and produces
delta and percentage-change output scoped to the specified app.

For WEEKLY frequency, each boundary must be a Monday (week start) or Sunday
(week end). All requested report dates in both ranges must be available and
parse successfully before comparison output is produced. A published day or
week for which Apple reports no sales counts as zero and is listed in
noSalesDates. A month or year without a report is missing.

For SALES SUMMARY reports, use --by-currency to multiply per-unit amounts by Units
and compare each currency separately. JSON lists the comparisons in byCurrency.
Currency totals are rounded to two decimal places after aggregation. Amounts
that cannot be derived from the report are marked unavailable.

Examples:
  asc analytics compare --source sales --vendor "12345678" --app "123456789" --from "2026-01-01" --to "2026-02-01" --frequency DAILY
  asc analytics compare --source sales --vendor "12345678" --app "123456789" --from "2026-01" --to "2026-02" --frequency MONTHLY --output table
  asc analytics compare --source sales --vendor "12345678" --app "123456789" --from "2026-01-01" --from-end "2026-01-31" --to "2026-02-01" --to-end "2026-02-28" --frequency DAILY --output json --pretty`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			sourceName := strings.ToLower(strings.TrimSpace(*source))
			if sourceName == "" {
				return d.RequiredFlagError("--source", "--source is required")
			}
			if sourceName != "sales" {
				return d.InvalidUsageError("--source must be sales")
			}

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				return d.RequiredFlagError("--app", "--app is required (or set ASC_APP_ID)")
			}

			resolvedVendor := d.ResolveVendorNumber(*vendor)
			if resolvedVendor == "" {
				return d.RequiredFlagError("--vendor", "--vendor is required (or set ASC_VENDOR_NUMBER)")
			}

			if strings.TrimSpace(*from) == "" {
				return d.RequiredFlagError("--from", "--from is required")
			}
			if strings.TrimSpace(*to) == "" {
				return d.RequiredFlagError("--to", "--to is required")
			}
			if strings.TrimSpace(*frequency) == "" {
				return d.RequiredFlagError("--frequency", "--frequency is required")
			}

			freq, err := normalizeSalesReportFrequency(*frequency)
			if err != nil {
				return d.UsageErr(err)
			}

			salesType, err := normalizeAnalyticsCompareReportType(*reportType)
			if err != nil {
				return d.UsageErr(err)
			}
			subType, err := normalizeAnalyticsCompareReportSubType(*reportSubType)
			if err != nil {
				return d.UsageErr(err)
			}
			if *byCurrency && (salesType != asc.SalesReportTypeSales || subType != asc.SalesReportSubTypeSummary) {
				return d.UsageError("--by-currency requires --type SALES and --subtype SUMMARY")
			}
			if err := validateSalesReportTuple(salesType, subType, freq); err != nil {
				return d.UsageErr(err)
			}

			baselineStart, baselineEnd, err := normalizeCompareDateRange(*from, *fromEnd, freq, "--from", "--from-end")
			if err != nil {
				return compareDateUsageError(d, err)
			}

			compStart, compEnd, err := normalizeCompareDateRange(*to, *toEnd, freq, "--to", "--to-end")
			if err != nil {
				return compareDateUsageError(d, err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("analytics compare: %w", err)
			}

			appCtx, appCancel := d.Timeout(ctx)
			appResp, err := client.GetApp(appCtx, resolvedAppID)
			appCancel()
			if err != nil {
				return fmt.Errorf("analytics compare: %w", err)
			}
			scope := insights.SalesScope{
				AppID:  resolvedAppID,
				AppSKU: strings.TrimSpace(appResp.Data.Attributes.SKU),
			}

			baselineDates, err := generateReportDates(baselineStart, baselineEnd, freq)
			if err != nil {
				return fmt.Errorf("analytics compare: %w", err)
			}
			compDates, err := generateReportDates(compStart, compEnd, freq)
			if err != nil {
				return fmt.Errorf("analytics compare: %w", err)
			}

			periods := fetchAndAggregate(ctx, d, client, resolvedVendor, scope, [][]string{baselineDates, compDates}, salesType, subType, freq, *byCurrency)
			baseline, comparison := periods[0], periods[1]
			if baseline.err != nil || comparison.err != nil {
				return joinCompareErrors(baseline.err, comparison.err)
			}

			resp := &compareResponse{
				AppID: resolvedAppID,
				Source: compareSource{
					Name:          sourceName,
					VendorNumber:  resolvedVendor,
					AppSKU:        scope.AppSKU,
					ReportType:    string(salesType),
					ReportSubType: string(subType),
					Frequency:     string(freq),
				},
				Baseline:    comparePeriod{Start: baselineStart, End: baselineEnd, ReportsFound: baseline.found, NoSalesDates: baseline.noSalesDates},
				Comparison:  comparePeriod{Start: compStart, End: compEnd, ReportsFound: comparison.found, NoSalesDates: comparison.noSalesDates},
				Metrics:     buildCompareMetrics(baseline.metrics, comparison.metrics, *byCurrency),
				GeneratedAt: d.Now().UTC().Format(time.RFC3339),
			}

			return d.PrintOutputWithRenderers(
				resp,
				*output.Output,
				*output.Pretty,
				func() error { renderCompareOutput(d, resp, false); return nil },
				func() error { renderCompareOutput(d, resp, true); return nil },
			)
		},
	}
}

func normalizeAnalyticsCompareReportType(value string) (asc.SalesReportType, error) {
	reportType := asc.SalesReportType(strings.ToUpper(strings.TrimSpace(value)))
	switch reportType {
	case asc.SalesReportTypeSales,
		asc.SalesReportTypePreOrder,
		asc.SalesReportTypeNewsstand:
		return reportType, nil
	default:
		return "", fmt.Errorf("--type for analytics compare must be SALES, PRE_ORDER, or NEWSSTAND")
	}
}

func normalizeAnalyticsCompareReportSubType(value string) (asc.SalesReportSubType, error) {
	reportSubType, err := normalizeSalesReportSubType(value)
	if err != nil {
		return "", err
	}
	switch reportSubType {
	case asc.SalesReportSubTypeSummary, asc.SalesReportSubTypeDetailed:
		return reportSubType, nil
	default:
		return "", fmt.Errorf("--subtype for analytics compare must be SUMMARY or DETAILED")
	}
}

const salesReportFetchConcurrency = 4

type salesReportFetchResult struct {
	metrics insights.SalesMetrics
	noSales bool
	err     error
}

type salesPeriodResult struct {
	metrics      insights.SalesMetrics
	found        int
	noSalesDates []string
	err          error
}

// fetchAndAggregate downloads every period's reports through one bounded pool
// and reduces each period in date order. Each download has its own deadline, so
// a long range does not run out of time. A period's error cancels only that
// period's remaining downloads.
func fetchAndAggregate(ctx context.Context, d *shared.Deps, client *asc.Client, vendor string, scope insights.SalesScope, periods [][]string, salesType asc.SalesReportType, subType asc.SalesReportSubType, freq asc.SalesReportFrequency, byCurrency bool) []salesPeriodResult {
	type job struct{ period, index int }
	workCtx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()

	periodCtxs := make([]context.Context, len(periods))
	results := make([][]chan salesReportFetchResult, len(periods))
	cancels := make([]context.CancelFunc, len(periods))
	total := 0
	for period, dates := range periods {
		periodCtxs[period], cancels[period] = context.WithCancel(workCtx)
		results[period] = make([]chan salesReportFetchResult, len(dates))
		for index := range dates {
			results[period][index] = make(chan salesReportFetchResult, 1)
		}
		total += len(dates)
	}
	jobs := make(chan job)
	workers.Go(func() {
		defer close(jobs)
		for period, dates := range periods {
			for index := range dates {
				select {
				case jobs <- job{period: period, index: index}:
				case <-workCtx.Done():
					return
				}
			}
		}
	})
	for range min(salesReportFetchConcurrency, total) {
		workers.Go(func() {
			for job := range jobs {
				periodCtx := periodCtxs[job.period]
				if periodCtx.Err() != nil {
					continue
				}
				requestedAt := d.Now()
				metrics, err := fetchSalesReportMetrics(periodCtx, d, client, asc.SalesReportParams{
					VendorNumber:  vendor,
					ReportType:    salesType,
					ReportSubType: subType,
					Frequency:     freq,
					ReportDate:    periods[job.period][job.index],
					Version:       defaultSalesReportVersion(salesType, subType, freq),
				}, scope, byCurrency)
				noSales := countsAsZeroSales(err, freq, periods[job.period][job.index], requestedAt)
				if noSales {
					err = nil
				}
				results[job.period][job.index] <- salesReportFetchResult{metrics: metrics, noSales: noSales, err: err}
			}
		})
	}

	reduced := make([]salesPeriodResult, len(periods))
	for period, dates := range periods {
		reduced[period] = reduceSalesPeriod(ctx, dates, results[period])
		cancels[period]()
	}
	return reduced
}

func fetchSalesReportMetrics(ctx context.Context, d *shared.Deps, client *asc.Client, params asc.SalesReportParams, scope insights.SalesScope, byCurrency bool) (insights.SalesMetrics, error) {
	downloadCtx, cancel := d.DownloadTimeout(ctx)
	defer cancel()
	download, err := client.GetSalesReport(downloadCtx, params)
	if err != nil {
		return insights.SalesMetrics{}, shared.WithDownloadTimeoutHint(ctx, downloadCtx, fmt.Errorf("download report %s: %w", params.ReportDate, err))
	}
	defer download.Body.Close()
	metrics, err := insights.ParseSalesReportMetrics(download.Body, scope, byCurrency)
	if err != nil {
		return metrics, shared.WithDownloadTimeoutHint(ctx, downloadCtx, shared.MarkDownloadDeadline(fmt.Errorf("parse report %s: %w", params.ReportDate, err)))
	}
	return metrics, nil
}

func reduceSalesPeriod(ctx context.Context, dates []string, results []chan salesReportFetchResult) salesPeriodResult {
	// Zero for every metric, until a report without a column makes it unavailable.
	period := salesPeriodResult{metrics: insights.SalesMetrics{
		UnitsColumnPresent:             true,
		DownloadUnitsAvailable:         true,
		DeveloperProceedsColumnPresent: true,
		CustomerPriceColumnPresent:     true,
		SubscriptionColumnPresent:      true,
	}}
	missingDates := make([]string, 0)
	// Reduce in date order so completion timing cannot change totals or errors.
	for index, date := range dates {
		var result salesReportFetchResult
		select {
		case result = <-results[index]:
		case <-ctx.Done():
			period.err = fmt.Errorf("download report %s: %w", date, ctx.Err())
			return period
		}
		if result.noSales {
			period.noSalesDates = append(period.noSalesDates, date)
			continue
		}
		if result.err != nil {
			if asc.IsNotFound(result.err) {
				missingDates = append(missingDates, date)
				continue
			}
			period.err = result.err
			return period
		}
		period.metrics = aggregateSalesMetrics(period.metrics, result.metrics)
		period.found++
	}

	switch {
	case len(missingDates) == 0:
	case period.found+len(period.noSalesDates) == 0:
		period.err = analyticsNotReadyError(fmt.Errorf("no reports available for the requested period (missing %s)", summarizeMissingReportDates(missingDates)))
	default:
		period.err = analyticsNotReadyError(fmt.Errorf("requested range is incomplete: found %d of %d reports%s (missing %s)", period.found, len(dates), withoutSalesSuffix(period.noSalesDates), summarizeMissingReportDates(missingDates)))
	}
	return period
}

// countsAsZeroSales reports whether a failed download means that nothing was
// sold on a day or in a week. Apple can answer an unpublished month like a month
// without sales, so a late monthly or yearly report must stay missing.
func countsAsZeroSales(err error, freq asc.SalesReportFrequency, reportDate string, now time.Time) bool {
	return (freq == asc.SalesReportFrequencyDaily || freq == asc.SalesReportFrequencyWeekly) &&
		isPublishedWithoutSales(err, freq, reportDate, now)
}

func isAnalyticsNotReadyDiagnostic(err error) bool {
	diag, ok := shared.DiagnosticFromError(err)
	return ok && diag.Code == shared.DiagnosticStateNotReady
}

func joinCompareErrors(baselineErr, compErr error) error {
	switch {
	case baselineErr != nil && compErr != nil:
		baselineNotReady := isAnalyticsNotReadyDiagnostic(baselineErr)
		compNotReady := isAnalyticsNotReadyDiagnostic(compErr)
		if baselineNotReady && !compNotReady {
			return shared.NewErrorWithCause(
				fmt.Errorf("analytics compare: baseline period: %s; comparison period: %s", baselineErr.Error(), compErr.Error()),
				compErr,
			)
		}
		if compNotReady && !baselineNotReady {
			return shared.NewErrorWithCause(
				fmt.Errorf("analytics compare: baseline period: %s; comparison period: %s", baselineErr.Error(), compErr.Error()),
				baselineErr,
			)
		}
		return fmt.Errorf("analytics compare: baseline period: %w; comparison period: %w", baselineErr, compErr)
	case baselineErr != nil:
		return fmt.Errorf("analytics compare: baseline period: %w", baselineErr)
	default:
		return fmt.Errorf("analytics compare: comparison period: %w", compErr)
	}
}

func summarizeMissingReportDates(dates []string) string {
	switch len(dates) {
	case 0:
		return "no report dates"
	case 1:
		return dates[0]
	case 2:
		return fmt.Sprintf("%s and %s", dates[0], dates[1])
	case 3:
		return fmt.Sprintf("%s, %s, and %s", dates[0], dates[1], dates[2])
	default:
		return fmt.Sprintf("%s, %s, %s, and %d more", dates[0], dates[1], dates[2], len(dates)-3)
	}
}

func aggregateSalesMetrics(a, b insights.SalesMetrics) insights.SalesMetrics {
	return insights.SalesMetrics{
		RowCount:                       a.RowCount + b.RowCount,
		UnitsColumnPresent:             a.UnitsColumnPresent && b.UnitsColumnPresent,
		DownloadUnitsAvailable:         a.DownloadUnitsAvailable && b.DownloadUnitsAvailable,
		DeveloperProceedsColumnPresent: a.DeveloperProceedsColumnPresent && b.DeveloperProceedsColumnPresent,
		CustomerPriceColumnPresent:     a.CustomerPriceColumnPresent && b.CustomerPriceColumnPresent,
		SubscriptionColumnPresent:      a.SubscriptionColumnPresent && b.SubscriptionColumnPresent,
		UnitsTotal:                     a.UnitsTotal + b.UnitsTotal,
		DownloadUnitsTotal:             a.DownloadUnitsTotal + b.DownloadUnitsTotal,
		MonetizedUnitsTotal:            a.MonetizedUnitsTotal + b.MonetizedUnitsTotal,
		DeveloperProceeds:              a.DeveloperProceeds.Plus(b.DeveloperProceeds),
		CustomerPrice:                  a.CustomerPrice.Plus(b.CustomerPrice),
		SubscriptionRows:               a.SubscriptionRows + b.SubscriptionRows,
		SubscriptionUnitsTotal:         a.SubscriptionUnitsTotal + b.SubscriptionUnitsTotal,
		SubscriptionDeveloperProceeds:  a.SubscriptionDeveloperProceeds.Plus(b.SubscriptionDeveloperProceeds),
		RenewalRows:                    a.RenewalRows + b.RenewalRows,
		RenewalUnitsTotal:              a.RenewalUnitsTotal + b.RenewalUnitsTotal,
		RenewalDeveloperProceeds:       a.RenewalDeveloperProceeds.Plus(b.RenewalDeveloperProceeds),
	}
}

func buildCompareMetrics(baseline, comparison insights.SalesMetrics, byCurrency bool) []compareMetric {
	metrics := []compareMetric{
		compareMetricFromValues("download_units", "count", "download units",
			baseline.DownloadUnitsTotal, comparison.DownloadUnitsTotal,
			baseline.DownloadUnitsAvailable, comparison.DownloadUnitsAvailable),
		compareMetricFromValues("monetized_units", "count", "monetized units",
			baseline.MonetizedUnitsTotal, comparison.MonetizedUnitsTotal,
			baseline.UnitsColumnPresent, comparison.UnitsColumnPresent),
		compareMetricFromValues("units", "count", "units",
			baseline.UnitsTotal, comparison.UnitsTotal,
			baseline.UnitsColumnPresent, comparison.UnitsColumnPresent),
		compareMoneyMetric("developer_proceeds", "developer proceeds",
			baseline.DeveloperProceeds, comparison.DeveloperProceeds,
			baseline.DeveloperProceedsColumnPresent && (!byCurrency || baseline.UnitsColumnPresent),
			comparison.DeveloperProceedsColumnPresent && (!byCurrency || comparison.UnitsColumnPresent), byCurrency),
		compareMoneyMetric("customer_price", "customer price",
			baseline.CustomerPrice, comparison.CustomerPrice,
			baseline.CustomerPriceColumnPresent && (!byCurrency || baseline.UnitsColumnPresent),
			comparison.CustomerPriceColumnPresent && (!byCurrency || comparison.UnitsColumnPresent), byCurrency),
		compareMetricFromValues("subscription_units", "count", "subscription units",
			baseline.SubscriptionUnitsTotal, comparison.SubscriptionUnitsTotal,
			baseline.SubscriptionColumnPresent && baseline.UnitsColumnPresent,
			comparison.SubscriptionColumnPresent && comparison.UnitsColumnPresent),
		compareMetricFromValues("renewal_units", "count", "renewal units",
			baseline.RenewalUnitsTotal, comparison.RenewalUnitsTotal,
			baseline.SubscriptionColumnPresent && baseline.UnitsColumnPresent,
			comparison.SubscriptionColumnPresent && comparison.UnitsColumnPresent),
		compareMetricFromValues("report_rows", "count", "report rows",
			float64(baseline.RowCount), float64(comparison.RowCount),
			true, true),
	}
	return metrics
}

func compareMetricAvailabilityReason(metricLabel string, baselineAvailable, comparisonAvailable bool) string {
	switch {
	case !baselineAvailable && !comparisonAvailable:
		return fmt.Sprintf("cannot derive %s for either period from the available report columns", metricLabel)
	case !baselineAvailable:
		return fmt.Sprintf("cannot derive %s for the baseline period from the available report columns", metricLabel)
	default:
		return fmt.Sprintf("cannot derive %s for the comparison period from the available report columns", metricLabel)
	}
}

func compareMetricFromValues(name, unit, metricLabel string, baselineValue, comparisonValue float64, baselineAvailable, comparisonAvailable bool) compareMetric {
	if !baselineAvailable || !comparisonAvailable {
		return compareMetric{
			Name:   name,
			Unit:   unit,
			Status: "unavailable",
			Reason: compareMetricAvailabilityReason(metricLabel, baselineAvailable, comparisonAvailable),
		}
	}
	if math.IsNaN(baselineValue) || math.IsNaN(comparisonValue) {
		reason := insights.InvalidUnitsReason
		if unit == "currency" {
			reason = "a sales report row has no valid per-unit amount"
		}
		return compareMetric{Name: name, Unit: unit, Status: "unavailable", Reason: reason}
	}
	m := compareMetric{
		Name:       name,
		Unit:       unit,
		Baseline:   ptrFloat(baselineValue),
		Comparison: ptrFloat(comparisonValue),
		Delta:      ptrFloat(comparisonValue - baselineValue),
		Status:     "ok",
	}
	if baselineValue == 0 {
		if comparisonValue == 0 {
			m.DeltaPercent = ptrFloat(0)
		} else {
			m.Reason = "baseline is zero; percentage change is undefined"
		}
		return m
	}
	deltaPercent := ((comparisonValue - baselineValue) / baselineValue) * 100
	m.DeltaPercent = ptrFloat(deltaPercent)
	return m
}

func compareMoneyMetric(name, metricLabel string, baseline, comparison insights.SalesMoney, baselineAvailable, comparisonAvailable, byCurrency bool) compareMetric {
	if !byCurrency || !baselineAvailable || !comparisonAvailable {
		return compareMetricFromValues(name, "currency", metricLabel, baseline.LegacyTotal, comparison.LegacyTotal, baselineAvailable, comparisonAvailable)
	}
	comparisons := insights.CompareCurrencyAmounts(comparison.ByCurrency, baseline.ByCurrency)
	breakdown := make([]compareCurrencyAmount, 0, len(comparisons))
	for _, c := range comparisons {
		amount := compareCurrencyAmount{
			Currency: c.Currency, Baseline: c.Previous, Comparison: c.Current,
			Delta: c.Delta, DeltaPercent: c.DeltaPercent,
		}
		if c.Reason != "" {
			amount.Status, amount.Reason = "unavailable", c.Reason
		} else if *c.Previous == 0 && *c.Current == 0 {
			amount.DeltaPercent = ptrFloat(0)
		}
		breakdown = append(breakdown, amount)
	}

	switch len(comparisons) {
	case 0:
		return compareMetricFromValues(name, "currency", metricLabel, 0, 0, true, true)
	case 1:
		amount := breakdown[0]
		if amount.Status == "unavailable" {
			return compareMetric{Name: name, Unit: "currency", Status: "unavailable", Reason: amount.Reason, ByCurrency: breakdown}
		}
		m := compareMetricFromValues(name, "currency", metricLabel, *amount.Baseline, *amount.Comparison, true, true)
		m.Currency, m.ByCurrency = amount.Currency, breakdown
		m.Delta, m.DeltaPercent = amount.Delta, amount.DeltaPercent
		return m
	default:
		return compareMetric{
			Name:       name,
			Unit:       "currency",
			Status:     "unavailable",
			Reason:     insights.CurrencyTotalsUnavailableReason(metricLabel+" totals", comparisons),
			ByCurrency: breakdown,
		}
	}
}

func ptrFloat(v float64) *float64 {
	return &v
}

func formatComparePeriod(period comparePeriod) string {
	return fmt.Sprintf("%s to %s (%d reports%s)", period.Start, period.End, period.ReportsFound, withoutSalesSuffix(period.NoSalesDates))
}

func withoutSalesSuffix(dates []string) string {
	if len(dates) == 0 {
		return ""
	}
	return fmt.Sprintf(", %d without sales", len(dates))
}

func renderCompareOutput(d *shared.Deps, resp *compareResponse, markdown bool) {
	contextRows := [][]string{
		{"appId", resp.AppID},
		{"source", resp.Source.Name},
		{"baseline", formatComparePeriod(resp.Baseline)},
		{"comparison", formatComparePeriod(resp.Comparison)},
		{"frequency", resp.Source.Frequency},
		{"generatedAt", resp.GeneratedAt},
	}
	if strings.TrimSpace(resp.Source.VendorNumber) != "" {
		contextRows = append(contextRows, []string{"vendorNumber", resp.Source.VendorNumber})
	}
	if strings.TrimSpace(resp.Source.AppSKU) != "" {
		contextRows = append(contextRows, []string{"appSku", resp.Source.AppSKU})
	}
	d.RenderSection("Context", []string{"field", "value"}, contextRows, markdown)

	metricRows := make([][]string, 0, len(resp.Metrics))
	for _, metric := range resp.Metrics {
		unit := metric.Unit
		if metric.Currency != "" {
			unit = metric.Currency
		}
		metricRows = append(metricRows, []string{
			metric.Name,
			shared.OrNA(unit),
			formatOptionalFloat(metric.Baseline),
			formatOptionalFloat(metric.Comparison),
			formatOptionalFloat(metric.Delta),
			formatOptionalFloat(metric.DeltaPercent),
			metric.Status,
			shared.OrNA(metric.Reason),
		})
		if metric.Status == "ok" {
			continue // The metric row already shows its single currency.
		}
		for _, amount := range metric.ByCurrency {
			status := amount.Status
			if status == "" {
				status = "ok"
			}
			metricRows = append(metricRows, []string{
				metric.Name,
				insights.CurrencyLabel(amount.Currency),
				formatOptionalFloat(amount.Baseline),
				formatOptionalFloat(amount.Comparison),
				formatOptionalFloat(amount.Delta),
				formatOptionalFloat(amount.DeltaPercent),
				status,
				shared.OrNA(amount.Reason),
			})
		}
	}
	d.RenderSection("Metrics", []string{"metric", "unit", "baseline", "comparison", "delta", "deltaPercent", "status", "reason"}, metricRows, markdown)
}

func formatOptionalFloat(v *float64) string {
	if v == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.2f", *v)
}

func compareDateUsageError(d *shared.Deps, err error) error {
	usageErr := d.UsageErr(err)
	var invalidDate *reportDateError
	if !errors.As(err, &invalidDate) {
		return usageErr
	}
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(usageErr, shared.JSONHint(invalidDate.hint)),
		shared.DiagnosticInvalidInput,
		invalidDate.flag,
	)
}
