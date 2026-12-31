package shared

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func creativePlacementTypes(resource string) []string {
	switch resource {
	case "appEventLocalizations":
		return []string{"EVENT_CARD_ASSET", "EVENT_DETAILS_PAGE_ASSET"}
	case "retentionMessageVersions":
		return []string{"RETENTION_MESSAGE_ASSET"}
	}
	kinds := []string{"PRODUCT_PAGE_HEADER_ASSET", "APP_STORE_SEARCH_RESULTS_ASSET", "APP_SCREENSHOT", "APP_PREVIEW"}
	if resource == "appStoreVersionLocalizations" {
		kinds = append(kinds, "IMESSAGE_APP_SCREENSHOT")
	}
	return kinds
}

func creativePlacementRelationship(resource string) string {
	switch resource {
	case "appStoreVersionLocalizations":
		return "appStoreVersionLocalization"
	case "appCustomProductPageLocalizations":
		return "appCustomProductPageLocalization"
	case "appStoreVersionExperimentTreatmentLocalizations":
		return "appStoreVersionExperimentTreatmentLocalization"
	case "appEventLocalizations":
		return "appEventLocalization"
	case "retentionMessageVersions":
		return "retentionMessageVersion"
	default:
		return ""
	}
}

func placementIDsCSV(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	values := strings.Split(raw, ",")
	seen := make(map[string]bool, len(values))
	for i, value := range values {
		value = strings.TrimSpace(value)
		if !creativePlacementID.MatchString(value) {
			return nil, fmt.Errorf("contains invalid resource ID %q", value)
		}
		if seen[value] {
			return nil, fmt.Errorf("contains duplicate resource ID %q", value)
		}
		seen[value] = true
		values[i] = value
	}
	return values, nil
}

func creativePlacementReorderCommand(d *Deps, parentOptions []placementParent, prefix, label string) *ffcli.Command {
	fs := d.NewFlagSet("placements reorder", flag.ExitOnError)
	parents := bindPlacementParents(fs, parentOptions)
	group := fs.String("placement-group", "", "Placement group whose assets will be ordered")
	ids := OnceCSVFlag(fs, "placement-ids", "", "Placement IDs in desired order, comma-separated")
	output := d.BindOutputFlags(fs)
	exampleGroup := "IPHONE_DUO_PROFILE"
	return &ffcli.Command{
		Name: "reorder", ShortHelp: "Order existing asset library placements within a localization and group.", ShortUsage: "asc " + prefix + " placements reorder " + parents.usage() + " --placement-group GROUP --placement-ids ID1,ID2", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		LongHelp: "Order existing placements for " + label + " using a placement ordering request. Supply unique placement IDs in the desired order and their placement group. Apple validates localization/group membership and whether the resource is editable. This command does not delete media, submit assets for review, or promise publication.\n\nExample:\n  asc " + prefix + " placements reorder " + parents.example() + " --placement-group " + exampleGroup + " --placement-ids FIRST_ID,SECOND_ID",
		Exec: func(ctx context.Context, args []string) error {
			if err := ValidateBoundOutputFlags(fs); err != nil {
				return d.UsageErr(fmt.Errorf("placements reorder: %w", err))
			}
			parent, locID, given := parents.chosen()
			if len(parentOptions) > 1 && given != 1 {
				return d.MissingUsageError("placements reorder: supply exactly one of " + parents.choices(", "))
			}
			placementGroup := strings.TrimSpace(*group)
			if !creativePlacementID.MatchString(locID) {
				return d.MissingUsageError("placements reorder: --" + parent.flag + " requires a resource ID")
			}
			if !creativePlacementID.MatchString(placementGroup) {
				return d.MissingUsageError("placements reorder: --placement-group is required and must be a group ID")
			}
			placementIDs, err := placementIDsCSV(*ids)
			if err != nil {
				return d.UsageErr(fmt.Errorf("placements reorder: --placement-ids %w", err))
			}
			if len(placementIDs) == 0 {
				return d.RequiredFlagError("--placement-ids", "placements reorder: --placement-ids is required")
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("placements reorder: %w", err)
			}
			requestID, err := d.OrderLibraryPlacements(ctx, client, parent.resource, locID, placementGroup, placementIDs)
			if err != nil {
				return fmt.Errorf("placements reorder: %w", classifyCreativePlacementConflict("reorder", parent.resource, err))
			}
			return d.PrintOutput(&asc.CreativePlacementReorderResult{ID: requestID, Reordered: true, LocalizationID: locID, PlacementGroup: placementGroup, PlacementIDs: placementIDs}, *output.Output, *output.Pretty)
		},
	}
}

// OrderLibraryPlacements submits one ordering request for a localization's
// placement group and returns the request ID, with the request deadline from
// d.Timeout.
func (d *Deps) OrderLibraryPlacements(ctx context.Context, client *asc.Client, resource, localizationID, placementGroup string, placementIDs []string) (string, error) {
	return orderLibraryPlacements(ctx, d.Timeout, client, resource, localizationID, placementGroup, placementIDs)
}

func orderLibraryPlacements(ctx context.Context, timeout func(context.Context) (context.Context, context.CancelFunc), client *asc.Client, resource, localizationID, placementGroup string, placementIDs []string) (string, error) {
	ordered := make([]map[string]string, len(placementIDs))
	for i, id := range placementIDs {
		ordered[i] = map[string]string{"type": "appAssetLibraryPlacements", "id": id}
	}
	payload, err := json.Marshal(map[string]any{"data": map[string]any{"type": "appAssetLibraryPlacementOrderingRequests", "attributes": map[string]string{"placementGroup": placementGroup}, "relationships": map[string]any{"orderedPlacements": map[string]any{"data": ordered}, creativePlacementRelationship(resource): map[string]any{"data": map[string]string{"type": resource, "id": localizationID}}}}})
	if err != nil {
		return "", err
	}
	requestCtx, cancel := timeout(ctx)
	defer cancel()
	response, err := client.RawRequest(requestCtx, "POST", "/v1/appAssetLibraryPlacementOrderingRequests", payload)
	if err != nil {
		return "", err
	}
	var envelope struct {
		Data struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response, &envelope); err != nil {
		return "", fmt.Errorf("invalid response: %w", err)
	}
	if envelope.Data.ID == "" || envelope.Data.Type != "appAssetLibraryPlacementOrderingRequests" {
		return "", fmt.Errorf("invalid ordering response")
	}
	return envelope.Data.ID, nil
}
