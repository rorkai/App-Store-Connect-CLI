package cmdtest

import (
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// The old placement paths stay usable until removal: each prints one warning
// naming its asc asset-library placements replacement, then sends the same
// request and prints the same stdout as before.
func TestDeprecatedPlacementPathsWarnAndKeepBehavior(t *testing.T) {
	const list = `{"data":[{"type":"appAssetLibraryPlacements","id":"p","attributes":{"placementType":"PRODUCT_PAGE_HEADER_ASSET"}}],"future":{"kept":true}}`
	const one = `{"data":{"type":"appAssetLibraryPlacements","id":"p","attributes":{"placementGroup":"DEFAULT_PROFILE"}}}`
	const created = `{"data":{"type":"appAssetLibraryPlacements","id":"new","attributes":{"state":"ACTIVE"}}}`
	for _, tc := range []struct {
		args        []string
		replacement string
		routes      []asctest.Matcher
		body        string
		stdout      string
	}{
		{
			[]string{"localizations", "placements", "list", "--localization-id", "loc", "--event-localization", "e"},
			"asc asset-library placements list --version-localization-id ID",
			[]asctest.Matcher{asctest.GET("/v1/appStoreVersionLocalizations/loc/placements", "filter[appEventLocalization]=e")},
			list, list,
		},
		{
			[]string{"product-pages", "custom-pages", "localizations", "placements", "list", "--localization-id", "loc"},
			"asc asset-library placements list --custom-page-localization-id ID",
			[]asctest.Matcher{asctest.GET("/v1/appCustomProductPageLocalizations/loc/placements")},
			list, list,
		},
		{
			[]string{"product-pages", "experiments", "treatments", "localizations", "placements", "list", "--localization-id", "loc"},
			"asc asset-library placements list --treatment-localization-id ID",
			[]asctest.Matcher{asctest.GET("/v1/appStoreVersionExperimentTreatmentLocalizations/loc/placements")},
			list, list,
		},
		{
			[]string{"app-events", "localizations", "placements", "list", "--localization-id", "loc"},
			"asc asset-library placements list --event-localization-id ID",
			[]asctest.Matcher{asctest.GET("/v1/appEventLocalizations/loc/placements")},
			list, list,
		},
		{
			[]string{"asset-library", "images", "placements", "--id", "img", "--video-id", "v"},
			"asc asset-library placements list --image-id ID",
			[]asctest.Matcher{asctest.GET("/v1/appAssetLibraryImages/img/placements", "filter[video]=v")},
			list, list,
		},
		{
			[]string{"asset-library", "videos", "placements", "--id", "vid"},
			"asc asset-library placements list --video-id ID",
			[]asctest.Matcher{asctest.GET("/v1/appAssetLibraryVideos/vid/placements")},
			list, list,
		},
		{
			[]string{"localizations", "placements", "view", "--id", "p"},
			"asc asset-library placements view",
			[]asctest.Matcher{asctest.GET("/v1/appAssetLibraryPlacements/p")},
			one, one,
		},
		{
			[]string{"localizations", "placements", "create", "--localization-id", "loc", "--image-id", "image", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			"asc asset-library placements create --version-localization-id ID",
			[]asctest.Matcher{placementCreateRequest("PRODUCT_PAGE_HEADER_ASSET")},
			created,
			`{"id":"new","created":true,"localizationId":"loc","imageId":"image","placementType":"PRODUCT_PAGE_HEADER_ASSET","placementGroup":"DEFAULT_PROFILE","state":"ACTIVE"}`,
		},
		{
			[]string{"product-pages", "custom-pages", "localizations", "placements", "swap", "--localization-id", "loc", "--placement-id", "p", "--image-id", "image", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET", "--confirm"},
			"asc asset-library placements swap --custom-page-localization-id ID",
			[]asctest.Matcher{asctest.GET("/v1/appAssetLibraryPlacements/p"), asctest.POST("/v1/appAssetLibraryPlacements").JSONBody(`{"data":{"type":"appAssetLibraryPlacements","attributes":{"placementGroup":"DEFAULT_PROFILE","placementType":"PRODUCT_PAGE_HEADER_ASSET"},"relationships":{"appCustomProductPageLocalization":{"data":{"type":"appCustomProductPageLocalizations","id":"loc"}},"image":{"data":{"type":"appAssetLibraryImages","id":"image"}},"placementToSwapOut":{"data":{"type":"appAssetLibraryPlacements","id":"p"}}}}}`)},
			"",
			`{"id":"new","swapped":true,"previousPlacementId":"p","localizationId":"loc","imageId":"image","placementType":"PRODUCT_PAGE_HEADER_ASSET","placementGroup":"DEFAULT_PROFILE","state":"ACTIVE"}`,
		},
		{
			[]string{"localizations", "placements", "reorder", "--localization-id", "loc", "--placement-group", "IPHONE_DUO_PROFILE", "--placement-ids", "b,a"},
			"asc asset-library placements reorder --version-localization-id ID",
			[]asctest.Matcher{asctest.POST("/v1/appAssetLibraryPlacementOrderingRequests").JSONBody(`{"data":{"type":"appAssetLibraryPlacementOrderingRequests","attributes":{"placementGroup":"IPHONE_DUO_PROFILE"},"relationships":{"appStoreVersionLocalization":{"data":{"type":"appStoreVersionLocalizations","id":"loc"}},"orderedPlacements":{"data":[{"type":"appAssetLibraryPlacements","id":"b"},{"type":"appAssetLibraryPlacements","id":"a"}]}}}}`)},
			`{"data":{"type":"appAssetLibraryPlacementOrderingRequests","id":"order"}}`,
			`{"id":"order","reordered":true,"localizationId":"loc","placementGroup":"IPHONE_DUO_PROFILE","placementIds":["b","a"]}`,
		},
		{
			[]string{"app-events", "localizations", "placements", "delete", "--id", "p", "--confirm"},
			"asc asset-library placements delete",
			[]asctest.Matcher{asctest.DELETE("/v1/appAssetLibraryPlacements/p")},
			"", `{"id":"p","deleted":true}`,
		},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			for i, route := range tc.routes {
				switch {
				case len(tc.routes) == 2 && i == 0:
					reg.Register(route, asctest.JSON(200, one))
				case len(tc.routes) == 2:
					reg.Register(route, asctest.JSON(201, created))
				case tc.body == "":
					reg.Register(route, asctest.JSON(204, ""))
				default:
					reg.Register(route, asctest.JSON(200, tc.body))
				}
			}
			stdout, stderr, err := runCreativePlacementsFor(t, reg, append(tc.args, "--output", "json")...)
			old := "asc " + strings.Join(tc.args[:len(tc.args)-countFlagArgs(tc.args)], " ")
			if want := "Warning: `" + old + "` is deprecated. Use `" + tc.replacement + "`.\n"; err != nil || stderr != want {
				t.Fatalf("err=%v stderr=%q, want %q", err, stderr, want)
			}
			if strings.TrimSpace(stdout) != tc.stdout || len(reg.Requests()) != len(tc.routes) {
				t.Fatalf("stdout=%s requests=%d", stdout, len(reg.Requests()))
			}
		})
	}
}

func countFlagArgs(args []string) int {
	for i, arg := range args {
		if strings.HasPrefix(arg, "--") {
			return len(args) - i
		}
	}
	return 0
}
