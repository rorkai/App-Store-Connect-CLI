package asc

import (
	"encoding/json"
	"fmt"
	"strconv"
)

type WinBackOfferCreatePreview struct {
	DryRun               bool                            `json:"dryRun"`
	SubscriptionSelector string                          `json:"subscriptionSelector"`
	Attributes           WinBackOfferCreateAttributes    `json:"attributes"`
	Prices               []WinBackOfferPriceInlineCreate `json:"prices"`
}

func winBackOfferCreatePreviewRows(preview *WinBackOfferCreatePreview) ([]string, [][]string) {
	headers := []string{"Dry Run", "Subscription", "Offer ID", "Mode", "Start Date", "Territory", "Price Point"}
	rows := make([][]string, 0, len(preview.Prices))
	for _, price := range preview.Prices {
		rel := price.Relationships
		if rel == nil {
			continue
		}
		point := ""
		if rel.SubscriptionPricePoint != nil {
			point = rel.SubscriptionPricePoint.Data.ID
		}
		rows = append(rows, []string{strconv.FormatBool(preview.DryRun), preview.SubscriptionSelector, preview.Attributes.OfferID, string(preview.Attributes.OfferMode), preview.Attributes.StartDate, rel.Territory.Data.ID, point})
	}
	return headers, rows
}

func winBackOffersRows(resp *WinBackOffersResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name", "Offer ID", "Duration", "Mode", "Periods", "Paid Months", "Last Subscribed", "Wait Months", "Start Date", "End Date", "Priority", "Promotion Intent", "Target Plan Type"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		attrs := item.Attributes
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(attrs.ReferenceName),
			attrs.OfferID,
			string(attrs.Duration),
			string(attrs.OfferMode),
			formatInt(attrs.PeriodCount),
			formatInt(attrs.CustomerEligibilityPaidSubscriptionDurationInMonths),
			formatIntegerRange(attrs.CustomerEligibilityTimeSinceLastSubscribedInMonths),
			formatOptionalInt(attrs.CustomerEligibilityWaitBetweenOffersInMonths),
			attrs.StartDate,
			formatOptionalString(attrs.EndDate),
			string(attrs.Priority),
			formatPromotionIntent(attrs.PromotionIntent),
			string(attrs.TargetSubscriptionPlanType),
		})
	}
	return headers, rows
}

func winBackOfferPricesRows(resp *WinBackOfferPricesResponse) ([]string, [][]string, error) {
	headers := []string{"ID", "Territory", "Price Point"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		territoryID, pricePointID, err := offerPriceRelationshipIDs(item.Relationships)
		if err != nil {
			return nil, nil, err
		}
		rows = append(rows, []string{item.ID, territoryID, pricePointID})
	}
	return headers, rows, nil
}

func offerPriceRelationshipIDs(raw json.RawMessage) (string, string, error) {
	if len(raw) == 0 {
		return "", "", nil
	}
	var relationships WinBackOfferPriceRelationships
	if err := json.Unmarshal(raw, &relationships); err != nil {
		return "", "", fmt.Errorf("decode offer price relationships: %w", err)
	}
	pricePointID := ""
	if relationships.SubscriptionPricePoint != nil {
		pricePointID = relationships.SubscriptionPricePoint.Data.ID
	}
	return relationships.Territory.Data.ID, pricePointID, nil
}

func formatIntegerRange(rangeValue *IntegerRange) string {
	if rangeValue == nil {
		return ""
	}
	minimum := formatOptionalInt(rangeValue.Minimum)
	maximum := formatOptionalInt(rangeValue.Maximum)
	switch {
	case minimum != "" && maximum != "":
		return minimum + "-" + maximum
	case minimum != "":
		return minimum
	case maximum != "":
		return maximum
	default:
		return ""
	}
}

func formatOptionalInt(value *int) string {
	if value == nil {
		return ""
	}
	return strconv.Itoa(*value)
}

// formatCountFromOne prints a number that Apple starts at one, such as a
// rating or a version, and leaves the cell blank when Apple did not send it.
func formatCountFromOne(value int) string {
	if value == 0 {
		return ""
	}
	return strconv.Itoa(value)
}

func formatInt(value int) string {
	return strconv.Itoa(value)
}

func formatPromotionIntent(value *WinBackOfferPromotionIntent) string {
	if value == nil {
		return ""
	}
	return string(*value)
}
