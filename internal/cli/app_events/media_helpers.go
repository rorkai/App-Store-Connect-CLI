package app_events

import (
	"context"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const (
	appEventScreenshotDeleteCommand = "asc app-events screenshots delete --screenshot-id"
	appEventVideoClipDeleteCommand  = "asc app-events video-clips delete --clip-id"
)

func waitForAppEventScreenshotDelivery(ctx context.Context, d *shared.Deps, client *asc.Client, screenshotID string) (*asc.AppEventScreenshotResponse, error) {
	var lastResp *asc.AppEventScreenshotResponse
	var lastState string
	_, err := asc.PollMediaUntil(ctx, func(ctx context.Context) (struct{}, bool, error) {
		resp, err := client.GetAppEventScreenshot(ctx, screenshotID)
		if err != nil {
			return struct{}{}, false, err
		}
		lastResp = resp

		state, errors := resolveAppEventAssetState(resp.Data.Attributes.AssetDeliveryState)
		if state != "" {
			lastState = state
		}
		if state == "FAILED" {
			return struct{}{}, false, appEventDeliveryFailedError("asset", screenshotID, errors, appEventScreenshotDeleteCommand)
		}
		return struct{}{}, state == "COMPLETE", nil
	}, asc.PollOptions{Tolerate: asc.IsTransientWaitError, Stderr: d.IO.ErrOut})
	if ctx.Err() != nil && err != nil {
		err = fmt.Errorf("timed out waiting for asset %s delivery: %w", screenshotID, err)
	}
	if err != nil {
		return lastResp, shared.MediaDeliveryTimeout(err, lastState)
	}
	return lastResp, nil
}

func waitForAppEventVideoClipDelivery(ctx context.Context, d *shared.Deps, client *asc.Client, clipID string) (*asc.AppEventVideoClipResponse, error) {
	var lastResp *asc.AppEventVideoClipResponse
	var lastState string
	_, err := asc.PollMediaUntil(ctx, func(ctx context.Context) (struct{}, bool, error) {
		resp, err := client.GetAppEventVideoClip(ctx, clipID)
		if err != nil {
			return struct{}{}, false, err
		}
		lastResp = resp

		state, errors := resolveAppEventVideoState(resp.Data.Attributes)
		if state != "" {
			lastState = state
		}
		if state == "FAILED" {
			return struct{}{}, false, appEventDeliveryFailedError("video clip", clipID, errors, appEventVideoClipDeleteCommand)
		}
		if state == "COMPLETE" {
			if frame := resp.Data.Attributes.PreviewFrameImage; frame != nil && frame.State != nil && strings.EqualFold(strings.TrimSpace(frame.State.State), "FAILED") {
				return struct{}{}, false, appEventPosterFrameFailedError(clipID, frame.State.Errors)
			}
		}
		return struct{}{}, state == "COMPLETE", nil
	}, asc.PollOptions{Tolerate: asc.IsTransientWaitError, Stderr: d.IO.ErrOut})
	if ctx.Err() != nil && err != nil {
		err = fmt.Errorf("timed out waiting for video clip %s delivery: %w", clipID, err)
	}
	if err != nil {
		return lastResp, shared.MediaDeliveryTimeout(err, lastState)
	}
	return lastResp, nil
}

func resolveAppEventAssetState(state *asc.AppMediaAssetState) (string, []asc.StateDetail) {
	if state == nil || state.State == nil {
		return "", nil
	}
	return strings.ToUpper(strings.TrimSpace(*state.State)), state.Errors
}

func resolveAppEventVideoState(attrs asc.AppEventVideoClipAttributes) (string, []asc.StateDetail) {
	if attrs.VideoDeliveryState != nil && attrs.VideoDeliveryState.State != nil {
		return strings.ToUpper(strings.TrimSpace(*attrs.VideoDeliveryState.State)), attrs.VideoDeliveryState.Errors
	}
	return resolveAppEventAssetState(attrs.AssetDeliveryState)
}

// discardAppEventReservation deletes the reservation of an upload that did not
// finish, because App Store Connect refuses another upload of the same asset
// type while it is attached.
func discardAppEventReservation(ctx context.Context, d *shared.Deps, id, deleteCommand string, remove func(context.Context, string) error, cause error) error {
	deleteCtx, cancel := d.Timeout(context.WithoutCancel(shared.ContextWithoutTimeout(ctx)))
	defer cancel()
	if err := remove(deleteCtx, id); err != nil && !asc.IsNotFound(err) {
		return fmt.Errorf("%w; deleting the reserved upload also failed, delete it with %s %q --confirm before uploading again: %s", cause, deleteCommand, id, err.Error())
	}
	return cause
}

// appEventCommitError handles a failed commit. A commit that may have been
// applied keeps the asset, since it can still be delivered.
func appEventCommitError(ctx context.Context, d *shared.Deps, id, deleteCommand string, remove func(context.Context, string) error, cause error) error {
	if !asc.UploadCommitRefused(ctx, cause) {
		return fmt.Errorf("%w; the upload may still have been accepted, to upload again first delete it with %s %q --confirm", cause, deleteCommand, id)
	}
	return discardAppEventReservation(ctx, d, id, deleteCommand, remove, cause)
}

// appEventDeliveryFailedError reports media that App Store Connect could not
// process. The failed asset stays attached to the localization, and a new
// upload of the same asset type is refused until it is deleted.
func appEventDeliveryFailedError(kind, id string, details []asc.StateDetail, deleteCommand string) error {
	err := fmt.Errorf("%s %s delivery failed: %s; delete it with %s %q --confirm, then upload a corrected file", kind, id, formatAppEventStateErrors(details), deleteCommand, id)
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticFileInvalidFormat, "--path")
}

// appEventPosterFrameFailedError reports a clip whose video was processed but
// whose poster frame was not. App Store Connect does not accept another time
// code for a processed clip.
func appEventPosterFrameFailedError(clipID string, details []asc.StateDetail) error {
	err := fmt.Errorf("video clip %s was delivered, but its poster frame failed: %s; check it with asc app-events video-clips view --clip-id %q --output json, and if the frame is still FAILED, delete the clip with %s %q --confirm and upload it again with another --time-code", clipID, formatAppEventStateErrors(details), clipID, appEventVideoClipDeleteCommand, clipID)
	return shared.WithJSONRecoveryHint(
		shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticFileInvalidFormat, "--time-code"),
		"The video clip was uploaded and stays attached, but its poster frame failed. Find it with asc app-events video-clips list --localization-id LOCALIZATION_ID and check previewFrameImage with asc app-events video-clips view --clip-id CLIP_ID --output json. If the frame is still FAILED, delete the clip with asc app-events video-clips delete --clip-id CLIP_ID --confirm before you upload it again with another --time-code.",
	)
}

func formatAppEventStateErrors(details []asc.StateDetail) string {
	if len(details) == 0 {
		return "unknown error"
	}
	parts := make([]string, 0, len(details))
	for _, item := range details {
		if item.Code != "" && item.Message != "" {
			parts = append(parts, fmt.Sprintf("%s: %s", item.Code, item.Message))
			continue
		}
		if item.Message != "" {
			parts = append(parts, item.Message)
			continue
		}
		if item.Code != "" {
			parts = append(parts, item.Code)
		}
	}
	if len(parts) == 0 {
		return "unknown error"
	}
	return strings.Join(parts, "; ")
}
