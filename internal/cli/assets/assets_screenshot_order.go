package assets

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

type screenshotUploadProgress struct {
	Results          []asc.AssetUploadResultItem
	OrderedIDs       []string
	PendingFiles     []string
	PendingAssets    []screenshotPendingAsset
	CleanupFailures  []screenshotPendingAsset
	FailedFile       string
	Refused          []asc.AssetUploadFailureItem
	PendingDeletions int
}

func uploadScreenshotsToSetFromRootWithOpenedFiles(ctx context.Context, stderr io.Writer, requestContext func(context.Context) (context.Context, context.CancelFunc), client *asc.Client, setID string, files []string, sourceRootPath string, preserveExistingOrder bool, openedFiles openedScreenshotFiles) ([]asc.AssetUploadResultItem, error) {
	orderedIDs := make([]string, 0, len(files))
	if preserveExistingOrder {
		existingIDs, err := GetOrderedAppScreenshotIDs(ctx, client, setID)
		if err != nil {
			return nil, err
		}
		orderedIDs = append(orderedIDs, existingIDs...)
	}

	progress, err := uploadScreenshotsWithOrderStateWithOpenedFiles(ctx, stderr, requestContext, client, setID, orderedIDs, files, sourceRootPath, false, true, openedFiles)
	return progress.Results, err
}

func uploadScreenshotsWithOrderState(ctx context.Context, stderr io.Writer, requestContext func(context.Context) (context.Context, context.CancelFunc), client *asc.Client, setID string, orderedIDs, files []string, sourceRootPath string, syncIfNoNew, syncAfterUpload bool) (screenshotUploadProgress, error) {
	return uploadScreenshotsWithOrderStateWithOpenedFiles(ctx, stderr, requestContext, client, setID, orderedIDs, files, sourceRootPath, syncIfNoNew, syncAfterUpload, nil)
}

func uploadScreenshotsWithOrderStateWithOpenedFiles(ctx context.Context, stderr io.Writer, requestContext func(context.Context) (context.Context, context.CancelFunc), client *asc.Client, setID string, orderedIDs, files []string, sourceRootPath string, syncIfNoNew, syncAfterUpload bool, openedFiles openedScreenshotFiles) (screenshotUploadProgress, error) {
	progress := screenshotUploadProgress{
		Results:    make([]asc.AssetUploadResultItem, 0, len(files)),
		OrderedIDs: append([]string(nil), orderedIDs...),
	}

	concurrency := screenshotUploadConcurrencyFromContext(ctx)
	if concurrency > 1 && len(files) > 1 {
		return uploadScreenshotsConcurrently(ctx, stderr, requestContext, client, setID, progress, files, sourceRootPath, openedFiles, syncIfNoNew, syncAfterUpload, concurrency)
	}

	for idx, filePath := range files {
		var item asc.AssetUploadResultItem
		var pending screenshotPendingAsset
		releaseUploadSlot, err := acquireScreenshotUploadSlot(ctx)
		if err == nil {
			item, pending, err = uploadOneScreenshot(ctx, stderr, client, setID, filePath, sourceRootPath, openedFiles)
		}
		releaseUploadSlot()
		if err != nil {
			progress.PendingFiles = append([]string{filePath}, files[idx+1:]...)
			if strings.TrimSpace(pending.AssetID) != "" {
				progress.PendingAssets = []screenshotPendingAsset{pending}
			}
			progress.FailedFile = filePath
			return progress, err
		}
		progress.Results = append(progress.Results, item)
		progress.OrderedIDs = appendUniqueAssetID(progress.OrderedIDs, item.AssetID)
	}

	if len(progress.OrderedIDs) == 0 {
		return progress, nil
	}
	if len(progress.Results) == 0 && !syncIfNoNew {
		return progress, nil
	}
	if !syncAfterUpload {
		return progress, nil
	}
	if err := SetOrderedAppScreenshots(ctx, client, setID, progress.OrderedIDs); err != nil {
		return progress, err
	}
	return progress, nil
}

func resumeScreenshotsWithOrderStateWithOpenedFiles(ctx context.Context, stderr io.Writer, requestContext func(context.Context) (context.Context, context.CancelFunc), client *asc.Client, setID string, orderedIDs, files []string, pendingAssets []screenshotPendingAsset, sourceRootPath string, syncIfNoNew, syncAfterUpload bool, openedFiles openedScreenshotFiles) (screenshotUploadProgress, error) {
	progress := screenshotUploadProgress{
		Results:    make([]asc.AssetUploadResultItem, 0, len(files)),
		OrderedIDs: append([]string(nil), orderedIDs...),
	}
	remainingFiles := append([]string(nil), files...)

	if len(pendingAssets) > 1 {
		progress.PendingFiles = remainingFiles
		progress.PendingAssets = append([]screenshotPendingAsset(nil), pendingAssets...)
		if len(remainingFiles) > 0 {
			progress.FailedFile = remainingFiles[0]
		}
		for _, pending := range pendingAssets {
			if strings.EqualFold(strings.TrimSpace(pending.State), "FAILED") {
				progress.Refused = append(progress.Refused, asc.AssetUploadFailureItem{FileName: pending.FileName, FilePath: pending.FilePath, Error: fmt.Sprintf("screenshot %s failed processing; %v", pending.AssetID, errScreenshotReceiptCannotDelete)})
			}
		}
		if len(progress.Refused) > 0 {
			return progress, errScreenshotReceiptCannotDelete
		}
		return progress, screenshotStateConflict(fmt.Errorf("resume artifact contains multiple in-flight screenshot assets"))
	}
	if len(pendingAssets) == 1 {
		pending := pendingAssets[0]
		if len(remainingFiles) == 0 || filepath.Clean(pending.FilePath) != filepath.Clean(remainingFiles[0]) {
			progress.PendingFiles = remainingFiles
			progress.PendingAssets = []screenshotPendingAsset{pending}
			if len(remainingFiles) > 0 {
				progress.FailedFile = remainingFiles[0]
			}
			return progress, screenshotStateConflict(fmt.Errorf("pending screenshot asset does not match the first pending file"))
		}

		result, updatedPending, err := reconcilePendingScreenshotAsset(ctx, stderr, client, pending, sourceRootPath)
		if err != nil {
			progress.PendingFiles = remainingFiles
			progress.PendingAssets = []screenshotPendingAsset{updatedPending}
			progress.FailedFile = remainingFiles[0]
			return progress, err
		}
		progress.Results = append(progress.Results, result)
		progress.OrderedIDs = appendUniqueAssetID(progress.OrderedIDs, result.AssetID)
		remainingFiles = remainingFiles[1:]
	}

	scope, _ := ctx.Value(screenshotResumeScopeKey{}).(*screenshotResumeScope)
	if scope != nil && len(scope.skipCandidates) > 0 && len(remainingFiles) > 0 {
		candidates, err := settleExistingScreenshotChecksums(ctx, stderr, client, scope.skipCandidates)
		if err != nil {
			progress.PendingFiles = remainingFiles
			progress.FailedFile = remainingFiles[0]
			return progress, err
		}
		checksum := func(path string) (string, error) {
			file := openedScreenshotFileForPath(openedFiles, path)
			if file == nil {
				return computeFileChecksumInRoot(sourceRootPath, path)
			}
			sum, err := asc.ComputeFileChecksumFromFile(file, asc.ChecksumAlgorithmMD5)
			if err != nil {
				return "", err
			}
			return sum.Hash, nil
		}
		inspect := screenshotInspectionCommand(scope.config.LocalizationID)
		var missing []string
		var skipped []asc.AssetUploadResultItem
		for _, path := range remainingFiles {
			files, matches, err := filterScreenshotFilesByChecksum([]string{path}, candidates, inspect, "", checksum)
			if err != nil {
				progress.PendingFiles = remainingFiles
				progress.FailedFile = path
				return progress, err
			}
			missing = append(missing, files...)
			skipped = append(skipped, matches...)
		}
		progress.Results = append(progress.Results, skipped...)
		remainingFiles = missing
	}

	remaining, err := uploadScreenshotsWithOrderStateWithOpenedFiles(ctx, stderr, requestContext, client, setID, progress.OrderedIDs, remainingFiles, sourceRootPath, syncIfNoNew, syncAfterUpload, openedFiles)
	progress.Results = append(progress.Results, remaining.Results...)
	progress.OrderedIDs = remaining.OrderedIDs
	progress.PendingFiles = remaining.PendingFiles
	progress.PendingAssets = remaining.PendingAssets
	progress.CleanupFailures = remaining.CleanupFailures
	progress.FailedFile = remaining.FailedFile
	return progress, err
}

func (pending screenshotPendingAsset) hasUploadedBytes() bool {
	state := strings.ToUpper(strings.TrimSpace(pending.State))
	return state == "UPLOADED" || state == "UPLOAD_COMPLETE" || state == "COMPLETE"
}

// recordDeliveryState keeps a pending asset's upload stage from moving back
// to AWAITING_UPLOAD when Apple's delivery state lags a committed upload.
func (pending *screenshotPendingAsset) recordDeliveryState(state string) {
	state = strings.ToUpper(strings.TrimSpace(state))
	if state == "" || (state == "AWAITING_UPLOAD" && pending.hasUploadedBytes()) {
		return
	}
	pending.State = state
}

func reconcilePendingScreenshotAsset(ctx context.Context, stderr io.Writer, client *asc.Client, pending screenshotPendingAsset, sourceRootPath string) (asc.AssetUploadResultItem, screenshotPendingAsset, error) {
	remote, err := getScopedAppScreenshot(ctx, client, pending.AssetID)
	if err != nil {
		return asc.AssetUploadResultItem{}, pending, err
	}

	remoteState := ""
	if remote.Data.Attributes.AssetDeliveryState != nil {
		remoteState = strings.ToUpper(strings.TrimSpace(remote.Data.Attributes.AssetDeliveryState.State))
	}
	switch remoteState {
	case "COMPLETE":
		if err := validatePendingScreenshotChecksum(sourceRootPath, pending); err != nil {
			return asc.AssetUploadResultItem{}, pending, err
		}
		if checksum := strings.TrimSpace(remote.Data.Attributes.SourceFileChecksum); checksum != "" {
			if err := validatePendingScreenshotRemoteChecksum(pending.AssetID, checksum, pending.Checksum); err != nil {
				return asc.AssetUploadResultItem{}, pending, err
			}
			return completedPendingScreenshotResult(pending), screenshotPendingAsset{}, nil
		}
		return waitForPendingScreenshotDelivery(ctx, stderr, client, pending)
	case "FAILED":
		return asc.AssetUploadResultItem{}, pending, errScreenshotReceiptCannotDelete
	case "UPLOAD_COMPLETE":
		if err := validatePendingScreenshotChecksum(sourceRootPath, pending); err != nil {
			return asc.AssetUploadResultItem{}, pending, err
		}
		if err := validatePendingScreenshotRemoteChecksum(pending.AssetID, remote.Data.Attributes.SourceFileChecksum, pending.Checksum); err != nil {
			return asc.AssetUploadResultItem{}, pending, err
		}
		return waitForPendingScreenshotDelivery(ctx, stderr, client, pending)
	case "AWAITING_UPLOAD", "":
		if pending.hasUploadedBytes() {
			if err := validatePendingScreenshotChecksum(sourceRootPath, pending); err != nil {
				return asc.AssetUploadResultItem{}, pending, err
			}
			state, err := commitAndWaitForScreenshotDelivery(ctx, stderr, client, pending)
			return finishPendingScreenshotDelivery(ctx, pending, state, err)
		}

		return asc.AssetUploadResultItem{}, pending, errScreenshotReceiptCannotDelete
	default:
		pending.State = remoteState
		err := fmt.Errorf("screenshot %s has unrecognized delivery state %q", pending.AssetID, remoteState)
		return asc.AssetUploadResultItem{}, pending, shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, "")
	}
}

func validatePendingScreenshotChecksum(sourceRootPath string, pending screenshotPendingAsset) error {
	checksum, err := computeFileChecksumInRoot(sourceRootPath, pending.FilePath)
	if err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(checksum), strings.TrimSpace(pending.Checksum)) {
		return screenshotStateConflict(fmt.Errorf("pending screenshot file changed after upload: %q", pending.FilePath))
	}
	return nil
}

func validatePendingScreenshotRemoteChecksum(assetID, actual, expected string) error {
	actual, expected = strings.TrimSpace(actual), strings.TrimSpace(expected)
	if actual != "" && expected != "" && !strings.EqualFold(actual, expected) {
		return screenshotStateConflict(fmt.Errorf("pending screenshot source checksum does not match for asset %s", assetID))
	}
	return nil
}

func waitForPendingScreenshotDelivery(ctx context.Context, stderr io.Writer, client *asc.Client, pending screenshotPendingAsset) (asc.AssetUploadResultItem, screenshotPendingAsset, error) {
	state, err := waitForScreenshotDelivery(ctx, stderr, client, pending.AssetID, pending.Checksum)
	return finishPendingScreenshotDelivery(ctx, pending, state, err)
}

func finishPendingScreenshotDelivery(ctx context.Context, pending screenshotPendingAsset, state string, err error) (asc.AssetUploadResultItem, screenshotPendingAsset, error) {
	pending.recordDeliveryState(state)
	if err != nil {
		return asc.AssetUploadResultItem{}, pending, err
	}
	result := completedPendingScreenshotResult(pending)
	if screenshotNoWaitFromContext(ctx) {
		// --no-wait only checked the state once; report it instead of claiming COMPLETE.
		result.State = pending.State
	}
	return result, screenshotPendingAsset{}, nil
}

func completedPendingScreenshotResult(pending screenshotPendingAsset) asc.AssetUploadResultItem {
	return asc.AssetUploadResultItem{
		FileName: pending.FileName,
		FilePath: pending.FilePath,
		AssetID:  pending.AssetID,
		State:    "COMPLETE",
	}
}

// GetOrderedAppScreenshotIDs returns screenshot IDs in the current remote order.
func GetOrderedAppScreenshotIDs(ctx context.Context, client *asc.Client, setID string) ([]string, error) {
	if client == nil {
		return nil, fmt.Errorf("client is %w", inputerror.ErrRequired)
	}

	firstPage, err := client.GetAppScreenshotSetAppScreenshotsRelationships(ctx, setID, asc.Limit[asc.LinkagesOption](200))
	if err != nil {
		return nil, err
	}

	expectedPath := fmt.Sprintf("/v1/appScreenshotSets/%s/relationships/appScreenshots", url.PathEscape(setID))
	return collectOrderedLinkageIDs(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		canonicalURL, err := client.ValidateNoRedirectReadContinuation(ctx, nextURL, expectedPath)
		if err != nil {
			return nil, fmt.Errorf("screenshot pagination: %w", err)
		}
		if err := validateScreenshotCollectionNextURL(client, canonicalURL, expectedPath); err != nil {
			return nil, err
		}
		return client.GetAppScreenshotSetAppScreenshotsRelationships(ctx, "", asc.NextURL[asc.LinkagesOption](canonicalURL))
	})
}

// SetOrderedAppScreenshots replaces the screenshot relationships for a set in the provided order.
func SetOrderedAppScreenshots(ctx context.Context, client *asc.Client, setID string, orderedIDs []string) error {
	if client == nil {
		return fmt.Errorf("client is %w", inputerror.ErrRequired)
	}
	scope, unlock, err := lockScreenshotResumeScope(ctx, client, setID, "", append([]string{}, orderedIDs...))
	if err != nil {
		return err
	}
	defer unlock()
	if scope != nil && sameAssetIDOrder(scope.verifiedOrder, orderedIDs) {
		return nil
	}
	return client.UpdateAppScreenshotSetAppScreenshotsRelationship(ctx, setID, normalizeAssetIDs(orderedIDs))
}
