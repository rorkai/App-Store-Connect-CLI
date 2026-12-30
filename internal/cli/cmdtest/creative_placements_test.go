package cmdtest

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func runCreativePlacements(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := RootCommand("dev")
	root.FlagSet.SetOutput(io.Discard)
	var err error
	stdout, stderr := captureOutput(t, func() {
		if err = root.Parse(args); err == nil {
			err = root.Run(context.Background())
		}
	})
	return stdout, stderr, err
}

// runCreativePlacementsFor runs args on test deps with reg as their client
// and returns what they wrote to the deps streams.
func runCreativePlacementsFor(t *testing.T, reg *asctest.Registry, args ...string) (string, string, error) {
	t.Helper()
	return runRootWithDeps(t, stubClient(t, reg), args...)
}

func TestCreativePlacementsPublicRead(t *testing.T) {
	for _, output := range []string{"json", "table", "markdown"} {
		t.Run(output, func(t *testing.T) {
			body := `{"data":[{"type":"appAssetLibraryPlacements","id":"header-1","attributes":{"mediaType":"IMAGE","placementType":"PRODUCT_PAGE_HEADER_ASSET","placementGroup":"DEFAULT_PROFILE","state":"PREPARE_FOR_SUBMISSION","unknown":null},"relationships":{"image":{"data":{"type":"appAssetLibraryImages","id":"img"}}}}],"included":[{"type":"appAssetLibraryImages","id":"img","attributes":{"future":true}}],"newTopLevel":{"retain":true}}`
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc/placements", "filter[placementType]=PRODUCT_PAGE_HEADER_ASSET,APP_STORE_SEARCH_RESULTS_ASSET", "include=image,video", "limit=1", "sort=placementGroupPosition"),
				asctest.JSON(200, body))
			stdout, stderr, err := runCreativePlacementsFor(t, reg, "asset-library", "placements", "list", "--version-localization-id", "loc", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET,APP_STORE_SEARCH_RESULTS_ASSET", "--include", "image,video", "--sort", "placementGroupPosition", "--limit", "1", "--output", output)
			if err != nil || stderr != "" {
				t.Fatalf("error=%v stderr=%q", err, stderr)
			}
			if output == "json" {
				var got, want any
				_ = json.Unmarshal([]byte(stdout), &got)
				_ = json.Unmarshal([]byte(body), &want)
				g, _ := json.Marshal(got)
				w, _ := json.Marshal(want)
				if string(g) != string(w) {
					t.Fatalf("changed envelope: %s", stdout)
				}
			} else if !strings.Contains(stdout, "PRODUCT_PAGE_HEADER_ASSET") || !strings.Contains(stdout, "DEFAULT_PROFILE") {
				t.Fatalf("missing placement: %s", stdout)
			}
		})
	}
}

func TestCreativePlacementsUsage(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"--version-localization-id", "loc", "--placement-type", "HEADER"},
		{"--version-localization-id", "loc", "--include", "app"},
		{"--version-localization-id", "loc", "--sort", "name"},
		{"--version-localization-id", "loc", "--sort", "referenceName"},
		{"--version-localization-id", "loc", "--sort", ""},
		{"--version-localization-id", "loc", "--state", ""},
		{"--version-localization-id", "loc", "--state", "active"},
		{"--version-localization-id", "loc", "--image-id", "img,"},
		{"--version-localization-id", "loc", "--video-id", "../apps"},
		{"--version-localization-id", "loc", "--placement-id", "a b"},
		{"--version-localization-id", "loc", "--limit", "-1"},
		{"--version-localization-id", "../apps"},
		{"--version-localization-id", "loc", "--custom-page-localization-id", "page"},
		{"--version-localization-id", "loc", "--version-localization", "other"},
		{"--event-localization-id", "loc", "--event-localization", "other"},
		{"--image-id", "img", "--video-id", "vid"},
		{"--retention-message-version-id", "version", "--paginate"},
		{"--retention-message-version-id", "version", "--state", "FAILED"},
		{"--retention-message-version-id", "version", "--image-id", "img"},
		{"--retention-message-version-id", "version", "--event-localization", "e"},
		{"--next", "https://evil.example/v1/apps"},
		{"--next", "https://api.appstoreconnect.apple.com/v1/apps", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
		{"--next", "https://api.appstoreconnect.apple.com/v1/apps", "--state", "ASSET_PROCESSING"},
		{"--next", "https://api.appstoreconnect.apple.com/v1/apps", "--sort", "createdDate"},
		{"--next", "https://api.appstoreconnect.apple.com/v1/apps", "--placement-id", "place"},
		{"--next", "https://api.appstoreconnect.apple.com/v1/apps", "--version-localization-id", "loc", "--video-id", "vid"},
		{"--version-localization-id", "loc", "--image-id", ""},
		{"--version-localization-id", "loc", "--video-id", " "},
		{"--image-id", "img", "--version-localization-id", ""},
		{"--version-localization-id", ""},
		{"--custom-page-localization-id", ""},
		{"--event-localization-id", ""},
		{"--treatment-localization-id", ""},
		{"--retention-message-version-id", ""},
		{"--image-id", ""},
		{"--video-id", ""},
		{"localizations", "placements", "list", "--next", "https://api.appstoreconnect.apple.com/v1/apps", "--localization-id", ""},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			full := args
			if len(args) == 0 || strings.HasPrefix(args[0], "--") {
				full = append([]string{"asset-library", "placements", "list"}, args...)
			}
			_, stderr, err := runCreativePlacementsFor(t, asctest.NewRegistry(t), full...)
			if !isUsageClassError(err) || stderr == "" {
				t.Fatalf("expected usage before auth, got %v %q", err, stderr)
			}
			if want, ok := placementUsageDiagnostics[strings.Join(args, " ")]; ok {
				if got, _ := shared.DiagnosticFromError(err); string(got.Code)+" "+got.Parameter != want || !strings.Contains(stderr, want[strings.Index(want, " ")+1:]) {
					t.Fatalf("diagnostic = %+v, want %s; stderr %q", got, want, stderr)
				}
			}
		})
	}
}

// placementUsageDiagnostics is the diagnostic each conflict or empty-flag row
// reports, so --error-format json and telemetry name the offending flag.
var placementUsageDiagnostics = map[string]string{
	"--version-localization-id loc --version-localization other":                                        "conflicting_input --version-localization",
	"--event-localization-id loc --event-localization other":                                            "conflicting_input --event-localization",
	"--next https://api.appstoreconnect.apple.com/v1/apps --version-localization-id loc --video-id vid": "conflicting_input --video-id",
	"--version-localization-id loc --image-id ":                                                         "invalid_input --image-id",
	"--version-localization-id loc --video-id  ":                                                        "invalid_input --video-id",
	"--image-id img --version-localization-id ":                                                         "invalid_input --version-localization-id",
	"--version-localization-id ":                                                                        "invalid_input --version-localization-id",
	"--custom-page-localization-id ":                                                                    "invalid_input --custom-page-localization-id",
	"--event-localization-id ":                                                                          "invalid_input --event-localization-id",
	"--treatment-localization-id ":                                                                      "invalid_input --treatment-localization-id",
	"--retention-message-version-id ":                                                                   "invalid_input --retention-message-version-id",
	"--image-id ":                                                                                       "invalid_input --image-id",
	"--video-id ":                                                                                       "invalid_input --video-id",
	"localizations placements list --next https://api.appstoreconnect.apple.com/v1/apps --localization-id ": "invalid_input --localization-id",
}

// Every placement read shares Apple's enums, so a value must reach the server
// in any localization context rather than stop as a usage error.
func TestCreativePlacementsListSendsAppleEnumValues(t *testing.T) {
	for _, tc := range []struct{ name, parent, resource, flag, value, query string }{
		{"ad types", "--version-localization-id", "appStoreVersionLocalizations", "--placement-type", "SEARCH_RESULTS_ADS_ASSET,TODAY_TAB_ADS_ASSET", "filter%5BplacementType%5D=SEARCH_RESULTS_ADS_ASSET%2CTODAY_TAB_ADS_ASSET"},
		{"event type outside events", "--version-localization-id", "appStoreVersionLocalizations", "--placement-type", "EVENT_CARD_ASSET", "filter%5BplacementType%5D=EVENT_CARD_ASSET"},
		{"store type on events", "--event-localization-id", "appEventLocalizations", "--placement-type", "APP_SCREENSHOT", "filter%5BplacementType%5D=APP_SCREENSHOT"},
		{"iMessage type on treatments", "--treatment-localization-id", "appStoreVersionExperimentTreatmentLocalizations", "--placement-type", "IMESSAGE_APP_SCREENSHOT", "filter%5BplacementType%5D=IMESSAGE_APP_SCREENSHOT"},
		{"parent includes", "--version-localization-id", "appStoreVersionLocalizations", "--include", "appEventLocalization,appStoreVersionLocalization,appCustomProductPageLocalization,appStoreVersionExperimentTreatmentLocalization,retentionMessageVersion", "include=appEventLocalization%2CappStoreVersionLocalization%2CappCustomProductPageLocalization%2CappStoreVersionExperimentTreatmentLocalization%2CretentionMessageVersion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/"+tc.resource+"/loc/placements", tc.query), asctest.JSON(200, `{"data":[]}`))
			args := []string{"asset-library", "placements", "list", tc.parent, "loc", tc.flag, tc.value}
			stdout, stderr, err := runCreativePlacementsFor(t, reg, args...)
			requests := reg.Requests()
			if len(requests) == 1 && requests[0].URL.RawQuery != tc.query {
				t.Fatalf("raw query = %s, want %s", requests[0].URL.RawQuery, tc.query)
			}
			if err != nil || stderr != "" || len(requests) != 1 || !strings.Contains(stdout, `"data":[]`) {
				t.Fatalf("requests=%d stdout=%s stderr=%s err=%v", len(requests), stdout, stderr, err)
			}
		})
	}
}

func TestPlacementListsSendEachFilterAndSortTheirOperationAllows(t *testing.T) {
	for _, tc := range []struct {
		flags []string
		path  string
		query url.Values
	}{
		{[]string{"--version-localization-id", "loc"}, "/v1/appStoreVersionLocalizations/loc/placements", url.Values{}},
		{[]string{"--version-localization-id", "loc", "--state", "ASSET_PROCESSING, FAILED", "--placement-id", "p1,p2", "--sort", "-createdDate,lastModifiedDate"}, "/v1/appStoreVersionLocalizations/loc/placements", url.Values{"filter[state]": {"ASSET_PROCESSING,FAILED"}, "filter[id]": {"p1,p2"}, "sort": {"-createdDate,lastModifiedDate"}}},
		{[]string{"--version-localization-id", "loc", "--state", "ACTIVE"}, "/v1/appStoreVersionLocalizations/loc/placements", url.Values{"filter[state]": {"ACTIVE"}}},
		{[]string{"--version-localization-id", "loc", "--image-id", "img"}, "/v1/appStoreVersionLocalizations/loc/placements", url.Values{"filter[image]": {"img"}}},
		{[]string{"--custom-page-localization-id", "loc", "--video-id", "vid", "--sort", "-placementGroupPosition"}, "/v1/appCustomProductPageLocalizations/loc/placements", url.Values{"filter[video]": {"vid"}, "sort": {"-placementGroupPosition"}}},
		{[]string{"--treatment-localization-id", "loc"}, "/v1/appStoreVersionExperimentTreatmentLocalizations/loc/placements", url.Values{}},
		{[]string{"--event-localization-id", "loc", "--placement-type", "EVENT_CARD_ASSET"}, "/v1/appEventLocalizations/loc/placements", url.Values{"filter[placementType]": {"EVENT_CARD_ASSET"}}},
		{[]string{"--image-id", "asset"}, "/v1/appAssetLibraryImages/asset/placements", url.Values{}},
		{[]string{"--image-id", "asset", "--placement-type", "RETENTION_MESSAGE_ASSET,APP_SCREENSHOT", "--placement-group", "IPHONE_DUO_PROFILE", "--state", "FAILED", "--placement-id", "p", "--sort", "placementGroupPosition"}, "/v1/appAssetLibraryImages/asset/placements", url.Values{"filter[placementType]": {"RETENTION_MESSAGE_ASSET,APP_SCREENSHOT"}, "filter[placementGroup]": {"IPHONE_DUO_PROFILE"}, "filter[state]": {"FAILED"}, "filter[id]": {"p"}, "sort": {"placementGroupPosition"}}},
		{[]string{"--video-id", "asset", "--placement-type", "TODAY_TAB_ADS_ASSET", "--sort", "-lastModifiedDate"}, "/v1/appAssetLibraryVideos/asset/placements", url.Values{"filter[placementType]": {"TODAY_TAB_ADS_ASSET"}, "sort": {"-lastModifiedDate"}}},
	} {
		t.Run(strings.Join(tc.flags, " "), func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET(tc.path, tc.query.Encode()), asctest.JSON(200, `{"data":[]}`))
			_, stderr, err := runCreativePlacementsFor(t, reg, append([]string{"asset-library", "placements", "list"}, tc.flags...)...)
			if calls := len(reg.Requests()); err != nil || stderr != "" || calls != 1 {
				t.Fatalf("error=%v stderr=%q calls=%d", err, stderr, calls)
			}
		})
	}
}

func TestPlacementListsNameAcceptedValuesWhenAppleRefusesAFilter(t *testing.T) {
	const stateHint = "Hint: App Store Connect filters placements only by these states: ASSET_PROCESSING, FAILED,"
	const typeHint = "Hint: App Store Connect does not filter placements by RETENTION_MESSAGE_ASSET. Leave out --placement-type and read"
	for _, tc := range []struct {
		name, state, placementType, refused, want string
	}{
		{"state", "FAILED,ACTIVE", "", "ACTIVE", stateHint},
		{"state that starts an accepted one", "PARENT_READY", "", "PARENT_READY", stateHint},
		{"placement type", "", "RETENTION_MESSAGE_ASSET,APP_SCREENSHOT", "RETENTION_MESSAGE_ASSET", typeHint},
		{"placement type that starts with the state", "RETENTION", "RETENTION_MESSAGE_ASSET", "RETENTION_MESSAGE_ASSET", typeHint},
		{"another value", "ACTIVE", "", "other", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			args := []string{"asset-library", "placements", "list", "--image-id", "asset"}
			var query []string
			if tc.state != "" {
				args, query = append(args, "--state", tc.state), append(query, "filter[state]="+tc.state)
			}
			if tc.placementType != "" {
				args, query = append(args, "--placement-type", tc.placementType), append(query, "filter[placementType]="+tc.placementType)
			}
			detail := "'" + tc.refused + "' is not a valid filter value"
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/appAssetLibraryImages/asset/placements", query...),
				asctest.JSON(400, `{"errors":[{"status":"400","code":"PARAMETER_ERROR.INVALID","title":"A parameter has an invalid value","detail":"`+detail+`"}]}`))
			_, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code == 0 || !strings.Contains(stderr, detail) || !strings.Contains(stderr, tc.want) || (tc.want == "" && strings.Contains(stderr, "Hint:")) {
				t.Fatalf("exit %d, stderr = %q, want hint %q", code, stderr, tc.want)
			}
		})
	}
}

// A retention message version owns at most one placement, read from a to-one
// endpoint whose JSON must stay Apple's envelope, including null data.
func TestPlacementListReadsRetentionVersionPlacement(t *testing.T) {
	for _, body := range []string{
		`{"data":{"type":"appAssetLibraryPlacements","id":"placement-1","attributes":{"placementType":"RETENTION_MESSAGE_ASSET","placementGroup":"DEFAULT_PROFILE"}},"included":[{"type":"appAssetLibraryImages","id":"img"}],"links":{"self":"x"}}`,
		`{"data":null,"links":{"self":"x"}}`,
	} {
		reg := asctest.NewRegistry(t)
		reg.Register(asctest.GET("/v1/retentionMessageVersions/version/placement", "include=image"), asctest.JSON(200, body))
		stdout, stderr, err := runCreativePlacementsFor(t, reg, "asset-library", "placements", "list", "--retention-message-version-id", "version", "--include", "image")
		var got, want any
		_ = json.Unmarshal([]byte(stdout), &got)
		_ = json.Unmarshal([]byte(body), &want)
		if err != nil || stderr != "" || !reflect.DeepEqual(got, want) {
			t.Fatalf("stdout=%s stderr=%q err=%v", stdout, stderr, err)
		}
	}
}

// Apple's spec lists RETENTION_MESSAGE_ASSET, but production rejects it as a
// placements filter with HTTP 400, so it must stop as a usage error locally.
func TestCreativePlacementsListRejectsRetentionMessageType(t *testing.T) {
	for _, parent := range []string{"--version-localization-id", "--event-localization-id", "--custom-page-localization-id", "--treatment-localization-id"} {
		t.Run(parent, func(t *testing.T) {
			args := []string{"asset-library", "placements", "list", parent, "loc", "--placement-type", "APP_SCREENSHOT,RETENTION_MESSAGE_ASSET"}
			stdout, stderr, err := runCreativePlacementsFor(t, asctest.NewRegistry(t), args...)
			if !isUsageClassError(err) || stdout != "" || !strings.Contains(stderr, "allowed with "+parent+": ") {
				t.Fatalf("expected placement type usage error: %s %s %v", stdout, stderr, err)
			}
		})
	}
}

func TestPlacementListsOmitFiltersTheirOperationRejects(t *testing.T) {
	root := RootCommand("dev")
	for _, tc := range []struct {
		path   []string
		absent []string
	}{
		{[]string{"localizations", "placements", "list"}, []string{"version-localization"}},
		{[]string{"product-pages", "custom-pages", "localizations", "placements", "list"}, []string{"custom-page-localization"}},
		{[]string{"product-pages", "experiments", "treatments", "localizations", "placements", "list"}, []string{"treatment-localization"}},
		{[]string{"app-events", "localizations", "placements", "list"}, []string{"event-localization"}},
		{[]string{"asset-library", "images", "placements"}, []string{"image-id"}},
		{[]string{"asset-library", "videos", "placements"}, []string{"video-id"}},
	} {
		command := findSubcommand(root, tc.path...)
		if command == nil {
			t.Fatalf("missing command %v", tc.path)
		}
		for _, name := range tc.absent {
			if command.FlagSet.Lookup(name) != nil {
				t.Fatalf("%v binds --%s, which Apple does not accept on this operation", tc.path, name)
			}
		}
	}
}

func TestCreativePlacementsRejectOverLimitBeforeAuth(t *testing.T) {
	for _, path := range [][]string{
		{"localizations", "placements", "list"},
		{"product-pages", "custom-pages", "localizations", "placements", "list"},
	} {
		t.Run(strings.Join(path, " "), func(t *testing.T) {
			args := append(path, "--localization-id", "loc", "--limit", "201")
			stdout, stderr, err := runCreativePlacementsFor(t, asctest.NewRegistry(t), args...)
			if !isUsageClassError(err) || stdout != "" || !strings.Contains(stderr, "--limit") {
				t.Fatalf("expected over-limit usage before auth, got stdout=%q stderr=%q error=%v", stdout, stderr, err)
			}
		})
	}
}

func TestCreativePlacementsPaginateEmptyAndAPIError(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc/placements", "limit=200"),
		asctest.JSON(200, `{"data":[],"links":{"next":"https://api.appstoreconnect.apple.com/v1/appStoreVersionLocalizations/loc/placements?cursor=2"}}`))
	reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc/placements", "cursor=2"), asctest.JSON(200, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc/placements"),
		asctest.JSON(403, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Denied"}]}`))
	stdout, _, err := runCreativePlacementsFor(t, reg, "asset-library", "placements", "list", "--version-localization-id", "loc", "--paginate")
	calls := len(reg.Requests())
	if err != nil || calls != 2 || !strings.Contains(stdout, `"data":[]`) {
		t.Fatalf("empty pages failed %s %v %d", stdout, err, calls)
	}
	stdout, _, err = runCreativePlacementsFor(t, reg, "asset-library", "placements", "list", "--version-localization-id", "loc")
	if err == nil || stdout != "" {
		t.Fatalf("API error accepted: %s %v", stdout, err)
	}
}

func TestCustomPageCreativePlacements(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appCustomProductPageLocalizations/loc/placements", "filter[placementType]=PRODUCT_PAGE_HEADER_ASSET"), asctest.JSON(200, `{"data":[]}`))
	stdout, stderr, err := runCreativePlacementsFor(t, reg, "asset-library", "placements", "list", "--custom-page-localization-id", "loc", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET")
	if err != nil || stderr != "" || !strings.Contains(stdout, `"data":[]`) {
		t.Fatalf("failed: %s %s %v", stdout, stderr, err)
	}
}

// Regression: view drops a query param from the spec, or JSON stops being Apple's envelope.
func TestCreativePlacementViewReadsOneResource(t *testing.T) {
	const body = `{"data":{"type":"appAssetLibraryPlacements","id":"placement-1","attributes":{"mediaType":"IMAGE","placementType":"PRODUCT_PAGE_HEADER_ASSET","placementGroup":"DEFAULT_PROFILE","state":"READY","unknown":null}},"included":[{"type":"appAssetLibraryImages","id":"img","attributes":{"future":true}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/appAssetLibraryPlacements/placement-1"},"newTopLevel":{"retain":true}}`
	for _, group := range []string{"asset-library placements"} {
		for _, output := range []string{"json", "table"} {
			t.Run(group+" "+output, func(t *testing.T) {
				reg := asctest.NewRegistry(t)
				reg.Register(asctest.GET("/v1/appAssetLibraryPlacements/placement-1", "fields[appAssetLibraryPlacements]=state,image,retentionMessageVersion", "include=image,appEventLocalization,retentionMessageVersion"),
					asctest.JSON(200, body))
				args := append(strings.Fields(group), "view", "--id", "placement-1", "--include", "image,appEventLocalization,retentionMessageVersion", "--fields", "state,image,retentionMessageVersion", "--output", output)
				stdout, stderr, err := runCreativePlacementsFor(t, reg, args...)
				if err != nil || stderr != "" {
					t.Fatalf("error=%v stderr=%q", err, stderr)
				}
				if output == "table" {
					if !strings.Contains(stdout, "placement-1") || !strings.Contains(stdout, "PRODUCT_PAGE_HEADER_ASSET") {
						t.Fatalf("missing placement: %s", stdout)
					}
					return
				}
				var got, want any
				if err := json.Unmarshal([]byte(stdout), &got); err != nil {
					t.Fatalf("stdout=%q: %v", stdout, err)
				}
				_ = json.Unmarshal([]byte(body), &want)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("changed envelope: %s", stdout)
				}
			})
		}
	}
}

// Regression: view prints a collection, an empty body, or an API failure as a successful read.
func TestCreativePlacementViewRefusesFalseSuccess(t *testing.T) {
	for name, response := range map[string]struct {
		status int
		body   string
	}{
		"collection": {200, `{"data":[{"type":"appAssetLibraryPlacements","id":"placement-1"}]}`},
		"wrong type": {200, `{"data":{"type":"apps","id":"placement-1"}}`},
		"empty":      {200, `{}`},
		"not found":  {404, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not found"}]}`},
	} {
		t.Run(name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/appAssetLibraryPlacements/placement-1"), asctest.JSON(response.status, response.body))
			stdout, _, err := runCreativePlacementsFor(t, reg, "asset-library", "placements", "view", "--id", "placement-1")
			if err == nil || isUsageClassError(err) || stdout != "" {
				t.Fatalf("stdout=%q err=%v", stdout, err)
			}
		})
	}
}

// Regression: bad input reaches auth or the network, or an unsupported value is silently dropped.
func TestCreativePlacementViewUsage(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"--id", "   "},
		{"--id", "../apps"},
		{"--id", "placement-1", "--include", "app"},
		{"--id", "placement-1", "--include", "image,"},
		{"--id", "placement-1", "--fields", "placementGroupPosition"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			full := append([]string{"asset-library", "placements", "view"}, args...)
			_, stderr, err := runCreativePlacementsFor(t, asctest.NewRegistry(t), full...)
			if !isUsageClassError(err) || !strings.Contains(stderr, "asset-library placements view: ") {
				t.Fatalf("expected usage before auth, got %v %q", err, stderr)
			}
		})
	}
}
