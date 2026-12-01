package status

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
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
		return d.UsageError(fmt.Sprintf("--all-apps cannot be combined with --%s", conflict))
	}

	normalizedPlatform := ""
	if strings.TrimSpace(platform) != "" {
		var err error
		normalizedPlatform, err = shared.NormalizeAppStoreVersionPlatform(platform)
		if err != nil {
			return d.UsageError(err.Error())
		}
	}
	var since time.Time
	if trimmed := strings.TrimSpace(reviewsSince); trimmed != "" {
		parsed, ok := shared.ParseRFC3339Date(trimmed)
		if !ok {
			date, err := time.Parse(time.DateOnly, trimmed)
			if err != nil {
				return d.UsageError("--reviews-since must be an RFC3339 timestamp or YYYY-MM-DD date")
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
		Apps:     make([]asc.StatusAppRow, len(apps)),
	}
	if !since.IsZero() {
		report.ReviewsSince = since.UTC().Format(time.RFC3339)
	}

	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(allAppsWorkers, len(apps)) {
		workers.Go(func() {
			for index := range jobs {
				report.Apps[index] = collectAppRow(requestCtx, client, apps[index], normalizedPlatform, since)
			}
		})
	}
	for index := range apps {
		jobs <- index
	}
	close(jobs)
	workers.Wait()

	if err := d.PrintOutput(&report, *output.Output, *output.Pretty); err != nil {
		return err
	}
	failed := 0
	for _, row := range report.Apps {
		if len(row.Errors) > 0 {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("status: %d of %d apps have facets that could not be read", failed, len(apps))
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

func collectAppRow(ctx context.Context, client *asc.Client, app asc.Resource[asc.AppAttributes], platform string, since time.Time) asc.StatusAppRow {
	row := asc.StatusAppRow{
		ID:       app.ID,
		Name:     app.Attributes.Name,
		BundleID: app.Attributes.BundleID,
		Platform: platform,
	}
	fail := func(facet string, err error) {
		row.Errors = append(row.Errors, asc.StatusAppFacetError{Facet: facet, Error: err.Error()})
	}

	if err := fillAppVersions(ctx, client, app.ID, platform, &row); err != nil {
		fail("versions", err)
	}
	if err := fillAppLatestBuild(ctx, client, app.ID, platform, &row); err != nil {
		fail("builds", err)
	}
	if err := fillAppReviewSubmission(ctx, client, app.ID, platform, &row); err != nil {
		fail("reviewSubmission", err)
	}
	if !since.IsZero() {
		if err := fillAppLowStarReviews(ctx, client, app.ID, since, &row); err != nil {
			fail("lowStarReviews", err)
		}
	}
	return row
}

func fillAppVersions(ctx context.Context, client *asc.Client, appID, platform string, row *asc.StatusAppRow) error {
	opts := []asc.AppStoreVersionsOption{
		asc.WithAppStoreVersionsVersionStates(openVersionStates),
		asc.Limit[asc.AppStoreVersionsOption](200),
	}
	if platform != "" {
		opts = append(opts, asc.WithAppStoreVersionsPlatforms([]string{platform}))
	}
	resp, err := client.GetAppStoreVersions(ctx, appID, opts...)
	if err != nil {
		return err
	}

	var live, next []asc.Resource[asc.AppStoreVersionAttributes]
	for _, version := range resp.Data {
		if shared.ResolveAppStoreVersionState(version.Attributes) == "READY_FOR_DISTRIBUTION" {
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
	return nil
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

func fillAppReviewSubmission(ctx context.Context, client *asc.Client, appID, platform string, row *asc.StatusAppRow) error {
	opts := []asc.ReviewSubmissionsOption{
		asc.WithReviewSubmissionsStates(openSubmissionStates),
		asc.Limit[asc.ReviewSubmissionsOption](50),
	}
	if platform != "" {
		opts = append(opts, asc.WithReviewSubmissionsPlatforms([]string{platform}))
	}
	resp, err := client.GetReviewSubmissions(ctx, appID, opts...)
	if err != nil {
		return err
	}
	latest := selectLatestReviewSubmission(resp.Data)
	if latest == nil {
		return nil
	}
	row.ReviewSubmission = &asc.StatusAppReviewSubmission{
		ID:            latest.ID,
		State:         string(latest.Attributes.SubmissionState),
		Platform:      string(latest.Attributes.Platform),
		SubmittedDate: latest.Attributes.SubmittedDate,
	}
	return nil
}

func fillAppLowStarReviews(ctx context.Context, client *asc.Client, appID string, since time.Time, row *asc.StatusAppRow) error {
	resp, err := client.GetReviews(ctx, appID,
		asc.WithRatings([]int{1, 2}),
		asc.WithReviewSort("-createdDate"),
		asc.WithReviewFields([]string{"rating", "createdDate"}),
		asc.Limit[asc.ReviewOption](200),
	)
	if err != nil {
		return err
	}
	reviews := &asc.StatusAppLowStarReviews{}
	reachedCursor := false
	for _, review := range resp.Data {
		created, ok := shared.ParseRFC3339Date(review.Attributes.CreatedDate)
		if !ok {
			return fmt.Errorf("review %q has invalid createdDate %q", review.ID, review.Attributes.CreatedDate)
		}
		if !created.After(since) {
			reachedCursor = true
			break
		}
		reviews.Count++
	}
	reviews.Capped = !reachedCursor && strings.TrimSpace(resp.Links.Next) != ""
	row.LowStarReviews = reviews
	return nil
}
