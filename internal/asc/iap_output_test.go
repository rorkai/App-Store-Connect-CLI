package asc

import (
	"encoding/json"
	"testing"
)

func TestInAppPurchaseOfferPriceRelationshipIDs_MissingPricePointIsUnknown(t *testing.T) {
	relationships := json.RawMessage(`{"territory":{"data":{"type":"territories","id":"USA"}}}`)

	territoryID, pricePointID, err := inAppPurchaseOfferPriceRelationshipIDs(relationships)
	if err != nil {
		t.Fatalf("unexpected relationship decode error: %v", err)
	}
	if territoryID != "USA" {
		t.Fatalf("expected territory USA, got %q", territoryID)
	}
	if pricePointID != "" {
		t.Fatalf("expected an unknown price point when the relationship is absent, got %q", pricePointID)
	}
}
