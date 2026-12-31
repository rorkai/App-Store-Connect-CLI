package analytics

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
)

type salesReportVersionError struct {
	error
	allowed []asc.SalesReportVersion
}

func (e salesReportVersionError) Unwrap() error { return e.error }

// SalesReportVersionHint returns recovery guidance using the supported versions for the selected report.
func SalesReportVersionHint(err error) string {
	if failure, ok := errors.AsType[salesReportVersionError](err); ok {
		return fmt.Sprintf("Omit --version to use the report's default, or pass an allowed version (%s).", joinSalesReportVersions(failure.allowed))
	}
	return ""
}

// newAnalyticsSalesCommand downloads sales and trends reports.
func newAnalyticsSalesCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("sales", flag.ExitOnError)

	vendor := fs.String("vendor", "", "Vendor number (or ASC_VENDOR_NUMBER/ASC_ANALYTICS_VENDOR_NUMBER env)")
	reportType := fs.String("type", "", "Report type: SALES, PRE_ORDER, NEWSSTAND, SUBSCRIPTION, SUBSCRIPTION_EVENT, SUBSCRIBER, SUBSCRIPTION_OFFER_CODE_REDEMPTION, INSTALLS (deprecated), FIRST_ANNUAL, WIN_BACK_ELIGIBILITY")
	reportSubType := fs.String("subtype", "", "Report subtype: SUMMARY, DETAILED, SUMMARY_INSTALL_TYPE, SUMMARY_TERRITORY, SUMMARY_CHANNEL")
	frequency := fs.String("frequency", "", "Frequency: DAILY, WEEKLY, MONTHLY, YEARLY")
	date := fs.String("date", "", "Report date: daily/weekly YYYY-MM-DD, monthly YYYY-MM or YYYY-MM-DD, yearly YYYY or YYYY-MM-DD (optional for DAILY: the latest published day; a job that needs every day must pass --date)")
	version := fs.String("version", "", "Report format version allowed for the selected type, subtype, and frequency")
	output := fs.String("output", "", "Output file path (default: sales_report_{date|latest}_{type}.tsv.gz)")
	shared.BindFlagAlias(fs, "output-file", "output")
	shared.BindFlagAlias(fs, "output-path", "output")
	decompress := fs.Bool("decompress", false, "Decompress gzip output to .tsv")
	since := fs.String("since", "", "Download one report per period from this date on, with --output-dir: daily/weekly YYYY-MM-DD, monthly YYYY-MM, yearly YYYY, or for DAILY a number of days such as 30d")
	until := fs.String("until", "", "With --since, the date of the last report, in the same format (default: the latest published report)")
	outputDir := fs.String("output-dir", "", "Directory for the reports of a range (required with --since); files already there are kept")
	allowMissing := fs.Bool("allow-missing", false, "Return available=false (exit 0) when Apple says the report is unavailable or the period had no sales; use it when looping over dates (a --since range always skips them)")
	outputFlags := shared.BindMetadataOutputFlags(fs)

	return &ffcli.Command{
		Name:       "sales",
		ShortUsage: "asc analytics sales [flags]",
		ShortHelp:  "Download sales and trends reports.",
		LongHelp: `Download sales and trends reports.

Examples:
  asc analytics sales --vendor "12345678" --type SALES --subtype SUMMARY --frequency DAILY --date "2024-01-20"
  asc analytics sales --vendor "12345678" --type SALES --subtype SUMMARY --frequency DAILY
  asc analytics sales --vendor "12345678" --type SALES --subtype SUMMARY --frequency WEEKLY --date "2024-01-15" # Monday start accepted
  asc analytics sales --vendor "12345678" --type SUBSCRIBER --subtype DETAILED --frequency DAILY
  asc analytics sales --vendor "12345678" --type SALES --subtype SUMMARY --frequency DAILY --date "2024-01-20" --allow-missing
  asc analytics sales --vendor "12345678" --type SALES --subtype SUMMARY --frequency DAILY --date "2024-01-20" --decompress
  asc analytics sales --vendor "12345678" --type SALES --subtype SUMMARY --frequency DAILY --date "2024-01-20" --output "reports/daily_sales.tsv.gz"
  asc analytics sales --vendor "12345678" --type SALES --subtype SUMMARY --frequency DAILY --since 30d --output-dir "./sales/daily"
  asc analytics sales --vendor "12345678" --type SALES --subtype SUMMARY --frequency MONTHLY --since "2026-01" --until "2026-06" --output-dir "./sales/monthly" --decompress

With --since, one request per report saves sales_report_{date}_{type}.tsv.gz
files in --output-dir. Dates without a report are skipped and named in the
receipt. Any other error stops the run and keeps the files saved so far; a rerun
downloads only the missing ones. File names hold only the date and type, so use a
separate --output-dir for each vendor, subtype, frequency, and version.

` + salesReportCombinationsHelp(),
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RejectOutputFormatAsPath(*output, "--output-format"); err != nil {
				return err
			}
			vendorNumber := d.ResolveVendorNumber(*vendor)
			if vendorNumber == "" {
				err := d.VendorNumberRequired()
				fmt.Fprintln(d.IO.ErrOut, "Downloads of one app are also in Analytics Reports, which need no vendor number: asc analytics requests --app APP_ID")
				return err
			}
			if strings.TrimSpace(*reportType) == "" {
				return d.RequiredFlag("--type")
			}
			if strings.TrimSpace(*reportSubType) == "" {
				return d.RequiredFlag("--subtype")
			}
			if strings.TrimSpace(*frequency) == "" {
				return d.RequiredFlag("--frequency")
			}
			salesType, err := normalizeSalesReportType(*reportType)
			if err != nil {
				return salesUsageError(
					d,
					shared.DiagnosticInvalidInput,
					"--type",
					err,
					shared.JSONHint(err.Error()+". Run asc analytics sales --help for combinations."),
				)
			}
			subType, err := normalizeSalesReportSubType(*reportSubType)
			if err != nil {
				return salesUsageError(
					d,
					shared.DiagnosticInvalidInput,
					"--subtype",
					err,
					shared.JSONHint(err.Error()+". Run asc analytics sales --help for combinations."),
				)
			}
			freq, err := normalizeSalesReportFrequency(*frequency)
			if err != nil {
				return salesUsageError(
					d,
					shared.DiagnosticInvalidInput,
					"--frequency",
					err,
					shared.JSONHint(err.Error()+". Run asc analytics sales --help for combinations."),
				)
			}
			ranged, err := salesReportRangeRequested(d, fs, strings.TrimSpace(*since), strings.TrimSpace(*outputDir))
			if err != nil {
				return err
			}
			reportDate := ""
			if !ranged {
				reportDate, err = normalizeReportDate(*date, freq)
			}
			if err != nil {
				dateCode := shared.DiagnosticRequiredInputMissing
				var dateHint shared.JSONHint = "Pass --date matching --frequency (required for WEEKLY, MONTHLY, and YEARLY reports)."
				var invalidDate *reportDateError
				if errors.As(err, &invalidDate) {
					dateCode = shared.DiagnosticInvalidInput
					dateHint = shared.JSONHint(invalidDate.hint)
				}
				return salesUsageError(d, dateCode, "--date", err, dateHint)
			}
			reportVersion, err := normalizeSalesReportVersion(*version, salesType, subType, freq)
			if err != nil {
				if SalesReportVersionHint(err) == "" {
					return salesUsageError(
						d,
						shared.DiagnosticInvalidInput,
						unsupportedSalesReportFlag(salesType, subType),
						err,
						shared.JSONHint("This --type supports --subtype (--frequency): "+salesReportTypeCombinations(salesType)+"."),
					)
				}
				return shared.NewErrorWithCause(d.UsageErr(fmt.Errorf("analytics sales: %w", err)), err)
			}
			if salesType == asc.SalesReportTypeInstalls {
				fmt.Fprintln(d.IO.ErrOut, "Warning: the INSTALLS report type is deprecated. Apple stopped generating new INSTALLS reports on November 4, 2026; reports generated before then can still be downloaded.")
			}

			if ranged {
				return runSalesReportRange(ctx, d, salesReportRange{
					since: strings.TrimSpace(*since), until: strings.TrimSpace(*until), outputDir: strings.TrimSpace(*outputDir),
					params: asc.SalesReportParams{
						VendorNumber: vendorNumber, ReportType: salesType, ReportSubType: subType, Frequency: freq, Version: reportVersion,
					},
					decompress: *decompress, outputFormat: *outputFlags.OutputFormat, pretty: *outputFlags.Pretty,
				})
			}

			outputDate := reportDate
			if outputDate == "" {
				outputDate = "latest"
			}
			compressedPath, decompressedPath := shared.ResolveReportOutputPaths(*output, defaultSalesReportOutput(outputDate, salesType), ".tsv", *decompress)
			if !*allowMissing {
				if err := d.CheckReportOutputsAvailable(compressedPath, decompressedPath); err != nil {
					return fmt.Errorf("analytics sales: %w", err)
				}
			}

			var outputErr error
			compressedSize, err := d.DownloadReportToFile(ctx, compressedPath, func(requestCtx context.Context, client *asc.Client) (*asc.ReportDownload, error) {
				params := asc.SalesReportParams{
					VendorNumber:  vendorNumber,
					ReportType:    salesType,
					ReportSubType: subType,
					Frequency:     freq,
					ReportDate:    reportDate,
					Version:       reportVersion,
				}
				report, err := client.GetSalesReport(requestCtx, params)
				if apiErr, ok := errors.AsType[*asc.APIError](err); ok && reportDate == "" && isMissingSalesReportError(err) && isReportNotPublishedDetail(apiErr) {
					// Apple's own default can be a day it has not published yet.
					reportDate = formatSalesPeriod(freq, latestPublishedSalesPeriod(freq, d.Now()))
					params.ReportDate = reportDate
					fmt.Fprintf(d.IO.ErrOut, "Note: Apple has not published its newest daily report yet; reading the report for %s.\n", reportDate)
					report, err = client.GetSalesReport(requestCtx, params)
				}
				if err != nil || !*allowMissing {
					return report, err
				}
				if outputErr = d.CheckReportOutputsAvailable(compressedPath, decompressedPath); outputErr != nil {
					_ = report.Body.Close()
					return nil, outputErr
				}
				return report, nil
			})
			if outputErr != nil {
				return fmt.Errorf("analytics sales: %w", outputErr)
			}
			if err != nil {
				if *allowMissing && isMissingSalesReportError(err) {
					available := false
					return d.PrintOutput(&asc.SalesReportResult{
						VendorNumber:  vendorNumber,
						ReportType:    string(salesType),
						ReportSubType: string(subType),
						Frequency:     string(freq),
						ReportDate:    reportDate,
						Version:       string(reportVersion),
						Available:     &available,
					}, *outputFlags.OutputFormat, *outputFlags.Pretty)
				}
				err = fmt.Errorf("analytics sales: %w", err)
				retry := salesReportRetry{
					vendor:     strings.TrimSpace(*vendor),
					reportType: salesType,
					subType:    subType,
					frequency:  freq,
					decompress: *decompress,
				}
				if strings.TrimSpace(*version) != "" {
					retry.version = reportVersion
				}
				now := d.Now()
				if isMissingSalesReportError(err) {
					noSales := isPublishedWithoutSales(err, freq, reportDate, now)
					dateParam := ""
					if !noSales && strings.TrimSpace(*date) != "" {
						dateParam = "--date"
					}
					return shared.WithDiagnostic(
						&shared.HintedError{
							Err: salesReportUnavailableError{
								error:      err,
								noSales:    noSales,
								reportType: salesType,
							},
							Hint: missingSalesReportHint(err, retry, reportDate, now),
						},
						shared.DiagnosticResourceNotFound,
						dateParam,
					)
				}
				if apiErr, ok := errors.AsType[*asc.APIError](err); ok && apiErr.HTTPStatusCode() == http.StatusGone {
					hint := expiredSalesReportHint(freq, "--date")
					dateParam := ""
					if strings.TrimSpace(*date) != "" {
						dateParam = "--date"
					}
					return shared.WithDiagnostic(
						shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint}, shared.JSONHint(hint)),
						shared.DiagnosticResourceNotFound,
						dateParam,
					)
				}
				if apiErr, ok := errors.AsType[*asc.APIError](err); ok && apiErr.HTTPStatusCode() >= http.StatusInternalServerError {
					if hint := scheduledSalesReportHint(retry, reportDate, now); hint != "" {
						return &shared.HintedError{Err: err, Hint: errfmt.Classify(err).Hint + " " + hint}
					}
				}
				return err
			}

			var decompressedSize int64
			if *decompress {
				decompressedSize, err = d.DecompressGzipFile(ctx, compressedPath, decompressedPath)
				if err != nil {
					return fmt.Errorf("analytics sales: %w", err)
				}
			}

			result := &asc.SalesReportResult{
				VendorNumber:     vendorNumber,
				ReportType:       string(salesType),
				ReportSubType:    string(subType),
				Frequency:        string(freq),
				ReportDate:       reportDate,
				Version:          string(reportVersion),
				FilePath:         compressedPath,
				FileSize:         compressedSize,
				Decompressed:     *decompress,
				DecompressedPath: decompressedPath,
				DecompressedSize: decompressedSize,
			}

			return d.PrintOutput(result, *outputFlags.OutputFormat, *outputFlags.Pretty)
		},
	}
}

func defaultSalesReportOutput(date string, reportType asc.SalesReportType) string {
	return fmt.Sprintf("sales_report_%s_%s.tsv.gz", date, reportType)
}

func salesUsageError(d *shared.Deps, code shared.DiagnosticCode, param string, err error, hint shared.JSONHint) error {
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(
			d.UsageErr(fmt.Errorf("analytics sales: %w", err)),
			hint,
		),
		code,
		param,
	)
}

// expiredSalesReportHint explains an HTTP 410 for a report past the retention
// Apple documents: daily, weekly and monthly reports are kept for one year
// after they become available and yearly reports for ten years.
func expiredSalesReportHint(freq asc.SalesReportFrequency, dateFlag string) string {
	retention := "one year"
	if freq == asc.SalesReportFrequencyYearly {
		retention = "ten years"
	}
	return fmt.Sprintf("Apple keeps %s reports for %s after they become available and does not regenerate expired ones, so repeating this request cannot succeed. Pass a %s inside that window.", freq, retention, dateFlag)
}

func isNoSalesAPIError(err error) bool {
	var apiErr *asc.APIError
	return errors.As(err, &apiErr) && apiErr != nil && isNoSalesDetail(apiErr)
}

func isMissingSalesReportError(err error) bool {
	if !errors.Is(err, asc.ErrNotFound) {
		return false
	}

	var apiErr *asc.APIError
	if !errors.As(err, &apiErr) || apiErr == nil {
		return false
	}

	return isNoSalesDetail(apiErr) ||
		(apiErr.StatusCode == http.StatusNotFound && isReportNotPublishedDetail(apiErr))
}

func isReportNotPublishedDetail(apiErr *asc.APIError) bool {
	return strings.HasPrefix(normalizedSalesDetail(apiErr), "report is not available yet.")
}

func isNoSalesDetail(apiErr *asc.APIError) bool {
	detail := normalizedSalesDetail(apiErr)
	return strings.Contains(detail, "no sales for the date specified") ||
		strings.Contains(detail, "no pre-orders for the date specified")
}

func normalizedSalesDetail(apiErr *asc.APIError) string {
	return strings.ToLower(strings.TrimSpace(apiErr.Detail))
}
