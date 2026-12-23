package cmd

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestWinBackOfferCreateDryRun(t *testing.T) {
	const args = "subscriptions offers win-back create --subscription-id 123 --reference-name spring --offer-id spring-1 --duration ONE_MONTH --period-count 1 --eligibility-paid-months 6 --eligibility-last-subscribed-min 3 --eligibility-last-subscribed-max 12 --start-date 2030-03-01 --priority HIGH --offer-mode FREE_TRIAL --territory US,FR --dry-run --output json"
	result := runSubscriptionPricingCommand(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request during preview: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusBadRequest)
	}, strings.Fields(args)...)
	if result.exitCode != 0 {
		t.Fatalf("exit %d: %s", result.exitCode, result.stderr)
	}
	var preview struct {
		DryRun               bool
		SubscriptionSelector string
		Attributes           asc.WinBackOfferCreateAttributes
		Prices               []asc.WinBackOfferPriceInlineCreate
	}
	if err := json.Unmarshal([]byte(result.stdout), &preview); err != nil {
		t.Fatal(err)
	}
	if !preview.DryRun || preview.SubscriptionSelector != "123" || preview.Attributes.OfferID != "spring-1" || len(preview.Prices) != 2 {
		t.Fatalf("unexpected preview: %s", result.stdout)
	}
	for i, want := range []string{"USA", "FRA"} {
		rel := preview.Prices[i].Relationships
		if rel == nil || rel.Territory.Data.ID != want || rel.SubscriptionPricePoint != nil {
			t.Fatalf("unexpected price for %s: %+v", want, rel)
		}
	}
}
