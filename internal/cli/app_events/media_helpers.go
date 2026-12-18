package app_events

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const appEventAssetPollInterval = 2 * time.Second

func waitForAppEventScreenshotDelivery(ctx context.Context, d *shared.Deps, client *asc.Client, screenshotID string) (*asc.AppEventScreenshotResponse, error) {
	var lastResp *asc.AppEventScreenshotResponse
	var lastState string
	for {
		resp, err := client.GetAppEventScreenshot(ctx, screenshotID)
		if err != nil {
			return lastResp, shared.MediaDeliveryTimeout(err, lastState)
		}
		lastResp = resp

		state, errors := resolveAppEventAssetState(resp.Data.Attributes.AssetDeliveryState)
		if state != "" {
			lastState = state
			switch state {
			case "COMPLETE":
				return resp, nil
			case "FAILED":
				return resp, appEventDeliveryFailedError("asset", screenshotID, errors, "asc app-events screenshots delete --screenshot-id")
			}
		}

		select {
		case <-ctx.Done():
			return lastResp, shared.MediaDeliveryTimeout(fmt.Errorf("timed out waiting for asset %s delivery: %w", screenshotID, ctx.Err()), lastState)
		case <-d.After(appEventAssetPollInterval):
		}
	}
}

func waitForAppEventVideoClipDelivery(ctx context.Context, d *shared.Deps, client *asc.Client, clipID string) (*asc.AppEventVideoClipResponse, error) {
	var lastResp *asc.AppEventVideoClipResponse
	var lastState string
	for {
		resp, err := client.GetAppEventVideoClip(ctx, clipID)
		if err != nil {
			return lastResp, shared.MediaDeliveryTimeout(err, lastState)
		}
		lastResp = resp

		state, errors := resolveAppEventVideoState(resp.Data.Attributes)
		if state != "" {
			lastState = state
			switch state {
			case "COMPLETE":
				return resp, nil
			case "FAILED":
				return resp, appEventDeliveryFailedError("video clip", clipID, errors, "asc app-events video-clips delete --clip-id")
			}
		}

		select {
		case <-ctx.Done():
			return lastResp, shared.MediaDeliveryTimeout(fmt.Errorf("timed out waiting for video clip %s delivery: %w", clipID, ctx.Err()), lastState)
		case <-d.After(appEventAssetPollInterval):
		}
	}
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

// appEventDeliveryFailedError reports media that App Store Connect could not
// process. The failed asset stays attached to the localization, and a new
// upload of the same asset type is refused until it is deleted.
func appEventDeliveryFailedError(kind, id string, details []asc.StateDetail, deleteCommand string) error {
	err := fmt.Errorf("%s %s delivery failed: %s; delete it with %s %q --confirm, then upload a corrected file", kind, id, formatAppEventStateErrors(details), deleteCommand, id)
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticFileInvalidFormat, "--path")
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
