package validate

import (
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/pricing"
)

func currentAppPaidPricingEvidence(pages []*asc.AppPricesResponse, now time.Time) (bool, bool) {
	return pricing.ResolveCurrentAppPaidPricing(pages, now)
}
