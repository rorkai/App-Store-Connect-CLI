package assets

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/uploadlock"
)

var errAssetUploadDeadline = errors.New("asset upload deadline reached")

func mediaUploadModeConflict(d *shared.Deps) error {
	fmt.Fprintln(d.IO.ErrOut, "Error: --skip-existing and --replace are mutually exclusive")
	return shared.WithJSONRecoveryHint(flag.ErrHelp, "Choose one upload mode: use --skip-existing to keep existing media and skip duplicates, or --replace to replace the existing media.")
}

type assetUploadWorkKey struct{}

type assetUploadWork struct {
	files int
	bytes int64
}

// withAssetUploadWork records the files that the next upload deadline must
// cover, so contextWithAssetUploadTimeout can size its default to them.
func withAssetUploadWork(ctx context.Context, files []string) context.Context {
	work := assetUploadWork{files: len(files)}
	for _, filePath := range files {
		if info, err := os.Stat(filePath); err == nil {
			work.bytes += info.Size()
		}
	}
	return context.WithValue(ctx, assetUploadWorkKey{}, work)
}

func contextWithAssetUploadTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return contextWithAssetUploadTimeoutResolved(ctx, shared.ResolveTimeoutSetting)
}

func contextWithAssetUploadTimeoutResolved(ctx context.Context, resolve func(shared.TimeoutSetting, time.Duration) time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	work, _ := ctx.Value(assetUploadWorkKey{}).(assetUploadWork)
	return context.WithTimeoutCause(ctx, resolve(shared.UploadTimeoutSetting, shared.MediaUploadTimeoutForWork(work.files, work.bytes)), errAssetUploadDeadline)
}

// assetUploadContext returns ContextWithAssetUploadTimeoutWith bound to d.
func assetUploadContext(d *shared.Deps) func(context.Context) (context.Context, context.CancelFunc) {
	return func(ctx context.Context) (context.Context, context.CancelFunc) {
		return ContextWithAssetUploadTimeoutWith(ctx, d)
	}
}

const uploadLockHeldHint shared.JSONHint = "Another asc upload on this machine is still running. Wait for it to finish and rerun, or set ASC_UPLOAD_LOCK=0 to upload without waiting."

// acquireAssetUploadLock waits for any other asc upload on this machine to
// finish. Upload commands take it after validating their input and before
// they start an upload deadline, so the wait is not charged to the upload.
func acquireAssetUploadLock(d *shared.Deps) func(context.Context) (func(), error) {
	return func(ctx context.Context) (func(), error) {
		release, err := uploadlock.Acquire(ctx, d.IO.ErrOut)
		if errors.Is(err, uploadlock.ErrHeld) {
			err = shared.WithDiagnostic(shared.WithJSONRecoveryHint(shared.NewValidationError(err), uploadLockHeldHint), shared.DiagnosticStateNotReady, "")
		}
		return release, err
	}
}

// ContextWithAssetUploadTimeout returns a context with the asset upload timeout.
func ContextWithAssetUploadTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return contextWithAssetUploadTimeout(ctx)
}

// ContextWithAssetUploadTimeoutWith is ContextWithAssetUploadTimeout with the
// upload timeout setting resolved through d.
func ContextWithAssetUploadTimeoutWith(ctx context.Context, d *shared.Deps) (context.Context, context.CancelFunc) {
	return contextWithAssetUploadTimeoutResolved(ctx, d.ResolveTimeout)
}

// CollectAssetFiles validates and collects files from a path.
func CollectAssetFiles(path string) ([]string, error) {
	return collectAssetFiles(path)
}

func collectAssetPaths(path string) (files []string, hasSubdirs bool, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, false, markMediaInput(err, shared.DiagnosticFileNotFound)
	}
	if !info.IsDir() {
		return []string{path}, false, nil
	}

	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, false, markMediaInput(err, shared.DiagnosticFileNotFound)
	}

	files = make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			hasSubdirs = true
			continue
		}
		files = append(files, filepath.Join(path, entry.Name()))
	}
	SortMediaPaths(files)
	return files, hasSubdirs, nil
}

func collectAssetFiles(path string) ([]string, error) {
	files, _, err := collectAssetPaths(path)
	if err != nil {
		return nil, err
	}

	if len(files) == 0 {
		return nil, markMediaInput(fmt.Errorf("no files found in %q", path), shared.DiagnosticFileNotFound)
	}
	return validateAssetFiles(files)
}

func validateAssetFiles(files []string) ([]string, error) {
	for _, filePath := range files {
		if err := asc.ValidateImageFile(filePath); err != nil {
			return nil, markMediaInput(err, shared.DiagnosticFileInvalidFormat)
		}
	}
	return files, nil
}

// validateLibraryUploadFlags rejects set-only flags on the Asset Library path.
func validateLibraryUploadFlags(d *shared.Deps, assetLibrary bool, placementGroup string, skipExisting, replace bool) error {
	if !assetLibrary {
		if strings.TrimSpace(placementGroup) != "" {
			return shared.WithDiagnostic(d.UsageError("--placement-group requires --asset-library"), shared.DiagnosticRequiredInputMissing, "--asset-library")
		}
		return nil
	}
	if skipExisting {
		return shared.WithDiagnostic(d.InvalidUsageError("--asset-library cannot be combined with --skip-existing"), shared.DiagnosticConflictingInput, "--asset-library")
	}
	if replace {
		return shared.WithDiagnostic(d.InvalidUsageError("--asset-library cannot be combined with --replace; remove placements with asc asset-library placements delete"), shared.DiagnosticConflictingInput, "--asset-library")
	}
	return nil
}

func waitForAssetDeliveryState(ctx context.Context, assetID string, fetch func(context.Context) (*asc.AssetDeliveryState, error)) (string, error) {
	var lastState string
	_, err := asc.PollMediaUntil(ctx, func(ctx context.Context) (struct{}, bool, error) {
		state, err := fetch(ctx)
		if err != nil {
			return struct{}{}, false, err
		}
		if state != nil {
			lastState = state.State
			switch strings.ToUpper(state.State) {
			case "COMPLETE":
				return struct{}{}, true, nil
			case "FAILED":
				err := fmt.Errorf("asset %s delivery failed: %s", assetID, formatAssetErrors(state.Errors))
				return struct{}{}, false, shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticFileInvalidFormat, "")
			}
		}
		return struct{}{}, false, nil
	}, asc.PollOptions{Tolerate: asc.IsTransientWaitError})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return lastState, fmt.Errorf("canceled waiting for asset %s delivery: %w", assetID, err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			timeoutErr := fmt.Errorf("timed out waiting for asset %s delivery: %w", assetID, err)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				timeoutErr = asc.MarkUploadDeadline(timeoutErr)
			}
			return lastState, shared.MediaDeliveryTimeout(timeoutErr, lastState)
		}
		return lastState, err
	}

	return lastState, nil
}

func formatAssetErrors(errors []asc.ErrorDetail) string {
	if len(errors) == 0 {
		return "unknown error"
	}
	parts := make([]string, 0, len(errors))
	for _, item := range errors {
		message := item.Message
		if message == "" {
			message = item.Description
		}
		if message == item.Code && message != "" {
			parts = append(parts, message+" (Apple gave no reason)")
			continue
		}
		if item.Code != "" && message != "" {
			parts = append(parts, fmt.Sprintf("%s: %s", item.Code, message))
			continue
		}
		if message != "" {
			parts = append(parts, message)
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
