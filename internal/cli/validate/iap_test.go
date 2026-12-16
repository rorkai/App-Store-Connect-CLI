package validate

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

func TestRunValidateIAP_SetRequestTimeoutCapsAllPages(t *testing.T) {
	const (
		budget    = 500 * time.Millisecond
		pageDelay = 300 * time.Millisecond
	)
	tracker := &requestConcurrencyTracker{}
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if err := tracker.wait(req.Context(), pageDelay); err != nil {
			return nil, err
		}
		if req.URL.Query().Get("cursor") == "" {
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"One","productId":"com.example.one","inAppPurchaseType":"CONSUMABLE","state":"READY_TO_SUBMIT"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps/app-1/inAppPurchasesV2","next":"https://api.appstoreconnect.apple.com/v1/apps/app-1/inAppPurchasesV2?cursor=2"}}`)
		}
		return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"inAppPurchases","id":"iap-2","attributes":{"name":"Two","productId":"com.example.two","inAppPurchaseType":"CONSUMABLE","state":"READY_TO_SUBMIT"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps/app-1/inAppPurchasesV2?cursor=2"}}`)
	}))
	d, _, _ := validateTestDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }
	d.Timeout = func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, budget)
	}
	d.ResolveTimeout = func(shared.TimeoutSetting, time.Duration) time.Duration { return budget }

	synctest.Test(t, func(t *testing.T) {
		err := runValidateIAP(context.Background(), d, validateIAPOptions{AppID: "app-1", Output: "json"})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("runValidateIAP() error = %v, want %v once both pages exceed the set request timeout", err, context.DeadlineExceeded)
		}
	})
}
