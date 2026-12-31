package asc

import (
	"fmt"
	"strings"
)

// SubscriptionIntroductoryOffersSummary groups the per-territory introductory
// offers of a subscription. SaleTerritories and TerritoriesWithoutOffer are
// absent when they are unknown.
type SubscriptionIntroductoryOffersSummary struct {
	SubscriptionID          string                               `json:"subscriptionId"`
	Total                   int                                  `json:"total"`
	Offers                  []SubscriptionIntroductoryOfferGroup `json:"offers"`
	SaleTerritories         *int                                 `json:"saleTerritories,omitempty"`
	TerritoriesWithoutOffer *[]string                            `json:"territoriesWithoutOffer,omitempty"`
}

// SubscriptionIntroductoryOfferGroup is the same offer in one or more
// territories. Status is current, scheduled, or ended. OffersWithoutTerritory
// counts offers whose territory Apple did not name.
type SubscriptionIntroductoryOfferGroup struct {
	Status                     string                    `json:"status"`
	OfferMode                  SubscriptionOfferMode     `json:"offerMode"`
	Duration                   SubscriptionOfferDuration `json:"duration"`
	NumberOfPeriods            int                       `json:"numberOfPeriods"`
	TargetSubscriptionPlanType SubscriptionPlanType      `json:"targetSubscriptionPlanType,omitempty"`
	StartDate                  string                    `json:"startDate,omitempty"`
	EndDate                    string                    `json:"endDate,omitempty"`
	OfferCount                 int                       `json:"offerCount"`
	OffersWithoutTerritory     int                       `json:"offersWithoutTerritory,omitempty"`
	Territories                []string                  `json:"territories"`
}

func renderSubscriptionIntroductoryOffersSummary(summary *SubscriptionIntroductoryOffersSummary, render func([]string, [][]string)) error {
	rows := make([][]string, 0, len(summary.Offers))
	for _, group := range summary.Offers {
		territories := introductoryOfferTerritoriesCell(group.Territories)
		if group.OffersWithoutTerritory > 0 {
			territories += fmt.Sprintf(" + %d unknown", group.OffersWithoutTerritory)
		}
		rows = append(rows, []string{
			group.Status,
			SanitizeTerminalText(string(group.OfferMode)),
			SanitizeTerminalText(string(group.Duration)),
			fmt.Sprintf("%d", group.NumberOfPeriods),
			SanitizeTerminalText(string(group.TargetSubscriptionPlanType)),
			SanitizeTerminalText(group.StartDate),
			SanitizeTerminalText(group.EndDate),
			territories,
		})
	}
	render([]string{"Status", "Mode", "Duration", "Periods", "Plan Type", "Start Date", "End Date", "Territories"}, rows)
	if summary.SaleTerritories != nil {
		without := "unknown"
		if summary.TerritoriesWithoutOffer != nil {
			without = introductoryOfferTerritoriesCell(*summary.TerritoriesWithoutOffer)
		}
		render([]string{"Sale Territories", "Without Offer"}, [][]string{{fmt.Sprintf("%d", *summary.SaleTerritories), without}})
	}
	return nil
}

// introductoryOfferTerritoriesCell shows the number of territories and names a few.
func introductoryOfferTerritoriesCell(territories []string) string {
	if len(territories) == 0 {
		return "0"
	}
	named, more := territories, ""
	if len(named) > 5 {
		named, more = named[:5], ", ..."
	}
	return fmt.Sprintf("%d (%s%s)", len(territories), SanitizeTerminalText(strings.Join(named, ", ")), more)
}
