package asc

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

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
