package reviews

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/builds"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	submitcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/submit"
)

type reviewSubmitResult struct {
	AppID            string `json:"appId"`
	Version          string `json:"version,omitempty"`
	VersionID        string `json:"versionId"`
	BuildID          string `json:"buildId"`
	Platform         string `json:"platform"`
	DryRun           bool   `json:"dryRun,omitempty"`
	SubmissionID     string `json:"submissionId,omitempty"`
	SubmittedDate    string `json:"submittedDate,omitempty"`
	AlreadySubmitted bool   `json:"alreadySubmitted,omitempty"`
	// ReplacedSubmissionID is the submission --replace-in-review canceled.
	ReplacedSubmissionID string `json:"replacedSubmissionId,omitempty"`
	// WouldReplaceSubmissionID is the submission --replace-in-review would
	// cancel, with --dry-run.
	WouldReplaceSubmissionID string                           `json:"wouldReplaceSubmissionId,omitempty"`
	WouldSubmit              bool                             `json:"wouldSubmit,omitempty"`
	BuildAttachment          *submitcli.BuildAttachmentResult `json:"buildAttachment,omitempty"`
	// ReviewItems lists every item submitted (or, with --dry-run, to be
	// submitted) to App Review, the version first.
	ReviewItems []asc.ReviewSubmissionReceiptItem `json:"reviewItems,omitempty"`
	Messages    []string                          `json:"messages,omitempty"`
}

func newReviewSubmitCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submit", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	version := fs.String("version", "", "App Store version string")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID")
	platform := fs.String("platform", "IOS", "Platform: IOS, MAC_OS, TV_OS, VISION_OS")
	build := builds.BindVersionBuildSelectorWith(d, fs)
	confirm := fs.Bool("confirm", false, "Confirm submission (required unless --dry-run)")
	dryRun := fs.Bool("dry-run", false, "Preview the review submission flow without mutating")
	replaceInReview := fs.Bool("replace-in-review", false, "Cancel the submission that already holds the version in review with another build, wait for the cancel, then submit (requires --confirm, or --dry-run to preview)")
	subscriptionIDs := shared.BindRepeatableResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or name to stage and submit with the version (repeatable)")
	subscriptionGroupIDs := shared.BindRepeatableResourceIDFlag(fs, "subscription-group-id", "subscriptionGroups", "Subscription group ID or reference name to stage and submit with the version (repeatable)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submit",
		ShortUsage: "asc review submit [flags]",
		ShortHelp:  "Attach a build and submit an already-prepared App Store version for review.",
		LongHelp: `Attach a build and submit an already-prepared App Store version for review.

This is the easier modern wrapper around:
  - asc versions attach-build
  - asc review submissions-create
  - asc review items-add
  - asc review submissions-submit

Select the build with --build-id, or with --build-number or --latest, which
only match builds of the version's app, version string, and platform. A
selected build must be VALID; --wait waits for processing first.

Rerunning the command is safe: when the version is already waiting for or in
review with the selected build, it creates nothing and reports the existing
submission with alreadySubmitted true.

When the version is already waiting for or in review with another build,
the command stops without changing anything and names the rerun with
--replace-in-review. That flag cancels the existing submission, waits up to
10 minutes until it is no longer CANCELING, then submits the selected build;
the receipt names the canceled submission in replacedSubmissionId. It cancels
nothing when that submission also holds other review items, such as in-app
purchases or in-app events, because canceling would withdraw them too. With
--dry-run it makes the same checks, changes nothing, and names the submission
it would cancel in wouldReplaceSubmissionId.

When the version is already in a draft review submission that also holds
subscription or subscription group versions (for example staged with
` + "`asc web review subscriptions attach --review-items`" + `), submitting the draft
sends those items to App Review too. The command names each one on stderr
before submitting (and with --dry-run), with how to remove it first, and the
JSON receipt lists every submitted item in reviewItems, with named false for
the items the command line did not name.

Pass repeatable --subscription-id or --subscription-group-id flags to stage
and submit subscriptions alongside the app version in one step. Each named
subscription (and any unapproved group's submittable group version) is staged
idempotently, marked named true in reviewItems, previewed without mutations by
--dry-run, and rolled back (removing only items added by this run) if a later
step fails.

Examples:
  asc review submit --app "123456789" --version "1.2.3" --build-id "BUILD_ID" --confirm
  asc review submit --app "123456789" --version "1.2.3" --build-number "45" --confirm
  asc review submit --app "123456789" --version "1.2.3" --build-number "46" --wait --confirm
  asc review submit --app "123456789" --version-id "VERSION_ID" --build-id "BUILD_ID" --dry-run
  asc review submit --app "123456789" --version "1.2.3" --build-id "BUILD_ID" --subscription-id "SUB_ID" --confirm
  asc review submit --app "123456789" --version "1.2.3" --build-id "BUILD_ID" --subscription-group-id "GROUP_ID" --dry-run
  asc review submit --app "123456789" --version-id "VERSION_ID" --build-id "BUILD_ID" --replace-in-review --dry-run
  asc review submit --app "123456789" --version-id "VERSION_ID" --build-id "BUILD_ID" --replace-in-review --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			if err := build.Validate(); err != nil {
				return err
			}
			if strings.TrimSpace(*version) == "" && strings.TrimSpace(*versionID) == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --version or --version-id is required")
				return shared.MissingRequiredUsageError("")
			}
			if strings.TrimSpace(*version) != "" && strings.TrimSpace(*versionID) != "" {
				return shared.WithDiagnostic(d.InvalidUsageError("--version and --version-id are mutually exclusive"), shared.DiagnosticConflictingInput, "--version-id")
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}

			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})

			requestedPlatform := ""
			if strings.TrimSpace(*version) != "" || visited["platform"] {
				normalizedPlatform, err := shared.NormalizeAppStoreVersionPlatform(*platform)
				if err != nil {
					return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform")
				}
				requestedPlatform = normalizedPlatform
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review submit: %w", err)
			}

			lookupCtx, lookupCancel := d.Timeout(ctx)
			defer lookupCancel()

			resolvedVersionID := strings.TrimSpace(*versionID)
			effectivePlatform := requestedPlatform
			versionString := strings.TrimSpace(*version)
			versionState := ""

			if resolvedVersionID != "" {
				versionData, err := shared.ResolveOwnedAppStoreVersionByID(lookupCtx, client, resolvedAppID, resolvedVersionID, requestedPlatform)
				if err != nil {
					return fmt.Errorf("review submit: fetch app store version %q: %w", resolvedVersionID, err)
				}

				effectivePlatform, err = shared.NormalizeAppStoreVersionPlatform(string(versionData.Attributes.Platform))
				if err != nil {
					return shared.WithDiagnostic(
						fmt.Errorf("review submit: version %q returned unsupported platform %q", resolvedVersionID, string(versionData.Attributes.Platform)),
						shared.DiagnosticDependencyFailed,
						"",
					)
				}
				versionString = strings.TrimSpace(versionData.Attributes.VersionString)
				versionState = shared.ResolveAppStoreVersionState(versionData.Attributes)
			} else {
				resolvedVersionID, versionState, err = shared.ResolveAppStoreVersionIDAndState(lookupCtx, client, resolvedAppID, versionString, effectivePlatform)
				if err != nil {
					return fmt.Errorf("review submit: %w", err)
				}
			}
			lookupCancel()

			// The build is resolved before the request budget starts, so
			// --wait does not use it up.
			buildScope := builds.VersionBuildScope{
				AppID:    resolvedAppID,
				Version:  versionString,
				Platform: effectivePlatform,
			}
			buildID, err := build.Resolve(ctx, client, buildScope)
			if err != nil {
				return fmt.Errorf("review submit: %w", err)
			}

			hasSubscriptions := len(*subscriptionIDs) > 0 || len(*subscriptionGroupIDs) > 0
			preflight := func() error {
				requestTimeout := d.ResolveTimeout(shared.RequestTimeoutSetting, asc.DefaultTimeout)
				if err := submitcli.SubmissionLocalizationPreflightWithTimeout(ctx, d, client, resolvedAppID, resolvedVersionID, effectivePlatform, requestTimeout, "asc review submit"); err != nil {
					return err
				}
				return submitcli.SubmissionAgeRatingPreflightWith(ctx, d, client, resolvedAppID, resolvedVersionID, requestTimeout, "asc review submit")
			}
			checkBuildID := func() error {
				if build.NeedsScope() {
					return nil
				}
				buildCtx, buildCancel := d.Timeout(ctx)
				defer buildCancel()
				if err := builds.CheckVersionBuild(buildCtx, client, buildID, buildScope); err != nil {
					return builds.ExplainBuildIDScopeMismatch(err)
				}
				return nil
			}
			replacementChecked := false
			wouldReplaceSubmissionID := ""
			submitOnce := func(afterReplace bool) (reviewSubmitResult, error) {
				requestTimeout := d.ResolveTimeout(shared.RequestTimeoutSetting, asc.DefaultTimeout)

				existingSubmissionID := ""
				// After a replace, the legacy submission can still name the
				// canceled build, so the open review submissions decide.
				if !afterReplace {
					var err error
					existingSubmissionID, err = submitcli.LookupExistingSubmissionForBuild(ctx, client, resolvedAppID, resolvedVersionID, buildID, hasSubscriptions, requestTimeout)
					if err != nil {
						return reviewSubmitResult{}, err
					}
				}
				if existingSubmissionID != "" && !hasSubscriptions {
					return reviewSubmitResult{
						AppID:            resolvedAppID,
						Version:          versionString,
						VersionID:        resolvedVersionID,
						BuildID:          buildID,
						Platform:         effectivePlatform,
						DryRun:           *dryRun,
						SubmissionID:     existingSubmissionID,
						AlreadySubmitted: true,
					}, nil
				}

				if existingSubmissionID == "" {
					if err := submitcli.RequireVersionNotApproved(resolvedAppID, resolvedVersionID, versionString, effectivePlatform, versionState); err != nil {
						return reviewSubmitResult{}, err
					}
				}
				if !replacementChecked {
					if err := preflight(); err != nil {
						return reviewSubmitResult{}, err
					}
				}
				if !hasSubscriptions {
					submitcli.SubmissionSubscriptionPreflightWithTimeout(ctx, d, client, resolvedAppID, requestTimeout, "asc review submit")
				}

				submitResult, err := submitcli.SubmitResolvedVersionWith(ctx, d, client, submitcli.SubmitResolvedVersionOptions{
					AppID:                      resolvedAppID,
					VersionID:                  resolvedVersionID,
					BuildID:                    buildID,
					Platform:                   effectivePlatform,
					SubscriptionIDs:            *subscriptionIDs,
					SubscriptionGroupIDs:       *subscriptionGroupIDs,
					ExistingLegacySubmissionID: existingSubmissionID,
					RequestTimeout:             requestTimeout,
					EnsureBuildAttached:        true,
					LookupExistingSubmission:   false,
					DryRun:                     *dryRun,
					WouldReplaceSubmissionID:   wouldReplaceSubmissionID,
					Emit: func(message string) {
						fmt.Fprintln(d.IO.ErrOut, message)
					},
				})
				if err != nil {
					return reviewSubmitResult{}, err
				}
				// App Store Connect checks a build only when it is attached, so a
				// preview reads the build it says would be attached.
				if attachment := submitResult.BuildAttachment; *dryRun && !replacementChecked && attachment != nil && attachment.WouldAttach {
					if err := checkBuildID(); err != nil {
						return reviewSubmitResult{}, err
					}
				}

				return reviewSubmitResult{
					AppID:            resolvedAppID,
					Version:          versionString,
					VersionID:        resolvedVersionID,
					BuildID:          buildID,
					Platform:         effectivePlatform,
					DryRun:           *dryRun,
					SubmissionID:     submitResult.SubmissionID,
					SubmittedDate:    submitResult.SubmittedDate,
					AlreadySubmitted: submitResult.AlreadySubmitted,
					WouldSubmit:      submitResult.WouldSubmit,
					BuildAttachment:  submitResult.BuildAttachment,
					ReviewItems:      submitResult.ReviewItems,
					Messages:         submitResult.Messages,
				}, nil
			}

			result, err := submitOnce(false)
			if err != nil {
				err = fmt.Errorf("review submit: %w", err)
				if errors.Is(err, submitcli.ErrReviewSubmitOutcomeUnknown) {
					return err
				}
			}
			holderCtx, holderCancel := d.Timeout(ctx)
			holder, holderErr := submitcli.SubmissionHoldingVersion(holderCtx, client, err, resolvedAppID, effectivePlatform, resolvedVersionID)
			holderCancel()
			if holderErr != nil {
				if *replaceInReview {
					return fmt.Errorf("%w; find the review submission to replace: %s", err, holderErr.Error())
				}
				return withUncheckedReplaceInReviewHint(fmt.Errorf("%w; check whether --replace-in-review can replace it: %s", err, holderErr.Error()), resolvedAppID, resolvedVersionID, buildID, hasSubscriptions, *dryRun)
			}
			if holder.Replaceable() {
				if !*replaceInReview {
					return withReplaceInReviewHint(err, resolvedAppID, resolvedVersionID, buildID, hasSubscriptions, *dryRun)
				}
				checkReplacement := func() error {
					if err := checkBuildID(); err != nil {
						return err
					}
					if hasSubscriptions {
						checkCtx, checkCancel := d.Timeout(ctx)
						err := submitcli.CheckReviewSubmitSubscriptionSelectors(checkCtx, d, client, resolvedAppID, effectivePlatform, resolvedVersionID, *subscriptionIDs, *subscriptionGroupIDs)
						checkCancel()
						if err != nil {
							return err
						}
					}
					replacementChecked = true
					return preflight()
				}
				if err := cancelSubmissionForReplace(ctx, d, client, holder.ID, resolvedVersionID, *dryRun, checkReplacement); err != nil {
					return fmt.Errorf("review submit: %w", err)
				}
				if *dryRun {
					wouldReplaceSubmissionID = holder.ID
					result, err = submitOnce(true)
					if err != nil {
						return fmt.Errorf("review submit: nothing was canceled: %w", err)
					}
					result.WouldReplaceSubmissionID = holder.ID
					return printReviewSubmitResult(d, result, *output.Output, *output.Pretty)
				}
				result, err = submitOnce(true)
				if err != nil {
					if errors.Is(err, submitcli.ErrReviewSubmitOutcomeUnknown) {
						return fmt.Errorf("review submit: canceled review submission %s: %w", holder.ID, err)
					}
					return fmt.Errorf("review submit: canceled review submission %s, but the version was not submitted again; rerun this command once the cause is fixed: %w", holder.ID, err)
				}
				result.ReplacedSubmissionID = holder.ID
			} else if holder.ID != "" && *replaceInReview {
				return fmt.Errorf("%w; %s", err, replaceNotAppliedReason(holder))
			}
			if err != nil {
				return err
			}

			return printReviewSubmitResult(d, result, *output.Output, *output.Pretty)
		},
	}
}

func printReviewSubmitResult(d *shared.Deps, result reviewSubmitResult, format string, pretty bool) error {
	headers := []string{"App ID", "Version ID", "Build ID", "Platform", "Submission ID", "Already Submitted", "Dry Run"}
	rows := [][]string{{
		result.AppID,
		result.VersionID,
		result.BuildID,
		result.Platform,
		result.SubmissionID,
		strconv.FormatBool(result.AlreadySubmitted),
		strconv.FormatBool(result.DryRun),
	}}
	if result.WouldReplaceSubmissionID != "" {
		headers = append(headers, "Would Replace Submission ID")
		rows[0] = append(rows[0], result.WouldReplaceSubmissionID)
	}
	return d.PrintOutputRows(result, format, pretty, headers, rows)
}

// replaceNotAppliedReason says why --replace-in-review left holder alone.
func replaceNotAppliedReason(holder submitcli.VersionHolder) string {
	switch holder.State {
	case "":
		return fmt.Sprintf("--replace-in-review was not applied: review submission %s is not WAITING_FOR_REVIEW or IN_REVIEW, the only states that can be replaced; if `asc submit status --id %q` shows CANCELING, wait for the cancel to finish and rerun", holder.ID, holder.ID)
	case asc.ReviewSubmissionStateCanceling:
		return fmt.Sprintf("--replace-in-review was not applied: review submission %s is still CANCELING; rerun this command once `asc submit status --id %q` no longer shows CANCELING", holder.ID, holder.ID)
	}
	return fmt.Sprintf("--replace-in-review was not applied: review submission %s is %s, and only a submission WAITING_FOR_REVIEW or IN_REVIEW can be replaced", holder.ID, holder.State)
}
