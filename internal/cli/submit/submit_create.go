package submit

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

func addVersionToSubmissionOrRecover(
	ctx context.Context,
	stderr io.Writer,
	client *asc.Client,
	submissionID, versionID, appID, platform string,
	emit func(string),
) (string, string, error) {
	alreadyAttached, preflightErr := validateReviewSubmissionBeforeAdd(ctx, client, submissionID, appID, platform, versionID)
	if preflightErr != nil {
		return "", "", preflightErr
	}
	if alreadyAttached {
		message := fmt.Sprintf("Version already attached to review submission %s; skipping duplicate add.", strings.TrimSpace(submissionID))
		if emit != nil {
			emit(message)
		} else {
			fmt.Fprintln(stderr, message)
		}
		return strings.TrimSpace(submissionID), "", nil
	}

	resp, err := client.AddReviewSubmissionItem(ctx, submissionID, versionID)
	if err == nil {
		addedItemID := ""
		if resp != nil {
			addedItemID = strings.TrimSpace(resp.Data.ID)
		}
		return submissionID, addedItemID, nil
	}

	conflict := extractSubmissionConflict(err)
	conflictSubmissionID := strings.TrimSpace(conflict.SubmissionID)
	if conflict.Kind != submissionConflictAlreadyAttached || conflictSubmissionID == "" {
		return "", "", withVersionNotReviewableHint(err, versionID)
	}
	if _, verifyErr := verifyReviewSubmissionForSubmit(ctx, client, conflictSubmissionID, appID, platform, versionID); verifyErr != nil {
		reuseErr := fmt.Errorf(
			"conflict review submission %s could not be safely reused: %w",
			conflictSubmissionID,
			verifyErr,
		)
		if shared.IsValidationError(verifyErr) {
			reuseErr = shared.WithDiagnostic(reuseErr, shared.DiagnosticResourceConflict, "")
		}
		return "", "", reuseErr
	}

	message := fmt.Sprintf("Version already in review submission %s, reusing it.", conflictSubmissionID)
	if emit != nil {
		emit(message)
	} else {
		fmt.Fprintln(stderr, message)
	}
	return conflictSubmissionID, "", nil
}

// validateReviewSubmissionBeforeAdd re-reads the submission immediately before
// adding an item. The discovery response is only a candidate; the detail and
// item read establish that the submission is still ready, belongs to this app,
// and cannot be turned into a mixed submission by the add below.
func validateReviewSubmissionBeforeAdd(
	ctx context.Context,
	client *asc.Client,
	submissionID, appID, platform, versionID string,
) (bool, error) {
	submissionID = strings.TrimSpace(submissionID)
	appID = strings.TrimSpace(appID)
	platform = strings.ToUpper(strings.TrimSpace(platform))
	versionID = strings.TrimSpace(versionID)
	if submissionID == "" || appID == "" || platform == "" || versionID == "" {
		return false, fmt.Errorf("submission, app, platform, and version IDs are %w", inputerror.ErrRequired)
	}

	refreshed, err := client.GetReviewSubmissionStrict(
		ctx,
		submissionID,
		asc.WithReviewSubmissionInclude([]string{"app"}),
	)
	if err != nil {
		return false, fmt.Errorf("refresh review submission before adding item: %w", err)
	}
	if refreshed == nil {
		return false, fmt.Errorf("app store connect did not return review submission %s", submissionID)
	}
	if err := validateReviewSubmissionForMutation(&refreshed.Data, submissionID, appID, platform); err != nil {
		return false, err
	}

	summary, err := summarizeReviewSubmissionItems(ctx, client, submissionID, versionID)
	if err != nil {
		return false, fmt.Errorf("inspect review submission items before adding item: %w", err)
	}
	if summary.hasOtherItems {
		return false, unrelatedReviewItemsError(submissionID)
	}
	return summary.hasTargetVersion, nil
}

// verifyReviewSubmissionForSubmit re-reads the submission right before it is
// submitted and returns its items, so the caller can name every item that
// goes to App Review, including subscription items staged next to the version.
func verifyReviewSubmissionForSubmit(
	ctx context.Context,
	client *asc.Client,
	submissionID, appID, platform, versionID string,
) (reviewSubmissionItemSummary, error) {
	submissionID = strings.TrimSpace(submissionID)
	appID = strings.TrimSpace(appID)
	platform = strings.ToUpper(strings.TrimSpace(platform))
	versionID = strings.TrimSpace(versionID)
	if submissionID == "" || appID == "" || platform == "" || versionID == "" {
		return reviewSubmissionItemSummary{}, fmt.Errorf("submission, app, platform, and version IDs are %w", inputerror.ErrRequired)
	}

	refreshed, err := client.GetReviewSubmissionStrict(
		ctx,
		submissionID,
		asc.WithReviewSubmissionInclude([]string{"app"}),
	)
	if err != nil {
		return reviewSubmissionItemSummary{}, fmt.Errorf("refresh review submission: %w", err)
	}
	if refreshed == nil || strings.TrimSpace(refreshed.Data.ID) != submissionID {
		return reviewSubmissionItemSummary{}, fmt.Errorf("app store connect did not return review submission %s", submissionID)
	}
	if err := validateReviewSubmissionForMutation(&refreshed.Data, submissionID, appID, platform); err != nil {
		return reviewSubmissionItemSummary{}, err
	}

	summary, err := summarizeReviewSubmissionItems(ctx, client, submissionID, versionID)
	if err != nil {
		return reviewSubmissionItemSummary{}, fmt.Errorf("inspect review submission items: %w", err)
	}
	if !summary.hasTargetVersion {
		return reviewSubmissionItemSummary{}, shared.WithDiagnostic(
			shared.NewValidationError(fmt.Errorf("review submission %s does not contain target version %s", submissionID, versionID)),
			shared.DiagnosticStateNotReady,
			"",
		)
	}
	if summary.hasOtherItems {
		return reviewSubmissionItemSummary{}, unrelatedReviewItemsError(submissionID)
	}
	return summary, nil
}

// DescribeReviewItems renders items as "type id (review item itemID)".
func DescribeReviewItems(items []asc.ReviewSubmissionReceiptItem) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		part := item.Type + " " + item.ID
		if item.ReviewSubmissionItemID != "" {
			part += " (review item " + item.ReviewSubmissionItemID + ")"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", ")
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func unrelatedReviewItemsError(submissionID string) error {
	return shared.WithDiagnostic(
		shared.NewValidationError(fmt.Errorf("review submission %s contains unrelated review items", submissionID)),
		shared.DiagnosticResourceConflict,
		"",
	)
}

// inconsistentReviewListError classifies a review submission or item list
// whose rows do not match the total App Store Connect sent with it.
func inconsistentReviewListError(err error) error {
	const hint = "App Store Connect returned a review submission list that does not match its own count. Wait a moment, then run the command again."
	return shared.WithDiagnostic(shared.WithRecoveryHints(err, hint, hint), shared.DiagnosticRequestFailed, "")
}

type reviewSubmissionStateError struct {
	id    string
	state asc.ReviewSubmissionState
}

func (e *reviewSubmissionStateError) Error() string {
	return fmt.Sprintf("review submission %s is in state %q, not %q", e.id, e.state, asc.ReviewSubmissionStateReadyForReview)
}

func validateReviewSubmissionForMutation(submission *asc.ReviewSubmissionResource, expectedID, appID, platform string) error {
	expectedID = strings.TrimSpace(expectedID)
	appID = strings.TrimSpace(appID)
	platform = strings.ToUpper(strings.TrimSpace(platform))
	if submission == nil {
		return fmt.Errorf("review submission response is %w", inputerror.ErrRequired)
	}
	if submission.Type != asc.ResourceTypeReviewSubmissions {
		return fmt.Errorf("review submission %s returned resource type %q, not %q", expectedID, submission.Type, asc.ResourceTypeReviewSubmissions)
	}
	actualID := strings.TrimSpace(submission.ID)
	if actualID == "" {
		return fmt.Errorf("review submission %s returned an empty ID", expectedID)
	}
	if expectedID != "" && actualID != expectedID {
		return fmt.Errorf("app store connect returned review submission %s instead of %s", actualID, expectedID)
	}
	if submission.Attributes.SubmissionState != asc.ReviewSubmissionStateReadyForReview {
		return shared.WithDiagnostic(
			shared.NewValidationError(&reviewSubmissionStateError{id: actualID, state: submission.Attributes.SubmissionState}),
			shared.DiagnosticStateNotReady,
			"",
		)
	}
	if !strings.EqualFold(string(submission.Attributes.Platform), platform) {
		return fmt.Errorf(
			"review submission %s is for platform %q, not %q",
			actualID,
			submission.Attributes.Platform,
			platform,
		)
	}
	if submission.Relationships == nil || submission.Relationships.App == nil {
		return fmt.Errorf("review submission %s did not prove its app relationship", actualID)
	}
	appRelationship := submission.Relationships.App
	if appRelationship.Data.Type != asc.ResourceTypeApps {
		return fmt.Errorf("review submission %s returned app relationship type %q, not %q", actualID, appRelationship.Data.Type, asc.ResourceTypeApps)
	}
	actualAppID := strings.TrimSpace(appRelationship.Data.ID)
	if actualAppID == "" {
		return fmt.Errorf("review submission %s did not prove its app relationship", actualID)
	}
	if appID != "" && actualAppID != appID {
		return fmt.Errorf("review submission %s belongs to app %q, not %q", actualID, actualAppID, appID)
	}
	return nil
}

func validateReviewSubmissionCreateReceipt(receipt *asc.ReviewSubmissionResponse, appID, platform string) error {
	if receipt == nil {
		return fmt.Errorf("review submission create response is %w", inputerror.ErrRequired)
	}
	if receipt.Data.Type != asc.ResourceTypeReviewSubmissions {
		return fmt.Errorf("created review submission returned resource type %q, not %q", receipt.Data.Type, asc.ResourceTypeReviewSubmissions)
	}
	if strings.TrimSpace(receipt.Data.ID) == "" {
		return fmt.Errorf("created review submission returned an empty ID")
	}
	// Create responses may be sparse. Reject contradictory fields immediately;
	// the mandatory detail read before adding the item validates omitted fields.
	if state := strings.TrimSpace(string(receipt.Data.Attributes.SubmissionState)); state != "" && receipt.Data.Attributes.SubmissionState != asc.ReviewSubmissionStateReadyForReview {
		return fmt.Errorf("created review submission %s is in state %q, not %q", strings.TrimSpace(receipt.Data.ID), receipt.Data.Attributes.SubmissionState, asc.ReviewSubmissionStateReadyForReview)
	}
	if receiptPlatform := strings.TrimSpace(string(receipt.Data.Attributes.Platform)); receiptPlatform != "" && !strings.EqualFold(receiptPlatform, strings.TrimSpace(platform)) {
		return fmt.Errorf("created review submission %s is for platform %q, not %q", strings.TrimSpace(receipt.Data.ID), receiptPlatform, strings.TrimSpace(platform))
	}
	if relationships := receipt.Data.Relationships; relationships != nil && relationships.App != nil {
		if relationships.App.Data.Type != asc.ResourceTypeApps {
			return fmt.Errorf("created review submission %s returned app relationship type %q, not %q", strings.TrimSpace(receipt.Data.ID), relationships.App.Data.Type, asc.ResourceTypeApps)
		}
		if actualAppID := strings.TrimSpace(relationships.App.Data.ID); actualAppID == "" {
			return fmt.Errorf("created review submission %s did not prove its app relationship", strings.TrimSpace(receipt.Data.ID))
		} else if expectedAppID := strings.TrimSpace(appID); expectedAppID != "" && actualAppID != expectedAppID {
			return fmt.Errorf("created review submission %s belongs to app %q, not %q", strings.TrimSpace(receipt.Data.ID), actualAppID, expectedAppID)
		}
	}
	return nil
}

type submitCreateReviewSubmissionPreparation struct {
	reuseSubmissionID         string
	reuseSubmissionHasVersion bool
	// versionItemID is the reused draft's item for the version, and
	// stagedItems are its subscription items the command line did not name,
	// which go to App Review with the version.
	versionItemID string
	stagedItems   []asc.ReviewSubmissionReceiptItem
}

func prepareReviewSubmissionForCreate(
	ctx context.Context,
	stderr io.Writer,
	client *asc.Client,
	appID, platform, versionID string,
	emit func(string),
) (submitCreateReviewSubmissionPreparation, error) {
	return prepareReviewSubmission(ctx, stderr, client, appID, platform, versionID, emit, reviewSubmissionDiscoveryMaxPages, false)
}

// prepareReviewSubmissionForDryRun picks the draft the real run would reuse,
// with the same reads, and says it would reuse it.
func prepareReviewSubmissionForDryRun(
	ctx context.Context,
	stderr io.Writer,
	client *asc.Client,
	appID, platform, versionID string,
	emit func(string),
) (submitCreateReviewSubmissionPreparation, error) {
	return prepareReviewSubmission(ctx, stderr, client, appID, platform, versionID, emit, reviewSubmissionDiscoveryMaxPages, true)
}

// reviewSubmissionDiscoveryMaxPages bounds untrusted links.next chains while
// allowing up to 200,000 discovered submissions at the requested page size.
const reviewSubmissionDiscoveryMaxPages = 1000

func prepareReviewSubmissionForCreateWithPageLimit(
	ctx context.Context,
	stderr io.Writer,
	client *asc.Client,
	appID, platform, versionID string,
	emit func(string),
	maxPages int,
) (submitCreateReviewSubmissionPreparation, error) {
	return prepareReviewSubmission(ctx, stderr, client, appID, platform, versionID, emit, maxPages, false)
}

func prepareReviewSubmission(
	ctx context.Context,
	stderr io.Writer,
	client *asc.Client,
	appID, platform, versionID string,
	emit func(string),
	maxPages int,
	dryRun bool,
) (submitCreateReviewSubmissionPreparation, error) {
	if ctx == nil {
		return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("review submission preparation context is %w", inputerror.ErrRequired)
	}
	if client == nil {
		return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("review submission preparation client is %w", inputerror.ErrRequired)
	}
	appID = strings.TrimSpace(appID)
	platform = strings.TrimSpace(platform)
	versionID = strings.TrimSpace(versionID)
	if appID == "" || platform == "" || versionID == "" {
		return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("app, platform, and version IDs are %w", inputerror.ErrRequired)
	}
	if maxPages <= 0 {
		return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("review submission discovery page limit must be positive")
	}

	emitMessage := func(format string, args ...any) {
		message := fmt.Sprintf(format, args...)
		if emit != nil {
			emit(message)
			return
		}
		fmt.Fprintln(stderr, message)
	}

	existing, err := client.GetReviewSubmissionsStrict(
		ctx,
		appID,
		asc.WithReviewSubmissionsStates([]string{string(asc.ReviewSubmissionStateReadyForReview)}),
		asc.WithReviewSubmissionsPlatforms([]string{platform}),
		asc.WithReviewSubmissionsInclude([]string{"appStoreVersionForReview"}),
		asc.Limit[asc.ReviewSubmissionsOption](200),
	)
	if err != nil {
		return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("query ready review submissions: %w", err)
	}
	if existing == nil {
		return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("query ready review submissions: response is %w", inputerror.ErrRequired)
	}
	if existing.Data == nil {
		return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("query ready review submissions: response data is %w", inputerror.ErrRequired)
	}
	expectedSubmissions, submissionsTotalKnown := asc.ParsePagingTotalOK(existing.Meta)
	existing.Links.Next = strings.TrimSpace(existing.Links.Next)
	submissionPages := 1

	paginated, err := asc.PaginateAll(ctx, existing, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		if submissionPages >= maxPages {
			return nil, fmt.Errorf("review submission discovery pagination must not exceed %d pages", maxPages)
		}
		submissionPages++
		next, nextErr := client.GetReviewSubmissionsStrict(ctx, appID, asc.NextURL[asc.ReviewSubmissionsOption](nextURL))
		if nextErr != nil {
			return nil, nextErr
		}
		if next == nil {
			return nil, fmt.Errorf("response is %w", inputerror.ErrRequired)
		}
		if next.Data == nil {
			return nil, fmt.Errorf("response data is %w", inputerror.ErrRequired)
		}
		if nextTotal, ok := asc.ParsePagingTotalOK(next.Meta); ok {
			if submissionsTotalKnown && nextTotal != expectedSubmissions {
				return nil, inconsistentReviewListError(fmt.Errorf("paging total changed from %d to %d", expectedSubmissions, nextTotal))
			}
			expectedSubmissions = nextTotal
			submissionsTotalKnown = true
		}
		next.Links.Next = strings.TrimSpace(next.Links.Next)
		return next, nil
	})
	if err != nil {
		return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("query ready review submissions: %w", err)
	}
	all, ok := paginated.(*asc.ReviewSubmissionsResponse)
	if !ok || all == nil {
		return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("query ready review submissions: unexpected response type %T", paginated)
	}
	submissions := all.Data
	if submissionsTotalKnown && len(submissions) != expectedSubmissions {
		return submitCreateReviewSubmissionPreparation{}, inconsistentReviewListError(fmt.Errorf(
			"query ready review submissions: incomplete response: received %d of %d submissions",
			len(submissions),
			expectedSubmissions,
		))
	}

	if len(submissions) == 0 {
		return submitCreateReviewSubmissionPreparation{}, nil
	}

	result := submitCreateReviewSubmissionPreparation{}
	normalizedPlatform := strings.ToUpper(strings.TrimSpace(platform))
	targetVersionID := strings.TrimSpace(versionID)
	inspector := newReviewSubmissionInspector(client, targetVersionID)

	for i := range submissions {
		if err := validateReviewSubmissionForPreparation(&submissions[i]); err != nil {
			return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("query ready review submissions: response data[%d]: %w", i, err)
		}
	}

	// Prefer the draft whose items hold the target version over an empty one.
	// Picking an empty draft listed earlier would make the add of the version
	// fail with a 409 and recover into the version's own draft, submitting the
	// items staged there that --dry-run never named. Drafts linked to the
	// version are inspected first, so the usual case reads one draft; an empty
	// draft is kept as the fallback while the rest are inspected, because the
	// appStoreVersionForReview link can be empty.
	sort.SliceStable(submissions, func(i, j int) bool {
		return reviewSubmissionAppStoreVersionID(&submissions[i]) == targetVersionID &&
			reviewSubmissionAppStoreVersionID(&submissions[j]) != targetVersionID
	})

	reuseVerb := "Reusing existing"
	if dryRun {
		reuseVerb = "Would reuse"
	}
	emptyDraftID := ""
	for i := range submissions {
		sub := submissions[i]
		if sub.Attributes.SubmissionState != asc.ReviewSubmissionStateReadyForReview {
			continue
		}
		if normalizedPlatform != "" && !strings.EqualFold(string(sub.Attributes.Platform), normalizedPlatform) {
			continue
		}
		if strings.TrimSpace(sub.ID) == "" {
			return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("ready review submission is missing an ID")
		}
		reusable, hasVersion, reuseErr := inspector.canReuse(ctx, &sub)
		if reuseErr != nil {
			return submitCreateReviewSubmissionPreparation{}, fmt.Errorf("inspect ready review submission %q: %w", strings.TrimSpace(sub.ID), reuseErr)
		}
		if reusable {
			if !hasVersion {
				if emptyDraftID == "" {
					emptyDraftID = strings.TrimSpace(sub.ID)
				}
				continue
			}
			summary := inspector.summaries[strings.TrimSpace(sub.ID)]
			result.versionItemID = summary.targetVersionItemID
			result.stagedItems = summary.stagedItems
			emitMessage("%s review submission %s because the target version is already attached.", reuseVerb, sub.ID)
			result.reuseSubmissionID = strings.TrimSpace(sub.ID)
			result.reuseSubmissionHasVersion = true
			return result, nil
		}
		if summary, ok := inspector.summaries[strings.TrimSpace(sub.ID)]; ok && summary.holdsOnlyStagedSubscriptionItems() {
			// Cancelling it would undo what subscription attach staged; it
			// goes to review on its own.
			emitMessage(
				"Skipped review submission %s because it holds only subscription review items and not version %s. Submit it on its own with `asc review submissions-submit --id %s --confirm`.",
				sub.ID,
				targetVersionID,
				sub.ID,
			)
			continue
		}
		emitMessage(
			"Skipped stale review submission %s because it is not exclusively usable for version %s. Cancel it explicitly with `asc submit cancel --id %s --confirm` if you intend to replace it.",
			sub.ID,
			targetVersionID,
			sub.ID,
		)
	}
	if emptyDraftID != "" {
		emitMessage("%s review submission %s because it has no review items.", reuseVerb, emptyDraftID)
		result.reuseSubmissionID = emptyDraftID
	}
	return result, nil
}

func reviewSubmissionAppStoreVersionID(submission *asc.ReviewSubmissionResource) string {
	if submission == nil || submission.Relationships == nil || submission.Relationships.AppStoreVersionForReview == nil {
		return ""
	}
	if submission.Relationships.AppStoreVersionForReview.Data.Type != asc.ResourceTypeAppStoreVersions {
		return ""
	}
	return strings.TrimSpace(submission.Relationships.AppStoreVersionForReview.Data.ID)
}

func validateReviewSubmissionForPreparation(submission *asc.ReviewSubmissionResource) error {
	if submission == nil {
		return fmt.Errorf("resource is %w", inputerror.ErrRequired)
	}
	if submission.Type != asc.ResourceTypeReviewSubmissions {
		return fmt.Errorf("resource type must be %q, got %q", asc.ResourceTypeReviewSubmissions, submission.Type)
	}
	if strings.TrimSpace(submission.ID) == "" {
		return fmt.Errorf("resource ID must not be empty")
	}
	if strings.TrimSpace(string(submission.Attributes.SubmissionState)) == "" {
		return fmt.Errorf("state must not be empty")
	}
	if strings.TrimSpace(string(submission.Attributes.Platform)) == "" {
		return fmt.Errorf("platform must not be empty")
	}
	if submission.Relationships == nil {
		return nil
	}
	for name, relationship := range map[string]struct {
		value        *asc.Relationship
		expectedType asc.ResourceType
	}{
		"app":                      {value: submission.Relationships.App, expectedType: asc.ResourceTypeApps},
		"appStoreVersionForReview": {value: submission.Relationships.AppStoreVersionForReview, expectedType: asc.ResourceTypeAppStoreVersions},
		"submittedByActor":         {value: submission.Relationships.SubmittedByActor, expectedType: asc.ResourceTypeActors},
		"lastUpdatedByActor":       {value: submission.Relationships.LastUpdatedByActor, expectedType: asc.ResourceTypeActors},
	} {
		if relationship.value == nil {
			continue
		}
		resourceType := strings.TrimSpace(string(relationship.value.Data.Type))
		resourceID := strings.TrimSpace(relationship.value.Data.ID)
		if resourceType == "" && resourceID == "" {
			continue
		}
		if resourceType != string(relationship.expectedType) {
			return fmt.Errorf("relationship %s type must be %q, got %q", name, relationship.expectedType, resourceType)
		}
		if resourceID == "" {
			return fmt.Errorf("relationship %s ID must not be empty", name)
		}
	}
	return nil
}

type reviewSubmissionItemSummary struct {
	hasItems            bool
	hasTargetVersion    bool
	hasOtherItems       bool
	targetVersionItemID string
	// stagedItems are subscription and subscription group version items,
	// which go to review with the app version.
	stagedItems []asc.ReviewSubmissionReceiptItem
}

// holdsOnlyStagedSubscriptionItems reports whether a draft holds subscription
// or subscription group versions and nothing else, not even an app version.
func (s reviewSubmissionItemSummary) holdsOnlyStagedSubscriptionItems() bool {
	return len(s.stagedItems) > 0 && !s.hasTargetVersion && !s.hasOtherItems
}

// reusableForVersion reports whether review submit reuses a draft with these
// items: it is empty, or it holds the target version and nothing else but
// staged subscription items.
func (s reviewSubmissionItemSummary) reusableForVersion() bool {
	return !s.hasItems || (s.hasTargetVersion && !s.hasOtherItems)
}

// reviewSubmissionInspector answers reuse and cancellation questions about the
// app's ready-for-review submissions. Item membership does not change while
// preparation runs, so each submission is inspected at most once per pass.
type reviewSubmissionInspector struct {
	client          *asc.Client
	targetVersionID string
	summaries       map[string]reviewSubmissionItemSummary
	summaryErrors   map[string]error
}

func newReviewSubmissionInspector(client *asc.Client, targetVersionID string) *reviewSubmissionInspector {
	return &reviewSubmissionInspector{
		client:          client,
		targetVersionID: strings.TrimSpace(targetVersionID),
		summaries:       make(map[string]reviewSubmissionItemSummary),
		summaryErrors:   make(map[string]error),
	}
}

func (i *reviewSubmissionInspector) summarize(ctx context.Context, submissionID string) (reviewSubmissionItemSummary, error) {
	submissionID = strings.TrimSpace(submissionID)
	if cached, ok := i.summaries[submissionID]; ok {
		return cached, nil
	}
	if cachedErr, ok := i.summaryErrors[submissionID]; ok {
		return reviewSubmissionItemSummary{}, cachedErr
	}
	summary, err := summarizeReviewSubmissionItems(ctx, i.client, submissionID, i.targetVersionID)
	if err != nil {
		i.summaryErrors[submissionID] = err
		return reviewSubmissionItemSummary{}, err
	}
	i.summaries[submissionID] = summary
	return summary, nil
}

func (i *reviewSubmissionInspector) canReuse(ctx context.Context, submission *asc.ReviewSubmissionResource) (reusable bool, hasVersion bool, err error) {
	if submission == nil {
		return false, false, nil
	}

	submissionID := strings.TrimSpace(submission.ID)
	if submissionID == "" {
		return false, false, nil
	}
	if linkedVersionID := reviewSubmissionAppStoreVersionID(submission); linkedVersionID != "" && linkedVersionID != i.targetVersionID {
		return false, false, nil
	}

	itemSummary, err := i.summarize(ctx, submissionID)
	if err != nil {
		return false, false, err
	}
	if !itemSummary.reusableForVersion() {
		return false, false, nil
	}
	return true, itemSummary.hasTargetVersion, nil
}

// ReviewSubmissionHoldsOnlyVersion reports whether a draft review submission
// is empty or holds versionID with nothing else but subscription and
// subscription group versions, the same check review submit makes before it
// reuses a draft, and returns those subscription items. Submitting any other
// draft would also send unrelated items; submitting this one sends its
// subscription items with the version.
func ReviewSubmissionHoldsOnlyVersion(ctx context.Context, client *asc.Client, submissionID, versionID string) (bool, []asc.ReviewSubmissionReceiptItem, error) {
	summary, err := summarizeReviewSubmissionItems(ctx, client, submissionID, versionID)
	if err != nil {
		return false, nil, err
	}
	if !summary.reusableForVersion() {
		return false, nil, nil
	}
	return true, summary.stagedItems, nil
}

// reviewSubmissionItemsMaxPages bounds untrusted links.next chains while
// allowing a large realistic review-submission item collection (200 items per
// page, up to 200,000 items).
const reviewSubmissionItemsMaxPages = 1000

func summarizeReviewSubmissionItems(
	ctx context.Context,
	client *asc.Client,
	submissionID, targetVersionID string,
) (reviewSubmissionItemSummary, error) {
	return summarizeReviewSubmissionItemsWithPageLimit(ctx, client, submissionID, targetVersionID, reviewSubmissionItemsMaxPages)
}

func summarizeReviewSubmissionItemsWithPageLimit(
	ctx context.Context,
	client *asc.Client,
	submissionID, targetVersionID string,
	maxPages int,
) (reviewSubmissionItemSummary, error) {
	var summary reviewSubmissionItemSummary

	if ctx == nil {
		return summary, fmt.Errorf("review submission item context is %w", inputerror.ErrRequired)
	}
	submissionID = strings.TrimSpace(submissionID)
	targetVersionID = strings.TrimSpace(targetVersionID)
	if client == nil {
		return summary, fmt.Errorf("review submission item client is %w", inputerror.ErrRequired)
	}
	if submissionID == "" || targetVersionID == "" {
		return summary, fmt.Errorf("submission and target version IDs are %w", inputerror.ErrRequired)
	}
	if maxPages <= 0 {
		return summary, fmt.Errorf("review submission item page limit must be positive")
	}

	// appStoreVersion must be INCLUDED, not merely named in fields[]. fields[] is a sparse-fieldset
	// selector: it narrows what comes back, and the API answers it with items that carry "links" only
	// and no "relationships" key at all. Every item then reads as an empty version id,
	// hasTargetVersion never becomes true, and a correctly prepared submission is rejected as not
	// containing its version. include= is what makes App Store Connect materialise the linkage;
	// fields[] rides along to keep the item payload narrow.
	resp, err := client.GetReviewSubmissionItemsStrict(
		ctx,
		submissionID,
		asc.WithReviewSubmissionItemsInclude(reviewSubmissionItemLinkages),
		asc.WithReviewSubmissionItemsFields(reviewSubmissionItemFields),
		asc.Limit[asc.ReviewSubmissionItemsOption](200),
	)
	if err != nil {
		return summary, err
	}
	if resp == nil {
		return summary, fmt.Errorf("review submission items response is %w", inputerror.ErrRequired)
	}
	if resp.Data == nil {
		return summary, fmt.Errorf("review submission items response data is %w", inputerror.ErrRequired)
	}

	page := 0
	itemsSeen := 0
	expectedItems, itemsTotalKnown := asc.ParsePagingTotalOK(resp.Meta)
	consume := func(pageResponse asc.PaginatedResponse) error {
		page++
		if page > maxPages {
			return fmt.Errorf("review submission items pagination must not exceed %d pages", maxPages)
		}
		pageItems, ok := pageResponse.(*asc.ReviewSubmissionItemsResponse)
		if !ok || pageItems == nil {
			return fmt.Errorf("unexpected review submission items response type %T", pageResponse)
		}
		if pageItems.Data == nil {
			return fmt.Errorf("review submission items response data is %w", inputerror.ErrRequired)
		}
		pageItems.Links.Next = strings.TrimSpace(pageItems.Links.Next)
		for index := range pageItems.Data {
			if err := validateReviewSubmissionItemForInspection(&pageItems.Data[index]); err != nil {
				return fmt.Errorf("review submission item[%d]: %w", index, err)
			}
		}
		if nextTotal, ok := asc.ParsePagingTotalOK(pageItems.Meta); ok {
			if itemsTotalKnown && nextTotal != expectedItems {
				return inconsistentReviewListError(fmt.Errorf("review submission items paging total changed from %d to %d", expectedItems, nextTotal))
			}
			expectedItems = nextTotal
			itemsTotalKnown = true
		}
		accumulateReviewSubmissionItemSummary(&summary, pageItems.Data, targetVersionID)
		itemsSeen += len(pageItems.Data)
		if itemsTotalKnown && itemsSeen > expectedItems {
			return inconsistentReviewListError(fmt.Errorf("review submission items response exceeded total: received %d of %d items", itemsSeen, expectedItems))
		}
		if strings.TrimSpace(pageItems.Links.Next) == "" && itemsTotalKnown && itemsSeen != expectedItems {
			return inconsistentReviewListError(fmt.Errorf("review submission items response is incomplete: received %d of %d items", itemsSeen, expectedItems))
		}
		return nil
	}
	fetchNext := func(fetchCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		if page >= maxPages {
			return nil, fmt.Errorf("review submission items pagination must not exceed %d pages", maxPages)
		}
		return client.GetReviewSubmissionItemsStrict(fetchCtx, submissionID, asc.NextURL[asc.ReviewSubmissionItemsOption](strings.TrimSpace(nextURL)))
	}
	if err := asc.PaginateEach(ctx, resp, fetchNext, consume); err != nil {
		return summary, err
	}
	return summary, nil
}

// reviewSubmissionItemLinkages are the item relationships the summary reads:
// the app version, and the subscription and subscription group versions that
// App Store Connect reviews together with it.
var reviewSubmissionItemLinkages = []string{"appStoreVersion", "subscriptionGroupVersion", "subscriptionVersion"}

var reviewSubmissionItemFields = []string{"state", "appStoreVersion", "subscriptionGroupVersion", "subscriptionVersion"}

// stagedSubscriptionItem reports whether item holds only a subscription or
// subscription group version, as `asc web review subscriptions attach
// --review-items` stages next to the app version, and names it. Such items
// travel with the version, so they do not make its draft unrelated; any other
// item does.
func stagedSubscriptionItem(item asc.ReviewSubmissionItemResource) (asc.ReviewSubmissionReceiptItem, bool) {
	rel := item.Relationships
	if rel == nil || reviewSubmissionItemVersionID(item) != "" {
		return asc.ReviewSubmissionReceiptItem{}, false
	}
	sub := rel.SubscriptionVersion != nil && rel.SubscriptionVersion.Data.Type == asc.ResourceTypeSubscriptionVersions && strings.TrimSpace(rel.SubscriptionVersion.Data.ID) != ""
	group := rel.SubscriptionGroupVersion != nil && rel.SubscriptionGroupVersion.Data.Type == asc.ResourceTypeSubscriptionGroupVersions && strings.TrimSpace(rel.SubscriptionGroupVersion.Data.ID) != ""
	if sub == group {
		return asc.ReviewSubmissionReceiptItem{}, false
	}
	linked := rel.SubscriptionVersion
	if group {
		linked = rel.SubscriptionGroupVersion
	}
	return asc.ReviewSubmissionReceiptItem{
		Type:                   string(linked.Data.Type),
		ID:                     strings.TrimSpace(linked.Data.ID),
		ReviewSubmissionItemID: strings.TrimSpace(item.ID),
	}, true
}

func accumulateReviewSubmissionItemSummary(summary *reviewSubmissionItemSummary, items []asc.ReviewSubmissionItemResource, targetVersionID string) {
	if summary == nil {
		return
	}

	targetVersionID = strings.TrimSpace(targetVersionID)
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.Attributes.State), "REMOVED") {
			continue
		}
		summary.hasItems = true

		versionID := reviewSubmissionItemVersionID(item)
		staged, isStaged := stagedSubscriptionItem(item)
		switch {
		case isStaged:
			summary.stagedItems = append(summary.stagedItems, staged)
		case targetVersionID != "" && versionID == targetVersionID:
			summary.hasTargetVersion = true
			summary.targetVersionItemID = strings.TrimSpace(item.ID)
		case versionID != "":
			summary.hasOtherItems = true
		default:
			// If the item is not the target version, treat it as unrelated and
			// avoid reusing the submission implicitly.
			summary.hasOtherItems = true
		}
	}
}

func reviewSubmissionItemVersionID(item asc.ReviewSubmissionItemResource) string {
	if item.Relationships == nil || item.Relationships.AppStoreVersion == nil {
		return ""
	}
	if item.Relationships.AppStoreVersion.Data.Type != asc.ResourceTypeAppStoreVersions {
		return ""
	}
	return strings.TrimSpace(item.Relationships.AppStoreVersion.Data.ID)
}

func validateReviewSubmissionItemForInspection(item *asc.ReviewSubmissionItemResource) error {
	if item == nil {
		return fmt.Errorf("resource is %w", inputerror.ErrRequired)
	}
	if item.Type != asc.ResourceTypeReviewSubmissionItems {
		return fmt.Errorf("resource type must be %q, got %q", asc.ResourceTypeReviewSubmissionItems, item.Type)
	}
	if strings.TrimSpace(item.ID) == "" {
		return fmt.Errorf("resource ID must not be empty")
	}
	if item.Relationships == nil {
		return nil
	}
	for name, relationship := range map[string]struct {
		value        *asc.Relationship
		expectedType asc.ResourceType
	}{
		"appStoreVersion":                 {value: item.Relationships.AppStoreVersion, expectedType: asc.ResourceTypeAppStoreVersions},
		"appCustomProductPageVersion":     {value: item.Relationships.AppCustomProductPageVersion, expectedType: asc.ResourceTypeAppCustomProductPageVersions},
		"appEvent":                        {value: item.Relationships.AppEvent, expectedType: asc.ResourceTypeAppEvents},
		"appStoreVersionExperiment":       {value: item.Relationships.AppStoreVersionExperiment, expectedType: asc.ResourceTypeAppStoreVersionExperiments},
		"appStoreVersionExperimentV2":     {value: item.Relationships.AppStoreVersionExperimentV2, expectedType: asc.ResourceTypeAppStoreVersionExperiments},
		"backgroundAssetVersion":          {value: item.Relationships.BackgroundAssetVersion, expectedType: asc.ResourceTypeBackgroundAssetVersions},
		"gameCenterAchievementVersion":    {value: item.Relationships.GameCenterAchievementVersion, expectedType: asc.ResourceTypeGameCenterAchievementVersions},
		"gameCenterActivityVersion":       {value: item.Relationships.GameCenterActivityVersion, expectedType: asc.ResourceTypeGameCenterActivityVersions},
		"gameCenterChallengeVersion":      {value: item.Relationships.GameCenterChallengeVersion, expectedType: asc.ResourceTypeGameCenterChallengeVersions},
		"gameCenterLeaderboardSetVersion": {value: item.Relationships.GameCenterLeaderboardSetVersion, expectedType: asc.ResourceTypeGameCenterLeaderboardSetVersions},
		"gameCenterLeaderboardVersion":    {value: item.Relationships.GameCenterLeaderboardVersion, expectedType: asc.ResourceTypeGameCenterLeaderboardVersions},
		"inAppPurchaseVersion":            {value: item.Relationships.InAppPurchaseVersion, expectedType: asc.ResourceTypeInAppPurchaseVersions},
		"subscriptionVersion":             {value: item.Relationships.SubscriptionVersion, expectedType: asc.ResourceTypeSubscriptionVersions},
		"subscriptionGroupVersion":        {value: item.Relationships.SubscriptionGroupVersion, expectedType: asc.ResourceTypeSubscriptionGroupVersions},
	} {
		if relationship.value == nil {
			continue
		}
		resourceType := strings.TrimSpace(string(relationship.value.Data.Type))
		resourceID := strings.TrimSpace(relationship.value.Data.ID)
		if resourceType == "" && resourceID == "" {
			continue
		}
		if resourceType != string(relationship.expectedType) {
			return fmt.Errorf("relationship %s type must be %q, got %q", name, relationship.expectedType, resourceType)
		}
		if resourceID == "" {
			return fmt.Errorf("relationship %s ID must not be empty", name)
		}
	}
	return nil
}

func refreshReviewSubmission(ctx context.Context, client *asc.Client, submissionID string) (*asc.ReviewSubmissionResource, error) {
	submissionID = strings.TrimSpace(submissionID)
	if submissionID == "" || client == nil {
		return nil, nil
	}
	resp, err := client.GetReviewSubmissionStrict(ctx, submissionID)
	if err != nil {
		return nil, err
	}
	return &resp.Data, nil
}

func preserveCreatedReviewSubmission(stderr io.Writer, submissionID string, emit func(string)) {
	submissionID = strings.TrimSpace(submissionID)
	if submissionID == "" {
		return
	}
	// The submission is usually still an unsubmitted draft (READY_FOR_REVIEW),
	// which App Store Connect refuses to cancel; it is only cancelable once a
	// final submit reached App Review. Name the commands for both states.
	message := fmt.Sprintf(
		"Preserved newly created review submission %s instead of canceling it automatically because it may now contain review items. Retry the command if this run reports an error; it will reuse the draft when safe. Check its state with `asc review submissions-get --id %s --include items`. App Store Connect does not cancel an unsubmitted draft (READY_FOR_REVIEW): change it with `asc review items remove` or send it with `asc review submissions-submit --id %s --confirm`. Once it was submitted, cancel it with `asc submit cancel --id %s --confirm`.",
		submissionID,
		submissionID,
		submissionID,
		submissionID,
	)
	if emit != nil {
		emit(message)
	} else {
		fmt.Fprintln(stderr, message)
	}
}
