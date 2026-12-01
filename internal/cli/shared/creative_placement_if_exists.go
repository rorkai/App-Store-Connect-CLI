package shared

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// creativePlacementCreateExistsCodes lists the Apple 409 codes a repeated
// placement create can return. Apple answers a full placement group with
// STATE_ERROR.ASSETS_PER_PLACEMENT_LIMIT_EXCEEDED whether the slot holds the
// same media or different media (verified live against app 6759231657 on
// 2026-12-02), so the read-back decides whether the requested media is there.
var creativePlacementCreateExistsCodes = []string{"STATE_ERROR.ASSETS_PER_PLACEMENT_LIMIT_EXCEEDED"}

type existingLibraryPlacement struct{ id, state string }

// findExistingLibraryPlacement reads the parent's placements and returns the
// one that places mediaID as placementType in placementGroup.
func findExistingLibraryPlacement(ctx context.Context, timeout func(context.Context) (context.Context, context.CancelFunc), client *asc.Client, resource, parentID, mediaRelationship, mediaID, placementType, placementGroup string) (existingLibraryPlacement, bool, error) {
	path := "/v1/" + resource + "/" + url.PathEscape(parentID) + "/placements"
	query := url.Values{"include": {mediaRelationship}}
	if resource == "retentionMessageVersions" {
		path = strings.TrimSuffix(path, "s")
	} else {
		query.Set("filter[placementType]", placementType)
		query.Set("filter[placementGroup]", placementGroup)
		query.Set("filter["+mediaRelationship+"]", mediaID)
		query.Set("limit", "200")
	}
	requestCtx, cancel := timeout(ctx)
	defer cancel()
	response, err := client.RawRequestWithQuery(requestCtx, "GET", path, query, nil)
	if err != nil {
		return existingLibraryPlacement{}, false, err
	}
	var envelope struct {
		Data   json.RawMessage   `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(response, &envelope); err != nil {
		return existingLibraryPlacement{}, false, fmt.Errorf("invalid placements response: %w", err)
	}
	if len(envelope.Errors) > 0 {
		return existingLibraryPlacement{}, false, nil
	}
	type placement struct {
		ID         string `json:"id"`
		Type       string `json:"type"`
		Attributes struct {
			PlacementType  string `json:"placementType"`
			PlacementGroup string `json:"placementGroup"`
			State          string `json:"state"`
		} `json:"attributes"`
		Relationships map[string]struct {
			Data *struct {
				ID string `json:"id"`
			} `json:"data"`
		} `json:"relationships"`
	}
	var placements []placement
	if trimmed := strings.TrimSpace(string(envelope.Data)); strings.HasPrefix(trimmed, "{") {
		var single placement
		if err := json.Unmarshal(envelope.Data, &single); err != nil {
			return existingLibraryPlacement{}, false, fmt.Errorf("invalid placements response: %w", err)
		}
		placements = append(placements, single)
	} else if trimmed != "" && trimmed != "null" {
		if err := json.Unmarshal(envelope.Data, &placements); err != nil {
			return existingLibraryPlacement{}, false, fmt.Errorf("invalid placements response: %w", err)
		}
	}
	for _, candidate := range placements {
		media := candidate.Relationships[mediaRelationship].Data
		if candidate.Type == "appAssetLibraryPlacements" && candidate.ID != "" &&
			candidate.Attributes.PlacementType == placementType && candidate.Attributes.PlacementGroup == placementGroup &&
			media != nil && media.ID == mediaID {
			return existingLibraryPlacement{id: candidate.ID, state: candidate.Attributes.State}, true, nil
		}
	}
	return existingLibraryPlacement{}, false, nil
}
