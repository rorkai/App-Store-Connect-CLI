package submit

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newSubmitStatusCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submit status", flag.ExitOnError)

	submissionID := shared.BindResourceIDFlag(fs, "id", "reviewSubmissions", "Submission ID")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact name: check its most relevant review submission, or require --id/--version-id to be this app's")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "status",
		ShortUsage: "asc submit status [flags]",
		ShortHelp:  "Check submission status.",
		LongHelp: `Check submission status.

--app alone checks the app's most relevant review submission: one in review
or waiting for review first, then the most recently submitted. An app with no
review submission reports its editable (else live) App Store version. Next to
--id or --version-id, --app checks that the submission or version belongs to
the app.

Examples:
  asc submit status --id "SUBMISSION_ID"
  asc submit status --version-id "VERSION_ID"
  asc submit status --app "APP_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			appValue := strings.TrimSpace(*appID)
			if strings.TrimSpace(*submissionID) == "" && strings.TrimSpace(*versionID) == "" && appValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --id, --version-id, or --app is required")
				return shared.MissingRequiredUsageError("")
			}
			if strings.TrimSpace(*submissionID) != "" && strings.TrimSpace(*versionID) != "" {
				return d.UsageError("--id and --version-id are mutually exclusive")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("submit status: %w", err)
			}

			withTimeout := normalizeRequestTimeout(d.Timeout)

			resolvedVersionID := strings.TrimSpace(*versionID)
			resolvedSubmissionID := strings.TrimSpace(*submissionID)
			scopeAppID := ""
			if appValue != "" {
				scopeAppID, err = callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (string, error) {
					return shared.ResolveAppIDWithLookup(reqCtx, client, appValue)
				})
				if err != nil {
					return fmt.Errorf("submit status: %w", err)
				}
				if resolvedSubmissionID == "" && resolvedVersionID == "" {
					resolvedSubmissionID, resolvedVersionID, err = selectAppSubmissionStatusTarget(ctx, d, client, scopeAppID)
					if err != nil {
						return fmt.Errorf("submit status: %w", err)
					}
				}
			}
			result := &asc.AppStoreVersionSubmissionStatusResult{}
			if resolvedSubmissionID != "" {
				includes := []string{"appStoreVersionForReview"}
				if scopeAppID != "" {
					includes = append([]string{"app"}, includes...)
				}
				reviewSubmission, reviewErr := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.ReviewSubmissionResponse, error) {
					return client.GetReviewSubmission(reqCtx, resolvedSubmissionID, asc.WithReviewSubmissionInclude(includes))
				})
				if reviewErr != nil {
					if asc.IsNotFound(reviewErr) {
						return shared.WithDiagnostic(
							shared.NewErrorWithCause(
								fmt.Errorf(
									"submit status: no review submission found for ID %q; retry with --version-id to inspect the App Store version state",
									resolvedSubmissionID,
								),
								reviewErr,
							),
							shared.DiagnosticResourceNotFound,
							"--id",
						)
					}
					return fmt.Errorf("submit status: failed to fetch review submission %q: %w", resolvedSubmissionID, reviewErr)
				}
				if scopeAppID != "" {
					if err := requireSubmissionApp(&reviewSubmission.Data, scopeAppID); err != nil {
						return fmt.Errorf("submit status: %w", err)
					}
				}

				applyReviewSubmissionStatus(result, &reviewSubmission.Data)
				resolvedVersionID, err = resolveReviewSubmissionVersionID(ctx, client, &reviewSubmission.Data, withTimeout)
				if err != nil {
					if !shouldIgnoreReviewSubmissionVersionLookupError(err) {
						return fmt.Errorf("submit status: %w", err)
					}
					resolvedVersionID = ""
				}
			} else {
				versionResp, versionErr := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.AppStoreVersionResponse, error) {
					return client.GetAppStoreVersion(reqCtx, resolvedVersionID, asc.WithAppStoreVersionInclude([]string{"app"}))
				})
				if versionErr != nil {
					if asc.IsNotFound(versionErr) {
						return shared.WithDiagnostic(
							shared.NewErrorWithCause(
								fmt.Errorf("submit status: no version found for ID %q", resolvedVersionID),
								versionErr,
							),
							shared.DiagnosticResourceNotFound,
							"--version-id",
						)
					}
					return fmt.Errorf("submit status: %w", versionErr)
				}
				if scopeAppID != "" {
					owner, ownerErr := resolveAppIDFromVersionResponse(versionResp)
					if ownerErr != nil {
						return fmt.Errorf("submit status: %w", ownerErr)
					}
					if owner != scopeAppID {
						mismatch := fmt.Errorf("version %q belongs to app %q, not %q", resolvedVersionID, owner, scopeAppID)
						return fmt.Errorf("submit status: %w", shared.WithDiagnostic(shared.NewValidationError(mismatch), shared.DiagnosticInvalidInput, "--version-id"))
					}
				}
				applyVersionStatus(result, versionResp)

				platform := ""
				if versionResp != nil {
					platform = strings.TrimSpace(string(versionResp.Data.Attributes.Platform))
				}
				if appID, appErr := resolveAppIDFromVersionResponse(versionResp); appErr == nil {
					reviewSubmission, reviewErr := findReviewSubmissionForVersion(ctx, client, appID, resolvedVersionID, platform, withTimeout)
					if reviewErr != nil {
						if !shouldIgnoreReviewSubmissionVersionLookupError(reviewErr) {
							return fmt.Errorf("submit status: %w", reviewErr)
						}
					} else if reviewSubmission != nil {
						applyReviewSubmissionStatus(result, reviewSubmission)
						return d.PrintOutput(result, *output.Output, *output.Pretty)
					}
				}

				legacySubmission, legacyErr := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.AppStoreVersionSubmissionResourceResponse, error) {
					return client.GetAppStoreVersionSubmissionForVersion(reqCtx, resolvedVersionID)
				})
				if legacyErr == nil {
					applyLegacySubmissionStatus(result, legacySubmission)
				} else if !asc.IsNotFound(legacyErr) {
					return fmt.Errorf("submit status: %w", legacyErr)
				}

				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}

			if resolvedVersionID != "" {
				versionResp, err := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.AppStoreVersionResponse, error) {
					return client.GetAppStoreVersion(reqCtx, resolvedVersionID)
				})
				if err != nil {
					return fmt.Errorf("submit status: %w", err)
				}
				applyVersionStatus(result, versionResp)
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

// selectAppSubmissionStatusTarget picks what submit status --app reports: the
// app's most relevant review submission, or, when it has none, its default App
// Store version, announced on stderr.
func selectAppSubmissionStatusTarget(ctx context.Context, d *shared.Deps, client *asc.Client, appID string) (string, string, error) {
	withTimeout := normalizeRequestTimeout(d.Timeout)
	resp, err := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.ReviewSubmissionsResponse, error) {
		return client.GetReviewSubmissions(reqCtx, appID, asc.Limit[asc.ReviewSubmissionsOption](200))
	})
	if err != nil {
		return "", "", err
	}
	var candidates []asc.ReviewSubmissionResource
	for {
		candidates = append(candidates, resp.Data...)
		nextURL := strings.TrimSpace(resp.Links.Next)
		if nextURL == "" {
			break
		}
		resp, err = callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.ReviewSubmissionsResponse, error) {
			return client.GetReviewSubmissions(reqCtx, appID, asc.NextURL[asc.ReviewSubmissionsOption](nextURL))
		})
		if err != nil {
			return "", "", err
		}
	}
	if len(candidates) > 0 {
		sort.SliceStable(candidates, func(i, j int) bool {
			return appSubmissionStatusSortKey(candidates[i]).less(appSubmissionStatusSortKey(candidates[j]))
		})
		return strings.TrimSpace(candidates[0].ID), "", nil
	}

	version, err := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (shared.DefaultAppStoreVersion, error) {
		return shared.ResolveDefaultAppStoreVersion(reqCtx, client, appID, "")
	})
	if err != nil {
		return "", "", fmt.Errorf("app %q has no review submissions: %w", appID, err)
	}
	fmt.Fprintf(d.IO.ErrOut, "App %s has no review submissions. %s\n", asc.SanitizeTerminalText(appID), version.Note("--version-id"))
	return "", version.ID, nil
}

// requireSubmissionApp reports an error unless submission, read with its app
// included, belongs to appID.
func requireSubmissionApp(submission *asc.ReviewSubmissionResource, appID string) error {
	if submission.Relationships == nil || submission.Relationships.App == nil || strings.TrimSpace(submission.Relationships.App.Data.ID) == "" {
		return fmt.Errorf("review submission %s did not prove its app relationship", strings.TrimSpace(submission.ID))
	}
	if owner := strings.TrimSpace(submission.Relationships.App.Data.ID); owner != appID {
		mismatch := fmt.Errorf("review submission %q belongs to app %q, not %q", strings.TrimSpace(submission.ID), owner, appID)
		return shared.WithDiagnostic(shared.NewValidationError(mismatch), shared.DiagnosticInvalidInput, "--id")
	}
	return nil
}

type submitStatusVersionRelationships struct {
	App *asc.Relationship `json:"app"`
}

func applyReviewSubmissionStatus(result *asc.AppStoreVersionSubmissionStatusResult, submission *asc.ReviewSubmissionResource) {
	if result == nil || submission == nil {
		return
	}
	result.ID = strings.TrimSpace(submission.ID)
	if submittedDate := strings.TrimSpace(submission.Attributes.SubmittedDate); submittedDate != "" {
		result.CreatedDate = &submittedDate
	}
	if state := strings.TrimSpace(string(submission.Attributes.SubmissionState)); state != "" {
		result.State = state
	}
}

func applyLegacySubmissionStatus(result *asc.AppStoreVersionSubmissionStatusResult, submission *asc.AppStoreVersionSubmissionResourceResponse) {
	if result == nil || submission == nil {
		return
	}
	result.ID = strings.TrimSpace(submission.Data.ID)
	result.CreatedDate = submission.Data.Attributes.CreatedDate
	if result.VersionID == "" && submission.Data.Relationships.AppStoreVersion != nil {
		result.VersionID = strings.TrimSpace(submission.Data.Relationships.AppStoreVersion.Data.ID)
	}
}

func applyVersionStatus(result *asc.AppStoreVersionSubmissionStatusResult, versionResp *asc.AppStoreVersionResponse) {
	if result == nil || versionResp == nil {
		return
	}
	result.VersionID = strings.TrimSpace(versionResp.Data.ID)
	result.VersionString = strings.TrimSpace(versionResp.Data.Attributes.VersionString)
	result.Platform = strings.TrimSpace(string(versionResp.Data.Attributes.Platform))
	if result.State == "" {
		result.State = shared.ResolveAppStoreVersionState(versionResp.Data.Attributes)
	}
}

func resolveAppIDFromVersionResponse(versionResp *asc.AppStoreVersionResponse) (string, error) {
	if versionResp == nil {
		return "", fmt.Errorf("version response is required")
	}
	if len(versionResp.Data.Relationships) == 0 {
		return "", fmt.Errorf("app relationship missing for app store version %q", versionResp.Data.ID)
	}
	var relationships submitStatusVersionRelationships
	if err := json.Unmarshal(versionResp.Data.Relationships, &relationships); err != nil {
		return "", fmt.Errorf("failed to parse app store version relationships: %w", err)
	}
	if relationships.App == nil {
		return "", fmt.Errorf("app relationship missing for app store version %q", versionResp.Data.ID)
	}
	appID := strings.TrimSpace(relationships.App.Data.ID)
	if appID == "" {
		return "", fmt.Errorf("app relationship missing for app store version %q", versionResp.Data.ID)
	}
	return appID, nil
}

func normalizeRequestTimeout(fn func(context.Context) (context.Context, context.CancelFunc)) func(context.Context) (context.Context, context.CancelFunc) {
	if fn != nil {
		return fn
	}
	return shared.ContextWithTimeout
}

func callWithTimeout[T any](
	ctx context.Context,
	withTimeout func(context.Context) (context.Context, context.CancelFunc),
	fn func(context.Context) (T, error),
) (T, error) {
	reqCtx, cancel := normalizeRequestTimeout(withTimeout)(ctx)
	if cancel != nil {
		defer cancel()
	}
	return fn(reqCtx)
}

func resolveReviewSubmissionVersionID(
	ctx context.Context,
	client *asc.Client,
	submission *asc.ReviewSubmissionResource,
	withTimeout func(context.Context) (context.Context, context.CancelFunc),
) (string, error) {
	if submission == nil {
		return "", nil
	}
	if submission.Relationships != nil && submission.Relationships.AppStoreVersionForReview != nil {
		if versionID := strings.TrimSpace(submission.Relationships.AppStoreVersionForReview.Data.ID); versionID != "" {
			return versionID, nil
		}
	}
	return resolveReviewSubmissionVersionIDFromItemsWithTimeout(ctx, client, strings.TrimSpace(submission.ID), withTimeout)
}

func resolveReviewSubmissionVersionIDFromItems(ctx context.Context, client *asc.Client, submissionID string) (string, error) {
	return resolveReviewSubmissionVersionIDFromItemsWithTimeout(ctx, client, submissionID, shared.ContextWithTimeout)
}

func resolveReviewSubmissionVersionIDFromItemsWithTimeout(
	ctx context.Context,
	client *asc.Client,
	submissionID string,
	withTimeout func(context.Context) (context.Context, context.CancelFunc),
) (string, error) {
	submissionID = strings.TrimSpace(submissionID)
	if submissionID == "" || client == nil {
		return "", nil
	}
	withTimeout = normalizeRequestTimeout(withTimeout)

	// include=, not just fields[]: the API only materialises relationship linkage for an included
	// relationship, so without it every item arrives with no relationships and this resolver reports
	// "no version" for a submission that plainly has one.
	opts := []asc.ReviewSubmissionItemsOption{
		asc.WithReviewSubmissionItemsInclude([]string{"appStoreVersion"}),
		asc.WithReviewSubmissionItemsFields([]string{"state", "appStoreVersion"}),
		asc.Limit[asc.ReviewSubmissionItemsOption](200),
	}
	resp, err := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.ReviewSubmissionItemsResponse, error) {
		return client.GetReviewSubmissionItems(reqCtx, submissionID, opts...)
	})
	if err != nil {
		return "", err
	}

	for {
		if versionID := reviewSubmissionVersionIDFromItems(resp.Data); versionID != "" {
			return versionID, nil
		}
		nextURL := strings.TrimSpace(resp.Links.Next)
		if nextURL == "" {
			return "", nil
		}
		resp, err = callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.ReviewSubmissionItemsResponse, error) {
			return client.GetReviewSubmissionItems(reqCtx, submissionID, asc.NextURL[asc.ReviewSubmissionItemsOption](nextURL))
		})
		if err != nil {
			return "", err
		}
	}
}

func reviewSubmissionVersionIDFromItems(items []asc.ReviewSubmissionItemResource) string {
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.Attributes.State), "REMOVED") {
			continue
		}
		if item.Relationships == nil || item.Relationships.AppStoreVersion == nil {
			continue
		}
		if versionID := strings.TrimSpace(item.Relationships.AppStoreVersion.Data.ID); versionID != "" {
			return versionID
		}
	}
	return ""
}

func findReviewSubmissionForVersion(
	ctx context.Context,
	client *asc.Client,
	appID, versionID, platform string,
	withTimeout func(context.Context) (context.Context, context.CancelFunc),
) (*asc.ReviewSubmissionResource, error) {
	appID = strings.TrimSpace(appID)
	versionID = strings.TrimSpace(versionID)
	platform = strings.TrimSpace(platform)
	if appID == "" || versionID == "" || client == nil {
		return nil, nil
	}
	withTimeout = normalizeRequestTimeout(withTimeout)

	opts := []asc.ReviewSubmissionsOption{
		asc.WithReviewSubmissionsInclude([]string{"appStoreVersionForReview"}),
		asc.Limit[asc.ReviewSubmissionsOption](200),
	}
	if platform != "" {
		opts = append(opts, asc.WithReviewSubmissionsPlatforms([]string{platform}))
	}

	firstPage, err := callWithTimeout(ctx, withTimeout, func(reqCtx context.Context) (*asc.ReviewSubmissionsResponse, error) {
		return client.GetReviewSubmissions(reqCtx, appID, opts...)
	})
	if err != nil {
		return nil, err
	}

	var submissions []asc.ReviewSubmissionResource
	consume := func(pageResponse asc.PaginatedResponse) error {
		page, ok := pageResponse.(*asc.ReviewSubmissionsResponse)
		if !ok || page == nil {
			return fmt.Errorf("unexpected review submissions response type %T", pageResponse)
		}
		submissions = append(submissions, page.Data...)
		return nil
	}
	fetchNext := func(fetchCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return callWithTimeout(fetchCtx, withTimeout, func(reqCtx context.Context) (*asc.ReviewSubmissionsResponse, error) {
			return client.GetReviewSubmissions(reqCtx, appID, asc.NextURL[asc.ReviewSubmissionsOption](strings.TrimSpace(nextURL)))
		})
	}
	if err := asc.PaginateEachWithMaxPages(ctx, firstPage, fetchNext, consume, reviewSubmissionDiscoveryMaxPages); err != nil {
		return nil, err
	}
	if len(submissions) == 0 {
		return nil, nil
	}

	sort.SliceStable(submissions, func(i, j int) bool {
		return reviewSubmissionSortKey(submissions[i]).less(reviewSubmissionSortKey(submissions[j]))
	})

	for i := range submissions {
		submission := submissions[i]
		submissionVersionID, err := resolveReviewSubmissionVersionID(ctx, client, &submission, withTimeout)
		if err != nil {
			if !shouldIgnoreReviewSubmissionVersionLookupError(err) {
				return nil, err
			}
			continue
		}
		if submissionVersionID == versionID {
			return &submission, nil
		}
	}

	return nil, nil
}

func shouldIgnoreReviewSubmissionVersionLookupError(err error) bool {
	return asc.IsNotFound(err) || errors.Is(err, asc.ErrForbidden)
}

type reviewSubmissionCandidateKey struct {
	statePriority int
	submittedAt   time.Time
	hasSubmitted  bool
	id            string
}

func reviewSubmissionSortKey(submission asc.ReviewSubmissionResource) reviewSubmissionCandidateKey {
	submittedAt, hasSubmitted := parseReviewSubmissionSubmittedDate(submission.Attributes.SubmittedDate)
	return reviewSubmissionCandidateKey{
		statePriority: reviewSubmissionStatePriority(submission.Attributes.SubmissionState),
		submittedAt:   submittedAt,
		hasSubmitted:  hasSubmitted,
		id:            strings.TrimSpace(submission.ID),
	}
}

// appSubmissionStatusSortKey orders an app's review submissions the way the
// submit status --app help promises: one in review or waiting for review
// first, then the most recently submitted. Every other state ranks by its
// submitted date alone, so an undated draft left by a failed submit does not
// hide a submission App Review completed.
func appSubmissionStatusSortKey(submission asc.ReviewSubmissionResource) reviewSubmissionCandidateKey {
	key := reviewSubmissionSortKey(submission)
	switch submission.Attributes.SubmissionState {
	case asc.ReviewSubmissionStateInReview, asc.ReviewSubmissionStateWaitingForReview:
	default:
		key.statePriority = 0
	}
	return key
}

func (k reviewSubmissionCandidateKey) less(other reviewSubmissionCandidateKey) bool {
	if k.statePriority != other.statePriority {
		return k.statePriority > other.statePriority
	}
	if k.hasSubmitted != other.hasSubmitted {
		return k.hasSubmitted
	}
	if !k.submittedAt.Equal(other.submittedAt) {
		return k.submittedAt.After(other.submittedAt)
	}
	return k.id > other.id
}

func reviewSubmissionStatePriority(state asc.ReviewSubmissionState) int {
	switch state {
	case asc.ReviewSubmissionStateInReview:
		return 70
	case asc.ReviewSubmissionStateWaitingForReview:
		return 60
	case asc.ReviewSubmissionStateUnresolvedIssues:
		return 50
	case asc.ReviewSubmissionStateReadyForReview:
		return 40
	case asc.ReviewSubmissionStateCompleting:
		return 30
	case asc.ReviewSubmissionStateCanceling:
		return 20
	case asc.ReviewSubmissionStateComplete:
		return 10
	default:
		return 0
	}
}

func isPotentiallyCancellableReviewSubmissionState(state asc.ReviewSubmissionState) bool {
	switch state {
	case asc.ReviewSubmissionStateInReview,
		asc.ReviewSubmissionStateWaitingForReview,
		asc.ReviewSubmissionStateUnresolvedIssues,
		asc.ReviewSubmissionStateReadyForReview:
		return true
	default:
		return false
	}
}

func parseReviewSubmissionSubmittedDate(value string) (time.Time, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		parsed, err := time.Parse(layout, trimmed)
		if err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}
