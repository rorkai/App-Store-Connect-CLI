package iap

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const droppedIAPPriceNames = 5

// droppedIAPPrices reads the current price schedule and says which
// scheduled and manual prices replacing it with prices leaves out. It
// returns "" when there are none or when that cannot be read.
func droppedIAPPrices(ctx context.Context, d *shared.Deps, client *asc.Client, iapID, baseTerritory string, prices []asc.InAppPurchasePriceSchedulePrice) string {
	today := shared.PricingDate(d.Now()).Format("2006-01-02")
	// A price is kept when the new schedule sets that territory for that date.
	key := func(territory, startDate string) string {
		if startDate <= today {
			return territory
		}
		return territory + " from " + startDate
	}
	kept := make(map[string]bool, len(prices))
	for _, price := range prices {
		territory := baseTerritory
		if decoded, ok := shared.DecodePriceID(price.PricePointID); ok && decoded.TerritoryID != "" {
			territory = decoded.TerritoryID
		} else if len(prices) > 1 {
			return "" // Its territory is unknown. Only a single price must be the base one.
		}
		kept[key(territory, price.StartDate)] = true
	}

	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	current, err := client.GetInAppPurchasePriceSchedule(requestCtx, iapID,
		asc.WithIAPPriceScheduleInclude([]string{"manualPrices"}),
		asc.WithIAPPriceSchedulePriceFields([]string{"startDate", "endDate", "territory"}),
		asc.WithIAPPriceScheduleManualPricesLimit(50))
	if err != nil {
		return ""
	}
	var included []asc.Resource[asc.InAppPurchasePriceAttributes]
	if json.Unmarshal(current.Included, &included) != nil {
		return ""
	}

	compared := 0
	var scheduled, manual []string
	for _, item := range included {
		if item.Type != asc.ResourceTypeInAppPurchasePrices {
			continue
		}
		compared++
		entry, _, _ := resolvedIAPPriceCandidateFromResource(item, nil, nil)
		name := key(entry.TerritoryID, entry.StartDate)
		ended := entry.EndDate != "" && entry.EndDate <= today
		switch {
		case entry.TerritoryID == "" || ended || kept[name]:
		case entry.StartDate > today:
			scheduled = append(scheduled, name)
		case entry.TerritoryID != baseTerritory:
			manual = append(manual, name)
		}
	}

	var parts []string
	for _, group := range []struct {
		kind  string
		names []string
	}{{"scheduled", scheduled}, {"manual", manual}} {
		if len(group.names) == 0 {
			continue
		}
		slices.Sort(group.names)
		count, list := len(group.names), group.names
		if count > droppedIAPPriceNames {
			list = append(slices.Clone(list[:droppedIAPPriceNames]), "...")
		}
		noun := "prices"
		if count == 1 {
			noun = "price"
		}
		parts = append(parts, fmt.Sprintf("%d %s %s (%s)", count, group.kind, noun, strings.Join(list, ", ")))
	}
	var relationships struct {
		ManualPrices struct {
			Meta json.RawMessage `json:"meta"`
		} `json:"manualPrices"`
	}
	total := 0
	if json.Unmarshal(current.Data.Relationships, &relationships) == nil {
		total = asc.ParsePagingTotal(relationships.ManualPrices.Meta)
	}
	dropped := strings.Join(parts, " and ")
	switch {
	case dropped == "" && total > compared && len(prices) < total:
		return fmt.Sprintf("may leave out some of the %d manual prices (only %d compared)", total, compared)
	case dropped == "":
		return ""
	case total > compared:
		return "leaves out at least " + dropped
	}
	return "leaves out " + dropped
}
