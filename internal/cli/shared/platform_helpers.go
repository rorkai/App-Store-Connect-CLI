package shared

import (
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

var platformValues = map[string]asc.Platform{
	"IOS":       asc.PlatformIOS,
	"MAC_OS":    asc.PlatformMacOS,
	"TV_OS":     asc.PlatformTVOS,
	"VISION_OS": asc.PlatformVisionOS,
}

var bundleIDPlatformValues = map[string]asc.BundleIDPlatform{
	"IOS":       asc.BundleIDPlatformIOS,
	"MAC_OS":    asc.BundleIDPlatformMacOS,
	"UNIVERSAL": asc.BundleIDPlatformUniversal,
}

// NormalizePlatform validates and normalizes the platform value of flagName.
func NormalizePlatform(flagName, value string) (asc.Platform, error) {
	normalized := asc.NormalizePlatformName(value)
	if normalized == "" {
		return "", fmt.Errorf("%s is required", flagName)
	}
	platform, ok := platformValues[normalized]
	if !ok {
		return "", &InvalidFlagValueError{Flag: flagName, Allowed: platformList()}
	}
	return platform, nil
}

// PlatformList returns the allowed platform values.
func PlatformList() []string {
	return platformList()
}

// NormalizeBundleIDPlatform validates and normalizes the BundleIdPlatform
// value of flagName.
func NormalizeBundleIDPlatform(flagName, value string) (asc.BundleIDPlatform, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	if normalized == "" {
		return "", fmt.Errorf("%s is required", flagName)
	}
	platform, ok := bundleIDPlatformValues[normalized]
	if !ok {
		return "", &InvalidFlagValueError{Flag: flagName, Allowed: BundleIDPlatformList()}
	}
	return platform, nil
}

// BundleIDPlatformList returns the allowed BundleIdPlatform values.
func BundleIDPlatformList() []string {
	return []string{"IOS", "MAC_OS", "UNIVERSAL"}
}

func platformList() []string {
	return []string{"IOS", "MAC_OS", "TV_OS", "VISION_OS"}
}
