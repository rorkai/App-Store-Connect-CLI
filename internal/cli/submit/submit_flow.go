package submit

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// BuildAttachmentResult captures the resolved state of ensuring a build is
// attached to an App Store version.
type BuildAttachmentResult struct {
	VersionID       string `json:"versionId"`
	BuildID         string `json:"buildId"`
	CurrentBuildID  string `json:"currentBuildId,omitempty"`
	Attached        bool   `json:"attached,omitempty"`
	AlreadyAttached bool   `json:"alreadyAttached,omitempty"`
	WouldAttach     bool   `json:"wouldAttach,omitempty"`
}

// SubmitResolvedVersionOptions configures the shared App Store submission flow
// used by submit, release, and publish surfaces.
type SubmitResolvedVersionOptions struct {
	AppID     string
	VersionID string
	// VersionString and VersionState, when set, refuse an approved version.
	VersionString              string
	VersionState               string
	BuildID                    string
	Platform                   string
	SubscriptionIDs            []string
	SubscriptionGroupIDs       []string
	ExistingLegacySubmissionID string
	RequestTimeout             time.Duration
	EnsureBuildAttached        bool
	LookupExistingSubmission   bool
	DryRun                     bool
	// WouldReplaceSubmissionID is a review submission that a DryRun plans
	// without, because the real run cancels it first.
	WouldReplaceSubmissionID string
	Emit                     func(string)
}

// SubmitResolvedVersionResult captures the outcome of creating/submitting a
// review submission for an already-resolved version.
type SubmitResolvedVersionResult struct {
	SubmissionID     string                 `json:"submissionId,omitempty"`
	SubmittedDate    string                 `json:"submittedDate,omitempty"`
	AlreadySubmitted bool                   `json:"alreadySubmitted,omitempty"`
	WouldSubmit      bool                   `json:"wouldSubmit,omitempty"`
	BuildAttachment  *BuildAttachmentResult `json:"buildAttachment,omitempty"`
	// ReviewItems lists every item the submission sends (or, with DryRun,
	// would send) to App Review, the version first.
	ReviewItems []asc.ReviewSubmissionReceiptItem `json:"reviewItems,omitempty"`
	Messages    []string                          `json:"messages,omitempty"`
}

// SubmissionLocalizationPreflightWithTimeout runs localization preflight with
// an explicit request budget when the caller needs a per-phase timeout.
func SubmissionLocalizationPreflightWithTimeout(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	appID, versionID, platform string,
	requestTimeout time.Duration,
	retryCommand string,
) error {
	return runSubmissionLocalizationPreflight(ctx, d, client, appID, versionID, platform, requestTimeout, "", retryCommand)
}

// SubmissionAgeRatingPreflightWith runs the age rating declaration check on d.
func SubmissionAgeRatingPreflightWith(ctx context.Context, d *shared.Deps, client *asc.Client, appID, versionID string, requestTimeout time.Duration, retryCommand string) error {
	return runSubmissionAgeRatingPreflight(ctx, d, client, appID, versionID, requestTimeout, retryCommand)
}

// SubmissionSubscriptionPreflightWithTimeout runs subscription preflight with
// an explicit request budget when the caller needs a per-phase timeout.
func SubmissionSubscriptionPreflightWithTimeout(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	appID string,
	requestTimeout time.Duration,
	retryCommand string,
) {
	runSubmissionSubscriptionPreflight(ctx, d, client, appID, requestTimeout, retryCommand)
}

// LookupExistingSubmissionForVersion returns the existing legacy submission ID
// for an App Store version, if one already exists.
func LookupExistingSubmissionForVersion(ctx context.Context, client *asc.Client, versionID string, requestTimeout time.Duration) (string, error) {
	resolvedVersionID := strings.TrimSpace(versionID)
	if resolvedVersionID == "" {
		return "", fmt.Errorf("resolved version ID is empty")
	}

	lookupCtx, lookupCancel := submitResolvedVersionPhaseContext(ctx, requestTimeout)
	legacySubmission, err := client.GetAppStoreVersionSubmissionForVersion(lookupCtx, resolvedVersionID)
	lookupCancel()
	if err != nil {
		if asc.IsNotFound(err) {
			return "", nil
		}
		return "", err
	}

	return strings.TrimSpace(legacySubmission.Data.ID), nil
}

// LookupExistingSubmissionForBuild returns the existing legacy submission ID
// for an App Store version, if one exists, once the submitted version is shown
// to carry buildID. A version submitted with another build is an error: buildID
// was not submitted, and App Store Connect does not change the build of a
// submitted version. hasSubscriptions tells the recovery hint that the command
// also names subscriptions, which the resubmit must keep.
func LookupExistingSubmissionForBuild(ctx context.Context, client *asc.Client, appID, versionID, buildID string, hasSubscriptions bool, requestTimeout time.Duration) (string, error) {
	submissionID, err := LookupExistingSubmissionForVersion(ctx, client, versionID, requestTimeout)
	if err != nil {
		return "", fmt.Errorf("failed to lookup existing submission: %w", err)
	}
	buildID = strings.TrimSpace(buildID)
	if submissionID == "" || buildID == "" {
		return submissionID, nil
	}

	versionID = strings.TrimSpace(versionID)
	buildCtx, buildCancel := submitResolvedVersionPhaseContext(ctx, requestTimeout)
	current, err := client.GetAppStoreVersionBuild(buildCtx, versionID)
	buildCancel()
	currentBuildID := ""
	if err != nil {
		if !asc.IsNotFound(err) {
			return "", fmt.Errorf("read build of submitted version %s: %w", versionID, err)
		}
	} else if current != nil {
		currentBuildID = strings.TrimSpace(current.Data.ID)
	}
	if currentBuildID != buildID {
		return "", submittedVersionWithOtherBuildError(strings.TrimSpace(appID), versionID, submissionID, currentBuildID, buildID, hasSubscriptions)
	}
	return submissionID, nil
}

func submittedVersionWithOtherBuildError(appID, versionID, submissionID, currentBuildID, buildID string, hasSubscriptions bool) error {
	resume := fmt.Sprintf("resume with `asc review submit --app %q --version-id %q --build-id %q --confirm`", appID, versionID, buildID)
	var jsonResume shared.JSONHint = "resume with asc review submit --app APP_ID --version-id VERSION_ID --build-id BUILD_ID --confirm"
	if hasSubscriptions {
		const keep = " and the same --subscription-id and --subscription-group-id flags"
		resume += keep
		jsonResume += keep
	}
	return shared.WithRecoveryHints(shared.WithDiagnostic(
		&submittedWithOtherBuild{err: fmt.Errorf(
			"version %s is already submitted (submission %s) with build %q, not %q; build %q was not submitted",
			versionID,
			submissionID,
			currentBuildID,
			buildID,
			buildID,
		)},
		shared.DiagnosticResourceConflict,
		"",
	), fmt.Sprintf(
		"To submit build %q instead, cancel the submission with `asc submit cancel --version-id %q --confirm`, wait until `asc submit status --version-id %q` no longer shows CANCELING, then %s.",
		buildID,
		versionID,
		versionID,
		resume,
	), "To submit the requested build instead, cancel the submission with asc submit cancel --version-id VERSION_ID --confirm, wait until asc submit status --version-id VERSION_ID no longer shows CANCELING, then "+jsonResume+".")
}

// EnsureBuildAttachedWith ensures the target build is attached to the resolved
// App Store version, on d. In dry-run mode it reports the planned change
// without mutating.
func EnsureBuildAttachedWith(ctx context.Context, d *shared.Deps, client *asc.Client, versionID, buildID string, dryRun bool) (BuildAttachmentResult, error) {
	return ensureBuildAttached(ctx, d, client, versionID, buildID, dryRun)
}

func ensureBuildAttached(ctx context.Context, d *shared.Deps, client *asc.Client, versionID, buildID string, dryRun bool) (BuildAttachmentResult, error) {
	result := BuildAttachmentResult{
		VersionID: strings.TrimSpace(versionID),
		BuildID:   strings.TrimSpace(buildID),
	}
	if result.VersionID == "" {
		return result, fmt.Errorf("attach build: resolved version ID is empty")
	}
	if result.BuildID == "" {
		return result, fmt.Errorf("attach build: build ID is %w", inputerror.ErrRequired)
	}

	buildResp, err := shared.RetryReadWithFreshTimeoutWith(ctx, d, func(requestCtx context.Context) (*asc.BuildResponse, error) {
		return client.GetAppStoreVersionBuild(requestCtx, result.VersionID)
	})
	if err != nil {
		if !asc.IsNotFound(err) {
			return result, fmt.Errorf("attach build: failed to fetch current build: %w", err)
		}
	} else {
		result.CurrentBuildID = strings.TrimSpace(buildResp.Data.ID)
	}

	if result.CurrentBuildID == result.BuildID {
		result.AlreadyAttached = true
		return result, nil
	}

	if dryRun {
		result.WouldAttach = true
		return result, nil
	}

	_, _, err = shared.RunReconciledMutationWith(
		ctx,
		d,
		func(requestCtx context.Context) (string, error) {
			attachErr := client.AttachBuildToVersion(requestCtx, result.VersionID, result.BuildID)
			return result.BuildID, attachErr
		},
		func(readbackCtx context.Context) (string, bool, error) {
			current, readErr := shared.RetryReadWithFreshTimeoutWith(readbackCtx, d, func(requestCtx context.Context) (*asc.BuildResponse, error) {
				return client.GetAppStoreVersionBuild(requestCtx, result.VersionID)
			})
			if readErr != nil {
				if asc.IsNotFound(readErr) {
					return "", false, nil
				}
				return "", false, readErr
			}
			currentID := strings.TrimSpace(current.Data.ID)
			return currentID, currentID == result.BuildID, nil
		},
	)
	if err != nil {
		return result, fmt.Errorf("attach build: %w", err)
	}
	result.Attached = true
	return result, nil
}

// SubmitResolvedVersionWith runs the shared modern review-submission flow for
// an already-resolved version ID, on d.
func SubmitResolvedVersionWith(ctx context.Context, d *shared.Deps, client *asc.Client, opts SubmitResolvedVersionOptions) (SubmitResolvedVersionResult, error) {
	return submitResolvedVersion(ctx, d, client, opts)
}

func submitResolvedVersion(ctx context.Context, d *shared.Deps, client *asc.Client, opts SubmitResolvedVersionOptions) (SubmitResolvedVersionResult, error) {
	result := SubmitResolvedVersionResult{
		Messages: make([]string, 0),
	}

	emit := func(message string) {
		trimmed := strings.TrimSpace(message)
		if trimmed == "" {
			return
		}
		result.Messages = append(result.Messages, trimmed)
		if opts.Emit != nil {
			opts.Emit(trimmed)
		}
	}

	versionID := strings.TrimSpace(opts.VersionID)
	if versionID == "" {
		return result, fmt.Errorf("submit review: resolved version ID is empty")
	}
	appID := strings.TrimSpace(opts.AppID)
	if appID == "" {
		return result, fmt.Errorf("submit review: app ID is %w", inputerror.ErrRequired)
	}
	platform := strings.TrimSpace(opts.Platform)
	if platform == "" {
		return result, fmt.Errorf("submit review: platform is %w", inputerror.ErrRequired)
	}

	if opts.LookupExistingSubmission {
		buildToVerify := ""
		if opts.EnsureBuildAttached {
			buildToVerify = opts.BuildID
		}
		existingSubmissionID, err := LookupExistingSubmissionForBuild(ctx, client, appID, versionID, buildToVerify, len(opts.SubscriptionIDs) > 0 || len(opts.SubscriptionGroupIDs) > 0, opts.RequestTimeout)
		if err != nil {
			return result, fmt.Errorf("submit review: %w", err)
		}
		if existingSubmissionID != "" {
			result.AlreadySubmitted = true
			result.SubmissionID = existingSubmissionID
			return result, nil
		}
	}

	var (
		preparedSubmission submitCreateReviewSubmissionPreparation
		err                error
	)
	// Read-only, so --dry-run runs it too and refuses what the real run refuses.
	openCtx, openCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
	openSubmission, openErr := findOpenSubmissionForVersion(openCtx, client, appID, platform, versionID)
	openCancel()
	if openErr != nil {
		return result, fmt.Errorf("submit review: query open review submissions: %w", openErr)
	}
	if opts.DryRun && openSubmission.id != "" && openSubmission.id == opts.WouldReplaceSubmissionID &&
		openSubmission.state != asc.ReviewSubmissionStateUnresolvedIssues {
		openSubmission = openReviewSubmission{}
	}
	switch openSubmission.state {
	case asc.ReviewSubmissionStateUnresolvedIssues:
		buildToAttach := ""
		if opts.EnsureBuildAttached {
			buildToAttach = strings.TrimSpace(opts.BuildID)
		}
		return result, unresolvedSubmissionError(openSubmission.id, versionID, buildToAttach)
	case asc.ReviewSubmissionStateWaitingForReview, asc.ReviewSubmissionStateInReview:
		if opts.EnsureBuildAttached {
			attachmentCtx, attachmentCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
			attachment, attachmentErr := ensureBuildAttached(attachmentCtx, d, client, versionID, opts.BuildID, true)
			attachmentCancel()
			if attachmentErr != nil {
				return result, attachmentErr
			}
			if !attachment.AlreadyAttached {
				return result, submittedWithOtherBuildError(openSubmission, appID, versionID, attachment.CurrentBuildID, attachment.BuildID)
			}
			result.BuildAttachment = &attachment
		}
		if len(opts.SubscriptionIDs) > 0 || len(opts.SubscriptionGroupIDs) > 0 {
			verifyCtx, verifyCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
			verifyErr := verifyOpenSubmissionIncludesSubscriptions(
				verifyCtx,
				client,
				appID,
				versionID,
				openSubmission,
				opts.SubscriptionIDs,
				opts.SubscriptionGroupIDs,
			)
			verifyCancel()
			if verifyErr != nil {
				return result, fmt.Errorf("submit review: %w", verifyErr)
			}
		}
		result.AlreadySubmitted = true
		result.SubmissionID = openSubmission.id
		emit(fmt.Sprintf("Version %s is already in review submission %s (%s); nothing to submit.", versionID, openSubmission.id, openSubmission.state))
		return result, nil
	}

	if err := RequireVersionNotApproved(appID, versionID, opts.VersionString, platform, opts.VersionState); err != nil {
		return result, fmt.Errorf("submit review: %w", err)
	}

	if openSubmission.id == "" && strings.TrimSpace(opts.ExistingLegacySubmissionID) != "" && (len(opts.SubscriptionIDs) > 0 || len(opts.SubscriptionGroupIDs) > 0) {
		return result, fmt.Errorf("submit review: %w", reviewSubmissionConflict(
			fmt.Errorf(
				"version %s is already submitted (submission %s), which cannot stage requested subscriptions; cancel it with `asc submit cancel --version-id %q --confirm` before resubmitting",
				versionID,
				strings.TrimSpace(opts.ExistingLegacySubmissionID),
				versionID,
			),
			"",
		))
	}

	// Read-only, so --dry-run runs it too and names the same draft items the
	// real run submits.
	preparationCtx, preparationCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
	prepare := prepareReviewSubmissionForCreate
	if opts.DryRun {
		prepare = prepareReviewSubmissionForDryRun
	}
	preparedSubmission, err = prepare(preparationCtx, d.IO.ErrOut, client, appID, platform, versionID, emit)
	preparationCancel()
	if err != nil {
		return result, fmt.Errorf("submit review: prepare review submission: %w", err)
	}

	hasSubscriptions := len(opts.SubscriptionIDs) > 0 || len(opts.SubscriptionGroupIDs) > 0
	var subPlan ReviewSubmitSubscriptionPlan
	if hasSubscriptions {
		subPlanCtx, subPlanCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
		subPlan, err = PlanReviewSubmitSubscriptions(
			subPlanCtx,
			client,
			appID,
			preparedSubmission.reuseSubmissionID,
			opts.SubscriptionIDs,
			opts.SubscriptionGroupIDs,
		)
		subPlanCancel()
		if err != nil {
			return result, fmt.Errorf("submit review: %w", err)
		}
	}

	if opts.EnsureBuildAttached {
		attachmentCtx, attachmentCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
		attachment, attachmentErr := ensureBuildAttached(attachmentCtx, d, client, versionID, opts.BuildID, opts.DryRun)
		attachmentCancel()
		result.BuildAttachment = &attachment
		if attachmentErr != nil {
			return result, attachmentErr
		}
	}

	for _, notice := range subPlan.SkipNotices {
		emit(shared.SanitizeTerminal(notice))
	}
	for _, note := range subPlan.CompanionNotes {
		emit(shared.SanitizeTerminal(note))
	}

	if opts.DryRun {
		result.WouldSubmit = true
		emitDryRunPlannedSubscriptions(emit, preparedSubmission.reuseSubmissionID, subPlan)
		unnamedStaged := filterUnnamedStagedItems(preparedSubmission.stagedItems, subPlan.NamedKeys)
		emitUnnamedReviewItems(emit, preparedSubmission.reuseSubmissionID, versionID, unnamedStaged, true)
		result.ReviewItems = reviewReceiptItemsForDryRun(
			versionID,
			preparedSubmission.versionItemID,
			preparedSubmission.reuseSubmissionID,
			subPlan,
			unnamedStaged,
		)
		return result, nil
	}

	submissionIDToSubmit := strings.TrimSpace(preparedSubmission.reuseSubmissionID)
	createdSubmissionID := ""
	if submissionIDToSubmit == "" {
		createCtx, createCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
		reviewSubmission, createErr := client.CreateReviewSubmission(createCtx, appID, asc.Platform(platform))
		createCancel()
		if createErr != nil {
			var partialErr *asc.ReviewSubmissionCreatePartialError
			if errors.As(createErr, &partialErr) && partialErr.Response != nil &&
				partialErr.Response.Data.Type == asc.ResourceTypeReviewSubmissions {
				createdSubmissionID = strings.TrimSpace(partialErr.Response.Data.ID)
				preserveCreatedReviewSubmission(d.IO.ErrOut, createdSubmissionID, emit)
			}
			return result, fmt.Errorf("submit review: create review submission: %w", createErr)
		}
		if reviewSubmission != nil {
			createdSubmissionID = strings.TrimSpace(reviewSubmission.Data.ID)
		}
		if receiptErr := validateReviewSubmissionCreateReceipt(reviewSubmission, appID, platform); receiptErr != nil {
			if createdSubmissionID != "" {
				preserveCreatedReviewSubmission(d.IO.ErrOut, createdSubmissionID, emit)
			}
			return result, fmt.Errorf("submit review: create review submission receipt: %w", receiptErr)
		}
		submissionIDToSubmit = createdSubmissionID
	}

	draftChoice := ReviewSubscriptionDraftChoice{
		ID:      submissionIDToSubmit,
		Created: createdSubmissionID != "",
	}
	runAddedItems := make([]ReviewSubscriptionStagedItem, 0, 1+len(subPlan.Planned))

	if !preparedSubmission.reuseSubmissionHasVersion {
		var addedVersionItemID string
		addCtx, addCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
		submissionIDToSubmit, addedVersionItemID, err = addVersionToSubmissionOrRecover(
			addCtx,
			d.IO.ErrOut,
			client,
			submissionIDToSubmit,
			versionID,
			appID,
			platform,
			emit,
		)
		addCancel()
		if err != nil {
			if hasSubscriptions && draftChoice.Created {
				err = RollbackReviewSubscriptionItems(ctx, d, client, draftChoice, runAddedItems, err, emit)
			} else if createdSubmissionID != "" {
				preserveCreatedReviewSubmission(d.IO.ErrOut, createdSubmissionID, emit)
			}
			return result, fmt.Errorf("submit review: add version to submission: %w", err)
		}
		if addedVersionItemID != "" {
			runAddedItems = append(runAddedItems, ReviewSubscriptionStagedItem{
				ItemType:               string(asc.ResourceTypeAppStoreVersions),
				ResourceID:             versionID,
				ReviewSubmissionItemID: addedVersionItemID,
				Added:                  true,
			})
		}
		if submissionIDToSubmit != draftChoice.ID {
			if createdSubmissionID != "" {
				preserveCreatedReviewSubmission(d.IO.ErrOut, createdSubmissionID, emit)
			}
			draftChoice = ReviewSubscriptionDraftChoice{ID: submissionIDToSubmit, Created: false}
			if len(subPlan.Planned) > 0 {
				refreshCtx, refreshCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
				err := refreshPlannedItemsForRecoveredDraft(refreshCtx, client, &subPlan, submissionIDToSubmit)
				refreshCancel()
				if err != nil {
					return result, fmt.Errorf("submit review: %w", err)
				}
			}
		}
	}

	if len(subPlan.Planned) > 0 {
		stageCtx, stageCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
		stagedResults, err := ApplyReviewSubscriptionItems(stageCtx, d, client, subPlan.Drafts, draftChoice, subPlan.Planned, runAddedItems, emit)
		stageCancel()
		if err != nil {
			return result, fmt.Errorf("submit review: stage subscription items: %w", err)
		}
		for _, item := range stagedResults {
			if item.Added {
				runAddedItems = append(runAddedItems, item)
			}
		}
	}

	checkBeforeSubmit := func() (reviewSubmissionItemSummary, error) {
		for round := 1; ; round++ {
			verifyCtx, verifyCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
			items, err := verifyReviewSubmissionForSubmit(verifyCtx, client, submissionIDToSubmit, appID, platform, versionID)
			verifyCancel()
			if err == nil {
				err = requireStagedItems(items.stagedItems, subPlan.NamedKeys, submissionIDToSubmit)
			}
			if err != nil || !opts.EnsureBuildAttached || round > 2 {
				return items, err
			}
			waited, err := requireAttachedBuild(ctx, d, client, versionID, opts.BuildID, opts.RequestTimeout)
			if err != nil || !waited {
				return items, err
			}
			// The draft may have changed during the wait, so check it again. After
			// the second wait, the build is not checked a third time.
		}
	}
	finalItems, err := checkBeforeSubmit()
	undoDraft := func(err error) error {
		added := hasSubscriptions && (len(runAddedItems) > 0 || draftChoice.Created)
		state, stateErr := asc.ReviewSubmissionStateReadyForReview, error(nil)
		if changed, ok := errors.AsType[*reviewSubmissionStateError](err); ok {
			state = changed.state
		} else if added || SubmitRefusedByState(err) {
			// Read the state even after Ctrl-C: only a draft may be undone.
			stateCtx, stateCancel := submitResolvedVersionPhaseContext(context.WithoutCancel(ctx), opts.RequestTimeout)
			defer stateCancel()
			var current *asc.ReviewSubmissionResponse
			if current, stateErr = client.GetReviewSubmissionStrict(stateCtx, submissionIDToSubmit); stateErr == nil {
				state = current.Data.Attributes.SubmissionState
			}
		}
		switch {
		case stateErr == nil && state != asc.ReviewSubmissionStateReadyForReview:
			return withInspectSubmissionHint(reviewSubmissionConflict(fmt.Errorf(
				"review submission %s is now in state %s; something else changed it while this command was running, so nothing was undone",
				submissionIDToSubmit, state,
			), ""), submissionIDToSubmit)
		case stateErr != nil && added:
			return withInspectSubmissionHint(fmt.Errorf("%w (nothing was undone, because the state of review submission %s could not be read: %s)", err, submissionIDToSubmit, stateErr.Error()), submissionIDToSubmit)
		case added:
			return RollbackReviewSubscriptionItems(ctx, d, client, draftChoice, runAddedItems, err, emit)
		case submissionIDToSubmit == createdSubmissionID:
			preserveCreatedReviewSubmission(d.IO.ErrOut, createdSubmissionID, emit)
		}
		return err
	}
	if err != nil {
		return result, fmt.Errorf("submit review: final submission validation: %w", undoDraft(err))
	}

	unnamedFinal := filterUnnamedStagedItems(finalItems.stagedItems, subPlan.NamedKeys)
	emitUnnamedReviewItems(emit, submissionIDToSubmit, versionID, unnamedFinal, false)

	dispatched := false
	submitOnce := func() (*asc.ReviewSubmissionResponse, error) {
		dispatched = false
		finalCtx, finalCancel := submitResolvedVersionPhaseContext(ctx, opts.RequestTimeout)
		defer finalCancel()
		finalCtx = asc.WithMutationDispatchObserver(finalCtx, func() { dispatched = true })
		return client.SubmitReviewSubmission(finalCtx, submissionIDToSubmit)
	}
	submitResp, err := submitOnce()
	if SubmitRefusedByState(err) {
		err = waitForVersionReadyForReview(ctx, d, client, submissionIDToSubmit, versionID, opts.RequestTimeout, err, emit)
		if err == nil {
			// The draft and the build may have changed during the wait.
			finalItems, err = checkBeforeSubmit()
			if err != nil {
				return result, fmt.Errorf("submit review: final submission validation: %w", undoDraft(err))
			}
			emitUnnamedReviewItems(emit, submissionIDToSubmit, versionID, filterUnnamedStagedItems(finalItems.stagedItems, subPlan.NamedKeys), false)
			submitResp, err = submitOnce()
		}
	}
	if err != nil {
		if !dispatched || !reviewSubmissionRejected(err) {
			if submissionIDToSubmit == createdSubmissionID {
				emit(shared.SanitizeTerminal(fmt.Sprintf("Preserved newly created review submission %s and its items.", submissionIDToSubmit)))
			}
			if dispatched {
				err = unconfirmedReviewSubmitError(err, submissionIDToSubmit)
			}
			return result, fmt.Errorf("submit review: %w", err)
		}
		err = undoDraft(err)
		printSubmissionErrorHints(d.IO.ErrOut, err, submissionErrorHintContext{AppID: appID, Platform: platform, VersionID: versionID})
		return result, fmt.Errorf("submit review: submit for review: %w", err)
	}

	result.SubmissionID = strings.TrimSpace(submitResp.Data.ID)
	result.SubmittedDate = strings.TrimSpace(submitResp.Data.Attributes.SubmittedDate)
	result.ReviewItems = reviewReceiptItems(versionID, finalItems.targetVersionItemID, finalItems.stagedItems, subPlan.NamedKeys)
	return result, nil
}

var ErrReviewSubmitOutcomeUnknown = errors.New("could not confirm whether App Store Connect accepted the review submission")

func unconfirmedReviewSubmitError(err error, submissionID string) error {
	const hint = "Before retrying, check the state and items with asc review submissions-get --id SUBMISSION_ID --include items,appStoreVersionForReview. If the state is unclear, wait and check again."
	text := hint
	if id, ok := shared.ShellQuote(submissionID); ok {
		text = strings.Replace(hint, "SUBMISSION_ID", id, 1)
	}
	return shared.WithRecoveryHints(fmt.Errorf("%w: %w", ErrReviewSubmitOutcomeUnknown, err), text, hint+" Find the ID with asc review submissions-list --app APP_ID --paginate.")
}

func reviewSubmissionRejected(err error) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok {
		return false
	}
	status := apiErr.HTTPStatusCode()
	return status >= http.StatusBadRequest && status < http.StatusInternalServerError && status != http.StatusRequestTimeout
}

func refreshPlannedItemsForRecoveredDraft(
	ctx context.Context,
	client *asc.Client,
	plan *ReviewSubmitSubscriptionPlan,
	recoveredDraftID string,
) error {
	if err := CollectReviewSubscriptionDraftItems(ctx, client, recoveredDraftID, plan.Drafts.Items); err != nil {
		return fmt.Errorf("inspect recovered submission %s: %w", recoveredDraftID, err)
	}
	for _, p := range plan.Planned {
		if existing, ok := plan.Drafts.Items[ReviewItemKey(p.ItemType, p.ResourceID)]; ok && existing.SubmissionID != strings.TrimSpace(recoveredDraftID) {
			return reviewSubmissionConflict(
				fmt.Errorf(
					"%s %s is already on review submission %s; remove it there first with `asc review items remove --id %q --confirm`",
					p.ItemType,
					p.ResourceID,
					existing.SubmissionID,
					existing.ItemID,
				),
				"",
			)
		}
	}
	return nil
}

// requireStagedItems refuses a draft that no longer holds every named item.
func requireStagedItems(staged []asc.ReviewSubmissionReceiptItem, namedKeys map[string]bool, submissionID string) error {
	missing := maps.Clone(namedKeys)
	for _, item := range staged {
		delete(missing, ReviewItemKey(asc.ReviewSubmissionItemType(item.Type), item.ID))
	}
	if len(missing) == 0 {
		return nil
	}
	return changedDuringRunError(fmt.Errorf(
		"review submission %s no longer holds %s; nothing was submitted",
		submissionID, strings.Join(slices.Sorted(maps.Keys(missing)), ", "),
	))
}

const (
	attachedBuildReads        = 3
	attachedBuildReadInterval = 2 * time.Second
)

// requireAttachedBuild refuses a version that no longer carries buildID. It
// reads the build again before it refuses, because a read soon after this run
// attached buildID may still show the version as it was before. waited reports
// whether it had to.
func requireAttachedBuild(ctx context.Context, d *shared.Deps, client *asc.Client, versionID, buildID string, requestTimeout time.Duration) (waited bool, err error) {
	var attachment BuildAttachmentResult
	for read := 1; ; read++ {
		buildCtx, buildCancel := submitResolvedVersionPhaseContext(ctx, requestTimeout)
		attachment, err = ensureBuildAttached(buildCtx, d, client, versionID, buildID, true)
		buildCancel()
		if err != nil {
			return waited, err
		}
		if attachment.AlreadyAttached {
			return waited, nil
		}
		if read == attachedBuildReads {
			break
		}
		select {
		case <-ctx.Done():
			return waited, ctx.Err()
		case <-d.After(attachedBuildReadInterval):
			waited = true
		}
	}
	current := "no build"
	if attachment.CurrentBuildID != "" {
		current = fmt.Sprintf("build %q", attachment.CurrentBuildID)
	}
	return waited, changedDuringRunError(fmt.Errorf(
		"version %s carries %s now, not %q; nothing was submitted",
		versionID, current, attachment.BuildID,
	))
}

func withInspectSubmissionHint(err error, submissionID string) error {
	return shared.WithRecoveryHints(err,
		fmt.Sprintf("Look at it with `asc review submissions-get --id %q --include items,appStoreVersionForReview` before you run this command again.", submissionID),
		"Look at it with asc review submissions-get --id SUBMISSION_ID --include items,appStoreVersionForReview before you run this command again.")
}

func changedDuringRunError(err error) error {
	const hint = "Something else changed it while this command was running. Make sure nothing else edits this version, then run this command again."
	return shared.WithRecoveryHints(reviewSubmissionConflict(err, ""), hint, hint)
}

func filterUnnamedStagedItems(staged []asc.ReviewSubmissionReceiptItem, namedKeys map[string]bool) []asc.ReviewSubmissionReceiptItem {
	if len(staged) == 0 || len(namedKeys) == 0 {
		return staged
	}
	unnamed := make([]asc.ReviewSubmissionReceiptItem, 0, len(staged))
	for _, item := range staged {
		if namedKeys[ReviewItemKey(asc.ReviewSubmissionItemType(item.Type), item.ID)] {
			continue
		}
		unnamed = append(unnamed, item)
	}
	return unnamed
}

func emitDryRunPlannedSubscriptions(emit func(string), reuseSubmissionID string, plan ReviewSubmitSubscriptionPlan) {
	if emit == nil || len(plan.Planned) == 0 {
		return
	}
	target := strings.TrimSpace(reuseSubmissionID)
	for _, p := range plan.Planned {
		if existing, ok := plan.Drafts.Items[ReviewItemKey(p.ItemType, p.ResourceID)]; ok && target != "" && existing.SubmissionID == target {
			emit(shared.SanitizeTerminal(fmt.Sprintf(
				"Would submit existing %s %s on review submission %s (review item %s).",
				p.ItemType, p.ResourceID, target, existing.ItemID,
			)))
			continue
		}
		if target != "" {
			emit(shared.SanitizeTerminal(fmt.Sprintf(
				"Would stage and submit %s %s on review submission %s.",
				p.ItemType, p.ResourceID, target,
			)))
			continue
		}
		emit(shared.SanitizeTerminal(fmt.Sprintf(
			"Would stage and submit %s %s on a new review submission.",
			p.ItemType, p.ResourceID,
		)))
	}
}

func reviewReceiptItemsForDryRun(
	versionID, versionItemID, reuseSubmissionID string,
	plan ReviewSubmitSubscriptionPlan,
	unnamedStaged []asc.ReviewSubmissionReceiptItem,
) []asc.ReviewSubmissionReceiptItem {
	items := make([]asc.ReviewSubmissionReceiptItem, 0, 1+len(plan.Planned)+len(unnamedStaged))
	items = append(items, asc.ReviewSubmissionReceiptItem{
		Type:                   string(asc.ResourceTypeAppStoreVersions),
		ID:                     strings.TrimSpace(versionID),
		ReviewSubmissionItemID: strings.TrimSpace(versionItemID),
		Named:                  true,
	})
	trimmedReuse := strings.TrimSpace(reuseSubmissionID)
	for _, p := range plan.Planned {
		itemID := ""
		if existing, ok := plan.Drafts.Items[ReviewItemKey(p.ItemType, p.ResourceID)]; ok && trimmedReuse != "" && existing.SubmissionID == trimmedReuse {
			itemID = existing.ItemID
		}
		items = append(items, asc.ReviewSubmissionReceiptItem{
			Type:                   string(p.ItemType),
			ID:                     strings.TrimSpace(p.ResourceID),
			ReviewSubmissionItemID: itemID,
			Named:                  true,
		})
	}
	for _, item := range unnamedStaged {
		item.Named = false
		items = append(items, item)
	}
	return items
}

// reviewReceiptItems lists what a submission sends to App Review: the version
// the command line named, then any staged subscription items (with Named true
// when requested on the command line and false otherwise).
func reviewReceiptItems(versionID, versionItemID string, staged []asc.ReviewSubmissionReceiptItem, namedKeys map[string]bool) []asc.ReviewSubmissionReceiptItem {
	items := make([]asc.ReviewSubmissionReceiptItem, 0, 1+len(staged))
	items = append(items, asc.ReviewSubmissionReceiptItem{
		Type:                   string(asc.ResourceTypeAppStoreVersions),
		ID:                     strings.TrimSpace(versionID),
		ReviewSubmissionItemID: strings.TrimSpace(versionItemID),
		Named:                  true,
	})
	for _, item := range staged {
		item.Named = namedKeys[ReviewItemKey(asc.ReviewSubmissionItemType(item.Type), item.ID)]
		items = append(items, item)
	}
	return items
}

// emitUnnamedReviewItems names each item a reused draft submits with the
// version although the command line did not name it, and how to remove it
// before submitting. It reports only; the submit goes ahead. The IDs come from
// App Store Connect, so terminal control characters are stripped.
func emitUnnamedReviewItems(emit func(string), submissionID, versionID string, staged []asc.ReviewSubmissionReceiptItem, dryRun bool) {
	if len(staged) == 0 {
		return
	}
	emit = func(next func(string)) func(string) {
		return func(message string) { next(shared.SanitizeTerminal(message)) }
	}(emit)
	them := "them"
	if len(staged) == 1 {
		them = "it"
	}
	sends := "sends " + them
	if dryRun {
		sends = "would send " + them
	}
	emit(fmt.Sprintf(
		"Review submission %s holds %d item%s this command did not name; submitting it %s to App Review with version %s.",
		submissionID, len(staged), pluralS(len(staged)), sends, versionID,
	))
	for _, item := range staged {
		emit(fmt.Sprintf(
			"Not named: %s. To leave it out, remove it before submitting: asc review items remove --id %q --confirm",
			DescribeReviewItems([]asc.ReviewSubmissionReceiptItem{item}),
			item.ReviewSubmissionItemID,
		))
	}
}

func submitResolvedVersionPhaseContext(ctx context.Context, requestTimeout time.Duration) (context.Context, context.CancelFunc) {
	if requestTimeout <= 0 {
		if ctx == nil {
			return context.Background(), func() {}
		}
		return ctx, func() {}
	}

	return shared.ContextWithTimeoutDuration(shared.ContextWithoutTimeout(ctx), requestTimeout)
}

type openReviewSubmission struct {
	id    string
	state asc.ReviewSubmissionState
}

// openReviewSubmissionStates are the states of a submitted review submission
// that still holds its version: waiting for or in review, or returned by App
// Review with unresolved issues, where the version stays until the developer
// resolves the rejected items and resubmits it, or cancels it.
var openReviewSubmissionStates = []string{
	string(asc.ReviewSubmissionStateUnresolvedIssues),
	string(asc.ReviewSubmissionStateWaitingForReview),
	string(asc.ReviewSubmissionStateInReview),
}

// findOpenSubmissionForVersion returns the submitted review submission that
// still holds versionID, if any.
//
// appStoreVersionForReview alone is not enough: App Store Connect keeps that
// link after the version's item is removed from the submission. A linked
// submission counts only when one of its items is the version and is not
// REMOVED.
func findOpenSubmissionForVersion(ctx context.Context, client *asc.Client, appID, platform, versionID string) (openReviewSubmission, error) {
	submissions, err := shared.FetchAllReviewSubmissions(
		ctx,
		client,
		appID,
		asc.WithReviewSubmissionsStates(openReviewSubmissionStates),
		asc.WithReviewSubmissionsPlatforms([]string{platform}),
		asc.WithReviewSubmissionsInclude([]string{"appStoreVersionForReview"}),
		asc.Limit[asc.ReviewSubmissionsOption](200),
	)
	if err != nil {
		return openReviewSubmission{}, err
	}
	targetVersionID := strings.TrimSpace(versionID)
	for _, submission := range submissions {
		if !slices.Contains(openReviewSubmissionStates, string(submission.Attributes.SubmissionState)) {
			continue
		}
		if submission.Relationships == nil || submission.Relationships.AppStoreVersionForReview == nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(submission.Relationships.AppStoreVersionForReview.Data.ID), targetVersionID) {
			continue
		}
		submissionID := strings.TrimSpace(submission.ID)
		holdsVersion, err := ReviewSubmissionHoldsActiveVersion(ctx, client, submissionID, targetVersionID)
		if err != nil {
			return openReviewSubmission{}, fmt.Errorf("list items of review submission %s: %w", submissionID, err)
		}
		if holdsVersion {
			return openReviewSubmission{id: submissionID, state: submission.Attributes.SubmissionState}, nil
		}
	}
	return openReviewSubmission{}, nil
}

// RequireVersionNotApproved refuses a version App Review already approved
// before a review submission is created for it: App Store Connect rejects its
// item, and the new submission would stay behind as an empty draft. ACCEPTED is
// not such a state: another item of its submission was rejected, and the
// submission still needs an answer.
func RequireVersionNotApproved(appID, versionID, versionString, platform, state string) error {
	state = strings.ToUpper(strings.TrimSpace(state))
	var hint string
	var recovery shared.JSONHint
	switch state {
	case "READY_FOR_DISTRIBUTION", "READY_FOR_SALE", "REPLACED_WITH_NEW_VERSION", "REMOVED_FROM_SALE", "DEVELOPER_REMOVED_FROM_SALE":
		hint = fmt.Sprintf("To ship another build, create the next version with `asc versions create --app %q --version NEXT_VERSION --platform %s` and submit that one.", appID, platform)
		recovery = "This version was already released. To ship another build, create the next version with asc versions create --app APP_ID --version NEXT_VERSION --platform PLATFORM and submit that one."
	case "PENDING_DEVELOPER_RELEASE":
		hint = fmt.Sprintf("App Review approved this version with the build it carries. See that build with `asc versions view --version-id %q --include-build`. To release it, run `asc versions release --version-id %q --confirm`. "+shared.CancelApprovedReleaseAdvice, versionID, versionID)
		recovery = "App Review approved this version with the build it carries. See that build with asc versions view --version-id VERSION_ID --include-build. To release it, run asc versions release --version-id VERSION_ID --confirm. " + shared.CancelApprovedReleaseAdvice
	case "PENDING_CONTRACT":
		hint = "App Review approved this version, and it waits for an App Store Connect agreement. List the agreements to accept with `asc web business agreements list`."
		recovery = "App Review approved this version, and it waits for an App Store Connect agreement. List the agreements to accept with asc web business agreements list."
	case "PENDING_APPLE_RELEASE", "PROCESSING_FOR_DISTRIBUTION", "PROCESSING_FOR_APP_STORE", "PREORDER_READY_FOR_SALE":
		hint = fmt.Sprintf("App Review approved this version and its release is in progress. Check it with `asc versions view --version-id %q`.", versionID)
		recovery = "App Review approved this version and its release is in progress. Check it with asc versions view --version-id VERSION_ID."
	default:
		return nil
	}
	return shared.WithRecoveryHints(shared.WithDiagnostic(
		shared.NewErrorWithCause(fmt.Errorf("version %s (%s) is %s, so it cannot be submitted for review; no review submission was created", versionString, versionID, state), asc.ErrConflict),
		shared.DiagnosticStateNotReady,
		"",
	), hint, recovery)
}

// submittedWithOtherBuild marks a submit refused because the version is
// already submitted with another build. holder is the review submission that
// holds the version when the submit read it from the open review submissions.
type submittedWithOtherBuild struct {
	err    error
	holder VersionHolder
}

func (e *submittedWithOtherBuild) Error() string        { return e.err.Error() }
func (e *submittedWithOtherBuild) Unwrap() error        { return e.err }
func (e *submittedWithOtherBuild) Is(target error) bool { return target == asc.ErrConflict }

// versionHeldByOtherSubmission reports whether err refuses a submit because
// the version is already submitted with another build, or still in another
// submission in progress.
func versionHeldByOtherSubmission(err error) bool {
	if _, ok := errors.AsType[*submittedWithOtherBuild](err); ok {
		return true
	}
	return strings.TrimSpace(collectSubmissionErrorSignals(err).activeSubmissionID) != ""
}

// VersionHolder is the review submission that holds a version.
type VersionHolder struct {
	ID    string
	State asc.ReviewSubmissionState
}

// Replaceable reports whether the holder is WAITING_FOR_REVIEW or IN_REVIEW,
// the only states a replace may cancel.
func (h VersionHolder) Replaceable() bool {
	return h.State == asc.ReviewSubmissionStateWaitingForReview || h.State == asc.ReviewSubmissionStateInReview
}

// SubmissionHoldingVersion returns the review submission that holds versionID
// when err reports that the version is held by another submission, and the
// zero VersionHolder otherwise. A legacy appStoreVersionSubmission ID is not a
// review submission ID, so for a version submitted on the legacy path the
// holder is read from the app's open review submissions. The submit flow reads
// those before it adds the version: a refusal from that read carries the
// holder. A still-in-progress conflict can come from a submission submitted
// after that read, so the submission it names is read for its state.
func SubmissionHoldingVersion(ctx context.Context, client *asc.Client, err error, appID, platform, versionID string) (VersionHolder, error) {
	if !versionHeldByOtherSubmission(err) {
		return VersionHolder{}, nil
	}
	held, ok := errors.AsType[*submittedWithOtherBuild](err)
	if !ok {
		id := strings.TrimSpace(collectSubmissionErrorSignals(err).activeSubmissionID)
		resp, readErr := client.GetReviewSubmissionStrict(ctx, id)
		if readErr != nil {
			return VersionHolder{}, fmt.Errorf("read review submission %s: %w", id, readErr)
		}
		return VersionHolder{ID: id, State: resp.Data.Attributes.SubmissionState}, nil
	}
	if held.holder.ID != "" {
		return held.holder, nil
	}
	open, lookupErr := findOpenSubmissionForVersion(ctx, client, appID, platform, versionID)
	if lookupErr != nil {
		return VersionHolder{}, lookupErr
	}
	return VersionHolder{ID: open.id, State: open.state}, nil
}

// submittedWithOtherBuildError stops a submit whose version is already waiting
// for or in review with another build. App Store Connect does not change the
// build of a submitted version, so that submission has to be canceled first.
func submittedWithOtherBuildError(submission openReviewSubmission, appID, versionID, currentBuildID, buildID string) error {
	return withReplaceInReviewHint(shared.WithDiagnostic(
		&submittedWithOtherBuild{err: fmt.Errorf(
			"submit review: version %s is already in review submission %s (%s) with build %q, not %q; no new submission was created",
			strings.TrimSpace(versionID),
			submission.id,
			submission.state,
			currentBuildID,
			buildID,
		), holder: VersionHolder{ID: submission.id, State: submission.state}},
		shared.DiagnosticResourceConflict,
		"",
	), submission.id, appID, strings.TrimSpace(versionID), buildID)
}

// ExplainReplaceableSubmission names the command that replaces the build in
// review when err refuses a submit because a review submission waiting for or
// in review holds versionID. Any other err is returned unchanged.
func ExplainReplaceableSubmission(ctx context.Context, client *asc.Client, err error, appID, platform, versionID, buildID string) error {
	holder, lookupErr := SubmissionHoldingVersion(ctx, client, err, appID, platform, versionID)
	if lookupErr != nil || !holder.Replaceable() {
		return err
	}
	return withReplaceInReviewHint(err, holder.ID, appID, versionID, buildID)
}

func withReplaceInReviewHint(err error, submissionID, appID, versionID, buildID string) error {
	return shared.WithRecoveryHints(err, fmt.Sprintf(
		"To submit build %q instead, first list what is in review with `asc review items list --submission %q`. If that is only this version, run `asc review submit --app %q --version-id %q --build-id %q --wait --replace-in-review --confirm`. It takes the build now in review out of review by canceling that submission, waits for the cancel, then submits build %q.",
		buildID, submissionID, appID, versionID, buildID, buildID,
	), "To submit the requested build instead, first list what is in review with asc review items list --submission SUBMISSION_ID. If that is only this version, run asc review submit --app APP_ID --version-id VERSION_ID --build-id BUILD_ID --wait --replace-in-review --confirm. It takes the build now in review out of review by canceling that submission, waits for the cancel, then submits the requested build. Find the submission with asc review submissions-list --app APP_ID --platform PLATFORM --state WAITING_FOR_REVIEW,IN_REVIEW --include appStoreVersionForReview --paginate.")
}

// ReviewSubmissionHoldsActiveVersion reports whether submissionID has an item
// for versionID that is not REMOVED.
func ReviewSubmissionHoldsActiveVersion(ctx context.Context, client *asc.Client, submissionID, versionID string) (bool, error) {
	holdsVersion, _, err := scanActiveReviewSubmissionItems(ctx, client, submissionID, versionID)
	return holdsVersion, err
}

// OtherActiveReviewItems counts the items of submissionID that are not
// REMOVED and are not versionID: in-app purchases, events, and anything else
// that canceling the submission would withdraw from App Review too.
func OtherActiveReviewItems(ctx context.Context, client *asc.Client, submissionID, versionID string) (int, error) {
	_, others, err := scanActiveReviewSubmissionItems(ctx, client, submissionID, versionID)
	return others, err
}

func scanActiveReviewSubmissionItems(ctx context.Context, client *asc.Client, submissionID, versionID string) (bool, int, error) {
	resp, err := client.GetReviewSubmissionItemsStrict(
		ctx,
		submissionID,
		asc.WithReviewSubmissionItemsInclude([]string{"appStoreVersion"}),
		asc.Limit[asc.ReviewSubmissionItemsOption](200),
	)
	if err != nil {
		return false, 0, err
	}
	if resp == nil || resp.Data == nil {
		return false, 0, fmt.Errorf("review submission items response data is %w", inputerror.ErrRequired)
	}

	holdsVersion := false
	others := 0
	consume := func(pageResponse asc.PaginatedResponse) error {
		page, ok := pageResponse.(*asc.ReviewSubmissionItemsResponse)
		if !ok || page == nil {
			return fmt.Errorf("unexpected review submission items response type %T", pageResponse)
		}
		for _, item := range page.Data {
			if strings.EqualFold(strings.TrimSpace(item.Attributes.State), "REMOVED") {
				continue
			}
			if reviewSubmissionItemVersionID(item) == versionID {
				holdsVersion = true
			} else {
				others++
			}
		}
		return nil
	}
	fetchNext := func(fetchCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetReviewSubmissionItemsStrict(fetchCtx, submissionID, asc.NextURL[asc.ReviewSubmissionItemsOption](strings.TrimSpace(nextURL)))
	}
	if err := asc.PaginateEachWithMaxPages(ctx, resp, fetchNext, consume, reviewSubmissionItemsMaxPages); err != nil {
		return false, 0, err
	}
	return holdsVersion, others, nil
}

// unresolvedSubmissionError stops a submit before it creates a review
// submission that cannot take the version, and names the way forward: resolve
// the REJECTED items and resubmit the same submission. It does not suggest
// canceling: App Store Connect refuses to cancel an UNRESOLVED_ISSUES
// submission, and the rejected version stays editable without it.
// The check runs before the requested build is attached, so when buildID is
// set the hint attaches it first; otherwise the resubmit would send the build
// App Review rejected.
func unresolvedSubmissionError(submissionID, versionID, buildID string) error {
	attachStep := ""
	var jsonAttachStep shared.JSONHint
	if buildID != "" {
		jsonAttachStep = "Attach the requested build with asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID before resubmitting. "
		attachStep = fmt.Sprintf(
			"attach build %q with `asc versions attach-build --version-id %q --build-id %q` (it was not attached), ",
			buildID,
			strings.TrimSpace(versionID),
			buildID,
		)
	}
	return shared.WithRecoveryHints(shared.WithDiagnostic(
		shared.NewErrorWithCause(fmt.Errorf(
			"submit review: version %s is still in review submission %s, which App Review returned with unresolved issues; no new submission was created",
			strings.TrimSpace(versionID),
			submissionID,
		), asc.ErrConflict),
		shared.DiagnosticResourceConflict,
		"",
	), fmt.Sprintf(
		"To resubmit it, edit the version if the fix needs it, %slist its items with `asc review items list --submission %q`, mark each REJECTED item resolved with `asc review items update --id \"ITEM_ID\" --resolved true`, then run `asc review submissions-submit --id %q --confirm`.",
		attachStep,
		submissionID,
		submissionID,
	), "Find the existing submission with asc review submissions-list --app APP_ID --platform PLATFORM --state UNRESOLVED_ISSUES --include appStoreVersionForReview --paginate. Match the intended version and inspect its items with asc review items list --submission SUBMISSION_ID. After addressing the issues, mark each listed REJECTED item with `asc review items update --id ITEM_ID --resolved true`. "+jsonAttachStep+"Then resubmit with asc review submissions-submit --id SUBMISSION_ID --confirm.")
}
