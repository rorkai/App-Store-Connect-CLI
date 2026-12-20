package assets

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// A preview that App Store Connect is still processing when the wait runs out
// exists and is not ready; a wait that never read a state proves nothing.
func TestWaitForAssetDeliveryStateTimeoutReportsObservedState(t *testing.T) {
	for _, tc := range []struct {
		name, state  string
		wantNotReady bool
	}{
		{name: "still processing", state: "UPLOAD_COMPLETE", wantNotReady: true},
		{name: "no state read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				_, err := waitForAssetDeliveryState(ctx, "preview-1", func(context.Context) (*asc.AssetDeliveryState, error) {
					if tc.state == "" {
						return nil, nil
					}
					return &asc.AssetDeliveryState{State: tc.state}, nil
				})
				diagnostic, ok := shared.DiagnosticFromError(err)
				if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, asc.ErrUploadDeadline) || (ok && diagnostic.Code == shared.DiagnosticStateNotReady) != tc.wantNotReady {
					t.Fatalf("error %v, diagnostic %+v (ok=%v), want deadline+uploadDeadline and state_not_ready=%v", err, diagnostic, ok, tc.wantNotReady)
				}
			})
		})
	}
}

func TestWaitForAssetDeliveryStateCanceledDoesNotReportTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := waitForAssetDeliveryState(ctx, "preview-1", func(ctx context.Context) (*asc.AssetDeliveryState, error) {
		return nil, ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if errors.Is(err, asc.ErrUploadDeadline) {
		t.Fatalf("canceled wait must not be marked as upload deadline: %v", err)
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); ok {
		t.Fatalf("canceled wait must not carry timeout diagnostic: %+v", diagnostic)
	}
}

func TestWaitForAssetDeliveryStateRequestTimeoutIsNotUploadDeadline(t *testing.T) {
	_, err := waitForAssetDeliveryState(context.Background(), "preview-1", func(context.Context) (*asc.AssetDeliveryState, error) {
		return nil, context.DeadlineExceeded
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if errors.Is(err, asc.ErrUploadDeadline) {
		t.Fatalf("request timeout with active upload context must not be marked as upload deadline: %v", err)
	}
}
