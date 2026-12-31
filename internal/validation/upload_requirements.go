package validation

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// Check IDs for the announced App Store Connect upload requirement.
const (
	CheckUploadRequirementMinOS           = "build.upload_requirement.min_os"
	CheckUploadRequirementMinOSUnverified = "build.upload_requirement.min_os_unverified"
	CheckUploadRequirementSDK             = "build.upload_requirement.sdk"
	CheckUploadRequirementSDKUnverified   = "build.upload_requirement.sdk_unverified"
)

type uploadRequirement struct {
	// effective is the first instant of effectiveLabel's month, because Apple
	// published the month without a day.
	effective      time.Time
	effectiveLabel string
	sdkMajor       int
	iosTargetMajor int
	// platformSDKs lists the App Store version platforms Apple names. macOS is
	// absent because Apple lists no macOS requirement.
	platformSDKs map[string]string
	watchSDK     string
}

// upcomingUploadRequirement is the requirement published at
// https://developer.apple.com/app-store/submitting/.
var upcomingUploadRequirement = uploadRequirement{
	effective:      time.Date(2027, time.April, 1, 0, 0, 0, 0, time.UTC),
	effectiveLabel: "April 2027",
	sdkMajor:       27,
	iosTargetMajor: 15,
	platformSDKs: map[string]string{
		"IOS":       "iOS and iPadOS",
		"TV_OS":     "tvOS",
		"VISION_OS": "visionOS",
	},
	watchSDK: "watchOS",
}

// currentDeploymentTarget is the deployment target rule in force until
// upcomingUploadRequirement, published at
// https://developer.apple.com/news/upcoming-requirements/.
var currentDeploymentTarget = uploadRequirement{
	effective:      time.Date(2026, time.September, 9, 0, 0, 0, 0, time.UTC),
	effectiveLabel: "September 9, 2026",
	iosTargetMajor: 13,
}

// currentSDK is the SDK rule in force until upcomingUploadRequirement,
// published at https://developer.apple.com/news/upcoming-requirements/.
var currentSDK = uploadRequirement{
	effective:      time.Date(2026, time.April, 28, 0, 0, 0, 0, time.UTC),
	effectiveLabel: "April 28, 2026",
	sdkMajor:       26,
}

func (requirement uploadRequirement) timing(now time.Time) string {
	if now.Before(requirement.effective) {
		return "Starting " + requirement.effectiveLabel
	}
	return "Since " + requirement.effectiveLabel
}

// severity keeps a build that meets today's rules from failing --strict before
// the requirement takes effect.
func (requirement uploadRequirement) severity(now time.Time) Severity {
	if now.Before(requirement.effective) {
		return SeverityInfo
	}
	return SeverityWarning
}

// UploadRequirementApplies reports whether the upload requirement names the
// App Store version platform.
func UploadRequirementApplies(platform string) bool {
	_, ok := upcomingUploadRequirement.platformSDKs[normalizePlatform(platform)]
	return ok
}

func normalizePlatform(platform string) string {
	return strings.ToUpper(strings.TrimSpace(platform))
}

// uploadRequirementChecks compares the attached build with the requirement.
//
// Build.minOsVersion proves the deployment target. The public API has no SDK
// version: BuildBundle.sdkBuild is a build identifier such as 23A339, and Apple
// publishes no mapping from it to an SDK version. sdkName is the binary's
// DTSDKName when the caller inspected one. Without it the SDK stays unverified,
// which is informational so a requirement that cannot be proven never blocks
// --strict.
func uploadRequirementChecks(platform string, build *Build, sdkName string, now time.Time) []CheckResult {
	requirement := upcomingUploadRequirement
	normalizedPlatform := normalizePlatform(platform)
	platformSDK, applies := requirement.platformSDKs[normalizedPlatform]
	if build == nil || !applies {
		return nil
	}

	var checks []CheckResult
	if normalizedPlatform == "IOS" {
		checks = append(checks, deploymentTargetChecks(requirement, build, now)...)
	}
	return append(checks, sdkChecks(requirement, normalizedPlatform, platformSDK, build, sdkName, now)...)
}

func deploymentTargetChecks(requirement uploadRequirement, build *Build, now time.Time) []CheckResult {
	target := strings.TrimSpace(build.MinOSVersion)
	major, ok := leadingVersionMajor(target)
	if ok && major < currentDeploymentTarget.iosTargetMajor && !now.Before(currentDeploymentTarget.effective) && now.Before(requirement.effective) {
		requirement = currentDeploymentTarget
	}
	rule := fmt.Sprintf("%s, iOS and iPadOS apps uploaded to App Store Connect must target iOS %d or later", requirement.timing(now), requirement.iosTargetMajor)
	check := CheckResult{Field: "minOsVersion", ResourceType: "build", ResourceID: strings.TrimSpace(build.ID)}

	switch {
	case !ok:
		check.ID = CheckUploadRequirementMinOSUnverified
		check.Severity = SeverityInfo
		check.Message = rule + "; App Store Connect did not report a readable deployment target for this build"
		check.Remediation = "Confirm the build's deployment target in Xcode"
	case major < requirement.iosTargetMajor:
		check.ID = CheckUploadRequirementMinOS
		check.Severity = requirement.severity(now)
		check.Message = fmt.Sprintf("%s; this build targets iOS %s", rule, target)
		check.Remediation = fmt.Sprintf("Raise the deployment target to iOS %d or later before your next upload", requirement.iosTargetMajor)
	default:
		return nil
	}
	return []CheckResult{check}
}

func sdkChecks(requirement uploadRequirement, platform, platformSDK string, build *Build, sdkName string, now time.Time) []CheckResult {
	buildID := strings.TrimSpace(build.ID)
	timing := requirement.timing(now)
	required := func(sdk string) string {
		return fmt.Sprintf("the %s %d SDK", sdk, requirement.sdkMajor)
	}

	var checks []CheckResult
	var unproven []string
	sdkName = strings.TrimSpace(sdkName)
	major, proven := sdkNameMajor(sdkName)
	switch {
	case !proven:
		unproven = append(unproven, required(platformSDK))
	case major < requirement.sdkMajor:
		checks = append(checks, CheckResult{
			ID:           CheckUploadRequirementSDK,
			Severity:     requirement.severity(now),
			ResourceType: "build",
			ResourceID:   buildID,
			Message:      fmt.Sprintf("%s, uploads to App Store Connect must be built with %s or later; this binary was built with %s", timing, required(platformSDK), sdkName),
			Remediation:  fmt.Sprintf("Build with Xcode %d or later before your next upload", requirement.sdkMajor),
		})
	}

	var evidence []string
	for _, bundle := range build.Bundles {
		if strings.EqualFold(strings.TrimSpace(bundle.Type), "WATCH_APP") && !slices.Contains(unproven, required(requirement.watchSDK)) {
			unproven = append(unproven, required(requirement.watchSDK))
		}
		if sdkBuild := strings.TrimSpace(bundle.SDKBuild); sdkBuild != "" {
			evidence = append(evidence, strings.TrimSpace(bundle.Type+" "+sdkBuild))
		}
	}

	unreadReason := strings.TrimSpace(build.BundlesUnreadReason)
	if platform != "IOS" {
		unreadReason = ""
	}
	if len(unproven) == 0 && unreadReason == "" {
		return checks
	}

	if unreadReason != "" && !slices.Contains(unproven, required(requirement.watchSDK)) {
		unproven = append(unproven, required(requirement.watchSDK)+" for any watchOS app")
	}
	message := fmt.Sprintf("%s, uploads to App Store Connect must be built with %s or later; the App Store Connect API reports no SDK version for this build", timing, strings.Join(unproven, " and "))
	if len(evidence) > 0 {
		message += fmt.Sprintf(" (sdkBuild %s is a build identifier, not an SDK version)", strings.Join(evidence, ", "))
	}
	if unreadReason != "" {
		message += ". " + unreadReason
	}

	remediation := "Confirm the SDK in Xcode or in the archive's DTSDKName"
	if platform == "IOS" && sdkName == "" {
		remediation += ", or rerun with --ipa PATH to read it from the binary"
	}
	return append(checks, CheckResult{
		ID:           CheckUploadRequirementSDKUnverified,
		Severity:     SeverityInfo,
		ResourceType: "build",
		ResourceID:   buildID,
		Message:      message,
		Remediation:  remediation,
	})
}

var sdkNamePattern = &lazyregexp.Regexp{Expr: `^[A-Za-z]+([0-9]+)(?:\.([0-9]+))?`}

// sdkNameMajor reads the SDK major version from a DTSDKName such as
// iphoneos26.4.
func sdkNameMajor(sdkName string) (int, bool) {
	major, _, ok := sdkNameVersion(sdkName)
	return major, ok
}

// sdkNameVersion reads the SDK version from a DTSDKName. A name without a
// minor version has minor 0.
func sdkNameVersion(sdkName string) (major, minor int, ok bool) {
	match := sdkNamePattern.FindStringSubmatch(sdkName)
	if match == nil {
		return 0, 0, false
	}
	major, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, 0, false
	}
	if match[2] != "" {
		if minor, err = strconv.Atoi(match[2]); err != nil {
			return 0, 0, false
		}
	}
	return major, minor, true
}

func leadingVersionMajor(version string) (int, bool) {
	head, _, _ := strings.Cut(version, ".")
	major, err := strconv.Atoi(head)
	return major, err == nil
}
