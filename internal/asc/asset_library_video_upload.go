package asc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"
)

type creativeVideoPlacementReadinessKey struct{}

// WithCreativeVideoPlacementReadiness permits an explicitly null download URI
// for creative assignment after media validation and complete, observable poster
// processing. Standalone uploads retain their URI-based readiness contract.
func WithCreativeVideoPlacementReadiness(ctx context.Context) context.Context {
	return context.WithValue(ctx, creativeVideoPlacementReadinessKey{}, true)
}

type assetLibraryVideoNoWaitKey struct{}

// WithAssetLibraryVideoNoWait skips processing polling after the video upload
// is committed.
func WithAssetLibraryVideoNoWait(ctx context.Context) context.Context {
	return context.WithValue(ctx, assetLibraryVideoNoWaitKey{}, true)
}

// ErrAssetLibraryVideoCommitNotConfirmed reports a --no-wait upload whose
// commit App Store Connect has not confirmed yet.
var ErrAssetLibraryVideoCommitNotConfirmed = errors.New("upload commit not confirmed")

type assetLibraryVideoUploadResponse struct {
	Data struct {
		ID         string `json:"id"`
		Type       string `json:"type"`
		Attributes struct {
			State                string            `json:"state"`
			SpecID               string            `json:"specId"`
			UploadOperations     []UploadOperation `json:"uploadOperations"`
			VideoAsset           json.RawMessage   `json:"videoAsset"`
			PreviewFrameTimeCode string            `json:"previewFrameTimeCode"`
			PreviewFrameImage    *struct {
				Image *struct {
					Width  int `json:"width"`
					Height int `json:"height"`
				} `json:"image"`
				State *struct {
					State string `json:"state"`
				} `json:"state"`
			} `json:"previewFrameImage"`
		} `json:"attributes"`
	} `json:"data"`
}

// UploadAssetLibraryVideoWithCategory uploads an independently managed video.
// An empty referenceName leaves Apple's default reference name in place. A
// non-empty previewFrameTimeCode also makes readiness wait for that frame.
// Transient failures tolerated during that wait are reported on stderr; nil
// means the process stderr.
func isConfirmedAssetLibraryVideoState(state string) bool {
	switch state {
	case "UPLOAD_COMPLETE",
		"COMPLETE",
		"PREPARE_FOR_SUBMISSION",
		"READY_FOR_REVIEW",
		"WAITING_FOR_REVIEW",
		"IN_REVIEW",
		"ACCEPTED",
		"APPROVED",
		"REJECTED",
		"ARCHIVED":
		return true
	default:
		return false
	}
}

func (c *Client) UploadAssetLibraryVideoWithCategory(ctx context.Context, stderr io.Writer, libraryID, fileName string, file *os.File, fileSize int64, category, referenceName, previewFrameTimeCode string, requestContext RequestContextFunc) (result AssetLibraryVideoUploadResult, err error) {
	defer func() { result.FailedPhase = string(UploadPhaseOf(err)) }()
	placementReadiness, _ := ctx.Value(creativeVideoPlacementReadinessKey{}).(bool)
	placementReadiness = placementReadiness && category == "CREATIVE_ASSETS"
	result = AssetLibraryVideoUploadResult{LibraryID: libraryID, FileName: fileName, FileSize: fileSize, ReferenceName: referenceName, PreviewFrameTimeCode: previewFrameTimeCode, Category: category}
	if category != "CREATIVE_ASSETS" && category != "APP_SCREENSHOTS_AND_PREVIEWS" {
		return result, fmt.Errorf("unsupported asset category %q", category)
	}
	if file == nil {
		return result, fmt.Errorf("video file is required")
	}
	if strings.TrimSpace(libraryID) == "" {
		return result, fmt.Errorf("library ID is required")
	}
	payload := struct {
		Data struct {
			Type       string `json:"type"`
			Attributes struct {
				FileSize             int64  `json:"fileSize"`
				FileName             string `json:"fileName"`
				Category             string `json:"category"`
				ReferenceName        string `json:"referenceName,omitempty"`
				PreviewFrameTimeCode string `json:"previewFrameTimeCode,omitempty"`
			} `json:"attributes"`
			Relationships struct {
				AssetLibrary Relationship `json:"assetLibrary"`
			} `json:"relationships"`
		} `json:"data"`
	}{}
	payload.Data.Type = "appAssetLibraryVideos"
	payload.Data.Attributes.FileSize, payload.Data.Attributes.FileName, payload.Data.Attributes.Category, payload.Data.Attributes.ReferenceName, payload.Data.Attributes.PreviewFrameTimeCode = fileSize, fileName, category, referenceName, previewFrameTimeCode
	payload.Data.Relationships.AssetLibrary.Data = ResourceData{Type: "appAssetLibraries", ID: libraryID}
	body, err := json.Marshal(payload)
	if err != nil {
		return result, err
	}
	request := func(method, path string, body []byte) ([]byte, error) {
		requestCtx, cancel := requestContextFor(ctx, requestContext)
		defer cancel()
		return c.RawRequest(requestCtx, method, path, body)
	}
	raw, err := request("POST", "/v1/appAssetLibraryVideos", body)
	if err != nil {
		return result, WithUploadPhase(UploadPhaseReserve, fmt.Errorf("reserve video: %w", err))
	}
	var reserved assetLibraryVideoUploadResponse
	decodeErr := json.Unmarshal(raw, &reserved)
	result.VideoID = reserved.Data.ID
	result.State = reserved.Data.Attributes.State
	if decodeErr != nil {
		return result, WithUploadPhase(UploadPhaseReserve, fmt.Errorf("parse video reservation: %w", decodeErr))
	}
	if result.VideoID == "" || reserved.Data.Type != "appAssetLibraryVideos" {
		return result, WithUploadPhase(UploadPhaseReserve, fmt.Errorf("video reservation missing video resource identity"))
	}
	if err := recordAssetLibraryCheckpoint(ctx, AssetLibraryCheckpointReserved, result.VideoID, reserved.Data.Type); err != nil {
		return result, WithUploadPhase(UploadPhaseReserve, err)
	}
	if err := c.UploadAssetFromFile(ctx, file, fileSize, reserved.Data.Attributes.UploadOperations); err != nil {
		return result, WithUploadPhase(UploadPhaseTransfer, fmt.Errorf("transfer video %s: %w", result.VideoID, err))
	}
	if err := recordAssetLibraryCheckpoint(ctx, AssetLibraryCheckpointTransferred, result.VideoID, reserved.Data.Type); err != nil {
		return result, WithUploadPhase(UploadPhaseTransfer, err)
	}
	path := "/v1/appAssetLibraryVideos/" + url.PathEscape(result.VideoID)
	commit := struct {
		Data struct {
			Type       string `json:"type"`
			ID         string `json:"id"`
			Attributes struct {
				Uploaded bool `json:"uploaded"`
			} `json:"attributes"`
		} `json:"data"`
	}{}
	commit.Data.Type, commit.Data.ID, commit.Data.Attributes.Uploaded = "appAssetLibraryVideos", result.VideoID, true
	body, err = json.Marshal(commit)
	if err != nil {
		return result, err
	}
	raw, err = request("PATCH", path, body)
	var commitErr error
	if err != nil {
		commitErr = WithUploadPhase(UploadPhaseCommit, fmt.Errorf("commit video %s: %w", result.VideoID, err))
		if !UploadCommitMayHaveApplied(ctx, err) {
			return result, commitErr
		}
		var getErr error
		raw, getErr = request("GET", path, nil)
		if getErr != nil {
			ctxErr := ctx.Err()
			if ctxErr != nil || errors.Is(getErr, context.Canceled) || errors.Is(getErr, context.DeadlineExceeded) {
				joined := []error{
					fmt.Errorf("commit video %s: %w", result.VideoID, err),
					fmt.Errorf("confirm video %s commit: %w", result.VideoID, getErr),
				}
				if ctxErr != nil && !errors.Is(getErr, ctxErr) {
					joined = append(joined, ctxErr)
				}
				return result, WithUploadPhase(UploadPhaseCommit, errors.Join(joined...))
			}
			return result, commitErr
		}
	}
	var committed assetLibraryVideoUploadResponse
	commitDecodeErr := json.Unmarshal(raw, &committed)
	if commitErr != nil {
		if commitDecodeErr != nil || committed.Data.ID != result.VideoID || committed.Data.Type != "appAssetLibraryVideos" {
			return result, commitErr
		}
		state := committed.Data.Attributes.State
		if state == "FAILED" {
			result.State = state
			if committed.Data.Attributes.SpecID != "" {
				result.SpecID = committed.Data.Attributes.SpecID
			}
			result.Uploaded = true
			return result, WithUploadPhase(UploadPhaseProcessing, fmt.Errorf("video %s processing reached FAILED", result.VideoID))
		}
		if !isConfirmedAssetLibraryVideoState(state) {
			return result, commitErr
		}
		result.State = state
		if committed.Data.Attributes.SpecID != "" {
			result.SpecID = committed.Data.Attributes.SpecID
		}
	} else if commitDecodeErr == nil {
		if committed.Data.Attributes.State != "" {
			result.State = committed.Data.Attributes.State
		}
		if committed.Data.Attributes.SpecID != "" {
			result.SpecID = committed.Data.Attributes.SpecID
		}
	}
	if noWait, _ := ctx.Value(assetLibraryVideoNoWaitKey{}).(bool); noWait {
		if commitDecodeErr != nil {
			return result, WithUploadPhase(UploadPhaseCommit, fmt.Errorf("parse video commit %s: %w", result.VideoID, commitDecodeErr))
		}
		if committed.Data.ID != result.VideoID || committed.Data.Type != "appAssetLibraryVideos" {
			return result, WithUploadPhase(UploadPhaseCommit, fmt.Errorf("commit response does not identify reserved video %s", result.VideoID))
		}
		committedState := committed.Data.Attributes.State
		frameState := ""
		if committed.Data.Attributes.PreviewFrameImage != nil && committed.Data.Attributes.PreviewFrameImage.State != nil {
			frameState = committed.Data.Attributes.PreviewFrameImage.State.State
		}
		if committedState == "" {
			getRaw, err := request("GET", path, nil)
			if err != nil {
				return result, WithUploadPhase(UploadPhaseCommit, fmt.Errorf("confirm video %s commit: %w", result.VideoID, err))
			}
			var current assetLibraryVideoUploadResponse
			if err := json.Unmarshal(getRaw, &current); err != nil {
				return result, WithUploadPhase(UploadPhaseCommit, fmt.Errorf("parse video commit confirmation %s: %w", result.VideoID, err))
			}
			if current.Data.ID != result.VideoID || current.Data.Type != "appAssetLibraryVideos" {
				return result, WithUploadPhase(UploadPhaseCommit, fmt.Errorf("commit confirmation does not identify reserved video %s", result.VideoID))
			}
			committedState = current.Data.Attributes.State
			if current.Data.Attributes.SpecID != "" {
				result.SpecID = current.Data.Attributes.SpecID
			}
			if current.Data.Attributes.PreviewFrameImage != nil && current.Data.Attributes.PreviewFrameImage.State != nil {
				frameState = current.Data.Attributes.PreviewFrameImage.State.State
			}
		}
		if committedState == "" || committedState == "AWAITING_UPLOAD" {
			return result, WithUploadPhase(UploadPhaseCommit, fmt.Errorf("video %s %w (state %q)", result.VideoID, ErrAssetLibraryVideoCommitNotConfirmed, committedState))
		}
		result.Uploaded = true
		result.State = committedState
		if result.State == "FAILED" {
			return result, WithUploadPhase(UploadPhaseProcessing, fmt.Errorf("video %s processing reached FAILED", result.VideoID))
		}
		if previewFrameTimeCode != "" && frameState == "FAILED" {
			return result, WithUploadPhase(UploadPhaseProcessing, fmt.Errorf("video %s preview frame reached FAILED", result.VideoID))
		}
		return result, nil
	}
	result.Uploaded = true
	evaluateVideoObservation := func(current assetLibraryVideoUploadResponse) (bool, error) {
		attrs := current.Data.Attributes
		result.State, result.SpecID = attrs.State, attrs.SpecID
		if attrs.State == "FAILED" {
			return false, fmt.Errorf("video processing reached FAILED")
		}
		width, height := 0, 0
		if attrs.PreviewFrameImage != nil && attrs.PreviewFrameImage.Image != nil {
			width, height = attrs.PreviewFrameImage.Image.Width, attrs.PreviewFrameImage.Image.Height
		}
		result.Width, result.Height = width, height
		frameState := ""
		if attrs.PreviewFrameImage != nil && attrs.PreviewFrameImage.State != nil {
			frameState = attrs.PreviewFrameImage.State.State
		}
		if (previewFrameTimeCode != "" || placementReadiness) && frameState == "FAILED" {
			return false, fmt.Errorf("video preview frame reached FAILED")
		}
		var mediaURL string
		explicitNull := bytes.Equal(bytes.TrimSpace(attrs.VideoAsset), []byte("null"))
		if len(attrs.VideoAsset) > 0 && !explicitNull {
			if err := json.Unmarshal(attrs.VideoAsset, &mediaURL); err != nil {
				return false, fmt.Errorf("parse processed video URI: %w", err)
			}
		}
		videoURL, parseErr := url.Parse(mediaURL)
		videoAvailable := parseErr == nil && videoURL.Host != "" && (videoURL.Scheme == "https" || videoURL.Scheme == "http")
		frameReady := previewFrameTimeCode == "" || frameState == "COMPLETE"
		if frameState == "COMPLETE" && previewFrameTimeCode != "" && attrs.PreviewFrameTimeCode != "" && attrs.PreviewFrameTimeCode != previewFrameTimeCode {
			return false, fmt.Errorf("processed video has poster frame %s instead of the requested %s", attrs.PreviewFrameTimeCode, previewFrameTimeCode)
		}
		if placementReadiness {
			if attrs.State == "PREPARE_FOR_SUBMISSION" && attrs.SpecID != "" && frameState == "COMPLETE" {
				if attrs.PreviewFrameTimeCode == "" {
					return false, fmt.Errorf("processed video poster identity is unavailable")
				}
			}
			frameReady = frameState == "COMPLETE" && width > 0 && height > 0 && attrs.PreviewFrameTimeCode != ""
			videoAvailable = videoAvailable || explicitNull
		}
		result.Ready = attrs.State == "PREPARE_FOR_SUBMISSION" && attrs.SpecID != "" && videoAvailable && frameReady
		return result.Ready, nil
	}
	if commitErr != nil {
		ready, evalErr := evaluateVideoObservation(committed)
		if evalErr != nil {
			return result, WithUploadPhase(UploadPhaseProcessing, fmt.Errorf("wait for video %s processing (state %q): %w", result.VideoID, result.State, evalErr))
		}
		if ready {
			return result, nil
		}
	}
	notice := stderr
	if notice == nil {
		notice = os.Stderr
	}
	fmt.Fprintf(notice, "Video %s uploaded; waiting for App Store Connect processing, which commonly takes 10 to 15 minutes.\n", result.VideoID)
	if commitErr != nil {
		timer := time.NewTimer(MediaPollInterval(ctx, 1))
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, WithUploadPhase(UploadPhaseProcessing, fmt.Errorf("wait for video %s processing (state %q): %w", result.VideoID, result.State, ctx.Err()))
		case <-timer.C:
		}
	}
	_, err = PollMediaUntil(ctx, func(context.Context) (struct{}, bool, error) {
		raw, err := request("GET", path, nil)
		if err != nil {
			return struct{}{}, false, err
		}
		var current assetLibraryVideoUploadResponse
		if err := json.Unmarshal(raw, &current); err != nil {
			return struct{}{}, false, fmt.Errorf("parse processed video: %w", err)
		}
		if current.Data.ID != result.VideoID || current.Data.Type != "appAssetLibraryVideos" {
			return struct{}{}, false, fmt.Errorf("processing response does not identify reserved video")
		}
		ready, err := evaluateVideoObservation(current)
		return struct{}{}, ready, err
	}, PollOptions{Tolerate: IsTransientWaitError, Stderr: stderr})
	if err != nil {
		return result, WithUploadPhase(UploadPhaseProcessing, fmt.Errorf("wait for video %s processing (state %q): %w", result.VideoID, result.State, err))
	}
	return result, nil
}
