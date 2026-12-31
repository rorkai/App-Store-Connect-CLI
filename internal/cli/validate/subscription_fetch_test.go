package validate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/handlertest"
)

func TestFetchSubscriptions_BoundsGroupAndMetadataFanOutAndSortsDeterministically(t *testing.T) {
	const delay = 50 * time.Millisecond
	fixture := handlertest.New(t)
	tracker := &requestConcurrencyTracker{}
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1/apps/app-1/subscriptionGroups" {
			return buildsJSONResponse(http.StatusOK, `{"data":[
				{"type":"subscriptionGroups","id":"group-z","attributes":{"referenceName":"Group Z"}},
				{"type":"subscriptionGroups","id":"group-a","attributes":{"referenceName":"Group A"}}
			]}`)
		}
		if err := tracker.wait(req.Context(), delay); err != nil {
			return nil, err
		}

		switch {
		case strings.HasPrefix(req.URL.Path, "/v1/subscriptionGroups/") && strings.HasSuffix(req.URL.Path, "/subscriptions"):
			groupID := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/v1/subscriptionGroups/"), "/subscriptions")
			subscriptionID := strings.TrimPrefix(groupID, "group-")
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-`+subscriptionID+`","attributes":{"name":"Subscription `+subscriptionID+`","productId":"product.`+subscriptionID+`","state":"MISSING_METADATA"}}]}`)
		case strings.HasPrefix(req.URL.Path, "/v1/subscriptionGroups/") && strings.HasSuffix(req.URL.Path, "/subscriptionGroupLocalizations"):
			return buildsJSONResponse(http.StatusOK, `{"data":[]}`)
		case strings.HasSuffix(req.URL.Path, "/appStoreReviewScreenshot"), strings.HasSuffix(req.URL.Path, "/subscriptionAvailability"):
			return buildsJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
		case strings.HasSuffix(req.URL.Path, "/images"),
			strings.HasSuffix(req.URL.Path, "/prices"),
			strings.HasSuffix(req.URL.Path, "/planAvailabilities"),
			strings.HasSuffix(req.URL.Path, "/subscriptionLocalizations"),
			strings.HasSuffix(req.URL.Path, "/introductoryOffers"),
			strings.HasSuffix(req.URL.Path, "/promotionalOffers"),
			strings.HasSuffix(req.URL.Path, "/winBackOffers"):
			return buildsJSONResponse(http.StatusOK, `{"data":[]}`)
		default:
			return fixture.Response("unexpected request: %s", req.URL.Path), nil
		}
	}))

	started := time.Now()
	subscriptions, err := fetchSubscriptions(context.Background(), client, "app-1")
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("fetchSubscriptions() error = %v", err)
	}
	if got := tracker.max.Load(); got != readinessConcurrencyLimit {
		t.Fatalf("maximum in-flight requests = %d, want exactly %d", got, readinessConcurrencyLimit)
	}
	if elapsed >= 800*time.Millisecond {
		t.Fatalf("bounded subscription fan-out took %s; serial delayed fixture time is %s", elapsed, 20*delay)
	}
	if len(subscriptions) != 2 {
		t.Fatalf("got %d subscriptions, want 2", len(subscriptions))
	}
	if subscriptions[0].ID != "sub-a" || subscriptions[0].GroupID != "group-a" {
		t.Fatalf("first subscription is not stably sorted: %+v", subscriptions[0])
	}
	if subscriptions[1].ID != "sub-z" || subscriptions[1].GroupID != "group-z" {
		t.Fatalf("second subscription is not stably sorted: %+v", subscriptions[1])
	}
}

func TestFetchSubscriptionPlanAvailabilitiesPaginatesPlansAndTerritories(t *testing.T) {
	fixture := handlertest.New(t)
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/v1/subscriptions/sub-1/planAvailabilities" && req.URL.Query().Get("cursor") == "next":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPlanAvailabilities","id":"plan-monthly","attributes":{"planType":"MONTHLY","availableInNewTerritories":false}}]}`)
		case req.URL.Path == "/v1/subscriptions/sub-1/planAvailabilities":
			if got := req.URL.Query().Get("limit"); got != "200" {
				return nil, fixture.Errorf("expected plan limit=200, got %q", got)
			}
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPlanAvailabilities","id":"plan-upfront","attributes":{"planType":"UPFRONT","availableInNewTerritories":true}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/subscriptions/sub-1/planAvailabilities?cursor=next"}}`)
		case req.URL.Path == "/v1/subscriptionPlanAvailabilities/plan-upfront/relationships/availableTerritories" && req.URL.Query().Get("cursor") == "next":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"territories","id":"CAN"}]}`)
		case req.URL.Path == "/v1/subscriptionPlanAvailabilities/plan-upfront/relationships/availableTerritories":
			if got := req.URL.Query().Get("limit"); got != "200" {
				return nil, fixture.Errorf("expected territory limit=200, got %q", got)
			}
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/subscriptionPlanAvailabilities/plan-upfront/relationships/availableTerritories?cursor=next"}}`)
		case req.URL.Path == "/v1/subscriptionPlanAvailabilities/plan-monthly/relationships/availableTerritories":
			return buildsJSONResponse(http.StatusOK, `{"data":[]}`)
		default:
			return nil, fixture.Errorf("unexpected request: %s", req.URL.String())
		}
	}))

	plans, status, err := fetchSubscriptionPlanAvailabilities(context.Background(), client, "sub-1")
	if err != nil {
		t.Fatalf("fetchSubscriptionPlanAvailabilities() error = %v", err)
	}
	if !status.Verified || status.SkipReason != "" {
		t.Fatalf("expected verified status, got %+v", status)
	}
	if len(plans) != 2 {
		t.Fatalf("expected two plans, got %+v", plans)
	}
	if plans[0].PlanType != "MONTHLY" || len(plans[0].Territories) != 0 {
		t.Fatalf("unexpected monthly plan: %+v", plans[0])
	}
	if plans[1].PlanType != "UPFRONT" || strings.Join(plans[1].Territories, ",") != "CAN,USA" {
		t.Fatalf("unexpected upfront plan: %+v", plans[1])
	}
}

func TestFetchSubscriptionPlanAvailabilitiesPreservesUnverifiedFallback(t *testing.T) {
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return buildsJSONResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden","detail":"not allowed"}]}`)
	}))

	plans, status, err := fetchSubscriptionPlanAvailabilities(context.Background(), client, "sub-1")
	if err != nil {
		t.Fatalf("fetchSubscriptionPlanAvailabilities() error = %v", err)
	}
	if plans != nil || status.Verified || !strings.Contains(status.SkipReason, "subscription plan availabilities") {
		t.Fatalf("expected unverified fallback with endpoint context, got plans=%+v status=%+v", plans, status)
	}
}

func TestFetchSubscriptionAvailabilityTerritoriesNormalizesTerritoryIDs(t *testing.T) {
	fixture := handlertest.New(t)
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1/subscriptions/sub-1/subscriptionAvailability":
			return buildsJSONResponse(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"availability-1","attributes":{"availableInNewTerritories":true}}}`)
		case "/v1/subscriptionAvailabilities/availability-1/availableTerritories":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"territories","id":" can "},{"type":"territories","id":"fra"}]}`)
		default:
			return nil, fixture.Errorf("unexpected request: %s", req.URL.String())
		}
	}))

	id, territories, availableInNew, status, err := fetchSubscriptionAvailabilityTerritories(context.Background(), client, "sub-1")
	if err != nil {
		t.Fatalf("fetchSubscriptionAvailabilityTerritories() error = %v", err)
	}
	if id != "availability-1" || strings.Join(territories, ",") != "CAN,FRA" {
		t.Fatalf("unexpected normalized availability: id=%q territories=%v", id, territories)
	}
	if availableInNew == nil || !*availableInNew || !status.Verified {
		t.Fatalf("unexpected availability metadata: availableInNew=%v status=%+v", availableInNew, status)
	}
}

func TestFetchSubscriptionAvailabilityTerritoriesRejectsRepeatedNextURL(t *testing.T) {
	requests := 0
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		if requests > 6 {
			return nil, fmt.Errorf("pagination did not stop after %d requests", requests-1)
		}
		return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/subscriptionAvailabilities/availability-1/availableTerritories?cursor=AQ"}}`)
	}))

	_, _, err := fetchSubscriptionAvailabilityTerritoriesByID(context.Background(), client, "availability-1")
	if !errors.Is(err, asc.ErrRepeatedPaginationURL) {
		t.Fatalf("error = %v, want %v", err, asc.ErrRepeatedPaginationURL)
	}
	if requests != 2 {
		t.Fatalf("requests = %d, want 2", requests)
	}
}

func TestFetchSubscriptionPriceTerritories_DeduplicatesAndSortsTerritories(t *testing.T) {
	fixture := handlertest.New(t)
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			return buildsJSONResponse(http.StatusMethodNotAllowed, `{"errors":[{"status":"405"}]}`)
		}
		if req.URL.Path != "/v1/subscriptions/sub-1/prices" {
			return nil, fixture.Errorf("expected subscription prices path, got %q", req.URL.Path)
		}
		if got := req.URL.Query().Get("include"); got != "territory" {
			return nil, fixture.Errorf("expected include=territory query, got %q", got)
		}
		if got := req.URL.Query().Get("limit"); got != "200" {
			return nil, fixture.Errorf("expected limit=200 query, got %q", got)
		}
		if got := req.URL.Query().Get("filter[planType]"); got != "UPFRONT" {
			return nil, fixture.Errorf("expected filter[planType]=UPFRONT query, got %q", got)
		}
		return buildsJSONResponse(http.StatusOK, `{
			"data": [
				{
					"type": "subscriptionPrices",
					"id": "price-1",
					"relationships": {
						"territory": {
							"data": {"type": "territories", "id": "USA"}
						}
					}
				},
				{
					"type": "subscriptionPrices",
					"id": "price-2",
					"relationships": {
						"territory": {
							"data": {"type": "territories", "id": "JPN"}
						}
					}
				},
				{
					"type": "subscriptionPrices",
					"id": "price-3",
					"relationships": {
						"territory": {
							"data": {"type": "territories", "id": "USA"}
						}
					}
				}
			]
		}`)
	}))

	territoryIDs, status, err := fetchSubscriptionPriceTerritories(context.Background(), client, "sub-1")
	if err != nil {
		t.Fatalf("fetchSubscriptionPriceTerritories() error = %v", err)
	}
	if !status.Verified || status.SkipReason != "" {
		t.Fatalf("expected verified status without skip reason, got %+v", status)
	}
	if len(territoryIDs) != 2 {
		t.Fatalf("expected 2 unique territory IDs, got %d (%v)", len(territoryIDs), territoryIDs)
	}
	if territoryIDs[0] != "JPN" || territoryIDs[1] != "USA" {
		t.Fatalf("expected sorted unique territory IDs [JPN USA], got %v", territoryIDs)
	}
}

func TestFetchSubscriptionPriceTerritories_SkipsWhenRelationshipsCannotBeDecoded(t *testing.T) {
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return buildsJSONResponse(http.StatusOK, `{
			"data": [
				{
					"type": "subscriptionPrices",
					"id": "price-1",
					"relationships": "not-an-object"
				}
			]
		}`)
	}))

	territoryIDs, status, err := fetchSubscriptionPriceTerritories(context.Background(), client, "sub-1")
	if err != nil {
		t.Fatalf("fetchSubscriptionPriceTerritories() error = %v", err)
	}
	if territoryIDs != nil {
		t.Fatalf("expected no territory IDs when verification is skipped, got %v", territoryIDs)
	}
	if status.Verified {
		t.Fatalf("expected skipped status, got %+v", status)
	}
	if !strings.Contains(status.SkipReason, "relationships could not be decoded") {
		t.Fatalf("expected relationships decode skip reason, got %q", status.SkipReason)
	}
}

func TestFetchSubscriptionPriceTerritories_SkipsWhenTerritoryRelationshipMissing(t *testing.T) {
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return buildsJSONResponse(http.StatusOK, `{
			"data": [
				{
					"type": "subscriptionPrices",
					"id": "price-1",
					"relationships": {}
				}
			]
		}`)
	}))

	territoryIDs, status, err := fetchSubscriptionPriceTerritories(context.Background(), client, "sub-1")
	if err != nil {
		t.Fatalf("fetchSubscriptionPriceTerritories() error = %v", err)
	}
	if territoryIDs != nil {
		t.Fatalf("expected no territory IDs when verification is skipped, got %v", territoryIDs)
	}
	if status.Verified {
		t.Fatalf("expected skipped status, got %+v", status)
	}
	if !strings.Contains(status.SkipReason, "omitted territory relationships") {
		t.Fatalf("expected missing-territory skip reason, got %q", status.SkipReason)
	}
}

func TestFetchSubscriptionReviewScreenshot_ReportsAssetDeliveryState(t *testing.T) {
	tests := []struct {
		name         string
		state        string
		errors       string
		wantDetails  []string
		wantVerified bool
		wantReason   string
	}{
		{name: "complete", state: "COMPLETE", wantVerified: true},
		{name: "failed", state: "FAILED", errors: `,"errors":[{"code":"IMAGE_INCORRECT_DIMENSIONS","message":"The image dimensions are invalid."}]`, wantDetails: []string{"IMAGE_INCORRECT_DIMENSIONS: The image dimensions are invalid."}, wantVerified: true},
		{name: "processing", state: "PROCESSING", wantReason: "PROCESSING"},
		{name: "upload complete", state: "UPLOAD_COMPLETE", wantReason: "UPLOAD_COMPLETE"},
		{name: "unknown", state: "", wantReason: "did not return"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := handlertest.New(t)
			client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if got := req.URL.Query().Get("fields[subscriptionAppStoreReviewScreenshots]"); got != "assetDeliveryState" {
					return nil, fixture.Errorf("expected assetDeliveryState field request, got %q", got)
				}
				attributes := `{}`
				if test.state != "" {
					attributes = `{"assetDeliveryState":{"state":"` + test.state + `"` + test.errors + `}}`
				}
				return buildsJSONResponse(http.StatusOK, `{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-1","attributes":`+attributes+`}}`)
			}))

			id, state, details, status, err := fetchSubscriptionReviewScreenshot(context.Background(), client, "sub-1")
			if err != nil {
				t.Fatalf("fetchSubscriptionReviewScreenshot() error = %v", err)
			}
			if id != "shot-1" || state != test.state {
				t.Fatalf("got id=%q state=%q, want id=shot-1 state=%q", id, state, test.state)
			}
			if !slices.Equal(details, test.wantDetails) {
				t.Fatalf("details=%v, want %v", details, test.wantDetails)
			}
			if status.Verified != test.wantVerified {
				t.Fatalf("verified=%t, want %t; status=%+v", status.Verified, test.wantVerified, status)
			}
			if test.wantReason != "" && !strings.Contains(status.SkipReason, test.wantReason) {
				t.Fatalf("skip reason %q does not contain %q", status.SkipReason, test.wantReason)
			}
		})
	}
}

func TestFetchSubscriptionReviewScreenshot_TreatsNullDataAsMissing(t *testing.T) {
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return buildsJSONResponse(http.StatusOK, `{"data":null}`)
	}))

	id, state, _, status, err := fetchSubscriptionReviewScreenshot(context.Background(), client, "sub-1")
	if err != nil {
		t.Fatalf("fetchSubscriptionReviewScreenshot() error = %v", err)
	}
	if id != "" || state != "" || !status.Verified || status.SkipReason != "" {
		t.Fatalf("expected verified missing screenshot, got id=%q state=%q status=%+v", id, state, status)
	}
}

func TestFetchSubscriptions_CompoundSkipsRedundantCallsAndFallsBackWhereNeeded(t *testing.T) {
	fixture := handlertest.New(t)
	var mu sync.Mutex
	var requests []string
	queries := make(map[string]string)
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		requests = append(requests, req.URL.Path)
		queries[req.URL.Path] = req.URL.RawQuery
		mu.Unlock()
		switch req.URL.Path {
		case "/v1/apps/app-1/subscriptionGroups":
			return buildsJSONResponse(http.StatusOK, `{
				"data":[{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Group 1"},
					"relationships":{"subscriptionGroupLocalizations":{"data":[{"type":"subscriptionGroupLocalizations","id":"gloc-1"}],"meta":{"paging":{"total":2,"limit":50}}}}}],
				"included":[{"type":"subscriptionGroupLocalizations","id":"gloc-1","attributes":{"locale":"en-US","name":"Pro Group"}}]
			}`)
		case "/v1/subscriptionGroups/group-1/subscriptions":
			if strings.Contains(req.URL.Query().Get("include"), "subscriptionAvailability") {
				// Apple's answer when one subscription of the group has no availability yet.
				return buildsJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'subscriptionAvailabilities' with id 'group-1'"}]}`)
			}
			return buildsJSONResponse(http.StatusOK, `{
				"data":[
					{"type":"subscriptions","id":"sub-draft","attributes":{"name":"Monthly","productId":"pro.monthly","state":"MISSING_METADATA"},
						"relationships":{
							"images":{"data":[{"type":"subscriptionImages","id":"img-1"}],"meta":{"paging":{"total":1,"limit":50}}},
							"prices":{"data":[{"type":"subscriptionPrices","id":"p-1"}],"meta":{"paging":{"total":175,"limit":50}}},
							"subscriptionLocalizations":{"data":[{"type":"subscriptionLocalizations","id":"sloc-1"}],"meta":{"paging":{"total":1,"limit":50}}},
							"appStoreReviewScreenshot":{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-1"}},
							"planAvailabilities":{"data":[{"type":"subscriptionPlanAvailabilities","id":"plan-1"}],"meta":{"paging":{"total":1,"limit":50}}},
							"introductoryOffers":{"data":[{"type":"subscriptionIntroductoryOffers","id":"intro-1"}],"meta":{"paging":{"total":2,"limit":1}}},
							"promotionalOffers":{"data":[],"meta":{"paging":{"total":0,"limit":1}}},
							"winBackOffers":{"data":[],"meta":{"paging":{"total":0,"limit":1}}}
						}},
					{"type":"subscriptions","id":"sub-unpriced","attributes":{"name":"Annual","productId":"pro.annual","state":"MISSING_METADATA"},
						"relationships":{
							"images":{"data":[],"meta":{"paging":{"total":0,"limit":50}}},
							"prices":{"data":[],"meta":{"paging":{"total":0,"limit":50}}},
							"subscriptionLocalizations":{"data":[{"type":"subscriptionLocalizations","id":"sloc-2"}],"meta":{"paging":{"total":1,"limit":50}}},
							"appStoreReviewScreenshot":{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-2"}},
							"planAvailabilities":{"data":[{"type":"subscriptionPlanAvailabilities","id":"plan-2"}],"meta":{"paging":{"total":1,"limit":50}}},
							"introductoryOffers":{"data":[],"meta":{"paging":{"total":0,"limit":1}}},
							"promotionalOffers":{"data":[],"meta":{"paging":{"total":0,"limit":1}}},
							"winBackOffers":{"data":[],"meta":{"paging":{"total":0,"limit":1}}}
						}},
					{"type":"subscriptions","id":"sub-retired","attributes":{"name":"Weekly","productId":"pro.weekly","state":"REMOVED_FROM_SALE"},
						"relationships":{
							"images":{"data":[{"type":"subscriptionImages","id":"img-3"}],"meta":{"paging":{"total":2,"limit":1}}}
						}},
					{"type":"subscriptions","id":"sub-legacy","attributes":{"name":"Yearly","productId":"pro.yearly","state":"REMOVED_FROM_SALE"}}
				],
				"included":[
					{"type":"subscriptionImages","id":"img-1","attributes":{"fileName":"monthly.png","sourceFileChecksum":"d8e546f1"}},
					{"type":"subscriptionLocalizations","id":"sloc-1","attributes":{"locale":"en-US","name":"Monthly","description":"Monthly access"}},
					{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}},
					{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-2","attributes":{}},
					{"type":"subscriptionPlanAvailabilities","id":"plan-1","attributes":{"planType":"UPFRONT","availableInNewTerritories":true}},
					{"type":"subscriptionLocalizations","id":"sloc-2","attributes":{"name":"Annual","description":"Annual access"}},
					{"type":"subscriptionPlanAvailabilities","id":"plan-2","attributes":{"availableInNewTerritories":false}}
				]
			}`)
		case "/v1/subscriptions/sub-retired/images":
			if req.URL.Query().Get("cursor") == "" {
				return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionImages","id":"img-3","attributes":{"sourceFileChecksum":"55c0009b"}}],
					"links":{"next":"https://api.appstoreconnect.apple.com/v1/subscriptions/sub-retired/images?cursor=2&limit=200"}}`)
			}
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionImages","id":"img-4","attributes":{"sourceFileChecksum":"d8e546f1"}}]}`)
		case "/v1/subscriptions/sub-legacy/images":
			if req.URL.Query().Get("cursor") == "" {
				return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionImages","id":"img-5","attributes":{"sourceFileChecksum":"9f3a7c21"}}],
					"links":{"next":"https://api.appstoreconnect.apple.com/v1/subscriptions/sub-legacy/images?cursor=2&limit=200"}}`)
			}
			return buildsJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
		case "/v1/subscriptions/sub-unpriced/appStoreReviewScreenshot":
			return buildsJSONResponse(http.StatusOK, `{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-2","attributes":{"assetDeliveryState":{"state":"FAILED"}}}}`)
		case "/v1/subscriptions/sub-draft/prices":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"p-1","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}]}`)
		case "/v1/subscriptions/sub-draft/subscriptionAvailability":
			return buildsJSONResponse(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`)
		case "/v1/subscriptions/sub-unpriced/subscriptionAvailability":
			return buildsJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
		case "/v1/subscriptionAvailabilities/avail-1/availableTerritories":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"}]}`)
		case "/v1/subscriptionGroups/group-1/subscriptionGroupLocalizations":
			return buildsJSONResponse(http.StatusOK, `{"data":[
				{"type":"subscriptionGroupLocalizations","id":"gloc-1","attributes":{"locale":"en-US","name":"Pro Group"}},
				{"type":"subscriptionGroupLocalizations","id":"gloc-2","attributes":{"locale":"fr-FR","name":"Groupe Pro"}}
			]}`)
		case "/v1/subscriptions/sub-unpriced/subscriptionLocalizations":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionLocalizations","id":"sloc-2","attributes":{"locale":"fr-FR","name":"Annual","description":"Annual access"}}]}`)
		case "/v1/subscriptions/sub-unpriced/planAvailabilities":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPlanAvailabilities","id":"plan-2","attributes":{"planType":"UPFRONT","availableInNewTerritories":false}}]}`)
		case "/v1/subscriptionPlanAvailabilities/plan-1/relationships/availableTerritories",
			"/v1/subscriptionPlanAvailabilities/plan-2/relationships/availableTerritories":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"}]}`)
		default:
			return nil, fixture.Errorf("unexpected fallback request: %s", req.URL.Path)
		}
	}))

	subs, err := fetchSubscriptions(context.Background(), client, "app-1")
	if err != nil {
		t.Fatalf("fetchSubscriptions() error = %v", err)
	}
	if len(subs) != 4 {
		t.Fatalf("got %d subscriptions, want 4", len(subs))
	}
	if yearly := subs[3]; !yearly.HasImage || yearly.ImageCheckSkipped || len(yearly.ImageChecksums) != 0 {
		t.Fatalf("expected an image read before a failed continuation page to count, got %+v", yearly)
	}
	annual := subs[0]
	monthly := subs[1]
	if weekly := subs[2]; !weekly.HasImage || strings.Join(weekly.ImageChecksums, ",") != "55c0009b,d8e546f1" {
		t.Fatalf("expected every page of an incomplete image include to be read, got %+v", weekly)
	}
	if annual.ReviewScreenshotAssetDeliveryState != "FAILED" || monthly.ReviewScreenshotAssetDeliveryState != "COMPLETE" {
		t.Fatalf("unexpected screenshot states annual=%q monthly=%q", annual.ReviewScreenshotAssetDeliveryState, monthly.ReviewScreenshotAssetDeliveryState)
	}
	if annual.ProductID != "pro.annual" || annual.HasImage || annual.PriceCount != 0 || annual.PriceCheckSkipped || annual.ReviewScreenshotCheckSkipped || annual.AvailabilityCheckSkipped || annual.PlanAvailabilityCheckSkipped ||
		len(annual.Localizations) != 1 || annual.Localizations[0].Locale != "fr-FR" || len(annual.PlanAvailabilities) != 1 || annual.PlanAvailabilities[0].PlanType != "UPFRONT" {
		t.Fatalf("unexpected compound annual sub: %+v", annual)
	}
	if monthly.ProductID != "pro.monthly" || !monthly.HasImage || len(monthly.ImageChecksums) != 1 || monthly.ImageChecksums[0] != "d8e546f1" || monthly.ReviewScreenshotID != "shot-1" || monthly.IntroductoryOfferCount != 2 || monthly.AvailabilityID != "avail-1" || len(monthly.PlanAvailabilities) != 1 {
		t.Fatalf("unexpected compound monthly sub: %+v", monthly)
	}
	if len(monthly.GroupLocalizations) != 2 || monthly.GroupLocalizations[0].Locale != "en-US" || monthly.GroupLocalizations[1].Locale != "fr-FR" {
		t.Fatalf("unexpected group localizations: %+v", monthly.GroupLocalizations)
	}
	mu.Lock()
	defer mu.Unlock()
	for path, want := range map[string]string{
		"/v1/apps/app-1/subscriptionGroups":            "include=subscriptionGroupLocalizations&limit=200&limit%5BsubscriptionGroupLocalizations%5D=50",
		"/v1/subscriptionGroups/group-1/subscriptions": "include=images%2Cprices%2CsubscriptionLocalizations%2CappStoreReviewScreenshot%2CplanAvailabilities%2CintroductoryOffers%2CpromotionalOffers%2CwinBackOffers&limit=200&limit%5Bimages%5D=50&limit%5BintroductoryOffers%5D=1&limit%5BplanAvailabilities%5D=50&limit%5Bprices%5D=50&limit%5BpromotionalOffers%5D=1&limit%5BsubscriptionLocalizations%5D=50&limit%5BwinBackOffers%5D=1",
	} {
		if got := queries[path]; got != want {
			t.Fatalf("%s query = %q, want %q", path, got, want)
		}
	}
	if len(requests) != 16 {
		t.Fatalf("expected 16 requests including the availabilities, the truncated group localizations, images, missing screenshot state, locale, and plan type, got %d: %v", len(requests), requests)
	}
}

func TestFetchSubscriptionPlanAvailabilityTerritories_EarlierPlanSkipWinsOverLaterError(t *testing.T) {
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1/subscriptionPlanAvailabilities/plan-1/relationships/availableTerritories" {
			return buildsJSONResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN"}]}`)
		}
		return buildsJSONResponse(http.StatusBadRequest, `{"errors":[{"status":"400","code":"PARAMETER_ERROR.INVALID"}]}`)
	}))
	plans := []asc.Resource[asc.SubscriptionPlanAvailabilityAttributes]{
		{Type: asc.ResourceTypeSubscriptionPlanAvailabilities, ID: "plan-1"},
		{Type: asc.ResourceTypeSubscriptionPlanAvailabilities, ID: "plan-2"},
	}

	got, status, err := fetchSubscriptionPlanAvailabilityTerritories(withReadinessRequestGate(context.Background()), client, plans)
	if err != nil || got != nil || status.Verified || !strings.Contains(status.SkipReason, "cannot read") {
		t.Fatalf("expected plan-1 skip to decide, plans=%v status=%+v err=%v", got, status, err)
	}
}

func TestFetchSubscriptions_KeepsIncludedImageWhenImageListReturnsNotFound(t *testing.T) {
	fixture := handlertest.New(t)
	client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1/apps/app-1/subscriptionGroups":
			return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Group 1"}}]}`)
		case "/v1/subscriptionGroups/group-1/subscriptions":
			return buildsJSONResponse(http.StatusOK, `{
				"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Weekly","productId":"pro.weekly","state":"REMOVED_FROM_SALE"},
					"relationships":{"images":{"data":[{"type":"subscriptionImages","id":"img-1"}],"meta":{"paging":{"total":2,"limit":1}}}}}],
				"included":[{"type":"subscriptionImages","id":"img-1","attributes":{"sourceFileChecksum":"55c0009b"}}]
			}`)
		case "/v1/subscriptions/sub-1/images":
			return buildsJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
		default:
			return nil, fixture.Errorf("unexpected request: %s", req.URL.Path)
		}
	}))

	subs, err := fetchSubscriptions(context.Background(), client, "app-1")
	if err != nil {
		t.Fatalf("fetchSubscriptions() error = %v", err)
	}
	if len(subs) != 1 || !subs[0].HasImage || subs[0].ImageCheckSkipped || len(subs[0].ImageChecksums) != 0 {
		t.Fatalf("expected the included image to count without partial checksums, got %+v", subs)
	}
}

func TestFetchSubscriptionWinBackOfferCount(t *testing.T) {
	const next = `"links":{"next":"https://api.appstoreconnect.apple.com/v1/subscriptions/sub-1/winBackOffers?cursor=two"}`
	for _, test := range []struct {
		name, first  string
		wantRequests int
	}{
		{name: "total", first: `{"data":[{"type":"winBackOffers","id":"offer-1"}],"meta":{"paging":{"total":3,"limit":1}},` + next + `}`, wantRequests: 1},
		{name: "pages without a total", first: `{"data":[{"type":"winBackOffers","id":"offer-1"},{"type":"winBackOffers","id":"offer-2"}],` + next + `}`, wantRequests: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			client := newBuildsTestClient(t, buildsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.URL.Query().Get("cursor") == "two" {
					return buildsJSONResponse(http.StatusOK, `{"data":[{"type":"winBackOffers","id":"offer-3"}],"links":{}}`)
				}
				return buildsJSONResponse(http.StatusOK, test.first)
			}))
			count, status, err := fetchSubscriptionWinBackOfferCount(context.Background(), client, "sub-1")
			if err != nil || !status.Verified || count != 3 || requests != test.wantRequests {
				t.Fatalf("count = %d, status = %+v, error = %v, requests = %d; want 3 offers from %d requests", count, status, err, requests, test.wantRequests)
			}
		})
	}
}
