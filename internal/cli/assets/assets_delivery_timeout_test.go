package assets

import (
	"context"
	"errors"
	"net/http"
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
	synctest.Test(t, func(t *testing.T) {
		_, err := waitForAssetDeliveryState(context.Background(), "preview-1", func(context.Context) (*asc.AssetDeliveryState, error) {
			return nil, context.DeadlineExceeded
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		if errors.Is(err, asc.ErrUploadDeadline) {
			t.Fatalf("request timeout with active upload context must not be marked as upload deadline: %v", err)
		}
	})
}

// Catches one failed status check ending the wait: the upload then deletes the
// previews it already delivered.
func TestWaitForPreviewDeliverySurvivesTransientStatusFailure(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	checks := 0
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		checks++
		if checks == 1 {
			writeAssetsTestJSON(w, http.StatusServiceUnavailable, `{"errors":[{"status":"503","code":"SERVICE_UNAVAILABLE"}]}`)
			return
		}
		writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
	}))
	synctest.Test(t, func(t *testing.T) {
		state, err := waitForPreviewDelivery(context.Background(), client, "preview-1", false)
		if err != nil || state != "COMPLETE" {
			t.Fatalf("waitForPreviewDelivery() = %q, %v; want COMPLETE after a retried status check", state, err)
		}
	})
}
