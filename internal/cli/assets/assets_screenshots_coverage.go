package assets

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/artifacts"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// Required screenshot slots per device family, from Apple's screenshot
// specifications (checked 2026-12-01):
// https://developer.apple.com/help/app-store-connect/reference/app-information/screenshot-specifications
//
// iPhone: 6.5" (APP_IPHONE_65) is "required if app runs on iPhone and
// screenshots for iPhone with Dynamic Island (large display) aren't
// provided"; the 6.9" sizes are the API's APP_IPHONE_67. iPad: "Required if
// app runs on iPad" for the 13" slot (APP_IPAD_PRO_3GEN_129). Mac, Apple TV,
// and Apple Vision Pro each have one required slot. iPhone Duo
// (APP_IPHONE_DUO) is required from April 2027, for iPhone apps built with the
// iOS 27.1 SDK or later.
var (
	coverageIPhone = asc.ScreenshotCoverageRequirement{DeviceFamily: "IPHONE", DisplayTypes: []string{"APP_IPHONE_67", "APP_IPHONE_65"}}
	coverageDuo    = asc.ScreenshotCoverageRequirement{DeviceFamily: "IPHONE", DisplayTypes: []string{validation.RequiredDuoScreenshotDisplayType}}
	coverageIPad   = asc.ScreenshotCoverageRequirement{DeviceFamily: "IPAD", DisplayTypes: []string{"APP_IPAD_PRO_3GEN_129"}}

	coverageRequirementsByPlatform = map[string][]asc.ScreenshotCoverageRequirement{
		"MAC_OS":    {{DeviceFamily: "MAC", DisplayTypes: []string{"APP_DESKTOP"}}},
		"TV_OS":     {{DeviceFamily: "APPLE_TV", DisplayTypes: []string{"APP_APPLE_TV"}}},
		"VISION_OS": {{DeviceFamily: "APPLE_VISION_PRO", DisplayTypes: []string{"APP_APPLE_VISION_PRO"}}},
	}
)

const duoUnknownSDKNote = "Note: this version has no iPhone Duo screenshots (" + validation.RequiredDuoScreenshotDisplayType + "). From April 2027, App Store Connect requires them for apps built with the iOS 27.1 SDK or later; the SDK of this build could not be determined."

// UIDeviceFamily values: 1 is iPhone and iPod touch, 2 is iPad. An absent key
// means iPhone only.
func coverageRequirementsForIPA(deviceFamilies []int) []asc.ScreenshotCoverageRequirement {
	var requirements []asc.ScreenshotCoverageRequirement
	if len(deviceFamilies) == 0 || slices.Contains(deviceFamilies, 1) {
		requirements = append(requirements, coverageIPhone)
	}
	if slices.Contains(deviceFamilies, 2) {
		requirements = append(requirements, coverageIPad)
	}
	return requirements
}

// NewAssetsScreenshotsCoverageCommand returns the screenshots coverage subcommand.
func NewAssetsScreenshotsCoverageCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("coverage", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID env); optional with a version ID")
	version := fs.String("version", "", "App Store version ID or version string")
	platform := fs.String("platform", "", "Platform: IOS, MAC_OS, TV_OS, VISION_OS (defaults to IOS with version strings)")
	ipaPath := fs.String("ipa", "", "Path to the version's .ipa; its UIDeviceFamily decides whether iPhone and iPad screenshots are required")
	locales := fs.String("locale", "", "Comma-separated locales to report (default: every localization of the version)")
	strict := fs.Bool("strict", false, "Exit non-zero when the primary localization lacks a required screenshot set")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "coverage",
		ShortUsage: "asc screenshots coverage (--app \"APP_ID\" --version \"VERSION\" | --version \"VERSION_ID\") [--ipa PATH] [--locale \"en-US,de-DE\"] [--strict]",
		ShortHelp:  "Report required screenshot sets that a version is missing, per locale.",
		LongHelp: `Report required screenshot sets that a version is missing, per locale.

Required display types follow Apple's screenshot specifications:
  iPhone            APP_IPHONE_67 (6.9") or APP_IPHONE_65 (6.5")
  iPad              APP_IPAD_PRO_3GEN_129
  Mac               APP_DESKTOP
  Apple TV          APP_APPLE_TV
  Apple Vision Pro  APP_APPLE_VISION_PRO

The App Store Connect API does not expose which devices a build supports. For
IOS versions, pass --ipa with the version's .ipa to read UIDeviceFamily;
without it, only the iPhone set is treated as required.

Localizations without their own screenshots fall back to the primary
localization, so only sets missing from the primary localization block
submission. Those are listed in the top-level "missing" field; each
localization also lists its own missing sets. --strict exits non-zero when
the top-level "missing" field is not empty.

Starting April 2027, iPhone apps built with the iOS 27.1 SDK or later also
need iPhone Duo screenshots (APP_IPHONE_DUO). --ipa reads the SDK from the
binary. Until then, a missing set is noted on stderr; from then on it is
required like the others. Without a readable SDK, the note says that the
requirement could not be determined.

Examples:
  asc screenshots coverage --app "123456789" --version "1.2.3"
  asc screenshots coverage --app "123456789" --version "1.2.3" --ipa "./build/App.ipa" --strict
  asc screenshots coverage --version "VERSION_ID" --locale "en-US,de-DE"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			result, err := executeScreenshotCoverageCommand(ctx, d, screenshotCoverageOptions{
				AppID:    *appID,
				Version:  *version,
				Platform: *platform,
				IPAPath:  *ipaPath,
				Locales:  *locales,
			})
			if err != nil {
				if errors.Is(err, flag.ErrHelp) {
					return err
				}
				return fmt.Errorf("screenshots coverage: %w", err)
			}
			if err := d.PrintOutput(result, *output.Output, *output.Pretty); err != nil {
				return err
			}
			if *strict && !result.Complete {
				return shared.WithDiagnostic(shared.NewValidationReportedError(fmt.Errorf("screenshots coverage: primary localization is missing %w screenshot sets: %s", inputerror.ErrRequired, strings.Join(result.Missing, ", "))), shared.DiagnosticStateNotReady, "")
			}
			return nil
		},
	}
}

type screenshotCoverageOptions struct {
	AppID    string
	Version  string
	Platform string
	IPAPath  string
	Locales  string
}

func executeScreenshotCoverageCommand(ctx context.Context, d *shared.Deps, opts screenshotCoverageOptions) (*asc.ScreenshotCoverageResult, error) {
	appSelector := d.ResolveAppSelector(opts.AppID)
	appless := strings.TrimSpace(appSelector.Value) == ""
	if appless && (strings.TrimSpace(opts.Version) == "" || shared.IsAppStoreVersionString(strings.TrimSpace(opts.Version))) {
		fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
		return nil, shared.MissingRequiredUsageError("--app")
	}
	if strings.TrimSpace(opts.Version) == "" {
		fmt.Fprintln(d.IO.ErrOut, "Error: --version is required")
		return nil, shared.MissingRequiredUsageError("--version")
	}
	versionValue, versionID, err := normalizeScreenshotVersionSelector(strings.TrimSpace(opts.Version), "")
	if err != nil {
		return nil, d.UsageErr(err)
	}
	platform := ""
	if strings.TrimSpace(opts.Platform) != "" || versionValue != "" {
		platform, err = resolveAppScopedScreenshotPlatform(versionValue, opts.Platform)
		if err != nil {
			return nil, d.UsageErr(err)
		}
	}
	var selectedLocales []string
	for _, value := range shared.SplitUniqueCSV(opts.Locales) {
		locale, err := shared.CanonicalizeAppStoreLocalizationLocale(value)
		if err != nil {
			return nil, d.UsageErr(err)
		}
		selectedLocales = append(selectedLocales, locale)
	}

	var ipa *artifacts.IPAManifest
	if path := strings.TrimSpace(opts.IPAPath); path != "" {
		manifest, err := readCoverageIPA(d.OSPath(path))
		if err != nil {
			return nil, shared.ClassifyLocalFileError(fmt.Errorf("--ipa: %w", err), "--ipa", shared.DiagnosticFileInvalidFormat)
		}
		ipa = &manifest
	}

	client, err := d.Client()
	if err != nil {
		return nil, err
	}

	ctx = asc.WithNoRedirectReads(ctx)
	requestCtx, cancel := d.Timeout(ctx)
	var resolvedAppID, resolvedVersion string
	if appless {
		resolvedAppID, resolvedVersion, platform, err = screenshotVersionByID(requestCtx, client, versionID, platform)
	} else {
		resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
		if err == nil {
			versionID, resolvedVersion, platform, err = resolveScreenshotPlanVersion(requestCtx, client, resolvedAppID, versionValue, versionID, platform, shared.VersionAndPlatformRetryCommand)
		}
	}
	var app *asc.AppResponse
	if err == nil {
		app, err = client.GetApp(requestCtx, resolvedAppID)
	}
	cancel()
	if err != nil {
		return nil, err
	}

	result := &asc.ScreenshotCoverageResult{
		AppID:              resolvedAppID,
		VersionID:          versionID,
		VersionString:      resolvedVersion,
		Platform:           platform,
		PrimaryLocale:      strings.TrimSpace(app.Data.Attributes.PrimaryLocale),
		DeviceFamilySource: "platform",
		Missing:            []string{},
		Localizations:      []asc.ScreenshotCoverageLocalization{},
	}
	// duoNote is printed when the primary localization has no iPhone Duo set and
	// the set is not among the requirements.
	duoNote := ""
	switch {
	case ipa != nil:
		if platform != "IOS" {
			return nil, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("--ipa applies only to IOS App Store versions; the selected version's platform is %s", platform)), shared.DiagnosticInvalidInput, "--ipa")
		}
		if bundleID := strings.TrimSpace(app.Data.Attributes.BundleID); ipa.BundleID != bundleID {
			return nil, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("--ipa bundle ID %q does not match the app's bundle ID %q", ipa.BundleID, bundleID)), shared.DiagnosticInvalidInput, "--ipa")
		}
		if ipa.Version != resolvedVersion {
			return nil, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("--ipa version (CFBundleShortVersionString) %q does not match App Store version %q", ipa.Version, resolvedVersion)), shared.DiagnosticInvalidInput, "--ipa")
		}
		result.DeviceFamilySource = "ipa"
		result.Requirements = coverageRequirementsForIPA(ipa.DeviceFamilies)
		if len(ipa.DeviceFamilies) == 0 || slices.Contains(ipa.DeviceFamilies, 1) {
			switch applies, known := validation.DuoScreenshotsApply(ipa.SDKName); {
			case !known:
				duoNote = duoUnknownSDKNote
			case applies && validation.DuoScreenshotsRequired(d.Now()):
				result.Requirements = append(result.Requirements, coverageDuo)
			case applies:
				duoNote = fmt.Sprintf("Note: this app was built with %s and has no iPhone Duo screenshots (%s). Starting April 2027, App Store Connect requires them for apps built with the iOS 27.1 SDK or later.", shared.SanitizeTerminal(ipa.SDKName), validation.RequiredDuoScreenshotDisplayType)
			}
		}
	case platform == "IOS":
		result.Requirements = []asc.ScreenshotCoverageRequirement{coverageIPhone}
		fmt.Fprintln(d.IO.ErrOut, "Note: --ipa not set; treating only the iPhone set as required. Pass --ipa to check whether the build also requires iPad screenshots.")
		duoNote = duoUnknownSDKNote + " Pass --ipa to read it."
	default:
		result.Requirements = coverageRequirementsByPlatform[platform]
	}
	if result.Requirements == nil {
		result.Requirements = []asc.ScreenshotCoverageRequirement{}
	}

	localizations, err := fetchAllScreenshotVersionLocalizations(ctx, client, versionID, d.Timeout)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch version localizations: %w", err)
	}
	if len(localizations) == 0 {
		return nil, shared.WithDiagnostic(shared.NewValidationError(screenshotVersionWithoutLocalizationsError(versionID)), shared.DiagnosticResourceNotFound, "")
	}
	sort.SliceStable(localizations, func(i, j int) bool {
		return localizations[i].Attributes.Locale < localizations[j].Attributes.Locale
	})
	for _, locale := range selectedLocales {
		if !slices.ContainsFunc(localizations, func(item asc.Resource[asc.AppStoreVersionLocalizationAttributes]) bool {
			return strings.EqualFold(item.Attributes.Locale, locale)
		}) {
			return nil, shared.WithDiagnostic(shared.NewValidationError(screenshotVersionLocalizationLocaleError(versionID, locale, localizations)), shared.DiagnosticResourceNotFound, "--locale")
		}
	}

	primaryFound, duoFound, duoInPrimary := false, false, false
	satisfiedAnywhere := map[string]bool{}
	for _, item := range localizations {
		locale := strings.TrimSpace(item.Attributes.Locale)
		primary := strings.EqualFold(locale, result.PrimaryLocale)
		selected := len(selectedLocales) == 0 || slices.ContainsFunc(selectedLocales, func(value string) bool { return strings.EqualFold(value, locale) })
		if !selected && !primary {
			continue
		}
		list, err := fetchScreenshotList(ctx, client, item.ID, d.Timeout)
		if err != nil {
			return nil, err
		}
		coverage := screenshotLocalizationCoverage(locale, item.ID, primary, list.Sets, result.Requirements)
		for _, requirement := range result.Requirements {
			if !slices.Contains(coverage.Missing, requirement.DisplayTypes[0]) {
				satisfiedAnywhere[requirement.DisplayTypes[0]] = true
			}
		}
		hasDuo := len(screenshotLocalizationCoverage(locale, item.ID, primary, list.Sets, []asc.ScreenshotCoverageRequirement{coverageDuo}).Missing) == 0
		duoFound = duoFound || hasDuo
		if primary {
			duoInPrimary = hasDuo
			primaryFound = true
			result.Missing = coverage.Missing
		}
		if selected {
			result.Localizations = append(result.Localizations, coverage)
		}
	}
	// Without a primary localization to fall back to, any reported
	// localization satisfies a requirement.
	if !primaryFound {
		for _, requirement := range result.Requirements {
			if !satisfiedAnywhere[requirement.DisplayTypes[0]] {
				result.Missing = append(result.Missing, requirement.DisplayTypes[0])
			}
		}
	}
	if primaryFound {
		duoFound = duoInPrimary
	}
	if duoNote != "" && !duoFound {
		fmt.Fprintln(d.IO.ErrOut, duoNote)
	}
	result.Complete = len(result.Missing) == 0
	return result, nil
}

func screenshotLocalizationCoverage(locale, localizationID string, primary bool, sets []asc.AppScreenshotSetWithScreenshots, requirements []asc.ScreenshotCoverageRequirement) asc.ScreenshotCoverageLocalization {
	coverage := asc.ScreenshotCoverageLocalization{
		Locale:                locale,
		VersionLocalizationID: localizationID,
		Primary:               primary,
		Uploaded:              make([]asc.ScreenshotCoverageSet, 0, len(sets)),
		Missing:               []string{},
	}
	present := map[string]bool{}
	for _, set := range sets {
		displayType := strings.ToUpper(strings.TrimSpace(set.Set.Attributes.ScreenshotDisplayType))
		coverage.Uploaded = append(coverage.Uploaded, asc.ScreenshotCoverageSet{DisplayType: displayType, ScreenshotCount: len(set.Screenshots)})
		if len(set.Screenshots) > 0 {
			present[displayType] = true
		}
	}
	for _, requirement := range requirements {
		if !slices.ContainsFunc(requirement.DisplayTypes, func(displayType string) bool { return present[displayType] }) {
			coverage.Missing = append(coverage.Missing, requirement.DisplayTypes[0])
		}
	}
	return coverage
}

// readCoverageIPA reads the IPA's top-level app Info.plist without contacting
// App Store Connect.
func readCoverageIPA(path string) (artifacts.IPAManifest, error) {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		return artifacts.IPAManifest{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return artifacts.IPAManifest{}, err
	}
	if !info.Mode().IsRegular() {
		return artifacts.IPAManifest{}, fmt.Errorf("%q is not a regular file", path)
	}
	return artifacts.InspectIPAInfoPlist(file, info.Size())
}
