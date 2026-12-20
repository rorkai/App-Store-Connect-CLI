package shared

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const (
	creativePlacementInvalidStateCode         = "STATE_ERROR.INVALID_STATE"
	creativePlacementLimitExceededCode        = "STATE_ERROR.ASSETS_PER_PLACEMENT_LIMIT_EXCEEDED"
	creativePlacementExperimentInProgressCode = "STATE_ERROR.EXPERIMENT_IN_PROGRESS"
	creativePlacementRelationshipInvalidCode  = "ENTITY_ERROR.RELATIONSHIP.INVALID"

	creativePlacementLimitExceededHint        JSONHint = "This placement group has reached its asset limit. Inspect existing placements with asc asset-library placements list, then remove one with asc asset-library placements delete --id PLACEMENT_ID --confirm or replace one with asc asset-library placements swap --placement-id PLACEMENT_ID --confirm."
	creativePlacementExperimentInProgressHint JSONHint = "An active product page optimization experiment prevents changing placements. Wait for the experiment to finish or stop it before retrying."
	creativePlacementInvalidStateHint         JSONHint = "The target version or localization is not editable, or the library asset is still processing. Check the version state and inspect the asset with asc asset-library images view --id IMAGE_ID (or videos view --id VIDEO_ID) before retrying."
	creativePlacementSwapRelationshipHint     JSONHint = "Inspect the current placement with asc asset-library placements view --id PLACEMENT_ID. Check its localization, media type and placement group against the replacement before retrying."
	creativePlacementCreateRelationshipHint   JSONHint = "Verify the target localization, media ID, placement type, and placement group. Inspect accepted groups with asc asset-library specs --placement-type PLACEMENT_TYPE and existing placements with asc asset-library placements list."
)

func classifyCreativePlacementConflict(action string, err error) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.HTTPStatusCode() != http.StatusConflict {
		return err
	}
	code := DiagnosticResourceConflict
	if hasCreativePlacementCodePrefix(apiErr, "STATE_ERROR") {
		code = DiagnosticStateNotReady
	}
	var hint JSONHint
	switch {
	case hasCreativePlacementCode(apiErr, creativePlacementLimitExceededCode):
		code = DiagnosticResourceConflict
		hint = creativePlacementLimitExceededHint
	case hasCreativePlacementCode(apiErr, creativePlacementExperimentInProgressCode):
		code = DiagnosticStateNotReady
		hint = creativePlacementExperimentInProgressHint
	case hasCreativePlacementCode(apiErr, creativePlacementInvalidStateCode):
		code = DiagnosticStateNotReady
		hint = creativePlacementInvalidStateHint
	case hasCreativePlacementCode(apiErr, creativePlacementRelationshipInvalidCode):
		code = DiagnosticResourceConflict
		switch action {
		case "swap":
			hint = creativePlacementSwapRelationshipHint
		case "create":
			hint = creativePlacementCreateRelationshipHint
		}
	}
	if hint != "" {
		err = WithRecoveryHints(err, string(hint), hint)
	}
	return WithDiagnostic(err, code, "")
}

func hasCreativePlacementCode(apiErr *asc.APIError, target string) bool {
	return apiErr.Code == target || slices.Contains(apiErr.AllCodes, target)
}

func hasCreativePlacementCodePrefix(apiErr *asc.APIError, prefix string) bool {
	if strings.HasPrefix(apiErr.Code, prefix) {
		return true
	}
	for _, code := range apiErr.AllCodes {
		if strings.HasPrefix(code, prefix) {
			return true
		}
	}
	return false
}
