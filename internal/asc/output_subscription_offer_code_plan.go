package asc

import "strings"

// SubscriptionOfferCodeCreatePlan is what offer-codes create --dry-run would
// send. MissingTerritories are sale territories without an equal price; create
// refuses to leave them out.
type SubscriptionOfferCodeCreatePlan struct {
	SubscriptionID     string                             `json:"subscriptionId"`
	Name               string                             `json:"name"`
	OfferMode          string                             `json:"offerMode"`
	DryRun             bool                               `json:"dryRun"`
	AllTerritories     bool                               `json:"allTerritories"`
	Total              int                                `json:"total"`
	Prices             []SubscriptionOfferCodeCreatePrice `json:"prices"`
	MissingTerritories []string                           `json:"missingTerritories,omitempty"`
}

// SubscriptionOfferCodeCreatePrice is one territory of a planned offer code.
// A free offer has no price point.
type SubscriptionOfferCodeCreatePrice struct {
	Territory     string `json:"territory"`
	CustomerPrice string `json:"customerPrice,omitempty"`
	PricePointID  string `json:"pricePointId,omitempty"`
}

func renderSubscriptionOfferCodeCreatePlan(plan *SubscriptionOfferCodeCreatePlan, render func([]string, [][]string)) error {
	rows := make([][]string, 0, len(plan.Prices))
	for _, price := range plan.Prices {
		rows = append(rows, []string{
			SanitizeTerminalText(price.Territory),
			SanitizeTerminalText(price.CustomerPrice),
			SanitizeTerminalText(price.PricePointID),
		})
	}
	render([]string{"Territory", "Customer Price", "Price Point"}, rows)
	if len(plan.MissingTerritories) > 0 {
		render([]string{"Territories Without An Equal Price"}, [][]string{{SanitizeTerminalText(strings.Join(plan.MissingTerritories, ", "))}})
	}
	return nil
}
