package shared

import (
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

var appStoreVersionPlatforms = map[string]struct{}{
	"IOS":       {},
	"MAC_OS":    {},
	"TV_OS":     {},
	"VISION_OS": {},
}

var appStoreVersionStates = map[string]struct{}{
	"ACCEPTED":                      {},
	"DEVELOPER_REMOVED_FROM_SALE":   {},
	"DEVELOPER_REJECTED":            {},
	"IN_REVIEW":                     {},
	"INVALID_BINARY":                {},
	"METADATA_REJECTED":             {},
	"PENDING_APPLE_RELEASE":         {},
	"PENDING_CONTRACT":              {},
	"PENDING_DEVELOPER_RELEASE":     {},
	"PREPARE_FOR_SUBMISSION":        {},
	"PREORDER_READY_FOR_SALE":       {},
	"PROCESSING_FOR_DISTRIBUTION":   {},
	"PROCESSING_FOR_APP_STORE":      {},
	"READY_FOR_DISTRIBUTION":        {},
	"READY_FOR_REVIEW":              {},
	"READY_FOR_SALE":                {},
	"REJECTED":                      {},
	"REMOVED_FROM_SALE":             {},
	"WAITING_FOR_EXPORT_COMPLIANCE": {},
	"WAITING_FOR_REVIEW":            {},
	"REPLACED_WITH_NEW_VERSION":     {},
	"NOT_APPLICABLE":                {},
}

// NormalizeAppStoreVersionPlatform validates a single platform value.
func NormalizeAppStoreVersionPlatform(value string) (string, error) {
	normalized := asc.NormalizePlatformName(value)
	if normalized == "" {
		return "", fmt.Errorf("--platform is required")
	}
	if _, ok := appStoreVersionPlatforms[normalized]; !ok {
		return "", fmt.Errorf("--platform must be one of: %s", strings.Join(AppStoreVersionPlatformList(), ", "))
	}
	return normalized, nil
}

// ValidateBetaFeedbackPlatformFilters checks the --app-platform and
// --device-platform filters of TestFlight crash and feedback lists. App Store
// Connect accepts one platform per filter.
func ValidateBetaFeedbackPlatformFilters(appPlatform, devicePlatform string) error {
	for _, filter := range []struct{ flag, value string }{
		{"--app-platform", appPlatform},
		{"--device-platform", devicePlatform},
	} {
		values := SplitCSV(filter.value)
		if len(values) > 1 {
			return fmt.Errorf("%s accepts one platform; run a separate request for each platform", filter.flag)
		}
		for _, value := range values {
			if _, ok := appStoreVersionPlatforms[asc.NormalizePlatformName(value)]; !ok {
				return fmt.Errorf("%s must be one of: %s", filter.flag, strings.Join(AppStoreVersionPlatformList(), ", "))
			}
		}
	}
	return nil
}

// NormalizeAppStoreVersionPlatforms validates multiple platform values.
func NormalizeAppStoreVersionPlatforms(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	platforms := make([]string, 0, len(values))
	for _, value := range values {
		platform := asc.NormalizePlatformName(value)
		if _, ok := appStoreVersionPlatforms[platform]; !ok {
			return nil, fmt.Errorf("--platform must be one of: %s", strings.Join(AppStoreVersionPlatformList(), ", "))
		}
		platforms = append(platforms, platform)
	}
	return platforms, nil
}

// NormalizeAppStoreVersionStates validates multiple state values.
func NormalizeAppStoreVersionStates(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	for _, value := range values {
		if _, ok := appStoreVersionStates[value]; !ok {
			return nil, fmt.Errorf("--state must be one of: %s", strings.Join(AppStoreVersionStateList(), ", "))
		}
	}
	return values, nil
}

// ValidateAppStoreVersionStateFilterCombination rejects state combinations that
// cannot be represented by one App Store Connect version-list request.
func ValidateAppStoreVersionStateFilterCombination(values []string) error {
	hasAppVersionOnly := false
	appStoreOnly := make([]string, 0)
	for _, value := range values {
		switch value {
		case "PROCESSING_FOR_DISTRIBUTION", "READY_FOR_DISTRIBUTION":
			hasAppVersionOnly = true
		case "DEVELOPER_REMOVED_FROM_SALE",
			"PENDING_CONTRACT",
			"PREORDER_READY_FOR_SALE",
			"PROCESSING_FOR_APP_STORE",
			"READY_FOR_SALE",
			"REMOVED_FROM_SALE",
			"NOT_APPLICABLE":
			appStoreOnly = append(appStoreOnly, value)
		}
	}
	if hasAppVersionOnly && len(appStoreOnly) > 0 {
		return fmt.Errorf("--state cannot mix appVersionState-only values with appStoreState-only values (%s); run separate commands for those states", strings.Join(appStoreOnly, ", "))
	}
	return nil
}

// AppStoreVersionPlatformList lists the platforms an App Store version accepts.
func AppStoreVersionPlatformList() []string {
	return []string{"IOS", "MAC_OS", "TV_OS", "VISION_OS"}
}

// AppStoreVersionStateList lists the App Store version states a list filter accepts.
func AppStoreVersionStateList() []string {
	return []string{
		"ACCEPTED",
		"DEVELOPER_REMOVED_FROM_SALE",
		"DEVELOPER_REJECTED",
		"IN_REVIEW",
		"INVALID_BINARY",
		"METADATA_REJECTED",
		"PENDING_APPLE_RELEASE",
		"PENDING_CONTRACT",
		"PENDING_DEVELOPER_RELEASE",
		"PREPARE_FOR_SUBMISSION",
		"PREORDER_READY_FOR_SALE",
		"PROCESSING_FOR_DISTRIBUTION",
		"PROCESSING_FOR_APP_STORE",
		"READY_FOR_DISTRIBUTION",
		"READY_FOR_REVIEW",
		"READY_FOR_SALE",
		"REJECTED",
		"REMOVED_FROM_SALE",
		"WAITING_FOR_EXPORT_COMPLIANCE",
		"WAITING_FOR_REVIEW",
		"REPLACED_WITH_NEW_VERSION",
		"NOT_APPLICABLE",
	}
}
