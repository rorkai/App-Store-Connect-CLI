package asc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCreateSubscriptionOfferCodeOneTimeUseCode_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"subscriptionOfferCodeOneTimeUseCodes","id":"code-1","attributes":{"numberOfCodes":5}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptionOfferCodeOneTimeUseCodes" {
			t.Fatalf("expected path /v1/subscriptionOfferCodeOneTimeUseCodes, got %s", req.URL.Path)
		}
		var payload struct {
			Data struct {
				Type       string `json:"type"`
				Attributes struct {
					NumberOfCodes  int    `json:"numberOfCodes"`
					ExpirationDate string `json:"expirationDate"`
				} `json:"attributes"`
				Relationships struct {
					OfferCode struct {
						Data struct {
							Type string `json:"type"`
							ID   string `json:"id"`
						} `json:"data"`
					} `json:"offerCode"`
				} `json:"relationships"`
			} `json:"data"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode error: %v", err)
		}
		if payload.Data.Type != "subscriptionOfferCodeOneTimeUseCodes" {
			t.Fatalf("expected type=subscriptionOfferCodeOneTimeUseCodes, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.NumberOfCodes != 5 {
			t.Fatalf("expected numberOfCodes=5, got %d", payload.Data.Attributes.NumberOfCodes)
		}
		if payload.Data.Attributes.ExpirationDate != "2026-02-01" {
			t.Fatalf("expected expirationDate=2026-02-01, got %q", payload.Data.Attributes.ExpirationDate)
		}
		if payload.Data.Relationships.OfferCode.Data.Type != "subscriptionOfferCodes" {
			t.Fatalf("expected offerCode type=subscriptionOfferCodes, got %q", payload.Data.Relationships.OfferCode.Data.Type)
		}
		if payload.Data.Relationships.OfferCode.Data.ID != "OFFER_CODE_ID" {
			t.Fatalf("expected offerCode id=OFFER_CODE_ID, got %q", payload.Data.Relationships.OfferCode.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	req := SubscriptionOfferCodeOneTimeUseCodeCreateRequest{
		Data: SubscriptionOfferCodeOneTimeUseCodeCreateData{
			Type: ResourceTypeSubscriptionOfferCodeOneTimeUseCodes,
			Attributes: SubscriptionOfferCodeOneTimeUseCodeCreateAttributes{
				NumberOfCodes:  5,
				ExpirationDate: "2026-02-01",
			},
			Relationships: SubscriptionOfferCodeOneTimeUseCodeCreateRelationships{
				OfferCode: Relationship{
					Data: ResourceData{
						Type: ResourceTypeSubscriptionOfferCodes,
						ID:   "OFFER_CODE_ID",
					},
				},
			},
		},
	}
	if _, err := client.CreateSubscriptionOfferCodeOneTimeUseCode(context.Background(), req); err != nil {
		t.Fatalf("CreateSubscriptionOfferCodeOneTimeUseCode() error: %v", err)
	}
}

func TestGetSubscriptionOfferCodeOneTimeUseCodeValues(t *testing.T) {
	response := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("code\nABC123\nDEF456\n")),
		Header:     http.Header{},
	}
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptionOfferCodeOneTimeUseCodes/code-1/values" {
			t.Fatalf("expected path /v1/subscriptionOfferCodeOneTimeUseCodes/code-1/values, got %s", req.URL.Path)
		}
		if req.Header.Get("Accept") != "text/csv" {
			t.Fatalf("expected Accept=text/csv, got %q", req.Header.Get("Accept"))
		}
		assertAuthorized(t, req)
	}, response)

	values, err := client.GetSubscriptionOfferCodeOneTimeUseCodeValues(context.Background(), "code-1")
	if err != nil {
		t.Fatalf("GetSubscriptionOfferCodeOneTimeUseCodeValues() error: %v", err)
	}
	if len(values) != 2 || values[0] != "ABC123" || values[1] != "DEF456" {
		t.Fatalf("expected codes to parse, got %v", values)
	}
}

func TestGetInAppPurchaseOfferCodeOneTimeUseCodeValues(t *testing.T) {
	response := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("code\nIAP123\nIAP456\n")),
		Header:     http.Header{},
	}
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/inAppPurchaseOfferCodeOneTimeUseCodes/code-1/values" {
			t.Fatalf("expected path /v1/inAppPurchaseOfferCodeOneTimeUseCodes/code-1/values, got %s", req.URL.Path)
		}
		if req.Header.Get("Accept") != "text/csv" {
			t.Fatalf("expected Accept=text/csv, got %q", req.Header.Get("Accept"))
		}
		assertAuthorized(t, req)
	}, response)

	values, err := client.GetInAppPurchaseOfferCodeOneTimeUseCodeValues(context.Background(), "code-1")
	if err != nil {
		t.Fatalf("GetInAppPurchaseOfferCodeOneTimeUseCodeValues() error: %v", err)
	}
	if len(values) != 2 || values[0] != "IAP123" || values[1] != "IAP456" {
		t.Fatalf("expected codes to parse, got %v", values)
	}
}

func TestCreateSubscriptionOfferCodeCustomCode_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"subscriptionOfferCodeCustomCodes","id":"custom-1","attributes":{"customCode":"SPRING"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptionOfferCodeCustomCodes" {
			t.Fatalf("expected path /v1/subscriptionOfferCodeCustomCodes, got %s", req.URL.Path)
		}
		var payload struct {
			Data struct {
				Type       string `json:"type"`
				Attributes struct {
					CustomCode     string  `json:"customCode"`
					NumberOfCodes  int     `json:"numberOfCodes"`
					ExpirationDate *string `json:"expirationDate"`
				} `json:"attributes"`
				Relationships struct {
					OfferCode struct {
						Data struct {
							Type string `json:"type"`
							ID   string `json:"id"`
						} `json:"data"`
					} `json:"offerCode"`
				} `json:"relationships"`
			} `json:"data"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode error: %v", err)
		}
		if payload.Data.Type != "subscriptionOfferCodeCustomCodes" {
			t.Fatalf("expected type=subscriptionOfferCodeCustomCodes, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.CustomCode != "SPRING2026" {
			t.Fatalf("expected customCode=SPRING2026, got %q", payload.Data.Attributes.CustomCode)
		}
		if payload.Data.Attributes.NumberOfCodes != 10 {
			t.Fatalf("expected numberOfCodes=10, got %d", payload.Data.Attributes.NumberOfCodes)
		}
		if payload.Data.Attributes.ExpirationDate == nil || *payload.Data.Attributes.ExpirationDate != "2026-02-01" {
			t.Fatalf("expected expirationDate=2026-02-01")
		}
		if payload.Data.Relationships.OfferCode.Data.Type != "subscriptionOfferCodes" {
			t.Fatalf("expected offerCode type=subscriptionOfferCodes, got %q", payload.Data.Relationships.OfferCode.Data.Type)
		}
		if payload.Data.Relationships.OfferCode.Data.ID != "OFFER_CODE_ID" {
			t.Fatalf("expected offerCode id=OFFER_CODE_ID, got %q", payload.Data.Relationships.OfferCode.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	expiration := "2026-02-01"
	req := SubscriptionOfferCodeCustomCodeCreateRequest{
		Data: SubscriptionOfferCodeCustomCodeCreateData{
			Type: ResourceTypeSubscriptionOfferCodeCustomCodes,
			Attributes: SubscriptionOfferCodeCustomCodeCreateAttributes{
				CustomCode:     "SPRING2026",
				NumberOfCodes:  10,
				ExpirationDate: &expiration,
			},
			Relationships: SubscriptionOfferCodeCustomCodeCreateRelationships{
				OfferCode: Relationship{
					Data: ResourceData{
						Type: ResourceTypeSubscriptionOfferCodes,
						ID:   "OFFER_CODE_ID",
					},
				},
			},
		},
	}
	if _, err := client.CreateSubscriptionOfferCodeCustomCode(context.Background(), req); err != nil {
		t.Fatalf("CreateSubscriptionOfferCodeCustomCode() error: %v", err)
	}
}

func TestUpdateSubscriptionOfferCodeCustomCode_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"subscriptionOfferCodeCustomCodes","id":"custom-1","attributes":{"active":false}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptionOfferCodeCustomCodes/custom-1" {
			t.Fatalf("expected path /v1/subscriptionOfferCodeCustomCodes/custom-1, got %s", req.URL.Path)
		}
		var payload struct {
			Data struct {
				Type       string `json:"type"`
				ID         string `json:"id"`
				Attributes struct {
					Active *bool `json:"active"`
				} `json:"attributes"`
			} `json:"data"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode error: %v", err)
		}
		if payload.Data.Type != "subscriptionOfferCodeCustomCodes" {
			t.Fatalf("expected type=subscriptionOfferCodeCustomCodes, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "custom-1" {
			t.Fatalf("expected id=custom-1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes.Active == nil || *payload.Data.Attributes.Active {
			t.Fatalf("expected active=false")
		}
		assertAuthorized(t, req)
	}, response)

	active := false
	if _, err := client.UpdateSubscriptionOfferCodeCustomCode(context.Background(), "custom-1", SubscriptionOfferCodeCustomCodeUpdateAttributes{Active: &active}); err != nil {
		t.Fatalf("UpdateSubscriptionOfferCodeCustomCode() error: %v", err)
	}
}

func TestUpdateSubscriptionOfferCodeOneTimeUseCode_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"subscriptionOfferCodeOneTimeUseCodes","id":"one-time-1","attributes":{"active":false}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptionOfferCodeOneTimeUseCodes/one-time-1" {
			t.Fatalf("expected path /v1/subscriptionOfferCodeOneTimeUseCodes/one-time-1, got %s", req.URL.Path)
		}
		var payload struct {
			Data struct {
				Type       string `json:"type"`
				ID         string `json:"id"`
				Attributes struct {
					Active *bool `json:"active"`
				} `json:"attributes"`
			} `json:"data"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode error: %v", err)
		}
		if payload.Data.Type != "subscriptionOfferCodeOneTimeUseCodes" {
			t.Fatalf("expected type=subscriptionOfferCodeOneTimeUseCodes, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "one-time-1" {
			t.Fatalf("expected id=one-time-1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes.Active == nil || *payload.Data.Attributes.Active {
			t.Fatalf("expected active=false")
		}
		assertAuthorized(t, req)
	}, response)

	active := false
	if _, err := client.UpdateSubscriptionOfferCodeOneTimeUseCode(context.Background(), "one-time-1", SubscriptionOfferCodeOneTimeUseCodeUpdateAttributes{Active: &active}); err != nil {
		t.Fatalf("UpdateSubscriptionOfferCodeOneTimeUseCode() error: %v", err)
	}
}

func TestCreateInAppPurchaseV2(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro","productId":"com.example.pro","inAppPurchaseType":"CONSUMABLE"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v2/inAppPurchases" {
			t.Fatalf("expected path /v2/inAppPurchases, got %s", req.URL.Path)
		}
		var payload InAppPurchaseV2CreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeInAppPurchases {
			t.Fatalf("expected type inAppPurchases, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.Name != "Pro" || payload.Data.Attributes.ProductID != "com.example.pro" {
			t.Fatalf("unexpected attributes: %+v", payload.Data.Attributes)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.App == nil {
			t.Fatalf("expected app relationship")
		}
		if payload.Data.Relationships.App.Data.Type != ResourceTypeApps || payload.Data.Relationships.App.Data.ID != "app-1" {
			t.Fatalf("unexpected relationship: %+v", payload.Data.Relationships.App.Data)
		}
		assertAuthorized(t, req)
	}, response)

	attrs := InAppPurchaseV2CreateAttributes{
		Name:              "Pro",
		ProductID:         "com.example.pro",
		InAppPurchaseType: "CONSUMABLE",
	}
	if _, err := client.CreateInAppPurchaseV2(context.Background(), "app-1", attrs); err != nil {
		t.Fatalf("CreateInAppPurchaseV2() error: %v", err)
	}
}

func TestCreateSubscriptionGroup(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Premium"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptionGroups" {
			t.Fatalf("expected path /v1/subscriptionGroups, got %s", req.URL.Path)
		}
		var payload SubscriptionGroupCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeSubscriptionGroups {
			t.Fatalf("expected type subscriptionGroups, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.ReferenceName != "Premium" {
			t.Fatalf("unexpected attributes: %+v", payload.Data.Attributes)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.App == nil {
			t.Fatalf("expected app relationship")
		}
		if payload.Data.Relationships.App.Data.Type != ResourceTypeApps || payload.Data.Relationships.App.Data.ID != "app-1" {
			t.Fatalf("unexpected relationship: %+v", payload.Data.Relationships.App.Data)
		}
		assertAuthorized(t, req)
	}, response)

	subAttrs := SubscriptionGroupCreateAttributes{ReferenceName: "Premium"}
	if _, err := client.CreateSubscriptionGroup(context.Background(), "app-1", subAttrs); err != nil {
		t.Fatalf("CreateSubscriptionGroup() error: %v", err)
	}
}

func TestUpdateSubscriptionGroup(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Updated"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptionGroups/group-1" {
			t.Fatalf("expected path /v1/subscriptionGroups/group-1, got %s", req.URL.Path)
		}
		var payload SubscriptionGroupUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.ID != "group-1" || payload.Data.Type != ResourceTypeSubscriptionGroups {
			t.Fatalf("unexpected payload: %+v", payload.Data)
		}
		if payload.Data.Attributes.ReferenceName == nil || *payload.Data.Attributes.ReferenceName != "Updated" {
			t.Fatalf("expected reference name update, got %+v", payload.Data.Attributes)
		}
		assertAuthorized(t, req)
	}, response)

	refName := "Updated"
	updateAttrs := SubscriptionGroupUpdateAttributes{ReferenceName: &refName}
	if _, err := client.UpdateSubscriptionGroup(context.Background(), "group-1", updateAttrs); err != nil {
		t.Fatalf("UpdateSubscriptionGroup() error: %v", err)
	}
}

func TestCreateSubscription(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Monthly","productId":"com.example.sub.monthly"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptions" {
			t.Fatalf("expected path /v1/subscriptions, got %s", req.URL.Path)
		}
		var payload SubscriptionCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeSubscriptions {
			t.Fatalf("expected type subscriptions, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.Name != "Monthly" || payload.Data.Attributes.ProductID != "com.example.sub.monthly" {
			t.Fatalf("unexpected attributes: %+v", payload.Data.Attributes)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.Group == nil {
			t.Fatalf("expected group relationship")
		}
		if payload.Data.Relationships.Group.Data.Type != ResourceTypeSubscriptionGroups || payload.Data.Relationships.Group.Data.ID != "group-1" {
			t.Fatalf("unexpected relationship: %+v", payload.Data.Relationships.Group.Data)
		}
		assertAuthorized(t, req)
	}, response)

	createSubAttrs := SubscriptionCreateAttributes{
		Name:      "Monthly",
		ProductID: "com.example.sub.monthly",
	}
	if _, err := client.CreateSubscription(context.Background(), "group-1", createSubAttrs); err != nil {
		t.Fatalf("CreateSubscription() error: %v", err)
	}
}

func TestSetSubscriptionInitialPrice(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Monthly","productId":"com.example.sub.monthly"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptions/sub-1" {
			t.Fatalf("expected path /v1/subscriptions/sub-1, got %s", req.URL.Path)
		}

		var payload SubscriptionUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeSubscriptions {
			t.Fatalf("expected type subscriptions, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "sub-1" {
			t.Fatalf("expected subscription ID sub-1, got %q", payload.Data.ID)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.Prices == nil {
			t.Fatalf("expected prices relationship in payload")
		}
		if len(payload.Data.Relationships.Prices.Data) != 1 {
			t.Fatalf("expected one relationship price item, got %d", len(payload.Data.Relationships.Prices.Data))
		}
		if payload.Data.Relationships.Prices.Data[0].Type != ResourceTypeSubscriptionPrices || payload.Data.Relationships.Prices.Data[0].ID != "${price-1}" {
			t.Fatalf("unexpected relationships.prices item: %+v", payload.Data.Relationships.Prices.Data[0])
		}
		if len(payload.Included) != 1 {
			t.Fatalf("expected one included item, got %d", len(payload.Included))
		}

		included := payload.Included[0]
		if included.Type != ResourceTypeSubscriptionPrices || included.ID != "${price-1}" {
			t.Fatalf("unexpected included item: %+v", included)
		}
		if included.Attributes == nil {
			t.Fatal("expected included attributes to be present")
		}
		if included.Attributes.StartDate != "2026-01-01" {
			t.Fatalf("expected startDate 2026-01-01, got %q", included.Attributes.StartDate)
		}
		if included.Attributes.Preserved == nil || !*included.Attributes.Preserved {
			t.Fatalf("expected preserveCurrentPrice=true, got %+v", included.Attributes.Preserved)
		}
		if included.Relationships.Subscription.Data.Type != ResourceTypeSubscriptions || included.Relationships.Subscription.Data.ID != "sub-1" {
			t.Fatalf("unexpected included subscription relationship: %+v", included.Relationships.Subscription.Data)
		}
		if included.Relationships.SubscriptionPricePoint.Data.Type != ResourceTypeSubscriptionPricePoints || included.Relationships.SubscriptionPricePoint.Data.ID != "price-point-1" {
			t.Fatalf("unexpected included subscriptionPricePoint relationship: %+v", included.Relationships.SubscriptionPricePoint.Data)
		}
		if included.Relationships.Territory == nil {
			t.Fatal("expected included territory relationship")
		}
		if included.Relationships.Territory.Data.Type != ResourceTypeTerritories || included.Relationships.Territory.Data.ID != "USA" {
			t.Fatalf("unexpected included territory relationship: %+v", included.Relationships.Territory.Data)
		}
		assertAuthorized(t, req)
	}, response)

	preserved := true
	attrs := SubscriptionPriceCreateAttributes{
		StartDate: "2026-01-01",
		Preserved: &preserved,
	}
	if _, err := client.SetSubscriptionInitialPrice(context.Background(), "sub-1", "price-point-1", "USA", attrs); err != nil {
		t.Fatalf("SetSubscriptionInitialPrice() error: %v", err)
	}
}

func TestSetSubscriptionInitialPrice_DoesNotReplayUnexpectedServerError(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "2")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "2ms")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	attempts := 0
	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				if req.Method != http.MethodPatch {
					t.Fatalf("expected PATCH, got %s", req.Method)
				}
				if req.URL.Path != "/v1/subscriptions/sub-1" {
					t.Fatalf("expected path /v1/subscriptions/sub-1, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)

				return jsonResponse(http.StatusGatewayTimeout, `{"errors":[{"status":"504","code":"UNEXPECTED_ERROR","title":"timeout","detail":"timed out"}]}`), nil
			}),
		},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}

	_, err = client.SetSubscriptionInitialPrice(context.Background(), "sub-1", "price-point-1", "USA", SubscriptionPriceCreateAttributes{})
	if err == nil {
		t.Fatal("expected error")
	}
	if !IsRetryable(err) {
		t.Fatalf("expected retryable error, got %v", err)
	}
	if attempts != 1 {
		t.Fatalf("expected 1 attempt, got %d", attempts)
	}
}

func TestSetSubscriptionInitialPrice_DoesNotRetryConflict(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "2ms")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	attempts := 0
	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				if req.Method != http.MethodPatch {
					t.Fatalf("expected PATCH, got %s", req.Method)
				}
				if req.URL.Path != "/v1/subscriptions/sub-1" {
					t.Fatalf("expected path /v1/subscriptions/sub-1, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)
				return jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"Conflict","detail":"duplicate"}]}`), nil
			}),
		},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}

	_, err = client.SetSubscriptionInitialPrice(context.Background(), "sub-1", "price-point-1", "USA", SubscriptionPriceCreateAttributes{})
	if err == nil {
		t.Fatal("expected conflict error")
	}
	if attempts != 1 {
		t.Fatalf("expected 1 attempt for non-retryable conflict, got %d", attempts)
	}
}

func TestCreateSubscriptionPrice(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-1","attributes":{"startDate":"2026-01-01","preserved":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptionPrices" {
			t.Fatalf("expected path /v1/subscriptionPrices, got %s", req.URL.Path)
		}
		var payload SubscriptionPriceCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeSubscriptionPrices {
			t.Fatalf("expected type subscriptionPrices, got %q", payload.Data.Type)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.Subscription == nil || payload.Data.Relationships.SubscriptionPricePoint == nil || payload.Data.Relationships.Territory == nil {
			t.Fatalf("expected subscription, price point, and territory relationships")
		}
		if payload.Data.Relationships.Subscription.Data.ID != "sub-1" || payload.Data.Relationships.SubscriptionPricePoint.Data.ID != "price-point-1" || payload.Data.Relationships.Territory.Data.ID != "USA" {
			t.Fatalf("unexpected relationships: %+v", payload.Data.Relationships)
		}
		if payload.Data.Relationships.AdditionalPriceTiers != nil {
			t.Fatal("omitted tiers must not send a relationship")
		}
		assertAuthorized(t, req)
	}, response)

	preserved := true
	priceAttrs := SubscriptionPriceCreateAttributes{
		StartDate: "2026-01-01",
		Preserved: &preserved,
	}
	if _, err := client.CreateSubscriptionPrice(context.Background(), "sub-1", "price-point-1", "USA", priceAttrs); err != nil {
		t.Fatalf("CreateSubscriptionPrice() error: %v", err)
	}
}

func TestCreateSubscriptionPriceWithPlanType(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-1","attributes":{"planType":"MONTHLY"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		var payload SubscriptionPriceCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.PlanType != SubscriptionPlanTypeMonthly {
			t.Fatalf("expected planType MONTHLY, got %#v", payload.Data.Attributes)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateSubscriptionPrice(context.Background(), "sub-1", "price-point-1", "NOR", SubscriptionPriceCreateAttributes{
		PlanType: SubscriptionPlanTypeMonthly,
	}); err != nil {
		t.Fatalf("CreateSubscriptionPrice() error: %v", err)
	}
}

func TestCreateSubscriptionPrice_DoesNotReplayRequestTimeout(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "2")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "2ms")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	attempts := 0
	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				if req.Method != http.MethodPost {
					t.Fatalf("expected POST, got %s", req.Method)
				}
				if req.URL.Path != "/v1/subscriptionPrices" {
					t.Fatalf("expected path /v1/subscriptionPrices, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)

				return jsonResponse(http.StatusRequestTimeout, `{"errors":[{"status":"408","code":"REQUEST_TIMEOUT","title":"Request timeout","detail":"The request may have completed."}]}`), nil
			}),
		},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}

	_, err = client.CreateSubscriptionPrice(context.Background(), "sub-1", "price-point-1", "USA", SubscriptionPriceCreateAttributes{})
	if err == nil {
		t.Fatal("expected error")
	}
	if !IsRetryable(err) {
		t.Fatalf("expected retryable error, got %v", err)
	}
	if attempts != 1 {
		t.Fatalf("expected 1 attempt, got %d", attempts)
	}
}

func TestCreateSubscriptionPrice_DoesNotRetryConflict(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "2ms")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	attempts := 0
	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				if req.Method != http.MethodPost {
					t.Fatalf("expected POST, got %s", req.Method)
				}
				if req.URL.Path != "/v1/subscriptionPrices" {
					t.Fatalf("expected path /v1/subscriptionPrices, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)
				return jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"Conflict","detail":"duplicate"}]}`), nil
			}),
		},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}

	_, err = client.CreateSubscriptionPrice(context.Background(), "sub-1", "price-point-1", "USA", SubscriptionPriceCreateAttributes{})
	if err == nil {
		t.Fatal("expected conflict error")
	}
	if attempts != 1 {
		t.Fatalf("expected 1 attempt for non-retryable conflict, got %d", attempts)
	}
}

func TestCreateSubscriptionAvailability(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/subscriptionAvailabilities" {
			t.Fatalf("expected path /v1/subscriptionAvailabilities, got %s", req.URL.Path)
		}
		var payload SubscriptionAvailabilityCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeSubscriptionAvailabilities {
			t.Fatalf("expected type subscriptionAvailabilities, got %q", payload.Data.Type)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.Subscription == nil || payload.Data.Relationships.AvailableTerritories == nil {
			t.Fatalf("expected subscription and territory relationships")
		}
		if payload.Data.Relationships.Subscription.Data.ID != "sub-1" {
			t.Fatalf("unexpected subscription relationship: %+v", payload.Data.Relationships.Subscription.Data)
		}
		if len(payload.Data.Relationships.AvailableTerritories.Data) != 2 {
			t.Fatalf("expected 2 territories, got %d", len(payload.Data.Relationships.AvailableTerritories.Data))
		}
		assertAuthorized(t, req)
	}, response)

	availAttrs := SubscriptionAvailabilityAttributes{AvailableInNewTerritories: true}
	if _, err := client.CreateSubscriptionAvailability(context.Background(), "sub-1", []string{"USA", "CAN"}, availAttrs); err != nil {
		t.Fatalf("CreateSubscriptionAvailability() error: %v", err)
	}
}

func TestCreateSubscriptionAvailability_DoesNotReplayUnexpectedServerError(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "2")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "2ms")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	attempts := 0
	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				if req.Method != http.MethodPost {
					t.Fatalf("expected POST, got %s", req.Method)
				}
				if req.URL.Path != "/v1/subscriptionAvailabilities" {
					t.Fatalf("expected path /v1/subscriptionAvailabilities, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)

				return jsonResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"unexpected","detail":"retry me"}]}`), nil
			}),
		},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}

	_, err = client.CreateSubscriptionAvailability(context.Background(), "sub-1", []string{"USA", "CAN"}, SubscriptionAvailabilityAttributes{AvailableInNewTerritories: true})
	if err == nil {
		t.Fatal("expected error")
	}
	if !IsRetryable(err) {
		t.Fatalf("expected retryable error, got %v", err)
	}
	if attempts != 1 {
		t.Fatalf("expected 1 attempt, got %d", attempts)
	}
}

func TestCreateSubscriptionAvailability_DoesNotRetryValidationError(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "2ms")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	attempts := 0
	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				if req.Method != http.MethodPost {
					t.Fatalf("expected POST, got %s", req.Method)
				}
				if req.URL.Path != "/v1/subscriptionAvailabilities" {
					t.Fatalf("expected path /v1/subscriptionAvailabilities, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)
				return jsonResponse(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_ERROR","title":"unprocessable","detail":"invalid territory"}]}`), nil
			}),
		},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}

	_, err = client.CreateSubscriptionAvailability(context.Background(), "sub-1", []string{"USA", "CAN"}, SubscriptionAvailabilityAttributes{AvailableInNewTerritories: true})
	if err == nil {
		t.Fatal("expected validation error")
	}
	if attempts != 1 {
		t.Fatalf("expected 1 attempt for non-retryable validation error, got %d", attempts)
	}
}

func TestCreateWinBackOffer_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"winBackOffers","id":"offer-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/winBackOffers" {
			t.Fatalf("expected path /v1/winBackOffers, got %s", req.URL.Path)
		}
		var payload WinBackOfferCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode error: %v", err)
		}
		if payload.Data.Type != ResourceTypeWinBackOffers {
			t.Fatalf("expected type winBackOffers, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.ReferenceName != "Spring Offer" {
			t.Fatalf("expected referenceName, got %q", payload.Data.Attributes.ReferenceName)
		}
		if payload.Data.Attributes.OfferID != "OFFER-1" {
			t.Fatalf("expected offerId, got %q", payload.Data.Attributes.OfferID)
		}
		if payload.Data.Relationships.Subscription.Data.Type != ResourceTypeSubscriptions {
			t.Fatalf("expected subscription type subscriptions, got %q", payload.Data.Relationships.Subscription.Data.Type)
		}
		if payload.Data.Relationships.Subscription.Data.ID != "sub-1" {
			t.Fatalf("expected subscription id sub-1, got %q", payload.Data.Relationships.Subscription.Data.ID)
		}
		if len(payload.Data.Relationships.Prices.Data) != 1 {
			t.Fatalf("expected 1 price relationship, got %d", len(payload.Data.Relationships.Prices.Data))
		}
		if payload.Data.Relationships.Prices.Data[0].ID != "${price-1}" {
			t.Fatalf("expected temporary price id ${price-1}, got %q", payload.Data.Relationships.Prices.Data[0].ID)
		}
		if len(payload.Included) != 1 {
			t.Fatalf("expected 1 included price, got %d", len(payload.Included))
		}
		included := payload.Included[0]
		if included.Type != ResourceTypeWinBackOfferPrices || included.ID != "${price-1}" {
			t.Fatalf("unexpected included item: %+v", included)
		}
		if included.Relationships == nil {
			t.Fatal("expected included price relationships")
		}
		if included.Relationships.Territory.Data.Type != ResourceTypeTerritories || included.Relationships.Territory.Data.ID != "USA" {
			t.Fatalf("unexpected included territory relationship: %+v", included.Relationships.Territory.Data)
		}
		if included.Relationships.SubscriptionPricePoint.Data.Type != ResourceTypeSubscriptionPricePoints || included.Relationships.SubscriptionPricePoint.Data.ID != "price-point-1" {
			t.Fatalf("unexpected included subscriptionPricePoint relationship: %+v", included.Relationships.SubscriptionPricePoint.Data)
		}
		assertAuthorized(t, req)
	}, response)

	waitBetween := 6
	sinceMinimum, sinceMaximum := 3, 12
	req := WinBackOfferCreateRequest{
		Data: WinBackOfferCreateData{
			Type: ResourceTypeWinBackOffers,
			Attributes: WinBackOfferCreateAttributes{
				ReferenceName: "Spring Offer",
				OfferID:       "OFFER-1",
				Duration:      SubscriptionOfferDurationOneMonth,
				OfferMode:     SubscriptionOfferModePayAsYouGo,
				PeriodCount:   1,
				CustomerEligibilityPaidSubscriptionDurationInMonths: 6,
				CustomerEligibilityTimeSinceLastSubscribedInMonths:  IntegerRange{Minimum: &sinceMinimum, Maximum: &sinceMaximum},
				CustomerEligibilityWaitBetweenOffersInMonths:        &waitBetween,
				StartDate: "2026-02-01",
				Priority:  WinBackOfferPriorityHigh,
			},
			Relationships: WinBackOfferCreateRelationships{
				Subscription: Relationship{
					Data: ResourceData{Type: ResourceTypeSubscriptions, ID: "sub-1"},
				},
				Prices: RelationshipList{Data: []ResourceData{
					{Type: ResourceTypeWinBackOfferPrices, ID: "${price-1}"},
				}},
			},
		},
		Included: []WinBackOfferPriceInlineCreate{
			{
				Type: ResourceTypeWinBackOfferPrices,
				ID:   "${price-1}",
				Relationships: &WinBackOfferPriceRelationships{
					Territory: Relationship{
						Data: ResourceData{Type: ResourceTypeTerritories, ID: "USA"},
					},
					SubscriptionPricePoint: &Relationship{
						Data: ResourceData{Type: ResourceTypeSubscriptionPricePoints, ID: "price-point-1"},
					},
				},
			},
		},
	}

	if _, err := client.CreateWinBackOffer(context.Background(), req); err != nil {
		t.Fatalf("CreateWinBackOffer() error: %v", err)
	}
}

func TestUpdateWinBackOffer_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"winBackOffers","id":"offer-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/winBackOffers/offer-1" {
			t.Fatalf("expected path /v1/winBackOffers/offer-1, got %s", req.URL.Path)
		}
		var payload WinBackOfferUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode error: %v", err)
		}
		if payload.Data.Type != ResourceTypeWinBackOffers || payload.Data.ID != "offer-1" {
			t.Fatalf("unexpected payload: %+v", payload.Data)
		}
		if payload.Data.Attributes.Priority == nil || *payload.Data.Attributes.Priority != WinBackOfferPriorityNormal {
			t.Fatalf("expected priority NORMAL, got %+v", payload.Data.Attributes.Priority)
		}
		assertAuthorized(t, req)
	}, response)

	priority := WinBackOfferPriorityNormal
	attrs := WinBackOfferUpdateAttributes{
		Priority: &priority,
	}
	if _, err := client.UpdateWinBackOffer(context.Background(), "offer-1", attrs); err != nil {
		t.Fatalf("UpdateWinBackOffer() error: %v", err)
	}
}

func TestCreatePromotedPurchase_Subscription_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"promotedPurchases","id":"promo-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/promotedPurchases" {
			t.Fatalf("expected path /v1/promotedPurchases, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload PromotedPurchaseCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypePromotedPurchases {
			t.Fatalf("expected type promotedPurchases, got %q", payload.Data.Type)
		}
		if !payload.Data.Attributes.VisibleForAllUsers {
			t.Fatalf("expected visibleForAllUsers true")
		}
		if payload.Data.Relationships.App.Data.Type != ResourceTypeApps || payload.Data.Relationships.App.Data.ID != "app-1" {
			t.Fatalf("expected app relationship, got %+v", payload.Data.Relationships.App.Data)
		}
		if payload.Data.Relationships.Subscription == nil || payload.Data.Relationships.Subscription.Data.ID != "sub-1" {
			t.Fatalf("expected subscription relationship, got %+v", payload.Data.Relationships.Subscription)
		}
		if payload.Data.Relationships.InAppPurchaseV2 != nil {
			t.Fatalf("expected no inAppPurchaseV2 relationship")
		}
		assertAuthorized(t, req)
	}, response)

	attrs := PromotedPurchaseCreateAttributes{VisibleForAllUsers: true}
	relationships := PromotedPurchaseCreateRelationships{
		App: Relationship{
			Data: ResourceData{Type: ResourceTypeApps, ID: "app-1"},
		},
		Subscription: &Relationship{
			Data: ResourceData{Type: ResourceTypeSubscriptions, ID: "sub-1"},
		},
	}

	if _, err := client.CreatePromotedPurchase(context.Background(), attrs, relationships); err != nil {
		t.Fatalf("CreatePromotedPurchase() error: %v", err)
	}
}

func TestCreatePromotedPurchase_InAppPurchase_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"promotedPurchases","id":"promo-2"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/promotedPurchases" {
			t.Fatalf("expected path /v1/promotedPurchases, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload PromotedPurchaseCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Relationships.InAppPurchaseV2 == nil || payload.Data.Relationships.InAppPurchaseV2.Data.ID != "iap-1" {
			t.Fatalf("expected inAppPurchaseV2 relationship, got %+v", payload.Data.Relationships.InAppPurchaseV2)
		}
		if payload.Data.Relationships.Subscription != nil {
			t.Fatalf("expected no subscription relationship")
		}
		assertAuthorized(t, req)
	}, response)

	attrs := PromotedPurchaseCreateAttributes{VisibleForAllUsers: true}
	relationships := PromotedPurchaseCreateRelationships{
		App: Relationship{
			Data: ResourceData{Type: ResourceTypeApps, ID: "app-1"},
		},
		InAppPurchaseV2: &Relationship{
			Data: ResourceData{Type: ResourceTypeInAppPurchases, ID: "iap-1"},
		},
	}

	if _, err := client.CreatePromotedPurchase(context.Background(), attrs, relationships); err != nil {
		t.Fatalf("CreatePromotedPurchase() error: %v", err)
	}
}

func TestUpdatePromotedPurchase_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"promotedPurchases","id":"promo-1","attributes":{"enabled":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/promotedPurchases/promo-1" {
			t.Fatalf("expected path /v1/promotedPurchases/promo-1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload PromotedPurchaseUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypePromotedPurchases {
			t.Fatalf("expected type promotedPurchases, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "promo-1" {
			t.Fatalf("expected id promo-1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.Enabled == nil || !*payload.Data.Attributes.Enabled {
			t.Fatalf("expected enabled=true, got %+v", payload.Data.Attributes)
		}
		assertAuthorized(t, req)
	}, response)

	enabled := true
	attrs := PromotedPurchaseUpdateAttributes{Enabled: &enabled}
	if _, err := client.UpdatePromotedPurchase(context.Background(), "promo-1", attrs); err != nil {
		t.Fatalf("UpdatePromotedPurchase() error: %v", err)
	}
}
