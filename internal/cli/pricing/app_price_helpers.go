package pricing

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const appPriceDateLayout = shared.SchedulePriceDateLayout

type appPriceEntry = shared.SchedulePriceEntry

func newAppPriceEntry(territoryID, pricePointID, startDate, endDate string, manual bool) appPriceEntry {
	return shared.NewSchedulePriceEntry(territoryID, pricePointID, startDate, endDate, manual)
}

func dateOnlyUTC(value time.Time) time.Time {
	return shared.DateOnlyUTC(value)
}

// appPriceEntryActiveOn reports whether entry applies on date, a pricing date
// from shared.PricingDate.
func appPriceEntryActiveOn(entry appPriceEntry, date time.Time) bool {
	return shared.SchedulePriceEntryActiveOn(entry, date)
}

func appPriceEntryIsNewer(candidate, existing appPriceEntry) bool {
	return shared.SchedulePriceEntryIsNewer(candidate, existing)
}

func appPriceRelationshipID(relationships json.RawMessage, key string) string {
	if len(relationships) == 0 {
		return ""
	}

	var rels map[string]json.RawMessage
	if err := json.Unmarshal(relationships, &rels); err != nil {
		return ""
	}
	rawRelationship, ok := rels[key]
	if !ok {
		return ""
	}

	var relationship struct {
		Data asc.ResourceData `json:"data"`
	}
	if err := json.Unmarshal(rawRelationship, &relationship); err != nil {
		return ""
	}

	return strings.TrimSpace(relationship.Data.ID)
}
