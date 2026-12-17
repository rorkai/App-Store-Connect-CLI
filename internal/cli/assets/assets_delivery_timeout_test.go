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
				if !errors.Is(err, context.DeadlineExceeded) || (ok && diagnostic.Code == shared.DiagnosticStateNotReady) != tc.wantNotReady {
					t.Fatalf("error %v, diagnostic %+v (ok=%v), want state_not_ready=%v", err, diagnostic, ok, tc.wantNotReady)
				}
			})
		})
	}
}
