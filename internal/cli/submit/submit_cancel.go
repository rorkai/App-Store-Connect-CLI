package submit

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newSubmitCancelCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submit cancel", flag.ExitOnError)

	submissionID := shared.BindResourceIDFlag(fs, "id", "reviewSubmissions", "Submission ID")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID")
	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID: require --id/--version-id to be this app's (ASC_APP_ID only helps the --version-id lookup)")
	confirm := fs.Bool("confirm", false, "Confirm cancellation (required)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "cancel",
		ShortUsage: "asc submit cancel [flags]",
		ShortHelp:  "Cancel a submission.",
		LongHelp: `Cancel a submission.

Cancels an active review submission. Use --id for a known submission ID,
or --version-id to find and cancel the submission for a specific version.
With --app, a submission or version of another app is refused.
The command tries the modern reviewSubmissions API before the legacy endpoint.

Examples:
  asc submit cancel --id "SUBMISSION_ID" --confirm
  asc submit cancel --id "SUBMISSION_ID" --app "APP_ID" --confirm
  asc submit cancel --version-id "VERSION_ID" --confirm
  asc submit cancel --version-id "VERSION_ID" --app "APP_ID" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*submissionID) == "" && strings.TrimSpace(*versionID) == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --id or --version-id is required")
				return shared.MissingRequiredUsageError("")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			if strings.TrimSpace(*submissionID) != "" && strings.TrimSpace(*versionID) != "" {
				return d.InvalidUsageError("--id and --version-id are mutually exclusive")
			}
			if err := d.RejectBlankFlags(fs, "app"); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("submit cancel: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer func() {
				if cancel != nil {
					cancel()
				}
			}()

			refreshRequestCtx := func() {
				if cancel != nil {
					cancel()
				}
				requestCtx, cancel = d.Timeout(ctx)
			}

			resolvedSubmissionID := strings.TrimSpace(*submissionID)
			if resolvedSubmissionID != "" {
				if appValue := strings.TrimSpace(*appID); appValue != "" {
					if err := requireSubmissionOfApp(requestCtx, client, resolvedSubmissionID, appValue); err != nil {
						return fmt.Errorf("submit cancel: %w", err)
					}
				}
				_, err := client.CancelReviewSubmission(requestCtx, resolvedSubmissionID)
				if err != nil {
					if asc.IsNotFound(err) {
						return submissionNotFoundError(err, "--id", "submit cancel: no review submission found for ID %q", resolvedSubmissionID)
					}
					return cancelErrorOrCanceling(ctx, d, client, resolvedSubmissionID, err, output)
				}
			} else {
				resolvedVersionID := strings.TrimSpace(*versionID)
				explicitAppID := strings.TrimSpace(*appID)

				// Prefer the app relationship on the version itself so a stale
				// ASC_APP_ID/config value does not misdirect the modern lookup.
				resolvedAppID := ""
				platform := ""
				var finished *asc.ReviewSubmissionResource
				versionResp, ownerErr := client.GetAppStoreVersion(requestCtx, resolvedVersionID, asc.WithAppStoreVersionInclude([]string{"app"}))
				if ownerErr == nil {
					if versionResp != nil {
						platform = string(versionResp.Data.Attributes.Platform)
					}
					resolvedAppID, ownerErr = resolveAppIDFromVersionResponse(versionResp)
				}
				if explicitAppID != "" && ownerErr == nil && explicitAppID != resolvedAppID {
					mismatch := fmt.Errorf("version %q belongs to app %q, not %q", resolvedVersionID, resolvedAppID, explicitAppID)
					return fmt.Errorf("submit cancel: %w", shared.WithDiagnostic(shared.NewValidationError(mismatch), shared.DiagnosticInvalidInput, "--version-id"))
				}
				if resolvedAppID == "" {
					resolvedAppID = d.ResolveAppID(*appID)
				}

				lookupErr := ownerErr
				if resolvedAppID != "" {
					submission, findErr := findReviewSubmissionForVersion(requestCtx, client, resolvedAppID, resolvedVersionID, platform)
					if findErr != nil {
						// A 404 may only mean that the default app is stale.
						if ownerErr == nil || !asc.IsNotFound(findErr) {
							lookupErr = findErr
						}
						fmt.Fprintf(d.IO.ErrOut, "Warning: modern review submission lookup failed: %v (falling back to legacy)\n", findErr)
					} else if submission != nil {
						// A version match in the app-scoped listing also proves ownership.
						ownerErr, lookupErr = nil, nil
						if submission.Attributes.SubmissionState == asc.ReviewSubmissionStateCanceling {
							resolvedSubmissionID = submission.ID
							result := &asc.AppStoreVersionSubmissionCancelResult{
								ID:        resolvedSubmissionID,
								Cancelled: true,
								State:     string(asc.ReviewSubmissionStateCanceling),
							}
							return d.PrintOutput(result, *output.Output, *output.Pretty)
						}
						switch state := submission.Attributes.SubmissionState; {
						case state == asc.ReviewSubmissionStateComplete || state == asc.ReviewSubmissionStateCompleting:
							finished = submission
							submission = nil
						case !isPotentiallyCancellableReviewSubmissionState(state):
							submission = nil
						}
					}
					if submission != nil {
						_, cancelErr := client.CancelReviewSubmission(requestCtx, submission.ID)
						if cancelErr != nil {
							if isResourceStateInvalid(cancelErr) {
								refreshed, refreshErr := refreshReviewSubmission(requestCtx, client, submission.ID)
								if refreshErr == nil && refreshed != nil {
									refreshedState := refreshed.Attributes.SubmissionState
									if refreshedState == asc.ReviewSubmissionStateCanceling {
										resolvedSubmissionID = submission.ID
										result := &asc.AppStoreVersionSubmissionCancelResult{
											ID:        resolvedSubmissionID,
											Cancelled: true,
											State:     string(asc.ReviewSubmissionStateCanceling),
										}
										return d.PrintOutput(result, *output.Output, *output.Pretty)
									}
									if strings.TrimSpace(string(refreshedState)) != "" && shared.IsReviewSubmissionNotCancellableError(cancelErr) {
										return fmt.Errorf("submit cancel: %w", shared.NewReviewSubmissionNotCancellableError(submission.ID, refreshedState, cancelErr))
									}
								}
								return fmt.Errorf("submit cancel: submission %s is no longer cancellable: %w", submission.ID, cancelErr)
							} else {
								return fmt.Errorf("submit cancel: failed to cancel submission %s: %w", submission.ID, cancelErr)
							}
						}
						if submission != nil {
							resolvedSubmissionID = submission.ID
							result := &asc.AppStoreVersionSubmissionCancelResult{
								ID:        resolvedSubmissionID,
								Cancelled: true,
							}
							return d.PrintOutput(result, *output.Output, *output.Pretty)
						}
					}
				}

				if explicitAppID != "" && ownerErr != nil {
					return fmt.Errorf("submit cancel: could not verify app %q owns version %q: %w", explicitAppID, resolvedVersionID, ownerErr)
				}

				// Fall back to legacy version submission lookup.
				if requestCtx.Err() != nil {
					refreshRequestCtx()
				}
				submissionResp, err := client.GetAppStoreVersionSubmissionForVersion(requestCtx, resolvedVersionID)
				if err != nil {
					if asc.IsNotFound(err) {
						if finished != nil {
							return fmt.Errorf("submit cancel: version %q has no active submission to cancel: %w", resolvedVersionID, shared.NewReviewSubmissionFinishedError(finished.ID, finished.Attributes.SubmissionState))
						}
						if lookupErr != nil && !asc.IsNotFound(lookupErr) {
							return fmt.Errorf("submit cancel: could not tell whether version %q has an active submission: %w", resolvedVersionID, lookupErr)
						}
						return submissionNotFoundError(err, "--version-id", "submit cancel: no active submission found for version %q (tried modern and legacy APIs)", resolvedVersionID)
					}
					return fmt.Errorf("submit cancel: %w", err)
				}
				resolvedSubmissionID = strings.TrimSpace(submissionResp.Data.ID)
				if resolvedSubmissionID == "" {
					return fmt.Errorf("submit cancel: no submission found for version %q", resolvedVersionID)
				}

				// Try modern cancel, then legacy delete.
				_, err = client.CancelReviewSubmission(requestCtx, resolvedSubmissionID)
				if err == nil {
					result := &asc.AppStoreVersionSubmissionCancelResult{
						ID:        resolvedSubmissionID,
						Cancelled: true,
					}
					return d.PrintOutput(result, *output.Output, *output.Pretty)
				}
				if !asc.IsNotFound(err) {
					return cancelErrorOrCanceling(ctx, d, client, resolvedSubmissionID, err, output)
				}

				if err := client.DeleteAppStoreVersionSubmission(requestCtx, resolvedSubmissionID); err != nil {
					if asc.IsNotFound(err) {
						return submissionNotFoundError(err, "--version-id", "submit cancel: no submission found for ID %q", resolvedSubmissionID)
					}
					return fmt.Errorf("submit cancel: %w", err)
				}
			}

			result := &asc.AppStoreVersionSubmissionCancelResult{
				ID:        resolvedSubmissionID,
				Cancelled: true,
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

// submissionNotFoundError names what is missing and keeps Apple's 404.
func submissionNotFoundError(cause error, parameter, format string, args ...any) error {
	return shared.WithDiagnostic(shared.NewErrorWithCause(fmt.Errorf(format, args...), cause), shared.DiagnosticResourceNotFound, parameter)
}

// requireSubmissionOfApp reads a submission and refuses one that is not proven
// to belong to the app the user named.
func requireSubmissionOfApp(ctx context.Context, client *asc.Client, submissionID, appValue string) error {
	appID, err := shared.ResolveAppIDWithLookup(ctx, client, appValue)
	if err != nil {
		return err
	}
	submission, err := client.GetReviewSubmissionStrict(ctx, submissionID, asc.WithReviewSubmissionInclude([]string{"app"}))
	if asc.IsNotFound(err) {
		return submissionNotFoundError(err, "--id", "no review submission found for ID %q", submissionID)
	}
	if err != nil {
		return fmt.Errorf("could not verify the app of review submission %q: %w", submissionID, err)
	}
	if submission.Data.Type != asc.ResourceTypeReviewSubmissions || strings.TrimSpace(submission.Data.ID) != submissionID {
		return fmt.Errorf("could not verify the app of review submission %q: App Store Connect returned %s %q instead", submissionID, submission.Data.Type, submission.Data.ID)
	}
	return requireSubmissionApp(&submission.Data, appID)
}

// cancelErrorOrCanceling treats a refused cancel as success when the
// submission is already CANCELING, matching the --version-id modern path.
func cancelErrorOrCanceling(ctx context.Context, d *shared.Deps, client *asc.Client, submissionID string, cancelErr error, output shared.OutputFlags) error {
	explained := d.ExplainReviewSubmissionNotCancellable(ctx, client, submissionID, cancelErr)
	if notCancellable, ok := errors.AsType[*shared.ReviewSubmissionNotCancellableError](explained); ok && notCancellable.State == asc.ReviewSubmissionStateCanceling {
		result := &asc.AppStoreVersionSubmissionCancelResult{
			ID:        submissionID,
			Cancelled: true,
			State:     string(asc.ReviewSubmissionStateCanceling),
		}
		return d.PrintOutput(result, *output.Output, *output.Pretty)
	}
	return fmt.Errorf("submit cancel: %w", explained)
}
