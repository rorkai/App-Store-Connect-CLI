package asc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func TestCreateInAppPurchaseLocalization(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseLocalizations","id":"loc-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/inAppPurchaseLocalizations" {
			t.Fatalf("expected path /v1/inAppPurchaseLocalizations, got %s", req.URL.Path)
		}
		var payload InAppPurchaseLocalizationCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload error: %v", err)
		}
		if payload.Data.Type != ResourceTypeInAppPurchaseLocalizations {
			t.Fatalf("expected type inAppPurchaseLocalizations, got %q", payload.Data.Type)
		}
		if payload.Data.Relationships.InAppPurchaseV2.Data.ID != "iap-1" {
			t.Fatalf("expected inAppPurchaseV2 ID iap-1, got %q", payload.Data.Relationships.InAppPurchaseV2.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	attrs := InAppPurchaseLocalizationCreateAttributes{
		Name:        "Name",
		Locale:      "en-US",
		Description: "Description",
	}
	if _, err := client.CreateInAppPurchaseLocalization(context.Background(), "iap-1", attrs); err != nil {
		t.Fatalf("CreateInAppPurchaseLocalization() error: %v", err)
	}
}

func TestCreateInAppPurchaseReviewScreenshot(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/inAppPurchaseAppStoreReviewScreenshots" {
			t.Fatalf("expected path /v1/inAppPurchaseAppStoreReviewScreenshots, got %s", req.URL.Path)
		}
		var payload InAppPurchaseAppStoreReviewScreenshotCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload error: %v", err)
		}
		if payload.Data.Relationships.InAppPurchaseV2.Data.ID != "iap-1" {
			t.Fatalf("expected inAppPurchaseV2 ID iap-1, got %q", payload.Data.Relationships.InAppPurchaseV2.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateInAppPurchaseAppStoreReviewScreenshot(context.Background(), "iap-1", "review.png", 456); err != nil {
		t.Fatalf("CreateInAppPurchaseAppStoreReviewScreenshot() error: %v", err)
	}
}

func TestUpdateInAppPurchaseReviewScreenshot(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/inAppPurchaseAppStoreReviewScreenshots/shot-1" {
			t.Fatalf("expected path /v1/inAppPurchaseAppStoreReviewScreenshots/shot-1, got %s", req.URL.Path)
		}
		var payload InAppPurchaseAppStoreReviewScreenshotUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload error: %v", err)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.Uploaded == nil {
			t.Fatalf("expected uploaded attribute to be set")
		}
		assertAuthorized(t, req)
	}, response)

	uploaded := true
	checksum := "hash"
	if _, err := client.UpdateInAppPurchaseAppStoreReviewScreenshot(context.Background(), "shot-1", InAppPurchaseAppStoreReviewScreenshotUpdateAttributes{
		Uploaded:           &uploaded,
		SourceFileChecksum: &checksum,
	}); err != nil {
		t.Fatalf("UpdateInAppPurchaseAppStoreReviewScreenshot() error: %v", err)
	}
}

func TestUpdateInAppPurchaseReviewScreenshotRejectsEmptyAttributes(t *testing.T) {
	client := newTestClient(t, func(req *http.Request) {
		t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
	}, jsonResponse(http.StatusOK, `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1"}}`))

	if _, err := client.UpdateInAppPurchaseAppStoreReviewScreenshot(context.Background(), "shot-1", InAppPurchaseAppStoreReviewScreenshotUpdateAttributes{}); err == nil || err.Error() != "at least one attribute is required" {
		t.Fatalf("expected empty attribute validation error, got %v", err)
	}
}

func TestUpdateInAppPurchaseReviewScreenshotRejectsEmptyChecksum(t *testing.T) {
	client := newTestClient(t, func(req *http.Request) {
		t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
	}, jsonResponse(http.StatusOK, `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1"}}`))

	checksum := "  "
	if _, err := client.UpdateInAppPurchaseAppStoreReviewScreenshot(context.Background(), "shot-1", InAppPurchaseAppStoreReviewScreenshotUpdateAttributes{SourceFileChecksum: &checksum}); err == nil || err.Error() != "sourceFileChecksum must not be empty" {
		t.Fatalf("expected empty checksum validation error, got %v", err)
	}
}

func TestCreateInAppPurchaseAvailability(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseAvailabilities","id":"avail-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/inAppPurchaseAvailabilities" {
			t.Fatalf("expected path /v1/inAppPurchaseAvailabilities, got %s", req.URL.Path)
		}
		var payload InAppPurchaseAvailabilityCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload error: %v", err)
		}
		if !payload.Data.Attributes.AvailableInNewTerritories {
			t.Fatalf("expected availableInNewTerritories true")
		}
		if len(payload.Data.Relationships.AvailableTerritories.Data) != 2 {
			t.Fatalf("expected 2 territories, got %d", len(payload.Data.Relationships.AvailableTerritories.Data))
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateInAppPurchaseAvailability(context.Background(), "iap-1", true, []string{"USA", "CAN"}); err != nil {
		t.Fatalf("CreateInAppPurchaseAvailability() error: %v", err)
	}
}

func TestCreateInAppPurchasePriceSchedule(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"inAppPurchasePriceSchedules","id":"schedule-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/inAppPurchasePriceSchedules" {
			t.Fatalf("expected path /v1/inAppPurchasePriceSchedules, got %s", req.URL.Path)
		}
		var payload InAppPurchasePriceScheduleCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload error: %v", err)
		}
		if payload.Data.Relationships.InAppPurchase.Data.ID != "iap-1" {
			t.Fatalf("expected inAppPurchase ID iap-1, got %q", payload.Data.Relationships.InAppPurchase.Data.ID)
		}
		if len(payload.Data.Relationships.ManualPrices.Data) != 1 {
			t.Fatalf("expected 1 manual price, got %d", len(payload.Data.Relationships.ManualPrices.Data))
		}
		if len(payload.Included) != 1 || payload.Included[0].Relationships.InAppPurchasePricePoint.Data.ID != "price-1" {
			t.Fatalf("expected included price point price-1")
		}
		assertAuthorized(t, req)
	}, response)

	attrs := InAppPurchasePriceScheduleCreateAttributes{
		BaseTerritoryID: "USA",
		Prices: []InAppPurchasePriceSchedulePrice{
			{
				PricePointID: "price-1",
				StartDate:    "2024-03-01",
			},
		},
	}
	if _, err := client.CreateInAppPurchasePriceSchedule(context.Background(), "iap-1", attrs); err != nil {
		t.Fatalf("CreateInAppPurchasePriceSchedule() error: %v", err)
	}
}

func TestCreateInAppPurchaseOfferCode(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseOfferCodes","id":"code-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/inAppPurchaseOfferCodes" {
			t.Fatalf("expected path /v1/inAppPurchaseOfferCodes, got %s", req.URL.Path)
		}
		var payload struct {
			Data     InAppPurchaseOfferCodeCreateData `json:"data"`
			Included []struct {
				Relationships struct {
					Territory  Relationship  `json:"territory"`
					PricePoint *Relationship `json:"pricePoint"`
				} `json:"relationships"`
			} `json:"included"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload error: %v", err)
		}
		if payload.Data.Relationships.InAppPurchase.Data.ID != "iap-1" {
			t.Fatalf("expected inAppPurchase ID iap-1, got %q", payload.Data.Relationships.InAppPurchase.Data.ID)
		}
		if len(payload.Included) != 2 || payload.Included[0].Relationships.Territory.Data.ID != "USA" {
			t.Fatalf("expected included paid territory USA")
		}
		if payload.Included[0].Relationships.PricePoint == nil {
			t.Fatalf("expected paid territory price point")
		}
		if payload.Included[1].Relationships.Territory.Data.ID != "CAN" || payload.Included[1].Relationships.PricePoint != nil {
			t.Fatalf("expected included free territory CAN without a price point")
		}
		assertAuthorized(t, req)
	}, response)

	attrs := InAppPurchaseOfferCodeCreateAttributes{
		Name: "Spring",
		CustomerEligibilities: []string{
			"NON_SPENDER",
			"ACTIVE_SPENDER",
		},
		Prices: []InAppPurchaseOfferCodePrice{
			{
				TerritoryID:  "USA",
				PricePointID: "price-1",
			},
			{
				TerritoryID:  "CAN",
				PricePointID: "FREE",
			},
		},
	}
	if _, err := client.CreateInAppPurchaseOfferCode(context.Background(), "iap-1", attrs); err != nil {
		t.Fatalf("CreateInAppPurchaseOfferCode() error: %v", err)
	}
}

func TestUpdateInAppPurchaseOfferCode(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"inAppPurchaseOfferCodes","id":"code-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/inAppPurchaseOfferCodes/code-1" {
			t.Fatalf("expected path /v1/inAppPurchaseOfferCodes/code-1, got %s", req.URL.Path)
		}
		var payload InAppPurchaseOfferCodeUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload error: %v", err)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.Active == nil {
			t.Fatalf("expected active attribute to be set")
		}
		assertAuthorized(t, req)
	}, response)

	active := true
	if _, err := client.UpdateInAppPurchaseOfferCode(context.Background(), "code-1", InAppPurchaseOfferCodeUpdateAttributes{
		Active: &active,
	}); err != nil {
		t.Fatalf("UpdateInAppPurchaseOfferCode() error: %v", err)
	}
}

func TestCreateInAppPurchaseOfferCodeCustomCode_UsesPostPath(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseOfferCodeCustomCodes","id":"cc-1","attributes":{"customCode":"SUMMER26","numberOfCodes":100}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/inAppPurchaseOfferCodeCustomCodes" {
			t.Fatalf("expected path /v1/inAppPurchaseOfferCodeCustomCodes, got %s", req.URL.Path)
		}

		var payload InAppPurchaseOfferCodeCustomCodeCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload error: %v", err)
		}
		if payload.Data.Type != ResourceTypeInAppPurchaseOfferCodeCustomCodes {
			t.Fatalf("expected type %s, got %s", ResourceTypeInAppPurchaseOfferCodeCustomCodes, payload.Data.Type)
		}
		if payload.Data.Attributes.CustomCode != "SUMMER26" {
			t.Fatalf("expected customCode SUMMER26, got %q", payload.Data.Attributes.CustomCode)
		}
		if payload.Data.Attributes.NumberOfCodes != 100 {
			t.Fatalf("expected numberOfCodes 100, got %d", payload.Data.Attributes.NumberOfCodes)
		}
		if payload.Data.Relationships.OfferCode.Data.Type != ResourceTypeInAppPurchaseOfferCodes {
			t.Fatalf("expected relationship type %s, got %s", ResourceTypeInAppPurchaseOfferCodes, payload.Data.Relationships.OfferCode.Data.Type)
		}
		if payload.Data.Relationships.OfferCode.Data.ID != "offer-1" {
			t.Fatalf("expected offerCode ID offer-1, got %q", payload.Data.Relationships.OfferCode.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	req := InAppPurchaseOfferCodeCustomCodeCreateRequest{
		Data: InAppPurchaseOfferCodeCustomCodeCreateData{
			Type: ResourceTypeInAppPurchaseOfferCodeCustomCodes,
			Attributes: InAppPurchaseOfferCodeCustomCodeCreateAttributes{
				CustomCode:    "SUMMER26",
				NumberOfCodes: 100,
			},
			Relationships: InAppPurchaseOfferCodeCustomCodeCreateRelationships{
				OfferCode: Relationship{
					Data: ResourceData{
						Type: ResourceTypeInAppPurchaseOfferCodes,
						ID:   "offer-1",
					},
				},
			},
		},
	}
	resp, err := client.CreateInAppPurchaseOfferCodeCustomCode(context.Background(), req)
	if err != nil {
		t.Fatalf("CreateInAppPurchaseOfferCodeCustomCode() error: %v", err)
	}
	if resp.Data.ID != "cc-1" {
		t.Fatalf("expected response id cc-1, got %q", resp.Data.ID)
	}
}

func TestCreateInAppPurchaseOfferCodeOneTimeUseCode_UsesPostPath(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseOfferCodeOneTimeUseCodes","id":"otuc-1","attributes":{"numberOfCodes":500,"expirationDate":"2026-09-30"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/inAppPurchaseOfferCodeOneTimeUseCodes" {
			t.Fatalf("expected path /v1/inAppPurchaseOfferCodeOneTimeUseCodes, got %s", req.URL.Path)
		}

		var payload InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload error: %v", err)
		}
		if payload.Data.Type != ResourceTypeInAppPurchaseOfferCodeOneTimeUseCodes {
			t.Fatalf("expected type %s, got %s", ResourceTypeInAppPurchaseOfferCodeOneTimeUseCodes, payload.Data.Type)
		}
		if payload.Data.Attributes.NumberOfCodes != 500 {
			t.Fatalf("expected numberOfCodes 500, got %d", payload.Data.Attributes.NumberOfCodes)
		}
		if payload.Data.Attributes.ExpirationDate != "2026-09-30" {
			t.Fatalf("expected expirationDate 2026-09-30, got %q", payload.Data.Attributes.ExpirationDate)
		}
		if payload.Data.Relationships.OfferCode.Data.Type != ResourceTypeInAppPurchaseOfferCodes {
			t.Fatalf("expected relationship type %s, got %s", ResourceTypeInAppPurchaseOfferCodes, payload.Data.Relationships.OfferCode.Data.Type)
		}
		if payload.Data.Relationships.OfferCode.Data.ID != "offer-2" {
			t.Fatalf("expected offerCode ID offer-2, got %q", payload.Data.Relationships.OfferCode.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	req := InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest{
		Data: InAppPurchaseOfferCodeOneTimeUseCodeCreateData{
			Type: ResourceTypeInAppPurchaseOfferCodeOneTimeUseCodes,
			Attributes: InAppPurchaseOfferCodeOneTimeUseCodeCreateAttributes{
				NumberOfCodes:  500,
				ExpirationDate: "2026-09-30",
			},
			Relationships: InAppPurchaseOfferCodeOneTimeUseCodeCreateRelationships{
				OfferCode: Relationship{
					Data: ResourceData{
						Type: ResourceTypeInAppPurchaseOfferCodes,
						ID:   "offer-2",
					},
				},
			},
		},
	}
	resp, err := client.CreateInAppPurchaseOfferCodeOneTimeUseCode(context.Background(), req)
	if err != nil {
		t.Fatalf("CreateInAppPurchaseOfferCodeOneTimeUseCode() error: %v", err)
	}
	if resp.Data.ID != "otuc-1" {
		t.Fatalf("expected response id otuc-1, got %q", resp.Data.ID)
	}
}

func TestCreateInAppPurchaseOfferCodeOneTimeUseCode_PropagatesEnvironment(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseOfferCodeOneTimeUseCodes","id":"otuc-2","attributes":{"numberOfCodes":100,"expirationDate":"2026-12-31","environment":"SANDBOX"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		var payload InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload error: %v", err)
		}
		if payload.Data.Attributes.Environment != "SANDBOX" {
			t.Fatalf("expected environment SANDBOX, got %q", payload.Data.Attributes.Environment)
		}
		assertAuthorized(t, req)
	}, response)

	req := InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest{
		Data: InAppPurchaseOfferCodeOneTimeUseCodeCreateData{
			Type: ResourceTypeInAppPurchaseOfferCodeOneTimeUseCodes,
			Attributes: InAppPurchaseOfferCodeOneTimeUseCodeCreateAttributes{
				NumberOfCodes:  100,
				ExpirationDate: "2026-12-31",
				Environment:    "SANDBOX",
			},
			Relationships: InAppPurchaseOfferCodeOneTimeUseCodeCreateRelationships{
				OfferCode: Relationship{
					Data: ResourceData{
						Type: ResourceTypeInAppPurchaseOfferCodes,
						ID:   "offer-2",
					},
				},
			},
		},
	}
	resp, err := client.CreateInAppPurchaseOfferCodeOneTimeUseCode(context.Background(), req)
	if err != nil {
		t.Fatalf("CreateInAppPurchaseOfferCodeOneTimeUseCode() error: %v", err)
	}
	if resp.Data.Attributes.Environment != "SANDBOX" {
		t.Fatalf("expected response environment SANDBOX, got %q", resp.Data.Attributes.Environment)
	}
}

func TestCreateInAppPurchaseOfferCodeOneTimeUseCode_NormalizesEnvironment(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseOfferCodeOneTimeUseCodes","id":"otuc-3","attributes":{"numberOfCodes":100,"expirationDate":"2026-12-31","environment":"SANDBOX"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		var payload InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload error: %v", err)
		}
		if payload.Data.Attributes.Environment != "SANDBOX" {
			t.Fatalf("expected normalized environment SANDBOX, got %q", payload.Data.Attributes.Environment)
		}
		assertAuthorized(t, req)
	}, response)

	req := InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest{
		Data: InAppPurchaseOfferCodeOneTimeUseCodeCreateData{
			Type: ResourceTypeInAppPurchaseOfferCodeOneTimeUseCodes,
			Attributes: InAppPurchaseOfferCodeOneTimeUseCodeCreateAttributes{
				NumberOfCodes:  100,
				ExpirationDate: "2026-12-31",
				Environment:    " sandbox ",
			},
			Relationships: InAppPurchaseOfferCodeOneTimeUseCodeCreateRelationships{
				OfferCode: Relationship{
					Data: ResourceData{
						Type: ResourceTypeInAppPurchaseOfferCodes,
						ID:   "offer-2",
					},
				},
			},
		},
	}
	if _, err := client.CreateInAppPurchaseOfferCodeOneTimeUseCode(context.Background(), req); err != nil {
		t.Fatalf("CreateInAppPurchaseOfferCodeOneTimeUseCode() error: %v", err)
	}
}

func TestCreateInAppPurchaseOfferCodeCustomCode_ValidationErrors(t *testing.T) {
	client := newTestClient(t, nil, nil)

	tests := []struct {
		name string
		req  InAppPurchaseOfferCodeCustomCodeCreateRequest
	}{
		{
			name: "missing offerCode ID",
			req: InAppPurchaseOfferCodeCustomCodeCreateRequest{
				Data: InAppPurchaseOfferCodeCustomCodeCreateData{
					Type: ResourceTypeInAppPurchaseOfferCodeCustomCodes,
					Attributes: InAppPurchaseOfferCodeCustomCodeCreateAttributes{
						CustomCode:    "SUMMER26",
						NumberOfCodes: 100,
					},
					Relationships: InAppPurchaseOfferCodeCustomCodeCreateRelationships{
						OfferCode: Relationship{
							Data: ResourceData{
								Type: ResourceTypeInAppPurchaseOfferCodes,
								ID:   " ",
							},
						},
					},
				},
			},
		},
		{
			name: "missing customCode",
			req: InAppPurchaseOfferCodeCustomCodeCreateRequest{
				Data: InAppPurchaseOfferCodeCustomCodeCreateData{
					Type: ResourceTypeInAppPurchaseOfferCodeCustomCodes,
					Attributes: InAppPurchaseOfferCodeCustomCodeCreateAttributes{
						CustomCode:    " ",
						NumberOfCodes: 100,
					},
					Relationships: InAppPurchaseOfferCodeCustomCodeCreateRelationships{
						OfferCode: Relationship{
							Data: ResourceData{
								Type: ResourceTypeInAppPurchaseOfferCodes,
								ID:   "offer-1",
							},
						},
					},
				},
			},
		},
		{
			name: "invalid numberOfCodes",
			req: InAppPurchaseOfferCodeCustomCodeCreateRequest{
				Data: InAppPurchaseOfferCodeCustomCodeCreateData{
					Type: ResourceTypeInAppPurchaseOfferCodeCustomCodes,
					Attributes: InAppPurchaseOfferCodeCustomCodeCreateAttributes{
						CustomCode:    "SUMMER26",
						NumberOfCodes: 0,
					},
					Relationships: InAppPurchaseOfferCodeCustomCodeCreateRelationships{
						OfferCode: Relationship{
							Data: ResourceData{
								Type: ResourceTypeInAppPurchaseOfferCodes,
								ID:   "offer-1",
							},
						},
					},
				},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := client.CreateInAppPurchaseOfferCodeCustomCode(context.Background(), test.req)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
		})
	}
}

func TestCreateInAppPurchaseOfferCodeCustomCode_ReturnsAPIError(t *testing.T) {
	response := jsonResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden","detail":"not allowed"}]}`)
	client := newTestClient(t, nil, response)

	req := InAppPurchaseOfferCodeCustomCodeCreateRequest{
		Data: InAppPurchaseOfferCodeCustomCodeCreateData{
			Type: ResourceTypeInAppPurchaseOfferCodeCustomCodes,
			Attributes: InAppPurchaseOfferCodeCustomCodeCreateAttributes{
				CustomCode:    "SUMMER26",
				NumberOfCodes: 100,
			},
			Relationships: InAppPurchaseOfferCodeCustomCodeCreateRelationships{
				OfferCode: Relationship{
					Data: ResourceData{
						Type: ResourceTypeInAppPurchaseOfferCodes,
						ID:   "offer-1",
					},
				},
			},
		},
	}

	_, err := client.CreateInAppPurchaseOfferCodeCustomCode(context.Background(), req)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok {
		t.Fatalf("expected APIError, got %T", err)
	}
	if apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("expected status code %d, got %d", http.StatusForbidden, apiErr.StatusCode)
	}
}

func TestCreateInAppPurchaseOfferCodeOneTimeUseCode_ValidationErrors(t *testing.T) {
	client := newTestClient(t, nil, nil)

	tests := []struct {
		name string
		req  InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest
	}{
		{
			name: "missing offerCode ID",
			req: InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest{
				Data: InAppPurchaseOfferCodeOneTimeUseCodeCreateData{
					Type: ResourceTypeInAppPurchaseOfferCodeOneTimeUseCodes,
					Attributes: InAppPurchaseOfferCodeOneTimeUseCodeCreateAttributes{
						NumberOfCodes:  100,
						ExpirationDate: "2026-12-31",
					},
					Relationships: InAppPurchaseOfferCodeOneTimeUseCodeCreateRelationships{
						OfferCode: Relationship{
							Data: ResourceData{
								Type: ResourceTypeInAppPurchaseOfferCodes,
								ID:   " ",
							},
						},
					},
				},
			},
		},
		{
			name: "invalid numberOfCodes",
			req: InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest{
				Data: InAppPurchaseOfferCodeOneTimeUseCodeCreateData{
					Type: ResourceTypeInAppPurchaseOfferCodeOneTimeUseCodes,
					Attributes: InAppPurchaseOfferCodeOneTimeUseCodeCreateAttributes{
						NumberOfCodes:  0,
						ExpirationDate: "2026-12-31",
					},
					Relationships: InAppPurchaseOfferCodeOneTimeUseCodeCreateRelationships{
						OfferCode: Relationship{
							Data: ResourceData{
								Type: ResourceTypeInAppPurchaseOfferCodes,
								ID:   "offer-1",
							},
						},
					},
				},
			},
		},
		{
			name: "missing expirationDate",
			req: InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest{
				Data: InAppPurchaseOfferCodeOneTimeUseCodeCreateData{
					Type: ResourceTypeInAppPurchaseOfferCodeOneTimeUseCodes,
					Attributes: InAppPurchaseOfferCodeOneTimeUseCodeCreateAttributes{
						NumberOfCodes:  100,
						ExpirationDate: " ",
					},
					Relationships: InAppPurchaseOfferCodeOneTimeUseCodeCreateRelationships{
						OfferCode: Relationship{
							Data: ResourceData{
								Type: ResourceTypeInAppPurchaseOfferCodes,
								ID:   "offer-1",
							},
						},
					},
				},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := client.CreateInAppPurchaseOfferCodeOneTimeUseCode(context.Background(), test.req)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
		})
	}
}

func TestCreateInAppPurchaseOfferCodeOneTimeUseCode_ReturnsAPIError(t *testing.T) {
	response := jsonResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden","detail":"not allowed"}]}`)
	client := newTestClient(t, nil, response)

	req := InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest{
		Data: InAppPurchaseOfferCodeOneTimeUseCodeCreateData{
			Type: ResourceTypeInAppPurchaseOfferCodeOneTimeUseCodes,
			Attributes: InAppPurchaseOfferCodeOneTimeUseCodeCreateAttributes{
				NumberOfCodes:  100,
				ExpirationDate: "2026-12-31",
			},
			Relationships: InAppPurchaseOfferCodeOneTimeUseCodeCreateRelationships{
				OfferCode: Relationship{
					Data: ResourceData{
						Type: ResourceTypeInAppPurchaseOfferCodes,
						ID:   "offer-1",
					},
				},
			},
		},
	}

	_, err := client.CreateInAppPurchaseOfferCodeOneTimeUseCode(context.Background(), req)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok {
		t.Fatalf("expected APIError, got %T", err)
	}
	if apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("expected status code %d, got %d", http.StatusForbidden, apiErr.StatusCode)
	}
}

func TestIAPSubresourcesGetEndpoints(t *testing.T) {
	ctx := context.Background()
	runEndpointRequestCases(t, http.MethodGet, http.StatusOK, []endpointRequestCase{
		{
			name: "TestGetInAppPurchaseReviewScreenshotForIAP",
			path: "/v2/inAppPurchases/iap-1/appStoreReviewScreenshot",
			body: `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1"}}`,
			call: func(c *Client) error {
				return discardResult(c.GetInAppPurchaseAppStoreReviewScreenshotForIAP(ctx, "iap-1"))
			},
		},
		{
			name: "TestGetInAppPurchaseReviewScreenshot",
			path: "/v1/inAppPurchaseAppStoreReviewScreenshots/shot-1",
			body: `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetInAppPurchaseAppStoreReviewScreenshot(ctx, "shot-1")) },
		},
		{
			name: "TestGetInAppPurchaseContent",
			path: "/v2/inAppPurchases/iap-1/content",
			body: `{"data":{"type":"inAppPurchaseContents","id":"content-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetInAppPurchaseContent(ctx, "iap-1")) },
		},
		{
			name: "TestGetInAppPurchaseContentByID",
			path: "/v1/inAppPurchaseContents/content-1",
			body: `{"data":{"type":"inAppPurchaseContents","id":"content-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetInAppPurchaseContentByID(ctx, "content-1")) },
		},
		{
			name:  "TestGetInAppPurchasePricePoints_WithTerritory",
			path:  "/v2/inAppPurchases/iap-1/pricePoints",
			query: map[string]string{"filter[territory]": "USA"},
			body:  `{"data":[]}`,
			call: func(c *Client) error {
				return discardResult(c.GetInAppPurchasePricePoints(ctx, "iap-1", WithIAPPricePointsTerritory("USA")))
			},
		},
		{
			name:  "TestGetInAppPurchasePricePoints_WithIncludeAndFields",
			path:  "/v2/inAppPurchases/iap-1/pricePoints",
			query: map[string]string{"include": "territory", "fields[inAppPurchasePricePoints]": "customerPrice,proceeds,territory", "fields[territories]": "currency"},
			body:  `{"data":[]}`,
			call: func(c *Client) error {
				return discardResult(c.GetInAppPurchasePricePoints(ctx, "iap-1", WithIAPPricePointsInclude([]string{"territory"}), WithIAPPricePointsFields([]string{"customerPrice", "proceeds", "territory"}), WithIAPPricePointsTerritoryFields([]string{"currency"})))
			},
		},
		{
			name:  "TestGetInAppPurchasePriceScheduleManualPrices_WithQueryOptions",
			path:  "/v1/inAppPurchasePriceSchedules/schedule-1/manualPrices",
			query: map[string]string{"include": "inAppPurchasePricePoint,territory", "fields[inAppPurchasePrices]": "manual,inAppPurchasePricePoint,territory", "fields[inAppPurchasePricePoints]": "customerPrice,proceeds,territory", "fields[territories]": "currency", "limit": "200"},
			body:  `{"data":[]}`,
			call: func(c *Client) error {
				return discardResult(c.GetInAppPurchasePriceScheduleManualPrices(ctx, "schedule-1", WithIAPPriceSchedulePricesInclude([]string{"inAppPurchasePricePoint", "territory"}), WithIAPPriceSchedulePricesFields([]string{"manual", "inAppPurchasePricePoint", "territory"}), WithIAPPriceSchedulePricesPricePointFields([]string{"customerPrice", "proceeds", "territory"}), WithIAPPriceSchedulePricesTerritoryFields([]string{"currency"}), Limit[IAPPriceSchedulePricesOption](200)))
			},
		},
		{
			name:  "TestGetInAppPurchasePriceSchedule_WithQueryOptions",
			path:  "/v2/inAppPurchases/iap-1/iapPriceSchedule",
			query: map[string]string{"include": "baseTerritory,manualPrices,automaticPrices", "fields[inAppPurchasePriceSchedules]": "baseTerritory,manualPrices,automaticPrices", "fields[territories]": "currency", "fields[inAppPurchasePrices]": "startDate,endDate,manual,inAppPurchasePricePoint,territory", "limit[manualPrices]": "50", "limit[automaticPrices]": "50"},
			body:  `{"data":{"type":"inAppPurchasePriceSchedules","id":"schedule-1"}}`,
			call: func(c *Client) error {
				return discardResult(c.GetInAppPurchasePriceSchedule(ctx, "iap-1", WithIAPPriceScheduleInclude([]string{"baseTerritory", "manualPrices", "automaticPrices"}), WithIAPPriceScheduleFields([]string{"baseTerritory", "manualPrices", "automaticPrices"}), WithIAPPriceScheduleTerritoryFields([]string{"currency"}), WithIAPPriceSchedulePriceFields([]string{"startDate", "endDate", "manual", "inAppPurchasePricePoint", "territory"}), WithIAPPriceScheduleManualPricesLimit(50), WithIAPPriceScheduleAutomaticPricesLimit(50)))
			},
		},
		{
			name:  "TestGetInAppPurchasePriceScheduleByID_WithQueryOptions",
			path:  "/v1/inAppPurchasePriceSchedules/schedule-1",
			query: map[string]string{"include": "baseTerritory,manualPrices", "fields[inAppPurchasePrices]": "startDate,endDate,manual", "limit[manualPrices]": "25"},
			body:  `{"data":{"type":"inAppPurchasePriceSchedules","id":"schedule-1"}}`,
			call: func(c *Client) error {
				return discardResult(c.GetInAppPurchasePriceScheduleByID(ctx, "schedule-1", WithIAPPriceScheduleInclude([]string{"baseTerritory", "manualPrices"}), WithIAPPriceSchedulePriceFields([]string{"startDate", "endDate", "manual"}), WithIAPPriceScheduleManualPricesLimit(25)))
			},
		},
		{
			name:  "TestGetInAppPurchaseOfferCodePrices_WithQuery",
			path:  "/v1/inAppPurchaseOfferCodes/offer-1/prices",
			query: map[string]string{"limit": "5"},
			body:  `{"data":[{"type":"inAppPurchaseOfferPrices","id":"price-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetInAppPurchaseOfferCodePrices(ctx, "offer-1", Limit[IAPOfferCodePricesOption](5), WithIAPOfferCodePricesFields([]string{"territory", "pricePoint"}), WithIAPOfferCodePricesInclude([]string{"territory", "pricePoint"})))
			},
		},
		{
			name: "TestGetInAppPurchasePromotedPurchase",
			path: "/v2/inAppPurchases/iap-1/promotedPurchase",
			body: `{"data":{"type":"promotedPurchases","id":"promo-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetInAppPurchasePromotedPurchase(ctx, "iap-1")) },
		},
	})
}
