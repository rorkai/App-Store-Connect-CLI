package subscriptions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newSubscriptionsReviewScreenshotsCommand returns the review screenshots command group.
func newSubscriptionsReviewScreenshotsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "review-screenshots",
		ShortUsage: "asc subscriptions review-screenshots <subcommand> [flags]",
		ShortHelp:  "Manage subscription App Store review screenshots.",
		LongHelp: `Manage subscription App Store review screenshots.

Examples:
  asc subscriptions review-screenshots view --screenshot-id "SHOT_ID"
  asc subscriptions review-screenshots create --subscription-id "SUB_ID" --file "./screenshot.png"`,
	},
		newSubscriptionsReviewScreenshotsGetCommand(d),
		newSubscriptionsReviewScreenshotsCreateCommand(d),
		newSubscriptionsReviewScreenshotsUpdateCommand(d),
		newSubscriptionsReviewScreenshotsDeleteCommand(d),
	)
}

// newSubscriptionsReviewScreenshotsGetCommand returns the review screenshots get subcommand.
func newSubscriptionsReviewScreenshotsGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("review-screenshots view", flag.ExitOnError)

	screenshotID := shared.BindResourceIDFlag(fs, "screenshot-id", "subscriptionAppStoreReviewScreenshots", "Review screenshot ID")
	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	subscriptionFields := fs.String("subscription-fields", "", "Included subscription fields (comma-separated)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc subscriptions review-screenshots view --screenshot-id \"SHOT_ID\" | --subscription-id \"SUB_ID\"",
		ShortHelp:  "View a review screenshot by ID or subscription.",
		LongHelp: `View a review screenshot by ID or subscription.

Examples:
  asc subscriptions review-screenshots view --screenshot-id "SHOT_ID"
  asc subscriptions review-screenshots view --subscription-id "SUB_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			selectedSubscriptionFields, err := normalizeSparseFieldsFlag(d, fs, "", "subscription-fields", *subscriptionFields, subscriptionFieldsList())
			if err != nil {
				return err
			}
			id := strings.TrimSpace(*screenshotID)
			subID := strings.TrimSpace(*subscriptionID)
			explicitAppValue := strings.TrimSpace(*appID)
			if id == "" && subID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --screenshot-id or --subscription-id is required")
				return shared.MissingRequiredUsageError("--screenshot-id")
			}
			if id != "" && subID != "" {
				return shared.WithDiagnostic(d.InvalidUsageError("--screenshot-id and --subscription-id are mutually exclusive"), shared.DiagnosticConflictingInput, "--subscription-id")
			}
			if id != "" && explicitAppValue != "" {
				return shared.WithDiagnostic(d.UsageError("--app scopes --subscription-id; pass --app with --subscription-id, not with --screenshot-id"), shared.DiagnosticConflictingInput, "--app")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions review-screenshots view: %w", err)
			}

			opts := []asc.SubscriptionAppStoreReviewScreenshotOption{
				asc.WithSubscriptionAppStoreReviewScreenshotSubscriptionFields(selectedSubscriptionFields),
				asc.WithSubscriptionAppStoreReviewScreenshotInclude(includeRelationshipForFields(selectedSubscriptionFields, "subscription")),
			}

			if subID != "" {
				suggestedApp := cmp.Or(d.TypedFlagValue(fs.Lookup("app")), d.ResolveAppSelector(*appID).SuggestedWriteApp(subID))
				subID, err = resolveSubscriptionReadIDWithTimeout(ctx, d, client, *appID, subID)
				if err != nil {
					return err
				}

				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				resp, err := client.GetSubscriptionAppStoreReviewScreenshotForSubscription(requestCtx, subID, opts...)
				if err != nil {
					return shared.WithNotFoundRecovery(fmt.Errorf("subscriptions review-screenshots view: failed to fetch: %w", err), "--subscription-id", subscriptionIDNotFoundHint)
				}
				if resp == nil || strings.TrimSpace(resp.Data.ID) == "" {
					return reportSubscriptionReviewScreenshotNotConfigured(d, "subscriptions review-screenshots view", suggestedApp, subID)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetSubscriptionAppStoreReviewScreenshot(requestCtx, id, opts...)
			if err != nil {
				return shared.WithNotFoundRecovery(fmt.Errorf("subscriptions review-screenshots view: failed to fetch: %w", err), "--screenshot-id", "Find the subscription's current review screenshot with asc subscriptions review screenshots view --subscription-id SUB_ID and use its data.id.")
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsReviewScreenshotsCreateCommand returns the review screenshots create subcommand.
func newSubscriptionsReviewScreenshotsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("review-screenshots create", flag.ExitOnError)

	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	filePath := fs.String("file", "", "Path to review screenshot file")
	replace := fs.Bool("replace", false, "Delete a different existing review screenshot first (requires --confirm)")
	confirm := fs.Bool("confirm", false, "Confirm the deletion performed by --replace (required with --replace)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc subscriptions review-screenshots create [flags]",
		ShortHelp:  "Upload a review screenshot for a subscription.",
		LongHelp: `Upload a review screenshot for a subscription.

The screenshot shows App Review what is being sold. It is used for review only
and is not displayed on the App Store. The promotional image that customers can
see is a different picture; upload that with
asc subscriptions versions images upload.

The file must be a PNG or JPEG named .png, .jpg, or .jpeg; any other file,
and an image far below the App Store screenshot sizes of its shape, is
rejected before anything is uploaded. The command also warns, and still
uploads, when the size matches no documented App Store screenshot size (such
as 1290x2796 for iPhone), the image has an alpha channel, or the image data
does not fully decode. App Store Connect may still reject such an image at
delivery; if it does, delete the failed screenshot and upload a corrected file:
  asc subscriptions review-screenshots delete --screenshot-id "SHOT_ID" --confirm

A subscription has one review screenshot. --replace --confirm checks the file,
deletes an existing screenshot that differs from it, and uploads the file. A
file with transparent pixels is refused before the deletion.
Nothing changes when the same screenshot is already there.

Examples:
  asc subscriptions review-screenshots create --subscription-id "SUB_ID" --file "./screenshot.png"
  asc subscriptions review-screenshots create --subscription-id "SUB_ID" --file "./screenshot.png" --replace --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*subscriptionID)
			if id == "" {
				return d.RequiredFlag("--subscription-id")
			}

			pathValue := strings.TrimSpace(*filePath)
			if pathValue == "" {
				return d.RequiredFlag("--file")
			}
			if err := d.RequireReviewScreenshotReplaceConfirm(*replace, *confirm); err != nil {
				return err
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}

			snapshot, info, cleanupSnapshot, err := snapshotSubscriptionReviewScreenshot(pathValue)
			if err != nil {
				err = fmt.Errorf("subscriptions review-screenshots create: %w", err)
				if errors.Is(err, os.ErrNotExist) {
					return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticFileNotFound, "--file")
				}
				return err
			}
			defer cleanupSnapshot()
			if err := d.PreflightReviewScreenshot(pathValue, snapshot, info.Size()); err != nil {
				return d.ReviewScreenshotUsageError("--file", shared.RewriteUsageMessage(ctx, "subscriptions review-screenshots create: "+err.Error()))
			}
			checksum, err := asc.ComputeChecksumFromReader(io.NewSectionReader(snapshot, 0, info.Size()), asc.ChecksumAlgorithmMD5)
			if err != nil {
				return fmt.Errorf("subscriptions review-screenshots create: checksum failed: %w", err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions review-screenshots create: %w", err)
			}

			id, err = resolveSubscriptionLookupIDWithTimeout(ctx, d, client, *appID, id)
			if err != nil {
				return err
			}

			deletedID := ""
			if *replace {
				deletedID, err = deleteOtherSubscriptionReviewScreenshot(ctx, d, client, id, snapshot, subscriptionReviewScreenshotTarget{FileName: info.Name(), FileSize: info.Size(), Checksum: checksum.Hash})
				if err != nil {
					return fmt.Errorf("subscriptions review-screenshots create: %w", err)
				}
			}

			finalResp, err := createOrResumeSubscriptionReviewScreenshot(ctx, d, client, id, snapshot, info, checksum.Hash)
			if err != nil {
				err = shared.ExplainTranslucentReviewScreenshot(fmt.Errorf("subscriptions review-screenshots create: %w", err), snapshot, info.Size())
				if deletedID != "" {
					err = d.AfterDeletedReviewScreenshot(deletedID, err)
				}
				return err
			}

			return d.PrintOutput(finalResp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsReviewScreenshotsUpdateCommand returns the review screenshots update subcommand.
func newSubscriptionsReviewScreenshotsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("review-screenshots update", flag.ExitOnError)

	screenshotID := shared.BindResourceIDFlag(fs, "screenshot-id", "subscriptionAppStoreReviewScreenshots", "Review screenshot ID")
	checksum := fs.String("checksum", "", "Source file checksum (MD5)")
	var uploaded shared.OptionalBool
	fs.Var(&uploaded, "uploaded", "Mark upload complete: true or false")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc subscriptions review-screenshots update [flags]",
		ShortHelp:  "Update a review screenshot.",
		LongHelp: `Update a review screenshot.

Examples:
  asc subscriptions review-screenshots update --screenshot-id "SHOT_ID" --uploaded true --checksum "HASH"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*screenshotID)
			if id == "" {
				return d.RequiredFlag("--screenshot-id")
			}

			checksumValue := strings.TrimSpace(*checksum)
			if checksumValue == "" && !uploaded.IsSet() {
				return d.UpdateFlagRequired(fs, checksum, &uploaded)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions review-screenshots update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.SubscriptionAppStoreReviewScreenshotUpdateAttributes{}
			if checksumValue != "" {
				attrs.SourceFileChecksum = &checksumValue
			}
			if uploaded.IsSet() {
				value := uploaded.Value()
				attrs.Uploaded = &value
			}

			resp, err := client.UpdateSubscriptionAppStoreReviewScreenshot(requestCtx, id, attrs)
			if err != nil {
				return fmt.Errorf("subscriptions review-screenshots update: failed to update: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsReviewScreenshotsDeleteCommand returns the review screenshots delete subcommand.
func newSubscriptionsReviewScreenshotsDeleteCommand(d *shared.Deps) *ffcli.Command {
	command := shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:        d,
		FlagSetName: "review-screenshots delete",
		Name:        "delete",
		ShortUsage:  "asc subscriptions review-screenshots delete --screenshot-id \"SHOT_ID\" --confirm",
		ShortHelp:   "Delete a review screenshot.",
		LongHelp: `Delete a review screenshot.

Examples:
  asc subscriptions review-screenshots delete --screenshot-id "SHOT_ID" --confirm`,
		IDFlag:  "screenshot-id",
		IDUsage: "Review screenshot ID",
		IDType:  "subscriptionAppStoreReviewScreenshots",
		Delete:  deleteSubscriptionReviewScreenshot,
		Result: func(id string) any {
			return &asc.AssetDeleteResult{ID: id, Deleted: true}
		},
	})
	shared.BindFlagAlias(command.FlagSet, "id", "screenshot-id")
	return command
}

func deleteSubscriptionReviewScreenshot(ctx context.Context, client *asc.Client, id string) error {
	err := client.DeleteSubscriptionAppStoreReviewScreenshot(ctx, id)
	if apiErr, ok := errors.AsType[*asc.APIError](err); ok && slices.Contains(apiErr.AllCodes, "ENTITY_ERROR.MEDIA_ASSET_DELETE_NOT_ALLOWED") {
		return subscriptionReviewScreenshotDeleteRefused(ctx, client, id, err)
	}
	return err
}

const (
	subscriptionReviewScreenshotDeleteRefusedHint         shared.JSONHint = "App Store Connect refused to delete the review screenshot of subscription SUB_ID, which is in state STATE, so the existing screenshot cannot be replaced in that state. Retrying the delete, or uploading a different file with asc subscriptions review screenshots create, fails the same way; check the subscription's state with asc subscriptions view --id SUB_ID and retry after it changes."
	subscriptionReviewScreenshotDeleteRefusedFallbackHint shared.JSONHint = "App Store Connect refused to delete this review screenshot, so it cannot be replaced while its subscription stays in its current state. Retrying the delete, or uploading a different file with asc subscriptions review screenshots create, fails the same way; check the subscription's state with asc subscriptions view --id SUB_ID and retry after it changes."
)

// subscriptionReviewScreenshotDeleteRefused names the owning subscription's
// state, read best-effort, in the next step for Apple's delete refusal.
func subscriptionReviewScreenshotDeleteRefused(ctx context.Context, client *asc.Client, screenshotID string, err error) error {
	resp, readErr := client.GetSubscriptionAppStoreReviewScreenshot(ctx, screenshotID,
		asc.WithSubscriptionAppStoreReviewScreenshotInclude([]string{"subscription"}),
		asc.WithSubscriptionAppStoreReviewScreenshotSubscriptionFields([]string{"state"}),
	)
	if readErr == nil {
		var included []struct {
			Type       string `json:"type"`
			ID         string `json:"id"`
			Attributes struct {
				State string `json:"state"`
			} `json:"attributes"`
		}
		if json.Unmarshal(resp.Included, &included) == nil {
			for _, item := range included {
				if item.Type == "subscriptions" && strings.TrimSpace(item.ID) != "" && strings.TrimSpace(item.Attributes.State) != "" {
					return shared.WithRecoveryTemplate(err, subscriptionReviewScreenshotDeleteRefusedHint, "SUB_ID", item.ID, "STATE", item.Attributes.State)
				}
			}
		}
	}
	return shared.WithRecoveryHints(err, string(subscriptionReviewScreenshotDeleteRefusedFallbackHint), subscriptionReviewScreenshotDeleteRefusedFallbackHint)
}

// waitForSubscriptionReviewScreenshotDelivery polls until the screenshot reaches
// a terminal delivery state and returns the successful response for output.
func waitForSubscriptionReviewScreenshotDelivery(ctx context.Context, d *shared.Deps, client *asc.Client, screenshotID, expectedChecksum string) (*asc.SubscriptionAppStoreReviewScreenshotResponse, error) {
	var verifiedResp *asc.SubscriptionAppStoreReviewScreenshotResponse
	lastState := ""
	_, err := asc.PollMediaUntil(ctx, func(ctx context.Context) (struct{}, bool, error) {
		resp, err := shared.RetryReadWithFreshTimeoutWith(ctx, d, func(requestCtx context.Context) (*asc.SubscriptionAppStoreReviewScreenshotResponse, error) {
			return client.GetSubscriptionAppStoreReviewScreenshot(requestCtx, screenshotID)
		})
		if err != nil {
			return struct{}{}, false, err
		}
		state := resp.Data.Attributes.AssetDeliveryState
		if state != nil && state.State != nil {
			lastState = strings.ToUpper(*state.State)
			switch lastState {
			case "COMPLETE":
				actualChecksum := strings.TrimSpace(resp.Data.Attributes.SourceFileChecksum)
				if !strings.EqualFold(actualChecksum, strings.TrimSpace(expectedChecksum)) {
					return struct{}{}, false, newSubscriptionReviewScreenshotConflictError("screenshot %s checksum changed while waiting for delivery", screenshotID)
				}
				verifiedResp = resp
				return struct{}{}, true, nil
			case "FAILED":
				return struct{}{}, false, subscriptionReviewScreenshotDeliveryError(resp)
			}
		}
		return struct{}{}, false, nil
	}, asc.PollOptions{Tolerate: asc.IsTransientWaitError, Stderr: d.IO.ErrOut})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			stateDetail := ""
			if lastState != "" {
				stateDetail = " after delivery state " + lastState
			}
			return nil, shared.MediaDeliveryTimeout(asc.MarkUploadDeadline(fmt.Errorf("timed out waiting for screenshot %s delivery%s: %w; the screenshot was uploaded and App Store Connect may still finish processing it; rerun the same command to resume waiting", screenshotID, stateDetail, err)), lastState)
		}
		return nil, err
	}
	if verifiedResp == nil {
		return nil, fmt.Errorf("screenshot %s delivery completed without a verified response", screenshotID)
	}
	return verifiedResp, nil
}

func reportSubscriptionReviewScreenshotNotConfigured(d *shared.Deps, commandName, app, subscriptionID string) error {
	safeID := asc.SanitizeTerminalText(subscriptionID)
	fmt.Fprintf(d.IO.ErrOut, "Subscription %s has no App Store review screenshot yet; upload one with: asc subscriptions review screenshots create %s--subscription-id %s --file \"./screenshot.png\"\n", safeID, subscriptionAppArg(app), safeID)
	return shared.NewNotConfiguredReportedError(
		fmt.Errorf("%s: subscription %q has no App Store review screenshot", commandName, subscriptionID),
		"This subscription has no App Store review screenshot yet. Upload one with asc subscriptions review screenshots create --app APP_ID --subscription-id SUBSCRIPTION_ID --file SCREENSHOT_PATH.",
	)
}
