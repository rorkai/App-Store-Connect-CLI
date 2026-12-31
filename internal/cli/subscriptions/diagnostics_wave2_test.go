package subscriptions

import (
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestClassifySubscriptionReviewScreenshotIncludesDeleteHintAndDiagnostic(t *testing.T) {
	state := "COMPLETE"
	resp := &asc.SubscriptionAppStoreReviewScreenshotResponse{}
	resp.Data.ID = "shot-123"
	resp.Data.Attributes.SourceFileChecksum = "abc"
	resp.Data.Attributes.AssetDeliveryState = &asc.AppMediaAssetState{State: &state}

	_, err := classifySubscriptionReviewScreenshot(resp, subscriptionReviewScreenshotTarget{Checksum: "def"})
	if err == nil {
		t.Fatal("expected conflict error")
	}
	if !strings.Contains(err.Error(), `asc subscriptions review screenshots delete --screenshot-id "shot-123" --confirm`) {
		t.Fatalf("expected delete hint with id, got: %v", err)
	}
	diag, ok := shared.DiagnosticFromError(err)
	if !ok || diag.Code != shared.DiagnosticResourceConflict {
		t.Fatalf("diagnostic = %+v (ok=%v), want resource_conflict", diag, ok)
	}
}

func TestClosestSubscriptionPriceHint(t *testing.T) {
	tiers := []shared.TierEntry{
		{Tier: 1, CustomerPrice: "4.99"},
		{Tier: 2, CustomerPrice: "5.99"},
		{Tier: 3, CustomerPrice: "9.99"},
	}
	hint := closestSubscriptionPriceHint(tiers, "5.50", "", "sub-1", "USA")
	if !strings.Contains(hint, "4.99, 5.99") || !strings.Contains(hint, `asc subscriptions pricing price-points list --subscription-id "sub-1" --territory USA --paginate`) {
		t.Fatalf("unexpected hint: %q", hint)
	}
}
