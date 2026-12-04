package cmdtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// Also catches a product identifier reaching POST /v1/promotedPurchases as the
// relationship ID, which App Store Connect answers with a 500.
func TestIAPPromotedPurchasesCreateAcceptsNormalizedProductTypeAlias(t *testing.T) {
	setupAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/APP_ID/inAppPurchasesV2", "filter[productId]=com.example.coins", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"inAppPurchases","id":"6100000001","attributes":{"productId":"com.example.coins","name":"Coins"}}],"links":{}}`))
	reg.Register(asctest.POST("/v1/promotedPurchases").JSONBody(`{"data":{"type":"promotedPurchases","attributes":{"visibleForAllUsers":true},"relationships":{"app":{"data":{"type":"apps","id":"APP_ID"}},"inAppPurchaseV2":{"data":{"type":"inAppPurchases","id":"6100000001"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"promotedPurchases","id":"promo-1","attributes":{"enabled":true}}}`))

	stdout, stderr, err := runCommand(t, []string{
		"iap", "promoted-purchases", "create",
		"--app", "APP_ID",
		"--product-id", "com.example.coins",
		"--product-type", "in-app-purchase",
		"--visible-for-all-users", "true",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout: %s", err, stdout)
	}
	if out.Data.ID != "promo-1" {
		t.Fatalf("expected promoted purchase id promo-1, got %q", out.Data.ID)
	}
}

func TestSubscriptionsPromotedPurchasesCreateAcceptsNormalizedProductTypeAlias(t *testing.T) {
	setupAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/APP_ID/subscriptionGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"7000000001"}],"links":{}}`))
	reg.Register(asctest.GET("/v1/subscriptionGroups/7000000001/subscriptions", "filter[productId]=com.example.pro", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptions","id":"6200000001","attributes":{"productId":"com.example.pro","name":"Pro"}}],"links":{}}`))
	reg.Register(asctest.POST("/v1/promotedPurchases").JSONBody(`{"data":{"type":"promotedPurchases","attributes":{"visibleForAllUsers":true},"relationships":{"app":{"data":{"type":"apps","id":"APP_ID"}},"subscription":{"data":{"type":"subscriptions","id":"6200000001"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"promotedPurchases","id":"promo-2","attributes":{"enabled":true}}}`))

	stdout, stderr, err := runCommand(t, []string{
		"subscriptions", "promoted-purchases", "create",
		"--app", "APP_ID",
		"--product-id", "com.example.pro",
		"--product-type", "subscription",
		"--visible-for-all-users", "true",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout: %s", err, stdout)
	}
	if out.Data.ID != "promo-2" {
		t.Fatalf("expected promoted purchase id promo-2, got %q", out.Data.ID)
	}
}

// Catches an ID that names no in-app purchase of the app (for example a
// subscription ID) reaching POST /v1/promotedPurchases, which App Store
// Connect answers with a 500 instead of a not-found error.
func TestIAPPromotedPurchasesCreateRefusesProductOutsideAppBeforePOST(t *testing.T) {
	setupAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/APP_ID/inAppPurchasesV2", "filter[productId]=6200000001", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
	reg.Register(asctest.GET("/v1/apps/APP_ID/inAppPurchasesV2", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"inAppPurchases","id":"6100000001","attributes":{"productId":"com.example.coins","name":"Coins"}}],"links":{}}`))

	_, _, err := runCommand(t, []string{
		"iap", "promoted-purchases", "create",
		"--app", "APP_ID",
		"--product-id", "6200000001",
		"--visible-for-all-users", "true",
	})

	const want = `in-app purchase resource ID "6200000001" is not a member of selected app "APP_ID"`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
}
