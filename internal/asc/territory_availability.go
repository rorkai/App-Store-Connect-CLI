package asc

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// TerritoryOfAvailability returns the territory ID of a territory availability,
// from its territory relationship or, without one, from its resource ID.
func TerritoryOfAvailability(item Resource[TerritoryAvailabilityAttributes]) (string, error) {
	if len(item.Relationships) > 0 {
		var relationships TerritoryAvailabilityRelationships
		if err := json.Unmarshal(item.Relationships, &relationships); err != nil {
			return "", fmt.Errorf("decode territory availability relationships for %q: %w", item.ID, err)
		}
		if territoryID := strings.ToUpper(strings.TrimSpace(relationships.Territory.Data.ID)); territoryID != "" {
			return territoryID, nil
		}
	}
	if _, territoryID := ParseTerritoryAvailabilityID(item.ID); territoryID != "" {
		return territoryID, nil
	}
	return "", fmt.Errorf("territory availability %q missing territory id", item.ID)
}

// ParseTerritoryAvailabilityID returns the app ID and the territory ID that a
// territory availability ID encodes. A part it does not hold is empty.
func ParseTerritoryAvailabilityID(availabilityID string) (appID, territoryID string) {
	encoded := strings.TrimSpace(availabilityID)
	for _, encoding := range []*base64.Encoding{base64.RawStdEncoding, base64.StdEncoding, base64.RawURLEncoding, base64.URLEncoding} {
		decoded, err := encoding.DecodeString(encoded)
		if err != nil {
			continue
		}
		var payload struct {
			App       any    `json:"s"`
			Territory string `json:"t"`
		}
		if err := json.Unmarshal(decoded, &payload); err != nil {
			return "", ""
		}
		// An app ID of another type must not hide the territory.
		app, _ := payload.App.(string)
		return strings.TrimSpace(app), strings.ToUpper(strings.TrimSpace(payload.Territory))
	}
	return "", ""
}

// FilterTerritoryAvailabilities returns resp, which must hold every page, with
// only the rows keep accepts, their included territories, and a matching total.
func FilterTerritoryAvailabilities(resp *TerritoryAvailabilitiesResponse, keep func(Resource[TerritoryAvailabilityAttributes]) (bool, error)) (*TerritoryAvailabilitiesResponse, error) {
	kept := map[string]bool{}
	filtered := *resp
	filtered.Data = make([]Resource[TerritoryAvailabilityAttributes], 0, len(resp.Data))
	for _, item := range resp.Data {
		ok, err := keep(item)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if territoryID, err := TerritoryOfAvailability(item); err == nil {
			kept[territoryID] = true
		}
		filtered.Data = append(filtered.Data, item)
	}
	if len(resp.Included) > 0 {
		var included []json.RawMessage
		if err := json.Unmarshal(resp.Included, &included); err != nil {
			return nil, fmt.Errorf("decode included territories: %w", err)
		}
		keptIncluded := make([]json.RawMessage, 0, len(kept))
		for _, raw := range included {
			var territory ResourceData
			if err := json.Unmarshal(raw, &territory); err != nil {
				return nil, fmt.Errorf("decode included territory: %w", err)
			}
			if territory.Type != ResourceTypeTerritories || kept[strings.ToUpper(territory.ID)] {
				keptIncluded = append(keptIncluded, raw)
			}
		}
		encoded, err := json.Marshal(keptIncluded)
		if err != nil {
			return nil, fmt.Errorf("encode included territories: %w", err)
		}
		filtered.Included = encoded
	}
	filtered.Links.Next = ""
	filtered.Meta = adjustFilteredPagingMetadata(resp.Meta, len(filtered.Data))
	return &filtered, nil
}
