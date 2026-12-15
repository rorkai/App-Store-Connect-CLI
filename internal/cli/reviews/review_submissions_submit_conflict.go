package reviews

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// reviewSubmissionNeedsVersionText is in Apple's 409 on submit when the app
// has never had a version approved on the platform and the submission holds
// no App Store version: in-app purchases, subscriptions and other items of a
// first release must be submitted together with the version.
const reviewSubmissionNeedsVersionText = "must have an approved appStoreVersions"

// reviewSubmissionEditableVersionStates are the appVersionState values of a
// version that can still be added to a submission.
var reviewSubmissionEditableVersionStates = []string{
	"PREPARE_FOR_SUBMISSION",
	"DEVELOPER_REJECTED",
	"REJECTED",
	"METADATA_REJECTED",
	"INVALID_BINARY",
}

// submittedReviewSubmissionStates are the states of a submission whose submit
// already took effect and that App Review has not finished with.
var submittedReviewSubmissionStates = []asc.ReviewSubmissionState{
	asc.ReviewSubmissionStateWaitingForReview,
	asc.ReviewSubmissionStateInReview,
}

// readSubmissionAfterSubmitConflict reads the submission back, with its app,
// after a 409 on submit. It returns nil for any other error or a failed read.
func readSubmissionAfterSubmitConflict(ctx context.Context, client *asc.Client, submissionID string, submitErr error) *asc.ReviewSubmissionResponse {
	if !errors.Is(submitErr, asc.ErrConflict) {
		return nil
	}
	submission, err := client.GetReviewSubmission(ctx, submissionID, asc.WithReviewSubmissionInclude([]string{"app"}))
	if err != nil {
		return nil
	}
	return submission
}

// withSubmissionNeedsVersionHint names the version to add to the submission
// when Apple refuses to submit it without one. Reads are best effort; when one
// fails, or the 409 is another one, submitErr is returned unchanged.
func withSubmissionNeedsVersionHint(ctx context.Context, client *asc.Client, submission *asc.ReviewSubmissionResponse, submissionID string, submitErr error) error {
	apiErr, ok := errors.AsType[*asc.APIError](submitErr)
	if !ok || apiErr.StatusCode != http.StatusConflict {
		return submitErr
	}
	if !strings.Contains(apiErr.Detail, reviewSubmissionNeedsVersionText) {
		if hinted := withComplianceRequirementHint(submitErr); hinted != nil {
			if _, ok := errors.AsType[*shared.HintedError](hinted); ok {
				return hinted
			}
		}
		return withSubmissionStateConflictHint(submission, submissionID, submitErr)
	}
	if submission == nil || submission.Data.Relationships == nil || submission.Data.Relationships.App == nil {
		return submitErr
	}
	appID := strings.TrimSpace(submission.Data.Relationships.App.Data.ID)
	platform := strings.TrimSpace(string(submission.Data.Attributes.Platform))
	if appID == "" || platform == "" {
		return submitErr
	}
	versions, err := client.GetAppStoreVersions(ctx, appID, asc.WithAppStoreVersionsPlatforms([]string{platform}), asc.Limit[asc.AppStoreVersionsOption](200))
	if err != nil {
		return submitErr
	}

	hint := fmt.Sprintf("App %s has no approved %s version yet, so App Store Connect reviews this submission only together with an App Store version.", appID, platform)
	editable := slices.IndexFunc(versions.Data, func(version asc.Resource[asc.AppStoreVersionAttributes]) bool {
		return slices.Contains(reviewSubmissionEditableVersionStates, submissionVersionState(version.Attributes))
	})
	recovery := "The first submission for this platform needs an app version. Find the editable version with asc versions list --app APP_ID --platform PLATFORM."
	if editable >= 0 {
		version := versions.Data[editable]
		hint += fmt.Sprintf(" Add version %s (%s) with `asc review items add --submission %s --item-type appStoreVersions --item-id %s`, then submit again.",
			version.Attributes.VersionString, submissionVersionState(version.Attributes), submissionID, version.ID)
	} else {
		hint += fmt.Sprintf(" Create one with `asc versions create --app %s --version VERSION --platform %s`, add it with `asc review items add --submission %s --item-type appStoreVersions --item-id VERSION_ID`, then submit again.",
			appID, platform, submissionID)
		recovery += " If none exists, create the intended version with asc versions create --app APP_ID --version VERSION --platform PLATFORM."
	}
	recovery += " After verifying the draft and version, add it with asc review items add --submission SUBMISSION_ID --item-type appStoreVersions --item-id VERSION_ID before submitting again."
	return shared.WithJSONRecoveryHint(&shared.HintedError{Err: submitErr, Hint: hint}, recovery)
}

func withSubmissionStateConflictHint(submission *asc.ReviewSubmissionResponse, submissionID string, submitErr error) error {
	if submission == nil {
		return submitErr
	}
	state := strings.TrimSpace(string(submission.Data.Attributes.SubmissionState))
	if state == "" || state == string(asc.ReviewSubmissionStateReadyForReview) {
		return submitErr
	}
	appID := ""
	if rel := submission.Data.Relationships; rel != nil && rel.App != nil {
		appID = strings.TrimSpace(rel.App.Data.ID)
	}
	platform := strings.TrimSpace(string(submission.Data.Attributes.Platform))
	switch asc.ReviewSubmissionState(state) {
	case asc.ReviewSubmissionStateUnresolvedIssues:
		hint := fmt.Sprintf("Submission %s has UNRESOLVED_ISSUES. List its items with `asc review items list --submission %s`, mark each REJECTED item resolved with `asc review items update --id ITEM_ID --resolved true` after fixing the issue, then resubmit with `asc review submissions-submit --id %s --confirm`.",
			submissionID, submissionID, submissionID)
		recovery := "Submission has UNRESOLVED_ISSUES. List items with asc review items list --submission SUBMISSION_ID, mark rejected items resolved with asc review items update --id ITEM_ID --resolved true, then resubmit with asc review submissions-submit --id SUBMISSION_ID --confirm."
		return shared.WithJSONRecoveryHint(&shared.HintedError{Err: submitErr, Hint: hint}, recovery)
	case asc.ReviewSubmissionStateComplete, asc.ReviewSubmissionStateCompleting, asc.ReviewSubmissionStateCanceling:
		hint := fmt.Sprintf("Submission %s is %s and cannot be submitted again. Create a new draft with `asc review submissions-create --app %s --platform %s`, add your items, and submit the new draft.",
			submissionID, state, valueOrPlaceholder(appID, "APP_ID"), valueOrPlaceholder(platform, "PLATFORM"))
		recovery := "This review submission is closed and cannot be submitted again. Create a new draft with asc review submissions-create --app APP_ID --platform PLATFORM, add items, and submit it."
		return shared.WithJSONRecoveryHint(&shared.HintedError{Err: submitErr, Hint: hint}, recovery)
	default:
		return submitErr
	}
}

// submissionVersionState prefers appVersionState, which replaces the
// deprecated appStoreState that some versions still report alone.
func submissionVersionState(attrs asc.AppStoreVersionAttributes) string {
	if state := strings.TrimSpace(attrs.AppVersionState); state != "" {
		return state
	}
	return strings.TrimSpace(attrs.AppStoreState)
}
