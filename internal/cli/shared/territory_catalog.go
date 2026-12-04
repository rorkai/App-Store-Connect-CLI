package shared

import (
	"context"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// FetchTerritoryCatalogIDs returns every territory ID in Apple's current
// territory catalog, uppercased, in catalog order.
func FetchTerritoryCatalogIDs(ctx context.Context, client *asc.Client) ([]string, error) {
	first, err := client.GetTerritories(ctx, asc.Limit[asc.TerritoriesOption](200))
	if err != nil {
		return nil, fmt.Errorf("fetch territories: %w", err)
	}
	pages, err := asc.PaginateAll(ctx, first, func(ctx context.Context, next string) (asc.PaginatedResponse, error) {
		return client.GetTerritories(ctx, asc.NextURL[asc.TerritoriesOption](next))
	})
	if err != nil {
		return nil, fmt.Errorf("fetch territories: %w", err)
	}
	catalog := pages.(*asc.TerritoriesResponse)
	if len(catalog.Data) == 0 {
		return nil, fmt.Errorf("territory catalog is empty; availability was not created")
	}
	ids := make([]string, 0, len(catalog.Data))
	for _, territory := range catalog.Data {
		id := strings.ToUpper(strings.TrimSpace(territory.ID))
		if id == "" {
			return nil, fmt.Errorf("territory catalog contains an empty ID")
		}
		ids = append(ids, id)
	}
	return ids, nil
}
