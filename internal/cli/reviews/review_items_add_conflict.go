package reviews

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	submitcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/submit"
)

// withReviewItemsAddConflictHint replaces the generic conflict hint of
// review items add with what the 409 means. A submission that is no longer a
// draft cannot take items, so the hint names its state and the draft to use.
// An item Apple calls not reviewable needs its associated errors fixed first,
// so the hint names the read that lists them. The submission read is best
// effort; when it fails, or the 409 is neither case, addErr is returned
// unchanged.
func withReviewItemsAddConflictHint(
	ctx context.Context,
	client *asc.Client,
	submissionID string,
	itemType asc.ReviewSubmissionItemType,
	itemID string,
	addErr error,
) error {
	apiErr, ok := errors.AsType[*asc.APIError](addErr)
	if !ok || apiErr.StatusCode != http.StatusConflict {
		return addErr
	}
	if strings.Contains(strings.ToLower(apiErr.Title+" "+apiErr.Detail), reviewSubmissionClosedText) {
		return withReviewSubmissionClosedHint(ctx, client, submissionID, itemType, itemID, addErr)
	}
	if apiErr.Code == submitcli.NotReviewableCode {
		hint, recovery := submitcli.NotReviewableHints(apiErr, itemType, itemID, "add it again")
		return shared.WithRecoveryHints(addErr, hint, recovery)
	}
	return addErr
}

func withReviewSubmissionClosedHint(
	ctx context.Context,
	client *asc.Client,
	submissionID string,
	itemType asc.ReviewSubmissionItemType,
	itemID string,
	addErr error,
) error {
	submission, err := client.GetReviewSubmission(ctx, submissionID, asc.WithReviewSubmissionInclude([]string{"app"}))
	if err != nil {
		return addErr
	}
	state := strings.TrimSpace(string(submission.Data.Attributes.SubmissionState))
	if state == "" || state == string(asc.ReviewSubmissionStateReadyForReview) {
		return addErr
	}
	platform := strings.TrimSpace(string(submission.Data.Attributes.Platform))
	appID := ""
	if rel := submission.Data.Relationships; rel != nil && rel.App != nil {
		appID = strings.TrimSpace(rel.App.Data.ID)
	}
	hint := fmt.Sprintf("Submission %s is %s, and App Store Connect adds items only to a draft submission (READY_FOR_REVIEW).", submissionID, state)
	var recovery shared.JSONHint = "List drafts for the intended app and platform with asc review submissions-list --app APP_ID --platform PLATFORM --state READY_FOR_REVIEW."
	if draft := firstDraftReviewSubmission(ctx, client, appID, platform, submissionID); draft != "" {
		hint += fmt.Sprintf(" Submission %s is a draft for %s: add the item there with `asc review items add --submission %s --item-type %s --item-id %s`.", draft, platform, draft, itemType, itemID)
		recovery += " Verify the intended draft before adding the item with asc review items add --submission DRAFT_ID --item-type ITEM_TYPE --item-id ITEM_ID."
	} else {
		hint += fmt.Sprintf(" Create a draft with `asc review submissions-create --app %s --platform %s`, then add the item to it.", valueOrPlaceholder(appID, "APP_ID"), valueOrPlaceholder(platform, "PLATFORM"))
		recovery += " If there is no suitable draft, create one with asc review submissions-create --app APP_ID --platform PLATFORM before adding the item."
	}
	return shared.WithRecoveryHints(addErr, hint, recovery)
}

// reviewSubmissionClosedText is in Apple's 409 when the submission is no
// longer a draft: "reviewSubmission state does not allow adding more items."
const reviewSubmissionClosedText = "reviewsubmission state does not allow adding"

// withComplianceRequirementHint names the compliance reads when a 409 on
// resolving an item or submitting a submission is blocked by an unanswered
// compliance requirement; any other error, or one that already carries a
// hint, is returned unchanged.
func withComplianceRequirementHint(err error) error {
	if _, hinted := errors.AsType[*shared.HintedError](err); hinted {
		return err
	}
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusConflict || !submitcli.AssociatedErrorsMention(apiErr, submitcli.ComplianceRequirementText) {
		return err
	}
	return shared.WithRecoveryHints(err, submitcli.ComplianceRequirementHint, submitcli.ComplianceRequirementHint)
}

// firstDraftReviewSubmission returns another READY_FOR_REVIEW submission of
// the app on the same platform, or "" when there is none or the read fails.
func firstDraftReviewSubmission(ctx context.Context, client *asc.Client, appID, platform, exclude string) string {
	if appID == "" {
		return ""
	}
	opts := []asc.ReviewSubmissionsOption{asc.WithReviewSubmissionsStates([]string{string(asc.ReviewSubmissionStateReadyForReview)})}
	if platform != "" {
		opts = append(opts, asc.WithReviewSubmissionsPlatforms([]string{platform}))
	}
	drafts, err := client.GetReviewSubmissions(ctx, appID, opts...)
	if err != nil {
		return ""
	}
	for _, draft := range drafts.Data {
		if id := strings.TrimSpace(draft.ID); id != "" && id != exclude {
			return id
		}
	}
	return ""
}

func valueOrPlaceholder(value, placeholder string) string {
	if value == "" {
		return placeholder
	}
	return value
}
