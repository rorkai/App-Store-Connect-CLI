package asc

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

func TestOfferCodePriceRelationshipIDsWithoutPricePoint(t *testing.T) {
	raw := json.RawMessage(`{
		"territory": {
			"data": {
				"type": "territories",
				"id": "DEU"
			}
		}
	}`)

	territoryID, pricePointID, err := offerCodePriceRelationshipIDs(raw)
	if err != nil {
		t.Fatalf("offerCodePriceRelationshipIDs() error: %v", err)
	}
	if territoryID != "DEU" {
		t.Fatalf("expected territory DEU, got %q", territoryID)
	}
	if pricePointID != "" {
		t.Fatalf("expected empty price point, got %q", pricePointID)
	}
}

func TestOfferCodeRedeemURL(t *testing.T) {
	tests := []struct {
		name  string
		appID string
		code  string
		want  string
	}{
		{
			name:  "standard app id and code",
			appID: "6837858011",
			code:  "LKXJNJARTME8JWH7FA",
			want:  "https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=LKXJNJARTME8JWH7FA",
		},
		{
			name:  "trims whitespace and query-escapes reserved chars",
			appID: " 6837858011 ",
			code:  " SPRING 2026+VIP ",
			want:  "https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=SPRING+2026%2BVIP",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := OfferCodeRedeemURL(test.appID, test.code); got != test.want {
				t.Fatalf("OfferCodeRedeemURL(%q, %q) = %q, want %q", test.appID, test.code, got, test.want)
			}
		})
	}
}

func TestOfferCodeValuesRowsAndJSON(t *testing.T) {
	t.Run("without redeem URLs", func(t *testing.T) {
		result := &OfferCodeValuesResult{Codes: []string{"ABC123", "DEF456"}}

		headers, rows := offerCodeValuesRows(result)
		if !slices.Equal(headers, []string{"Code"}) {
			t.Fatalf("headers = %v, want [Code]", headers)
		}
		if len(rows) != 2 || !slices.Equal(rows[0], []string{"ABC123"}) || !slices.Equal(rows[1], []string{"DEF456"}) {
			t.Fatalf("unexpected rows: %v", rows)
		}

		var buf bytes.Buffer
		if err := PrintJSONTo(&buf, result); err != nil {
			t.Fatalf("PrintJSONTo error: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(buf.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal json: %v", err)
		}
		if _, exists := payload["redeemUrls"]; exists {
			t.Fatalf("expected redeemUrls to be omitted, got %s", buf.String())
		}
	})

	t.Run("with redeem URLs", func(t *testing.T) {
		result := &OfferCodeValuesResult{
			Codes: []string{"ABC123", "DEF456"},
			RedeemURLs: []string{
				"https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=ABC123",
			},
		}

		headers, rows := offerCodeValuesRows(result)
		if !slices.Equal(headers, []string{"Code", "Redeem URL"}) {
			t.Fatalf("headers = %v, want [Code Redeem URL]", headers)
		}
		if len(rows) != 2 {
			t.Fatalf("expected 2 rows, got %d", len(rows))
		}
		if !slices.Equal(rows[0], []string{"ABC123", "https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=ABC123"}) {
			t.Fatalf("unexpected first row: %v", rows[0])
		}
		if !slices.Equal(rows[1], []string{"DEF456", ""}) {
			t.Fatalf("unexpected second row: %v", rows[1])
		}

		var buf bytes.Buffer
		if err := PrintJSONTo(&buf, result); err != nil {
			t.Fatalf("PrintJSONTo error: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(buf.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal json: %v", err)
		}
		urls, ok := payload["redeemUrls"].([]any)
		if !ok || len(urls) != 1 || urls[0] != "https://apps.apple.com/redeem?ctx=offercodes&id=6837858011&code=ABC123" {
			t.Fatalf("unexpected redeemUrls in json: %#v", payload["redeemUrls"])
		}
	})
}
