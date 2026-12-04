package asc

import (
	"encoding/json"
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
