package subscriptions

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// A review screenshot App Store Connect is still processing when the wait runs
// out reports state_not_ready, like other media uploads.
func TestSubscriptionReviewScreenshotDeliveryTimeoutReportsStateNotReady(t *testing.T) {
	d, _ := newSubscriptionsReviewScreenshotTestDeps(t, introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := `{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-1","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}))
	synctest.Test(t, func(t *testing.T) {
		client, err := d.Client()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, err = waitForSubscriptionReviewScreenshotDelivery(ctx, d, client, "shot-1", "checksum")
		diagnostic, ok := shared.DiagnosticFromError(err)
		if !errors.Is(err, context.DeadlineExceeded) || !ok || diagnostic.Code != shared.DiagnosticStateNotReady {
			t.Fatalf("error %v, diagnostic %+v (ok=%v), want state_not_ready", err, diagnostic, ok)
		}
	})
}
