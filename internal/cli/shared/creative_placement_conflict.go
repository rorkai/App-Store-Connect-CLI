package shared

import (
	"errors"
	"net/http"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const (
	creativePlacementInvalidStateCode         = "STATE_ERROR.INVALID_STATE"
	creativePlacementLimitExceededCode        = "STATE_ERROR.ASSETS_PER_PLACEMENT_LIMIT_EXCEEDED"
	creativePlacementExperimentInProgressCode = "STATE_ERROR.EXPERIMENT_IN_PROGRESS"
	creativePlacementRelationshipInvalidCode  = "ENTITY_ERROR.RELATIONSHIP.INVALID"

	creativePlacementVersionLimitExceededHint    JSONHint = "This placement group has reached its asset limit. Inspect existing placements with asc asset-library placements list --version-localization-id LOCALIZATION_ID --placement-group GROUP --placement-type PLACEMENT_TYPE --include image,video --output json, then remove one with asc asset-library placements delete --id PLACEMENT_ID --confirm or replace one with asc asset-library placements swap --version-localization-id LOCALIZATION_ID --placement-id PLACEMENT_ID (--image-id IMAGE_ID | --video-id VIDEO_ID) --placement-type PLACEMENT_TYPE --confirm."
	creativePlacementCustomPageLimitExceededHint JSONHint = "This placement group has reached its asset limit. Inspect existing placements with asc asset-library placements list --custom-page-localization-id LOCALIZATION_ID --placement-group GROUP --placement-type PLACEMENT_TYPE --include image,video --output json, then remove one with asc asset-library placements delete --id PLACEMENT_ID --confirm or replace one with asc asset-library placements swap --custom-page-localization-id LOCALIZATION_ID --placement-id PLACEMENT_ID (--image-id IMAGE_ID | --video-id VIDEO_ID) --placement-type PLACEMENT_TYPE --confirm."
	creativePlacementEventLimitExceededHint      JSONHint = "This placement group has reached its asset limit. Inspect existing placements with asc asset-library placements list --event-localization-id EVENT_LOCALIZATION_ID --placement-group GROUP --placement-type PLACEMENT_TYPE --include image,video --output json, then remove one with asc asset-library placements delete --id PLACEMENT_ID --confirm or replace one with asc asset-library placements swap --event-localization-id EVENT_LOCALIZATION_ID --placement-id PLACEMENT_ID (--image-id IMAGE_ID | --video-id VIDEO_ID) --placement-type PLACEMENT_TYPE --confirm."
	creativePlacementTreatmentLimitExceededHint  JSONHint = "This placement group has reached its asset limit. Inspect existing placements with asc asset-library placements list --treatment-localization-id LOCALIZATION_ID --placement-group GROUP --placement-type PLACEMENT_TYPE --include image,video --output json, then remove one with asc asset-library placements delete --id PLACEMENT_ID --confirm or replace one with asc asset-library placements swap --treatment-localization-id LOCALIZATION_ID --placement-id PLACEMENT_ID (--image-id IMAGE_ID | --video-id VIDEO_ID) --placement-type PLACEMENT_TYPE --confirm."
	creativePlacementRetentionLimitExceededHint  JSONHint = "This placement group has reached its asset limit. Inspect existing placements with asc asset-library placements list --retention-message-version-id VERSION_ID --include image,video --output json, then remove one with asc asset-library placements delete --id PLACEMENT_ID --confirm before retrying."
	creativePlacementExperimentInProgressHint    JSONHint = "An active product page optimization experiment prevents changing placements. Wait for the experiment to finish or stop it before retrying."
	creativePlacementInvalidStateHint            JSONHint = "The target version or localization is not editable, or the library asset is still processing. Check the version state and inspect the asset with asc asset-library images view --id IMAGE_ID (or videos view --id VIDEO_ID) before retrying."
	creativePlacementSwapRelationshipHint        JSONHint = "Inspect the current placement with asc asset-library placements view --id PLACEMENT_ID. Check its localization, media type and placement group against the replacement before retrying."
	creativePlacementCreateRelationshipHint      JSONHint = "Verify the target localization, media ID, placement type, and placement group. Compare the asset's dimensions, and the group, with the ones asc asset-library specs --placement-type PLACEMENT_TYPE accepts, and check existing placements with asc asset-library placements list --image-id IMAGE_ID (or --video-id VIDEO_ID)."
)

func creativePlacementLimitHint(resource string) JSONHint {
	switch resource {
	case "appCustomProductPageLocalizations":
		return creativePlacementCustomPageLimitExceededHint
	case "appEventLocalizations":
		return creativePlacementEventLimitExceededHint
	case "appStoreVersionExperimentTreatmentLocalizations":
		return creativePlacementTreatmentLimitExceededHint
	case "retentionMessageVersions":
		return creativePlacementRetentionLimitExceededHint
	default:
		return creativePlacementVersionLimitExceededHint
	}
}

func classifyCreativePlacementConflict(action, resource string, err error) error {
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
		hint = creativePlacementLimitHint(resource)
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

func combineCreativePlacementIfExistsHint(err error, resource string, mode IfExistsMode) error {
	if mode != IfExistsFail || !IsIfExistsConflict(err, creativePlacementCreateExistsCodes) {
		return err
	}
	limitHint := creativePlacementLimitHint(resource)
	textHint := string(limitHint)
	if hinted, ok := errors.AsType[*HintedError](err); ok && hinted.Hint != "" {
		textHint = hinted.Hint + "\n" + string(limitHint)
	}
	jsonHint := limitHint
	if existing := CarriedJSONHint(err); existing != "" {
		jsonHint = existing + " " + limitHint
	}
	return WithRecoveryHints(err, textHint, jsonHint)
}

func hasCreativePlacementCode(apiErr *asc.APIError, target string) bool {
	if strings.EqualFold(strings.TrimSpace(apiErr.Code), target) {
		return true
	}
	for _, code := range apiErr.AllCodes {
		if strings.EqualFold(strings.TrimSpace(code), target) {
			return true
		}
	}
	return false
}

func hasCreativePlacementCodePrefix(apiErr *asc.APIError, prefix string) bool {
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(apiErr.Code)), prefix) {
		return true
	}
	for _, code := range apiErr.AllCodes {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(code)), prefix) {
			return true
		}
	}
	return false
}
