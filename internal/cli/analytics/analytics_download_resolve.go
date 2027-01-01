package analytics

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

var (
	analyticsResolveFlags = []string{"report", "app", "category", "granularity", "since", "create-request"}
	analyticsInstanceIDs  = []string{"request-id", "instance-id", "segment-id", "all-segments", "output"}
)

type analyticsResolvedDownload struct {
	app, report, category, granularity, since, outputDir string
	createRequest, decompress                            bool
	outputFormat                                         string
	pretty                                               bool
}

// analyticsResolveRequested reports whether a resolving flag was set, and
// rejects mixing them with the flags that name a request and instance.
func analyticsResolveRequested(d *shared.Deps, fs *flag.FlagSet) (bool, error) {
	provided := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	resolving := slices.IndexFunc(analyticsResolveFlags, func(name string) bool { return provided[name] })
	if resolving < 0 {
		return false, nil
	}
	for _, name := range analyticsInstanceIDs {
		if provided[name] {
			err := d.InvalidUsageErrorf("--%s cannot be combined with --%s", analyticsResolveFlags[resolving], name)
			parameter := name
			if name == "output" {
				parameter = analyticsResolveFlags[resolving]
			}
			return true, shared.WithDiagnostic(err, shared.DiagnosticConflictingInput, "--"+parameter)
		}
	}
	return true, nil
}

func runAnalyticsResolvedDownload(ctx context.Context, d *shared.Deps, opts analyticsResolvedDownload) (resultErr error) {
	report := strings.TrimSpace(opts.report)
	if report == "" {
		return d.RequiredFlag("--report")
	}
	appID := d.ResolveAppID(opts.app)
	if appID == "" {
		return d.RequiredFlag("--app")
	}
	if strings.TrimSpace(opts.since) == "" {
		return d.RequiredFlag("--since")
	}
	since, err := parseAnalyticsSince(opts.since, d.Now())
	if err != nil {
		return d.UsageErr(err)
	}
	outputDir := strings.TrimSpace(opts.outputDir)
	if outputDir == "" {
		return d.RequiredFlag("--output-dir")
	}
	granularity := strings.ToUpper(strings.TrimSpace(opts.granularity))
	if !slices.Contains([]string{"DAILY", "WEEKLY", "MONTHLY"}, granularity) {
		return d.InvalidUsageError("--granularity must be one of: DAILY, WEEKLY, MONTHLY")
	}
	category := strings.ToUpper(strings.TrimSpace(opts.category))
	if category != "" && !slices.Contains(analyticsReportCategories, category) {
		return d.InvalidUsageErrorf("--category must be one of: %s", strings.Join(analyticsReportCategories, ", "))
	}
	if _, err := shared.ValidateOutputFormat(opts.outputFormat, opts.pretty); err != nil {
		return d.UsageErr(err)
	}

	outputDir = filepath.Clean(outputDir)
	output, err := openAnalyticsOutput(d, outputDir)
	if err != nil {
		return err
	}
	defer output.close()

	client, err := d.Client()
	if err != nil {
		return err
	}
	ctx = shared.WithRateLimitWaits(ctx, d)
	result := &asc.AnalyticsReportResolvedDownloadResult{AppID: appID, Granularity: granularity, Since: since, OutputDir: outputDir}
	created, err := resolveAnalyticsDownloadRequest(ctx, d, client, appID, opts.createRequest, result)
	if err != nil {
		return err
	}
	selected, err := resolveAnalyticsDownloadReport(ctx, d, client, result.RequestID, report, category, created)
	if err != nil {
		return err
	}
	result.ReportID, result.ReportName, result.Category = selected.ID, selected.Attributes.Name, selected.Attributes.Category

	instances, err := fetchAnalyticsReportInstances(ctx, d, client, selected.ID, asc.WithAnalyticsReportInstancesGranularities([]string{granularity}))
	if err != nil {
		return fmt.Errorf("failed to fetch instances: %w", err)
	}
	instances = slices.DeleteFunc(instances, func(instance asc.Resource[asc.AnalyticsReportInstanceAttributes]) bool {
		return instance.Attributes.ProcessingDate < since
	})
	if len(instances) == 0 {
		err := analyticsNotReadyError(fmt.Errorf("report %q has no %s instances processed on or after %s", selected.ID, granularity, since))
		return shared.WithRecoveryTemplate(err, "List the processing dates Apple has produced with asc analytics instances list --report-id REPORT_ID --granularity GRANULARITY --paginate.",
			"REPORT_ID", strconv.Quote(selected.ID), "GRANULARITY", granularity)
	}
	sort.Slice(instances, func(i, j int) bool {
		a, b := &instances[i], &instances[j]
		return cmp.Or(cmp.Compare(a.Attributes.ProcessingDate, b.Attributes.ProcessingDate), cmp.Compare(a.ID, b.ID)) < 0
	})

	if err := output.create(); err != nil {
		return err
	}
	saved := output
	published := make([]map[string]os.FileInfo, len(instances))
	if output.name != "" {
		if err := output.dir.Mkdir(output.name, 0o700); err != nil {
			if errors.Is(err, os.ErrExist) {
				return analyticsOutputDirExists(outputDir)
			}
			return analyticsOutputDirError(fmt.Errorf("create output directory: %w", err))
		}
		info, err := output.dir.Lstat(output.name)
		if err != nil {
			return analyticsOutputDirError(fmt.Errorf("inspect output directory: %w", err))
		}
		defer func() {
			if resultErr == nil {
				return
			}
			err := checkAnalyticsStagingDirectory(output.dir, output.name, info)
			if err != nil {
				err = fmt.Errorf("remove output directory %q: %w", outputDir, err)
			} else if err = removeAnalyticsInstances(output.dir, output.name, result.Instances, published); err == nil {
				err = removeEmptyAnalyticsDirectory(output.dir, output.name, outputDir)
			}
			resultErr = errors.Join(resultErr, err)
		}()
		if saved, err = output.enter(output.name); err != nil {
			return err
		}
		defer saved.close()
	} else {
		defer func() {
			if resultErr == nil {
				return
			}
			resultErr = errors.Join(resultErr, removeAnalyticsInstances(output.dir, "", result.Instances, published))
		}()
	}
	result.Instances = make([]asc.AnalyticsReportInstanceDownload, len(instances))
	segmentSem := make(chan struct{}, analyticsDownloadConcurrency)
	if err := runAnalyticsDownloads(ctx, len(instances), make(chan struct{}, analyticsDownloadConcurrency), func(ctx context.Context, i int) error {
		instance := instances[i]
		name := sanitizeAnalyticsFilenameComponent(instance.Attributes.ProcessingDate + "_" + instance.ID)
		instanceOutput := saved
		instanceOutput.name = name
		receipt, err := downloadAnalyticsInstanceInto(ctx, d, client, result.RequestID, instance.ID, filepath.Join(outputDir, name), &instanceOutput, opts.decompress, segmentSem)
		if err != nil {
			return fmt.Errorf("instance %q: %w", instance.ID, err)
		}
		result.Instances[i] = asc.AnalyticsReportInstanceDownload{
			InstanceID: instance.ID, ProcessingDate: instance.Attributes.ProcessingDate, OutputDir: receipt.OutputDir, Segments: receipt.Segments,
		}
		files := map[string]os.FileInfo{".": nil}
		for _, segment := range receipt.Segments {
			files[filepath.Base(segment.FilePath)] = nil
			if segment.DecompressedPath != "" {
				files[filepath.Base(segment.DecompressedPath)] = nil
			}
		}
		for file := range files {
			if files[file], err = saved.dir.Lstat(filepath.Join(name, file)); err != nil {
				return analyticsOutputDirError(fmt.Errorf("inspect instance directory: %w", err))
			}
		}
		published[i] = files
		return nil
	}); err != nil {
		return err
	}
	if anchored, err := saved.root.ContainsAnchoredPath(saved.path, saved.dir); err != nil {
		return analyticsOutputDirError(fmt.Errorf("verify output directory: %w", err))
	} else if !anchored {
		return errors.New("output directory changed during download")
	}
	if err := d.PrintOutput(result, opts.outputFormat, opts.pretty); err != nil {
		return errors.Join(errors.New("failed to print receipt"), err)
	}
	return nil
}

func resolveAnalyticsDownloadRequest(ctx context.Context, d *shared.Deps, client *asc.Client, appID string, create bool, result *asc.AnalyticsReportResolvedDownloadResult) (bool, error) {
	requests, err := shared.WaitOutRateLimit(ctx, func() (*asc.AnalyticsReportRequestsResponse, error) {
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		return listAnalyticsReportRequestsForReuse(requestCtx, client, appID)
	})
	if err != nil {
		return false, err
	}
	for _, accessType := range []asc.AnalyticsAccessType{asc.AnalyticsAccessTypeOngoing, asc.AnalyticsAccessTypeOneTimeSnapshot} {
		if request, ok := findReusableAnalyticsReportRequest(requests, accessType); ok {
			result.RequestID, result.AccessType = request.ID, string(accessType)
			return false, nil
		}
	}
	if !create {
		err := analyticsNotFoundError(fmt.Errorf("no active analytics report request for app %q", appID), "--app")
		return false, shared.WithRecoveryTemplate(err, "Create one with asc analytics request --app APP_ID --access-type ONGOING --reuse-existing, or add --create-request. Apple then needs up to 48 hours to produce the first reports.",
			"APP_ID", strconv.Quote(appID))
	}
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	request, err := createOrReuseAnalyticsReportRequest(requestCtx, d, client, appID, asc.AnalyticsAccessTypeOngoing)
	if err != nil {
		return false, err
	}
	result.RequestID, result.AccessType = request.RequestID, request.AccessType
	return request.Created, nil
}

func resolveAnalyticsDownloadReport(ctx context.Context, d *shared.Deps, client *asc.Client, requestID, report, category string, created bool) (asc.Resource[asc.AnalyticsReportAttributes], error) {
	reports, _, err := fetchAnalyticsReports(ctx, d, client, requestID, analyticsMaxLimit, "", true)
	if err != nil {
		return asc.Resource[asc.AnalyticsReportAttributes]{}, err
	}
	if len(reports) == 0 {
		message := fmt.Sprintf("analytics report request %q has no reports yet", requestID)
		var hint shared.JSONHint = "Apple needs up to 48 hours to produce the first reports for a new request; rerun the same command later."
		if created {
			message = fmt.Sprintf("created analytics report request %q; Apple has not produced its reports yet", requestID)
			hint = "Apple needs up to 48 hours to produce the first reports; rerun the same command later without --create-request."
		}
		return asc.Resource[asc.AnalyticsReportAttributes]{}, shared.WithRecoveryTemplate(analyticsNotReadyError(errors.New(message)), hint)
	}
	var matches []asc.Resource[asc.AnalyticsReportAttributes]
	for _, candidate := range reports {
		if (candidate.ID == report || strings.EqualFold(strings.TrimSpace(candidate.Attributes.Name), report)) &&
			(category == "" || candidate.Attributes.Category == category) {
			matches = append(matches, candidate)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		err := analyticsNotFoundError(fmt.Errorf("report %q not found for request %q", report, requestID), "--report")
		return asc.Resource[asc.AnalyticsReportAttributes]{}, shared.WithRecoveryTemplate(err, "List the report names with asc analytics reports list --request-id REQUEST_ID --paginate.",
			"REQUEST_ID", strconv.Quote(requestID))
	}
	candidates := make([]shared.AmbiguousCandidate, 0, len(matches))
	for _, match := range matches {
		candidates = append(candidates, shared.AmbiguousCandidate{ID: match.ID, Label: match.Attributes.Name, Extra: match.Attributes.Category})
	}
	return asc.Resource[asc.AnalyticsReportAttributes]{}, &shared.AmbiguousSelectionError{
		Kind: "report", Description: strconv.Quote(report), Flag: "--report", Candidates: candidates,
		Hint: "Pass the report ID to --report, or narrow the match with --category.",
	}
}

// removeAnalyticsInstances removes the segment files of finished instances and
// their directories from parent. Files that this run did not write or that
// changed since stay, and so does a directory that was replaced.
func removeAnalyticsInstances(dir *os.Root, parent string, instances []asc.AnalyticsReportInstanceDownload, published []map[string]os.FileInfo) error {
	var errs []error
	for i, instance := range instances {
		if published[i] == nil {
			continue
		}
		name := filepath.Join(parent, filepath.Base(instance.OutputDir))
		if err := removeAnalyticsSegments(dir, name, published[i]); err != nil {
			errs = append(errs, fmt.Errorf("remove instance directory %q: %w", instance.OutputDir, err))
			continue
		}
		errs = append(errs, removeEmptyAnalyticsDirectory(dir, name, instance.OutputDir))
	}
	return errors.Join(errs...)
}

func removeAnalyticsSegments(dir *os.Root, name string, published map[string]os.FileInfo) error {
	opened, err := dir.OpenRoot(name)
	if err != nil {
		return err
	}
	defer opened.Close()
	if current, err := opened.Stat("."); err != nil || !os.SameFile(published["."], current) {
		return errors.Join(errors.New("it was replaced during the download"), err)
	}
	for file, written := range published {
		if file == "." {
			continue
		}
		current, err := opened.Lstat(file)
		if err == nil && os.SameFile(written, current) && written.Size() == current.Size() && written.ModTime().Equal(current.ModTime()) {
			err = opened.Remove(file)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func removeEmptyAnalyticsDirectory(dir *os.Root, name, displayPath string) error {
	err := dir.Remove(name)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if entries, readErr := fs.ReadDir(dir.FS(), filepath.ToSlash(name)); readErr == nil && len(entries) > 0 {
		return fmt.Errorf("kept %q: it holds %q, which is not from this download or changed since", displayPath, entries[0].Name())
	}
	return fmt.Errorf("remove directory %q: %w", displayPath, err)
}

// parseAnalyticsSince accepts a number of days before now, such as 30d, or a
// YYYY-MM-DD date, and returns the UTC date it names.
func parseAnalyticsSince(value string, now time.Time) (string, error) {
	value = strings.TrimSpace(value)
	if days, ok := strings.CutSuffix(value, "d"); ok {
		if count, err := strconv.Atoi(days); err == nil && count > 0 {
			return now.UTC().AddDate(0, 0, -count).Format(time.DateOnly), nil
		}
	} else if date, err := time.Parse(time.DateOnly, value); err == nil {
		return date.Format(time.DateOnly), nil
	}
	return "", errors.New("--since must be a number of days such as 30d, or a YYYY-MM-DD date")
}
