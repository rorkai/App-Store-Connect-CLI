package app_events

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	submitcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/submit"
)

// newAppEventsSubmitCommand returns the app events submit subcommand.
func newAppEventsSubmitCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submit", flag.ExitOnError)

	eventID := shared.BindResourceIDFlag(fs, "event-id", "appEvents", "App event ID")
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	platform := fs.String("platform", "IOS", "Platform: IOS, MAC_OS, TV_OS, VISION_OS")
	confirm := fs.Bool("confirm", false, "Confirm submission (required)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submit",
		ShortUsage: "asc app-events submit [flags]",
		ShortHelp:  "Submit an in-app event for review.",
		LongHelp: `Submit an in-app event for review.

Examples:
  asc app-events submit --event-id "EVENT_ID" --app "APP_ID" --confirm
  asc app-events submit --event-id "EVENT_ID" --app "APP_ID" --platform IOS --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*eventID)
			if id == "" {
				return d.RequiredFlag("--event-id")
			}

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			normalizedPlatform, err := shared.NormalizeAppStoreVersionPlatform(*platform)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-events submit: %w", err))
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-events submit: %w", err)
			}

			if err := checkAppEventBeforeSubmit(ctx, d, client, id); err != nil {
				return fmt.Errorf("app-events submit: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			reviewSubmission, err := client.CreateReviewSubmission(requestCtx, resolvedAppID, asc.Platform(normalizedPlatform))
			if err != nil {
				var partialErr *asc.ReviewSubmissionCreatePartialError
				if errors.As(err, &partialErr) && partialErr.Response != nil &&
					partialErr.Response.Data.Type == asc.ResourceTypeReviewSubmissions {
					submissionID := strings.TrimSpace(partialErr.Response.Data.ID)
					if submissionID != "" {
						// The submission is an empty unsubmitted draft
						// (READY_FOR_REVIEW), which App Store Connect refuses to
						// cancel, so name the commands that finish it instead.
						return fmt.Errorf(
							"app-events submit: review submission %q may have been created, but no event was added or submitted; inspect it with `asc review submissions-get --id %s`. App Store Connect does not cancel an unsubmitted draft (READY_FOR_REVIEW): add the event with `asc review items add --submission %s --item-type appEvents --item-id %s` and send it with `asc review submissions-submit --id %s --confirm`: %w",
							submissionID,
							submissionID,
							submissionID,
							id,
							submissionID,
							err,
						)
					}
				}
				return fmt.Errorf("app-events submit: failed to create review submission: %w", err)
			}

			itemResp, err := client.CreateReviewSubmissionItem(requestCtx, reviewSubmission.Data.ID, asc.ReviewSubmissionItemTypeAppEvent, id)
			if err != nil {
				return withAppEventNotReviewableHint(fmt.Errorf("app-events submit: failed to add event to submission: %w; %s", err, appEventDraftNextStep(reviewSubmission.Data.ID, id)), id)
			}

			submitResp, err := client.SubmitReviewSubmission(requestCtx, reviewSubmission.Data.ID)
			if err != nil {
				submissionID := strings.TrimSpace(reviewSubmission.Data.ID)
				return fmt.Errorf("app-events submit: failed to submit for review: %w; the event is on review submission %q: check its state with `asc review submissions-get --id %s` and, if it is still READY_FOR_REVIEW, send it with `asc review submissions-submit --id %s --confirm`", err, submissionID, submissionID, submissionID)
			}

			submittedDate := submitResp.Data.Attributes.SubmittedDate
			var submittedDatePtr *string
			if submittedDate != "" {
				submittedDatePtr = &submittedDate
			}

			result := &asc.AppEventSubmissionResult{
				SubmissionID:  submitResp.Data.ID,
				ItemID:        itemResp.Data.ID,
				EventID:       id,
				AppID:         resolvedAppID,
				Platform:      normalizedPlatform,
				SubmittedDate: submittedDatePtr,
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

// appEventDraftNextStep names the draft left behind when the event could
// not be added to it. App Store Connect does not cancel an unsubmitted draft,
// and rerunning app-events submit would create another one.
func appEventDraftNextStep(submissionID, eventID string) string {
	return fmt.Sprintf("review submission %q was created and stays an unsubmitted draft: add the event with `asc review items add --submission %s --item-type appEvents --item-id %s --if-exists skip` and send it with `asc review submissions-submit --id %s --confirm`", submissionID, submissionID, eventID, submissionID)
}

func withAppEventNotReviewableHint(err error, eventID string) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusConflict || apiErr.Code != submitcli.NotReviewableCode {
		return err
	}
	hint, recovery := submitcli.NotReviewableHints(apiErr, asc.ReviewSubmissionItemTypeAppEvent, eventID, "add the event to the draft again")
	return shared.WithRecoveryHints(err, hint, recovery)
}

// appEventReviewStateHints has the states of an event that is already with App
// Review, where a new submission would only leave an empty draft, and the JSON
// hint for each.
var appEventReviewStateHints = map[string]shared.JSONHint{
	"WAITING_FOR_REVIEW": "The event is WAITING_FOR_REVIEW, so it is already submitted; nothing was created. Check it with asc app-events view --event-id EVENT_ID.",
	"IN_REVIEW":          "The event is IN_REVIEW, so it is already submitted; nothing was created. Check it with asc app-events view --event-id EVENT_ID.",
}

// checkAppEventBeforeSubmit refuses an event that is already with App Review
// and warns when it has no deep link. App Store Connect asks for a deep
// link, but the API accepts an event without it. The lookup is best effort: a
// failed one never blocks the submission.
func checkAppEventBeforeSubmit(ctx context.Context, d *shared.Deps, client *asc.Client, eventID string) error {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	lookupCtx, cancelLookup := shared.ContextWithTimeoutDuration(requestCtx, 5*time.Second)
	defer cancelLookup()
	event, err := client.GetAppEvent(lookupCtx, eventID)
	if err != nil || event == nil {
		return nil
	}
	state := strings.TrimSpace(event.Data.Attributes.EventState)
	if hint, ok := appEventReviewStateHints[state]; ok {
		refused := shared.NewValidationError(fmt.Errorf("event %q is %s and cannot be submitted; nothing was created", eventID, state))
		return shared.WithDiagnostic(shared.WithRecoveryHints(refused, fmt.Sprintf("Check it with `asc app-events view --event-id %s`.", shared.ShellQuoteFlagValueOr(eventID, "EVENT_ID")), hint), shared.DiagnosticStateNotReady, "--event-id")
	}
	if strings.TrimSpace(event.Data.Attributes.DeepLink) != "" {
		return nil
	}
	safeID := shared.SanitizeTerminal(eventID)
	fmt.Fprintf(d.IO.ErrOut, "Warning: app-events submit: event %q has no deep link; App Store Connect asks for one so Open on the event card leads to the event in your app. Set it while the event is editable. After submitting, remove the event from review before updating it. Update with: asc app-events update --event-id %s --deep-link \"URL\"\n", safeID, safeID)
	return nil
}
