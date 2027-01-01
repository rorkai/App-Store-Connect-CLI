package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

const nextHost = "https://api.appstoreconnect.apple.com"

// A --next page of another collection would be printed as if it were a page of
// the list the command reads.
func TestListsRefuseNextOfAnotherCollection(t *testing.T) {
	for _, test := range []struct{ command, next, collection string }{
		{"devices list", "/v1/certificates", "/v1/devices"},
		{"bundle-ids list", "/v1/bundleIds/B1/profiles", "/v1/bundleIds"},
		{"builds list", "/v1/apps/123456789/betaGroups", "/v1/apps/ID/builds"},
		{"iap list --legacy", "/v1/apps/123456789/inAppPurchasesV2", "/v1/apps/ID/inAppPurchases"},
		{"subscriptions pricing prices list", "/v1/subscriptionOfferCodes/C1/prices", "/v1/subscriptions/ID/prices"},
		{"iap pricing availabilities available-territories", "/v1/subscriptionAvailabilities/A1/availableTerritories", "/v1/inAppPurchaseAvailabilities/ID/availableTerritories"},
		{"review attachments-list", "/v1/devices", "/v1/appStoreReviewDetails/ID/appStoreReviewAttachments"},
		{"analytics reports list", "/v1/analyticsReportRequests//reports", "/v1/analyticsReportRequests/ID/reports"},
		{"analytics segments list", "/v1/analyticsReports/R1/instances", "/v1/analyticsReportInstances/ID/segments"},
		{"alternative-distribution packages versions list", "/v1/alternativeDistributionPackages", "/v1/alternativeDistributionPackages/ID/versions"},
		{"builds links view --type icons", "/v1/builds/B1/icons", "/v1/builds/ID/relationships/icons"},
		{"testflight groups builds list", "/v1/betaGroups/G1/betaTesters", "/v1/betaGroups/ID/builds"},
		{"asset-library images list", "/v1/appAssetLibraries/L1/videos", "/v1/appAssetLibraries/ID/images"},
		{"analytics segments list", "/v1/analyticsReportInstances/segments", "/v1/analyticsReportInstances/ID/segments"},
		{"asset-library placements list", "/v1/devices", "/v1/TYPE/ID/placements"},
		{"localizations placements list", "/v1/appStoreVersionLocalizations/L1/appScreenshotSets", "/v1/appStoreVersionLocalizations/ID/placements"},
	} {
		name, _, _ := strings.Cut(test.command, " --")
		for _, paginate := range []string{"", " --paginate"} {
			args := append(strings.Fields(test.command+paginate), "--next", nextHost+test.next+"?cursor=AQ")
			stdout, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), args...)
			if code != cmd.ExitUsage || stdout != "" || !strings.Contains(stderr, name+": --next must be a URL of "+test.collection+"\n") {
				t.Errorf("%s: code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
			}
		}
	}
}

// Lists that Apple serves below several paths keep accepting each of them.
func TestListsAcceptNextOfTheSameCollectionBelowAnotherPath(t *testing.T) {
	for _, test := range []struct{ command, path string }{
		{"builds list", "/v1/builds"},
		{"builds list", "/v1/apps/123456789/builds"},
		{"iap list --app " + nextHost + "/v1/apps/123456789", "/v1/apps/123456789/inAppPurchasesV2"},
		{"testflight groups list", "/v1/betaGroups"},
		{"testflight groups list", "/v1/apps/123456789/betaGroups"},
		{"xcode-cloud build-runs list", "/v1/ciProducts/P1/buildRuns"},
		{"game-center groups achievements list", "/v1/gameCenterGroups/G1/gameCenterAchievementsV2"},
		// The typed name does not change which collection the command reads.
		{"subscriptions pricing price-points list --app 123456789 --subscription-id Pro/Monthly", "/v1/subscriptions/8000000001/pricePoints"},
		{"builds list --app relationships", "/v1/builds"},
	} {
		reg := asctest.NewRegistry(t)
		reg.Register(asctest.GET(test.path, "cursor=AQ"), asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":""}}`))
		_, stderr, code := runWithDeps(t, stubClient(t, reg), append(strings.Fields(test.command), "--next", nextHost+test.path+"?cursor=AQ")...)
		if code != cmd.ExitSuccess {
			t.Errorf("%s --next %s: code=%d stderr=%q", test.command, test.path, code, stderr)
		}
	}
}

// The --next URL decides which subscription is read, so a missing one is not
// explained by --subscription-id.
func TestMissingParentOfNextDoesNotBlameTheIDFlag(t *testing.T) {
	const path = "/v1/subscriptions/8000000001/pricePoints"
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET(path, "cursor=AQ"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'subscriptions' with id '8000000001'"}]}`))
	_, stderr, code := runWithDeps(t, stubClient(t, reg), "subscriptions", "pricing", "price-points", "list", "--app", "123456789", "--subscription-id", "Monthly", "--next", nextHost+path+"?cursor=AQ")
	if code != cmd.ExitNotFound || !strings.Contains(stderr, "8000000001") || strings.Contains(stderr, "--subscription-id") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}

func TestListComparesNextWithTheSelectedAppOrBuild(t *testing.T) {
	reg := asctest.NewRegistry(t)
	app := `{"data":[{"type":"apps","id":"123456789","attributes":{"name":"One","bundleId":"com.example.one"}}]}`
	for range 3 {
		reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=com.example.one", "limit=200"), asctest.JSON(http.StatusOK, app))
	}
	reg.Register(asctest.GET("/v1/apps/123456789/accessibilityDeclarations", "cursor=AQ"), asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":""}}`))
	client := stubClient(t, reg)
	if _, stderr, code := runWithDeps(t, client, "accessibility", "list", "--app", "com.example.one", "--next", nextHost+"/v1/apps/123456789/accessibilityDeclarations?cursor=AQ"); code != cmd.ExitSuccess {
		t.Fatalf("page of the same app: code=%d stderr=%q", code, stderr)
	}
	for _, test := range []struct{ command, next, want string }{
		{"builds list --app com.example.one", "/v1/builds?cursor=AQ&filter%5Bapp%5D=987654321", `"987654321", not of --app "com.example.one"`},
		{"testflight testers list --app com.example.one", "/v1/betaTesters?cursor=AQ&filter%5Bapps%5D=987654321", `"987654321", not of --app "com.example.one"`},
		{"builds test-notes list --build-id B1", "/v1/betaBuildLocalizations?cursor=AQ&filter%5Bbuild%5D=B2", `"B2", not of --build-id "B1"`},
	} {
		stdout, stderr, code := runWithDeps(t, client, append(strings.Fields(test.command), "--next", nextHost+test.next)...)
		if want := "--next is a page of " + test.want; code != cmd.ExitUsage || stdout != "" || !strings.Contains(stderr, want) {
			t.Fatalf("%s: code=%d stdout=%q stderr=%q, want %q", test.command, code, stdout, stderr, want)
		}
	}
}

func TestAppsInfoViewRefusesVersionSelectorsItCannotCheckAgainstNext(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	stdout, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "apps", "info", "view", "--version", "2.0", "--platform", "MAC_OS", "--next", nextHost+"/v1/appStoreVersions/V1/appStoreVersionLocalizations?cursor=AQ")
	if code != cmd.ExitUsage || stdout != "" || !strings.Contains(stderr, "--version cannot be checked against --next") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
