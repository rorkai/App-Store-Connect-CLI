package assetlibrary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// Apple's documented 409 codes for Asset Library lifecycle requests: archiving
// an asset that is not APPROVED, and deleting an asset that is still placed.
const (
	invalidAssetStateCode  = "STATE_ERROR.INVALID_ASSET_STATE"
	assetHasPlacementsCode = "STATE_ERROR.ASSET_HAS_PLACEMENTS"
	archivedAssetState     = "ARCHIVED"
)

// resolveLifecycleConflict explains a failed archive, unarchive, rename or
// delete. On a 409 to archive or unarchive it reads the asset back and returns
// nil when the asset already has the archived state the request asked for.
// Every other 409 is classified and keeps Apple's error in the chain, so the
// exit code and Apple's text are unchanged.
func resolveLifecycleConflict(ctx context.Context, d *shared.Deps, client *asc.Client, action, resourceType, assetID string, requestErr error) error {
	apiErr, ok := errors.AsType[*asc.APIError](requestErr)
	if !ok || apiErr.StatusCode != http.StatusConflict {
		return fmt.Errorf("asset-library %s: %w", action, requestErr)
	}
	group, idFlag := "images", "--image-id"
	if resourceType == "appAssetLibraryVideos" {
		group, idFlag = "videos", "--video-id"
	}
	code := shared.DiagnosticResourceConflict
	if strings.HasPrefix(apiErr.Code, "STATE_ERROR") {
		code = shared.DiagnosticStateNotReady
	}
	var hint string
	var recovery shared.JSONHint
	switch action {
	case "archive", "unarchive":
		state, readErr := readAssetState(ctx, d, client, resourceType, assetID)
		if readErr == nil && (state == archivedAssetState) == (action == "archive") {
			return nil
		}
		if action == "archive" && slices.Contains(apiErr.AllCodes, invalidAssetStateCode) {
			code = shared.DiagnosticStateNotReady
			if readErr == nil {
				hint = fmt.Sprintf("Asset %s is %s, and App Store Connect archives only APPROVED assets; an asset is approved with the App Store submission it is placed on. To remove an unapproved asset instead, list its placements with `asc asset-library placements list %s %s`, delete each with `asc asset-library placements delete --id PLACEMENT_ID --confirm`, then run `asc asset-library %s delete --id %s --confirm`.", assetID, state, idFlag, assetID, group, assetID)
			} else {
				hint = fmt.Sprintf("App Store Connect archives only APPROVED assets. Check the asset's state with `asc asset-library %s view --id %s`.", group, assetID)
			}
			recovery = shared.JSONHint(fmt.Sprintf("App Store Connect archives only APPROVED assets. Check the state with asc asset-library %s view --id ID; to remove an unapproved asset, delete its placements and then the asset.", group))
		}
	case "delete":
		if slices.Contains(apiErr.AllCodes, assetHasPlacementsCode) {
			code = shared.DiagnosticResourceConflict
			hint = fmt.Sprintf("App Store Connect deletes an asset only after its placements are gone. List them with `asc asset-library placements list %s %s`, delete each with `asc asset-library placements delete --id PLACEMENT_ID --confirm`, then delete the asset again.", idFlag, assetID)
			recovery = shared.JSONHint(fmt.Sprintf("Delete the asset's placements first: list them with asc asset-library placements list %s ID and delete each with asc asset-library placements delete --id PLACEMENT_ID --confirm.", idFlag))
		}
	}
	err := fmt.Errorf("asset-library %s: %w", action, requestErr)
	if hint != "" {
		err = shared.WithRecoveryHints(err, hint, recovery)
	}
	return shared.WithDiagnostic(err, code, "--id")
}

func readAssetState(ctx context.Context, d *shared.Deps, client *asc.Client, resourceType, assetID string) (string, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	raw, err := client.RawRequest(requestCtx, http.MethodGet, "/v1/"+resourceType+"/"+url.PathEscape(assetID), nil)
	if err != nil {
		return "", err
	}
	var response struct {
		Data struct {
			Type, ID   string
			Attributes struct{ State string }
		}
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", err
	}
	state := strings.TrimSpace(response.Data.Attributes.State)
	if response.Data.Type != resourceType || response.Data.ID != assetID || state == "" {
		return "", errors.New("response does not identify the asset's state")
	}
	return state, nil
}

// creativeStateConflict marks a source file or placement that changed while a
// command was using it. Rerunning after the change settles is the next step.
func creativeStateConflict(err error) error {
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticResourceConflict, "")
}
