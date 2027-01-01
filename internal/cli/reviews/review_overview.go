package reviews

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	submitcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/submit"
	validatecli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/validate"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

var reviewReadinessReportBuilder = validatecli.BuildReadinessReportWith

type reviewVersionContext struct {
	ID          string `json:"id"`
	Version     string `json:"version"`
	Platform    string `json:"platform"`
	State       string `json:"state"`
	CreatedDate string `json:"createdDate,omitempty"`
}

type reviewSubmissionContext struct {
	ID            string `json:"id"`
	State         string `json:"state"`
	Platform      string `json:"platform,omitempty"`
	SubmittedDate string `json:"submittedDate,omitempty"`
}

type reviewSubmissionItemsContext struct {
	TotalCount   int
	RemovedCount int
	ActiveCount  int
}

type reviewSnapshot struct {
	AppID            string
	Version          *reviewVersionContext
	ReviewDetailID   string
	LatestSubmission *reviewSubmissionContext
	SubmissionItems  *reviewSubmissionItemsContext
	// DraftSubmissionID is a READY_FOR_REVIEW submission with no other version
	// linked. DraftHoldsOnlyVersion is read only when the next action needs it:
	// the draft is empty or holds the selected version plus only subscription
	// items, the drafts review submit reuses. DraftStagedItems are those
	// subscription items, which go to App Review with the draft.
	DraftSubmissionID     string
	DraftHoldsOnlyVersion bool
	DraftStagedItems      []asc.ReviewSubmissionReceiptItem
}

type reviewStatusResult struct {
	AppID                  string                   `json:"appId"`
	Version                *reviewVersionContext    `json:"version,omitempty"`
	ReviewDetailConfigured bool                     `json:"reviewDetailConfigured"`
	ReviewDetailID         string                   `json:"reviewDetailId,omitempty"`
	LatestSubmission       *reviewSubmissionContext `json:"latestSubmission,omitempty"`
	ReviewState            string                   `json:"reviewState"`
	NextAction             string                   `json:"nextAction"`
	Blockers               []string                 `json:"blockers,omitempty"`
}

type reviewDoctorResult struct {
	AppID                  string                   `json:"appId"`
	Version                *reviewVersionContext    `json:"version,omitempty"`
	ReviewDetailConfigured bool                     `json:"reviewDetailConfigured"`
	ReviewDetailID         string                   `json:"reviewDetailId,omitempty"`
	LatestSubmission       *reviewSubmissionContext `json:"latestSubmission,omitempty"`
	ReviewState            string                   `json:"reviewState"`
	Summary                validation.Summary       `json:"summary"`
	NextAction             string                   `json:"nextAction"`
	BlockingChecks         []validation.CheckResult `json:"blockingChecks,omitempty"`
	WarningChecks          []validation.CheckResult `json:"warningChecks,omitempty"`
	CoverageWarnings       []reviewCoverageWarning  `json:"coverageWarnings"`
}

type reviewCoverageWarning struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	Message     string `json:"message"`
	Remediation string `json:"remediation"`
}

func newReviewStatusCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("status", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (required, or ASC_APP_ID)")
	version := fs.String("version", "", "App Store version string to inspect")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID to inspect")
	platform := fs.String("platform", "", "Platform filter: IOS, MAC_OS, TV_OS, VISION_OS")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "status",
		ShortUsage: "asc review status --app \"APP_ID\" [flags]",
		ShortHelp:  "Show app-scoped App Review status and next action.",
		LongHelp: `Show app-scoped App Review status without requiring submission IDs.

Examples:
  asc review status --app "123456789"
  asc review status --app "123456789" --version "1.2.3"
  asc review status --app "123456789" --version-id "VERSION_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			appSelector, versionValue, versionIDValue, platformValue, err := resolveReviewOverviewFlags(d, *appID, *version, *versionID, *platform)
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review status: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			snapshot, err := buildReviewSnapshot(requestCtx, client, appSelector, versionValue, versionIDValue, platformValue)
			if err != nil {
				return fmt.Errorf("review status: %w", err)
			}
			result := buildReviewStatusResult(snapshot)

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { renderReviewStatus(d, result, false); return nil },
				func() error { renderReviewStatus(d, result, true); return nil },
			)
		},
	}
}

func newReviewDoctorCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("doctor", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (required, or ASC_APP_ID)")
	version := fs.String("version", "", "App Store version string to diagnose")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID to diagnose")
	platform := fs.String("platform", "", "Platform filter: IOS, MAC_OS, TV_OS, VISION_OS")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "doctor",
		ShortUsage: "asc review doctor --app \"APP_ID\" [flags]",
		ShortHelp:  "Explain why an app cannot be submitted for review.",
		LongHelp: `Diagnose App Review blockers for the relevant App Store version.

Examples:
  asc review doctor --app "123456789"
  asc review doctor --app "123456789" --version "1.2.3"
  asc review doctor --app "123456789" --version-id "VERSION_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			appSelector, versionValue, versionIDValue, platformValue, err := resolveReviewOverviewFlags(d, *appID, *version, *versionID, *platform)
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review doctor: %w", err)
			}

			lookupCtx, cancelLookup := d.Timeout(ctx)
			resolvedAppID, versionContext, err := resolveReviewVersion(lookupCtx, client, appSelector, versionValue, versionIDValue, platformValue)
			cancelLookup()
			if err != nil {
				return fmt.Errorf("review doctor: %w", err)
			}

			var (
				snapshot    reviewSnapshot
				snapshotErr error
				report      validation.Report
				reportErr   error
			)
			if versionContext == nil {
				snapshotCtx, cancelSnapshot := d.Timeout(ctx)
				snapshot, snapshotErr = completeReviewSnapshot(snapshotCtx, client, resolvedAppID, versionContext, platformValue)
				cancelSnapshot()
			} else {
				workCtx, cancelWork := context.WithCancel(ctx)
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					snapshotCtx, cancelSnapshot := d.Timeout(workCtx)
					defer cancelSnapshot()
					snapshot, snapshotErr = completeReviewSnapshot(snapshotCtx, client, resolvedAppID, versionContext, platformValue)
					if snapshotErr != nil {
						cancelWork()
					}
				}()
				go func() {
					defer wg.Done()
					report, reportErr = reviewReadinessReportBuilder(workCtx, d, validatecli.ReadinessOptions{
						AppID:     resolvedAppID,
						VersionID: versionContext.ID,
						Platform:  versionContext.Platform,
						Strict:    false,

						SkipUnreadableSubscriptionGroups: true,
					})
					if reportErr != nil {
						cancelWork()
					}
				}()
				wg.Wait()
				cancelWork()
			}
			if snapshotErr != nil || reportErr != nil {
				if snapshotErr != nil && (!errors.Is(snapshotErr, context.Canceled) || reportErr == nil || errors.Is(reportErr, context.Canceled)) {
					return fmt.Errorf("review doctor: %w", snapshotErr)
				}
				return fmt.Errorf("review doctor: %w", reportErr)
			}

			result := buildReviewDoctorResult(snapshot, report)
			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { renderReviewDoctor(d, result, false); return nil },
				func() error { renderReviewDoctor(d, result, true); return nil },
			)
		},
	}
}

func resolveReviewOverviewFlags(d *shared.Deps, appID, version, versionID, platform string) (shared.AppSelector, string, string, string, error) {
	appSelector := d.ResolveAppSelector(appID)
	if strings.TrimSpace(appSelector.Value) == "" {
		fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
		return shared.AppSelector{}, "", "", "", shared.MissingRequiredUsageError("--app")
	}

	versionValue := strings.TrimSpace(version)
	versionIDValue := strings.TrimSpace(versionID)
	if versionValue != "" && versionIDValue != "" {
		return shared.AppSelector{}, "", "", "", shared.WithDiagnostic(d.InvalidUsageError("--version and --version-id are mutually exclusive"), shared.DiagnosticConflictingInput, "")
	}

	platformValue := strings.TrimSpace(platform)
	if platformValue != "" {
		normalizedPlatform, err := shared.NormalizeAppStoreVersionPlatform(platformValue)
		if err != nil {
			return shared.AppSelector{}, "", "", "", shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform")
		}
		platformValue = normalizedPlatform
	}

	return appSelector, versionValue, versionIDValue, platformValue, nil
}

func buildReviewSnapshot(ctx context.Context, client *asc.Client, appSelector shared.AppSelector, version, versionID, platform string) (reviewSnapshot, error) {
	appID, versionContext, err := resolveReviewVersion(ctx, client, appSelector, version, versionID, platform)
	if err != nil {
		return reviewSnapshot{AppID: appID}, err
	}
	return completeReviewSnapshot(ctx, client, appID, versionContext, platform)
}

func completeReviewSnapshot(ctx context.Context, client *asc.Client, appID string, versionContext *reviewVersionContext, platform string) (reviewSnapshot, error) {
	snapshot := reviewSnapshot{
		AppID:   appID,
		Version: versionContext,
	}

	submissionOpts := []asc.ReviewSubmissionsOption{asc.Limit[asc.ReviewSubmissionsOption](200)}
	if versionContext != nil && strings.TrimSpace(versionContext.Platform) != "" {
		submissionOpts = append(submissionOpts, asc.WithReviewSubmissionsPlatforms([]string{versionContext.Platform}))
	} else if strings.TrimSpace(platform) != "" {
		submissionOpts = append(submissionOpts, asc.WithReviewSubmissionsPlatforms([]string{platform}))
	}
	if versionContext != nil && strings.TrimSpace(versionContext.ID) != "" {
		submissionOpts = append(submissionOpts, asc.WithReviewSubmissionsInclude([]string{"appStoreVersionForReview"}))
	}

	var (
		reviewDetailResp  *asc.AppStoreReviewDetailResponse
		reviewDetailErr   error
		reviewSubmissions []asc.ReviewSubmissionResource
		submissionsErr    error
	)
	if versionContext != nil {
		workCtx, cancelWork := context.WithCancel(ctx)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			reviewDetailResp, reviewDetailErr = client.GetAppStoreReviewDetailForVersion(workCtx, versionContext.ID)
			if reviewDetailErr != nil && !asc.IsNotFound(reviewDetailErr) {
				cancelWork()
			}
		}()
		go func() {
			defer wg.Done()
			reviewSubmissions, submissionsErr = shared.FetchAllReviewSubmissions(workCtx, client, appID, submissionOpts...)
			if submissionsErr != nil {
				cancelWork()
			}
		}()
		wg.Wait()
		cancelWork()
	} else {
		reviewSubmissions, submissionsErr = shared.FetchAllReviewSubmissions(ctx, client, appID, submissionOpts...)
	}

	var detailFailure error
	if versionContext != nil {
		if reviewDetailErr != nil {
			if !asc.IsNotFound(reviewDetailErr) {
				detailFailure = fmt.Errorf("fetch review detail for version: %w", reviewDetailErr)
			}
		} else if reviewDetailResp != nil {
			snapshot.ReviewDetailID = strings.TrimSpace(reviewDetailResp.Data.ID)
		}
	}
	if detailFailure != nil && submissionsErr != nil {
		if errors.Is(detailFailure, context.Canceled) && !errors.Is(submissionsErr, context.Canceled) {
			return snapshot, fmt.Errorf("fetch review submissions: %w", submissionsErr)
		}
		return snapshot, detailFailure
	}
	if detailFailure != nil {
		return snapshot, detailFailure
	}
	if submissionsErr != nil {
		return snapshot, fmt.Errorf("fetch review submissions: %w", submissionsErr)
	}
	selectedVersionID := ""
	if versionContext != nil {
		selectedVersionID = strings.TrimSpace(versionContext.ID)
	}
	latestSubmission, err := selectSubmissionHoldingVersion(ctx, client, reviewSubmissions, selectedVersionID)
	if err != nil {
		return snapshot, err
	}
	snapshot.LatestSubmission = latestSubmission
	snapshot.DraftSubmissionID = selectReusableDraftReviewSubmission(reviewSubmissions, selectedVersionID)
	if selectedVersionID != "" && shouldInspectReviewSubmissionItems(snapshot.LatestSubmission) {
		submissionItems, err := summarizeReviewSubmissionItems(ctx, client, snapshot.LatestSubmission.ID, selectedVersionID)
		if err != nil {
			return snapshot, fmt.Errorf("fetch review submission items for %q: %w", snapshot.LatestSubmission.ID, err)
		}
		snapshot.SubmissionItems = &submissionItems
	}
	if snapshot.DraftSubmissionID != "" && reviewSnapshotHasOnlyRemovedItems(snapshot) {
		holdsOnlyVersion, stagedItems, err := submitcli.ReviewSubmissionHoldsOnlyVersion(ctx, client, snapshot.DraftSubmissionID, selectedVersionID)
		if err != nil {
			return snapshot, fmt.Errorf("fetch review submission items for %q: %w", snapshot.DraftSubmissionID, err)
		}
		snapshot.DraftHoldsOnlyVersion = holdsOnlyVersion
		snapshot.DraftStagedItems = stagedItems
	}

	return snapshot, nil
}

func reviewVersionRetryCommand(version, platform string) string {
	return fmt.Sprintf("--version %s --platform %s", version, platform)
}

// resolveReviewVersion returns the app and the version to report on.
func resolveReviewVersion(ctx context.Context, client *asc.Client, appSelector shared.AppSelector, version, versionID, platform string) (string, *reviewVersionContext, error) {
	if strings.TrimSpace(versionID) != "" {
		appID, versionData, err := shared.ResolveAppStoreVersionForRead(ctx, client, appSelector, versionID, platform)
		if err != nil {
			return appID, nil, fmt.Errorf("fetch app store version %q: %w", strings.TrimSpace(versionID), err)
		}
		versionContext := mapReviewVersion(versionData)
		return appID, &versionContext, nil
	}
	appID, err := shared.ResolveScopedAppID(ctx, client, appSelector)
	if err != nil {
		return "", nil, err
	}
	if err := shared.RequireSingleFilterValue("--version", version); err != nil {
		return appID, nil, shared.UsageErr(err)
	}

	opts := []asc.AppStoreVersionsOption{asc.Limit[asc.AppStoreVersionsOption](200)}
	if strings.TrimSpace(version) != "" {
		opts = append(opts, asc.WithAppStoreVersionsVersionStrings([]string{strings.TrimSpace(version)}))
	}
	if strings.TrimSpace(platform) != "" {
		opts = append(opts, asc.WithAppStoreVersionsPlatforms([]string{platform}))
	}

	versions, err := shared.FetchAllAppStoreVersions(ctx, client, appID, opts...)
	if err != nil {
		return appID, nil, fmt.Errorf("fetch app store versions: %w", err)
	}
	if len(versions) == 0 {
		if strings.TrimSpace(version) != "" {
			notFound := shared.NewErrorWithCause(fmt.Errorf("app store version not found for version %q", strings.TrimSpace(version)), asc.ErrNotFound)
			notFound = shared.WithAppStoreVersionNotFoundReadDiagnostics(ctx, client, appID, version, platform, reviewVersionRetryCommand, notFound)
			if id, _, _, ok := shared.ListedAppStoreVersion(notFound); ok {
				return resolveReviewVersion(ctx, client, shared.AppSelector{Value: appID}, "", id, platform)
			}
			return appID, nil, shared.WithDiagnostic(notFound, shared.DiagnosticResourceNotFound, "--version")
		}
		return appID, nil, nil
	}
	if strings.TrimSpace(version) != "" {
		if len(versions) > 1 {
			return appID, nil, shared.AmbiguousAppStoreVersionError(version, platform, versions, "--platform", "--version-id")
		}
		versionContext := mapReviewVersion(versions[0])
		return appID, &versionContext, nil
	}

	best := mapReviewVersion(versions[0])
	for _, item := range versions[1:] {
		current := mapReviewVersion(item)
		cmp := shared.CompareRFC3339DateStrings(current.CreatedDate, best.CreatedDate)
		if cmp > 0 || (cmp == 0 && current.ID > best.ID) {
			best = current
		}
	}
	return appID, &best, nil
}

func mapReviewVersion(item asc.Resource[asc.AppStoreVersionAttributes]) reviewVersionContext {
	return reviewVersionContext{
		ID:          strings.TrimSpace(item.ID),
		Version:     strings.TrimSpace(item.Attributes.VersionString),
		Platform:    strings.TrimSpace(string(item.Attributes.Platform)),
		State:       shared.ResolveAppStoreVersionState(item.Attributes),
		CreatedDate: strings.TrimSpace(item.Attributes.CreatedDate),
	}
}

// selectSubmissionHoldingVersion selects the most relevant submission of
// versionID, leaving out rejected submissions the version was removed from: App
// Store Connect keeps their appStoreVersionForReview.
func selectSubmissionHoldingVersion(ctx context.Context, client *asc.Client, submissions []asc.ReviewSubmissionResource, versionID string) (*reviewSubmissionContext, error) {
	for {
		selected := selectRelevantReviewSubmission(submissions, versionID)
		if selected == nil || versionID == "" || !strings.EqualFold(selected.State, string(asc.ReviewSubmissionStateUnresolvedIssues)) {
			return selected, nil
		}
		holdsVersion, err := submitcli.ReviewSubmissionHoldsActiveVersion(ctx, client, selected.ID, versionID)
		if asc.IsNotFound(err) || errors.Is(err, asc.ErrForbidden) {
			return selected, nil
		}
		if err != nil {
			return nil, fmt.Errorf("fetch review submission items for %q: %w", selected.ID, err)
		}
		if holdsVersion {
			return selected, nil
		}
		submissions = slices.DeleteFunc(slices.Clone(submissions), func(submission asc.ReviewSubmissionResource) bool {
			return strings.TrimSpace(submission.ID) == selected.ID
		})
	}
}

func selectRelevantReviewSubmission(submissions []asc.ReviewSubmissionResource, versionID string) *reviewSubmissionContext {
	filtered := submissions
	if normalizedVersionID := strings.TrimSpace(versionID); normalizedVersionID != "" {
		filtered = make([]asc.ReviewSubmissionResource, 0, len(submissions))
		for _, submission := range submissions {
			if strings.EqualFold(reviewSubmissionVersionID(submission), normalizedVersionID) {
				filtered = append(filtered, submission)
			}
		}
	}
	if len(filtered) == 0 {
		return nil
	}

	best := filtered[0]
	for _, current := range filtered[1:] {
		if shared.ShouldPreferLatestReviewSubmission(current, best) {
			best = current
		}
	}

	context := reviewSubmissionContext{
		ID:            strings.TrimSpace(best.ID),
		State:         strings.TrimSpace(string(best.Attributes.SubmissionState)),
		Platform:      strings.TrimSpace(string(best.Attributes.Platform)),
		SubmittedDate: strings.TrimSpace(best.Attributes.SubmittedDate),
	}
	return &context
}

// selectReusableDraftReviewSubmission returns the ID of a READY_FOR_REVIEW
// submission that already holds versionID or holds no version yet, so the next
// step can reuse that draft instead of creating another submission.
func selectReusableDraftReviewSubmission(submissions []asc.ReviewSubmissionResource, versionID string) string {
	normalizedVersionID := strings.TrimSpace(versionID)
	if normalizedVersionID == "" {
		return ""
	}
	emptyDraftID := ""
	for _, submission := range submissions {
		if !strings.EqualFold(strings.TrimSpace(string(submission.Attributes.SubmissionState)), string(asc.ReviewSubmissionStateReadyForReview)) {
			continue
		}
		switch submissionVersionID := reviewSubmissionVersionID(submission); {
		case strings.EqualFold(submissionVersionID, normalizedVersionID):
			return strings.TrimSpace(submission.ID)
		case submissionVersionID == "" && emptyDraftID == "":
			emptyDraftID = strings.TrimSpace(submission.ID)
		}
	}
	return emptyDraftID
}

func reviewSubmissionVersionID(submission asc.ReviewSubmissionResource) string {
	if submission.Relationships == nil || submission.Relationships.AppStoreVersionForReview == nil {
		return ""
	}
	return strings.TrimSpace(submission.Relationships.AppStoreVersionForReview.Data.ID)
}

func shouldInspectReviewSubmissionItems(submission *reviewSubmissionContext) bool {
	if submission == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(submission.State), string(asc.ReviewSubmissionStateComplete))
}

func summarizeReviewSubmissionItems(ctx context.Context, client *asc.Client, submissionID, versionID string) (reviewSubmissionItemsContext, error) {
	var summary reviewSubmissionItemsContext

	submissionID = strings.TrimSpace(submissionID)
	versionID = strings.TrimSpace(versionID)
	if submissionID == "" || client == nil {
		return summary, nil
	}

	resp, err := client.GetReviewSubmissionItems(
		ctx,
		submissionID,
		asc.Limit[asc.ReviewSubmissionItemsOption](200),
		asc.WithReviewSubmissionItemsInclude([]string{"appStoreVersion"}),
		asc.WithReviewSubmissionItemsFields([]string{"state", "appStoreVersion"}),
	)
	if err != nil {
		return summary, err
	}

	trimReviewSubmissionItemsNextURL(resp)
	err = asc.PaginateEach(ctx, resp, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		nextPage, err := client.GetReviewSubmissionItems(ctx, submissionID, asc.NextURL[asc.ReviewSubmissionItemsOption](strings.TrimSpace(nextURL)))
		if err != nil {
			return nil, err
		}
		trimReviewSubmissionItemsNextURL(nextPage)
		return nextPage, nil
	}, func(page asc.PaginatedResponse) error {
		pageResp, ok := page.(*asc.ReviewSubmissionItemsResponse)
		if !ok || pageResp == nil {
			return fmt.Errorf("unexpected review submission items pagination response type %T", page)
		}
		accumulateReviewSubmissionItems(&summary, pageResp.Data, versionID)
		return nil
	})
	if err != nil {
		return summary, err
	}

	return summary, nil
}

func trimReviewSubmissionItemsNextURL(resp *asc.ReviewSubmissionItemsResponse) {
	if resp != nil {
		resp.Links.Next = strings.TrimSpace(resp.Links.Next)
	}
}

func accumulateReviewSubmissionItems(summary *reviewSubmissionItemsContext, items []asc.ReviewSubmissionItemResource, versionID string) {
	if summary == nil {
		return
	}

	for _, item := range items {
		if !reviewSubmissionItemTargetsVersion(item, versionID) {
			continue
		}
		summary.TotalCount++
		if strings.EqualFold(strings.TrimSpace(item.Attributes.State), "REMOVED") {
			summary.RemovedCount++
			continue
		}
		summary.ActiveCount++
	}
}

func reviewSubmissionItemTargetsVersion(item asc.ReviewSubmissionItemResource, versionID string) bool {
	if strings.TrimSpace(versionID) == "" {
		return true
	}
	if item.Relationships == nil || item.Relationships.AppStoreVersion == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(item.Relationships.AppStoreVersion.Data.ID), strings.TrimSpace(versionID))
}

func reviewSnapshotHasOnlyRemovedItems(snapshot reviewSnapshot) bool {
	if snapshot.LatestSubmission == nil || snapshot.SubmissionItems == nil {
		return false
	}
	return snapshot.SubmissionItems.TotalCount > 0 &&
		snapshot.SubmissionItems.RemovedCount == snapshot.SubmissionItems.TotalCount &&
		snapshot.SubmissionItems.ActiveCount == 0
}

func staleReviewSubmissionBlocker() string {
	return "Latest completed review submission no longer contains active review items because all items were removed."
}

func staleReviewSubmissionNextAction(snapshot reviewSnapshot) string {
	draftID := strings.TrimSpace(snapshot.DraftSubmissionID)
	if draftID == "" || snapshot.Version == nil || strings.TrimSpace(snapshot.Version.ID) == "" {
		return "Create a fresh review submission for the current version."
	}
	versionID := strings.TrimSpace(snapshot.Version.ID)
	if !snapshot.DraftHoldsOnlyVersion {
		return fmt.Sprintf(
			"Draft review submission %q holds other review items, so do not submit it for this version: run `asc review submit --app %q --version-id %q --build-id \"BUILD_ID\" --confirm`, which reuses a draft only when it is empty or holds this version plus subscription items, and otherwise creates a new submission.",
			draftID, strings.TrimSpace(snapshot.AppID), versionID,
		)
	}
	next := fmt.Sprintf(
		"Reuse draft review submission %q: run `asc review items add --submission %q --item-type appStoreVersions --item-id %q --if-exists skip`, then `asc review submissions-submit --id %q --confirm`.",
		draftID, draftID, versionID, draftID,
	)
	if staged := snapshot.DraftStagedItems; len(staged) > 0 {
		next += fmt.Sprintf(
			" It also holds %s, which go to App Review with it; to leave one out, first run `asc review items remove --id \"ITEM_ID\" --confirm`.",
			submitcli.DescribeReviewItems(staged),
		)
	}
	return next
}

func buildReviewStatusResult(snapshot reviewSnapshot) reviewStatusResult {
	result := reviewStatusResult{
		AppID:                  snapshot.AppID,
		Version:                snapshot.Version,
		ReviewDetailConfigured: strings.TrimSpace(snapshot.ReviewDetailID) != "",
		ReviewDetailID:         snapshot.ReviewDetailID,
		LatestSubmission:       snapshot.LatestSubmission,
		ReviewState:            "NO_VERSION",
		NextAction:             "Create or select an App Store version before preparing review.",
		Blockers:               make([]string, 0),
	}

	if snapshot.Version == nil {
		result.Blockers = append(result.Blockers, "No App Store version found for this app")
		return result
	}

	if snapshot.LatestSubmission != nil {
		result.ReviewState = snapshot.LatestSubmission.State
	} else {
		result.ReviewState = "NOT_SUBMITTED"
	}

	if strings.TrimSpace(snapshot.ReviewDetailID) == "" {
		result.Blockers = append(result.Blockers, "App Store review detail is not configured for the current version")
	}
	hasOnlyRemovedItems := reviewSnapshotHasOnlyRemovedItems(snapshot)
	if hasOnlyRemovedItems {
		result.Blockers = append(result.Blockers, staleReviewSubmissionBlocker())
	}

	versionState := strings.ToUpper(strings.TrimSpace(snapshot.Version.State))
	switch versionState {
	case "DEVELOPER_REJECTED", "REJECTED", "METADATA_REJECTED", "INVALID_BINARY":
		result.Blockers = append(result.Blockers, fmt.Sprintf("App Store version is in blocking state %s", versionState))
	}

	if snapshot.LatestSubmission != nil {
		switch strings.ToUpper(strings.TrimSpace(snapshot.LatestSubmission.State)) {
		case "UNRESOLVED_ISSUES":
			result.Blockers = append(result.Blockers, "Latest review submission has unresolved issues")
		case "WAITING_FOR_REVIEW", "IN_REVIEW":
			result.NextAction = "Wait for App Store review outcome."
		case "READY_FOR_REVIEW":
			result.NextAction = "Submit the prepared review submission."
		case "COMPLETE":
			result.NextAction = reviewPostCompleteAction(snapshot.Version.State)
		default:
			result.NextAction = "Review the latest submission state in App Store Connect."
		}
	}

	if len(result.Blockers) > 0 {
		switch {
		case hasOnlyRemovedItems:
			result.NextAction = staleReviewSubmissionNextAction(snapshot)
		case strings.Contains(result.Blockers[0], "review detail"):
			result.NextAction = "Create or update the App Store review detail for the current version."
		case strings.Contains(strings.ToLower(result.Blockers[0]), "unresolved issues"):
			result.NextAction = "Run `asc review doctor --app \"" + snapshot.AppID + "\"` and fix the reported blockers."
		default:
			result.NextAction = "Run `asc review doctor --app \"" + snapshot.AppID + "\"` to inspect the blocking issues."
		}
		return result
	}

	if snapshot.LatestSubmission == nil {
		switch {
		case asc.IsLiveAppStoreVersionState(versionState):
			result.NextAction = "No action needed."
		case versionState == "PENDING_DEVELOPER_RELEASE":
			result.NextAction = "Release the approved version when ready."
		default:
			result.NextAction = "Submit the version for App Review when ready."
		}
	}

	return result
}

// unresolvedReviewSubmissionRemediation names the asc commands for a
// submission App Review returned: read the rejection, then resolve the
// REJECTED items and resubmit the same submission. It does not suggest
// canceling: App Store Connect refuses to cancel an UNRESOLVED_ISSUES
// submission, and the rejected version stays editable without it.
func unresolvedReviewSubmissionRemediation(appID, submissionID string) string {
	submissionID = strings.TrimSpace(submissionID)
	if submissionID == "" {
		return "Resolve the outstanding App Review issues in App Store Connect, then resubmit if needed."
	}
	return fmt.Sprintf(
		"Read App Review's message with `asc web review show --app %q --submission %q`. Edit the version if the fix needs it, list the items with `asc review items list --submission %q`, mark each REJECTED item resolved with `asc review items update --id \"ITEM_ID\" --resolved true`, then resubmit with `asc review submissions-submit --id %q --confirm`.",
		valueOrPlaceholder(strings.TrimSpace(appID), "APP_ID"),
		submissionID,
		submissionID,
		submissionID,
	)
}

func buildReviewDoctorResult(snapshot reviewSnapshot, report validation.Report) reviewDoctorResult {
	result := reviewDoctorResult{
		AppID:                  snapshot.AppID,
		Version:                snapshot.Version,
		ReviewDetailConfigured: strings.TrimSpace(snapshot.ReviewDetailID) != "",
		ReviewDetailID:         snapshot.ReviewDetailID,
		LatestSubmission:       snapshot.LatestSubmission,
		ReviewState:            "NO_VERSION",
		NextAction:             "Create or select an App Store version before diagnosing review blockers.",
		BlockingChecks:         make([]validation.CheckResult, 0),
		WarningChecks:          make([]validation.CheckResult, 0),
		CoverageWarnings:       reviewDoctorCoverageWarnings(snapshot.AppID),
	}
	for _, group := range report.UnreadableSubscriptionGroups {
		result.CoverageWarnings = append(result.CoverageWarnings, reviewCoverageWarning{
			ID:          "review.coverage.subscription_group",
			Status:      "NOT_CHECKED",
			Message:     fmt.Sprintf("Subscription group %q (%s) could not be read, so the subscriptions in it were not checked.", group.ReferenceName, group.ID),
			Remediation: fmt.Sprintf("Retry the read with `asc subscriptions list --group-id %q`, then run `asc review doctor` again.", group.ID),
		})
	}

	if snapshot.Version == nil {
		result.Summary = validation.Summary{Errors: 1, Blocking: 1}
		result.BlockingChecks = append(result.BlockingChecks, validation.CheckResult{
			ID:          "review.version.missing",
			Severity:    validation.SeverityError,
			Message:     "No App Store version found for this app",
			Remediation: "Create or select an App Store version, then run `asc review doctor` again.",
		})
		result.NextAction = result.BlockingChecks[0].Remediation
		return result
	}

	if snapshot.LatestSubmission != nil {
		result.ReviewState = snapshot.LatestSubmission.State
	} else {
		result.ReviewState = "NOT_SUBMITTED"
	}

	versionInReview := isInReviewAppStoreVersionState(snapshot.Version.State)
	if versionInReview || asc.IsLiveAppStoreVersionState(snapshot.Version.State) {
		// A version that is live or already in App Review does not need another submission.
		// Keep all other readiness findings and leave submission validation intact.
		report.Checks = slices.DeleteFunc(slices.Clone(report.Checks), func(check validation.CheckResult) bool {
			return check.ID == "version.state.editable"
		})
		report.Summary = validation.SummarizeChecks(report.Checks, report.Strict)
	}
	result.Summary = report.Summary
	for _, check := range report.Checks {
		switch check.Severity {
		case validation.SeverityError:
			result.BlockingChecks = append(result.BlockingChecks, check)
		case validation.SeverityWarning:
			result.WarningChecks = append(result.WarningChecks, check)
		}
	}

	if snapshot.LatestSubmission != nil && strings.EqualFold(snapshot.LatestSubmission.State, string(asc.ReviewSubmissionStateUnresolvedIssues)) {
		synthetic := validation.CheckResult{
			ID:          "review.submission.unresolved_issues",
			Severity:    validation.SeverityError,
			Message:     "Latest review submission has unresolved issues in App Review",
			Remediation: unresolvedReviewSubmissionRemediation(snapshot.AppID, snapshot.LatestSubmission.ID),
		}
		result.BlockingChecks = append([]validation.CheckResult{synthetic}, result.BlockingChecks...)
		result.Summary.Errors++
		result.Summary.Blocking++
	}
	if reviewSnapshotHasOnlyRemovedItems(snapshot) {
		synthetic := validation.CheckResult{
			ID:          "review.submission.removed_items_only",
			Severity:    validation.SeverityError,
			Message:     staleReviewSubmissionBlocker(),
			Remediation: staleReviewSubmissionNextAction(snapshot),
		}
		result.BlockingChecks = append(result.BlockingChecks, synthetic)
		result.Summary.Errors++
		result.Summary.Blocking++
	}

	sort.Slice(result.BlockingChecks, func(i, j int) bool {
		return result.BlockingChecks[i].ID < result.BlockingChecks[j].ID
	})
	sort.Slice(result.WarningChecks, func(i, j int) bool {
		return result.WarningChecks[i].ID < result.WarningChecks[j].ID
	})

	switch {
	case reviewSnapshotHasOnlyRemovedItems(snapshot):
		result.NextAction = staleReviewSubmissionNextAction(snapshot)
	case len(result.BlockingChecks) > 0 && strings.TrimSpace(result.BlockingChecks[0].Remediation) != "":
		result.NextAction = result.BlockingChecks[0].Remediation
	case len(result.BlockingChecks) > 0:
		result.NextAction = result.BlockingChecks[0].Message
	case versionInReview || strings.EqualFold(result.ReviewState, string(asc.ReviewSubmissionStateWaitingForReview)) || strings.EqualFold(result.ReviewState, string(asc.ReviewSubmissionStateInReview)):
		result.NextAction = "The version is in App Review. Track progress with `" + reviewStatusCommand(snapshot.AppID) + "`."
	case asc.IsLiveAppStoreVersionState(snapshot.Version.State):
		result.NextAction = "No action needed."
	default:
		result.NextAction = "No public-API submission blockers detected. Run `" + reviewDeclarationsListCommand(snapshot.AppID) + "` before submission."
	}

	return result
}

func isInReviewAppStoreVersionState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "WAITING_FOR_REVIEW", "IN_REVIEW":
		return true
	default:
		return false
	}
}

func reviewStatusCommand(appID string) string {
	return "asc review status --app \"" + valueOrPlaceholder(strings.TrimSpace(appID), "APP_ID") + "\""
}

func reviewDeclarationsListCommand(appID string) string {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return "asc web apps declarations list"
	}
	return "asc web apps declarations list --app \"" + appID + "\""
}

func reviewMedicalDeviceSetCommand(appID string) string {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return "asc web apps medical-device set --declared false"
	}
	return "asc web apps medical-device set --app \"" + appID + "\" --declared false"
}

func reviewDoctorCoverageWarnings(appID string) []reviewCoverageWarning {
	return []reviewCoverageWarning{
		{
			ID:          "review.coverage.app_store_regulations_and_permits",
			Status:      "NOT_CHECKED",
			Message:     "App Store Regulations and Permits declarations, including the personal-service declaration, are managed on the App Store Connect website and are not checked by asc review doctor.",
			Remediation: "Run `" + reviewDeclarationsListCommand(appID) + "` with a web session, then answer outstanding requirements in App Store Connect or with `" + reviewMedicalDeviceSetCommand(appID) + "`.",
		},
	}
}

func reviewPostCompleteAction(versionState string) string {
	switch {
	case asc.IsLiveAppStoreVersionState(versionState):
		return "No action needed."
	case strings.EqualFold(strings.TrimSpace(versionState), "PENDING_DEVELOPER_RELEASE"):
		return "Release the approved version when ready."
	default:
		return "Review the completed App Review outcome."
	}
}

func renderReviewStatus(d *shared.Deps, result reviewStatusResult, markdown bool) {
	rows := [][]string{
		{"appId", result.AppID},
		{"reviewState", shared.OrNA(result.ReviewState)},
		{"nextAction", shared.OrNA(result.NextAction)},
		{"blockerCount", fmt.Sprintf("%d", len(result.Blockers))},
	}
	d.RenderSection("Summary", []string{"field", "value"}, rows, markdown)

	contextRows := [][]string{
		{"versionId", shared.OrNA(reviewVersionField(result.Version, func(v *reviewVersionContext) string { return v.ID }))},
		{"version", shared.OrNA(reviewVersionField(result.Version, func(v *reviewVersionContext) string { return v.Version }))},
		{"platform", shared.OrNA(reviewVersionField(result.Version, func(v *reviewVersionContext) string { return v.Platform }))},
		{"versionState", shared.OrNA(reviewVersionField(result.Version, func(v *reviewVersionContext) string { return v.State }))},
		{"reviewDetail", reviewConfiguredLabel(result.ReviewDetailConfigured)},
		{"reviewDetailId", shared.OrNA(result.ReviewDetailID)},
		{"latestSubmissionId", shared.OrNA(reviewSubmissionField(result.LatestSubmission, func(s *reviewSubmissionContext) string { return s.ID }))},
		{"submissionState", shared.OrNA(reviewSubmissionField(result.LatestSubmission, func(s *reviewSubmissionContext) string { return s.State }))},
	}
	d.RenderSection("Current Review", []string{"field", "value"}, contextRows, markdown)

	if len(result.Blockers) == 0 {
		return
	}

	blockerRows := make([][]string, 0, len(result.Blockers))
	for idx, blocker := range result.Blockers {
		blockerRows = append(blockerRows, []string{fmt.Sprintf("blocker_%d", idx+1), blocker})
	}
	d.RenderSection("Blocking Issues", []string{"id", "detail"}, blockerRows, markdown)
}

func renderReviewDoctor(d *shared.Deps, result reviewDoctorResult, markdown bool) {
	rows := [][]string{
		{"appId", result.AppID},
		{"reviewState", shared.OrNA(result.ReviewState)},
		{"blockingCount", fmt.Sprintf("%d", len(result.BlockingChecks))},
		{"warningCount", fmt.Sprintf("%d", len(result.WarningChecks))},
		{"nextAction", shared.OrNA(result.NextAction)},
	}
	d.RenderSection("Summary", []string{"field", "value"}, rows, markdown)

	contextRows := [][]string{
		{"versionId", shared.OrNA(reviewVersionField(result.Version, func(v *reviewVersionContext) string { return v.ID }))},
		{"version", shared.OrNA(reviewVersionField(result.Version, func(v *reviewVersionContext) string { return v.Version }))},
		{"platform", shared.OrNA(reviewVersionField(result.Version, func(v *reviewVersionContext) string { return v.Platform }))},
		{"versionState", shared.OrNA(reviewVersionField(result.Version, func(v *reviewVersionContext) string { return v.State }))},
		{"reviewDetail", reviewConfiguredLabel(result.ReviewDetailConfigured)},
		{"reviewDetailId", shared.OrNA(result.ReviewDetailID)},
		{"latestSubmissionId", shared.OrNA(reviewSubmissionField(result.LatestSubmission, func(s *reviewSubmissionContext) string { return s.ID }))},
	}
	d.RenderSection("Current Review", []string{"field", "value"}, contextRows, markdown)

	coverageRows := make([][]string, 0, len(result.CoverageWarnings))
	for _, warning := range result.CoverageWarnings {
		coverageRows = append(coverageRows, []string{warning.ID, warning.Status, warning.Message, warning.Remediation})
	}
	d.RenderSection("Coverage Warnings", []string{"id", "status", "message", "remediation"}, coverageRows, markdown)

	if len(result.BlockingChecks) > 0 {
		blockerRows := make([][]string, 0, len(result.BlockingChecks))
		for _, check := range result.BlockingChecks {
			blockerRows = append(blockerRows, []string{check.ID, check.Message, shared.OrNA(check.Remediation)})
		}
		d.RenderSection("Blocking Issues", []string{"id", "message", "remediation"}, blockerRows, markdown)
	}

	if len(result.WarningChecks) > 0 {
		warningRows := make([][]string, 0, len(result.WarningChecks))
		for _, check := range result.WarningChecks {
			warningRows = append(warningRows, []string{check.ID, check.Message, shared.OrNA(check.Remediation)})
		}
		d.RenderSection("Warnings", []string{"id", "message", "remediation"}, warningRows, markdown)
	}
}

func reviewVersionField(version *reviewVersionContext, field func(*reviewVersionContext) string) string {
	if version == nil {
		return ""
	}
	return strings.TrimSpace(field(version))
}

func reviewSubmissionField(submission *reviewSubmissionContext, field func(*reviewSubmissionContext) string) string {
	if submission == nil {
		return ""
	}
	return strings.TrimSpace(field(submission))
}
