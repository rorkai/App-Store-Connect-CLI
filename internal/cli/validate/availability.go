package validate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

var fetchAvailableTerritoryDetailsFn = fetchAvailableTerritoryDetails

func fetchAvailableTerritoryDetails(ctx context.Context, client *asc.Client, appID string) (string, []string, int, error) {
	ctx = withReadinessRequestGate(ctx)
	availabilityID := ""
	availableTerritories := 0
	decodedAvailableTerritories := 0
	territoryIDs := make(map[string]struct{})

	availabilityResp, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.AppAvailabilityV2Response, error) {
		return client.GetAppAvailabilityV2(requestCtx, appID)
	})
	if err != nil {
		if shared.IsAppAvailabilityMissing(err) {
			return "", nil, 0, nil
		}
		return "", nil, 0, fmt.Errorf("failed to fetch app availability: %w", err)
	}

	availabilityID = strings.TrimSpace(availabilityResp.Data.ID)
	if availabilityID == "" {
		return "", nil, 0, nil
	}

	firstPage, err := doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.TerritoryAvailabilitiesResponse, error) {
		return client.GetTerritoryAvailabilities(requestCtx, availabilityID, asc.Limit[asc.TerritoryAvailabilitiesOption](200))
	})
	if err != nil {
		return availabilityID, nil, availableTerritories, fmt.Errorf("failed to fetch territory availabilities: %w", err)
	}
	err = asc.PaginateEach(ctx, firstPage, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return doReadinessRequest(ctx, func(requestCtx context.Context) (*asc.TerritoryAvailabilitiesResponse, error) {
			return client.GetTerritoryAvailabilities(requestCtx, availabilityID, asc.NextURL[asc.TerritoryAvailabilitiesOption](nextURL))
		})
	}, func(page asc.PaginatedResponse) error {
		territoryResp, ok := page.(*asc.TerritoryAvailabilitiesResponse)
		if !ok {
			return fmt.Errorf("unexpected territory availabilities response type: %T", page)
		}
		for _, territoryAvailability := range territoryResp.Data {
			if territoryAvailability.Attributes.Available {
				availableTerritories++
				territoryID, err := territoryAvailabilityTerritoryID(territoryAvailability.Relationships)
				if err != nil || strings.TrimSpace(territoryID) == "" {
					continue
				}
				decodedAvailableTerritories++
				territoryIDs[strings.TrimSpace(territoryID)] = struct{}{}
			}
		}
		return nil
	})
	if err != nil {
		return availabilityID, nil, availableTerritories, fmt.Errorf("failed to fetch territory availabilities: %w", err)
	}

	ids := make([]string, 0, len(territoryIDs))
	for territoryID := range territoryIDs {
		ids = append(ids, territoryID)
	}
	slices.Sort(ids)
	if availableTerritories > 0 && decodedAvailableTerritories != availableTerritories {
		return availabilityID, nil, availableTerritories, nil
	}

	return availabilityID, ids, availableTerritories, nil
}

func territoryAvailabilityTerritoryID(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}

	var relationships asc.TerritoryAvailabilityRelationships
	if err := json.Unmarshal(raw, &relationships); err != nil {
		return "", fmt.Errorf("decode territory availability relationships: %w", err)
	}
	return strings.TrimSpace(relationships.Territory.Data.ID), nil
}

func availabilityCheckSkipReason(err error) (string, bool) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Subscription availability coverage verification was skipped because the App Store Connect availability endpoints timed out", true
	case errors.Is(err, asc.ErrForbidden) || asc.IsUnauthorized(err):
		return "Subscription availability coverage verification was skipped because this App Store Connect account cannot read app availability territories", true
	case asc.IsRetryable(err):
		return "Subscription availability coverage verification was skipped because the App Store Connect availability endpoints were temporarily unavailable or rate limited", true
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		return "Subscription availability coverage verification was skipped because the App Store Connect availability endpoints could not be reached", true
	}

	return "", false
}

func pricingTerritoryCheckSkipReason(err error) (string, bool) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Subscription pricing matrix verification was skipped because the App Store pricing territories endpoint timed out", true
	case errors.Is(err, asc.ErrForbidden) || asc.IsUnauthorized(err):
		return "Subscription pricing matrix verification was skipped because this App Store Connect account cannot read pricing territories", true
	case asc.IsRetryable(err):
		return "Subscription pricing matrix verification was skipped because the App Store pricing territories endpoint was temporarily unavailable or rate limited", true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return "Subscription pricing matrix verification was skipped because the App Store pricing territories endpoint could not be reached", true
	}
	return "", false
}
