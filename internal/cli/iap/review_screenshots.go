package iap

import (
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

// newIAPReviewScreenshotsCommand returns the review screenshots command group.
func newIAPReviewScreenshotsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "review-screenshots",
		ShortUsage: "asc iap review-screenshots <subcommand> [flags]",
		ShortHelp:  "Manage in-app purchase review screenshots.",
		LongHelp: `Manage in-app purchase review screenshots.

Examples:
  asc iap review-screenshots view --iap-id "IAP_ID"
  asc iap review-screenshots create --iap-id "IAP_ID" --file "./review.png"
  asc iap review-screenshots create --iap-id "IAP_ID" --file "./review.png" --replace --confirm
  asc iap review-screenshots update --screenshot-id "SHOT_ID" --uploaded true --checksum "HASH"
  asc iap review-screenshots delete --screenshot-id "SHOT_ID" --confirm`,
	},
		newIAPReviewScreenshotsGetCommand(d),
		newIAPReviewScreenshotsCreateCommand(d),
		newIAPReviewScreenshotsUpdateCommand(d),
		newIAPReviewScreenshotsDeleteCommand(d),
	)
}

// newIAPReviewScreenshotsGetCommand returns the review screenshots get subcommand.
func newIAPReviewScreenshotsGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("review-screenshots view", flag.ExitOnError)

	iapID := shared.BindResourceIDFlag(fs, "iap-id", "inAppPurchases", "In-app purchase ID, product ID, or exact current name")
	appID := addIAPLookupAppFlag(fs)
	screenshotID := shared.BindResourceIDFlag(fs, "screenshot-id", "inAppPurchaseAppStoreReviewScreenshots", "Review screenshot ID")
	iapFields := fs.String("iap-fields", "", "fields[inAppPurchases] for the included in-app purchase (comma-separated)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc iap review-screenshots view --iap-id \"IAP_ID\"",
		ShortHelp:  "View an in-app purchase review screenshot.",
		LongHelp: `View an in-app purchase review screenshot.

Examples:
  asc iap review-screenshots view --iap-id "IAP_ID"
  asc iap review-screenshots view --screenshot-id "SHOT_ID"

With both --iap-id and --screenshot-id, the command fails when the screenshot
is not the in-app purchase's current one.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			iapValue := strings.TrimSpace(*iapID)
			screenshotValue := strings.TrimSpace(*screenshotID)
			if iapValue == "" && screenshotValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --iap-id or --screenshot-id is required")
				return shared.MissingRequiredUsageError("")
			}
			fieldValues, err := shared.NormalizeSelection(*iapFields, iapVersionIAPFields, "--iap-fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap review-screenshots view: %w", err))
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap review-screenshots view: %w", err)
			}

			if screenshotValue != "" && iapValue == "" {
				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				resp, err := client.GetInAppPurchaseAppStoreReviewScreenshot(requestCtx, screenshotValue, asc.WithIAPReviewScreenshotIAPFields(fieldValues))
				if err != nil {
					return shared.WithNotFoundRecovery(fmt.Errorf("iap review-screenshots view: failed to fetch: %w", err), "--screenshot-id", "Find the in-app purchase's current review screenshot with asc iap review-screenshots view --iap-id IAP_ID and use its data.id.")
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			typedID := iapValue
			iapValue, err = resolveIAPReadIDWithTimeout(ctx, d, client, *appID, typedID)
			if err != nil {
				return err
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetInAppPurchaseAppStoreReviewScreenshotForIAP(requestCtx, iapValue, asc.WithIAPReviewScreenshotIAPFields(fieldValues))
			if err != nil {
				return shared.WithNotFoundRecovery(fmt.Errorf("iap review-screenshots view: failed to fetch: %w", err), "--iap-id", iapIDNotFoundHint)
			}
			if screenshotValue != "" && strings.TrimSpace(resp.Data.ID) != screenshotValue {
				const hint = "Read the in-app purchase's current review screenshot with asc iap review-screenshots view --iap-id IAP_ID, or read the screenshot alone with asc iap review-screenshots view --screenshot-id SCREENSHOT_ID."
				mismatch := shared.NewErrorWithCause(fmt.Errorf("iap review-screenshots view: screenshot %s is not the review screenshot of in-app purchase %s", screenshotValue, iapValue), asc.ErrNotFound)
				return shared.WithDiagnostic(shared.WithRecoveryHints(mismatch, hint, hint), shared.DiagnosticResourceNotFound, "--screenshot-id")
			}
			if strings.TrimSpace(resp.Data.ID) == "" {
				safeID := asc.SanitizeTerminalText(iapValue)
				appArg := iapAppArg(d.ResolveAppSelector(*appID).SuggestedWriteApp(typedID))
				fmt.Fprintf(d.IO.ErrOut, "In-app purchase %s has no review screenshot yet; upload one with: asc iap review-screenshots create %s--iap-id %s --file \"./screenshot.png\"\n", safeID, appArg, safeID)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newIAPReviewScreenshotsCreateCommand returns the review screenshots create subcommand.
func newIAPReviewScreenshotsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("review-screenshots create", flag.ExitOnError)

	iapID := shared.BindResourceIDFlag(fs, "iap-id", "inAppPurchases", "In-app purchase ID, product ID, or exact current name")
	appID := addIAPLookupAppFlag(fs)
	filePath := fs.String("file", "", "Path to screenshot file")
	replace := fs.Bool("replace", false, "Delete a different existing review screenshot first (requires --confirm)")
	confirm := fs.Bool("confirm", false, "Confirm the deletion performed by --replace (required with --replace)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc iap review-screenshots create --iap-id \"IAP_ID\" --file \"./review.png\"",
		ShortHelp:  "Upload an in-app purchase review screenshot.",
		LongHelp: `Upload an in-app purchase review screenshot.

The screenshot shows App Review what is being sold. It is used for review only
and is not displayed on the App Store. The promotional image that customers can
see is a different picture; upload that with
asc iap versions images create.

The file must be a PNG or JPEG named .png, .jpg, or .jpeg; any other file,
and an image far below the App Store screenshot sizes of its shape, is
rejected before anything is uploaded. The command also warns, and still
uploads, when the size matches no documented App Store screenshot size (such
as 1290x2796 for iPhone), the image has an alpha channel, or the image data
does not fully decode. App Store Connect may still reject such an image at
delivery; if it does, delete the failed screenshot and upload a corrected file:
  asc iap review-screenshots delete --screenshot-id "SHOT_ID" --confirm

An in-app purchase has one review screenshot. --replace --confirm checks the
file, deletes an existing screenshot that differs from it, and uploads the file.
A file with transparent pixels is refused before the deletion.
Nothing changes when the same screenshot is already there.

Examples:
  asc iap review-screenshots create --iap-id "IAP_ID" --file "./review.png"
  asc iap review-screenshots create --iap-id "IAP_ID" --file "./review.png" --replace --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) (runErr error) {
			iapValue := strings.TrimSpace(*iapID)
			if iapValue == "" {
				return d.RequiredFlag("--iap-id")
			}
			pathValue := strings.TrimSpace(*filePath)
			if pathValue == "" {
				return d.RequiredFlag("--file")
			}
			if err := d.RequireReviewScreenshotReplaceConfirm(*replace, *confirm); err != nil {
				return err
			}

			file, info, err := shared.OpenValidatedImageFile(pathValue)
			if err != nil {
				return shared.ClassifyLocalFileError(fmt.Errorf("iap review-screenshots create: %w", err), "--file", "")
			}
			defer file.Close()
			snapshot, cleanupSnapshot, err := shared.SnapshotImageFile(file, info.Size())
			if err != nil {
				return fmt.Errorf("iap review-screenshots create: %w", err)
			}
			defer cleanupSnapshot()
			if err := d.PreflightReviewScreenshot(pathValue, snapshot, info.Size()); err != nil {
				return d.ReviewScreenshotUsageError("--file", "iap review-screenshots create: "+err.Error())
			}

			checksum, err := asc.ComputeChecksumFromReader(snapshot, asc.ChecksumAlgorithmMD5)
			if err != nil {
				return fmt.Errorf("iap review-screenshots create: %w", err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap review-screenshots create: %w", err)
			}

			iapValue, err = resolveIAPLookupIDWithTimeout(ctx, d, client, *appID, iapValue)
			if err != nil {
				return err
			}

			if *replace {
				current, deletedID, err := deleteOtherIAPReviewScreenshot(ctx, d, client, iapValue, snapshot, info.Size(), checksum.Hash)
				if err != nil {
					return fmt.Errorf("iap review-screenshots create: %w", err)
				}
				if current != nil {
					return d.PrintOutput(current, *output.Output, *output.Pretty)
				}
				defer func() {
					if runErr != nil && deletedID != "" {
						runErr = d.AfterDeletedReviewScreenshot(deletedID, runErr)
					}
				}()
			}

			requestCtx, cancel := contextWithAssetUploadTimeout(ctx, d)
			defer cancel()

			resp, err := client.CreateInAppPurchaseAppStoreReviewScreenshot(requestCtx, iapValue, info.Name(), info.Size())
			if err != nil {
				wrappedErr := markAssetUploadDeadline(requestCtx, fmt.Errorf("iap review-screenshots create: failed to create: %w", err))
				if errors.Is(err, asc.ErrConflict) {
					return diagnoseIAPReviewScreenshotCreateConflict(ctx, d, client, iapValue, pathValue, wrappedErr)
				}
				return wrappedErr
			}
			if resp == nil || len(resp.Data.Attributes.UploadOperations) == 0 {
				return fmt.Errorf("iap review-screenshots create: no upload operations returned")
			}

			if err := asc.UploadAssetFromFile(requestCtx, snapshot, info.Size(), resp.Data.Attributes.UploadOperations); err != nil {
				return markAssetUploadDeadline(requestCtx, fmt.Errorf("iap review-screenshots create: upload failed: %w", err))
			}

			uploaded := true
			if _, err := client.UpdateInAppPurchaseAppStoreReviewScreenshot(requestCtx, resp.Data.ID, asc.InAppPurchaseAppStoreReviewScreenshotUpdateAttributes{
				Uploaded:           &uploaded,
				SourceFileChecksum: &checksum.Hash,
			}); err != nil {
				return markAssetUploadDeadline(requestCtx, fmt.Errorf("iap review-screenshots create: failed to commit upload: %w", err))
			}

			// Verify asset delivery — poll until COMPLETE or FAILED
			screenshotID := resp.Data.ID
			verifyCtx, verifyCancel := contextWithAssetUploadTimeout(ctx, d)
			defer verifyCancel()
			finalResp, verifyErr := waitForIAPReviewScreenshotDelivery(verifyCtx, d, client, screenshotID)
			if verifyErr != nil {
				return shared.ExplainTranslucentReviewScreenshot(fmt.Errorf("iap review-screenshots create: %w", verifyErr), snapshot, info.Size())
			}

			return d.PrintOutput(finalResp, *output.Output, *output.Pretty)
		},
	}
}

// deleteOtherIAPReviewScreenshot deletes the review screenshot of an in-app
// purchase and returns its ID. An uploaded screenshot with the same checksum
// stays and is returned once App Store Connect has processed it.
func deleteOtherIAPReviewScreenshot(ctx context.Context, d *shared.Deps, client *asc.Client, iapID string, file io.ReaderAt, size int64, checksum string) (*asc.InAppPurchaseAppStoreReviewScreenshotResponse, string, error) {
	ctx = asc.WithNoRedirectReads(ctx)
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	current, err := client.GetInAppPurchaseAppStoreReviewScreenshotForIAP(requestCtx, iapID)
	if asc.IsNotFound(err) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("failed to read the current review screenshot: %w", err)
	}
	id := strings.TrimSpace(current.Data.ID)
	if id == "" {
		return nil, "", nil
	}
	attributes := current.Data.Attributes
	state := ""
	if delivery := attributes.AssetDeliveryState; delivery != nil && delivery.State != nil {
		state = *delivery.State
	}
	if strings.EqualFold(attributes.SourceFileChecksum, checksum) && state != "FAILED" {
		if state == "COMPLETE" {
			return current, "", nil
		}
		waitCtx, waitCancel := contextWithAssetUploadTimeout(ctx, d)
		defer waitCancel()
		current, err = waitForIAPReviewScreenshotDelivery(waitCtx, d, client, id)
		if err == nil && !strings.EqualFold(current.Data.Attributes.SourceFileChecksum, checksum) {
			err = shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("review screenshot %q changed while App Store Connect processed it; run the same command again", id)), shared.DiagnosticResourceConflict, "")
		}
		return current, "", err
	}
	if err := shared.CheckReviewScreenshotReplacement(file, size); err != nil {
		return nil, "", err
	}
	if err := deleteIAPReviewScreenshot(requestCtx, client, id); err != nil && !asc.IsNotFound(err) {
		return nil, "", fmt.Errorf("failed to delete the current review screenshot %q: %w", id, err)
	}
	return nil, id, nil
}

// newIAPReviewScreenshotsUpdateCommand returns the review screenshots update subcommand.
func newIAPReviewScreenshotsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("review-screenshots update", flag.ExitOnError)

	screenshotID := shared.BindResourceIDFlag(fs, "screenshot-id", "inAppPurchaseAppStoreReviewScreenshots", "Review screenshot ID")
	checksum := fs.String("checksum", "", "Source file checksum (MD5)")
	var uploaded shared.OptionalBool
	fs.Var(&uploaded, "uploaded", "Mark upload complete: true or false")
	filePath := fs.String("file", "", "Path to screenshot file; resumes an in-progress upload")
	confirm := fs.Bool("confirm", false, "Accepted with --file; has no effect because update never replaces or deletes a completed screenshot")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc iap review-screenshots update [flags]",
		ShortHelp:  "Update an in-app purchase review screenshot.",
		LongHelp: `Update an in-app purchase review screenshot.

--file finishes an upload that was interrupted. To replace a finished
screenshot, use asc iap review-screenshots create --replace --confirm.

Examples:
  asc iap review-screenshots update --screenshot-id "SHOT_ID" --file "./review.png"
  asc iap review-screenshots update --screenshot-id "SHOT_ID" --uploaded true --checksum "HASH"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*screenshotID)
			if id == "" {
				return d.RequiredFlag("--screenshot-id")
			}
			fileProvided := shared.FlagProvided(fs, "file")

			checksumValue := strings.TrimSpace(*checksum)
			if fileProvided {
				if strings.TrimSpace(*filePath) == "" {
					return d.RequiredFlag("--file")
				}
				if checksumValue != "" || uploaded.IsSet() {
					return d.InvalidUsageError("--file cannot be combined with --checksum or --uploaded")
				}
			} else if *confirm {
				return d.UsageError("--confirm can only be used with --file")
			}
			if !fileProvided && checksumValue == "" && !uploaded.IsSet() {
				return d.UpdateFlagRequired(fs, checksum, &uploaded, filePath)
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}

			if fileProvided {
				pathValue := strings.TrimSpace(*filePath)
				file, info, err := shared.OpenValidatedImageFile(pathValue)
				if err != nil {
					return shared.ClassifyLocalFileError(fmt.Errorf("iap review-screenshots update: %w", err), "--file", "")
				}
				defer file.Close()
				snapshot, cleanupSnapshot, err := shared.SnapshotImageFile(file, info.Size())
				if err != nil {
					return fmt.Errorf("iap review-screenshots update: %w", err)
				}
				defer cleanupSnapshot()
				if err := d.PreflightReviewScreenshot(pathValue, snapshot, info.Size()); err != nil {
					return d.ReviewScreenshotUsageError("--file", "iap review-screenshots update: "+err.Error())
				}

				checksum, err := asc.ComputeChecksumFromReader(snapshot, asc.ChecksumAlgorithmMD5)
				if err != nil {
					return fmt.Errorf("iap review-screenshots update: %w", err)
				}

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("iap review-screenshots update: %w", err)
				}

				requestCtx, uploadCancel := contextWithAssetUploadTimeout(ctx, d)
				defer uploadCancel()
				if err := updateIAPReviewScreenshotFromFile(requestCtx, client, id, snapshot, file.Name(), info.Size(), checksum.Hash); err != nil {
					return markAssetUploadDeadline(requestCtx, fmt.Errorf("iap review-screenshots update: %w", err))
				}
				verifyCtx, verifyCancel := contextWithAssetUploadTimeout(ctx, d)
				defer verifyCancel()
				updated, err := waitForIAPReviewScreenshotDelivery(verifyCtx, d, client, id)
				if err != nil {
					return shared.ExplainTranslucentReviewScreenshot(fmt.Errorf("iap review-screenshots update: screenshot %q: %w", id, err), snapshot, info.Size())
				}
				return d.PrintOutput(updated, *output.Output, *output.Pretty)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap review-screenshots update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.InAppPurchaseAppStoreReviewScreenshotUpdateAttributes{}
			if checksumValue != "" {
				attrs.SourceFileChecksum = &checksumValue
			}
			if uploaded.IsSet() {
				value := uploaded.Value()
				attrs.Uploaded = &value
			}

			updated, err := client.UpdateInAppPurchaseAppStoreReviewScreenshot(requestCtx, id, attrs)
			if err != nil {
				return fmt.Errorf("iap review-screenshots update: failed to update: %w", err)
			}

			return d.PrintOutput(updated, *output.Output, *output.Pretty)
		},
	}
}

// updateIAPReviewScreenshotFromFile uploads file into the open reservation and
// commits it. The caller waits for the delivery.
func updateIAPReviewScreenshotFromFile(ctx context.Context, client *asc.Client, screenshotID string, file *os.File, fileName string, fileSize int64, checksum string) error {
	screenshotResp, err := client.GetInAppPurchaseAppStoreReviewScreenshot(ctx, screenshotID, asc.WithIAPReviewScreenshotFields([]string{
		"fileSize",
		"uploadOperations",
		"assetDeliveryState",
		"inAppPurchaseV2",
	}))
	if err != nil {
		return fmt.Errorf("failed to fetch screenshot %q: %w", screenshotID, err)
	}
	if screenshotResp == nil {
		return fmt.Errorf("empty screenshot response for %q", screenshotID)
	}

	uploadOps := screenshotResp.Data.Attributes.UploadOperations
	if len(uploadOps) == 0 {
		return completedIAPReviewScreenshotReplacementError(screenshotID, screenshotResp.Data.Relationships, fileName)
	}
	if screenshotResp.Data.Attributes.FileSize != fileSize {
		return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("file size %d does not match the existing screenshot upload reservation size %d", fileSize, screenshotResp.Data.Attributes.FileSize)), shared.DiagnosticInvalidInput, "--file")
	}

	if err := asc.UploadAssetFromFile(ctx, file, fileSize, uploadOps); err != nil {
		return fmt.Errorf("upload failed for screenshot %q: %w", screenshotID, err)
	}

	uploaded := true
	if _, err := client.UpdateInAppPurchaseAppStoreReviewScreenshot(ctx, screenshotID, asc.InAppPurchaseAppStoreReviewScreenshotUpdateAttributes{
		Uploaded:           &uploaded,
		SourceFileChecksum: &checksum,
	}); err != nil {
		return fmt.Errorf("failed to commit screenshot %q: %w", screenshotID, err)
	}

	return nil
}

func completedIAPReviewScreenshotReplacementError(screenshotID string, relationships json.RawMessage, fileName string) error {
	iapID := "IAP_ID"
	if relationshipID, err := relationshipResourceID(relationships, "inAppPurchaseV2"); err == nil {
		iapID = relationshipID
	}
	deleteCommand, createCommand := completedIAPReviewScreenshotReplacementCommands(screenshotID, iapID, fileName)
	manual := fmt.Sprintf("App Store Connect does not support replacing completed screenshot %s through update; run %s, then %s", shellQuotedRemediationArgument(screenshotID, "SCREENSHOT_ID"), deleteCommand, createCommand)
	return shared.WithDiagnostic(shared.NewValidationError(shared.NewErrorWithCause(fmt.Errorf("%s", manual), asc.ErrConflict)), shared.DiagnosticResourceConflict, "--screenshot-id")
}

func completedIAPReviewScreenshotReplacementCommands(screenshotID, iapID, fileName string) (string, string) {
	return fmt.Sprintf(
			"asc iap review-screenshots delete --screenshot-id %s --confirm",
			shellQuotedRemediationArgument(screenshotID, "SCREENSHOT_ID"),
		), fmt.Sprintf(
			"asc iap review-screenshots create --iap-id %s --file %s",
			shellQuotedRemediationArgument(iapID, "IAP_ID"),
			shellQuotedRemediationArgument(fileName, "FILE_PATH"),
		)
}

func shellQuotedRemediationArgument(value, placeholder string) string {
	if quoted, ok := shared.ShellQuote(value); ok {
		return quoted
	}
	return placeholder
}

// newIAPReviewScreenshotsDeleteCommand returns the review screenshots delete subcommand.
func newIAPReviewScreenshotsDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:        d,
		FlagSetName: "review-screenshots delete",
		Name:        "delete",
		ShortUsage:  "asc iap review-screenshots delete --screenshot-id \"SHOT_ID\" --confirm",
		ShortHelp:   "Delete an in-app purchase review screenshot.",
		LongHelp: `Delete an in-app purchase review screenshot.

Examples:
  asc iap review-screenshots delete --screenshot-id "SHOT_ID" --confirm`,
		IDFlag:  "screenshot-id",
		IDUsage: "Review screenshot ID",
		IDType:  "inAppPurchaseAppStoreReviewScreenshots",
		Delete:  deleteIAPReviewScreenshot,
		Result: func(id string) any {
			return &asc.AssetDeleteResult{ID: id, Deleted: true}
		},
	})
}

func deleteIAPReviewScreenshot(ctx context.Context, client *asc.Client, id string) error {
	err := client.DeleteInAppPurchaseAppStoreReviewScreenshot(ctx, id)
	if apiErr, ok := errors.AsType[*asc.APIError](err); ok && slices.Contains(apiErr.AllCodes, "ENTITY_ERROR.MEDIA_ASSET_DELETE_NOT_ALLOWED") {
		return iapReviewScreenshotDeleteRefused(ctx, client, id, err)
	}
	return err
}

const (
	iapReviewScreenshotDeleteRefusedHint         shared.JSONHint = "App Store Connect refused to delete the review screenshot of in-app purchase IAP_ID, which is in state STATE, so the existing screenshot cannot be replaced in that state. Retrying the delete, or uploading a different file with asc iap review-screenshots create, fails the same way; check the in-app purchase's state with asc iap view --id IAP_ID and retry after it changes."
	iapReviewScreenshotDeleteRefusedFallbackHint shared.JSONHint = "App Store Connect refused to delete this review screenshot, so it cannot be replaced while its in-app purchase stays in its current state. Retrying the delete, or uploading a different file with asc iap review-screenshots create, fails the same way; check the in-app purchase's state with asc iap view --id IAP_ID and retry after it changes."
)

// iapReviewScreenshotDeleteRefused names the owning in-app purchase's state,
// read best-effort, in the next step for Apple's delete refusal.
func iapReviewScreenshotDeleteRefused(ctx context.Context, client *asc.Client, screenshotID string, err error) error {
	resp, readErr := client.GetInAppPurchaseAppStoreReviewScreenshot(ctx, screenshotID, asc.WithIAPReviewScreenshotIAPFields([]string{"state"}))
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
				if item.Type == "inAppPurchases" && strings.TrimSpace(item.ID) != "" && strings.TrimSpace(item.Attributes.State) != "" {
					return shared.WithRecoveryTemplate(err, iapReviewScreenshotDeleteRefusedHint, "IAP_ID", item.ID, "STATE", item.Attributes.State)
				}
			}
		}
	}
	return shared.WithRecoveryHints(err, string(iapReviewScreenshotDeleteRefusedFallbackHint), iapReviewScreenshotDeleteRefusedFallbackHint)
}

// waitForIAPReviewScreenshotDelivery polls until the screenshot reaches
// a terminal delivery state and returns the successful response for output.
func waitForIAPReviewScreenshotDelivery(ctx context.Context, d *shared.Deps, client *asc.Client, screenshotID string) (*asc.InAppPurchaseAppStoreReviewScreenshotResponse, error) {
	var verifiedResp *asc.InAppPurchaseAppStoreReviewScreenshotResponse
	lastState := ""
	_, err := asc.PollMediaUntil(ctx, func(ctx context.Context) (struct{}, bool, error) {
		resp, err := shared.RetryReadWithFreshTimeoutWith(ctx, d, func(requestCtx context.Context) (*asc.InAppPurchaseAppStoreReviewScreenshotResponse, error) {
			return client.GetInAppPurchaseAppStoreReviewScreenshot(requestCtx, screenshotID)
		})
		if err != nil {
			return struct{}{}, false, err
		}
		state := resp.Data.Attributes.AssetDeliveryState
		if state != nil && state.State != nil {
			lastState = strings.ToUpper(*state.State)
			switch lastState {
			case "COMPLETE":
				verifiedResp = resp
				return struct{}{}, true, nil
			case "FAILED":
				return struct{}{}, false, shared.ReviewScreenshotDeliveryError("asc iap review-screenshots", screenshotID, state.Errors)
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
			quotedID := shellQuotedRemediationArgument(screenshotID, "SCREENSHOT_ID")
			return nil, shared.MediaDeliveryTimeout(asc.MarkUploadDeadline(fmt.Errorf("timed out waiting for screenshot %s delivery%s: %w; the screenshot was uploaded and App Store Connect may still finish processing it; check status with `asc iap review-screenshots view --screenshot-id %s --output json`", screenshotID, stateDetail, err, quotedID)), lastState)
		}
		return nil, err
	}
	if verifiedResp == nil {
		return nil, fmt.Errorf("screenshot %s delivery completed without a verified response", screenshotID)
	}
	return verifiedResp, nil
}

func diagnoseIAPReviewScreenshotCreateConflict(ctx context.Context, d *shared.Deps, client *asc.Client, iapID, filePath string, wrappedErr error) error {
	if ctx.Err() != nil {
		return wrappedErr
	}
	readCtx, cancel := d.Timeout(ctx)
	defer cancel()

	existingResp, readErr := client.GetInAppPurchaseAppStoreReviewScreenshotForIAP(readCtx, iapID)
	if readErr == nil && existingResp != nil && strings.TrimSpace(existingResp.Data.ID) != "" {
		existingID := strings.TrimSpace(existingResp.Data.ID)
		stateNote := ""
		if state := existingResp.Data.Attributes.AssetDeliveryState; state != nil && state.State != nil {
			if trimmedState := strings.TrimSpace(*state.State); trimmedState != "" {
				stateNote = " (state " + trimmedState + ")"
			}
		}
		viewCmd := fmt.Sprintf("asc iap review-screenshots view --iap-id %s", shellQuotedRemediationArgument(iapID, "IAP_ID"))
		deleteCmd, createCmd := completedIAPReviewScreenshotReplacementCommands(existingID, iapID, filePath)
		hint := fmt.Sprintf(
			"An in-app purchase can have only one review screenshot, and screenshot %s%s already exists. Inspect it with %s, or delete and recreate it: %s, then %s.",
			shellQuotedRemediationArgument(existingID, "SCREENSHOT_ID"),
			stateNote,
			viewCmd,
			deleteCmd,
			createCmd,
		)
		return &shared.HintedError{Err: wrappedErr, Hint: hint}
	}
	if readErr != nil && !asc.IsNotFound(readErr) {
		return wrappedErr
	}

	iapResp, iapErr := client.GetInAppPurchaseV2(readCtx, iapID)
	if iapErr == nil && iapResp != nil && strings.TrimSpace(iapResp.Data.Attributes.State) != "" {
		state := strings.TrimSpace(iapResp.Data.Attributes.State)
		viewCmd := fmt.Sprintf("asc iap view --iap-id %s", shellQuotedRemediationArgument(iapID, "IAP_ID"))
		hint := fmt.Sprintf(
			"In-app purchase %s has no review screenshot and is in state %s; App Store Connect may not accept a new review screenshot in this state. Inspect it with %s.",
			shellQuotedRemediationArgument(iapID, "IAP_ID"),
			state,
			viewCmd,
		)
		return &shared.HintedError{Err: wrappedErr, Hint: hint}
	}
	return wrappedErr
}
