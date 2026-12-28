package submit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const (
	submitVersionReadyTimeout      = 3 * time.Minute
	submitVersionReadyPollInterval = 10 * time.Second
)

// versionNotYetReadyStates are the states a version keeps for a while after
// it was added to a review submission, before it becomes READY_FOR_REVIEW.
var versionNotYetReadyStates = []string{
	"DEVELOPER_REJECTED", "INVALID_BINARY", "METADATA_REJECTED", "PREPARE_FOR_SUBMISSION", "REJECTED",
}

// SubmitRefusedByState reports whether App Store Connect refused a submit
// only because of the state of the submission or an item on it.
func SubmitRefusedByState(err error) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	return ok && apiErr.HTTPStatusCode() == http.StatusConflict && apiErr.Code == "STATE_ERROR.ENTITY_STATE_INVALID" &&
		len(apiErr.Entries) == 1 && len(apiErr.AssociatedErrors) == 0
}

// VersionNotYetReadyForReview reports whether state is one a version on a
// review submission leaves once App Store Connect has processed the add.
func VersionNotYetReadyForReview(state string) bool {
	return slices.Contains(versionNotYetReadyStates, strings.ToUpper(strings.TrimSpace(state)))
}

// waitForVersionReadyForReview waits, after submitErr, until versionID leaves
// the state it had before it was added to submissionID. It returns nil when
// submitting again can succeed, and otherwise submitErr, with a next step
// when the version never moved.
func waitForVersionReadyForReview(ctx context.Context, d *shared.Deps, client *asc.Client, submissionID, versionID string, requestTimeout time.Duration, submitErr error, emit func(string)) error {
	deadline := d.Now().Add(submitVersionReadyTimeout)
	for waited := false; ; waited = true {
		readCtx, cancel := submitResolvedVersionPhaseContext(ctx, requestTimeout)
		version, err := client.GetAppStoreVersion(readCtx, versionID)
		cancel()
		if err != nil {
			return submitErr
		}
		state := shared.ResolveAppStoreVersionState(version.Data.Attributes)
		if !VersionNotYetReadyForReview(state) {
			if waited && strings.EqualFold(state, "READY_FOR_REVIEW") {
				return nil
			}
			return submitErr
		}
		if !d.Now().Before(deadline) {
			return shared.WithRecoveryHints(submitErr,
				fmt.Sprintf("App Store Connect still reports version %s as %s after it was added to review submission %s. Wait a few minutes, then run this command again. If the state does not change, check the version with `asc validate`.", versionID, state, submissionID),
				"App Store Connect does not report the version as READY_FOR_REVIEW yet after it was added to the review submission. Wait a few minutes, then run this command again. If the state does not change, check the version with asc validate --app APP_ID --version-id VERSION_ID.")
		}
		if !waited {
			emit(fmt.Sprintf("App Store Connect still reports version %s as %s; waiting up to %s until it is READY_FOR_REVIEW, then submitting again.", versionID, state, submitVersionReadyTimeout))
		}
		select {
		case <-ctx.Done():
			return submitErr
		case <-d.After(submitVersionReadyPollInterval):
		}
	}
}
