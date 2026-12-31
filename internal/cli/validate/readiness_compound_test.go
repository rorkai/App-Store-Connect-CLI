package validate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

func TestBuildReadinessReport_UsesCompoundReadsWithoutFallbacks(t *testing.T) {
	var mu sync.Mutex
	requests := make(map[string]int)
	queries := make(map[string]string)
	var versionQueries []string

	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		requests[req.URL.Path]++
		queries[req.URL.Path] = req.URL.Query().Encode()
		if req.URL.Path == "/v1/appStoreVersions/ver-1" {
			versionQueries = append(versionQueries, req.URL.Query().Encode())
		}
		mu.Unlock()

		switch req.URL.Path {
		case "/v1/appStoreVersions/ver-1":
			return buildsJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "ver-1",
					"attributes": {"platform":"IOS","versionString":"1.0","appVersionState":"PREPARE_FOR_SUBMISSION","copyright":"2026 Test"},
					"relationships": {
						"app": {"data":{"type":"apps","id":"app-1"}},
						"build": {"data":{"type":"builds","id":"build-1"}},
						"appStoreReviewDetail": {"data":{"type":"appStoreReviewDetails","id":"review-1"}}
					}
				},
				"included": [
					{"type":"builds","id":"build-1","attributes":{"version":"1.0","processingState":"VALID","expired":false,"usesNonExemptEncryption":false}},
					{"type":"appStoreReviewDetails","id":"review-1","attributes":{"contactFirstName":"A","contactLastName":"B","contactEmail":"a@example.com","contactPhone":"123"}}
				]
			}`)
		case "/v1/appStoreVersions/ver-1/appStoreVersionLocalizations":
			return buildsJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "appStoreVersionLocalizations",
					"id": "ver-loc-1",
					"attributes": {"locale":"en-US","description":"Description","keywords":"keyword","whatsNew":"Notes","supportUrl":"https://example.com/support"},
					"relationships": {
						"appScreenshotSets": {"data":[],"meta":{"paging":{"total":0,"limit":50}}},
						"appPreviewSets": {"data":[],"meta":{"paging":{"total":0,"limit":50}}},
						"placements": {"data":[],"meta":{"paging":{"total":0,"limit":50}}}
					}
				}],
				"included": []
			}`)
		case "/v1/apps/app-1/appInfos":
			return buildsJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "appInfos",
					"id": "info-1",
					"attributes": {"state":"PREPARE_FOR_SUBMISSION"},
					"relationships": {
						"app": {"data":{"type":"apps","id":"app-1"}},
						"ageRatingDeclaration": {"data":{"type":"ageRatingDeclarations","id":"age-1"}},
						"appInfoLocalizations": {"data":[{"type":"appInfoLocalizations","id":"info-loc-1"}],"meta":{"paging":{"total":1,"limit":50}}},
						"primaryCategory": {"data":{"type":"appCategories","id":"cat-1"}}
					}
				}],
				"included": [
					{"type":"apps","id":"app-1","attributes":{"primaryLocale":"en-US","contentRightsDeclaration":"DOES_NOT_USE_THIRD_PARTY_CONTENT"}},
					{"type":"ageRatingDeclarations","id":"age-1","attributes":{"advertising":false}},
					{"type":"appInfoLocalizations","id":"info-loc-1","attributes":{"locale":"en-US","name":"My App","privacyPolicyUrl":"https://example.com/privacy"}},
					{"type":"appCategories","id":"cat-1","attributes":{}}
				]
			}`)
		case "/v1/apps/app-1/appPriceSchedule":
			return buildsJSONResponse(http.StatusOK, `{"data":{"type":"appPriceSchedules","id":"schedule-1"}}`)
		case "/v1/appPriceSchedules/schedule-1/baseTerritory":
			return buildsJSONResponse(http.StatusOK, `{"data":{"type":"territories","id":"USA"}}`)
		case "/v1/appPriceSchedules/schedule-1/manualPrices":
			return buildsJSONResponse(http.StatusOK, `{
				"data":[{"type":"appPrices","id":"price-1","attributes":{"startDate":"2026-01-01","manual":true},"relationships":{"appPricePoint":{"data":{"type":"appPricePoints","id":"point-1"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],
				"included":[{"type":"appPricePoints","id":"point-1","attributes":{"customerPrice":"4.99"}}]
			}`)
		case "/v1/apps/app-1/appStoreVersions":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"ver-1","attributes":{"platform":"IOS"}}],"links":{"next":""}}`)
		case "/v1/builds/build-1":
			return buildsJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{}},"included":[]}`)
		default:
			return buildsJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
		}
	}))

	restoreAvailability := SetFetchAvailableTerritoriesFunc(func(context.Context, *asc.Client, string) (string, int, error) {
		return "availability-1", 1, nil
	})
	t.Cleanup(restoreAvailability)
	pricingTerritoryFetches := 0
	restorePricingTerritories := SetFetchPricingTerritoriesFunc(func(context.Context, *asc.Client) ([]string, error) {
		pricingTerritoryFetches++
		return []string{"USA", "CAN"}, nil
	})
	t.Cleanup(restorePricingTerritories)
	restoreSubscriptions := SetFetchSubscriptionsFunc(func(context.Context, *asc.Client, string) ([]validation.Subscription, error) {
		return nil, nil
	})
	t.Cleanup(restoreSubscriptions)
	restoreIAPs := SetFetchIAPsFunc(func(context.Context, *asc.Client, string) ([]validation.IAP, error) {
		return nil, nil
	})
	t.Cleanup(restoreIAPs)

	report, err := BuildReadinessReportWith(context.Background(), readinessTestDeps(client), ReadinessOptions{AppID: "app-1", VersionID: "ver-1", Deep: true})
	if err != nil {
		t.Fatalf("BuildReadinessReport() error = %v", err)
	}
	if report.Deep == nil {
		t.Fatal("deep readiness omitted public IAP attachment evidence")
	}
	check := deepCheckByID(t, *report.Deep, "iap.first_type_app_version_attachment")
	if check.Status != validation.DeepStatusNotApplicable || check.Source != validation.DeepSourcePublicAPI {
		t.Fatalf("IAP evidence = %#v", check)
	}
	deep, _ := buildDeepValidation(context.Background(), report, nil, validation.DeepSessionUnavailable)
	if got := deepCheckByID(t, deep, check.ID); got.Status != check.Status {
		t.Fatalf("lost public IAP evidence: %#v", got)
	}
	if !report.AppPricingKnown || !report.HasPaidAppPrice {
		t.Fatalf("app pricing evidence = known %t paid %t, want known paid pricing", report.AppPricingKnown, report.HasPaidAppPrice)
	}

	if got := queries["/v1/appStoreVersions/ver-1"]; got != "include=app%2Cbuild%2CappStoreReviewDetail" {
		t.Fatalf("unexpected version compound query: %q", got)
	}
	if len(versionQueries) != 1 || versionQueries[0] != "include=app%2Cbuild%2CappStoreReviewDetail" {
		t.Fatalf("unexpected version queries: %v", versionQueries)
	}
	if got := queries["/v1/appStoreVersions/ver-1/appStoreVersionLocalizations"]; got != "include=appScreenshotSets%2CappPreviewSets%2Cplacements&limit=200&limit%5BappPreviewSets%5D=50&limit%5BappScreenshotSets%5D=50&limit%5Bplacements%5D=50" {
		t.Fatalf("unexpected version localizations compound query: %q", got)
	}
	if got := queries["/v1/apps/app-1/appInfos"]; got != "include=app%2CageRatingDeclaration%2CappInfoLocalizations%2CprimaryCategory&limit%5BappInfoLocalizations%5D=50" {
		t.Fatalf("unexpected app-info compound query: %q", got)
	}
	totalRequests := 0
	for _, count := range requests {
		totalRequests += count
	}
	if totalRequests != 9 {
		t.Fatalf("compound readiness request count = %d, want 9 (version, version localizations, app infos, app version history, price schedule, base territory, manual prices, custom product pages, build bundles)", totalRequests)
	}
	if got := requests["/v1/appPriceSchedules/schedule-1/manualPrices"]; got != 1 {
		t.Fatalf("manual price reads = %d, want 1 (reused for base price presence and deep paid evidence)", got)
	}
	if got := queries["/v1/appPriceSchedules/schedule-1/manualPrices"]; got != "fields%5BappPricePoints%5D=customerPrice%2Cproceeds%2Cterritory&fields%5BappPrices%5D=manual%2CstartDate%2CendDate%2CappPricePoint%2Cterritory&fields%5Bterritories%5D=currency&include=appPricePoint%2Cterritory&limit=200" {
		t.Fatalf("unexpected current pricing query: %q", got)
	}
	if pricingTerritoryFetches != 1 {
		t.Fatalf("pricing territory fetches = %d, want 1", pricingTerritoryFetches)
	}

	for _, path := range []string{
		"/v1/apps/app-1",
		"/v1/appInfos/info-1/appInfoLocalizations",
		"/v1/appInfos/info-1/relationships/primaryCategory",
		"/v1/appInfos/info-1/ageRatingDeclaration",
		"/v1/appStoreVersions/ver-1/appStoreReviewDetail",
		"/v1/appStoreVersions/ver-1/build",
		"/v1/appStoreVersionLocalizations/ver-loc-1/appScreenshotSets",
		"/v1/appStoreVersionLocalizations/ver-loc-1/appPreviewSets",
		"/v1/appStoreVersionLocalizations/ver-loc-1/placements",
	} {
		if got := requests[path]; got != 0 {
			t.Fatalf("expected compound response to avoid %s, got %d request(s)", path, got)
		}
	}
}

func TestFetchVersionReadinessData_MissingOrAmbiguousMemberFallsBackOnlyForReviewDetails(t *testing.T) {
	tests := []struct {
		name     string
		included string
	}{
		{name: "missing included member", included: `[]`},
		{
			name: "duplicate included member",
			included: `[
				{"type":"appStoreReviewDetails","id":"review-1","attributes":{}},
				{"type":"appStoreReviewDetails","id":"review-1","attributes":{}}
			]`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			requests := make(map[string]int)
			queries := make(map[string]string)
			client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				requests[req.URL.Path]++
				queries[req.URL.Path] = req.URL.Query().Encode()
				mu.Unlock()

				switch req.URL.Path {
				case "/v1/appStoreVersions/ver-1":
					return buildsJSONResponse(http.StatusOK, fmt.Sprintf(`{
						"data": {
							"type":"appStoreVersions",
							"id":"ver-1",
							"attributes":{"platform":"IOS","versionString":"1.0"},
							"relationships": {
								"appStoreVersionLocalizations":{"data":[],"meta":{"paging":{"total":0,"limit":50}}},
								"build":{"data":null},
								"appStoreReviewDetail":{"data":{"type":"appStoreReviewDetails","id":"review-1"}}
							}
						},
						"included": %s
					}`, test.included))
				case "/v1/appStoreVersions/ver-1/appStoreReviewDetail":
					return buildsJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
				default:
					return buildsJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_REQUEST"}]}`)
				}
			}))

			result, err := fetchVersionReadinessDataWithBinding(withReadinessRequestGate(context.Background()), client, "ver-1", nil, "", "", false)
			if err != nil {
				t.Fatalf("fetchVersionReadinessDataWithBinding() error = %v", err)
			}
			if result.reviewDetails != nil {
				t.Fatalf("expected NotFound fallback to preserve absent review details, got %+v", result.reviewDetails)
			}
			if got := queries["/v1/appStoreVersions/ver-1"]; got != "include=build%2CappStoreReviewDetail" {
				t.Fatalf("unexpected version compound query: %q", got)
			}
			if got := requests["/v1/appStoreVersions/ver-1/appStoreReviewDetail"]; got != 1 {
				t.Fatalf("expected one review-detail fallback, got %d", got)
			}
			for _, path := range []string{
				"/v1/appStoreVersions/ver-1/appStoreVersionLocalizations",
				"/v1/appStoreVersions/ver-1/build",
			} {
				if got := requests[path]; got != 0 {
					t.Fatalf("expected no unrelated fallback for %s, got %d request(s)", path, got)
				}
			}
		})
	}
}

func TestFetchAppInfoReadinessData_MissingIncludedAgeRatingFallsBackOnlyForAgeRating(t *testing.T) {
	var mu sync.Mutex
	requests := make(map[string]int)
	queries := make(map[string]string)
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		requests[req.URL.Path]++
		queries[req.URL.Path] = req.URL.Query().Encode()
		mu.Unlock()

		switch req.URL.Path {
		case "/v1/apps/app-1/appInfos":
			return buildsJSONResponse(http.StatusOK, `{
				"data": [{
					"type":"appInfos",
					"id":"info-1",
					"attributes":{"state":"PREPARE_FOR_SUBMISSION"},
					"relationships": {
						"app":{"data":{"type":"apps","id":"app-1"}},
						"ageRatingDeclaration":{"data":{"type":"ageRatingDeclarations","id":"age-1"}},
						"appInfoLocalizations":{"data":[],"meta":{"paging":{"total":0,"limit":50}}},
						"primaryCategory":{"data":null}
					}
				}],
				"included":[{"type":"apps","id":"app-1","attributes":{"primaryLocale":"en-US"}}]
			}`)
		case "/v1/appInfos/info-1/ageRatingDeclaration":
			return buildsJSONResponse(http.StatusOK, `{"data":{"type":"ageRatingDeclarations","id":"age-1","attributes":{"advertising":false}}}`)
		default:
			return buildsJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_REQUEST"}]}`)
		}
	}))

	result, err := fetchAppInfoReadinessData(withReadinessRequestGate(context.Background()), client, "app-1")
	if err != nil {
		t.Fatalf("fetchAppInfoReadinessData() error = %v", err)
	}
	if result.ageRatingDeclaration == nil || result.ageRatingDeclaration.Advertising == nil || *result.ageRatingDeclaration.Advertising {
		t.Fatalf("expected age-rating fallback data, got %+v", result.ageRatingDeclaration)
	}
	if got := queries["/v1/apps/app-1/appInfos"]; got != "include=app%2CageRatingDeclaration%2CappInfoLocalizations%2CprimaryCategory&limit%5BappInfoLocalizations%5D=50" {
		t.Fatalf("unexpected app-info compound query: %q", got)
	}
	if got := requests["/v1/appInfos/info-1/ageRatingDeclaration"]; got != 1 {
		t.Fatalf("expected one age-rating fallback, got %d", got)
	}
	for _, path := range []string{
		"/v1/apps/app-1",
		"/v1/appInfos/info-1/appInfoLocalizations",
		"/v1/appInfos/info-1/relationships/primaryCategory",
	} {
		if got := requests[path]; got != 0 {
			t.Fatalf("expected no unrelated fallback for %s, got %d request(s)", path, got)
		}
	}
}

func TestFetchVersionLocalizationsWithMedia_CompoundSkipsEmptyAndFallsBackOnOverflow(t *testing.T) {
	var mu sync.Mutex
	requests := make(map[string]int)
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		requests[req.URL.Path]++
		mu.Unlock()

		switch req.URL.Path {
		case "/v1/appStoreVersions/ver-1/appStoreVersionLocalizations":
			return buildsJSONResponse(http.StatusOK, `{
				"data":[
					{"type":"appStoreVersionLocalizations","id":"loc-empty","attributes":{"locale":"en-US"},"relationships":{
						"appScreenshotSets":{"data":[],"meta":{"paging":{"total":0,"limit":50}}},
						"appPreviewSets":{"data":[],"meta":{"paging":{"total":0,"limit":50}}},
						"placements":{"data":[],"meta":{"paging":{"total":0,"limit":50}}}
					}},
					{"type":"appStoreVersionLocalizations","id":"loc-inline","attributes":{"locale":"fr-FR"},"relationships":{
						"appScreenshotSets":{"data":[],"meta":{"paging":{"total":0,"limit":50}}},
						"appPreviewSets":{"data":[],"meta":{"paging":{"total":0,"limit":50}}},
						"placements":{"data":[
							{"type":"appAssetLibraryPlacements","id":"place-shot"},
							{"type":"appAssetLibraryPlacements","id":"place-other"}
						],"meta":{"paging":{"total":2,"limit":50}}}
					}},
					{"type":"appStoreVersionLocalizations","id":"loc-sparse","attributes":{"locale":"de-DE"},"relationships":{
						"appScreenshotSets":{"data":[]},"appPreviewSets":{"data":[]},
						"placements":{"data":[{"type":"appAssetLibraryPlacements","id":"failed"}]}
					}},
					{"type":"appStoreVersionLocalizations","id":"loc-overflow","attributes":{"locale":"en-GB"},"relationships":{
						"appScreenshotSets":{"data":[{"type":"appScreenshotSets","id":"set-1"}],"meta":{"paging":{"total":1,"limit":50}}},
						"appPreviewSets":{"data":[],"meta":{"paging":{"total":0,"limit":50}}},
						"placements":{"data":[{"type":"appAssetLibraryPlacements","id":"place-partial"}],"meta":{"paging":{"total":53,"limit":50}}}
					}}
				],
				"included":[
					{"type":"appAssetLibraryPlacements","id":"place-shot","attributes":{"placementType":"APP_SCREENSHOT","placementGroup":"IPHONE_67","state":"ACTIVE","stateDetails":[]}},
					{"type":"appAssetLibraryPlacements","id":"failed","attributes":{"state":"FAILED"}},
					{"type":"appAssetLibraryPlacements","id":"place-other","attributes":{"placementType":"APP_CLIP","placementGroup":"APP_CLIP","state":"ACTIVE","stateDetails":[]}}
				]
			}`)
		case "/v1/appStoreVersionLocalizations/loc-overflow/appScreenshotSets":
			return buildsJSONResponse(http.StatusOK, `{
				"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_67"},
					"relationships":{"appScreenshots":{"data":[{"type":"appScreenshots","id":"shot-1"}]}}}],
				"included":[{"type":"appScreenshots","id":"shot-1","attributes":{"fileName":"shot.png","assetDeliveryState":{"state":"COMPLETE"}}}]
			}`)
		case "/v1/appStoreVersionLocalizations/loc-sparse/placements":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"appAssetLibraryPlacements","id":"failed","attributes":{"placementType":"APP_SCREENSHOT","state":"FAILED"}}]}`)
		case "/v1/appStoreVersionLocalizations/loc-overflow/placements":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"appAssetLibraryPlacements","id":"place-full","attributes":{"placementType":"APP_PREVIEW","placementGroup":"IPHONE_67","state":"COMPLETE","stateDetails":[]}}]}`)
		default:
			return buildsJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_REQUEST"}]}`)
		}
	}))

	ctx := withReadinessRequestGate(context.Background())
	locs, preloadedPlacements, err := fetchVersionLocalizationsWithMedia(ctx, client, "ver-1")
	if err != nil {
		t.Fatalf("fetchVersionLocalizationsWithMedia() error = %v", err)
	}
	if len(locs) != 4 {
		t.Fatalf("got %d localizations, want 4", len(locs))
	}
	sets, err := fetchScreenshotSets(ctx, client, locs)
	if err != nil {
		t.Fatalf("fetchScreenshotSets() error = %v", err)
	}
	if len(sets) != 1 || sets[0].LocalizationID != "loc-overflow" {
		t.Fatalf("unexpected screenshot sets: %+v", sets)
	}
	media, err := fetchMediaDeliveryWithPlacements(ctx, client, locs, preloadedPlacements)
	if err != nil {
		t.Fatalf("fetchMediaDeliveryWithPlacements() error = %v", err)
	}
	if len(media.placements) != 3 || media.placements[0].ID != "place-shot" || media.placements[2].ID != "place-full" ||
		media.placements[1].ID != "failed" || media.placements[1].State != "FAILED" || media.placements[1].PlacementType != "APP_SCREENSHOT" {
		t.Fatalf("unexpected placements: %+v", media.placements)
	}
	for _, uncalled := range []string{
		"/v1/appStoreVersionLocalizations/loc-empty/appScreenshotSets",
		"/v1/appStoreVersionLocalizations/loc-empty/appPreviewSets",
		"/v1/appStoreVersionLocalizations/loc-empty/placements",
		"/v1/appStoreVersionLocalizations/loc-inline/appScreenshotSets",
		"/v1/appStoreVersionLocalizations/loc-inline/appPreviewSets",
		"/v1/appStoreVersionLocalizations/loc-inline/placements",
		"/v1/appStoreVersionLocalizations/loc-overflow/appPreviewSets",
	} {
		if got := requests[uncalled]; got != 0 {
			t.Fatalf("expected %s to be skipped by compound read, got %d", uncalled, got)
		}
	}
}

func TestLocalizationMediaIncludeAccess(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusBadRequest, http.StatusInternalServerError, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Query().Get("include") != "" {
					return buildsJSONResponse(status, fmt.Sprintf(`{"errors":[{"status":"%d"}]}`, status))
				}
				return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc"}]}`)
			}))
			locs, placements, err := fetchVersionLocalizationsWithMedia(context.Background(), client, "version")
			if status == http.StatusTooManyRequests {
				if calls != 1 || !asc.IsRetryable(err) {
					t.Fatalf("expected rate limit without extra reads, calls=%d err=%v", calls, err)
				}
			} else if err != nil || calls != 2 || len(locs) != 1 || locs[0].ID != "loc" || len(placements) != 0 {
				t.Fatalf("expected plain localization with media still unresolved, calls=%d locs=%v placements=%v err=%v", calls, locs, placements, err)
			}
		})
	}
}

func TestResolveMultipleAppInfos_UsesVersionStateSelection(t *testing.T) {
	requests := 0
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.URL.Path != "/v1/apps/app-1/appInfos" {
			return buildsJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_REQUEST"}]}`)
		}
		return buildsJSONResponse(http.StatusOK, `{
			"data":[
				{"type":"appInfos","id":"info-draft","attributes":{"state":"PREPARE_FOR_SUBMISSION"},"relationships":{
					"app":{"data":{"type":"apps","id":"app-1"}},
					"ageRatingDeclaration":{"data":{"type":"ageRatingDeclarations","id":"age-draft"}},
					"appInfoLocalizations":{"data":[],"meta":{"paging":{"total":0,"limit":50}}},
					"primaryCategory":{"data":null}
				}},
				{"type":"appInfos","id":"info-live","attributes":{"state":"READY_FOR_DISTRIBUTION"},"relationships":{
					"ageRatingDeclaration":{"data":{"type":"ageRatingDeclarations","id":"age-live"}},
					"appInfoLocalizations":{"data":[],"meta":{"paging":{"total":0,"limit":50}}},
					"primaryCategory":{"data":null}
				}}
			],
			"included":[
				{"type":"apps","id":"app-1","attributes":{"primaryLocale":"en-US"}},
				{"type":"ageRatingDeclarations","id":"age-draft","attributes":{"advertising":false}},
				{"type":"ageRatingDeclarations","id":"age-live","attributes":{"advertising":true}}
			]
		}`)
	}))

	ctx := withReadinessRequestGate(context.Background())
	result, err := fetchAppInfoReadinessData(ctx, client, "app-1")
	if err != nil {
		t.Fatalf("fetchAppInfoReadinessData() error = %v", err)
	}
	if result.ageRatingDeclaration != nil {
		t.Fatalf("expected multi-app-info age rating to remain deferred, got %+v", result.ageRatingDeclaration)
	}
	if err := resolveMultipleAppInfos(ctx, client, &result, "app-1", "READY_FOR_SALE", false); err != nil {
		t.Fatalf("resolveMultipleAppInfos() error = %v", err)
	}
	if result.appInfoID != "info-live" {
		t.Fatalf("metadata app info = %q, want info-live", result.appInfoID)
	}
	if result.ageRatingDeclaration == nil || result.ageRatingDeclaration.Advertising == nil || !*result.ageRatingDeclaration.Advertising {
		t.Fatalf("expected live app-info age rating, got %+v", result.ageRatingDeclaration)
	}
	if requests != 1 {
		t.Fatalf("request count = %d, want only the compound app-info request", requests)
	}
}

func TestResolveMultipleAppInfos_UnreleasedVersionUsesSoleNonLiveAppInfo(t *testing.T) {
	tests := []struct {
		name          string
		versionState  string
		nextState     string
		otherState    string
		wantAmbiguous bool
	}{
		{name: "next info waiting for review after another platform was submitted", versionState: "PREPARE_FOR_SUBMISSION", nextState: "WAITING_FOR_REVIEW", otherState: "READY_FOR_DISTRIBUTION"},
		{name: "next info in review while another platform is in review", versionState: "PREPARE_FOR_SUBMISSION", nextState: "IN_REVIEW", otherState: "READY_FOR_DISTRIBUTION"},
		{name: "next info rejected after another platform was rejected", versionState: "PREPARE_FOR_SUBMISSION", nextState: "REJECTED", otherState: "READY_FOR_DISTRIBUTION"},
		{name: "two non-live infos stay ambiguous", versionState: "PREPARE_FOR_SUBMISSION", nextState: "REJECTED", otherState: "IN_REVIEW", wantAmbiguous: true},
		{name: "live version keeps the state match", versionState: "READY_FOR_SALE", nextState: "WAITING_FOR_REVIEW", otherState: "PREPARE_FOR_SUBMISSION", wantAmbiguous: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/v1/appInfos/info-next/ageRatingDeclaration" {
					return buildsJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_REQUEST"}]}`)
				}
				return buildsJSONResponse(http.StatusOK, `{"data":{"type":"ageRatingDeclarations","id":"age-next","attributes":{"advertising":true}}}`)
			}))
			result := appInfoReadinessData{response: &asc.AppInfosResponse{Data: []asc.Resource[asc.AppInfoAttributes]{
				{Type: "appInfos", ID: "info-other", Attributes: asc.AppInfoAttributes{"state": tt.otherState}},
				{Type: "appInfos", ID: "info-next", Attributes: asc.AppInfoAttributes{"state": tt.nextState}},
			}}}

			err := resolveMultipleAppInfos(withReadinessRequestGate(context.Background()), client, &result, "app-1", tt.versionState, true)
			if tt.wantAmbiguous {
				var ambiguous *shared.AmbiguousSelectionError
				if !errors.As(err, &ambiguous) {
					t.Fatalf("expected an ambiguous app info error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveMultipleAppInfos() error = %v", err)
			}
			if result.ageRatingDeclaration == nil || result.ageRatingDeclaration.Advertising == nil || !*result.ageRatingDeclaration.Advertising {
				t.Fatalf("expected the non-live app info's age rating, got %+v", result.ageRatingDeclaration)
			}
		})
	}
}

func TestFetchCustomProductPageKeywords_UsesCompoundVersionsAndFallsBackOnOverflow(t *testing.T) {
	var mu sync.Mutex
	requests := make(map[string]int)
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		requests[req.URL.Path]++
		mu.Unlock()

		switch req.URL.Path {
		case "/v1/apps/app-1/appCustomProductPages":
			return buildsJSONResponse(http.StatusOK, `{
				"data":[
					{"type":"appCustomProductPages","id":"cpp-inline","attributes":{"name":"Alpha"},
						"relationships":{"appCustomProductPageVersions":{"data":[{"type":"appCustomProductPageVersions","id":"v-1"}],"meta":{"paging":{"total":1,"limit":50}}}}},
					{"type":"appCustomProductPages","id":"cpp-overflow","attributes":{"name":"Beta"},
						"relationships":{"appCustomProductPageVersions":{"data":[{"type":"appCustomProductPageVersions","id":"v-2"}],"meta":{"paging":{"total":2,"limit":50,"nextCursor":"next"}}}}}
				],
				"included":[
					{"type":"appCustomProductPageVersions","id":"v-1","attributes":{"version":"1","state":"APPROVED"}}
				]
			}`)
		case "/v1/appCustomProductPages/cpp-overflow/appCustomProductPageVersions":
			return buildsJSONResponse(http.StatusOK, `{
				"data":[{"type":"appCustomProductPageVersions","id":"v-2","attributes":{"version":"1","state":"PREPARE_FOR_SUBMISSION"}}]
			}`)
		case "/v1/appCustomProductPageVersions/v-1/appCustomProductPageLocalizations":
			return buildsJSONResponse(http.StatusOK, `{
				"data":[{"type":"appCustomProductPageLocalizations","id":"loc-1","attributes":{"locale":"en-US"},
					"relationships":{"searchKeywords":{"data":[{"type":"appKeywords","id":"music"}],"meta":{"paging":{"total":1}}}}}]
			}`)
		case "/v1/appCustomProductPageVersions/v-2/appCustomProductPageLocalizations":
			return buildsJSONResponse(http.StatusOK, `{
				"data":[{"type":"appCustomProductPageLocalizations","id":"loc-2","attributes":{"locale":"fr-FR"},
					"relationships":{"searchKeywords":{"data":[{"type":"appKeywords","id":"audio"}],"meta":{"paging":{"total":1}}}}}]
			}`)
		default:
			return buildsJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_REQUEST"}]}`)
		}
	}))

	locs, err := fetchCustomProductPageKeywords(withReadinessRequestGate(context.Background()), client, "app-1")
	if err != nil {
		t.Fatalf("fetchCustomProductPageKeywords() error = %v", err)
	}
	if len(locs) != 2 || locs[0].SearchKeywords[0] != "music" || locs[1].SearchKeywords[0] != "audio" {
		t.Fatalf("unexpected CPP localizations: %+v", locs)
	}
	if got := requests["/v1/appCustomProductPages/cpp-inline/appCustomProductPageVersions"]; got != 0 {
		t.Fatalf("expected compound CPP versions to skip cpp-inline versions request, got %d", got)
	}
	if got := requests["/v1/appCustomProductPages/cpp-overflow/appCustomProductPageVersions"]; got != 1 {
		t.Fatalf("expected overflow fallback for cpp-overflow, got %d", got)
	}
}

func TestPopulateBuildMetadata_CombinesBundlesAndEncryptionWithFallback(t *testing.T) {
	t.Run("rate limit stops split reads", func(t *testing.T) {
		calls := 0
		client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			return buildsJSONResponse(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED"}]}`)
		}))
		yes := true
		build := &validation.Build{ID: "build-1", UsesNonExemptEncryption: &yes}
		err := populateBuildMetadata(withReadinessRequestGate(context.Background()), client, build, "IOS")
		if calls != 1 || !asc.IsRetryable(err) {
			t.Fatalf("expected one rate-limited read, calls=%d err=%v", calls, err)
		}
	})

	t.Run("resolves both in one request", func(t *testing.T) {
		var paths []string
		client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			paths = append(paths, req.URL.Path+"?"+req.URL.Query().Encode())
			if req.URL.Path != "/v1/builds/build-1" {
				return buildsJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404"}]}`)
			}
			return buildsJSONResponse(http.StatusOK, `{
				"data":{"type":"builds","id":"build-1","attributes":{},
					"relationships":{"appEncryptionDeclaration":{"data":{"type":"appEncryptionDeclarations","id":"decl-1"}}}},
				"included":[
					{"type":"buildBundles","id":"bundle-1","attributes":{"bundleType":"APP","sdkBuild":"23A339"}},
					{"type":"appEncryptionDeclarations","id":"decl-1","attributes":{"appEncryptionDeclarationState":"APPROVED"}}
				]
			}`)
		}))
		yes := true
		build := &validation.Build{ID: "build-1", UsesNonExemptEncryption: &yes}
		if err := populateBuildMetadata(withReadinessRequestGate(context.Background()), client, build, "IOS"); err != nil {
			t.Fatalf("populateBuildMetadata() error = %v", err)
		}
		if len(paths) != 1 || len(build.Bundles) != 1 || build.AppEncryptionDeclarationID != "decl-1" || build.AppEncryptionDeclarationState != "APPROVED" {
			t.Fatalf("unexpected build metadata paths=%v build=%+v", paths, build)
		}
	})

	for name, response := range map[string]string{
		"missing declaration":       `{"data":{"type":"builds","id":"build-1","attributes":{}},"included":[]}`,
		"missing declaration state": `{"data":{"type":"builds","id":"build-1","relationships":{"appEncryptionDeclaration":{"data":{"type":"appEncryptionDeclarations","id":"decl-2"}}}},"included":[{"type":"appEncryptionDeclarations","id":"decl-2","attributes":{}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			var requests []string
			client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests = append(requests, req.URL.Path)
				switch req.URL.Path {
				case "/v1/builds/build-1":
					return buildsJSONResponse(http.StatusOK, response)
				case "/v1/builds/build-1/appEncryptionDeclaration":
					return buildsJSONResponse(http.StatusOK, `{"data":{"type":"appEncryptionDeclarations","id":"decl-2","attributes":{"appEncryptionDeclarationState":"APPROVED"}}}`)
				default:
					return buildsJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404"}]}`)
				}
			}))
			yes := true
			build := &validation.Build{ID: "build-1", UsesNonExemptEncryption: &yes}
			if err := populateBuildMetadata(withReadinessRequestGate(context.Background()), client, build, "IOS"); err != nil {
				t.Fatalf("populateBuildMetadata() error = %v", err)
			}
			if len(requests) != 2 || build.AppEncryptionDeclarationID != "decl-2" || build.AppEncryptionDeclarationState != "APPROVED" {
				t.Fatalf("unexpected fallback behavior requests=%v build=%+v", requests, build)
			}
		})
	}

	t.Run("combined failure falls back cleanly for bundles without false bundle error", func(t *testing.T) {
		var queries []string
		client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			queries = append(queries, req.URL.Path+"?"+req.URL.Query().Encode())
			switch {
			case req.URL.Path == "/v1/builds/build-1" && req.URL.Query().Get("include") == "buildBundles,appEncryptionDeclaration":
				return buildsJSONResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN"}]}`)
			case req.URL.Path == "/v1/builds/build-1/appEncryptionDeclaration":
				return buildsJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404"}]}`)
			case req.URL.Path == "/v1/builds/build-1" && req.URL.Query().Get("include") == "buildBundles":
				return buildsJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{}},"included":[{"type":"buildBundles","id":"bundle-1","attributes":{"bundleType":"APP","sdkBuild":"23A339"}}]}`)
			default:
				return buildsJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404"}]}`)
			}
		}))
		yes := true
		build := &validation.Build{ID: "build-1", UsesNonExemptEncryption: &yes}
		if err := populateBuildMetadata(withReadinessRequestGate(context.Background()), client, build, "IOS"); err != nil {
			t.Fatalf("populateBuildMetadata() error = %v", err)
		}
		if build.BundlesUnreadReason != "" || len(build.Bundles) != 1 || len(queries) != 3 {
			t.Fatalf("expected clean fallback without false BundlesUnreadReason, queries=%v build=%+v", queries, build)
		}
	})
}
