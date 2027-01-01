package validation

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/distribution"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// Check IDs of the IPA report.
const (
	CheckIPABackgroundTasks       = "ipa.background_tasks.identifiers"
	CheckIPAIconName              = "ipa.icon.name"
	CheckIPASDK                   = "ipa.sdk"
	CheckIPASDKUnverified         = "ipa.sdk.unverified"
	CheckIPAVersionFormat         = "ipa.version.format"
	CheckIPABuildNumberFormat     = "ipa.build_number.format"
	CheckIPANestedVersion         = "ipa.nested.version_mismatch"
	CheckIPAOrientations          = "ipa.ipad.orientations"
	CheckIPAProfileType           = "ipa.profile.type"
	CheckIPAProfileExpired        = "ipa.profile.expired"
	CheckIPAProfileBundleID       = "ipa.profile.bundle_id_mismatch"
	CheckIPAProfileMissing        = "ipa.profile.missing"
	CheckIPAProfileUnverified     = "ipa.profile.unverified"
	CheckIPABundleID              = "ipa.app.bundle_id_mismatch"
	CheckIPAPlatformUnverified    = "ipa.platform.unverified"
	CheckIPABuildNumberUsed       = "ipa.build_number.used"
	CheckIPABuildNumberUnverified = "ipa.build_number.unverified"
	CheckIPAVersionNotHigher      = "ipa.version.not_higher"
	CheckIPAVersionApproved       = "ipa.version.approved"
)

// maxVersionCharacters is Technical Note TN2420's limit for both numbers.
const maxVersionCharacters = 18

// IPABundle is one bundle of an IPA with its decoded Info.plist.
type IPABundle struct {
	// Kind is app, extension, appClip, or watchApp.
	Kind         string
	Path         string
	Info         map[string]any
	SupportsIPad bool
	// DeviceFamilyUnreadable reports a UIDeviceFamily that is present but
	// malformed, so SupportsIPad proves nothing.
	DeviceFamilyUnreadable bool
	// Profile is nil when the bundle has no provisioning profile.
	Profile *IPAProfile
}

// IPAProfile is a bundle's provisioning profile. A field is empty when the
// profile does not readably state it.
type IPAProfile struct {
	// Type is app-store, ad-hoc, development, or enterprise.
	Type string
	// BundleID is the bundle ID the profile covers, which can end in an asterisk.
	BundleID string
	Expires  time.Time
}

// IPAInput collects what an IPA proves about itself.
type IPAInput struct {
	AppID       string
	BundleID    string
	Version     string
	BuildNumber string
	// Platform is the App Store platform, or empty when the IPA names none.
	Platform string
	// Bundles starts with the top-level app.
	Bundles []IPABundle
	// AppStoreChecks are the findings read from App Store Connect.
	AppStoreChecks []CheckResult
	Now            time.Time
}

// IPAReport is the output of validating an IPA before upload.
type IPAReport struct {
	BundleID    string        `json:"bundleId"`
	Version     string        `json:"version"`
	BuildNumber string        `json:"buildNumber"`
	Platform    string        `json:"platform,omitempty"`
	AppID       string        `json:"appId,omitempty"`
	Valid       bool          `json:"valid"`
	Summary     Summary       `json:"summary"`
	Checks      []CheckResult `json:"checks"`
	Strict      bool          `json:"strict,omitempty"`
}

// ValidateIPA reports what App Store Connect is known to reject in an IPA. An
// error needs proof in the archive or in App Store Connect; anything Apple's
// documentation leaves open is informational.
func ValidateIPA(input IPAInput, strict bool) IPAReport {
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	checks := make([]CheckResult, 0)
	if len(input.Bundles) > 0 {
		app := input.Bundles[0]
		checks = append(checks, ipaVersionChecks(input)...)
		checks = append(checks, ipaNestedVersionChecks(input)...)
		for _, bundle := range input.Bundles {
			checks = append(checks, ipaSDKChecks(bundle, now)...)
			checks = append(checks, ipaProfileChecks(bundle, now)...)
		}
		checks = append(checks, ipaBackgroundTaskChecks(app)...)
		if input.Platform == "IOS" {
			checks = append(checks, ipaDeploymentTargetChecks(app, now)...)
			checks = append(checks, ipaIconNameChecks(app)...)
			for _, bundle := range input.Bundles {
				checks = append(checks, ipaOrientationChecks(bundle)...)
			}
		}
	}
	checks = append(checks, input.AppStoreChecks...)
	summary := summarize(checks, strict)
	return IPAReport{
		BundleID:    ShortIPAValue(input.BundleID),
		Version:     ShortIPAValue(input.Version),
		BuildNumber: ShortIPAValue(input.BuildNumber),
		Platform:    input.Platform,
		AppID:       input.AppID,
		Valid:       summary.Blocking == 0,
		Summary:     summary,
		Checks:      checks,
		Strict:      strict,
	}
}

func (bundle IPABundle) check(id string, severity Severity, field, message, remediation string) CheckResult {
	return CheckResult{
		ID:           id,
		Severity:     severity,
		Field:        field,
		ResourceType: "bundle",
		ResourceID:   bundle.id(),
		Message:      message,
		Remediation:  remediation,
	}
}

// ShortIPAValue shortens a value read from an IPA for a report. The archive
// controls its length, and one value can appear in thousands of findings.
func ShortIPAValue(value string) string {
	const limit = 200
	if len(value) <= limit {
		return value
	}
	return strings.ToValidUTF8(value[:limit], "") + "..."
}

func (bundle IPABundle) id() string {
	if id := bundle.text("CFBundleIdentifier"); id != "" {
		return ShortIPAValue(id)
	}
	return ShortIPAValue(bundle.Path)
}

// text returns a scalar Info.plist value as text, or an empty string.
func (bundle IPABundle) text(key string) string {
	switch value := bundle.Info[key].(type) {
	case string:
		return strings.TrimSpace(value)
	case int64, uint64, float64:
		return fmt.Sprint(value)
	default:
		return ""
	}
}

// onIPad returns the value iPadOS reads for key: the ~ipad one when present.
func (bundle IPABundle) onIPad(key string) any {
	if value, ok := bundle.Info[key+"~ipad"]; ok {
		return value
	}
	return bundle.Info[key]
}

func isTrue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case int64:
		return typed != 0
	case uint64:
		return typed != 0
	case string:
		return strings.EqualFold(typed, "YES") || strings.EqualFold(typed, "true")
	default:
		return false
	}
}

var (
	threeIntegerVersionPattern = &lazyregexp.Regexp{Expr: `^[0-9]+(\.[0-9]+){0,2}$`}
	longIntegerVersionPattern  = &lazyregexp.Regexp{Expr: `^[0-9]+(\.[0-9]+){3,}$`}
)

// ValidateIPAVersionNumber rejects a CFBundleShortVersionString or
// CFBundleVersion outside the format and length in Technical Note TN2420.
func ValidateIPAVersionNumber(value string) error {
	if !threeIntegerVersionPattern.MatchString(value) {
		return fmt.Errorf("%q is not one to three period-separated integers, such as 1.2.3", ShortIPAValue(value))
	}
	if len(value) > maxVersionCharacters {
		return fmt.Errorf("%q is longer than %d characters, the most Apple documents", ShortIPAValue(value), maxVersionCharacters)
	}
	return nil
}

// ipaVersionChecks applies the format rules at
// https://developer.apple.com/documentation/bundleresources/information-property-list/cfbundleversion,
// .../cfbundleshortversionstring, and Technical Note TN2420.
func ipaVersionChecks(input IPAInput) []CheckResult {
	app := input.Bundles[0]
	var checks []CheckResult
	for _, number := range []struct{ id, key, value string }{
		{CheckIPAVersionFormat, "CFBundleShortVersionString", input.Version},
		{CheckIPABuildNumberFormat, "CFBundleVersion", input.BuildNumber},
	} {
		remediation := fmt.Sprintf("Set %s to one to three period-separated integers, such as 1.2.3, and rebuild", number.key)
		switch {
		case number.value == "":
			checks = append(checks, app.check(number.id, SeverityError, number.key,
				number.key+" is missing; the App Store requires it", remediation))
			continue
		case threeIntegerVersionPattern.MatchString(number.value):
		case number.key == "CFBundleVersion" && longIntegerVersionPattern.MatchString(number.value):
			// TN2420 allows three integers, while the key's reference allows
			// more. No Apple response that refuses them is recorded.
			checks = append(checks, app.check(number.id, SeverityWarning, number.key,
				fmt.Sprintf("CFBundleVersion %q has more than three integers, the most Apple documents for the App Store; the upload may be refused", ShortIPAValue(number.value)), remediation))
		default:
			checks = append(checks, app.check(number.id, SeverityError, number.key,
				fmt.Sprintf("%s %q is not one to three period-separated integers", number.key, ShortIPAValue(number.value)), remediation))
		}
		if len(number.value) > maxVersionCharacters {
			checks = append(checks, app.check(number.id, SeverityWarning, number.key,
				fmt.Sprintf("%s %q is longer than %d characters, the most Apple documents", number.key, ShortIPAValue(number.value), maxVersionCharacters),
				fmt.Sprintf("Shorten %s and rebuild", number.key)))
		}
	}
	return checks
}

// ipaNestedVersionChecks compares nested bundles with the app. TN2420 says
// extensions must use their app's numbers, and Xcode requires the same of watch
// apps. App Store Connect's answer to a mismatch is not documented, so it is
// not an error. No Apple document states the rule for App Clips.
func ipaNestedVersionChecks(input IPAInput) []CheckResult {
	labels := map[string]string{"extension": "app extension", "watchApp": "watch app", "appClip": "App Clip"}
	var checks []CheckResult
	for _, bundle := range input.Bundles[1:] {
		for _, number := range []struct{ key, app string }{
			{"CFBundleShortVersionString", input.Version},
			{"CFBundleVersion", input.BuildNumber},
		} {
			value := bundle.text(number.key)
			if number.app == "" || value == number.app {
				continue
			}
			severity, rule := SeverityWarning, "Apple requires the two to match"
			if bundle.Kind == "appClip" {
				severity, rule = SeverityInfo, "Apple does not document whether App Store Connect accepts this"
			}
			checks = append(checks, bundle.check(CheckIPANestedVersion, severity, number.key,
				fmt.Sprintf("%s of the %s %s is %q, but the app's is %q; %s", number.key, labels[bundle.Kind], bundle.id(), ShortIPAValue(value), ShortIPAValue(number.app), rule),
				fmt.Sprintf("Set the same %s on both targets and rebuild", number.key)))
		}
	}
	return checks
}

// ipaSDKPlatforms names the device SDKs Apple's requirement covers.
var ipaSDKPlatforms = map[string]string{
	"iphoneos":  "iOS",
	"appletvos": "tvOS",
	"xros":      "visionOS",
	"watchos":   "watchOS",
}

func ipaSDKChecks(bundle IPABundle, now time.Time) []CheckResult {
	if bundle.Kind != "app" && bundle.Kind != "watchApp" {
		return nil
	}
	sdkName := bundle.text("DTSDKName")
	major, minor, ok := sdkNameVersion(sdkName)
	platform := ipaSDKPlatforms[strings.ToLower(strings.TrimRight(sdkName, "0123456789."))]
	if !ok || platform == "" {
		return []CheckResult{bundle.check(CheckIPASDKUnverified, SeverityInfo, "DTSDKName",
			fmt.Sprintf("the SDK of %s is unknown: DTSDKName %q names no device SDK version", bundle.id(), ShortIPAValue(sdkName)),
			"Confirm that the app was built for a device with a current Xcode")}
	}

	requirement, severity := upcomingUploadRequirement, upcomingUploadRequirement.severity(now)
	if major < currentSDK.sdkMajor && !now.Before(currentSDK.effective) {
		if now.Before(requirement.effective) {
			requirement = currentSDK
		}
		severity = SeverityError
	}
	if major >= requirement.sdkMajor {
		return nil
	}
	return []CheckResult{bundle.check(CheckIPASDK, severity, "DTSDKName",
		fmt.Sprintf("%s, uploads to App Store Connect must be built with the %s %d SDK or later; %s was built with the %s %d.%d SDK",
			requirement.timing(now), platform, requirement.sdkMajor, bundle.id(), platform, major, minor),
		fmt.Sprintf("Rebuild with Xcode %d or later", requirement.sdkMajor))}
}

func ipaDeploymentTargetChecks(app IPABundle, now time.Time) []CheckResult {
	target := app.text("MinimumOSVersion")
	major, ok := leadingVersionMajor(target)
	// Apple does not say whether the rule covers a container that never opens.
	if !ok || app.neverOpens() {
		return nil
	}
	checks := deploymentTargetChecks(upcomingUploadRequirement, &Build{MinOSVersion: ShortIPAValue(target)}, now)
	for i := range checks {
		checks[i].Field, checks[i].ResourceType, checks[i].ResourceID = "MinimumOSVersion", "bundle", app.id()
		if major < currentDeploymentTarget.iosTargetMajor && !now.Before(currentDeploymentTarget.effective) {
			checks[i].Severity = SeverityError
		}
	}
	return checks
}

// ipaBackgroundTaskChecks covers upload error 90771.
// https://developer.apple.com/documentation/uikit/using-background-tasks-to-update-your-app
// asks for the identifier list along with the processing mode.
func ipaBackgroundTaskChecks(app IPABundle) []CheckResult {
	modes, _ := app.Info["UIBackgroundModes"].([]any)
	if !slices.Contains(modes, any("processing")) {
		return nil
	}
	value, present := app.Info["BGTaskSchedulerPermittedIdentifiers"]
	severity, problem := SeverityError, "is missing; App Store Connect rejects this with error 90771"
	if present {
		if identifiers, ok := value.([]any); !ok || len(identifiers) > 0 {
			return nil
		}
		severity, problem = SeverityInfo, "is empty, so no background task can run"
	}
	return []CheckResult{app.check(CheckIPABackgroundTasks, severity, "BGTaskSchedulerPermittedIdentifiers",
		"UIBackgroundModes contains processing, but BGTaskSchedulerPermittedIdentifiers "+problem,
		"Add BGTaskSchedulerPermittedIdentifiers with every background task identifier the app schedules, or remove processing from UIBackgroundModes if it schedules none, then rebuild")}
}

// ipaProfileChecks reports a provisioning profile that is not for the App
// Store. https://developer.apple.com/documentation/technotes/tn3125-inside-code-signing-provisioning-profiles
// tells the types apart, and Technical Note TN2318 rules out ad hoc and
// development signing for a submission. Apple does not document whether an
// expired profile, another App ID, or a missing profile is always refused, so
// those are warnings.
func ipaProfileChecks(bundle IPABundle, now time.Time) []CheckResult {
	const field = "embedded.mobileprovision"
	profile := bundle.Profile
	if profile == nil {
		if bundle.Kind != "app" {
			return nil
		}
		return []CheckResult{bundle.check(CheckIPAProfileMissing, SeverityWarning, field,
			"the app contains no provisioning profile; App Store Connect may refuse the upload with error 90174",
			"Export the app from its archive with an App Store provisioning profile, then check the new IPA")}
	}
	id := bundle.id()
	remediation := fmt.Sprintf("Export the app again with a current App Store provisioning profile for %s, then check the new IPA", id)
	var checks []CheckResult
	switch profile.Type {
	case "app-store", "":
	case "enterprise":
		checks = append(checks, bundle.check(CheckIPAProfileType, SeverityError, field,
			fmt.Sprintf("%s contains an enterprise (in-house) provisioning profile; App Store Connect accepts only App Store profiles", id),
			fmt.Sprintf("Export the app again with an App Store provisioning profile for %s from an Apple Developer Program team, then check the new IPA", id)))
	default:
		checks = append(checks, bundle.check(CheckIPAProfileType, SeverityError, field,
			fmt.Sprintf("%s contains %s provisioning profile, which works only on registered devices; App Store Connect accepts only App Store profiles", id,
				map[string]string{"ad-hoc": "an ad hoc", "development": "a development"}[profile.Type]), remediation))
	}

	// A profile of the wrong type has to be replaced, whatever its date.
	replaced := len(checks) > 0
	if !replaced && (profile.Type == "" || profile.BundleID == "" || profile.Expires.IsZero()) {
		checks = append(checks, bundle.check(CheckIPAProfileUnverified, SeverityInfo, field,
			fmt.Sprintf("the provisioning profile of %s could not be read completely or does not clearly state its type, so it was not fully checked", id), remediation))
	}
	if !replaced && !profile.Expires.IsZero() && !now.Before(profile.Expires) {
		checks = append(checks, bundle.check(CheckIPAProfileExpired, SeverityWarning, field,
			fmt.Sprintf("the provisioning profile of %s expired on %s; App Store Connect may refuse the upload", id, profile.Expires.UTC().Format(time.DateOnly)), remediation))
	}
	if bundleID := bundle.text("CFBundleIdentifier"); bundleID != "" && profile.BundleID != "" && !profile.covers(bundleID) {
		checks = append(checks, bundle.check(CheckIPAProfileBundleID, SeverityWarning, field,
			fmt.Sprintf("the provisioning profile of %s is for %q; App Store Connect may refuse the upload", id, ShortIPAValue(profile.BundleID)),
			fmt.Sprintf("If %s is the right bundle ID, export the app again with an App Store provisioning profile for it. Otherwise correct CFBundleIdentifier and rebuild", id)))
	}
	return checks
}

// covers ignores case, because Apple does not document whether it matters here.
func (profile IPAProfile) covers(bundleID string) bool {
	return distribution.BundleMatches(strings.ToLower(profile.BundleID), strings.ToLower(bundleID))
}

// iconNameSDKMajor is the first iOS SDK for which App Store Connect requires
// CFBundleIconName, as upload error 90713 states.
const iconNameSDKMajor = 11

// ipaIconNameChecks covers upload error 90713. Xcode writes the name inside
// CFBundleIcons, and App Store Connect also reads the top-level key.
func ipaIconNameChecks(app IPABundle) []CheckResult {
	if major, ok := sdkNameMajor(app.text("DTSDKName")); !ok || major < iconNameSDKMajor {
		return nil
	}
	if app.text("CFBundleIconName") != "" {
		return nil
	}
	for _, key := range []string{"CFBundleIcons", "CFBundleIcons~ipad", "CFBundleIcons~iphone"} {
		icons, _ := app.Info[key].(map[string]any)
		primary, _ := icons["CFBundlePrimaryIcon"].(map[string]any)
		if name, _ := primary["CFBundleIconName"].(string); strings.TrimSpace(name) != "" {
			return nil
		}
	}
	severity, message := SeverityError, "CFBundleIconName is missing; App Store Connect rejects apps built with the iOS 11 SDK or later without it (error 90713)"
	// The container of a sticker pack, iMessage app, or watch-only app never
	// opens, and Apple does not say whether it needs the key.
	if app.neverOpens() {
		severity, message = SeverityInfo, "CFBundleIconName is missing; Apple does not document whether an app that only carries a sticker pack, iMessage app, or watch app needs it"
	}
	return []CheckResult{app.check(CheckIPAIconName, severity, "CFBundleIconName", message,
		"Put the app icon in an asset catalog, set it as the target's app icon so that Xcode writes CFBundleIconName, and rebuild")}
}

func (bundle IPABundle) neverOpens() bool {
	return isTrue(bundle.Info["LSApplicationLaunchProhibited"]) || isTrue(bundle.Info["ITSWatchOnlyContainer"])
}

var allInterfaceOrientations = []string{
	"UIInterfaceOrientationPortrait",
	"UIInterfaceOrientationPortraitUpsideDown",
	"UIInterfaceOrientationLandscapeLeft",
	"UIInterfaceOrientationLandscapeRight",
}

// ipaOrientationChecks covers upload error 90474, which App Store Connect
// reports for the app and for its App Clip, each from its own Info.plist.
// UIRequiresFullScreen is the documented way out:
// https://developer.apple.com/documentation/bundleresources/information-property-list/uirequiresfullscreen.
func ipaOrientationChecks(bundle IPABundle) []CheckResult {
	if bundle.Kind != "app" && bundle.Kind != "appClip" {
		return nil
	}
	const field = "UISupportedInterfaceOrientations"
	if bundle.DeviceFamilyUnreadable {
		return []CheckResult{bundle.check(CheckIPAOrientations, SeverityInfo, "UIDeviceFamily",
			fmt.Sprintf("UIDeviceFamily of %s is unreadable, so its iPad orientations were not checked", bundle.id()),
			"Set UIDeviceFamily to an array of integers, which Xcode writes from the Targeted Device Families build setting, and rebuild")}
	}
	if !bundle.SupportsIPad || bundle.neverOpens() || isTrue(bundle.onIPad("UIRequiresFullScreen")) {
		return nil
	}
	remediation := "Support all four orientations on iPad, or set UIRequiresFullScreen to true in this bundle's Info.plist, which Apple has deprecated, then rebuild"
	declared, ok := bundle.onIPad(field).([]any)
	if !ok || len(declared) == 0 {
		return []CheckResult{bundle.check(CheckIPAOrientations, SeverityInfo, field,
			fmt.Sprintf("%s runs on iPad but declares no %s, so support for all four orientations is unproven", bundle.id(), field), remediation)}
	}
	var missing []string
	for _, orientation := range allInterfaceOrientations {
		if !slices.Contains(declared, any(orientation)) {
			missing = append(missing, orientation)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return []CheckResult{bundle.check(CheckIPAOrientations, SeverityError, field,
		fmt.Sprintf("%s runs on iPad but does not support %s; App Store Connect rejects this with error 90474", bundle.id(), strings.Join(missing, ", ")), remediation)}
}
