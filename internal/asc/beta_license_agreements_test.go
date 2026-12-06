package asc

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestGetBetaLicenseAgreements(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaLicenseAgreements" {
			t.Fatalf("expected path /v1/betaLicenseAgreements, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if got := values.Get("filter[app]"); got != "app-1,app-2" {
			t.Fatalf("expected filter[app]=app-1,app-2, got %q", got)
		}
		if got := values.Get("fields[betaLicenseAgreements]"); got != "agreementText" {
			t.Fatalf("expected fields[betaLicenseAgreements]=agreementText, got %q", got)
		}
		if got := values.Get("fields[apps]"); got != "name" {
			t.Fatalf("expected fields[apps]=name, got %q", got)
		}
		if got := values.Get("include"); got != "app" {
			t.Fatalf("expected include=app, got %q", got)
		}
		if got := values.Get("limit"); got != "50" {
			t.Fatalf("expected limit=50, got %q", got)
		}
		assertAuthorized(t, req)
	}, response)

	_, err := client.GetBetaLicenseAgreements(
		context.Background(),
		WithBetaLicenseAgreementsAppIDs([]string{"app-1", "app-2"}),
		WithBetaLicenseAgreementsFields([]string{"agreementText"}),
		WithBetaLicenseAgreementsAppFields([]string{"name"}),
		WithBetaLicenseAgreementsInclude([]string{"app"}),
		Limit[BetaLicenseAgreementsOption](50),
	)
	if err != nil {
		t.Fatalf("GetBetaLicenseAgreements() error: %v", err)
	}
}

func TestUpdateBetaLicenseAgreement(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"betaLicenseAgreements","id":"bla-1","attributes":{"agreementText":"Updated terms"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaLicenseAgreements/bla-1" {
			t.Fatalf("expected path /v1/betaLicenseAgreements/bla-1, got %s", req.URL.Path)
		}
		var payload BetaLicenseAgreementUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaLicenseAgreements {
			t.Fatalf("expected type betaLicenseAgreements, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.AgreementText == nil {
			t.Fatalf("expected agreementText in payload")
		}
		assertAuthorized(t, req)
	}, response)

	text := "Updated terms"
	if _, err := client.UpdateBetaLicenseAgreement(context.Background(), "bla-1", &text); err != nil {
		t.Fatalf("UpdateBetaLicenseAgreement() error: %v", err)
	}
}

func TestBetaLicenseAgreementsGetEndpoints(t *testing.T) {
	ctx := context.Background()
	runEndpointRequestCases(t, http.MethodGet, http.StatusOK, []endpointRequestCase{
		{
			name: "TestGetBetaLicenseAgreement",
			path: "/v1/betaLicenseAgreements/bla-1",
			query: map[string]string{
				"fields[betaLicenseAgreements]": "agreementText",
				"include":                       "app",
			},
			body: `{"data":{"type":"betaLicenseAgreements","id":"bla-1","attributes":{"agreementText":"Terms"}}}`,
			call: func(c *Client) error {
				return discardResult(c.GetBetaLicenseAgreement(ctx, "bla-1", WithBetaLicenseAgreementFields([]string{"agreementText"}), WithBetaLicenseAgreementInclude([]string{"app"})))
			},
		},
		{
			name: "TestGetBetaLicenseAgreementForApp",
			path: "/v1/apps/app-1/betaLicenseAgreement",
			query: map[string]string{
				"fields[betaLicenseAgreements]": "agreementText",
			},
			body: `{"data":{"type":"betaLicenseAgreements","id":"bla-1","attributes":{"agreementText":"Terms"}}}`,
			call: func(c *Client) error {
				return discardResult(c.GetBetaLicenseAgreementForApp(ctx, "app-1", []string{"agreementText"}))
			},
		},
	})
}
