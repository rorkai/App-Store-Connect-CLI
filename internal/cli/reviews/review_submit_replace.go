package reviews

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const (
	replaceInReviewCancelTimeout      = 10 * time.Minute
	replaceInReviewCancelPollInterval = 10 * time.Second
)

// replaceInReviewWaitStates are the states of a canceled submission that
// still holds its version: the cancel is in progress, or not yet visible.
var replaceInReviewWaitStates = []asc.ReviewSubmissionState{
	asc.ReviewSubmissionStateCanceling,
	asc.ReviewSubmissionStateWaitingForReview,
	asc.ReviewSubmissionStateInReview,
}

// cancelSubmissionForReplace cancels the review submission that holds the
// version and waits until it is no longer CANCELING, so a new submission can
// take the version. A submission App Store Connect already cancels counts as
// canceled.
func cancelSubmissionForReplace(ctx context.Context, d *shared.Deps, client *asc.Client, submissionID string) error {
	cancelCtx, cancel := d.Timeout(ctx)
	_, err := client.CancelReviewSubmission(cancelCtx, submissionID)
	cancel()
	if err != nil {
		explained := d.ExplainReviewSubmissionNotCancellable(ctx, client, submissionID, err)
		notCancellable, ok := errors.AsType[*shared.ReviewSubmissionNotCancellableError](explained)
		if !ok || notCancellable.State != asc.ReviewSubmissionStateCanceling {
			return fmt.Errorf("cancel review submission %s to replace it: %w", submissionID, explained)
		}
	}
	fmt.Fprintf(d.IO.ErrOut, "Canceled review submission %s to replace it; waiting until it is no longer CANCELING.\n", submissionID)

	deadline := d.Now().Add(replaceInReviewCancelTimeout)
	for {
		readCtx, readCancel := d.Timeout(ctx)
		resp, err := client.GetReviewSubmissionStrict(readCtx, submissionID)
		readCancel()
		if err != nil {
			return fmt.Errorf("read canceled review submission %s: %w", submissionID, err)
		}
		state := resp.Data.Attributes.SubmissionState
		if !slices.Contains(replaceInReviewWaitStates, state) {
			return nil
		}
		if !d.Now().Before(deadline) {
			return shared.WithDiagnostic(fmt.Errorf(
				"canceled review submission %s, but it is still %s after %s, so nothing was submitted; check it with `asc submit status --id %s` and rerun this command once it no longer shows CANCELING",
				submissionID, state, replaceInReviewCancelTimeout, submissionID,
			), shared.DiagnosticStateNotReady, "")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-d.After(replaceInReviewCancelPollInterval):
		}
	}
}

// withReplaceInReviewHint names the rerun with --replace-in-review when err
// reports that the version is held by a submission already in review.
func withReplaceInReviewHint(err error, appID, versionID, buildID string) error {
	return shared.WithJSONRecoveryHint(&shared.HintedError{
		Err: err,
		Hint: fmt.Sprintf(
			"To cancel that submission and submit build %q instead, run `asc review submit --app %q --version-id %q --build-id %q --replace-in-review --confirm`.",
			buildID, appID, versionID, buildID,
		),
	}, "To cancel that submission and submit the requested build instead, run asc review submit --app APP_ID --version-id VERSION_ID --build-id BUILD_ID --replace-in-review --confirm.")
}
