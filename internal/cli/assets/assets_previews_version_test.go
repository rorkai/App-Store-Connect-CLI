package assets

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// The upload deadline covers a language's own uploads and processing together.
// Only the wait for other languages is free.
func TestPreviewWaitStageKeepsTheRestOfTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		uploadCtx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		stage := &previewWaitStage{transferred: func() {}, wait: func() { time.Sleep(time.Hour) }}
		stage.start(t.Context(), uploadCtx)
		time.Sleep(4 * time.Minute)
		ctx := stage.begin()
		defer stage.cancel()
		deadline, ok := ctx.Deadline()
		if left := time.Until(deadline); !ok || left != time.Minute {
			t.Fatalf("time left for processing = %v, want 1m", left)
		}
		<-ctx.Done()
		if !errors.Is(context.Cause(ctx), errAssetUploadDeadline) {
			t.Fatalf("cause = %v, want the upload deadline", context.Cause(ctx))
		}
	})
}

// A file that was uploaded but failed later must not count as a success.
func TestPreviewLocaleReceiptCountsLateFailures(t *testing.T) {
	receipt := previewLocaleUpload{
		total: 3,
		err:   errors.New("wait"),
		result: asc.AppPreviewUploadResult{
			Results:  []asc.AssetUploadResultItem{{FilePath: "1.mov", State: "COMPLETE"}, {FilePath: "2.mov", State: "PROCESSING"}},
			Failures: []asc.AssetUploadFailureItem{{FilePath: "2.mov"}},
		},
	}.receipt(false)
	if receipt.Uploaded != 1 || receipt.Failed != 2 {
		t.Fatalf("uploaded = %d, failed = %d, want 1 and 2", receipt.Uploaded, receipt.Failed)
	}
}
