package testflight

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const crashLogNotFoundHint = "Crash logs are fetched by crash submission ID: list them with `asc testflight crashes list --app APP_ID` and pass one to --submission-id."

type crashLogNotFoundError struct {
	error
	logUnavailable bool
}

func (e crashLogNotFoundError) Unwrap() error { return e.error }

// CrashLogRecoveryHint returns JSON-safe guidance for a crash-log lookup failure.
func CrashLogRecoveryHint(err error) string {
	failure, ok := errors.AsType[crashLogNotFoundError](err)
	if !ok {
		return ""
	}
	if failure.logUnavailable {
		return "App Store Connect has no crash log for this submission. Apple may have removed the log because the report is old. Inspect the report with asc testflight crashes view --submission-id SUBMISSION_ID."
	}
	return "List crash submissions with asc testflight crashes list --app APP_ID --output json. Use a data[].id value with --submission-id."
}

func crashLogFetchError(err error, parameter string) error {
	err = fmt.Errorf("testflight crashes log: failed to fetch: %w", err)
	if asc.IsNotFound(err) {
		return shared.WithDiagnostic(&shared.HintedError{Err: crashLogNotFoundError{error: err}, Hint: crashLogNotFoundHint}, shared.DiagnosticResourceNotFound, parameter)
	}
	return err
}

// crashLogBySubmissionFetchError tells a submission without a crash log from
// an unknown submission. Apple answers GET
// /v1/betaFeedbackCrashSubmissions/{id}/crashLog for a submission that exists
// but has no crash log with a 404 naming the betaCrashLogs type, and for an
// unknown submission with one naming betaFeedbackCrashSubmissions.
func crashLogBySubmissionFetchError(err error, submissionID string) error {
	var apiErr *asc.APIError
	if !asc.IsNotFound(err) || !errors.As(err, &apiErr) || !strings.Contains(apiErr.Detail, "'betaCrashLogs'") {
		return crashLogFetchError(err, "--submission-id")
	}
	quoted, ok := shared.ShellQuote(submissionID)
	if !ok {
		quoted = "SUBMISSION_ID"
	}
	return shared.WithDiagnostic(
		&shared.HintedError{
			Err:  crashLogNotFoundError{error: fmt.Errorf("testflight crashes log: failed to fetch: %w", err), logUnavailable: true},
			Hint: fmt.Sprintf("App Store Connect has no crash log for this submission. Apple may have removed the log because the report is old, so retrying will not help. `asc testflight crashes view --submission-id %s` shows the rest of the report.", quoted),
		},
		shared.DiagnosticResourceNotFound,
		"",
	)
}

func runCrashLogByCrashLogID(ctx context.Context, d *shared.Deps, crashLogID string, output shared.OutputFlags) error {
	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("testflight crashes log: %w", err)
	}

	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	resp, err := client.GetBetaCrashLog(requestCtx, crashLogID)
	if err != nil {
		return crashLogFetchError(err, "--crash-log-id")
	}

	return d.PrintOutput(resp, *output.Output, *output.Pretty)
}
