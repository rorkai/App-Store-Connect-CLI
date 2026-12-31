package cmdtest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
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
		{"--version-id", "ver", "--version-localization-id", "loc"},
		{"--version-id", "ver", "--version-localization", "loc"},
		{"--version-id", "ver", "--locale", ""},
		{"--version-id", "ver", "--limit", "5"},
		{"--app", "1", "--locale", "en-US"},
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

func TestPlacementListReadsAWholeVersion(t *testing.T) {
	const (
		english = `{"type":"appAssetLibraryPlacements","id":"p-en","attributes":{"mediaType":"IMAGE","placementType":"APP_SCREENSHOT","state":"ACTIVE","future":1}}`
		second  = `{"type":"appAssetLibraryPlacements","id":"p-en-2","attributes":{"mediaType":"IMAGE","placementType":"APP_SCREENSHOT","state":"ACTIVE"}}`
		image   = `{"type":"appAssetLibraryImages","id":"img"}`
	)
	for _, tc := range []struct {
		name, output string
		args         []string
		want         []string
	}{
		{"every locale", "json", nil, []string{`{"versionId":"ver","localizations":[{"locale":"de-DE","versionLocalizationId":"loc-de","placements":[]},{"locale":"en-US","versionLocalizationId":"loc-en","placements":[` + english + `,` + second + `],"included":[` + image + `]}]}`}},
		{"one locale", "json", []string{"--locale", "de-DE"}, []string{`{"versionId":"ver","localizations":[{"locale":"de-DE","versionLocalizationId":"loc-de","placements":[]}]}`}},
		{"table", "table", nil, []string{"Locale", "de-DE", "p-en-2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/1/appStoreVersions", "filter[versionString]=1.2.3", "filter[platform]=IOS", "limit=10"), asctest.JSON(200, `{"data":[{"type":"appStoreVersions","id":"ver","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{}}`))
			reg.Register(asctest.GET("/v1/appStoreVersions/ver/appStoreVersionLocalizations", "limit=200"), asctest.JSON(200, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-en","attributes":{"locale":"en-US"}},{"type":"appStoreVersionLocalizations","id":"loc-de","attributes":{"locale":"de-DE"}}],"links":{}}`))
			reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc-de/placements", "filter[state]=ACTIVE", "include=image", "limit=200"), asctest.JSON(200, `{"data":[],"links":{}}`))
			if tc.args == nil {
				reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc-en/placements", "filter[state]=ACTIVE", "include=image", "limit=200"), asctest.JSON(200, `{"data":[`+english+`],"included":[`+image+`],"links":{"next":"https://api.appstoreconnect.apple.com/v1/appStoreVersionLocalizations/loc-en/placements?cursor=2"}}`))
				reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc-en/placements", "cursor=2"), asctest.JSON(200, `{"data":[`+second+`],"links":{}}`))
			}
			args := append([]string{"asset-library", "placements", "list", "--app", "1", "--version", "1.2.3", "--state", "ACTIVE", "--include", "image", "--output", tc.output}, tc.args...)
			stdout, stderr, err := runCreativePlacementsFor(t, reg, args...)
			if err != nil || stderr != "" {
				t.Fatalf("error=%v stderr=%q", err, stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout = %s, want %s", stdout, want)
				}
			}
		})
	}
}

func TestPlacementListRefusesARepeatedLocale(t *testing.T) {
	_, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "asset-library", "placements", "list", "--version-id", "ver", "--locale", "", "--locale", "de-DE")
	if code != 2 || !strings.Contains(stderr, "exactly one locale") {
		t.Fatalf("exit = %d, stderr = %q, want a usage error", code, stderr)
	}
}

func TestPlacementListStartsNoLocaleAfterAFailure(t *testing.T) {
	var localizations []string
	for i := range 12 {
		localizations = append(localizations, fmt.Sprintf(`{"type":"appStoreVersionLocalizations","id":"loc-%d","attributes":{"locale":"l-%02d"}}`, i, i))
	}
	var reads atomic.Int32
	client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1/appStoreVersions/ver/appStoreVersionLocalizations" {
			return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.Join(localizations, ",")+`]}`), nil
		}
		reads.Add(1)
		return jsonHTTPResponse(http.StatusBadRequest, `{"errors":[{"status":"400","code":"PARAMETER_ERROR.INVALID","title":"Bad filter"}]}`), nil
	}))
	_, stderr, code := runWithDeps(t, client, "asset-library", "placements", "list", "--version-id", "ver", "--state", "NOPE")
	if code == 0 || reads.Load() > 4 {
		t.Fatalf("exit = %d after %d placement reads, stderr = %q, want a failure after at most 4", code, reads.Load(), stderr)
	}
}
