package shared

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

var creativePlacementID = &lazyregexp.Regexp{Expr: `^[A-Za-z0-9_-]+$`}

func creativePlacementUsageError(d *Deps, message string, code DiagnosticCode, parameter string) error {
	return WithDiagnostic(d.UsageError(message), code, parameter)
}

func creativePlacementCreateCommand(d *Deps, parents []placementParent, prefix, label string) *ffcli.Command {
	return creativePlacementWriteCommand(d, parents, prefix, label, false)
}

func creativePlacementSwapCommand(d *Deps, parents []placementParent, prefix, label string) *ffcli.Command {
	return creativePlacementWriteCommand(d, parents, prefix, label, true)
}

func creativePlacementWriteCommand(d *Deps, parentOptions []placementParent, prefix, label string, swap bool) *ffcli.Command {
	operation := "create"
	if swap {
		operation = "swap"
	}
	fs := d.NewFlagSet("placements "+operation, flag.ExitOnError)
	parents := bindPlacementParents(fs, parentOptions)
	image := BindResourceIDFlag(fs, "image-id", "appAssetLibraryImages", "Uploaded asset library image ID or API self-link")
	video := BindResourceIDFlag(fs, "video-id", "appAssetLibraryVideos", "Uploaded asset library video ID or API self-link")
	kind := fs.String("placement-type", "", "Placement type: "+parents.placementTypesUsage())
	var group, previous, ifExists *string
	var confirm *bool
	if swap {
		previous = BindResourceIDFlag(fs, "placement-id", "appAssetLibraryPlacements", "Existing placement ID or API self-link to replace")
		confirm = fs.Bool("confirm", false, "Confirm replacement of the existing placement")
	} else {
		group = fs.String("placement-group", "", "Device placement group for screenshots/previews; creative assets use DEFAULT_PROFILE")
		ifExists = BindIfExistsFlag(fs, IfExistsSkip)
	}
	output := d.BindOutputFlags(fs)
	usage := "asc " + prefix + " placements " + operation + " " + parents.usage() + " (--image-id ID | --video-id ID) --placement-type TYPE"
	shortHelp := "Assign an existing asset library image or video."
	longHelp := "Assign library media to " + label + ". Supply exactly one image or video ID. Screenshots require images and previews require videos, with an explicit device placement group such as IPHONE_DUO_PROFILE. Header, search, and event creative assets use DEFAULT_PROFILE. Apple validates media compatibility and slot availability. This does not submit for review or promise publication; no existing placement is removed automatically."
	exampleSuffix := ""
	if swap {
		usage += " --placement-id ID --confirm"
		shortHelp = "Replace an existing placement using one asset library swap request."
		longHelp = "Replace an existing placement for " + label + " by linking placementToSwapOut in one POST request. This relationship is a live-verified extension absent from the published OpenAPI 4.5.1 create schema. Supply exactly one image or video ID and the replacement placement type. The replacement must have the same media type as the existing placement. Screenshots require images; previews require videos. The replacement keeps the existing placement's group: the command reads it from the existing placement and sends it with the request, because Apple requires the two groups to match. Apple validates the existing placement, context, media compatibility, and editability. Replacement requires --confirm. This does not submit for review or promise publication. There is no separate delete or fallback removal if the request fails."
		exampleSuffix = " --placement-id OLD_PLACEMENT_ID --confirm"
	} else {
		usage += " [--placement-group GROUP]"
		longHelp += "\n\n--if-exists controls what happens when Apple answers 409 because the placement group is full. fail (default) returns the error. skip reads the parent's placements back and exits 0 without changing anything only when this media is already placed with the same type and group; any other 409 keeps failing. Screenshots and previews can hold the same media more than once, so a repeat Apple accepts adds another placement."
	}
	example := parents.example()
	longHelp += "\n\nExamples:\n  asc " + prefix + " placements " + operation + " " + example + " --image-id IMAGE_ID --placement-type " + creativePlacementTypes(parentOptions[0].resource)[0] + exampleSuffix + "\n  asc " + prefix + " placements " + operation + " " + example + " --video-id VIDEO_ID --placement-type " + creativePlacementTypes(parentOptions[0].resource)[0] + exampleSuffix
	if len(parentOptions) > 1 {
		longHelp += "\n  asc " + prefix + " placements " + operation + " --event-localization-id EVENT_LOCALIZATION_ID --image-id IMAGE_ID --placement-type EVENT_CARD_ASSET" + exampleSuffix
		if !swap {
			longHelp += "\n  asc " + prefix + " placements create --version-localization-id LOCALIZATION_ID --image-id IMAGE_ID --placement-type APP_SCREENSHOT --placement-group IPHONE_DUO_PROFILE\n  asc " + prefix + " placements create --retention-message-version-id VERSION_ID --image-id IMAGE_ID --placement-type RETENTION_MESSAGE_ASSET"
		}
		longHelp += "\n\n" + parents.placementTypesHelp()
	}
	return &ffcli.Command{
		Name: operation, ShortHelp: shortHelp, ShortUsage: usage, FlagSet: fs, UsageFunc: d.DefaultUsageFunc, LongHelp: longHelp,
		Exec: func(ctx context.Context, args []string) error {
			if err := ValidateBoundOutputFlags(fs); err != nil {
				return d.UsageErr(fmt.Errorf("placements %s: %w", operation, err))
			}
			parent, localizationID, given := parents.chosen()
			if len(parentOptions) > 1 && given != 1 {
				code := DiagnosticRequiredInputMissing
				if given > 1 {
					code = DiagnosticConflictingInput
				}
				return creativePlacementUsageError(d, "placements "+operation+": supply exactly one of "+parents.choices(", "), code, "")
			}
			resource := parent.resource
			imageID, videoID := strings.TrimSpace(*image), strings.TrimSpace(*video)
			if !creativePlacementID.MatchString(localizationID) {
				code := DiagnosticInvalidInput
				if localizationID == "" {
					code = DiagnosticRequiredInputMissing
				}
				return creativePlacementUsageError(d, "placements "+operation+": --"+parent.flag+" requires a resource ID", code, "--"+parent.flag)
			}
			if imageID == "" && videoID == "" {
				return creativePlacementUsageError(d, "placements "+operation+": supply exactly one of --image-id or --video-id", DiagnosticRequiredInputMissing, "")
			}
			if imageID != "" && videoID != "" {
				return creativePlacementUsageError(d, "placements "+operation+": supply exactly one of --image-id or --video-id", DiagnosticConflictingInput, "")
			}
			mediaID, mediaType, mediaRelationship := imageID, "appAssetLibraryImages", "image"
			if videoID != "" {
				mediaID, mediaType, mediaRelationship = videoID, "appAssetLibraryVideos", "video"
			}
			if !creativePlacementID.MatchString(mediaID) {
				parameter := "--image-id"
				if videoID != "" {
					parameter = "--video-id"
				}
				return creativePlacementUsageError(d, "placements "+operation+": media ID must be a resource ID", DiagnosticInvalidInput, parameter)
			}
			rawPlacementType := strings.TrimSpace(*kind)
			placementType, err := validatedPlacementCSV(rawPlacementType, creativePlacementTypes(resource))
			placementTypeMessage := "placements " + operation + ": --placement-type must be one of " + strings.Join(creativePlacementTypes(resource), ", ")
			if rawPlacementType == "" {
				return creativePlacementUsageError(d, placementTypeMessage, DiagnosticRequiredInputMissing, "--placement-type")
			}
			if err != nil || placementType == "" || strings.Contains(placementType, ",") {
				return creativePlacementUsageError(d, placementTypeMessage, DiagnosticInvalidInput, "--placement-type")
			}
			native := placementType == "APP_SCREENSHOT" || placementType == "IMESSAGE_APP_SCREENSHOT" || placementType == "APP_PREVIEW"
			if placementType == "APP_PREVIEW" && videoID == "" {
				return creativePlacementUsageError(d, "placements "+operation+": APP_PREVIEW requires --video-id", DiagnosticRequiredInputMissing, "--video-id")
			}
			if (placementType == "APP_SCREENSHOT" || placementType == "IMESSAGE_APP_SCREENSHOT") && imageID == "" {
				return creativePlacementUsageError(d, "placements "+operation+": screenshots require --image-id", DiagnosticRequiredInputMissing, "--image-id")
			}
			if placementType == "RETENTION_MESSAGE_ASSET" && imageID == "" {
				return creativePlacementUsageError(d, "placements "+operation+": RETENTION_MESSAGE_ASSET requires --image-id", DiagnosticRequiredInputMissing, "--image-id")
			}
			previousID, placementGroup := "", ""
			if swap {
				previousID = strings.TrimSpace(*previous)
				if !creativePlacementID.MatchString(previousID) {
					code := DiagnosticInvalidInput
					if previousID == "" {
						code = DiagnosticRequiredInputMissing
					}
					return creativePlacementUsageError(d, "placements swap: --placement-id requires a resource ID", code, "--placement-id")
				}
				if err := d.RequireConfirm(*confirm); err != nil {
					return err
				}
			} else {
				placementGroup = strings.TrimSpace(*group)
			}
			ifExistsMode := IfExistsFail
			if !swap {
				if ifExistsMode, err = d.ParseIfExistsMode(*ifExists, IfExistsSkip); err != nil {
					return err
				}
			}
			if !swap && native {
				groupMessage := "placements " + operation + ": screenshots/previews require a device --placement-group (not DEFAULT_PROFILE); inspect accepted groups with: asc asset-library specs --placement-type " + placementType
				if placementGroup == "" {
					return creativePlacementUsageError(d, groupMessage, DiagnosticRequiredInputMissing, "--placement-group")
				}
				if !creativePlacementID.MatchString(placementGroup) || placementGroup == "DEFAULT_PROFILE" {
					return creativePlacementUsageError(d, groupMessage, DiagnosticInvalidInput, "--placement-group")
				}
			} else if !swap {
				if placementGroup != "" && placementGroup != "DEFAULT_PROFILE" {
					return creativePlacementUsageError(d, "placements "+operation+": creative assets require DEFAULT_PROFILE", DiagnosticInvalidInput, "--placement-group")
				}
				placementGroup = "DEFAULT_PROFILE"
			}
			relationship := func(resource, id string) map[string]any {
				return map[string]any{"data": map[string]string{"type": resource, "id": id}}
			}
			attributes := map[string]string{"placementType": placementType}
			relationships := map[string]any{mediaRelationship: relationship(mediaType, mediaID), creativePlacementRelationship(resource): relationship(resource, localizationID)}
			if swap {
				relationships["placementToSwapOut"] = relationship("appAssetLibraryPlacements", previousID)
			} else {
				attributes["placementGroup"] = placementGroup
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("placements "+operation+": %w", err)
			}
			if swap {
				// Apple rejects a swap whose placementGroup differs from the
				// placement being replaced, and requires it for screenshots.
				existing, err := readSwapPlacement(ctx, d.Timeout, client, previousID)
				if err != nil {
					return fmt.Errorf("placements swap: read placement %s: %w", previousID, err)
				}
				if (existing.MediaType == "IMAGE" && videoID != "") || (existing.MediaType == "VIDEO" && imageID != "") {
					hint := "Use --" + strings.ToLower(existing.MediaType) + "-id to match the existing placement, or select a different --placement-id."
					return WithJSONRecoveryHint(creativePlacementUsageError(d, "placements swap: "+hint, DiagnosticConflictingInput, "--"+mediaRelationship+"-id"), JSONHint(hint))
				}
				placementGroup = strings.TrimSpace(existing.PlacementGroup)
				if placementGroup != "" {
					attributes["placementGroup"] = placementGroup
				}
			}
			payload, err := json.Marshal(map[string]any{"data": map[string]any{"type": "appAssetLibraryPlacements", "attributes": attributes, "relationships": relationships}})
			if err != nil {
				return err
			}
			placementID, state, err := postLibraryPlacement(ctx, d.Timeout, client, payload)
			created := err == nil
			if err != nil && !swap {
				readBackFailed := false
				existing, _, resolveErr := ResolveIfExistsConflict(ifExistsMode, err, creativePlacementCreateExistsCodes, func() (existingLibraryPlacement, bool, error) {
					existing, found, lookupErr := findExistingLibraryPlacement(ctx, d.Timeout, client, resource, localizationID, mediaRelationship, mediaID, placementType, placementGroup)
					if lookupErr != nil && !asc.IsNotFound(lookupErr) {
						readBackFailed = true
					}
					return existing, found, lookupErr
				})
				if resolveErr != nil {
					if !readBackFailed {
						resolveErr = classifyCreativePlacementConflict("create", resource, resolveErr)
					}
					wrapped := WithIfExistsSkipHint(fmt.Errorf("placements create: %w", resolveErr), ifExistsMode, creativePlacementCreateExistsCodes,
						fmt.Sprintf("%s %s is already placed as %s in %s on %s", mediaRelationship, mediaID, placementType, placementGroup, localizationID), d.IfExistsSkipRerun("asc "+prefix+" placements create", fs))
					return combineCreativePlacementIfExistsHint(wrapped, resource, ifExistsMode)
				}
				placementID, state, err = existing.id, existing.state, nil
				fmt.Fprintf(d.IO.ErrOut, "placements create: %s %s is already placed as %s in %s on %s as %s; left unchanged (--if-exists %s)\n", mediaRelationship, mediaID, placementType, placementGroup, localizationID, placementID, ifExistsMode)
			}
			if err != nil {
				return fmt.Errorf("placements %s: %w", operation, classifyCreativePlacementConflict(operation, resource, err))
			}
			if swap {
				return d.PrintOutput(&asc.CreativePlacementSwapResult{ID: placementID, Swapped: true, PreviousPlacementID: previousID, LocalizationID: localizationID, ImageID: imageID, VideoID: videoID, PlacementType: placementType, PlacementGroup: placementGroup, State: state}, *output.Output, *output.Pretty)
			}
			if resource == "retentionMessageVersions" {
				return d.PrintOutput(&asc.RetentionMessagePlacementCreateResult{ID: placementID, Created: created, RetentionMessageVersionID: localizationID, ImageID: imageID, PlacementType: placementType, PlacementGroup: placementGroup, State: state}, *output.Output, *output.Pretty)
			}
			return d.PrintOutput(&asc.CreativePlacementCreateResult{ID: placementID, Created: created, LocalizationID: localizationID, ImageID: imageID, VideoID: videoID, PlacementType: placementType, PlacementGroup: placementGroup, State: state}, *output.Output, *output.Pretty)
		},
	}
}

// CreateLibraryPlacement assigns uploaded library media to one localization,
// with the request deadline from d.Timeout. mediaRelationship is "image" or
// "video".
func (d *Deps) CreateLibraryPlacement(ctx context.Context, client *asc.Client, resource, localizationID, mediaRelationship, mediaID, placementType, placementGroup string) (id, state string, err error) {
	return createLibraryPlacement(ctx, d.Timeout, client, resource, localizationID, mediaRelationship, mediaID, placementType, placementGroup)
}

func createLibraryPlacement(ctx context.Context, timeout func(context.Context) (context.Context, context.CancelFunc), client *asc.Client, resource, localizationID, mediaRelationship, mediaID, placementType, placementGroup string) (id, state string, err error) {
	mediaType := "appAssetLibraryImages"
	if mediaRelationship == "video" {
		mediaType = "appAssetLibraryVideos"
	}
	relationship := func(resource, id string) map[string]any {
		return map[string]any{"data": map[string]string{"type": resource, "id": id}}
	}
	payload, err := json.Marshal(map[string]any{"data": map[string]any{
		"type":          "appAssetLibraryPlacements",
		"attributes":    map[string]string{"placementType": placementType, "placementGroup": placementGroup},
		"relationships": map[string]any{mediaRelationship: relationship(mediaType, mediaID), creativePlacementRelationship(resource): relationship(resource, localizationID)},
	}})
	if err != nil {
		return "", "", err
	}
	return postLibraryPlacement(ctx, timeout, client, payload)
}

func postLibraryPlacement(ctx context.Context, timeout func(context.Context) (context.Context, context.CancelFunc), client *asc.Client, payload []byte) (id, state string, err error) {
	requestCtx, cancel := timeout(ctx)
	defer cancel()
	response, err := client.RawRequest(requestCtx, "POST", "/v1/appAssetLibraryPlacements", payload)
	if err != nil {
		return "", "", err
	}
	var envelope struct {
		Data struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Attributes struct {
				State string `json:"state"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response, &envelope); err != nil {
		return "", "", fmt.Errorf("invalid response: %w", err)
	}
	if envelope.Data.ID == "" || envelope.Data.Type != "appAssetLibraryPlacements" {
		return "", "", fmt.Errorf("invalid placement response")
	}
	return envelope.Data.ID, envelope.Data.Attributes.State, nil
}

type swapPlacementAttributes struct {
	MediaType      string `json:"mediaType"`
	PlacementGroup string `json:"placementGroup"`
}

func readSwapPlacement(ctx context.Context, timeout func(context.Context) (context.Context, context.CancelFunc), client *asc.Client, placementID string) (*swapPlacementAttributes, error) {
	requestCtx, cancel := timeout(ctx)
	defer cancel()
	response, err := client.RawRequest(requestCtx, "GET", "/v1/appAssetLibraryPlacements/"+url.PathEscape(placementID), nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Data struct {
			ID         string                  `json:"id"`
			Type       string                  `json:"type"`
			Attributes swapPlacementAttributes `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response, &envelope); err != nil {
		return nil, fmt.Errorf("invalid response: %w", err)
	}
	if envelope.Data.ID != placementID || envelope.Data.Type != "appAssetLibraryPlacements" {
		return nil, fmt.Errorf("invalid placement response")
	}
	return &envelope.Data.Attributes, nil
}

func creativePlacementDeleteCommand(d *Deps, prefix string) *ffcli.Command {
	fs := d.NewFlagSet("placements delete", flag.ExitOnError)
	id := BindResourceIDFlag(fs, "id", "appAssetLibraryPlacements", "Asset library placement ID or API self-link")
	ids := OnceCSVFlag(fs, "placement-ids", "", "Placement IDs to remove sequentially with DELETE, comma-separated")
	confirm := fs.Bool("confirm", false, "Confirm removal of these placements")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "delete", ShortHelp: "Remove an asset placement without deleting its library media.", ShortUsage: "asc " + prefix + " placements delete (--id ID | --placement-ids ID1,ID2) --confirm", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		LongHelp: "Remove one placement with --id, or remove --placement-ids sequentially using the public DELETE endpoint. Supply exactly one of these flags and --confirm. Apple does not expose the website batch deletion route through the public API. Multiple deletes are not atomic: processing stops on the first error and prints a partial receipt of deleted IDs and the failed ID before returning failure. Library media remains available for reuse. IDs are authoritative: this command does not validate a placement's localization or type. Inspect placements before retrying an uncertain failure; earlier successful deletes are not rolled back.\n\nExamples:\n  asc " + prefix + " placements delete --id PLACEMENT_ID --confirm\n  asc " + prefix + " placements delete --placement-ids FIRST_ID,SECOND_ID --confirm",
		Exec: func(ctx context.Context, args []string) error {
			if err := ValidateBoundOutputFlags(fs); err != nil {
				return d.UsageErr(fmt.Errorf("placements delete: %w", err))
			}
			placementID := strings.TrimSpace(*id)
			placementIDs, err := placementIDsCSV(*ids)
			if err != nil {
				return d.UsageErr(fmt.Errorf("placements delete: --placement-ids %w", err))
			}
			if (placementID == "") == (len(placementIDs) == 0) {
				return d.UsageError("placements delete: supply exactly one of --id or --placement-ids")
			}
			if placementID != "" && !creativePlacementID.MatchString(placementID) {
				return d.UsageError("placements delete: --id requires a resource ID")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("placements delete: %w", err)
			}
			if len(placementIDs) > 0 {
				result := &asc.CreativePlacementBulkDeleteResult{PlacementIDs: placementIDs, DeletedPlacementIDs: make([]string, 0, len(placementIDs))}
				for _, id := range placementIDs {
					requestCtx, cancel := d.Timeout(ctx)
					_, err := client.RawRequest(requestCtx, "DELETE", "/v1/appAssetLibraryPlacements/"+url.PathEscape(id), nil)
					cancel()
					if err != nil {
						err = classifyCreativePlacementConflict("delete", "", err)
						result.FailedPlacementID = id
						if outputErr := d.PrintOutput(result, *output.Output, *output.Pretty); outputErr != nil {
							return fmt.Errorf("placements delete: failed on %s: %w (partial receipt output: %w)", id, err, outputErr)
						}
						return fmt.Errorf("placements delete: failed on %s after removing %d placement(s): %w", id, len(result.DeletedPlacementIDs), err)
					}
					result.DeletedPlacementIDs = append(result.DeletedPlacementIDs, id)
				}
				result.Deleted = true
				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			if _, err := client.RawRequest(requestCtx, "DELETE", "/v1/appAssetLibraryPlacements/"+url.PathEscape(placementID), nil); err != nil {
				return fmt.Errorf("placements delete: %w", classifyCreativePlacementConflict("delete", "", err))
			}
			return d.PrintOutput(&asc.DeleteResult{ID: placementID, Deleted: true}, *output.Output, *output.Pretty)
		},
	}
}
