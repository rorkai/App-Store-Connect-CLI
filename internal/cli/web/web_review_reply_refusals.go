package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// Codes Apple returns with a 409 from the Resolution Center write endpoints.
const (
	// resolutionCenterDraftExistsCode answers POST /resolutionCenterDraftMessages
	// when the thread already holds its one unsent draft.
	resolutionCenterDraftExistsCode = "STATE_ERROR.ALREADY_EXISTS"
	// resolutionCenterStateErrorCode answers POST /resolutionCenterMessages when
	// the thread does not take a developer message in its current state.
	resolutionCenterStateErrorCode = "STATE_ERROR"
	// resolutionCenterRelationshipCode answers POST /resolutionCenterDraftMessages
	// for a thread it does not take a draft on.
	resolutionCenterRelationshipCode = "ENTITY_ERROR.RELATIONSHIP.INVALID"
)

// webReviewDefiniteRefusal returns Apple's API error when err is a 4xx other
// than 408: Apple answered and did not apply the write.
func webReviewDefiniteRefusal(err error) (*webcore.APIError, bool) {
	apiErr, ok := errors.AsType[*webcore.APIError](err)
	if !ok || apiErr.Status < 400 || apiErr.Status >= 500 || apiErr.Status == http.StatusRequestTimeout {
		return nil, false
	}
	return apiErr, true
}

const (
	inspectReviewDraft         = "Inspect the thread and its draft with asc web review threads --app APP_ID --drafts."
	keepReviewDraft            = "Keep the draft. Do not retry automatically. Check the submission with asc review status --app APP_ID. " + inspectReviewDraft
	discardVerifiedReviewDraft = " If you have explicit approval to discard that exact draft, delete it with "
	optionalDraftDelete        = discardVerifiedReviewDraft + "`asc web review drafts delete --app APP_ID --thread-id THREAD_ID --draft-id DRAFT_ID --confirm`."
)

func reviewDraftRecovery(threadID, draftID string) string {
	return keepReviewDraft + discardVerifiedReviewDraft + fmt.Sprintf("`asc web review drafts delete --app APP_ID --thread-id %q --draft-id %q --confirm`.", threadID, draftID)
}

// webReviewReplyDraftCreateError explains a refused draft create. When the
// thread already has a draft it reads that draft, best effort, so the caller
// learns which draft blocks the reply and how to remove it.
func webReviewReplyDraftCreateError(ctx context.Context, client *webcore.Client, threadID string, appThreads []webcore.ResolutionCenterThread, err error) error {
	apiErr, ok := webReviewDefiniteRefusal(err)
	if !ok || apiErr.Status != http.StatusConflict || !slices.Contains(apiErr.AllCodes(), resolutionCenterDraftExistsCode) {
		refusal := webReviewMutationError(err, "web review reply")
		if ok && apiErr.Status == http.StatusConflict && slices.Contains(apiErr.AllCodes(), resolutionCenterRelationshipCode) {
			return shared.WithRecoveryHints(refusal, replyThreadHint(threadID, appThreads), replyThreadJSONHint)
		}
		return refusal
	}
	const limit = "App Store Connect keeps one unsent draft per thread. "
	existing, readErr := client.GetResolutionCenterDraftMessage(ctx, threadID, false)
	if readErr != nil || existing == nil || strings.TrimSpace(existing.ID) == "" {
		return shared.WithRecoveryHints(fmt.Errorf("web review reply failed: thread %q already has an unsent draft; nothing was sent: %w", threadID, err), limit+keepReviewDraft, limit+keepReviewDraft)
	}
	draftID := strings.TrimSpace(existing.ID)
	created := ""
	if date := strings.TrimSpace(existing.CreatedDate); date != "" {
		created = " (created " + date + ")"
	}
	return shared.WithRecoveryHints(fmt.Errorf("web review reply failed: thread %q already has unsent draft %q%s; nothing was sent: %w", threadID, draftID, created, err), limit+reviewDraftRecovery(threadID, draftID), limit+keepReviewDraft+optionalDraftDelete)
}

const replyThreadJSONHint = "This thread may not take replies. Read canDeveloperAddNote of the app's threads with `asc web review threads --app APP_ID --output json` and pick the conversation you mean to answer among those where it is true."

// replyThreadHint names the app's other threads that take replies when the
// refused one says that it takes none.
func replyThreadHint(threadID string, appThreads []webcore.ResolutionCenterThread) string {
	refused := false
	var open []string
	for _, thread := range appThreads {
		switch {
		case thread.ID == threadID:
			refused = !thread.CanDeveloperAddNote
		case thread.CanDeveloperAddNote:
			open = append(open, strings.TrimSpace(fmt.Sprintf("%s (%s)", thread.ID, strings.TrimSpace(thread.ThreadType+" "+thread.CreatedDate))))
		}
	}
	if !refused || len(open) == 0 {
		return replyThreadJSONHint
	}
	return shared.SanitizeTerminal("This thread may not take replies: `asc web review threads` shows canDeveloperAddNote false for it. It is true for " + strings.Join(open, ", ") + "; check that it is the conversation you mean to answer before you reply there.")
}

const (
	inspectReviewMessages            = "Read the thread's messages with `asc web review show --app APP_ID --thread-id THREAD_ID --output json`."
	uncertainReviewReplyJSONRecovery = "The send outcome is unknown. The reply may already have been sent. " + inspectReviewMessages + " " +
		inspectReviewDraft + " Check both before retrying. Do not send it again unless you verify the reply was never sent."
	acceptedReviewReplyJSONRecovery = "Apple accepted the reply, but the CLI could not verify it. " + inspectReviewMessages + " Do not send it again."
)

// webReviewReplySendError explains a failed send of a created draft. Only a
// definite refusal says the reply was not sent; anything else keeps the
// unknown-outcome warning because Apple may have posted the message.
func webReviewReplySendError(threadID, draftID string, err error) error {
	if errors.Is(err, webcore.ErrRequestNotSent) {
		return shared.WithRecoveryHints(fmt.Errorf("web review reply failed: draft %s was created but the reply was not sent: %w", draftID, err), reviewDraftRecovery(threadID, draftID), "The reply was not sent. "+keepReviewDraft+optionalDraftDelete)
	}
	apiErr, ok := webReviewDefiniteRefusal(err)
	if !ok {
		return shared.WithJSONRecoveryHint(
			fmt.Errorf("web review reply failed: draft %s was created but send outcome is unknown; do not retry automatically: %w", draftID, err),
			uncertainReviewReplyJSONRecovery,
		)
	}
	refusal := fmt.Errorf("web review reply failed: Apple refused to send draft %s, so the reply was not sent and the draft stays unsent on thread %q: %w", draftID, threadID, err)
	if apiErr.Status == http.StatusConflict && slices.Contains(apiErr.AllCodes(), resolutionCenterStateErrorCode) {
		const hint = "The thread cannot accept a reply in its current state. The app may already have been resubmitted. " + keepReviewDraft
		return shared.WithRecoveryHints(refusal, hint, "The reply was not sent. "+hint)
	}
	return shared.WithRecoveryHints(refusal, reviewDraftRecovery(threadID, draftID), "The reply was not sent. "+keepReviewDraft+optionalDraftDelete)
}
