package backgroundassets

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const backgroundAssetExternalBetaReadyForSubmission = "READY_FOR_BETA_SUBMISSION"

// Right after the submission, App Store Connect can still report the release
// as READY_FOR_BETA_SUBMISSION for a few seconds (seen live: under 7 s), so
// the command reads it back up to this many times, this far apart.
const (
	backgroundAssetExternalBetaReadBackAttempts = 8
	backgroundAssetExternalBetaReadBackInterval = 2 * time.Second
)

// backgroundAssetExternalBetaSubmittedStates are the external beta release
// states that follow a TestFlight review submission. Submitting again would
// only be refused, so the command reports them unchanged.
var backgroundAssetExternalBetaSubmittedStates = []string{
	"WAITING_FOR_REVIEW",
	"IN_REVIEW",
	"PROCESSING_FOR_TESTING",
	"READY_FOR_TESTING",
}

func newBackgroundAssetsExternalBetaReleasesSubmitCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submit", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version-id", "backgroundAssetVersions", "Background asset version ID")
	confirm := fs.Bool("confirm", false, "Confirm the submission")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submit",
		ShortUsage: "asc background-assets external-beta-releases submit --version-id \"VERSION_ID\" --confirm",
		ShortHelp:  "Submit a background asset version for TestFlight external testing review.",
		LongHelp: `Submit a background asset version for TestFlight external testing review.

External testers get an Apple-hosted asset pack only once Apple has reviewed
the version for external testing; internal testers get every COMPLETE version.
This is the "Submit for Review" step of the pack's External Testing section in
App Store Connect's TestFlight tab. App Store review is a separate submission:
see asc background-assets submit.

App Store Connect Help asks for a build of the app to be submitted for
TestFlight review before any asset pack version, and keeps one version of each
pack in external testing at a time: while another version of the same pack is
waiting for review, App Store Connect refuses the submission (HTTP 409) and
nothing is created. Submitting requires the Account Holder, Admin, or App
Manager role.

The command reads the version's external beta release first and submits only
a release in READY_FOR_BETA_SUBMISSION. A release that is already
WAITING_FOR_REVIEW, IN_REVIEW, PROCESSING_FOR_TESTING or READY_FOR_TESTING is
reported unchanged, so a rerun sends nothing. Any other state, or a version
without an external beta release yet (one still uploading or processing), is
refused before any write. After the submission, the command reads the release
back until App Store Connect reports it out of READY_FOR_BETA_SUBMISSION, for
up to about 15 seconds. If the submission answers with a server error or times
out, it is not sent again: the release is read back, and when it has left
READY_FOR_BETA_SUBMISSION the command reports it submitted with a note on
stderr.

Examples:
  asc background-assets versions list --background-asset-id "ASSET_ID" --external-beta-state READY_FOR_BETA_SUBMISSION
  asc background-assets external-beta-releases submit --version-id "VERSION_ID" --confirm
  asc background-assets versions view --version-id "VERSION_ID" --include externalBetaRelease`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*versionID)
			if id == "" {
				return d.RequiredFlag("--version-id")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("background-assets external-beta-releases submit: %w", err)
			}

			result, err := submitBackgroundAssetExternalBeta(ctx, d, client, id)
			if err != nil {
				return fmt.Errorf("background-assets external-beta-releases submit: %w", err)
			}
			if result.Status == "submitted" && result.State == backgroundAssetExternalBetaReadyForSubmission {
				fmt.Fprintf(d.IO.ErrOut, "Warning: App Store Connect still reports the external beta release as %s after the submission; check it again with: asc background-assets versions view --version-id %q --include externalBetaRelease\n", result.State, id)
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func submitBackgroundAssetExternalBeta(ctx context.Context, d *shared.Deps, client *asc.Client, versionID string) (*asc.BackgroundAssetExternalBetaSubmissionResult, error) {
	releaseID, state, err := readBackgroundAssetExternalBetaRelease(ctx, d, client, versionID)
	if err != nil {
		return nil, err
	}
	result := &asc.BackgroundAssetExternalBetaSubmissionResult{
		VersionID:             versionID,
		ExternalBetaReleaseID: releaseID,
		PreviousState:         state,
		State:                 state,
		Status:                "unchanged",
	}
	if slices.Contains(backgroundAssetExternalBetaSubmittedStates, state) {
		return result, nil
	}
	if state != backgroundAssetExternalBetaReadyForSubmission {
		return nil, fmt.Errorf("external beta release %q of version %q is %s; only a release in %s can be submitted", releaseID, versionID, state, backgroundAssetExternalBetaReadyForSubmission)
	}

	result.Status = "submitted"
	readBackAttempts := backgroundAssetExternalBetaReadBackAttempts
	submitted, outcome, err := shared.RunReconciledMutationNoReplayWith(ctx, d,
		func(requestCtx context.Context) (asc.BackgroundAssetExternalBetaSubmissionResult, error) {
			submission, err := client.CreateBetaBackgroundAssetReviewSubmission(requestCtx, versionID)
			if err != nil {
				return asc.BackgroundAssetExternalBetaSubmissionResult{}, err
			}
			created := *result
			created.SubmissionID = submission.Data.ID
			return created, nil
		},
		func(readbackCtx context.Context) (asc.BackgroundAssetExternalBetaSubmissionResult, bool, error) {
			current, err := readBackSubmittedBackgroundAssetExternalBetaRelease(readbackCtx, d, client, versionID, readBackAttempts)
			readBackAttempts = 1
			if err != nil {
				return asc.BackgroundAssetExternalBetaSubmissionResult{}, false, err
			}
			reconciled := *result
			reconciled.State = current
			return reconciled, slices.Contains(backgroundAssetExternalBetaSubmittedStates, current), nil
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to submit: %w", err)
	}
	result = &submitted
	if outcome == shared.ReconciledMutationRecovered {
		fmt.Fprintf(d.IO.ErrOut, "App Store Connect answered the submission with an error, but external beta release %q is now %s, so the submission was accepted.\n", releaseID, result.State)
		return result, nil
	}

	result.State, err = readBackSubmittedBackgroundAssetExternalBetaRelease(ctx, d, client, versionID, backgroundAssetExternalBetaReadBackAttempts)
	if err != nil {
		return nil, fmt.Errorf("submitted (submission %q), but failed to read the release back: %w", result.SubmissionID, err)
	}
	return result, nil
}

// readBackSubmittedBackgroundAssetExternalBetaRelease reads the release after
// a submission until it leaves READY_FOR_BETA_SUBMISSION, at most attempts
// times, and returns the last state read.
func readBackSubmittedBackgroundAssetExternalBetaRelease(ctx context.Context, d *shared.Deps, client *asc.Client, versionID string, attempts int) (string, error) {
	for attempt := 1; ; attempt++ {
		_, state, err := readBackgroundAssetExternalBetaRelease(ctx, d, client, versionID)
		if err != nil {
			return "", err
		}
		if state != backgroundAssetExternalBetaReadyForSubmission || attempt >= attempts {
			return state, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-d.After(backgroundAssetExternalBetaReadBackInterval):
		}
	}
}

// readBackgroundAssetExternalBetaRelease reads the external beta release of
// a version and its state in one request.
func readBackgroundAssetExternalBetaRelease(ctx context.Context, d *shared.Deps, client *asc.Client, versionID string) (string, string, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	resp, err := client.GetBackgroundAssetVersion(requestCtx, versionID,
		asc.WithBackgroundAssetVersionInclude([]string{"externalBetaRelease"}),
	)
	if err != nil {
		return "", "", fmt.Errorf("failed to fetch version: %w", err)
	}
	releaseID, state, found := asc.BackgroundAssetVersionExternalBetaRelease(resp)
	if !found {
		return "", "", fmt.Errorf("version %q (state %s) has no external beta release yet; submit it once it is COMPLETE", versionID, resp.Data.Attributes.State)
	}
	return releaseID, state, nil
}
