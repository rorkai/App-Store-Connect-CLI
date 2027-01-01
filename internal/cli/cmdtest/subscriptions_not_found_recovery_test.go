package cmdtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestSubscriptionAndIAPReadNotFoundNamesSelectorAndNextCommand(t *testing.T) {
	for _, test := range []struct {
		name     string
		args     []string
		path     string
		wantHint string
	}{
		{name: "subscription availability by ID", args: []string{"subscriptions", "pricing", "availability", "view", "--availability-id", "missing-1"}, path: "/v1/subscriptionAvailabilities/missing-1", wantHint: "asc subscriptions pricing availability view --subscription-id SUB_ID --output json"},
		{name: "subscription availability by subscription", args: []string{"subscriptions", "pricing", "availability", "view", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/subscriptionAvailability", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscription price point", args: []string{"subscriptions", "pricing", "price-points", "view", "--price-point-id", "missing-1"}, path: "/v1/subscriptionPricePoints/missing-1", wantHint: "asc subscriptions pricing price-points list --subscription-id SUB_ID --territory TERRITORY --paginate --output json"},
		{name: "in-app purchase availability by IAP", args: []string{"iap", "pricing", "availability", "view", "--iap-id", "8000000001"}, path: "/v2/inAppPurchases/8000000001/inAppPurchaseAvailability", wantHint: "asc iap list --app APP_ID --paginate --output json"},
		{name: "in-app purchase availability by ID", args: []string{"iap", "pricing", "availabilities", "view", "--id", "missing-1"}, path: "/v1/inAppPurchaseAvailabilities/missing-1", wantHint: "asc iap pricing availability view --iap-id IAP_ID --output json"},
		{name: "in-app purchase price schedule by IAP", args: []string{"iap", "pricing", "schedules", "view", "--iap-id", "8000000001"}, path: "/v2/inAppPurchases/8000000001/iapPriceSchedule", wantHint: "asc iap list --app APP_ID --paginate --output json"},
		{name: "in-app purchase price schedule by ID", args: []string{"iap", "pricing", "schedules", "view", "--schedule-id", "missing-1"}, path: "/v1/inAppPurchasePriceSchedules/missing-1", wantHint: "asc iap pricing schedules view --iap-id IAP_ID --output json"},
		{name: "in-app purchase version image", args: []string{"iap", "versions", "image", "--version-id", "missing-1"}, path: "/v1/inAppPurchaseVersions/missing-1/image", wantHint: "asc iap versions list --iap-id IAP_ID --paginate --output json"},
		{
			name:     "list by group",
			args:     []string{"subscriptions", "list", "--group-id", "missing-1"},
			path:     "/v1/subscriptionGroups/missing-1/subscriptions",
			wantHint: "asc subscriptions groups list --app APP_ID --paginate --output json",
		},
		{
			name:     "list by group paginate",
			args:     []string{"subscriptions", "list", "--group-id", "missing-1", "--paginate"},
			path:     "/v1/subscriptionGroups/missing-1/subscriptions",
			wantHint: "asc subscriptions groups list --app APP_ID --paginate --output json",
		},
		{
			name:     "review screenshot by ID",
			args:     []string{"subscriptions", "review", "screenshots", "view", "--screenshot-id", "missing-1"},
			path:     "/v1/subscriptionAppStoreReviewScreenshots/missing-1",
			wantHint: "asc subscriptions review screenshots view --subscription-id SUB_ID",
		},
		{
			name:     "review screenshot by subscription",
			args:     []string{"subscriptions", "review", "screenshots", "view", "--subscription-id", "8000000001"},
			path:     "/v1/subscriptions/8000000001/appStoreReviewScreenshot",
			wantHint: "asc subscriptions list --app APP_ID --paginate --output json",
		},
		{name: "subscription by ID", args: []string{"subscriptions", "view", "--id", "8000000001"}, path: "/v1/subscriptions/8000000001", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "group by ID", args: []string{"subscriptions", "groups", "view", "--id", "missing-1"}, path: "/v1/subscriptionGroups/missing-1", wantHint: "asc subscriptions groups list --app APP_ID --paginate --output json"},
		{name: "grace period", args: []string{"subscriptions", "grace-periods", "view", "--id", "missing-1"}, path: "/v1/subscriptionGracePeriods/missing-1", wantHint: "asc apps subscription-grace-period view --app APP_ID --output json"},
		{name: "group version", args: []string{"subscriptions", "groups", "versions", "view", "--version-id", "missing-1"}, path: "/v1/subscriptionGroupVersions/missing-1", wantHint: "asc subscriptions groups versions list --group-id GROUP_ID --paginate --output json"},
		{name: "group version localization", args: []string{"subscriptions", "groups", "versions", "localizations", "view", "--id", "missing-1"}, path: "/v2/subscriptionGroupLocalizations/missing-1", wantHint: "asc subscriptions groups versions localizations list --version-id VERSION_ID --paginate --output json"},
		{name: "subscription version", args: []string{"subscriptions", "versions", "view", "--id", "missing-1"}, path: "/v1/subscriptionVersions/missing-1", wantHint: "asc subscriptions versions list --subscription-id SUB_ID --paginate --output json"},
		{name: "subscription version localization", args: []string{"subscriptions", "versions", "localizations", "view", "--id", "missing-1"}, path: "/v2/subscriptionLocalizations/missing-1", wantHint: "asc subscriptions versions localizations list --version-id VERSION_ID --paginate --output json"},
		{name: "subscription version image", args: []string{"subscriptions", "versions", "images", "view", "--id", "missing-1"}, path: "/v2/subscriptionImages/missing-1", wantHint: "asc subscriptions versions images list --version-id VERSION_ID --paginate --output json"},
		{name: "introductory offers by subscription", args: []string{"subscriptions", "offers", "introductory", "list", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/introductoryOffers", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "introductory offers by subscription paginate", args: []string{"subscriptions", "offers", "introductory", "list", "--subscription-id", "8000000001", "--paginate"}, path: "/v1/subscriptions/8000000001/introductoryOffers", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "plan availability territories by subscription ID", args: []string{"subscriptions", "pricing", "plan-availability", "available-territories", "--plan-availability-id", "8000000001"}, path: "/v1/subscriptionPlanAvailabilities/8000000001/availableTerritories", wantHint: "asc subscriptions pricing plan-availability show --subscription-id SUB_ID --output json"},
		{name: "subscription offer code", args: []string{"subscriptions", "offers", "offer-codes", "view", "--offer-code-id", "missing-1"}, path: "/v1/subscriptionOfferCodes/missing-1", wantHint: "asc subscriptions offers offer-codes list --subscription-id SUB_ID --paginate --output json"},
		{name: "subscription one-time code batch", args: []string{"subscriptions", "offers", "offer-codes", "one-time-codes", "view", "--batch-id", "missing-1"}, path: "/v1/subscriptionOfferCodeOneTimeUseCodes/missing-1", wantHint: "asc subscriptions offers offer-codes one-time-codes list --offer-code-id OFFER_CODE_ID --paginate --output json"},
		{name: "promotional offer", args: []string{"subscriptions", "offers", "promotional", "view", "--id", "missing-1"}, path: "/v1/subscriptionPromotionalOffers/missing-1", wantHint: "asc subscriptions offers promotional list --subscription-id SUB_ID --paginate --output json"},
		{name: "retention offer", args: []string{"subscriptions", "offers", "retention", "view", "--id", "missing-1"}, path: "/v1/retentionOffers/missing-1", wantHint: "asc subscriptions offers retention list --subscription-id SUB_ID --paginate --output json"},
		{name: "app store review screenshot by subscription", args: []string{"subscriptions", "review", "app-store-screenshot", "view", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/appStoreReviewScreenshot", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "in-app purchase by ID", args: []string{"iap", "view", "--id", "8000000001"}, path: "/v2/inAppPurchases/8000000001", wantHint: "asc iap list --app APP_ID --paginate --output json"},
		{name: "in-app purchase content by IAP", args: []string{"iap", "content", "view", "--iap-id", "8000000001"}, path: "/v2/inAppPurchases/8000000001/content", wantHint: "asc iap list --app APP_ID --paginate --output json"},
		{name: "iap versions localizations list by wrong ID", args: []string{"iap", "versions", "localizations", "list", "--iap-id", "8000000001"}, path: "/v2/inAppPurchases/8000000001/versions", wantHint: "asc iap list --app APP_ID --paginate --output json"},
		{name: "iap pricing summary by wrong ID", args: []string{"iap", "pricing", "summary", "--iap-id", "8000000001"}, path: "/v2/inAppPurchases/8000000001", wantHint: "asc iap list --app APP_ID --paginate --output json"},
		{name: "iap pricing price-points list by wrong ID", args: []string{"iap", "pricing", "price-points", "list", "--iap-id", "8000000001"}, path: "/v2/inAppPurchases/8000000001/pricePoints", wantHint: "asc iap list --app APP_ID --paginate --output json"},
		{name: "iap promoted-purchases view by wrong ID", args: []string{"iap", "promoted-purchases", "view", "--iap-id", "8000000001"}, path: "/v2/inAppPurchases/8000000001/promotedPurchase", wantHint: "asc iap list --app APP_ID --paginate --output json"},
		{name: "iap offer-codes list by wrong ID", args: []string{"iap", "offer-codes", "list", "--iap-id", "8000000001"}, path: "/v2/inAppPurchases/8000000001/offerCodes", wantHint: "asc iap list --app APP_ID --paginate --output json"},
		{name: "subscriptions pricing summary by wrong ID", args: []string{"subscriptions", "pricing", "summary", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions pricing price-points list by wrong ID", args: []string{"subscriptions", "pricing", "price-points", "list", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/pricePoints", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions pricing availability available-territories by wrong ID", args: []string{"subscriptions", "pricing", "availability", "available-territories", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/subscriptionAvailability", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions pricing monthly-commitment list by wrong ID", args: []string{"subscriptions", "pricing", "monthly-commitment", "list", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/planAvailabilities", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions pricing plan-availability show by wrong ID", args: []string{"subscriptions", "pricing", "plan-availability", "show", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/planAvailabilities", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions offers promotional list by wrong ID", args: []string{"subscriptions", "offers", "promotional", "list", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/promotionalOffers", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions offers offer-codes list by wrong ID", args: []string{"subscriptions", "offers", "offer-codes", "list", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/offerCodes", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions offers win-back list by wrong ID", args: []string{"subscriptions", "offers", "win-back", "list", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/winBackOffers", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions offers retention list by wrong ID", args: []string{"subscriptions", "offers", "retention", "list", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/retentionOffers", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions offers retention presented list by wrong ID", args: []string{"subscriptions", "offers", "retention", "presented", "list", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/retentionMessageOffers", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions promoted-purchases view by wrong ID", args: []string{"subscriptions", "promoted-purchases", "view", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/promotedPurchase", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions versions list by wrong ID", args: []string{"subscriptions", "versions", "list", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/versions", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "subscriptions versions localizations list by wrong ID", args: []string{"subscriptions", "versions", "localizations", "list", "--subscription-id", "8000000001"}, path: "/v1/subscriptions/8000000001/versions", wantHint: "asc subscriptions list --app APP_ID --paginate --output json"},
		{name: "in-app purchase content by ID", args: []string{"iap", "content", "view", "--content-id", "missing-1"}, path: "/v1/inAppPurchaseContents/missing-1", wantHint: "asc iap content view --iap-id IAP_ID --output json"},
		{name: "in-app purchase review screenshot by IAP", args: []string{"iap", "review-screenshots", "view", "--iap-id", "8000000001"}, path: "/v2/inAppPurchases/8000000001/appStoreReviewScreenshot", wantHint: "asc iap list --app APP_ID --paginate --output json"},
		{name: "in-app purchase review screenshot by ID", args: []string{"iap", "review-screenshots", "view", "--screenshot-id", "missing-1"}, path: "/v1/inAppPurchaseAppStoreReviewScreenshots/missing-1", wantHint: "asc iap review-screenshots view --iap-id IAP_ID"},
		{name: "in-app purchase offer code", args: []string{"iap", "offer-codes", "view", "--offer-code-id", "missing-1"}, path: "/v1/inAppPurchaseOfferCodes/missing-1", wantHint: "asc iap offer-codes list --iap-id IAP_ID --paginate --output json"},
		{name: "in-app purchase custom code", args: []string{"iap", "offer-codes", "custom-codes", "view", "--custom-code-id", "missing-1"}, path: "/v1/inAppPurchaseOfferCodeCustomCodes/missing-1", wantHint: "asc iap offer-codes custom-codes list --offer-code-id OFFER_CODE_ID --paginate --output json"},
		{name: "in-app purchase one-time code batch", args: []string{"iap", "offer-codes", "one-time-codes", "view", "--one-time-code-id", "missing-1"}, path: "/v1/inAppPurchaseOfferCodeOneTimeUseCodes/missing-1", wantHint: "asc iap offer-codes one-time-codes list --offer-code-id OFFER_CODE_ID --paginate --output json"},
		{name: "in-app purchase version", args: []string{"iap", "versions", "view", "--version-id", "missing-1"}, path: "/v1/inAppPurchaseVersions/missing-1", wantHint: "asc iap versions list --iap-id IAP_ID --paginate --output json"},
		{name: "in-app purchase version image", args: []string{"iap", "versions", "images", "view", "--image-id", "missing-1"}, path: "/v2/inAppPurchaseImages/missing-1", wantHint: "asc iap versions images list --version-id VERSION_ID --paginate --output json"},
		{name: "in-app purchase version localization", args: []string{"iap", "versions", "localizations", "view", "--localization-id", "missing-1"}, path: "/v2/inAppPurchaseLocalizations/missing-1", wantHint: "asc iap versions localizations list --version-id VERSION_ID --paginate --output json"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			// Each path starts with the resource Apple reports as missing: /v1/{type}/{id}.
			segments := strings.Split(test.path, "/")
			notFoundBody := fmt.Sprintf(`{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type '%s' with id '%s'"}]}`, segments[2], segments[3])
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Path != test.path {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
				}
				return jsonHTTPResponse(http.StatusNotFound, notFoundBody), nil
			}))

			stdout, stderr, code := runWithDeps(t, client, append([]string{"--error-format", "json"}, test.args...)...)

			if code != cmd.ExitNotFound || stdout != "" {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			var envelope struct {
				Error struct {
					Type string `json:"type"`
					Hint string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("decode stderr %q: %v", stderr, err)
			}
			if envelope.Error.Type != "resource_not_found" || !strings.Contains(envelope.Error.Hint, test.wantHint) {
				t.Fatalf("error = %+v, want resource_not_found with hint containing %q", envelope.Error, test.wantHint)
			}
		})
	}
}

func TestSubscriptionAndIAPViewKeepAppNotFoundDiagnostic(t *testing.T) {
	const missingAppBody = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'apps' with id '123'"}]}`
	for _, test := range []struct {
		name      string
		appEnv    string
		args      []string
		idHint    string
		path      string
		status    int
		body      string
		parameter string
	}{
		{name: "subscription", args: []string{"subscriptions", "view", "--app", "Missing App", "--id", "com.example.monthly"}, idHint: "asc subscriptions list", path: "/v1/apps", status: http.StatusOK, body: `{"data":[],"links":{}}`, parameter: "--app"},
		{name: "in-app purchase", args: []string{"iap", "view", "--app", "Missing App", "--id", "com.example.pro"}, idHint: "asc iap list", path: "/v1/apps", status: http.StatusOK, body: `{"data":[],"links":{}}`, parameter: "--app"},
		{name: "subscription in missing app ID", args: []string{"subscriptions", "view", "--app", "123", "--id", "com.example.monthly"}, idHint: "asc subscriptions list", path: "/v1/apps/123/subscriptionGroups", status: http.StatusNotFound, body: missingAppBody, parameter: "--app"},
		{name: "in-app purchase in missing app ID", args: []string{"iap", "view", "--app", "123", "--id", "com.example.pro"}, idHint: "asc iap list", path: "/v1/apps/123/inAppPurchasesV2", status: http.StatusNotFound, body: missingAppBody, parameter: "--app"},
		{name: "in-app purchase in missing default app ID", appEnv: "123", args: []string{"iap", "view", "--id", "com.example.pro"}, idHint: "asc iap list", path: "/v1/apps/123/inAppPurchasesV2", status: http.StatusNotFound, body: missingAppBody},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", test.appEnv)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Path != test.path {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
				}
				return jsonHTTPResponse(test.status, test.body), nil
			}))

			stdout, stderr, code := runWithDeps(t, client, append([]string{"--error-format", "json"}, test.args...)...)
			if code != cmd.ExitNotFound || stdout != "" {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			var envelope struct {
				Error struct {
					Type string `json:"type"`
					Hint string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("decode stderr %q: %v", stderr, err)
			}
			if envelope.Error.Type != "resource_not_found" || strings.Contains(envelope.Error.Hint, test.idHint) {
				t.Fatalf("error = %+v, want resource_not_found without the --id hint", envelope.Error)
			}

			_, _, err := runRootWithDeps(t, client, test.args...)
			if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticResourceNotFound || diagnostic.Parameter != test.parameter {
				t.Fatalf("diagnostic = %+v (ok=%v), want resource_not_found on %q", diagnostic, ok, test.parameter)
			}
		})
	}
}
