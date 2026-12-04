package pricing

import (
	"context"
	"fmt"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// Initial availability requires an entry for every territory, including those
// where the app must remain unavailable. allTerritories selects every catalog
// territory, so each one is set to available. Every selected territory gets a
// copy of selection under its own TerritoryID.
func initialTerritoryAvailabilities(ctx context.Context, client *asc.Client, selected []string, allTerritories bool, selection asc.TerritoryAvailabilityCreate) ([]asc.TerritoryAvailabilityCreate, error) {
	catalog, err := shared.FetchTerritoryCatalogIDs(ctx, client)
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(catalog))
	for _, id := range catalog {
		known[id] = true
	}
	result := make([]asc.TerritoryAvailabilityCreate, 0, len(known))
	for _, id := range selected {
		if !known[id] {
			return nil, fmt.Errorf("territory %q is missing from Apple's territory catalog", id)
		}
	}
	for _, id := range selected {
		if !known[id] {
			continue
		}
		selection.TerritoryID = id
		result = append(result, selection)
		delete(known, id)
	}
	for _, id := range catalog {
		if !known[id] {
			continue
		}
		entry := asc.TerritoryAvailabilityCreate{TerritoryID: id}
		if allTerritories {
			entry = selection
			entry.TerritoryID = id
		}
		result = append(result, entry)
		delete(known, id)
	}
	return result, nil
}
