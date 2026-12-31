package validate

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/artifacts"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

func newValidateIPACommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("ipa", flag.ExitOnError)

	ipaPath := fs.String("ipa", "", "Path to the .ipa file to check (required)")
	appID := fs.String("app", "", "App Store Connect app ID, exact bundle ID, or exact name; also checks the bundle ID, version, and build number against that app. ASC_APP_ID is not used")
	strict := fs.Bool("strict", false, "Treat warnings as errors (exit non-zero)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "ipa",
		ShortUsage: "asc validate ipa --ipa \"PATH\" [--app \"APP_ID\"] [flags]",
		ShortHelp:  "Check an IPA for known App Store Connect rejections before upload.",
		LongHelp: `Check an iOS, tvOS, or visionOS IPA for known App Store Connect rejections
before you upload it.

The command reads the Info.plist and the provisioning profile of the app and of
the extensions, App Clip, and watch app inside it. It works on any platform,
needs no Xcode, and uploads nothing. A clean report covers only the checks below
and does not mean that App Store Connect accepts the build. Code signatures,
entitlements, and privacy purpose strings are not checked.

Checks:
  - CFBundleShortVersionString and CFBundleVersion are present and well formed
  - Extensions, App Clip, and watch app have the app's version and build number
  - The SDK and the iOS deployment target meet Apple's upload requirements
  - BGTaskSchedulerPermittedIdentifiers is present when UIBackgroundModes
    contains processing
  - CFBundleIconName is present in iOS apps
  - iPad apps and App Clips support all four orientations, unless
    UIRequiresFullScreen is true
  - Provisioning profiles are for the App Store, which TestFlight also uses, and
    not ad hoc, development, or enterprise profiles
  - The app has a provisioning profile, and every profile is current and covers
    its bundle ID (warnings)

With --app, it also reads App Store Connect and checks that:
  - The bundle ID belongs to that app
  - The build number is not used yet for this version and platform, by a build
    or by an upload that is still processing
  - The version is higher than every version released on this platform

Without --app, the command makes no App Store Connect request, even when
ASC_APP_ID is set. Findings that Apple's documentation or the API cannot prove
are info and never block. Errors exit non-zero; --strict adds warnings.

Examples:
  asc validate ipa --ipa "./App.ipa"
  asc validate ipa --ipa "./App.ipa" --app "APP_ID"
  asc validate ipa --ipa "./App.ipa" --app "APP_ID" --strict --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*ipaPath) == "" {
				return d.RequiredFlag("--ipa")
			}
			if err := d.RejectBlankFlags(fs, "app"); err != nil {
				return err
			}
			input, err := loadIPAInput(*ipaPath)
			if err != nil {
				return err
			}
			if strings.TrimSpace(*appID) != "" {
				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("validate ipa: %w", err)
				}
				if err := addIPAAppStoreChecks(ctx, d, client, d.ResolveAppID(*appID), &input); err != nil {
					return fmt.Errorf("validate ipa: %w", err)
				}
			}

			report := validation.ValidateIPA(input, *strict)
			if err := d.PrintOutput(&report, *output.Output, *output.Pretty); err != nil {
				return err
			}
			if report.Summary.Blocking > 0 {
				return blockingIssuesError("validate ipa", report.Summary.Blocking)
			}
			return nil
		},
	}
}

func loadIPAInput(path string) (validation.IPAInput, error) {
	file, info, err := shared.OpenValidatedIPAPath(path)
	if err != nil {
		return validation.IPAInput{}, fmt.Errorf("validate ipa: %w", err)
	}
	defer file.Close()

	invalid := func(err error) (validation.IPAInput, error) {
		return validation.IPAInput{}, shared.ClassifyLocalFileError(fmt.Errorf("validate ipa: --ipa: %w", err), "--ipa", shared.DiagnosticInvalidInput)
	}
	bundles, err := artifacts.InspectIPABundles(file, info.Size())
	if err != nil {
		return invalid(err)
	}
	app, err := shared.IPABundleInfoFromPlist(bundles[0].Info)
	if err != nil {
		return invalid(err)
	}
	if app.Platform == asc.PlatformMacOS {
		return invalid(fmt.Errorf("the app is built for macOS; only iOS, tvOS, and visionOS IPAs can be checked"))
	}
	if app.BundleID == "" {
		return invalid(fmt.Errorf("the app Info.plist has no CFBundleIdentifier"))
	}

	input := validation.IPAInput{
		BundleID:    app.BundleID,
		Version:     app.Version,
		BuildNumber: app.BuildNumber,
		Platform:    string(app.Platform),
	}
	for _, bundle := range bundles {
		var profile *validation.IPAProfile
		if bundle.Profile != nil {
			expires, _ := time.Parse(time.RFC3339, bundle.Profile.ExpirationDate)
			profile = &validation.IPAProfile{Type: bundle.Profile.ProfileType, BundleID: bundle.Profile.BundleID, Expires: expires}
		}
		input.Bundles = append(input.Bundles, validation.IPABundle{
			Kind:                   string(bundle.Kind),
			Path:                   bundle.Path,
			Info:                   bundle.Info,
			SupportsIPad:           bundle.SupportsIPad,
			DeviceFamilyUnreadable: bundle.DeviceFamilyUnreadable,
			Profile:                profile,
		})
	}
	return input, nil
}

// addIPAAppStoreChecks compares the IPA with the app in App Store Connect.
func addIPAAppStoreChecks(ctx context.Context, d *shared.Deps, client *asc.Client, appSelector string, input *validation.IPAInput) error {
	lookupCtx, cancel := d.Timeout(ctx)
	defer cancel()
	appID, err := shared.ResolveAppIDWithLookup(lookupCtx, client, appSelector)
	if err != nil {
		return err
	}
	app, err := client.GetApp(lookupCtx, appID)
	if err != nil {
		return fmt.Errorf("failed to fetch app: %w", err)
	}
	input.AppID = appID

	add := func(id string, severity validation.Severity, field, message, remediation string) {
		input.AppStoreChecks = append(input.AppStoreChecks, validation.CheckResult{
			ID: id, Severity: severity, Field: field, ResourceType: "app", ResourceID: appID, Message: message, Remediation: remediation,
		})
	}
	appBundleID := strings.TrimSpace(app.Data.Attributes.BundleID)
	if appBundleID == "" {
		return fmt.Errorf("app %q has no bundle ID", appID)
	}
	if !strings.EqualFold(appBundleID, input.BundleID) {
		add(validation.CheckIPABundleID, validation.SeverityError, "CFBundleIdentifier",
			fmt.Sprintf("the IPA's bundle ID is %q, but app %s has %q; its version and build number were not compared", validation.ShortIPAValue(input.BundleID), appID, appBundleID),
			"Pass the app this IPA belongs to with --app, or rebuild with that app's bundle ID")
		return nil
	}
	if input.Platform == "" {
		add(validation.CheckIPAPlatformUnverified, validation.SeverityInfo, "CFBundleSupportedPlatforms",
			"the IPA names no platform, so its version and build number were not compared with App Store Connect",
			"Rebuild with a current Xcode, which records the platform")
		return nil
	}
	// The report already has a finding for a value that cannot be compared.
	if _, ok := shared.CompareAppStoreVersions(input.Version, input.Version); !ok || len(input.Version) > maxComparedIPANumber || len(input.BuildNumber) > maxComparedIPANumber {
		return nil
	}
	if input.BuildNumber != "" && strings.Trim(input.BuildNumber, "0123456789.") == "" {
		if err := addIPABuildNumberCheck(ctx, d, client, appID, *input, add); err != nil {
			return err
		}
	}
	return addIPAVersionCheck(ctx, d, client, appID, *input, add)
}

// maxComparedIPANumber keeps an absurdly long number out of request URLs.
const maxComparedIPANumber = 100

type addIPACheck func(id string, severity validation.Severity, field, message, remediation string)

const ipaBuildNumberRemediation = "Increase CFBundleVersion, rebuild, and check again"

// addIPABuildNumberCheck covers upload error 90189.
func addIPABuildNumberCheck(ctx context.Context, d *shared.Deps, client *asc.Client, appID string, input validation.IPAInput, add addIPACheck) error {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	number := fmt.Sprintf("build number %s of %s version %s", input.BuildNumber, input.Platform, input.Version)
	landed, err := shared.FindLandedBuildUpload(requestCtx, client, appID, input.Version, input.BuildNumber, asc.Platform(input.Platform))
	if err != nil {
		return fmt.Errorf("failed to look up build uploads: %w", err)
	}
	addLanded := func() {
		add(validation.CheckIPABuildNumberUsed, validation.SeverityError, "CFBundleVersion",
			fmt.Sprintf("%s is already used by build upload %s (%s)", number, landed.UploadID, landed.State), ipaBuildNumberRemediation)
	}
	if landed != nil && landed.State == "PROCESSING" {
		addLanded()
		return nil
	}

	// A finished upload can still have an invalid build, and builds uploaded
	// without the build upload API appear only here.
	versionIDs, err := d.FindPreReleaseVersionIDs(requestCtx, client, appID, input.Version, input.Platform)
	if err != nil {
		return fmt.Errorf("failed to look up builds: %w", err)
	}
	unusable := ""
	if len(versionIDs) > 0 {
		builds, err := client.GetBuilds(requestCtx, appID,
			asc.WithBuildsPreReleaseVersions(versionIDs),
			asc.WithBuildsBuildNumber(input.BuildNumber),
			asc.Limit[asc.BuildsOption](200),
		)
		if err != nil {
			return fmt.Errorf("failed to look up builds: %w", err)
		}
		for _, build := range builds.Data {
			if strings.TrimSpace(build.Attributes.Version) != input.BuildNumber {
				continue
			}
			state := strings.ToUpper(strings.TrimSpace(build.Attributes.ProcessingState))
			if state == asc.BuildProcessingStateValid || state == asc.BuildProcessingStateProcessing {
				add(validation.CheckIPABuildNumberUsed, validation.SeverityError, "CFBundleVersion",
					fmt.Sprintf("%s is already used by build %s (%s)", number, build.ID, state), ipaBuildNumberRemediation)
				return nil
			}
			unusable = fmt.Sprintf("%s belongs to build %s (%s); the API does not say whether App Store Connect accepts the number again", number, build.ID, state)
		}
	}
	if unusable != "" {
		add(validation.CheckIPABuildNumberUnverified, validation.SeverityInfo, "CFBundleVersion", unusable, "Increase CFBundleVersion if the upload is refused")
		return nil
	}
	if landed != nil {
		addLanded()
		return nil
	}

	reserved, err := client.GetBuildUploads(requestCtx, appID,
		asc.WithBuildUploadsCFBundleVersions([]string{input.BuildNumber}),
		asc.WithBuildUploadsCFBundleShortVersionStrings(shared.EquivalentAppStoreVersions(input.Version)),
		asc.WithBuildUploadsPlatforms([]string{input.Platform}),
		asc.WithBuildUploadsStates([]string{"AWAITING_UPLOAD"}),
		asc.Limit[asc.BuildUploadsOption](200),
	)
	if err != nil {
		return fmt.Errorf("failed to look up build uploads: %w", err)
	}
	for _, upload := range reserved.Data {
		if strings.TrimSpace(upload.Attributes.CFBundleVersion) == input.BuildNumber &&
			shared.IsEquivalentAppStoreVersion(input.Version, upload.Attributes.CFBundleShortVersionString) {
			add(validation.CheckIPABuildNumberUnverified, validation.SeverityInfo, "CFBundleVersion",
				fmt.Sprintf("%s is reserved by build upload %s, which has no file yet; it is either still uploading or was abandoned", number, upload.ID),
				"Make sure that no other upload of this build is running")
			return nil
		}
	}
	return nil
}

// ipaReleasedVersionStates are states App Store Connect gives only to versions
// that passed review and were released. A pre-order listing can persist while
// the release is pending, so it is not one of them.
var ipaReleasedVersionStates = map[string]bool{
	"READY_FOR_DISTRIBUTION":      true,
	"READY_FOR_SALE":              true,
	"REPLACED_WITH_NEW_VERSION":   true,
	"DEVELOPER_REMOVED_FROM_SALE": true,
	"REMOVED_FROM_SALE":           true,
}

var ipaApprovedVersionStates = shared.AppStoreVersionStateFilter{
	AppStoreStates: []string{
		"READY_FOR_SALE", "PREORDER_READY_FOR_SALE", "REPLACED_WITH_NEW_VERSION", "DEVELOPER_REMOVED_FROM_SALE", "REMOVED_FROM_SALE",
		"PENDING_DEVELOPER_RELEASE", "PENDING_APPLE_RELEASE", "PROCESSING_FOR_APP_STORE",
	},
	AppVersionStates: []string{
		"READY_FOR_DISTRIBUTION", "REPLACED_WITH_NEW_VERSION",
		"PENDING_DEVELOPER_RELEASE", "PENDING_APPLE_RELEASE", "PROCESSING_FOR_DISTRIBUTION",
	},
}

// addIPAVersionCheck covers upload errors 90062 and 90186. The API has no
// field for a closed train, so an approved version is the only evidence. One
// that waits for its release can still be rejected by the developer, so it
// does not block.
func addIPAVersionCheck(ctx context.Context, d *shared.Deps, client *asc.Client, appID string, input validation.IPAInput, add addIPACheck) error {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	versions, err := shared.ListAppStoreVersionsInStates(requestCtx, client, appID, input.Platform, ipaApprovedVersionStates)
	if err != nil {
		return err
	}
	highest := map[bool]string{}
	states := map[bool]string{}
	for _, version := range versions {
		value := strings.TrimSpace(version.Attributes.VersionString)
		if order, ok := shared.CompareAppStoreVersions(input.Version, value); !ok || order > 0 {
			continue
		}
		state := strings.ToUpper(strings.TrimSpace(shared.ResolveAppStoreVersionState(version.Attributes)))
		released := ipaReleasedVersionStates[state]
		if order, ok := shared.CompareAppStoreVersions(value, highest[released]); !ok || order > 0 {
			highest[released], states[released] = value, state
		}
	}
	const remediation = "Raise CFBundleShortVersionString above it, rebuild, and check again"
	if value := highest[true]; value != "" {
		add(validation.CheckIPAVersionNotHigher, validation.SeverityError, "CFBundleShortVersionString",
			fmt.Sprintf("version %s is not higher than %s, which is already approved and published on %s (%s); App Store Connect rejects the upload with error 90062 or 90186", input.Version, value, input.Platform, states[true]), remediation)
	} else if value := highest[false]; value != "" {
		add(validation.CheckIPAVersionApproved, validation.SeverityInfo, "CFBundleShortVersionString",
			fmt.Sprintf("version %s is not higher than %s, which is approved on %s but not released (%s); App Store Connect may accept no more builds for it", input.Version, value, input.Platform, states[false]), remediation)
	}
	return nil
}
