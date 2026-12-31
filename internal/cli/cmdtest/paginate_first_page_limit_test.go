package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestPaginateRequestsMaxLimitOnFirstPage(t *testing.T) {
	tests := []struct {
		args      []string
		path      string
		wantLimit string
	}{
		{[]string{"subscriptions", "versions", "list", "--subscription-id", "8000000001"}, "/v1/subscriptions/8000000001/versions", "200"},
		{[]string{"subscriptions", "versions", "links", "--subscription-id", "8000000001"}, "/v1/subscriptions/8000000001/relationships/versions", "200"},
		{[]string{"subscriptions", "versions", "localizations", "list", "--version-id", "ver-1"}, "/v1/subscriptionVersions/ver-1/localizations", "200"},
		{[]string{"subscriptions", "versions", "localizations", "links", "--version-id", "ver-1"}, "/v1/subscriptionVersions/ver-1/relationships/localizations", "200"},
		{[]string{"subscriptions", "versions", "images", "list", "--version-id", "ver-1"}, "/v1/subscriptionVersions/ver-1/images", "200"},
		{[]string{"subscriptions", "versions", "images", "links", "--version-id", "ver-1"}, "/v1/subscriptionVersions/ver-1/relationships/images", "200"},
		{[]string{"subscriptions", "groups", "versions", "list", "--group-id", "group-1"}, "/v1/subscriptionGroups/group-1/versions", "200"},
		{[]string{"subscriptions", "groups", "versions", "links", "versions", "--group-id", "group-1"}, "/v1/subscriptionGroups/group-1/relationships/versions", "200"},
		{[]string{"subscriptions", "groups", "versions", "localizations", "list", "--version-id", "ver-1"}, "/v1/subscriptionGroupVersions/ver-1/localizations", "200"},
		{[]string{"iap", "versions", "list", "--iap-id", "iap-1"}, "/v2/inAppPurchases/iap-1/versions", "200"},
		{[]string{"iap", "versions", "list", "--next", "https://api.appstoreconnect.apple.com/v2/inAppPurchases/iap-1/versions?cursor=Mg"}, "/v2/inAppPurchases/iap-1/versions", ""},
		{[]string{"iap", "versions", "links", "versions", "--iap-id", "iap-1"}, "/v2/inAppPurchases/iap-1/relationships/versions", "200"},
		{[]string{"iap", "versions", "localizations", "list", "--version-id", "ver-1"}, "/v1/inAppPurchaseVersions/ver-1/localizations", "200"},
		{[]string{"iap", "versions", "images", "list", "--version-id", "ver-1"}, "/v1/inAppPurchaseVersions/ver-1/images", "200"},
		{[]string{"game-center", "details", "blocked-players", "list", "--detail-id", "detail-1"}, "/v1/gameCenterDetails/detail-1/blockedPlayers", "200"},
		{[]string{"game-center", "leaderboards", "v2", "score-moderations", "list", "--leaderboard-id", "lb-1"}, "/v2/gameCenterLeaderboards/lb-1/gameCenterScoreModerations", "200"},
		{[]string{"asset-library", "images", "list", "--library-id", "lib-1"}, "/v1/appAssetLibraries/lib-1/images", "200"},
		{[]string{"asset-library", "placements", "list", "--version-localization-id", "loc-1"}, "/v1/appStoreVersionLocalizations/loc-1/placements", "200"},
		{[]string{"localizations", "search-keywords", "list", "--localization-id", "loc-1"}, "/v1/appStoreVersionLocalizations/loc-1/searchKeywords", "200"},
		{[]string{"product-pages", "custom-pages", "localizations", "search-keywords", "list", "--localization-id", "loc-1"}, "/v1/appCustomProductPageLocalizations/loc-1/searchKeywords", "200"},
		{[]string{"subscriptions", "versions", "images", "list", "--version-id", "ver-1", "--limit", "7"}, "/v1/subscriptionVersions/ver-1/images", "7"},
		{[]string{"devices", "list", "--limit", "7"}, "/v1/devices", "7"},
		{[]string{"builds", "list", "--app", "123456789", "--limit", "7"}, "/v1/builds", "7&include=preReleaseVersion"},
		{[]string{"categories", "subcategories", "--category-id", "GAMES", "--limit", "7"}, "/v1/appCategories/GAMES/subcategories", "7"},
		{[]string{"iap", "pricing", "price-points", "list", "--iap-id", "9000000001", "--limit", "7"}, "/v2/inAppPurchases/9000000001/pricePoints", "7"},
		{[]string{"iap", "pricing", "price-points", "list", "--iap-id", "9000000001"}, "/v2/inAppPurchases/9000000001/pricePoints", "8000"},
		{[]string{"subscriptions", "pricing", "price-points", "list", "--subscription-id", "8000000001", "--limit", "7"}, "/v1/subscriptions/8000000001/pricePoints", "7"},
		{[]string{"subscriptions", "pricing", "price-points", "list", "--subscription-id", "8000000001", "--stream", "--limit", "7"}, "/v1/subscriptions/8000000001/pricePoints", "7"},
	}

	for _, test := range tests {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			setupAuth(t)
			query := "limit=" + test.wantLimit
			if test.wantLimit == "" {
				query = "cursor=Mg"
			}
			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET(test.path, query), asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))

			if _, _, err := runCommand(t, append(test.args, "--paginate")); err != nil {
				t.Fatalf("run error: %v", err)
			}
			if requests := reg.Requests(); len(requests) != 1 {
				t.Fatalf("expected 1 request, got %d: %v", len(requests), requests)
			}
		})
	}
}
