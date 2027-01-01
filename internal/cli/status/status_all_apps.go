package status

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
)

const (
	allAppsWorkers = 4
	allAppsTimeout = 5 * time.Minute
)

var allAppsFlags = []string{"all-apps", "platform", "reviews-since", "output", "pretty"}

// openVersionStates excludes REPLACED_WITH_NEW_VERSION so one page holds
// every version that is live or still moving toward release.
var openVersionStates = []string{
	"ACCEPTED",
	"DEVELOPER_REJECTED",
	"IN_REVIEW",
	"INVALID_BINARY",
	"METADATA_REJECTED",
	"PENDING_APPLE_RELEASE",
	"PENDING_DEVELOPER_RELEASE",
	"PREPARE_FOR_SUBMISSION",
	"PROCESSING_FOR_DISTRIBUTION",
	"READY_FOR_DISTRIBUTION",
	"READY_FOR_REVIEW",
	"REJECTED",
	"WAITING_FOR_EXPORT_COMPLIANCE",
	"WAITING_FOR_REVIEW",
}

var openSubmissionStates = []string{
	"READY_FOR_REVIEW",
	"WAITING_FOR_REVIEW",
	"IN_REVIEW",
	"UNRESOLVED_ISSUES",
	"CANCELING",
	"COMPLETING",
}

func runAllApps(ctx context.Context, d *shared.Deps, fs *flag.FlagSet, allApps bool, platform, reviewsSince string, output shared.OutputFlags) error {
	if !allApps {
		return d.UsageError("--reviews-since requires --all-apps")
	}
	var conflict string
	fs.Visit(func(f *flag.Flag) {
		if conflict == "" && !slices.Contains(allAppsFlags, f.Name) {
			conflict = f.Name
		}
	})
	if conflict != "" {
		return d.InvalidUsageError(fmt.Sprintf("--all-apps cannot be combined with --%s", conflict))
	}

	normalizedPlatform := ""
	if strings.TrimSpace(platform) != "" {
		var err error
		normalizedPlatform, err = shared.NormalizeAppStoreVersionPlatform(platform)
		if err != nil {
			return d.UsageErr(err)
		}
	}
	var since time.Time
	if trimmed := strings.TrimSpace(reviewsSince); trimmed != "" {
		parsed, ok := shared.ParseRFC3339Date(trimmed)
		if !ok {
			date, err := time.Parse(time.DateOnly, trimmed)
			if err != nil {
				return d.InvalidUsageError("--reviews-since must be an RFC3339 timestamp or YYYY-MM-DD date")
			}
			parsed = date
		}
		since = parsed
	}

	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("status: %w", err)
	}
	requestCtx, cancel := d.ResolvedTimeout(ctx, allAppsTimeout)
	defer cancel()

	apps, err := fetchAllApps(requestCtx, client)
	if err != nil {
		return fmt.Errorf("status: fetch apps: %w", err)
	}

	report := asc.StatusAllAppsReport{
		AppCount: len(apps),
		Platform: normalizedPlatform,
		Apps:     make([]asc.StatusAppRow, 0, len(apps)),
	}
	if !since.IsZero() {
		report.ReviewsSince = since.UTC().Format(time.RFC3339Nano)
	}

	type appRowResult struct {
		rows []asc.StatusAppRow
		errs []error
	}
	appResults := make([]appRowResult, len(apps))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(allAppsWorkers, len(apps)) {
		workers.Go(func() {
			for index := range jobs {
				rows, errs := collectAppRows(requestCtx, client, apps[index], normalizedPlatform, since)
				appResults[index] = appRowResult{rows: rows, errs: errs}
			}
		})
	}
	for index := range apps {
		jobs <- index
	}
	close(jobs)
	workers.Wait()

	failed := 0
	var facetErrs []error
	for _, result := range appResults {
		if len(result.errs) > 0 {
			failed++
			facetErrs = append(facetErrs, result.errs...)
		}
		report.Apps = append(report.Apps, result.rows...)
	}
	if err := d.PrintOutput(&report, *output.Output, *output.Pretty); err != nil {
		return err
	}
	if failed > 0 {
		summary := fmt.Sprintf("status: %d of %d apps have facets that could not be read", failed, len(apps))
		err := shared.NewPartialFailureError(summary, errors.Join(facetErrs...))
		if hint := errfmt.AppIDNotFoundHint(err); hint != "" {
			err = shared.WithRecoveryHints(err, hint, shared.JSONHint(hint))
		}
		return shared.WithDiagnostic(err, shared.DiagnosticRequestFailed, "")
	}
	return nil
}

func fetchAllApps(ctx context.Context, client *asc.Client) ([]asc.Resource[asc.AppAttributes], error) {
	firstPage, err := client.GetApps(ctx, asc.Limit[asc.AppsOption](200), asc.WithAppsSort("name"))
	if err != nil {
		return nil, err
	}
	allPages, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetApps(ctx, asc.NextURL[asc.AppsOption](nextURL))
	})
	if err != nil {
		return nil, err
	}
	response, ok := allPages.(*asc.AppsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected apps response type %T", allPages)
	}
	return response.Data, nil
}

// collectAppRows returns one row per platform when no platform is requested
// and the app has open versions or review submissions on several, so the
// newest platform's version does not hide the others. Every other app keeps a
// single row.
func collectAppRows(ctx context.Context, client *asc.Client, app asc.Resource[asc.AppAttributes], platform string, since time.Time) ([]asc.StatusAppRow, []error) {
	versions, versionsErr := fetchOpenAppVersions(ctx, client, app.ID, platform)
	submissions, submissionsErr := fetchOpenReviewSubmissions(ctx, client, app.ID, platform)
	var lowStarReviews *asc.StatusAppLowStarReviews
	var lowStarReviewsErr error
	if !since.IsZero() {
		lowStarReviews, lowStarReviewsErr = fetchAppLowStarReviews(ctx, client, app.ID, since)
	}

	var facetErrs []error
	for _, err := range []error{versionsErr, submissionsErr, lowStarReviewsErr} {
		if err != nil {
			facetErrs = append(facetErrs, err)
		}
	}

	platforms := []string{platform}
	if platform == "" {
		platforms = openPlatforms(versions, submissions)
	}
	rows := make([]asc.StatusAppRow, 0, len(platforms))
	for _, rowPlatform := range platforms {
		match := ""
		if len(platforms) > 1 {
			match = rowPlatform
		}
		row := asc.StatusAppRow{
			ID:             app.ID,
			Name:           app.Attributes.Name,
			BundleID:       app.Attributes.BundleID,
			Platform:       rowPlatform,
			LowStarReviews: lowStarReviews,
		}
		fail := func(facet string, err error) {
			row.Errors = append(row.Errors, asc.StatusAppFacetError{Facet: facet, Error: err.Error()})
		}

		if versionsErr != nil {
			fail("versions", versionsErr)
		} else {
			fillAppVersions(versions, match, &row)
		}
		if err := fillAppLatestBuild(ctx, client, app.ID, rowPlatform, &row); err != nil {
			facetErrs = append(facetErrs, err)
			fail("builds", err)
		}
		if submissionsErr != nil {
			fail("reviewSubmission", submissionsErr)
		} else {
			fillAppReviewSubmission(submissions, match, &row)
		}
		if lowStarReviewsErr != nil {
			fail("lowStarReviews", lowStarReviewsErr)
		}
		rows = append(rows, row)
	}
	return rows, facetErrs
}

// openPlatforms returns the sorted platforms of the open versions and review
// submissions, or one unfiltered entry when neither names a platform.
func openPlatforms(versions []asc.Resource[asc.AppStoreVersionAttributes], submissions []asc.ReviewSubmissionResource) []string {
	var platforms []string
	add := func(platform string) {
		if platform != "" && !slices.Contains(platforms, platform) {
			platforms = append(platforms, platform)
		}
	}
	for _, version := range versions {
		add(string(version.Attributes.Platform))
	}
	for _, submission := range submissions {
		add(string(submission.Attributes.Platform))
	}
	if len(platforms) == 0 {
		return []string{""}
	}
	slices.Sort(platforms)
	return platforms
}

func fetchOpenAppVersions(ctx context.Context, client *asc.Client, appID, platform string) ([]asc.Resource[asc.AppStoreVersionAttributes], error) {
	// A live version may carry only the old appStoreState, which the
	// appVersionState filter does not match.
	filter := shared.LiveAppStoreVersionStateFilter()
	filter.AppVersionStates = openVersionStates
	versions, err := shared.ListAppStoreVersionsInStates(ctx, client, appID, platform, filter)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(versions, func(version asc.Resource[asc.AppStoreVersionAttributes]) bool {
		return shared.ResolveAppStoreVersionState(version.Attributes) == "REPLACED_WITH_NEW_VERSION"
	}), nil
}

func fillAppVersions(versions []asc.Resource[asc.AppStoreVersionAttributes], match string, row *asc.StatusAppRow) {
	var live, next []asc.Resource[asc.AppStoreVersionAttributes]
	for _, version := range versions {
		if match != "" && string(version.Attributes.Platform) != match {
			continue
		}
		if shared.IsLiveAppStoreVersion(version.Attributes) {
			live = append(live, version)
		} else {
			next = append(next, version)
		}
	}
	row.LiveVersion = statusAppVersion(selectLatestAppStoreVersion(live))
	row.NextVersion = statusAppVersion(selectLatestAppStoreVersion(next))
	if row.Platform == "" {
		for _, version := range []*asc.StatusAppVersion{row.NextVersion, row.LiveVersion} {
			if version != nil {
				row.Platform = version.Platform
				break
			}
		}
	}
}

func statusAppVersion(version *asc.Resource[asc.AppStoreVersionAttributes]) *asc.StatusAppVersion {
	if version == nil {
		return nil
	}
	return &asc.StatusAppVersion{
		ID:       version.ID,
		Version:  version.Attributes.VersionString,
		State:    shared.ResolveAppStoreVersionState(version.Attributes),
		Platform: string(version.Attributes.Platform),
	}
}

func fillAppLatestBuild(ctx context.Context, client *asc.Client, appID, platform string, row *asc.StatusAppRow) error {
	opts := []asc.BuildsOption{
		asc.WithBuildsSort("-uploadedDate"),
		asc.Limit[asc.BuildsOption](1),
		asc.WithBuildsInclude([]string{"preReleaseVersion"}),
		asc.WithBuildsFields([]string{"version", "processingState", "uploadedDate"}),
		asc.WithIncludedFields[asc.BuildsOption](asc.IncludedFields{"preReleaseVersions": {"version", "platform"}}),
	}
	if platform != "" {
		opts = append(opts, asc.WithBuildsPreReleaseVersionPlatforms([]string{platform}))
	}
	resp, err := client.GetBuilds(ctx, appID, opts...)
	if err != nil {
		return err
	}
	if len(resp.Data) == 0 {
		return nil
	}
	build := resp.Data[0]
	latest := &asc.StatusAppBuild{
		ID:              build.ID,
		BuildNumber:     build.Attributes.Version,
		ProcessingState: build.Attributes.ProcessingState,
		UploadedDate:    build.Attributes.UploadedDate,
	}
	if buildContext := buildReviewContexts(resp)[build.ID]; buildContext != nil {
		latest.Version = buildContext.Version
		latest.Platform = buildContext.Platform
	}
	row.LatestBuild = latest
	return nil
}

func fetchOpenReviewSubmissions(ctx context.Context, client *asc.Client, appID, platform string) ([]asc.ReviewSubmissionResource, error) {
	opts := []asc.ReviewSubmissionsOption{
		asc.WithReviewSubmissionsStates(openSubmissionStates),
		asc.Limit[asc.ReviewSubmissionsOption](50),
	}
	if platform != "" {
		opts = append(opts, asc.WithReviewSubmissionsPlatforms([]string{platform}))
	}
	resp, err := client.GetReviewSubmissions(ctx, appID, opts...)
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

func fillAppReviewSubmission(submissions []asc.ReviewSubmissionResource, match string, row *asc.StatusAppRow) {
	if match != "" {
		submissions = slices.DeleteFunc(slices.Clone(submissions), func(submission asc.ReviewSubmissionResource) bool {
			return string(submission.Attributes.Platform) != match
		})
	}
	latest := shared.LatestReviewSubmission(submissions)
	if latest == nil {
		return
	}
	row.ReviewSubmission = &asc.StatusAppReviewSubmission{
		ID:            latest.ID,
		State:         string(latest.Attributes.SubmissionState),
		Platform:      string(latest.Attributes.Platform),
		SubmittedDate: latest.Attributes.SubmittedDate,
	}
}

func fetchAppLowStarReviews(ctx context.Context, client *asc.Client, appID string, since time.Time) (*asc.StatusAppLowStarReviews, error) {
	resp, err := client.GetReviews(ctx, appID,
		asc.WithRatings([]int{1, 2}),
		asc.WithReviewSort("-createdDate"),
		asc.WithReviewFields([]string{"rating", "createdDate"}),
		asc.Limit[asc.ReviewOption](200),
	)
	if err != nil {
		return nil, err
	}
	reviews := &asc.StatusAppLowStarReviews{}
	reachedCursor := false
	for _, review := range resp.Data {
		created, ok := shared.ParseRFC3339Date(review.Attributes.CreatedDate)
		if !ok {
			return nil, fmt.Errorf("review %q has invalid createdDate %q", review.ID, review.Attributes.CreatedDate)
		}
		if !created.After(since) {
			reachedCursor = true
			break
		}
		reviews.Count++
	}
	reviews.Capped = !reachedCursor && strings.TrimSpace(resp.Links.Next) != ""
	return reviews, nil
}
