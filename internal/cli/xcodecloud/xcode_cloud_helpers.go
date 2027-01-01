package xcodecloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
)

func triggerRejected(err error) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok {
		return false
	}
	status := apiErr.HTTPStatusCode()
	return status >= http.StatusBadRequest && status < http.StatusInternalServerError && status != http.StatusRequestTimeout
}

func buildRunRecovery(err error, workflowID, runID string) error {
	const list = "asc xcode-cloud build-runs list --workflow-id WORKFLOW_ID --sort=-number"
	var hint shared.JSONHint = "The build may have started. Check " + list + " before triggering another build. New runs can take time to appear."
	id, placeholder := workflowID, "WORKFLOW_ID"
	if runID != "" {
		hint = "The build was triggered. Check it with asc xcode-cloud status --run-id RUN_ID."
		id, placeholder = runID, "RUN_ID"
	}
	text := string(hint)
	if quoted, ok := shared.ShellQuote(id); ok {
		text = strings.Replace(text, placeholder, quoted, 1)
	}
	if runID != "" {
		hint += " Find the run ID with " + list + "."
	}
	return shared.WithRecoveryHints(err, text, hint)
}

func statusRecovery(ctx context.Context, err error, runID string, wait bool) error {
	var hint shared.JSONHint
	switch {
	case errors.Is(err, context.Canceled):
		hint = "The status check was canceled."
	case errors.Is(err, context.DeadlineExceeded):
		_, tokenEnded := errors.AsType[*shared.WaitTokenEndError](err)
		switch {
		case tokenEnded:
			hint = "The token in ASC_BEARER_TOKEN ended during the wait. Set ASC_BEARER_TOKEN_COMMAND to a command that prints a new token, or set a new ASC_BEARER_TOKEN."
		case ctx.Err() == nil:
			hint = "A status request timed out. ASC_TIMEOUT controls each request."
			if wait {
				hint += " Set --timeout separately for the full wait."
			}
		case wait:
			hint = "The wait timed out. Use --timeout to allow more time."
		default:
			hint = "The status check timed out. Check --timeout and ASC_TIMEOUT."
		}
	case errfmt.IsNetworkFailure(err), asc.IsResponseBodyReadError(err):
		hint = "Check your network connection and proxy settings (HTTPS_PROXY)."
	default:
		return shared.WithNotFoundRecovery(err, "--run-id", "--run-id takes an Xcode Cloud build run ID, not a build or workflow ID. List runs with asc xcode-cloud build-runs list --workflow-id WORKFLOW_ID --output json and use a data[].id; asc xcode-cloud workflows list --app APP_ID lists workflow IDs.")
	}

	hint += " Check the same run with asc xcode-cloud status --run-id RUN_ID"
	if wait {
		hint += " --wait"
	}
	text := string(hint)
	if quoted, ok := shared.ShellQuote(runID); ok {
		text = strings.Replace(text, "RUN_ID", quoted, 1)
	}
	return shared.WithRecoveryHints(err, text, hint)
}

// buildRunWaitTimeout reports a wait on a run that --timeout or its token
// ended. It is state_not_ready when Apple had reported the run as pending or
// running. Otherwise the run's state is not known.
func buildRunWaitTimeout(ctx context.Context, err error, runID, lastStatus string) error {
	if end := shared.WaitTokenEnd(ctx); end != nil {
		err = fmt.Errorf("stopped waiting for build run %s (last status: %s): %w", runID, lastStatus, end)
	} else {
		err = shared.MarkTimeoutFlagDeadline(fmt.Errorf("timed out waiting for build run %s (last status: %s); check this run with a longer --timeout: %w", runID, lastStatus, err))
	}
	switch asc.CiBuildRunExecutionProgress(lastStatus) {
	case asc.CiBuildRunExecutionProgressPending, asc.CiBuildRunExecutionProgressRunning:
		return shared.WithDiagnostic(err, shared.DiagnosticStateNotReady, "")
	default:
		return err
	}
}

// waitForBuildCompletion polls until the build run completes or times out.
func waitForBuildCompletion(ctx context.Context, d *shared.Deps, client *asc.Client, buildRunID string, pollInterval time.Duration, outputFormat string, pretty bool) error {
	lastStatus := "unknown"
	ctx, cancel := shared.WaitWithinToken(ctx, d.IO.ErrOut, client)
	defer cancel()
	_, err := asc.PollUntilTolerant(ctx, pollInterval, func(ctx context.Context) (struct{}, bool, error) {
		resp, err := getCiBuildRun(ctx, client, buildRunID)
		if err != nil {
			return struct{}{}, false, fmt.Errorf("xcode-cloud: failed to check status: %w", err)
		}
		lastStatus = string(resp.Data.Attributes.ExecutionProgress)

		if asc.IsBuildRunComplete(resp.Data.Attributes.ExecutionProgress) {
			result := buildStatusResult(resp)
			if err := d.PrintOutput(result, outputFormat, pretty); err != nil {
				return struct{}{}, false, err
			}

			// A run that completed without succeeding is a CI outcome, not an
			// asc failure: keep exit code 1 but classify it as expected.
			if !asc.IsBuildRunSuccessful(resp.Data.Attributes.CompletionStatus) {
				return struct{}{}, false, shared.WithDiagnostic(
					shared.NewValidationError(fmt.Errorf("build run %s completed with status: %s", buildRunID, resp.Data.Attributes.CompletionStatus)),
					shared.DiagnosticStateNotReady,
					"",
				)
			}
			return struct{}{}, true, nil
		}
		return struct{}{}, false, nil
	}, asc.PollOptions{Tolerate: asc.IsTransientWaitError, Stderr: d.IO.ErrOut})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return fmt.Errorf("xcode-cloud: canceled waiting for build run %s (last status: %s): %w", buildRunID, lastStatus, err)
		}
		if ctx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("xcode-cloud: %w", buildRunWaitTimeout(ctx, err, buildRunID, lastStatus))
		}
		return err
	}

	return nil
}

// classifyXcodeCloudLookupError marks expected name and product lookup
// misses as validation failures on the flag the caller can change. The
// message and exit code are unchanged.
func classifyXcodeCloudLookupError(err error) error {
	switch {
	case errors.Is(err, asc.ErrCiProductNotFound):
		// The app exists but has no Xcode Cloud product until Xcode Cloud is
		// set up for it, which is a normal state rather than an asc defect.
		const hint = "Check the app with asc apps view --id APP_ID. If it is the right one, it does not use Xcode Cloud yet: create its first workflow in Xcode, because asc and App Store Connect cannot create the first one."
		return shared.WithDiagnostic(shared.NewValidationError(shared.WithRecoveryHints(err, hint, hint)), shared.DiagnosticStateNotReady, "--app")
	case errors.Is(err, asc.ErrCiWorkflowNotFound):
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticResourceNotFound, "--workflow")
	case errors.Is(err, asc.ErrCiWorkflowAmbiguous):
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--workflow-id")
	case errors.Is(err, asc.ErrGitReferenceNotFound):
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticResourceNotFound, "--branch")
	case errors.Is(err, asc.ErrGitReferenceAmbiguous):
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--git-reference-id")
	default:
		return err
	}
}

// buildStatusResult converts a CiBuildRunResponse to XcodeCloudStatusResult.
func buildStatusResult(resp *asc.CiBuildRunResponse) *asc.XcodeCloudStatusResult {
	result := &asc.XcodeCloudStatusResult{
		BuildRunID:        resp.Data.ID,
		BuildNumber:       resp.Data.Attributes.Number,
		ExecutionProgress: string(resp.Data.Attributes.ExecutionProgress),
		CompletionStatus:  string(resp.Data.Attributes.CompletionStatus),
		StartReason:       resp.Data.Attributes.StartReason,
		CancelReason:      resp.Data.Attributes.CancelReason,
		CreatedDate:       resp.Data.Attributes.CreatedDate,
		StartedDate:       resp.Data.Attributes.StartedDate,
		FinishedDate:      resp.Data.Attributes.FinishedDate,
		SourceCommit:      resp.Data.Attributes.SourceCommit,
		IssueCounts:       resp.Data.Attributes.IssueCounts,
	}

	if resp.Data.Relationships != nil && resp.Data.Relationships.Workflow != nil {
		result.WorkflowID = resp.Data.Relationships.Workflow.Data.ID
	}

	return result
}

const defaultXcodeCloudTimeout = 30 * time.Minute

func contextWithXcodeCloudTimeout(d *shared.Deps, ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = d.ResolveTimeout(shared.RequestTimeoutSetting, defaultXcodeCloudTimeout)
	}
	return context.WithTimeout(ctx, timeout)
}

func getCiBuildRun(ctx context.Context, client *asc.Client, buildRunID string, opts ...asc.CiBuildRunGetOption) (*asc.CiBuildRunResponse, error) {
	return client.GetCiBuildRun(ctx, buildRunID, opts...)
}
