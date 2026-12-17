package shared

import (
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/requiredflag"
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

// NormalizePlatform validates and normalizes a platform string.
func NormalizePlatform(value string) (asc.Platform, error) {
	normalized := asc.NormalizePlatformName(value)
	if normalized == "" {
		return "", requiredflag.New("--platform")
	}
	platform, ok := platformValues[normalized]
	if !ok {
		return "", fmt.Errorf("--platform must be one of: %s", strings.Join(platformList(), ", "))
	}
	return platform, nil
}

// PlatformList returns the allowed platform values.
func PlatformList() []string {
	return platformList()
}

// NormalizeBundleIDPlatform validates and normalizes a BundleIdPlatform value.
func NormalizeBundleIDPlatform(value string) (asc.BundleIDPlatform, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	if normalized == "" {
		return "", requiredflag.New("--platform")
	}
	platform, ok := bundleIDPlatformValues[normalized]
	if !ok {
		return "", fmt.Errorf("--platform must be one of: %s", strings.Join(BundleIDPlatformList(), ", "))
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
