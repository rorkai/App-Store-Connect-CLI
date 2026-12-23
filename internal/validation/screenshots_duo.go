package validation

import (
	"fmt"
	"strings"
	"time"
)

// RequiredDuoScreenshotDisplayType is the iPhone Duo display type App Store
// Connect requires from duoScreenshotsEffective.
const RequiredDuoScreenshotDisplayType = "APP_IPHONE_DUO"

// duoScreenshotsEffective is the first instant of April 2027, because Apple
// published the month without a day: "Starting in April 2027, screenshots will
// be required for any app using the iOS 27.1 SDK or later."
// https://developer.apple.com/help/app-store-connect/reference/app-information/screenshot-specifications/
var duoScreenshotsEffective = time.Date(2027, time.April, 1, 0, 0, 0, 0, time.UTC)

// DuoScreenshotsRequired reports whether the iPhone Duo requirement is in
// force at now.
func DuoScreenshotsRequired(now time.Time) bool {
	return !now.Before(duoScreenshotsEffective)
}

// DuoScreenshotsApply reports whether a binary built with sdkName, its
// DTSDKName, falls under the iPhone Duo requirement. known is false when
// sdkName has no readable version.
func DuoScreenshotsApply(sdkName string) (applies, known bool) {
	major, minor, known := sdkNameVersion(strings.TrimSpace(sdkName))
	return major > 27 || (major == 27 && minor >= 1), known
}

// duoScreenshotChecks reports a missing iPhone Duo screenshot set. Like the
// required iPad set, it must exist in the primary localization. supportsIPhone
// is nil when no binary was inspected.
func duoScreenshotChecks(platform, primaryLocale string, versionLocs []VersionLocalization, sets []ScreenshotSet, supportsIPhone *bool, sdkName string, now time.Time) []CheckResult {
	if normalizePlatform(platform) != "IOS" || len(versionLocs) == 0 || len(sets) == 0 {
		return nil
	}
	if supportsIPhone != nil && !*supportsIPhone {
		return nil
	}
	applies, known := DuoScreenshotsApply(sdkName)
	if known && !applies {
		return nil
	}
	scope := requiredScreenshotScope(primaryLocale, versionLocs, sets, RequiredDuoScreenshotDisplayType)
	if scope.satisfied || scope.sets == 0 || (!known && !scope.hasIPhone) {
		return nil
	}

	timing := "Starting April 2027"
	if DuoScreenshotsRequired(now) {
		timing = "Since April 2027"
	}
	missing := fmt.Sprintf("no %s screenshot set was found", RequiredDuoScreenshotDisplayType)
	files := RequiredDuoScreenshotDisplayType + " screenshots"
	check := CheckResult{ResourceType: "appScreenshotSet"}
	if scope.primary != nil {
		check.Locale = scope.primary.Locale
		check.ResourceType = "appStoreVersionLocalization"
		check.ResourceID = scope.primary.ID
		missing = fmt.Sprintf("the primary locale has no %s screenshot set", RequiredDuoScreenshotDisplayType)
		files += " for the primary locale"
	}
	rule := timing + ", apps built with the iOS 27.1 SDK or later need iPhone Duo screenshots"
	if !known {
		check.ID = "screenshots.required.iphone_duo_unverified"
		check.Severity = SeverityInfo
		check.Message = fmt.Sprintf("%s; %s, and the SDK this build uses could not be determined", rule, missing)
		check.Remediation = "If the app is built with the iOS 27.1 SDK or later, upload " + files + "; rerun with --ipa PATH to read the SDK from the binary"
		return []CheckResult{check}
	}
	check.ID = "screenshots.required.iphone_duo"
	// Apple may enforce the rule later in April, so a missing set blocks only
	// with --strict, like the April 2027 upload requirement.
	check.Severity = SeverityInfo
	if DuoScreenshotsRequired(now) {
		check.Severity = SeverityWarning
	}
	check.Message = fmt.Sprintf("%s; this binary was built with %s, and %s", rule, strings.TrimSpace(sdkName), missing)
	check.Remediation = "Upload " + files
	return []CheckResult{check}
}
