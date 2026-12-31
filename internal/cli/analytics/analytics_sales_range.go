package analytics

import (
	"bufio"
	"compress/flate"
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

type salesReportRange struct {
	since, until, outputDir string
	// params is the request of every report except its date.
	params       asc.SalesReportParams
	decompress   bool
	outputFormat string
	pretty       bool
}

// salesReportRangeRequested reports whether a range flag was given, and rejects
// a range that names no start or directory or is mixed with a single report.
func salesReportRangeRequested(d *shared.Deps, fs *flag.FlagSet, since, outputDir string) (bool, error) {
	if !shared.FlagProvided(fs, "since", "until", "output-dir") {
		return false, nil
	}
	for _, name := range []string{"date", "output", "allow-missing"} {
		if shared.FlagProvided(fs, name) {
			err := d.InvalidUsageErrorf("--%s cannot be combined with --since, --until, or --output-dir", name)
			return true, shared.WithDiagnostic(err, shared.DiagnosticConflictingInput, "--"+name)
		}
	}
	if since == "" {
		return true, d.RequiredFlag("--since")
	}
	if outputDir == "" {
		return true, d.RequiredFlag("--output-dir")
	}
	if shared.FlagProvided(fs, "until") {
		return true, d.RejectBlankFlags(fs, "until")
	}
	return true, nil
}

// salesReportRangeDates returns the --date value of every report from since to
// until. Without until, the range ends with the latest report that Apple's
// availability schedule says is out.
func salesReportRangeDates(freq asc.SalesReportFrequency, since, until string, now time.Time) ([]string, error) {
	local := now.In(salesReportPacific())
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	latestEnd := latestPublishedSalesPeriod(freq, now)
	latest := formatSalesPeriod(freq, latestEnd)

	if freq == asc.SalesReportFrequencyDaily {
		// Count days back from the latest report, so 30d is 30 reports at any hour.
		dayAfterLatest := time.Date(latestEnd.Year(), latestEnd.Month(), latestEnd.Day()+1, 0, 0, 0, 0, time.UTC)
		date, err := parseAnalyticsSince(since, dayAfterLatest)
		if err != nil {
			return nil, &reportDateError{flag: "--since", message: err.Error(), hint: "Pass --since as YYYY-MM-DD, or as a number of days such as 30d."}
		}
		since = date
	}
	start, startTime, err := normalizeCompareRangeBoundary(since, freq, "--since")
	if err != nil {
		return nil, err
	}
	end := latest
	if until != "" {
		if end, _, err = normalizeCompareRangeBoundary(until, freq, "--until"); err != nil {
			return nil, err
		}
	}
	for _, boundary := range []struct{ flag, date string }{{"--since", start}, {"--until", end}} {
		if periodEnd, ok := salesPeriodEnd(freq, boundary.date); ok && periodEnd.Format(time.DateOnly) > today.Format(time.DateOnly) {
			return nil, &reportDateError{
				flag:    boundary.flag,
				message: fmt.Sprintf("%s %s is in the future: that %s report covers days up to %s", boundary.flag, boundary.date, freq, periodEnd.Format(time.DateOnly)),
				hint:    fmt.Sprintf("The latest %s report that should be published is %s.", freq, latest),
			}
		}
	}
	_, endTime, err := normalizeCompareRangeBoundary(end, freq, "--until")
	if err != nil {
		return nil, err
	}
	if endTime.Before(startTime) {
		if until == "" {
			return nil, &reportDateError{
				flag:    "--since",
				message: fmt.Sprintf("--since %s is after the latest published %s report, %s", start, freq, latest),
				hint:    "Pass an earlier --since.",
			}
		}
		return nil, &reportDateError{
			flag:    "--until",
			message: fmt.Sprintf("--until %s must not be before --since %s", end, start),
			hint:    "Pass --until on or after --since.",
		}
	}
	return generateReportDates(start, end, freq)
}

// runSalesReportRange saves one report per date, oldest first, and keeps the
// files that are already in the directory.
func runSalesReportRange(ctx context.Context, d *shared.Deps, opts salesReportRange) error {
	dates, err := salesReportRangeDates(opts.params.Frequency, opts.since, opts.until, d.Now())
	if err != nil {
		if invalid, ok := errors.AsType[*reportDateError](err); ok {
			return salesUsageError(d, shared.DiagnosticInvalidInput, invalid.flag, err, shared.JSONHint(invalid.hint))
		}
		return d.UsageErr(fmt.Errorf("analytics sales: %w", err))
	}
	if _, err := shared.ValidateOutputFormat(opts.outputFormat, opts.pretty); err != nil {
		return d.UsageErr(err)
	}

	opts.outputDir = filepath.Clean(opts.outputDir)
	outputDir := opts.outputDir
	absolute, err := d.Abs(outputDir)
	if err != nil {
		return fmt.Errorf("analytics sales: resolve output directory: %w", err)
	}
	root, err := rootfs.New(absolute)
	if err != nil {
		return fmt.Errorf("analytics sales: %w", salesReportRangeDirError(fmt.Errorf("open output directory: %w", err)))
	}
	defer root.Close()

	result := &asc.SalesReportRangeResult{
		VendorNumber:  opts.params.VendorNumber,
		ReportType:    string(opts.params.ReportType),
		ReportSubType: string(opts.params.ReportSubType),
		Frequency:     string(opts.params.Frequency),
		Version:       string(opts.params.Version),
		Since:         dates[0],
		Until:         dates[len(dates)-1],
		OutputDir:     outputDir,
		Reports:       make([]asc.SalesReportRangeReport, len(dates)),
	}
	existing, needsClient := 0, false
	for i, date := range dates {
		report := &result.Reports[i]
		report.ReportDate, report.Status = date, asc.SalesReportRangeMissing
		if err := findSalesRangeFiles(root, outputDir, opts, report); err != nil {
			return fmt.Errorf("analytics sales: %s: %w", date, salesReportRangeDirError(err))
		}
		if report.FilePath == "" {
			needsClient = true
			continue
		}
		existing++
		if !opts.decompress || report.DecompressedPath != "" {
			report.Status = asc.SalesReportRangeExisting
		}
	}
	if existing > 0 {
		fmt.Fprintf(d.IO.ErrOut, "Note: %s already has %d of the %d reports. They are kept, without checking that they are for this vendor, subtype, frequency, and version; use a separate --output-dir for each.\n", outputDir, existing, len(dates))
	}
	var client *asc.Client
	if needsClient {
		if client, err = d.ReportClient(); err != nil {
			return fmt.Errorf("analytics sales: %w", err)
		}
	}

	ctx = shared.WithRateLimitWaits(ctx, d)
	var failure error
	for i := range result.Reports {
		report := &result.Reports[i]
		if report.Status != asc.SalesReportRangeMissing {
			continue
		}
		err := saveSalesRangeReport(ctx, d, client, root, opts, report)
		if isMissingSalesReportError(err) {
			report.Status = asc.SalesReportRangeUnavailable
			if countsAsZeroSales(err, opts.params.Frequency, report.ReportDate, d.Now()) {
				report.Status = asc.SalesReportRangeNoSales
			}
			continue
		}
		if err != nil {
			failure = salesReportRangeFailure(fmt.Errorf("analytics sales: %s: %w", report.ReportDate, err), opts.params.Frequency)
			break
		}
	}

	noteSalesReportRangeGaps(d, result, failure)
	if err := d.PrintOutput(result, opts.outputFormat, opts.pretty); err != nil {
		return errors.Join(failure, fmt.Errorf("analytics sales: failed to print receipt for the files in %q: %w", outputDir, err))
	}
	return shared.NewReportedError(failure)
}

// salesReportRangeNames returns the file names of the report for date.
func salesReportRangeNames(opts salesReportRange, date string) (string, string) {
	return shared.ResolveReportOutputPaths("", defaultSalesReportOutput(date, opts.params.ReportType), ".tsv", opts.decompress)
}

// findSalesRangeFiles records the files of report that an earlier run saved.
// Files are published whole, so one with the final name is complete. An empty
// .tsv.gz, or a .tsv without its .tsv.gz, came from elsewhere and is refused.
func findSalesRangeFiles(root rootfs.Root, outputDir string, opts salesReportRange, report *asc.SalesReportRangeReport) error {
	opts.decompress = true
	compressed, decompressed := salesReportRangeNames(opts, report.ReportDate)
	compressedSize, compressedErr := statSalesRangeFile(root, compressed)
	if compressedErr != nil && !errors.Is(compressedErr, os.ErrNotExist) {
		return compressedErr
	}
	decompressedSize, decompressedErr := statSalesRangeFile(root, decompressed)
	if decompressedErr != nil && !errors.Is(decompressedErr, os.ErrNotExist) {
		return decompressedErr
	}
	if compressedErr == nil && compressedSize == 0 {
		return salesRangeFileConflict(fmt.Errorf("%q is empty", compressed))
	}
	if compressedErr != nil && decompressedErr == nil {
		return salesRangeFileConflict(fmt.Errorf("%q exists without %q, so they cannot be matched", decompressed, compressed))
	}
	if compressedErr == nil {
		report.FilePath, report.FileSize = filepath.Join(outputDir, compressed), compressedSize
	}
	if decompressedErr == nil {
		report.DecompressedPath, report.DecompressedSize = filepath.Join(outputDir, decompressed), decompressedSize
	}
	return nil
}

func salesRangeFileConflict(err error) error {
	const hint = "Move that file away and rerun to download the report again, or pass another --output-dir."
	return shared.WithDiagnostic(shared.WithRecoveryHints(shared.NewValidationError(err), hint, hint), shared.DiagnosticResourceConflict, "--output-dir")
}

func statSalesRangeFile(root rootfs.Root, name string) (int64, error) {
	file, err := root.OpenFile(name)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// saveSalesRangeReport makes the files of report that do not exist yet.
func saveSalesRangeReport(ctx context.Context, d *shared.Deps, client *asc.Client, root rootfs.Root, opts salesReportRange, report *asc.SalesReportRangeReport) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	compressed, decompressed := salesReportRangeNames(opts, report.ReportDate)
	status := asc.SalesReportRangeExisting
	if report.FilePath == "" {
		params := opts.params
		params.ReportDate = report.ReportDate
		size, err := shared.WaitOutRateLimit(ctx, func() (int64, error) {
			return d.DownloadReport(ctx, func(requestCtx context.Context) (*asc.ReportDownload, error) {
				download, err := client.GetSalesReport(requestCtx, params)
				if err != nil {
					return nil, err
				}
				body := bufio.NewReader(download.Body)
				if _, err := body.Peek(1); err != nil {
					_ = download.Body.Close()
					if !errors.Is(err, io.EOF) {
						return nil, shared.MarkDownloadDeadline(err)
					}
					return nil, shared.WithDiagnostic(shared.NewValidationError(errors.New("App Store Connect sent an empty report; no file was saved")), shared.DiagnosticFileInvalidFormat, "")
				}
				download.Body = struct {
					io.Reader
					io.Closer
				}{body, download.Body}
				return download, nil
			}, func(reader io.Reader) (int64, error) {
				size, err := root.CreateNewFrom(compressed, reader, 0o600)
				return size, salesReportRangeDirError(err)
			})
		})
		if err != nil {
			return err
		}
		status = asc.SalesReportRangeDownloaded
		report.FilePath, report.FileSize = filepath.Join(opts.outputDir, compressed), size
	}
	if opts.decompress && report.DecompressedPath == "" {
		size, err := decompressSalesRangeFile(ctx, root, compressed, decompressed)
		if err != nil {
			return err
		}
		report.DecompressedPath, report.DecompressedSize = filepath.Join(opts.outputDir, decompressed), size
	}
	report.Status = status
	return nil
}

func decompressSalesRangeFile(ctx context.Context, root rootfs.Root, compressed, decompressed string) (int64, error) {
	source, err := root.OpenFile(compressed)
	if err != nil {
		return 0, salesReportRangeDirError(err)
	}
	defer source.Close()
	size := int64(0)
	reader, err := gzip.NewReader(shared.ContextReader(ctx, source))
	if err == nil {
		defer reader.Close()
		size, err = root.WithBeforePublish(ctx.Err).CreateNewFrom(decompressed, reader, 0o600)
	}
	if err == nil {
		return size, nil
	}
	err = fmt.Errorf("decompress %q: %w", compressed, err)
	if !isIncompleteGzip(err) {
		return 0, salesReportRangeDirError(err)
	}
	const hint = "The .tsv.gz file is not complete gzip data, and a rerun keeps it. Read it directly, or move it away and rerun to download it again."
	err = &shared.HintedError{Err: shared.NewValidationError(err), Hint: hint}
	return 0, shared.WithDiagnostic(shared.WithJSONRecoveryHint(err, hint), shared.DiagnosticFileInvalidFormat, "--decompress")
}

func isIncompleteGzip(err error) bool {
	_, corrupt := errors.AsType[flate.CorruptInputError](err)
	return corrupt || errors.Is(err, gzip.ErrHeader) || errors.Is(err, gzip.ErrChecksum) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
}

// salesReportRangeDirError types a local filesystem failure in --output-dir.
func salesReportRangeDirError(err error) error {
	if errors.Is(err, rootfs.ErrSymlink) {
		const hint = "Reports are saved only as real files in --output-dir. Move the symlink away, or pass another directory."
		err = &shared.HintedError{Err: shared.NewValidationError(err), Hint: hint}
		return shared.WithDiagnostic(shared.WithJSONRecoveryHint(err, hint), shared.DiagnosticInvalidInput, "--output-dir")
	}
	return analyticsOutputDirError(err)
}

func isExpiredSalesReportError(err error) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	return ok && apiErr.HTTPStatusCode() == http.StatusGone
}

func salesReportRangeFailure(err error, freq asc.SalesReportFrequency) error {
	if !isExpiredSalesReportError(err) {
		return err
	}
	hint := expiredSalesReportHint(freq, "--since")
	return shared.WithDiagnostic(shared.WithRecoveryHints(err, hint, shared.JSONHint(hint)), shared.DiagnosticResourceNotFound, "--since")
}

// noteSalesReportRangeGaps names the dates without a file on stderr.
func noteSalesReportRangeGaps(d *shared.Deps, result *asc.SalesReportRangeResult, failure error) {
	dates := map[string][]string{}
	for _, report := range result.Reports {
		dates[report.Status] = append(dates[report.Status], report.ReportDate)
	}
	total := len(result.Reports)
	if missing := dates[asc.SalesReportRangeMissing]; len(missing) > 0 {
		first, last := missing[0], missing[len(missing)-1]
		fmt.Fprintf(d.IO.ErrOut, "Note: stopped at %s; %d of the %d reports up to %s are missing. The receipt lists them with status %q.\n", first, len(missing), total, last, asc.SalesReportRangeMissing)
		if !isExpiredSalesReportError(failure) {
			fmt.Fprintf(d.IO.ErrOut, "Once the error below is resolved, run the same command with --since %s --until %s to continue; files already saved are kept.\n", first, last)
		}
		return
	}
	unavailable := dates[asc.SalesReportRangeUnavailable]
	if len(unavailable)+len(dates[asc.SalesReportRangeNoSales]) == total {
		fmt.Fprintf(d.IO.ErrOut, "Note: no files were saved. Apple has no %s report for any date from %s to %s.\n", result.Frequency, result.Since, result.Until)
	}
	if len(unavailable) > 0 {
		fmt.Fprintf(d.IO.ErrOut, "Note: these reports are not available, and a later run may find them: %s.\n", strings.Join(unavailable, ", "))
	}
}
