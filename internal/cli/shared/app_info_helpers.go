package shared

import (
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// SelectBestAppInfoID chooses the most editable app info for updates.
func SelectBestAppInfoID(appInfos *asc.AppInfosResponse) string {
	if appInfos == nil || len(appInfos.Data) == 0 {
		return ""
	}

	const target = "PREPARE_FOR_SUBMISSION"

	// Records that a later release replaced are only a last resort.
	current := make(map[string]bool)
	for _, candidate := range asc.CurrentAppInfoCandidates(asc.AppInfoCandidates(appInfos.Data)) {
		current[candidate.ID] = true
	}

	var firstNonLive, firstCurrent string
	for _, info := range appInfos.Data {
		if len(current) > 0 && !current[strings.TrimSpace(info.ID)] {
			continue
		}
		if firstCurrent == "" {
			firstCurrent = info.ID
		}
		state := strings.ToUpper(appInfoAttrString(info.Attributes, "state"))
		appStoreState := strings.ToUpper(appInfoAttrString(info.Attributes, "appStoreState"))

		if state == target || appStoreState == target {
			return info.ID
		}
		if firstNonLive == "" && isNonLiveAppInfoState(state, appStoreState) {
			firstNonLive = info.ID
		}
	}
	if firstNonLive != "" {
		return firstNonLive
	}
	return firstCurrent
}

// isNonLiveAppInfoState reports whether either state indicates a non-live app info.
func isNonLiveAppInfoState(state, appStoreState string) bool {
	isLive := func(value string) bool {
		switch value {
		case "READY_FOR_DISTRIBUTION", "READY_FOR_SALE":
			return true
		default:
			return false
		}
	}

	if state != "" && !isLive(state) {
		return true
	}
	if appStoreState != "" && !isLive(appStoreState) {
		return true
	}
	return false
}

// appInfoAttrString fetches a string attribute from the App Info payload.
func appInfoAttrString(attrs asc.AppInfoAttributes, key string) string {
	if attrs == nil {
		return ""
	}
	value, ok := attrs[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}
