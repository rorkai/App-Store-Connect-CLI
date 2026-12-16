package analytics

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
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
			err := d.UsageErrorf("--%s cannot be combined with --%s", analyticsResolveFlags[resolving], name)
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
		return d.UsageError(err.Error())
	}
	outputDir := strings.TrimSpace(opts.outputDir)
	if outputDir == "" {
		return d.RequiredFlag("--output-dir")
	}
	granularity := strings.ToUpper(strings.TrimSpace(opts.granularity))
	if !slices.Contains([]string{"DAILY", "WEEKLY", "MONTHLY"}, granularity) {
		return d.UsageError("--granularity must be one of: DAILY, WEEKLY, MONTHLY")
	}
	category := strings.ToUpper(strings.TrimSpace(opts.category))
	if category != "" && !slices.Contains(analyticsReportCategories, category) {
		return d.UsageErrorf("--category must be one of: %s", strings.Join(analyticsReportCategories, ", "))
	}
	if _, err := shared.ValidateOutputFormat(opts.outputFormat, opts.pretty); err != nil {
		return d.UsageError(err.Error())
	}

	outputDir = filepath.Clean(outputDir)
	root, parent, _, destination, err := openAnalyticsOutputParent(d, outputDir)
	if err != nil {
		return err
	}
	defer root.Close()
	defer parent.Close()

	client, err := d.Client()
	if err != nil {
		return err
	}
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
		hint := fmt.Sprintf("List the processing dates Apple has produced with asc analytics instances list --report-id %q --granularity %s --paginate.", selected.ID, granularity)
		return analyticsHintedError(err, hint)
	}
	sort.Slice(instances, func(i, j int) bool {
		a, b := &instances[i], &instances[j]
		return cmp.Or(cmp.Compare(a.Attributes.ProcessingDate, b.Attributes.ProcessingDate), cmp.Compare(a.ID, b.ID)) < 0
	})

	if err := parent.Mkdir(destination, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return analyticsOutputDirExists(outputDir)
		}
		return fmt.Errorf("create output directory: %w", err)
	}
	info, err := parent.Lstat(destination)
	if err != nil {
		return fmt.Errorf("inspect output directory: %w", err)
	}
	defer func() {
		if resultErr == nil {
			return
		}
		err := checkAnalyticsStagingDirectory(parent, destination, info)
		if err == nil {
			err = parent.RemoveAll(destination)
		}
		if err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("remove output directory %q: %w", outputDir, err))
		}
	}()
	result.Instances = make([]asc.AnalyticsReportInstanceDownload, len(instances))
	downloadCtx, cancelDownloads := context.WithCancel(ctx)
	defer cancelDownloads()
	instanceSem := make(chan struct{}, analyticsDownloadConcurrency)
	segmentSem := make(chan struct{}, analyticsDownloadConcurrency)
	var firstErr error
	var firstErrOnce sync.Once
	recordErr := func(err error) {
		firstErrOnce.Do(func() {
			firstErr = err
			cancelDownloads()
		})
	}
	var wg sync.WaitGroup
	for i, instance := range instances {
		name := sanitizeAnalyticsFilenameComponent(instance.Attributes.ProcessingDate + "_" + instance.ID)
		wg.Add(1)
		go func(index int, instance asc.Resource[asc.AnalyticsReportInstanceAttributes], name string) {
			defer wg.Done()
			if err := acquireAnalyticsDownloadSlot(downloadCtx, instanceSem); err != nil {
				return
			}
			defer func() { <-instanceSem }()
			saved, err := downloadAnalyticsInstanceWithClient(downloadCtx, d, client, result.RequestID, instance.ID, filepath.Join(outputDir, name), opts.decompress, segmentSem)
			if err != nil {
				recordErr(fmt.Errorf("instance %q: %w", instance.ID, err))
				return
			}
			result.Instances[index] = asc.AnalyticsReportInstanceDownload{
				InstanceID:     instance.ID,
				ProcessingDate: instance.Attributes.ProcessingDate,
				OutputDir:      saved.OutputDir,
				Segments:       saved.Segments,
			}
		}(i, instance, name)
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkAnalyticsStagingDirectory(parent, destination, info); err != nil {
		return err
	}
	if err := d.PrintOutput(result, opts.outputFormat, opts.pretty); err != nil {
		return errors.Join(errors.New("failed to print receipt"), err)
	}
	return nil
}

func resolveAnalyticsDownloadRequest(ctx context.Context, d *shared.Deps, client *asc.Client, appID string, create bool, result *asc.AnalyticsReportResolvedDownloadResult) (bool, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	requests, err := listAnalyticsReportRequestsForReuse(requestCtx, client, appID)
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
		hint := fmt.Sprintf("Create one with asc analytics request --app %q --access-type ONGOING --reuse-existing, or add --create-request. Apple then needs up to 48 hours to produce the first reports.", appID)
		return false, analyticsHintedError(err, hint)
	}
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
		hint := "Apple needs up to 48 hours to produce the first reports for a new request; rerun the same command later."
		if created {
			message = fmt.Sprintf("created analytics report request %q; Apple has not produced its reports yet", requestID)
			hint = "Apple needs up to 48 hours to produce the first reports; rerun the same command later without --create-request."
		}
		return asc.Resource[asc.AnalyticsReportAttributes]{}, analyticsHintedError(analyticsNotReadyError(errors.New(message)), hint)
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
		hint := fmt.Sprintf("List the report names with asc analytics reports list --request-id %q --paginate.", requestID)
		return asc.Resource[asc.AnalyticsReportAttributes]{}, analyticsHintedError(err, hint)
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

func analyticsHintedError(err error, hint string) error {
	return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint}, hint)
}
