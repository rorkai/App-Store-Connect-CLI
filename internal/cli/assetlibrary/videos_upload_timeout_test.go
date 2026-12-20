package assetlibrary

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestLibraryUploadContextCoversProcessing(t *testing.T) {
	d := &shared.Deps{ResolveTimeout: shared.ResolveTimeoutSetting}
	video := func(ctx context.Context) (context.Context, context.CancelFunc) {
		return libraryVideoUploadContext(ctx, d)
	}
	image := func(ctx context.Context) (context.Context, context.CancelFunc) {
		return libraryImageUploadContext(ctx, d, 3<<19)
	}
	tests := []struct {
		name    string
		context func(context.Context) (context.Context, context.CancelFunc)
		env     string
		want    time.Duration
	}{
		// Apple commonly needs 10 to 15 minutes to process a library video,
		// so the general 5 minute upload default would expire mid-processing.
		{name: "default", context: video, want: 30 * time.Minute},
		{name: "explicit ASC_UPLOAD_TIMEOUT", context: video, env: "7m", want: 7 * time.Minute},
		// Image processing can also outlast 5 minutes, so a 1.5 MiB image gets
		// the screenshot upload default: 10m + 1m per file + 30s per MiB.
		{name: "image default scales with its size", context: image, want: 12 * time.Minute},
		{name: "image explicit ASC_UPLOAD_TIMEOUT", context: image, env: "7m", want: 7 * time.Minute},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
			t.Setenv("ASC_UPLOAD_TIMEOUT", test.env)
			t.Setenv("ASC_UPLOAD_TIMEOUT_SECONDS", "")

			start := time.Now()
			ctx, cancel := test.context(context.Background())
			defer cancel()
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Fatal("expected a deadline")
			}
			if got := deadline.Sub(start); got < test.want-time.Second || got > test.want+time.Second {
				t.Fatalf("deadline in %s, want about %s", got, test.want)
			}
		})
	}
}

func TestLibraryVideoDeadlineError(t *testing.T) {
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	base := fmt.Errorf("wait timed out: %w", context.DeadlineExceeded)
	uncommitted := libraryVideoDeadlineError(expired, asc.AssetLibraryVideoUploadResult{}, base)
	if !errors.Is(uncommitted, asc.ErrUploadDeadline) {
		t.Fatalf("expected upload deadline marker, got %v", uncommitted)
	}
	if strings.Contains(uncommitted.Error(), "videos view") {
		t.Fatalf("uncommitted video must not suggest videos view: %v", uncommitted)
	}

	committed := libraryVideoDeadlineError(expired, asc.AssetLibraryVideoUploadResult{Uploaded: true, VideoID: "vid-1"}, base)
	if !errors.Is(committed, asc.ErrUploadDeadline) || !strings.Contains(committed.Error(), "asc asset-library videos view --id vid-1") {
		t.Fatalf("committed deadline error = %v", committed)
	}

	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if got := libraryVideoDeadlineError(canceled, asc.AssetLibraryVideoUploadResult{Uploaded: true, VideoID: "vid-1"}, base); errors.Is(got, asc.ErrUploadDeadline) {
		t.Fatalf("canceled context must not be marked as upload deadline: %v", got)
	}
}
