package asc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

func TestCreatePassTypeID_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"passTypeIds","id":"p1","attributes":{"name":"Wallet","identifier":"pass.com.example"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/passTypeIds" {
			t.Fatalf("expected path /v1/passTypeIds, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload PassTypeIDCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypePassTypeIds {
			t.Fatalf("expected type passTypeIds, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.Identifier != "pass.com.example" {
			t.Fatalf("expected identifier pass.com.example, got %q", payload.Data.Attributes.Identifier)
		}
		if payload.Data.Attributes.Name != "Wallet" {
			t.Fatalf("expected name Wallet, got %q", payload.Data.Attributes.Name)
		}
		assertAuthorized(t, req)
	}, response)

	attrs := PassTypeIDCreateAttributes{
		Name:       "Wallet",
		Identifier: "pass.com.example",
	}
	if _, err := client.CreatePassTypeID(context.Background(), attrs); err != nil {
		t.Fatalf("CreatePassTypeID() error: %v", err)
	}
}

func TestUpdatePassTypeID_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"passTypeIds","id":"p1","attributes":{"name":"Updated","identifier":"pass.com.example"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/passTypeIds/p1" {
			t.Fatalf("expected path /v1/passTypeIds/p1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload PassTypeIDUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypePassTypeIds {
			t.Fatalf("expected type passTypeIds, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "p1" {
			t.Fatalf("expected id p1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.Name == nil || payload.Data.Attributes.Name.Value == nil {
			t.Fatalf("expected name Updated, got %v", payload.Data.Attributes)
		}
		if *payload.Data.Attributes.Name.Value != "Updated" {
			t.Fatalf("expected name Updated, got %v", payload.Data.Attributes.Name.Value)
		}
		assertAuthorized(t, req)
	}, response)

	updated := "Updated"
	attrs := PassTypeIDUpdateAttributes{Name: &NullableString{Value: &updated}}
	if _, err := client.UpdatePassTypeID(context.Background(), "p1", attrs); err != nil {
		t.Fatalf("UpdatePassTypeID() error: %v", err)
	}
}

func TestPassTypeIDsGetEndpoints(t *testing.T) {
	ctx := context.Background()
	runEndpointRequestCases(t, http.MethodGet, http.StatusOK, []endpointRequestCase{
		{
			name: "TestGetPassTypeIDs_WithFilters",
			path: "/v1/passTypeIds",
			query: map[string]string{
				"filter[identifier]": "pass.com.example",
				"filter[name]":       "Wallet",
			},
			body: `{"data":[{"type":"passTypeIds","id":"p1","attributes":{"name":"Wallet","identifier":"pass.com.example"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetPassTypeIDs(ctx, WithPassTypeIDsFilterIdentifier("pass.com.example"), WithPassTypeIDsFilterName("Wallet")))
			},
		},
		{
			name: "TestGetPassTypeID_SendsRequest",
			path: "/v1/passTypeIds/p1",
			body: `{"data":{"type":"passTypeIds","id":"p1","attributes":{"name":"Wallet","identifier":"pass.com.example"}}}`,
			call: func(c *Client) error { return discardResult(c.GetPassTypeID(ctx, "p1")) },
		},
		{
			name:  "TestGetPassTypeIDCertificates_SendsRequest",
			path:  "/v1/passTypeIds/p1/certificates",
			query: map[string]string{"limit": "10"},
			body:  `{"data":[{"type":"certificates","id":"c1","attributes":{"name":"Cert","certificateType":"APPLE_PAY"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetPassTypeIDCertificates(ctx, "p1", Limit[PassTypeIDCertificatesOption](10)))
			},
		},
		{
			name:  "TestGetPassTypeIDCertificatesRelationships_SendsRequest",
			path:  "/v1/passTypeIds/p1/relationships/certificates",
			query: map[string]string{"limit": "5"},
			body:  `{"data":[{"type":"certificates","id":"c1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetPassTypeIDCertificatesRelationships(ctx, "p1", Limit[LinkagesOption](5)))
			},
		},
	})
}
