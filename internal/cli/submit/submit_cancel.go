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
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID); used with --version-id for modern API lookup")
	confirm := fs.Bool("confirm", false, "Confirm cancellation (required)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "cancel",
		ShortUsage: "asc submit cancel [flags]",
		ShortHelp:  "Cancel a submission.",
		LongHelp: `Cancel a submission.

Cancels an active review submission. Use --id for a known submission ID,
or --version-id to find and cancel the submission for a specific version.
When supplied with --version-id, --app must match the version owner.
The command tries the modern reviewSubmissions API before the legacy endpoint.

Examples:
  asc submit cancel --id "SUBMISSION_ID" --confirm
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
				return d.UsageError("--id and --version-id are mutually exclusive")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("submit cancel: %w", err)
			}

			withTimeout := normalizeRequestTimeout(d.Timeout)

			resolvedSubmissionID := strings.TrimSpace(*submissionID)
			if resolvedSubmissionID != "" {
				_, err := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.ReviewSubmissionResponse, error) {
					return client.CancelReviewSubmission(reqCtx, resolvedSubmissionID)
				})
				if err != nil {
					if asc.IsNotFound(err) {
						return fmt.Errorf("submit cancel: no review submission found for ID %q", resolvedSubmissionID)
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
				versionResp, ownerErr := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.AppStoreVersionResponse, error) {
					return client.GetAppStoreVersion(reqCtx, resolvedVersionID, asc.WithAppStoreVersionInclude([]string{"app"}))
				})
				if ownerErr == nil {
					if versionResp != nil {
						platform = strings.TrimSpace(string(versionResp.Data.Attributes.Platform))
					}
					resolvedAppID, ownerErr = resolveAppIDFromVersionResponse(versionResp)
				}
				if explicitAppID != "" && ownerErr == nil && explicitAppID != resolvedAppID {
					return fmt.Errorf("submit cancel: version %q belongs to app %q, not %q", resolvedVersionID, resolvedAppID, explicitAppID)
				}
				if resolvedAppID == "" {
					resolvedAppID = d.ResolveAppID(*appID)
				}

				if resolvedAppID != "" {
					submission, findErr := findReviewSubmissionForVersion(ctx, client, resolvedAppID, resolvedVersionID, platform, withTimeout)
					if findErr != nil {
						fmt.Fprintf(d.IO.ErrOut, "Warning: modern review submission lookup failed: %v (falling back to legacy)\n", findErr)
					} else if submission != nil {
						// A version match in the app-scoped listing also proves ownership.
						ownerErr = nil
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
						_, cancelErr := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.ReviewSubmissionResponse, error) {
							return client.CancelReviewSubmission(reqCtx, submission.ID)
						})
						if cancelErr != nil {
							if isResourceStateInvalid(cancelErr) {
								refreshed, refreshErr := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.ReviewSubmissionResource, error) {
									return refreshReviewSubmission(reqCtx, client, submission.ID)
								})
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
				submissionResp, err := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.AppStoreVersionSubmissionResourceResponse, error) {
					return client.GetAppStoreVersionSubmissionForVersion(reqCtx, resolvedVersionID)
				})
				if err != nil {
					if asc.IsNotFound(err) {
						if finished != nil {
							return fmt.Errorf("submit cancel: version %q has no active submission to cancel: %w", resolvedVersionID, shared.NewReviewSubmissionFinishedError(finished.ID, finished.Attributes.SubmissionState))
						}
						return fmt.Errorf("submit cancel: no active submission found for version %q (tried modern and legacy APIs)", resolvedVersionID)
					}
					return fmt.Errorf("submit cancel: %w", err)
				}
				resolvedSubmissionID = strings.TrimSpace(submissionResp.Data.ID)
				if resolvedSubmissionID == "" {
					return fmt.Errorf("submit cancel: no submission found for version %q", resolvedVersionID)
				}

				// Try modern cancel, then legacy delete.
				_, err = callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.ReviewSubmissionResponse, error) {
					return client.CancelReviewSubmission(reqCtx, resolvedSubmissionID)
				})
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

				deleteCtx, deleteCancel := withTimeout(ctx)
				err = client.DeleteAppStoreVersionSubmission(deleteCtx, resolvedSubmissionID)
				if deleteCancel != nil {
					deleteCancel()
				}
				if err != nil {
					if asc.IsNotFound(err) {
						return fmt.Errorf("submit cancel: no submission found for ID %q", resolvedSubmissionID)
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
