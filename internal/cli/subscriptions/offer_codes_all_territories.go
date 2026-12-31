package subscriptions

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const offerCodesCreateCommandName = "subscriptions offers offer-codes create"

// planOfferCodeForAllTerritories returns one price per territory where the
// subscription is sold. price is empty for a free offer. For a paid offer it is
// the customer price in priceTerritory, and the other territories use Apple's
// equal price; territories without one are returned as missing.
func planOfferCodeForAllTerritories(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	typedApp, subscriptionID string,
	planType asc.SubscriptionPlanType,
	price, priceTerritory string,
) ([]asc.SubscriptionOfferCodeCreatePrice, []string, error) {
	_, territories, err := subscriptionOfferTerritories(ctx, d, client, offerCodesCreateCommandName, typedApp, subscriptionID, planType)
	if err != nil {
		return nil, nil, err
	}
	if len(territories) == 0 {
		return nil, nil, shared.WithDiagnostic(
			shared.NewValidationError(fmt.Errorf("%s: the subscription is not available in any territory", offerCodesCreateCommandName)),
			shared.DiagnosticStateNotReady, "--all-territories",
		)
	}
	slices.Sort(territories)

	prices := make([]asc.SubscriptionOfferCodeCreatePrice, 0, len(territories))
	if price == "" {
		for _, territory := range territories {
			prices = append(prices, asc.SubscriptionOfferCodeCreatePrice{Territory: territory})
		}
		return prices, nil, nil
	}

	base, err := shared.WaitOutRateLimit(ctx, func() (equalization, error) {
		id, customerPrice, err := findPricePoint(ctx, d, client, subscriptionID, priceTerritory, price)
		return equalization{Price: customerPrice, PricePointID: id}, err
	})
	if err != nil {
		if _, ok := shared.DiagnosticFromError(err); ok {
			err = shared.WithDiagnostic(err, shared.DiagnosticInvalidInput, "--price")
		}
		return nil, nil, fmt.Errorf("%s: %w", offerCodesCreateCommandName, err)
	}
	equalizations, err := shared.WaitOutRateLimit(ctx, func() ([]equalization, error) {
		return fetchEqualizations(ctx, d, client, base.PricePointID, priceTerritory)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", offerCodesCreateCommandName, err)
	}
	byTerritory := make(map[string]equalization, len(equalizations)+1)
	for _, equal := range equalizations {
		byTerritory[strings.ToUpper(equal.Territory)] = equal
	}
	byTerritory[priceTerritory] = base

	var missing []string
	for _, territory := range territories {
		equal, ok := byTerritory[territory]
		if !ok || equal.PricePointID == "" {
			missing = append(missing, territory)
			continue
		}
		prices = append(prices, asc.SubscriptionOfferCodeCreatePrice{
			Territory:     territory,
			CustomerPrice: equal.Price,
			PricePointID:  equal.PricePointID,
		})
	}
	return prices, missing, nil
}

func missingOfferCodeTerritoriesError(missing []string) error {
	const hint = "Preview the other prices with --dry-run --output json, then pass the territories you want with their price points in --prices."
	return shared.WithRecoveryHints(shared.WithDiagnostic(
		shared.NewValidationError(fmt.Errorf("%s: nothing was created, because Apple lists no equal price for %s", offerCodesCreateCommandName, strings.Join(missing, ", "))),
		shared.DiagnosticInvalidInput, "--all-territories",
	), hint, hint)
}
