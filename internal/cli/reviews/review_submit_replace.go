package reviews

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	submitcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/submit"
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
// take the version. It cancels only a submission waiting for or in review
// that holds nothing but the version, and only after checkReplacement accepts
// what replaces it; one already CANCELING is only waited on.
// With dryRun it makes the same checks, then says what it would cancel.
func cancelSubmissionForReplace(ctx context.Context, d *shared.Deps, client *asc.Client, submissionID, versionID string, dryRun bool, checkReplacement func() error) error {
	readCtx, readCancel := d.Timeout(ctx)
	current, err := client.GetReviewSubmissionStrict(readCtx, submissionID)
	readCancel()
	if err != nil {
		return fmt.Errorf("read review submission %s before canceling it: %w", submissionID, err)
	}
	switch state := current.Data.Attributes.SubmissionState; state {
	case asc.ReviewSubmissionStateCanceling:
		if dryRun {
			return shared.WithDiagnostic(shared.NewErrorWithCause(fmt.Errorf(
				"review submission %s is already CANCELING, so there is nothing to cancel; rerun this command once `asc submit status --id %s` no longer shows CANCELING",
				submissionID, submissionID,
			), asc.ErrConflict), shared.DiagnosticStateNotReady, "")
		}
		fmt.Fprintf(d.IO.ErrOut, "Review submission %s is already CANCELING; waiting until it finishes.\n", submissionID)
	case asc.ReviewSubmissionStateWaitingForReview, asc.ReviewSubmissionStateInReview:
		itemsCtx, itemsCancel := d.Timeout(ctx)
		others, err := submitcli.OtherActiveReviewItems(itemsCtx, client, submissionID, versionID)
		itemsCancel()
		if err != nil {
			return fmt.Errorf("list items of review submission %s before canceling it: %w", submissionID, err)
		}
		if others > 0 {
			return shared.WithDiagnostic(shared.NewErrorWithCause(fmt.Errorf(
				"review submission %s also holds %d other review item(s) that canceling it would withdraw from App Review, so nothing was canceled; list them with `asc review items list --submission %s`, and to withdraw them too, cancel it with `asc submit cancel --id %s --confirm` and rerun this command",
				submissionID, others, submissionID, submissionID,
			), asc.ErrConflict), shared.DiagnosticResourceConflict, "")
		}
		if err := checkReplacement(); err != nil {
			return fmt.Errorf("nothing was canceled: %w", err)
		}
		if dryRun {
			fmt.Fprintf(d.IO.ErrOut, "Dry run: would cancel review submission %s (%s), wait until it is no longer CANCELING, then submit the selected build.\n", submissionID, state)
			return nil
		}
		cancelCtx, cancel := d.Timeout(ctx)
		_, err = client.CancelReviewSubmission(cancelCtx, submissionID)
		cancel()
		if err != nil {
			explained := d.ExplainReviewSubmissionNotCancellable(ctx, client, submissionID, err)
			notCancellable, ok := errors.AsType[*shared.ReviewSubmissionNotCancellableError](explained)
			if !ok || notCancellable.State != asc.ReviewSubmissionStateCanceling {
				return fmt.Errorf("cancel review submission %s to replace it: %w", submissionID, explained)
			}
		}
		fmt.Fprintf(d.IO.ErrOut, "Canceled review submission %s to replace it; waiting until it is no longer CANCELING.\n", submissionID)
	default:
		return shared.WithDiagnostic(fmt.Errorf(
			"review submission %s is %s, not WAITING_FOR_REVIEW or IN_REVIEW, so --replace-in-review did not cancel it; check it with `asc submit status --id %s`",
			submissionID, state, submissionID,
		), shared.DiagnosticStateNotReady, "")
	}

	resp, err := pollCanceledSubmission(ctx, d, client, submissionID, replaceInReviewCancelPollInterval, replaceInReviewCancelTimeout, func(state asc.ReviewSubmissionState) bool {
		return !slices.Contains(replaceInReviewWaitStates, state)
	})
	switch {
	case errors.Is(err, errCancelUnfinished):
		return shared.WithDiagnostic(fmt.Errorf(
			"canceled review submission %s, but it is still %s after %s, so nothing was submitted; check it with `asc submit status --id %s` and rerun this command once it no longer shows CANCELING",
			submissionID, canceledSubmissionState(resp), replaceInReviewCancelTimeout, submissionID,
		), shared.DiagnosticStateNotReady, "")
	case err != nil && ctx.Err() != nil:
		return fmt.Errorf("canceled review submission %s, but stopped waiting for the cancel, so nothing was submitted: %w", submissionID, ctx.Err())
	}
	return err
}

// errCancelUnfinished reports that the wait ended before the cancel did.
var errCancelUnfinished = errors.New("the cancel has not finished")

// pollCanceledSubmission reads a canceled submission until done accepts its
// state. When timeout passes first, it returns the last submission read, if
// any, with errCancelUnfinished.
func pollCanceledSubmission(ctx context.Context, d *shared.Deps, client *asc.Client, submissionID string, interval, timeout time.Duration, done func(asc.ReviewSubmissionState) bool) (*asc.ReviewSubmissionResponse, error) {
	deadline := d.Now().Add(timeout)
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last *asc.ReviewSubmissionResponse
	for {
		resp, err := asc.PollUntilTolerant(waitCtx, interval, func(ctx context.Context) (*asc.ReviewSubmissionResponse, bool, error) {
			readCtx, readCancel := d.Timeout(ctx)
			defer readCancel()
			resp, err := client.GetReviewSubmissionStrict(readCtx, submissionID)
			return resp, err == nil, err
		}, asc.PollOptions{Tolerate: asc.IsTransientWaitError, Stderr: d.IO.ErrOut})
		if err != nil {
			if waitCtx.Err() != nil && ctx.Err() == nil {
				return last, errCancelUnfinished
			}
			return last, fmt.Errorf("read canceled review submission %s: %w", submissionID, err)
		}
		last = resp
		if done(resp.Data.Attributes.SubmissionState) {
			return resp, nil
		}
		remaining := deadline.Sub(d.Now())
		if remaining <= 0 {
			return resp, errCancelUnfinished
		}
		select {
		case <-ctx.Done():
			return resp, ctx.Err()
		case <-d.After(min(interval, remaining)):
		}
	}
}

func canceledSubmissionState(resp *asc.ReviewSubmissionResponse) string {
	if resp == nil {
		return "in an unknown state"
	}
	return string(resp.Data.Attributes.SubmissionState)
}

// rerunWithReplaceHint is the rerun that keeps the flags of this command.
func rerunWithReplaceHint(dryRun bool) shared.JSONHint {
	if dryRun {
		return "run this command again with --replace-in-review to preview the cancel, then without --dry-run, with --replace-in-review --confirm"
	}
	return "run this command again with --replace-in-review --confirm"
}

// withReplaceInReviewHint names the rerun with --replace-in-review when err
// reports that the version is held by a submission already in review.
func withReplaceInReviewHint(err error, appID, versionID, buildID string, hasSubscriptions, dryRun bool) error {
	if hasSubscriptions {
		return shared.WithRecoveryHints(err, fmt.Sprintf(
			"To cancel that submission and submit build %q with the same subscriptions instead, %s.",
			buildID, rerunWithReplaceHint(dryRun),
		), "To cancel that submission and submit the requested build with the same subscriptions instead, "+rerunWithReplaceHint(dryRun)+".")
	}
	return shared.WithRecoveryHints(err, fmt.Sprintf(
		"To cancel that submission and submit build %q instead, run `asc review submit --app %q --version-id %q --build-id %q --replace-in-review --confirm`. To preview it first, pass --dry-run in place of --confirm.",
		buildID, appID, versionID, buildID,
	), "To cancel that submission and submit the requested build instead, run asc review submit --app APP_ID --version-id VERSION_ID --build-id BUILD_ID --replace-in-review --confirm. To preview it first, pass --dry-run in place of --confirm.")
}

// withUncheckedReplaceInReviewHint names the rerun with --replace-in-review
// when the state of the submission holding the version could not be read,
// after any next step err already carries.
func withUncheckedReplaceInReviewHint(err error, appID, versionID, buildID string, hasSubscriptions, dryRun bool) error {
	hint := fmt.Sprintf(
		"If that submission is WAITING_FOR_REVIEW or IN_REVIEW, run `asc review submit --app %q --version-id %q --build-id %q --replace-in-review --confirm` to cancel it and submit build %q instead; in any other state that rerun cancels nothing.",
		appID, versionID, buildID, buildID,
	)
	var recovery shared.JSONHint = "If that submission is WAITING_FOR_REVIEW or IN_REVIEW, run asc review submit --app APP_ID --version-id VERSION_ID --build-id BUILD_ID --replace-in-review --confirm to cancel it and submit the requested build instead; in any other state that rerun cancels nothing."
	if hasSubscriptions {
		hint = fmt.Sprintf("If that submission is WAITING_FOR_REVIEW or IN_REVIEW, %s to cancel it and submit build %q with the same subscriptions instead; in any other state that rerun cancels nothing.", rerunWithReplaceHint(dryRun), buildID)
		recovery = "If that submission is WAITING_FOR_REVIEW or IN_REVIEW, " + rerunWithReplaceHint(dryRun) + " to cancel it and submit the requested build with the same subscriptions instead; in any other state that rerun cancels nothing."
	}
	if inner, ok := errors.AsType[*shared.HintedError](err); ok && inner.Hint != "" {
		hint = inner.Hint + " " + hint
	}
	if inner := shared.CarriedJSONHint(err); inner != "" {
		recovery = inner + " " + recovery
	}
	return shared.WithRecoveryHints(err, hint, recovery)
}
