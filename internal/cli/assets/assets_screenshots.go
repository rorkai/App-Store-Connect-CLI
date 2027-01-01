package assets

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/assetlibrary"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

var focusedScreenshotDisplayTypes = []string{
	"APP_IPHONE_65",
	"APP_IPAD_PRO_3GEN_129",
}

const appScreenshotSetMaxScreenshots = 10

var focusedScreenshotDisplayTypesByPlatform = map[string][]string{
	"IOS":       focusedScreenshotDisplayTypes,
	"MAC_OS":    {"APP_DESKTOP"},
	"TV_OS":     {"APP_APPLE_TV"},
	"VISION_OS": {"APP_APPLE_VISION_PRO"},
}

var screenshotFileChecksumFunc = computeFileChecksum

var knownAppStoreLocalizationLocales = func() map[string]struct{} {
	catalog := shared.AppStoreLocalizationCatalog()
	result := make(map[string]struct{}, len(catalog))
	for _, locale := range catalog {
		result[normalizeFanoutLocaleKey(locale.Code)] = struct{}{}
	}
	return result
}()

// ScreenshotSetListFunc fetches screenshot sets for a localization kind.
type ScreenshotSetListFunc func(context.Context, *asc.Client, string, asc.RequestContextFunc) (*asc.AppScreenshotSetsResponse, error)

// ScreenshotSetCreateFunc creates a screenshot set for a localization kind.
type ScreenshotSetCreateFunc func(context.Context, *asc.Client, string, string) (*asc.AppScreenshotSetResponse, error)

// ScreenshotSetAccess contains the list/create hooks for a screenshot-set owner.
type ScreenshotSetAccess struct {
	List                  ScreenshotSetListFunc
	Create                ScreenshotSetCreateFunc
	recheckCreateConflict bool
}

// ScreenshotSetUploadOptions configures the shared screenshot upload path for
// custom product pages and PPO treatment localizations.
type ScreenshotSetUploadOptions[T any] struct {
	LocalizationID string
	Path           string
	DeviceType     string
	Replace        bool
	Incremental    bool
	DryRun         bool
	// RequireConfirm checks --confirm, which Replace requires. It runs after
	// the required flags and before any file is read.
	RequireConfirm func() error
	// InspectCommand is the owner-specific read-only command shown when the
	// target screenshot set is full or has ambiguous checksum matches.
	InspectCommand string
	// ReplaceCommand is the owner-specific replacement command shown when the
	// target screenshot set is full.
	ReplaceCommand           string
	InvalidDeviceTypeIsUsage bool

	ClientFactory  func() (*asc.Client, error)
	RequestContext func(context.Context) (context.Context, context.CancelFunc)
	UploadContext  func(context.Context) (context.Context, context.CancelFunc)

	Access      ScreenshotSetAccess
	BuildResult func(string, asc.Resource[asc.AppScreenshotSetAttributes], []asc.AssetUploadResultItem) T

	JSONRecovery ScreenshotSetJSONRecovery
}

type ScreenshotSetJSONRecovery struct {
	Inspect     shared.JSONHint
	Replacement shared.JSONHint
}

type screenshotUploadConfig[T any] struct {
	Deps           *shared.Deps
	Client         *asc.Client
	AppID          string
	LocalizationID string
	Locale         string // names the language in warnings; empty if unknown
	DisplayType    string
	RootPath       string
	Files          []string
	SkipExisting   bool
	SkipFinished   bool // skip files whose picture is already COMPLETE in the set
	Replace        bool
	DryRun         bool
	MaxScreenshots int
	ReportDeleted  bool // list replaced screenshots in successful results too
	InspectCommand string
	ReplaceCommand string
	RequestContext func(context.Context) (context.Context, context.CancelFunc)
	UploadContext  func(context.Context) (context.Context, context.CancelFunc)
	Access         ScreenshotSetAccess
	WriteTurn      *screenshotWriteTurn
	BuildResult    func(string, asc.Resource[asc.AppScreenshotSetAttributes], bool, []asc.AssetUploadResultItem) T

	JSONRecovery ScreenshotSetJSONRecovery
}

type screenshotUploadCommandOptions struct {
	VersionLocalizationID string
	AppID                 string
	Version               string
	VersionID             string
	Platform              string
	Locale                string
	Path                  string
	DeviceType            string
	SkipExisting          bool
	UploadCopies          bool
	Replace               bool
	Confirm               bool
	DryRun                bool
	MaxScreenshots        int
	AssetLibrary          bool
	PlacementGroup        string
}

type screenshotUploadDependencies struct {
	UploadScreenshot func(context.Context, *asc.Client, string, string, []string, bool, bool, bool) (asc.AppScreenshotUploadResult, error)
	ExecuteUpload    func(context.Context, screenshotUploadConfig[asc.AppScreenshotUploadResult], string) (asc.AppScreenshotUploadResult, error)
	// AcquireUploadLock waits for other asc uploads on this machine; nil
	// uploads without waiting.
	AcquireUploadLock func(context.Context) (func(), error)
}

type screenshotUploadFanoutConfig struct {
	Deps         *shared.Deps
	Client       *asc.Client
	AppID        string
	Version      string
	VersionID    string
	Platform     string
	RootPath     string
	LocaleAssets []screenshotLocaleAssetFiles
	// LocaleAssetsCanonical marks LocaleAssets as already canonicalized and
	// duplicate-checked by fan-out discovery.
	LocaleAssetsCanonical bool
	// SingleLocale marks an explicit --locale upload. A missing remote
	// localization then reports the version's valid locales.
	SingleLocale   bool
	DisplayType    string
	SkipExisting   bool
	SkipFinished   bool
	Replace        bool
	DryRun         bool
	MaxScreenshots int

	RequestContext   func(context.Context) (context.Context, context.CancelFunc)
	UploadScreenshot func(context.Context, *asc.Client, string, string, []string, bool, bool, bool) (asc.AppScreenshotUploadResult, error)
	ExecuteUpload    func(context.Context, screenshotUploadConfig[asc.AppScreenshotUploadResult], string) (asc.AppScreenshotUploadResult, error)
}

type screenshotLocaleAssetFiles struct {
	Locale string
	Files  []string
}

const appStoreVersionLocalizationNotFoundHint = "--version-localization takes an App Store version localization ID (data[].id), not a locale code, version ID, or app ID. Find it with asc localizations list --app APP_ID --version VERSION --output json, or select by --app APP_ID --version VERSION --locale LOCALE."

type versionLocalizationFlagKey struct{}

func withVersionLocalizationNotFoundRecovery(ctx context.Context, err error) error {
	if passed, _ := ctx.Value(versionLocalizationFlagKey{}).(bool); !passed {
		return err
	}
	return shared.WithNotFoundRecovery(err, "--version-localization", appStoreVersionLocalizationNotFoundHint)
}

var appStoreVersionScreenshotSetAccess = ScreenshotSetAccess{
	recheckCreateConflict: true,
	List: func(ctx context.Context, client *asc.Client, localizationID string, requestContext asc.RequestContextFunc) (*asc.AppScreenshotSetsResponse, error) {
		resp, err := getScopedAppScreenshotSets(ctx, client, localizationID, requestContext)
		return resp, withVersionLocalizationNotFoundRecovery(ctx, err)
	},
	Create: func(ctx context.Context, client *asc.Client, localizationID, displayType string) (*asc.AppScreenshotSetResponse, error) {
		return client.CreateAppScreenshotSet(ctx, localizationID, displayType)
	},
}

func focusedScreenshotSizeCatalog() []asc.ScreenshotSizeEntry {
	focused := make([]asc.ScreenshotSizeEntry, 0, len(focusedScreenshotDisplayTypes))
	for _, displayType := range focusedScreenshotDisplayTypes {
		entry, ok := asc.ScreenshotSizeEntryForDisplayType(displayType)
		if !ok {
			continue
		}
		focused = append(focused, entry)
	}
	if len(focused) == 0 {
		return asc.ScreenshotSizeCatalog()
	}
	return focused
}

func focusedScreenshotDisplayTypesForPlatform(platform string) []string {
	normalized := strings.ToUpper(strings.TrimSpace(platform))
	if focused, ok := focusedScreenshotDisplayTypesByPlatform[normalized]; ok {
		return append([]string(nil), focused...)
	}
	return nil
}

func resolveScreenshotUploadExecutor(
	exec func(context.Context, screenshotUploadConfig[asc.AppScreenshotUploadResult], string) (asc.AppScreenshotUploadResult, error),
	upload func(context.Context, *asc.Client, string, string, []string, bool, bool, bool) (asc.AppScreenshotUploadResult, error),
) func(context.Context, screenshotUploadConfig[asc.AppScreenshotUploadResult], string) (asc.AppScreenshotUploadResult, error) {
	if exec != nil {
		return exec
	}
	if upload != nil {
		return func(ctx context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], _ string) (asc.AppScreenshotUploadResult, error) {
			return upload(ctx, cfg.Client, cfg.LocalizationID, cfg.DisplayType, cfg.Files, cfg.SkipExisting, cfg.Replace, cfg.DryRun)
		}
	}
	return executeAppScreenshotUpload
}

func normalizeScreenshotVersionSelector(version, versionID string) (string, string, error) {
	if version == "" || shared.IsAppStoreVersionString(version) {
		return version, versionID, nil
	}
	id, err := shared.ResourceIDFromValue(version, "appStoreVersions")
	return "", id, err
}

// screenshotVersionSelectorError preserves the flag that supplied an ID before
// normalization routes it through the legacy version-ID resolver.
func screenshotVersionSelectorError(err error, version string) error {
	version = strings.TrimSpace(version)
	if version == "" || shared.IsAppStoreVersionString(version) {
		return err
	}
	diagnostic, ok := shared.DiagnosticFromError(err)
	if !ok || diagnostic.Parameter != "--version-id" {
		return err
	}
	return shared.WithDiagnostic(err, diagnostic.Code, "--version")
}

func resolveAppScopedScreenshotPlatform(version, platformValue string) (string, error) {
	trimmedPlatform := strings.TrimSpace(platformValue)
	if trimmedPlatform != "" {
		return shared.NormalizeAppStoreVersionPlatform(trimmedPlatform)
	}
	if strings.TrimSpace(version) != "" {
		return "IOS", nil
	}
	return "", nil
}

func buildFanoutLocalizationUploadResult(locale string, uploadResult asc.AppScreenshotUploadResult) asc.AppScreenshotLocalizationUploadResult {
	return asc.AppScreenshotLocalizationUploadResult{
		Locale:                locale,
		VersionLocalizationID: uploadResult.VersionLocalizationID,
		SetID:                 uploadResult.SetID,
		DisplayType:           uploadResult.DisplayType,
		DryRun:                uploadResult.DryRun,
		ExistingCount:         uploadResult.ExistingCount,
		SetCount:              uploadResult.SetCount,
		Total:                 uploadResult.Total,
		Uploaded:              uploadResult.Uploaded,
		Skipped:               uploadResult.Skipped,
		Pending:               uploadResult.Pending,
		Failed:                uploadResult.Failed,
		FailureArtifactPath:   uploadResult.FailureArtifactPath,
		Results:               append([]asc.AssetUploadResultItem(nil), uploadResult.Results...),
		Failures:              append([]asc.AssetUploadFailureItem(nil), uploadResult.Failures...),
	}
}

func hasAppScreenshotFanoutUploadResultOutput(result asc.AppScreenshotFanoutUploadResult) bool {
	return strings.TrimSpace(result.AppID) != "" ||
		strings.TrimSpace(result.Version) != "" ||
		strings.TrimSpace(result.VersionID) != "" ||
		strings.TrimSpace(result.Platform) != "" ||
		strings.TrimSpace(result.DisplayType) != "" ||
		len(result.Localizations) > 0
}

// ExecuteScreenshotSetUpload validates flags/files and runs the shared
// screenshot upload/sync flow for a localization-backed screenshot set, on d.
func ExecuteScreenshotSetUpload[T any](ctx context.Context, d *shared.Deps, opts ScreenshotSetUploadOptions[T]) (T, error) {
	var zero T

	trimmedLocalizationID := strings.TrimSpace(opts.LocalizationID)
	if trimmedLocalizationID == "" {
		return zero, d.RequiredFlag("--localization-id")
	}
	trimmedPath := strings.TrimSpace(opts.Path)
	if trimmedPath == "" {
		return zero, d.RequiredFlag("--path")
	}
	trimmedDeviceType := strings.TrimSpace(opts.DeviceType)
	if trimmedDeviceType == "" {
		return zero, d.RequiredFlag("--device-type")
	}
	if opts.Incremental && screenshotNoWaitFromContext(ctx) {
		return zero, d.InvalidUsageError("--incremental cannot be used with --no-wait")
	}
	if (opts.Replace || opts.Incremental) && !opts.DryRun {
		if err := opts.RequireConfirm(); err != nil {
			return zero, err
		}
	}
	if opts.ClientFactory == nil {
		return zero, fmt.Errorf("client factory is %w", inputerror.ErrRequired)
	}
	if opts.BuildResult == nil {
		return zero, fmt.Errorf("build result function is %w", inputerror.ErrRequired)
	}

	displayType, err := normalizeScreenshotDisplayType(trimmedDeviceType)
	if err != nil {
		if opts.InvalidDeviceTypeIsUsage {
			return zero, d.UsageErr(err)
		}
		return zero, invalidDeviceTypeError(err)
	}
	apiDisplayType := asc.CanonicalScreenshotDisplayTypeForAPI(displayType)
	files, err := collectScreenshotSetFiles(trimmedPath)
	if err != nil {
		return zero, ClassifyMediaInputError(err, "--path")
	}
	if err := validateScreenshotDimensions(files, apiDisplayType); err != nil {
		return zero, ClassifyMediaInputError(err, "--path")
	}
	if _, err := limitScreenshotUploadFiles(files, 0, trimmedPath); err != nil {
		return zero, ClassifyMediaInputError(markMediaInput(err, shared.DiagnosticInvalidInput), "--path")
	}

	client, err := opts.ClientFactory()
	if err != nil {
		return zero, err
	}

	// A replacement deletes what it reads, so no page may leave the selected set.
	ctx = asc.WithNoRedirectReads(ctx)
	cfg := screenshotUploadConfig[T]{
		Deps:           d,
		Client:         client,
		LocalizationID: trimmedLocalizationID,
		DisplayType:    apiDisplayType,
		Files:          files,
		Replace:        opts.Replace,
		DryRun:         opts.DryRun,
		InspectCommand: opts.InspectCommand,
		ReplaceCommand: opts.ReplaceCommand,
		RequestContext: opts.RequestContext,
		UploadContext:  opts.UploadContext,
		Access:         opts.Access,
		BuildResult: func(localizationID string, set asc.Resource[asc.AppScreenshotSetAttributes], _ bool, results []asc.AssetUploadResultItem) T {
			return opts.BuildResult(localizationID, set, results)
		},
	}
	cfg.JSONRecovery = opts.JSONRecovery
	if opts.Incremental {
		return syncScreenshotSetIncrementally(ctx, cfg)
	}
	return uploadScreenshotsWithConfig(ctx, cfg)
}

// NewAssetsScreenshotsListCommand returns the screenshots list subcommand.
func NewAssetsScreenshotsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	localizationID := shared.BindResourceIDFlag(fs, "version-localization", "appStoreVersionLocalizations", "App Store version localization ID")
	shared.BindFlagAlias(fs, "localization-id", "version-localization")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID env)")
	version := fs.String("version", "", "App Store version ID or numeric version string (strings require --app or ASC_APP_ID)")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID")
	platform := fs.String("platform", "", "Platform: IOS, MAC_OS, TV_OS, VISION_OS (defaults to IOS with version strings; with version IDs requires --app or ASC_APP_ID)")
	shared.RefuseBlankFlags(fs, "platform")
	locale := fs.String("locale", "", "Localization locale (optional with --version or --version-id; omit to list every localization of the version)")
	setID := shared.BindResourceIDFlag(fs, "set-id", "appScreenshotSets", "App screenshot set ID; prints Apple's appScreenshots response unmodified")
	fields := fs.String("fields", "", "With --set-id: appScreenshots fields, comma-separated: "+strings.Join(screenshotSetListFields, ", "))
	limit := fs.Int("limit", 0, "With --set-id: maximum results per page (1-200; 0 uses server default)")
	paginate := fs.Bool("paginate", false, "Fetch all pages and aggregate the collection (always on without --set-id)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc screenshots list (--version-localization \"VERSION_LOCALIZATION_ID\" | --version \"VERSION_ID\" [--locale \"LOCALE\"] | --app \"APP_ID\" --version \"VERSION\" [--locale \"LOCALE\"] | --set-id \"SET_ID\" [--fields FIELDS] [--limit N] [--paginate])",
		ShortHelp:  "List screenshots for a localization.",
		LongHelp: `List screenshots for a localization.

--version-localization is the App Store version localization resource ID
returned as data[].id by:
  asc localizations list --version "VERSION_ID" --output json --locale "en-US"
It is not the locale code such as en-US.

With --version or --version-id, --locale is optional. When it is omitted every
localization of the version is listed: JSON output fills the "localizations"
array with one entry per locale and leaves the top-level "versionLocalizationId"
and "sets" keys empty, and table output gains a leading Locale column. Pass
--locale to scope the listing to one localization.

In JSON, the file names are at sets[].screenshots[].attributes.fileName, or at
localizations[].sets[].screenshots[].attributes.fileName without --locale, and
"screenshotCount" is the number of screenshots listed.

--set-id lists the screenshots of one screenshot set in the set's order and
prints Apple's GET /v1/appScreenshotSets/{id}/appScreenshots response
unmodified, including assetDeliveryState warnings and uploadOperations. Its file
names are at data[].attributes.fileName.
--fields and --limit apply only to --set-id. The other modes always read every
page, so --paginate is accepted there too.

Examples:
  asc screenshots list --version-localization "VERSION_LOCALIZATION_ID"
  asc screenshots list --version "VERSION_ID" --locale "en-US"
  asc screenshots list --app "123456789" --version "1.2.3" --locale "en-US"
  asc screenshots list --app "123456789" --version "1.2.3"
  asc screenshots list --set-id "SET_ID" --fields "fileName,assetDeliveryState" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "screenshots list", 200); err != nil {
				return err
			}
			if strings.TrimSpace(*setID) != "" {
				if strings.TrimSpace(*localizationID) != "" || strings.TrimSpace(*appID) != "" || strings.TrimSpace(*version) != "" || strings.TrimSpace(*versionID) != "" || strings.TrimSpace(*platform) != "" || strings.TrimSpace(*locale) != "" {
					return d.InvalidUsageError("screenshots list: --set-id cannot be combined with --version-localization, --app, --version, --version-id, --platform, or --locale")
				}
				return executeScreenshotSetListCommand(ctx, d, strings.TrimSpace(*setID), *fields, *limit, *paginate, output)
			}
			var selected []string
			if strings.TrimSpace(*fields) != "" {
				selected = append(selected, "--fields")
			}
			if *limit != 0 {
				selected = append(selected, "--limit")
			}
			if len(selected) > 0 {
				hint := "Remove " + strings.Join(selected, " and ") + " or list a single set with asc screenshots list --set-id SET_ID."
				return shared.WithJSONRecoveryHint(d.UsageError("screenshots list: "+hint), shared.JSONHint(hint))
			}

			result, err := executeScreenshotListCommand(ctx, screenshotListCommandOptions{
				VersionLocalizationID: *localizationID,
				AppID:                 *appID,
				Version:               *version,
				VersionID:             *versionID,
				Platform:              *platform,
				Locale:                *locale,
			}, d)
			if err != nil {
				if errors.Is(err, flag.ErrHelp) {
					return err
				}
				return fmt.Errorf("screenshots list: %w", err)
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

type screenshotListCommandOptions struct {
	VersionLocalizationID string
	AppID                 string
	Version               string
	VersionID             string
	Platform              string
	Locale                string
}

func screenshotLocalizationConflictParameter(version, versionID, platform, locale string) string {
	switch {
	case version != "":
		return "--version"
	case versionID != "":
		return "--version-localization"
	case platform != "":
		return "--platform"
	case locale != "":
		return "--locale"
	default:
		return "--app"
	}
}

func executeScreenshotListCommand(ctx context.Context, opts screenshotListCommandOptions, d *shared.Deps) (*asc.AppScreenshotListResult, error) {
	target, err := resolveMediaListTarget(ctx, opts, d)
	if err != nil {
		return nil, err
	}
	ctx = target.readContext(ctx)
	if target.localizationID == "" {
		result, err := fetchScreenshotListForAllLocalizations(ctx, d, target.client, target.versionID, target.localizations, d.Timeout)
		if err != nil {
			return nil, err
		}
		for _, localization := range result.Localizations {
			result.ScreenshotCount += countListedScreenshots(localization.Sets)
		}
		return result, nil
	}
	result, err := fetchScreenshotList(ctx, target.client, target.localizationID, d.Timeout)
	if err != nil {
		return nil, err
	}
	result.Locale = target.locale
	result.ScreenshotCount = countListedScreenshots(result.Sets)
	return result, nil
}

func countListedScreenshots(sets []asc.AppScreenshotSetWithScreenshots) int {
	count := 0
	for _, set := range sets {
		count += len(set.Screenshots)
	}
	return count
}

// mediaListTarget is what screenshots list and video-previews list read: one
// localization, or every localization of a version when localizationID is empty.
type mediaListTarget struct {
	client                 *asc.Client
	localizationID, locale string
	versionID              string
	localizations          []asc.Resource[asc.AppStoreVersionLocalizationAttributes]
	noRedirects            bool
}

// readContext keeps the reads after an app lookup on the redirect rule of that lookup.
func (t *mediaListTarget) readContext(ctx context.Context) context.Context {
	if t.noRedirects {
		return asc.WithNoRedirectReads(ctx)
	}
	return ctx
}

func resolveMediaListTarget(ctx context.Context, opts screenshotListCommandOptions, d *shared.Deps) (*mediaListTarget, error) {
	locID := strings.TrimSpace(opts.VersionLocalizationID)
	appSelector := d.ResolveAppSelector(opts.AppID)
	appValue := strings.TrimSpace(opts.AppID)
	versionValue := strings.TrimSpace(opts.Version)
	versionIDValue := strings.TrimSpace(opts.VersionID)
	platformValue := strings.TrimSpace(opts.Platform)
	localeValue := strings.TrimSpace(opts.Locale)
	normalizedPlatform := ""
	versionModeRequested := appValue != "" || versionValue != "" || versionIDValue != "" || platformValue != "" || localeValue != ""

	if locID == "" && !versionModeRequested {
		fmt.Fprintln(d.IO.ErrOut, "Error: choose a localization selector: --version-localization VERSION_LOCALIZATION_ID; --version-id VERSION_ID with optional --locale LOCALE; or (--app APP_ID or ASC_APP_ID) with --version VERSION and optional --locale LOCALE")
		return nil, shared.MissingRequiredUsageError("")
	}
	if locID != "" && versionModeRequested {
		parameter := screenshotLocalizationConflictParameter(versionValue, versionIDValue, platformValue, localeValue)
		fmt.Fprintln(d.IO.ErrOut, "Error: --version-localization cannot be combined with --app, --version, --version-id, --platform, or --locale")
		return nil, &shared.HintedError{
			Err:  shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticConflictingInput, parameter),
			Hint: "Choose one selector: --version-localization LOCALIZATION_ID, --version-id VERSION_ID, or --app APP_ID --version VERSION. Add --locale only to a version selector.",
		}
	}
	if versionValue != "" && versionIDValue != "" {
		fmt.Fprintln(d.IO.ErrOut, "Error: --version and --version-id are mutually exclusive")
		return nil, &shared.HintedError{
			Err:  shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticConflictingInput, "--version-id"),
			Hint: "Choose either --app APP_ID --version VERSION or --version-id VERSION_ID.",
		}
	}

	versionValue, versionIDValue, err := normalizeScreenshotVersionSelector(versionValue, versionIDValue)
	if err != nil {
		return nil, d.UsageErr(err)
	}

	if locID == "" {
		if versionValue == "" && versionIDValue == "" {
			fmt.Fprintln(d.IO.ErrOut, "Error: --version or --version-id is required")
			return nil, shared.WithJSONRecoveryHint(shared.MissingRequiredUsageError(""), "Pass --app APP_ID with --version VERSION, or --version-id VERSION_ID.")
		}
		if versionValue != "" || (versionIDValue != "" && platformValue != "") {
			appValue = strings.TrimSpace(appSelector.Value)
		}
		if versionValue != "" {
			if appValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required with --version (or set ASC_APP_ID)")
				return nil, shared.MissingRequiredUsageError("--app")
			}
		}
		if platformValue != "" && versionValue == "" && appValue == "" {
			versionFlag := "--version-id"
			if strings.TrimSpace(opts.Version) != "" {
				versionFlag = "--version"
			}
			return nil, d.MissingUsageErrorf("--platform with %s requires --app or ASC_APP_ID so ownership and platform can be verified", versionFlag)
		}
		if platformValue != "" {
			parsedPlatform, platformErr := shared.NormalizeAppStoreVersionPlatform(platformValue)
			if platformErr != nil {
				return nil, d.UsageErr(platformErr)
			}
			normalizedPlatform = parsedPlatform
		} else if versionValue != "" {
			normalizedPlatform = "IOS"
		}

		if localeValue != "" {
			canonicalLocale, err := shared.CanonicalizeAppStoreLocalizationLocale(localeValue)
			if err != nil {
				return nil, d.UsageErr(err)
			}
			localeValue = canonicalLocale
		}
	}

	client, err := d.Client()
	if err != nil {
		return nil, err
	}
	target := &mediaListTarget{client: client}

	if locID == "" {
		resolvedVersionID := versionIDValue
		if versionValue != "" || appValue != "" {
			target.noRedirects = true
			ctx = asc.WithNoRedirectReads(ctx)
			requestCtx, cancel := d.Timeout(ctx)
			version, resolveErr := resolveMediaVersion(requestCtx, client, appSelector, "", versionValue, versionIDValue, normalizedPlatform, shared.VersionAndPlatformRetryCommand)
			cancel()
			if resolveErr != nil {
				return nil, screenshotVersionSelectorError(resolveErr, opts.Version)
			}
			resolvedVersionID = version.ID
		}

		localizations, listErr := fetchAllScreenshotVersionLocalizations(ctx, client, resolvedVersionID, d.Timeout)
		if listErr != nil {
			return nil, fmt.Errorf("failed to fetch version localizations: %w", listErr)
		}

		if localeValue == "" {
			target.versionID, target.localizations = resolvedVersionID, localizations
			return target, nil
		}

		for _, item := range localizations {
			if strings.EqualFold(strings.TrimSpace(item.Attributes.Locale), localeValue) {
				locID = strings.TrimSpace(item.ID)
				break
			}
		}
		if locID == "" {
			return nil, shared.WithDiagnostic(shared.NewValidationError(screenshotVersionLocalizationLocaleError(resolvedVersionID, localeValue, localizations)), shared.DiagnosticResourceNotFound, "--locale")
		}
	}

	target.localizationID, target.locale = locID, localeValue
	return target, nil
}

// screenshotVersionLocalizationLocales returns the locales configured on a
// version, sorted so diagnostics stay deterministic.
func screenshotVersionLocalizationLocales(localizations []asc.Resource[asc.AppStoreVersionLocalizationAttributes]) []string {
	locales := make([]string, 0, len(localizations))
	for _, item := range localizations {
		if locale := strings.TrimSpace(item.Attributes.Locale); locale != "" {
			locales = append(locales, locale)
		}
	}
	sort.Strings(locales)
	return locales
}

func screenshotUsageError(d *shared.Deps, message string, code shared.DiagnosticCode, parameter string) error {
	if parameter == "--device-type" {
		const hint = "Run asc screenshots sizes --all and pass the matching display type with --device-type."
		return shared.WithJSONRecoveryHint(shared.WithDiagnostic(d.UsageError(message+". "+hint), code, parameter), hint)
	}
	return shared.WithDiagnostic(d.UsageError(message), code, parameter)
}

const (
	screenshotMutationAppHint      = "Pass --app with the numeric App Store Connect app ID, set ASC_APP_ID, or configure a default app."
	screenshotMutationAppValueHint = "Pass the numeric App Store Connect app ID with --app; app names and bundle IDs are not accepted. Find it with asc apps list."
)

func screenshotUploadAppHint(replace bool) shared.JSONHint {
	if replace {
		return screenshotMutationAppHint
	}
	return "Pass --app with the app ID, bundle ID, or exact app name, or set ASC_APP_ID, together with --version or --version-id. To upload to one localization without an app ID, use --version-localization instead."
}

// screenshotUploadTargetExample is a complete command for the missing target. It
// keeps the flags that decide what the upload changes.
func screenshotUploadTargetExample(opts screenshotUploadCommandOptions) shared.JSONHint {
	var command shared.JSONHint = "asc screenshots upload --app APP_ID --version VERSION --locale LOCALE --path PATH --device-type DEVICE_TYPE"
	if opts.SkipExisting {
		command += " --skip-existing"
	}
	if opts.Replace {
		command += " --replace"
	}
	if opts.MaxScreenshots != 0 {
		command += " --max-screenshots N"
	}
	// --replace deletes screenshots, so the example previews it.
	if opts.DryRun || opts.Replace {
		command += " --dry-run"
	}
	return command
}

func screenshotUploadMissingTargetHint(opts screenshotUploadCommandOptions) shared.JSONHint {
	if opts.Replace {
		const hint = "Select an upload target with (--app APP_ID or ASC_APP_ID) and either --version-localization VERSION_LOCALIZATION_ID, --version VERSION, or --version-id VERSION_ID."
		if opts.SkipExisting {
			return hint // --skip-existing conflicts with --replace, so no command can keep both.
		}
		return hint + " For one locale, preview it with " + screenshotUploadTargetExample(opts) + "."
	}
	hint := "Select an upload target with --version-localization VERSION_LOCALIZATION_ID, or (--app APP_ID or ASC_APP_ID) with --version VERSION or --version-id VERSION_ID. For one locale, run " + screenshotUploadTargetExample(opts) + "."
	if !opts.DryRun && !opts.SkipExisting && !opts.Confirm && opts.MaxScreenshots == 0 {
		hint += " To resume a failure artifact instead (without --path), pass --resume ARTIFACT_PATH with --app APP_ID (or ASC_APP_ID), --version-localization VERSION_LOCALIZATION_ID, and --device-type DEVICE_TYPE."
	}
	return hint
}

func screenshotMutationAppUsageError(d *shared.Deps, appValue string, err error) error {
	if d.ResolveAppID(appValue) == "" {
		return shared.WithJSONRecoveryHint(screenshotUsageError(d, err.Error(), shared.DiagnosticRequiredInputMissing, "--app"), screenshotMutationAppHint)
	}
	return d.WithUsageHint(screenshotUsageError(d, err.Error(), shared.DiagnosticInvalidInput, "--app"), screenshotMutationAppValueHint)
}

func screenshotVersionWithoutLocalizationsError(versionID string) error {
	return fmt.Errorf(
		"no App Store version localizations found for version %s; create one with: asc localizations create --version %s --locale en-US",
		versionID,
		versionID,
	)
}

func screenshotVersionLocalizationLocaleError(
	versionID string,
	locale string,
	localizations []asc.Resource[asc.AppStoreVersionLocalizationAttributes],
) error {
	available := screenshotVersionLocalizationLocales(localizations)
	if len(available) == 0 {
		return screenshotVersionWithoutLocalizationsError(versionID)
	}
	return fmt.Errorf(
		"no App Store version localization found for locale %q; available locales: %s",
		locale,
		strings.Join(available, ", "),
	)
}

// fetchScreenshotListForAllLocalizations lists screenshots for every
// localization of a version, in locale order, when no --locale is selected.
func fetchScreenshotListForAllLocalizations(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	versionID string,
	localizations []asc.Resource[asc.AppStoreVersionLocalizationAttributes],
	requestContext func(context.Context) (context.Context, context.CancelFunc),
) (*asc.AppScreenshotListResult, error) {
	lists, err := fetchMediaListForAllLocalizations(d, "screenshots", versionID, localizations, func(locale, localizationID string) (asc.AppScreenshotLocalizationListResult, error) {
		result, err := fetchScreenshotList(ctx, client, localizationID, requestContext)
		if err != nil {
			return asc.AppScreenshotLocalizationListResult{}, err
		}
		return asc.AppScreenshotLocalizationListResult{Locale: locale, VersionLocalizationID: localizationID, Sets: result.Sets}, nil
	})
	if err != nil {
		return nil, err
	}
	return &asc.AppScreenshotListResult{Sets: []asc.AppScreenshotSetWithScreenshots{}, Localizations: lists}, nil
}

// fetchMediaListForAllLocalizations runs fetch for every localization of a
// version, a few at a time, and returns the results in locale order. After a
// failure no further localization is started.
func fetchMediaListForAllLocalizations[T any](
	d *shared.Deps,
	media, versionID string,
	localizations []asc.Resource[asc.AppStoreVersionLocalizationAttributes],
	fetch func(locale, localizationID string) (T, error),
) ([]T, error) {
	ordered := make([]asc.Resource[asc.AppStoreVersionLocalizationAttributes], 0, len(localizations))
	for _, item := range localizations {
		if strings.TrimSpace(item.ID) == "" {
			continue
		}
		ordered = append(ordered, item)
	}
	if len(ordered) == 0 {
		return nil, shared.WithDiagnostic(shared.NewValidationError(screenshotVersionWithoutLocalizationsError(versionID)), shared.DiagnosticResourceNotFound, "")
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return strings.TrimSpace(ordered[i].Attributes.Locale) < strings.TrimSpace(ordered[j].Attributes.Locale)
	})

	fmt.Fprintf(
		d.IO.ErrOut,
		"Note: --locale not set; listing %s across all %d localizations of App Store version %s. Pass --locale to scope the listing to one localization.\n",
		media,
		len(ordered),
		versionID,
	)

	results := make([]T, len(ordered))
	errs := make([]error, len(ordered))
	slots := make(chan struct{}, defaultScreenshotFanoutConcurrency)
	var failed atomic.Bool
	var wg sync.WaitGroup
	for i, item := range ordered {
		slots <- struct{}{}
		if failed.Load() {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			results[i], errs[i] = fetch(strings.TrimSpace(item.Attributes.Locale), strings.TrimSpace(item.ID))
			if errs[i] != nil {
				failed.Store(true)
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

func fetchAllScreenshotVersionLocalizations(
	ctx context.Context,
	client *asc.Client,
	versionID string,
	requestContext func(context.Context) (context.Context, context.CancelFunc),
) ([]asc.Resource[asc.AppStoreVersionLocalizationAttributes], error) {
	requestCtx, cancel := requestContext(ctx)
	firstPage, err := client.GetAppStoreVersionLocalizations(requestCtx, versionID, asc.Limit[asc.AppStoreVersionLocalizationsOption](200))
	cancel()
	if err != nil {
		return nil, err
	}
	if firstPage == nil {
		return nil, fmt.Errorf("empty version localization response")
	}

	expectedPath := fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionLocalizations", url.PathEscape(versionID))
	paginated, err := asc.PaginateAll(ctx, firstPage, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		nextURL, err := client.ValidateNoRedirectReadContinuation(pageCtx, nextURL, expectedPath)
		if err != nil {
			return nil, err
		}
		nextCtx, nextCancel := requestContext(pageCtx)
		nextPage, nextErr := client.GetAppStoreVersionLocalizations(nextCtx, versionID, asc.NextURL[asc.AppStoreVersionLocalizationsOption](nextURL))
		nextCancel()
		if nextErr != nil {
			return nil, nextErr
		}
		if nextPage == nil {
			return nil, fmt.Errorf("empty version localization response")
		}
		return nextPage, nil
	})
	if err != nil {
		return nil, err
	}
	allPages, ok := paginated.(*asc.AppStoreVersionLocalizationsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected version localization pagination response type")
	}
	return allPages.Data, nil
}

func fetchScreenshotList(
	ctx context.Context,
	client *asc.Client,
	localizationID string,
	requestContext func(context.Context) (context.Context, context.CancelFunc),
) (*asc.AppScreenshotListResult, error) {
	setsResp, err := client.GetAllAppScreenshotSets(ctx, localizationID, asc.WithAppScreenshotSetsIncludeScreenshots(), asc.WithAppScreenshotSetsRequestContext(requestContext))
	if err != nil {
		return nil, fmt.Errorf("failed to fetch sets: %w", err)
	}

	sets, err := client.AppScreenshotSetsWithScreenshots(ctx, setsResp, requestContext)
	if err != nil {
		return nil, err
	}
	return &asc.AppScreenshotListResult{VersionLocalizationID: localizationID, Sets: sets}, nil
}

// NewAssetsScreenshotsSizesCommand returns the screenshots sizes subcommand.
func NewAssetsScreenshotsSizesCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("sizes", flag.ExitOnError)

	displayType := fs.String("display-type", "", "Filter by screenshot display type (e.g., APP_IPHONE_65)")
	shared.BindFlagAlias(fs, "device-type", "display-type")
	all := fs.Bool("all", false, "List all supported screenshot display types")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "sizes",
		ShortUsage: "asc screenshots sizes [--display-type \"APP_IPHONE_65\" | --all]",
		ShortHelp:  "List supported screenshot display sizes.",
		LongHelp: `List supported screenshot display sizes.

By default this command focuses on common iOS submission slots:
APP_IPHONE_65 and APP_IPAD_PRO_3GEN_129.

Starting April 2027, App Store submissions of apps built with the iOS 27.1 SDK
or later also need iPhone Duo screenshots (APP_IPHONE_DUO). List its sizes with
--display-type "APP_IPHONE_DUO".

Examples:
  asc screenshots sizes
  asc screenshots sizes --all
  asc screenshots sizes --display-type "APP_IPHONE_65"
  asc screenshots sizes --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			filter := strings.TrimSpace(*displayType)
			if filter != "" && *all {
				return d.InvalidUsageError("--display-type and --all are mutually exclusive")
			}

			result := asc.ScreenshotSizesResult{}

			if filter != "" {
				normalized, err := normalizeScreenshotDisplayType(filter)
				if err != nil {
					return d.UsageErr(err)
				}
				entry, ok := asc.ScreenshotSizeEntryForDisplayType(normalized)
				if !ok {
					return fmt.Errorf("screenshots sizes: unsupported screenshot display type %q", normalized)
				}
				result.Sizes = []asc.ScreenshotSizeEntry{entry}
			} else if *all {
				result.Sizes = asc.ScreenshotSizeCatalog()
			} else {
				result.Sizes = focusedScreenshotSizeCatalog()
			}

			return d.PrintOutput(&result, *output.Output, *output.Pretty)
		},
	}
}

// NewAssetsScreenshotsUploadCommand returns the screenshots upload subcommand.
func NewAssetsScreenshotsUploadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("upload", flag.ExitOnError)

	localizationID := shared.BindResourceIDFlag(fs, "version-localization", "appStoreVersionLocalizations", "App Store version localization ID")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID env); optional with a version ID; --replace needs the numeric ID")
	version := fs.String("version", "", "App Store version ID or numeric version string for app-scoped uploads")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID for app-scoped fan-out uploads")
	platform := fs.String("platform", "", "Platform for app-scoped uploads: IOS, MAC_OS, TV_OS, VISION_OS (defaults to IOS for version strings; IDs use their actual platform)")
	locale := fs.String("locale", "", "Upload one locale in app-scoped mode (requires --app with --version or --version-id); --path then points at that locale's screenshots")
	path := fs.String("path", "", "Path to screenshot file or directory")
	deviceType := fs.String("device-type", "", "Device type (e.g., IPHONE_65, IPAD_PRO_3GEN_129, or IPHONE_DUO)")
	resume := fs.String("resume", "", "Resume a failure artifact with independently selected --app, --version-localization, and --device-type")
	skipExisting := fs.Bool("skip-existing", false, "Skip files whose MD5 checksum already exists in the target screenshot set")
	replace := fs.Bool("replace", false, "Make each target set match the sorted local files, keeping verified matches (requires --confirm)")
	confirm := fs.Bool("confirm", false, "Confirm the deletions performed by --replace (required with --replace)")
	dryRun := fs.Bool("dry-run", false, "Show what would be uploaded, skipped, or deleted without making changes")
	maxScreenshots := fs.Int("max-screenshots", 0, "Upload only the first N sorted screenshots per set; must be 10 or less")
	concurrency := fs.Int("concurrency", defaultScreenshotUploadConcurrency, "Parallel screenshot uploads in total, shared across locales in fan-out mode (1-10)")
	assetLibrary := fs.Bool("asset-library", false, "Upload to the Asset Library and place on the localization instead of using a screenshot set (requires --version-localization)")
	placementGroup := fs.String("placement-group", "", "Placement group to use with --asset-library (defaults to the group Apple publishes for --device-type)")
	pollInterval := shared.BindMediaPollIntervalFlag(fs)
	noWait := fs.Bool("no-wait", false, "Return once each file is uploaded and committed instead of waiting for App Store Connect processing; check later with asc screenshots list")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "upload",
		ShortUsage: "asc screenshots upload (--version-localization \"VERSION_LOCALIZATION_ID\" | --app \"APP_ID\" (--version \"1.2.3\" | --version-id \"VERSION_ID\") [--locale \"en-US\"]) --path \"./screenshots\" --device-type \"IPHONE_65\"",
		ShortHelp:  "Upload screenshots for one or more localizations.",
		LongHelp: `Upload screenshots for one or more localizations.

To upload a single locale, pass --app with --version (or --version-id) and
--locale; no localization ID lookup is needed:
  asc screenshots upload --app "123456789" --version "1.2.3" --locale "en-US" --path "./screenshots/en-US" --device-type "IPHONE_65"
With --locale, --path points directly at that locale's screenshot file or
directory (scanned like --version-localization uploads, not as a tree of
locale directories). The version must already have a localization for the
locale; otherwise the command fails and lists the version's locales. --replace
only affects that locale's screenshot set for --device-type. In a --path
directory, the .png, .jpg, and .jpeg files are uploaded; other files are skipped
with a warning on stderr, except a source with the name of a screenshot, such as
01-home.html beside 01-home.png.

Without --locale, --app with --version/--version-id fans out one run across
locale directories under --path. In fan-out mode, the immediate children of
--path must be locale directories. Each locale subtree is scanned recursively,
and only files matching --device-type are uploaded. This supports layouts like
./screenshots/en-US/iphone/*.png, or ./screenshots/iphone/en-US/*.png when
--path points to ./screenshots/iphone.

With a version ID (--version-id, or --version given an ID), --app may be
omitted unless --replace is set; the app is read from the version.

App-scoped uploads, with or without --locale, print the fan-out result
(appId, version, versionId, platform, displayType, and one "localizations"
entry per uploaded locale). --version-localization uploads print the
single-localization result.

--version-localization uploads one localization by its App Store version
localization resource ID, shown in the ID column of:
  asc localizations list --app "APP_ID" --version "1.2.3" --locale "en-US"
It is not the locale code such as en-US. With --app, the command first checks
that the localization belongs to that app.

Before reserving anything, including with --dry-run, screenshot-set uploads run
the same local checks as asc screenshots validate and stop on any error. Files
are uploaded only when every file passes. Without --no-wait the command exits
zero only when every file is COMPLETE in App Store Connect or skipped; otherwise
it exits non-zero, prints the receipt, and writes a failure artifact for --resume.

A file whose picture is already COMPLETE in the target set is skipped and named
on stderr; it keeps its place. To upload a second copy on purpose, add
--skip-existing=false. --skip-existing also skips pictures still in processing,
waits for a source checksum that is still missing, and puts the set into file
order.

Files are uploaded in name order. Numbers in names count as numbers, so 2.png
comes before 10.png.

--replace makes each target set match the sorted local files. It retains COMPLETE
screenshots with matching source checksums, deletes only unwanted screenshots,
uploads missing files, and verifies their order. A repeated successful run makes
no changes. New files are uploaded before old screenshots are deleted, so a failed
upload leaves the old ones in place; a set without enough free places loses only
as many as the new files need first. A COMPLETE screenshot without a source checksum matches no local file
and is deleted. Other unfinished or unverifiable remote assets are refused.
Deletions require --confirm; --replace --dry-run previews the changes without it.
asc screenshots download keeps a local copy of the current screenshots first.
Replacement requires an independently selected canonical numeric app ID (--app,
ASC_APP_ID, or the configured default); names and bundle IDs are not accepted.
Starting in 7.6.0, update a 7.5.0 bare --resume ARTIFACT invocation when upgrading
the CLI. Version 7.5.0 rejects the new target flags. After a partial failure,
--resume requires an independently selected canonical
numeric app ID (--app, ASC_APP_ID, or the configured default), plus explicit
--version-localization and --device-type. It verifies ownership, live set membership,
and source checksums before non-destructive recovery. It never authorizes screenshot deletion.
For an append upload, inspect stuck reservations and preview missing files with
--skip-existing --dry-run before retrying with --skip-existing.
For a replacement, pending deletions or cleanup require a fresh targeted --replace --dry-run,
then a separately authorized --replace --confirm for that exact app, localization,
and device. COMPLETE matching upload survivors are retained.
Legacy replacement receipts must identify the localization, device, and set; an
unfinished upload also needs its complete source file list. Restore missing source
files or inspect the set before starting a new replacement when this cannot be
verified. Legacy order-only retries do not need the source files.
New remote screenshots require a new replacement.
Like asc screenshots delete, --replace keeps each
deleted screenshot's Asset Library image, under the same ID as the
"would-delete" assetId. Delete a leftover image that nothing else places with
asc asset-library images delete --id ASSET_ID --confirm, or remove the old
screenshots first with asc screenshots delete --prune-library.

--device-type IPHONE_DUO uploads iPhone Duo screenshots like any other device
type, in every mode above, including --locale and --replace. App Store Connect
keeps them in an APP_IPHONE_DUO screenshot set, so --asset-library is not
needed for Duo.

--asset-library uses Apple's Asset Library instead of the deprecated screenshot
sets; screenshot sets stay the default. It requires --version-localization.
Sorted files are validated, uploaded one at a time, placed in the placement
group Apple publishes for --device-type, then ordered after the group's existing
placements. Existing placements are kept. If upload or placement fails, the
command exits non-zero and prints a receipt with each file's asset and placement
ID. Nothing is deleted automatically; inspect the placements before retrying.
Use --dry-run to see the library, group and capacity without changing anything.

--no-wait returns once each file is uploaded and committed (UPLOAD_COMPLETE)
instead of polling every file until App Store Connect finishes processing it.
Each file still gets one state check, so a delivery that has already FAILED is
reported. Processing polls cost App Store Connect requests from the key's
hourly limit; large multi-locale uploads can exhaust it and stall on 429s.
Check the final state later with asc screenshots list. --no-wait cannot be
combined with --asset-library.

Only one asc upload runs at a time on a machine. While another screenshots or
video-previews upload is running, this command waits up to 30 minutes before
it sends any request; ASC_UPLOAD_LOCK=0 skips the wait.

Examples:
  asc screenshots upload --app "123456789" --version "1.2.3" --locale "en-US" --path "./screenshots/en-US" --device-type "IPHONE_65"
  asc screenshots upload --app "123456789" --version "1.2.3" --locale "en-US" --path "./screenshots/duo" --device-type "IPHONE_DUO" --replace --confirm
  asc screenshots upload --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots/duo" --device-type "IPHONE_DUO" --asset-library --dry-run
  asc screenshots upload --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots/duo" --device-type "IPHONE_DUO" --asset-library
  asc screenshots upload --app "123456789" --version "1.2.3" --locale "en-US" --path "./screenshots/en-US" --device-type "IPHONE_65" --replace --confirm
  asc screenshots upload --app "123456789" --version "VERSION_ID" --locale "de-DE" --path "./screenshots/de-DE" --device-type "IPHONE_65" --dry-run
  asc screenshots upload --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots" --device-type "IPHONE_65"
  asc screenshots upload --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots" --device-type "IPHONE_65" --skip-existing
  asc screenshots upload --app "123456789" --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots" --device-type "IPHONE_65" --replace --confirm
  asc screenshots upload --app "123456789" --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots" --device-type "IPHONE_65" --replace --dry-run
  asc screenshots upload --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots" --device-type "IPHONE_65" --max-screenshots 10
  asc screenshots upload --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots" --device-type "IPHONE_65" --skip-existing --dry-run
  asc screenshots upload --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots" --device-type "IPAD_PRO_3GEN_129"
  asc screenshots upload --version-localization "VERSION_LOCALIZATION_ID" --path "./screenshots/en-US.png" --device-type "IPHONE_65"
  asc screenshots upload --app "123456789" --version "1.2.3" --path "./screenshots" --device-type "IPHONE_65"
  asc screenshots upload --app "123456789" --version "VERSION_ID" --path "./screenshots/ipad" --device-type "IPAD_PRO_3GEN_129" --dry-run
  asc screenshots upload --app "123456789" --version "1.2.3" --path "./screenshots" --device-type "IPHONE_65" --replace --confirm --no-wait
  asc screenshots upload --resume ".asc/reports/screenshots-upload/failures-123.json" --app "123456789" --version-localization "LOCALIZATION_ID" --device-type "IPHONE_65"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			ctx, pollErr := pollInterval.ApplyWith(ctx, d)
			if pollErr != nil {
				return pollErr
			}
			if *concurrency < 1 || *concurrency > maxScreenshotUploadConcurrency {
				return screenshotUsageError(d, fmt.Sprintf("screenshots upload: --concurrency must be between 1 and %d", maxScreenshotUploadConcurrency), shared.DiagnosticInvalidInput, "--concurrency")
			}
			if *assetLibrary && shared.FlagProvided(fs, "concurrency") {
				return screenshotUsageError(d, "--asset-library cannot be combined with --concurrency; library uploads run one at a time to keep file order", shared.DiagnosticConflictingInput, "--asset-library")
			}
			if *assetLibrary && *noWait {
				return screenshotUsageError(d, "--asset-library cannot be combined with --no-wait; library uploads wait for processing before placing each file", shared.DiagnosticConflictingInput, "--asset-library")
			}
			ctx = withScreenshotUploadConcurrency(ctx, *concurrency)
			ctx = withScreenshotNoWait(ctx, *noWait)
			ctx = context.WithValue(ctx, versionLocalizationFlagKey{}, strings.TrimSpace(*localizationID) != "")
			resumePath := strings.TrimSpace(*resume)
			if resumePath != "" {
				if *assetLibrary || strings.TrimSpace(*placementGroup) != "" {
					return screenshotUsageError(d, "--resume cannot be combined with --asset-library or --placement-group", shared.DiagnosticConflictingInput, "--resume")
				}
				if strings.TrimSpace(*locale) != "" {
					return screenshotUsageError(d, "--resume cannot be combined with --locale; the failure artifact already records the localization", shared.DiagnosticConflictingInput, "--resume")
				}
				if strings.TrimSpace(*version) != "" ||
					strings.TrimSpace(*versionID) != "" ||
					strings.TrimSpace(*platform) != "" ||
					strings.TrimSpace(*path) != "" {
					return screenshotUsageError(d, "--resume cannot be combined with --version, --version-id, --platform, or --path", shared.DiagnosticConflictingInput, "--resume")
				}
				if *skipExisting || *replace || *confirm || *dryRun || *maxScreenshots != 0 {
					return screenshotUsageError(d, "--resume cannot be combined with --skip-existing, --replace, --confirm, --dry-run, or --max-screenshots", shared.DiagnosticConflictingInput, "--resume")
				}

				resumeAppID, err := screenshotMutationAppID(d, *appID, "--resume")
				if err != nil {
					return screenshotMutationAppUsageError(d, *appID, err)
				}
				if strings.TrimSpace(*localizationID) == "" || strings.TrimSpace(*deviceType) == "" {
					missing := "--device-type"
					if strings.TrimSpace(*localizationID) == "" {
						missing = "--version-localization"
					}
					return screenshotUsageError(d, "--resume requires independently selected --version-localization and --device-type", shared.DiagnosticRequiredInputMissing, missing)
				}
				resumeDisplayType, err := normalizeScreenshotDisplayType(strings.TrimSpace(*deviceType))
				if err != nil {
					return screenshotUsageError(d, err.Error(), shared.DiagnosticInvalidInput, "--device-type")
				}
				target := screenshotResumeTarget{
					AppID: resumeAppID, LocalizationID: strings.TrimSpace(*localizationID),
					DisplayType: asc.CanonicalScreenshotDisplayTypeForAPI(resumeDisplayType),
				}

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("screenshots upload: %w", err)
				}

				defer client.CloseUploadConnections()

				result, err := resumeAppScreenshotUpload(ctx, d, client, resumePath, target, acquireAssetUploadLock(d))
				if hasAppScreenshotUploadResultOutput(result) {
					if printErr := d.PrintOutput(&result, *output.Output, *output.Pretty); printErr != nil {
						return printErr
					}
				}
				return err
			}

			// Without a locale the upload covers every locale directory in --path.
			if strings.TrimSpace(*locale) == "" {
				if err := d.RejectBlankFlags(fs, "locale", "version-localization"); err != nil {
					return err
				}
			}
			result, err := executeScreenshotUploadCommand(ctx, d, screenshotUploadCommandOptions{
				VersionLocalizationID: *localizationID,
				AppID:                 *appID,
				Version:               *version,
				VersionID:             *versionID,
				Platform:              *platform,
				Locale:                *locale,
				Path:                  *path,
				DeviceType:            *deviceType,
				SkipExisting:          *skipExisting,
				UploadCopies:          shared.FlagProvided(fs, "skip-existing") && !*skipExisting,
				Replace:               *replace,
				Confirm:               *confirm,
				DryRun:                *dryRun,
				MaxScreenshots:        *maxScreenshots,
				AssetLibrary:          *assetLibrary,
				PlacementGroup:        strings.TrimSpace(*placementGroup),
			}, screenshotUploadDependencies{
				ExecuteUpload:     executeAppScreenshotUpload,
				AcquireUploadLock: acquireAssetUploadLock(d),
			})
			if result != nil {
				shouldPrint := err == nil
				switch typed := result.(type) {
				case *asc.AppScreenshotUploadResult:
					if hasAppScreenshotUploadResultOutput(*typed) {
						shouldPrint = true
					}
				case *asc.AppScreenshotFanoutUploadResult:
					if hasAppScreenshotFanoutUploadResultOutput(*typed) {
						shouldPrint = true
					}
				case *asc.AssetLibraryLocalizationUploadResult:
					shouldPrint = true
				}
				if shouldPrint {
					if printErr := d.PrintOutput(result, *output.Output, *output.Pretty); printErr != nil {
						return printErr
					}
				}
			}
			if err != nil {
				if errors.Is(err, flag.ErrHelp) {
					return err
				}
				if locID := strings.TrimSpace(*localizationID); locID != "" && !*assetLibrary && isScreenshotStateError(err, *replace) {
					if client, clientErr := d.Client(); clientErr == nil {
						requestCtx, cancel := d.Timeout(ctx)
						defer cancel()
						err = explainScreenshotUploadVersion(requestCtx, d, client, locID, err)
					}
				}
				return fmt.Errorf("screenshots upload: %w", err)
			}
			return nil
		},
	}
}

// isScreenshotStateError reports an App Store Connect 409 or, for a
// replacement, a screenshot state it could not work with. A version that is not
// editable can explain both.
func isScreenshotStateError(err error, replace bool) bool {
	if errors.Is(err, asc.ErrConflict) {
		return true
	}
	if !replace {
		return false
	}
	diagnostic, ok := shared.DiagnosticFromError(err)
	return ok && (diagnostic.Code == shared.DiagnosticStateNotReady || diagnostic.Code == shared.DiagnosticResourceConflict)
}

// explainScreenshotUploadVersion adds the owning version to an upload error. An
// upload that left a receipt has printed its error already, so the version then
// gets a line of its own.
func explainScreenshotUploadVersion(ctx context.Context, d *shared.Deps, client *asc.Client, localizationID string, err error) error {
	explained := withScreenshotVersionFacts(ctx, client, "Localization "+localizationID, localizationID, err)
	_, hintedBefore := errors.AsType[*shared.HintedError](err)
	if hinted, ok := errors.AsType[*shared.HintedError](explained); ok && !hintedBefore && shared.IsPrintedToStderr(err) {
		lines := strings.Split(hinted.Hint, "\n")
		for index := range lines {
			lines[index] = shared.SanitizeTerminal(lines[index])
		}
		fmt.Fprintln(d.IO.ErrOut, "Hint: "+strings.Join(lines, "\n")+"\nA resume keeps this localization; for another one, start a new upload without --resume.")
	}
	return explained
}

func executeScreenshotUploadCommand(ctx context.Context, d *shared.Deps, opts screenshotUploadCommandOptions, deps screenshotUploadDependencies) (any, error) {
	deps.ExecuteUpload = resolveScreenshotUploadExecutor(deps.ExecuteUpload, deps.UploadScreenshot)
	lockUploads := func() (func(), error) {
		if opts.DryRun || deps.AcquireUploadLock == nil {
			return func() {}, nil
		}
		return deps.AcquireUploadLock(ctx)
	}

	locID := strings.TrimSpace(opts.VersionLocalizationID)
	appFlagValue := strings.TrimSpace(opts.AppID)
	appSelector := d.ResolveAppSelector(appFlagValue)
	versionValue := strings.TrimSpace(opts.Version)
	versionIDValue := strings.TrimSpace(opts.VersionID)
	platformValue := strings.TrimSpace(opts.Platform)
	localeValue := strings.TrimSpace(opts.Locale)
	appModeRequested := appFlagValue != "" || versionValue != "" || versionIDValue != "" || platformValue != "" ||
		(localeValue != "" && strings.TrimSpace(appSelector.Value) != "")

	if err := validateLibraryUploadFlags(d, opts.AssetLibrary, opts.PlacementGroup, opts.SkipExisting, opts.Replace); err != nil {
		return nil, err
	}
	if opts.AssetLibrary && locID == "" {
		return nil, screenshotUsageError(d, "--asset-library requires --version-localization", shared.DiagnosticRequiredInputMissing, "--version-localization")
	}

	if localeValue != "" {
		if locID != "" {
			var hint shared.JSONHint = "--locale cannot be combined with --version-localization; --version-localization already selects one localization. Omit --locale, or replace --version-localization with --app and either --version or --version-id."
			if opts.AssetLibrary {
				hint = "--locale cannot be combined with --version-localization; --version-localization already selects one localization, and --asset-library requires --version-localization. Omit --locale."
			}
			return nil, shared.WithJSONRecoveryHint(screenshotUsageError(d, string(hint), shared.DiagnosticConflictingInput, "--locale"), hint)
		}
		if !appModeRequested {
			return nil, shared.WithJSONRecoveryHint(screenshotUsageError(d, "--locale requires --app with --version or --version-id (or set ASC_APP_ID)", shared.DiagnosticRequiredInputMissing, "--app"), screenshotUploadAppHint(opts.Replace))
		}
		if strings.Contains(localeValue, ",") {
			const hint = "--locale accepts exactly one locale; to upload several locales, omit --locale and point --path at a directory of locale subdirectories"
			return nil, shared.WithJSONRecoveryHint(screenshotUsageError(d, hint, shared.DiagnosticInvalidInput, "--locale"), hint)
		}
		canonicalLocale, err := shared.CanonicalizeAppStoreLocalizationLocale(localeValue)
		if err != nil {
			return nil, d.WithUsageHint(screenshotUsageError(d, fmt.Sprintf("--locale: %v", err), shared.DiagnosticInvalidInput, "--locale"), "Pass one App Store localization code with --locale, for example en-US.")
		}
		localeValue = canonicalLocale
	}

	if locID == "" {
		if !appModeRequested {
			hint := screenshotUploadMissingTargetHint(opts)
			var message shared.JSONHint = "choose an upload mode: --version-localization VERSION_LOCALIZATION_ID; (--app APP_ID or ASC_APP_ID) with --version VERSION or --version-id VERSION_ID; or --resume ARTIFACT_PATH"
			if opts.Replace || opts.DryRun || opts.SkipExisting || opts.Confirm || opts.MaxScreenshots != 0 {
				message = hint
			}
			fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
			if message == hint {
				return nil, shared.WithJSONRecoveryHint(shared.MissingRequiredUsageError(""), hint)
			}
			return nil, d.WithUsageHint(shared.MissingRequiredUsageError(""), hint)
		}
	} else if appModeRequested && (appFlagValue == "" || versionValue != "" || versionIDValue != "" || platformValue != "") {
		parameter := screenshotLocalizationConflictParameter(versionValue, versionIDValue, platformValue, localeValue)
		var hint shared.JSONHint = "With --version-localization, omit --version, --version-id and --platform; --app is optional and must be the app of the localization."
		if opts.Replace {
			hint = "With --version-localization and --replace, keep --app and omit --version, --version-id and --platform."
		}
		hint += " To select by version instead, replace --version-localization with --app and either --version or --version-id."
		return nil, shared.WithJSONRecoveryHint(screenshotUsageError(d, string(hint), shared.DiagnosticConflictingInput, parameter), hint)
	}

	var err error
	if locID == "" {
		versionValue, versionIDValue, err = selectMediaVersion(d, strings.TrimSpace(appSelector.Value), versionValue, versionIDValue, opts.Replace, screenshotUploadAppHint(opts.Replace))
		if err != nil {
			return nil, err
		}
	}

	pathValue := strings.TrimSpace(opts.Path)
	if pathValue == "" {
		return nil, d.RequiredFlag("--path")
	}
	deviceValue := strings.TrimSpace(opts.DeviceType)
	if deviceValue == "" {
		return nil, screenshotUsageError(d, "--device-type is required", shared.DiagnosticRequiredInputMissing, "--device-type")
	}
	if opts.SkipExisting && opts.Replace {
		return nil, mediaUploadModeConflict(d)
	}
	if opts.Replace && !opts.DryRun && !opts.Confirm {
		fmt.Fprintln(d.IO.ErrOut, "Error: --confirm is required to delete existing screenshots with --replace")
		return nil, d.WithUsageHint(shared.MissingRequiredUsageError("--confirm"), "--replace deletes screenshots in the target set that are not in --path. Preview the changes with --replace --dry-run, then rerun with --replace --confirm.")
	}
	if opts.Replace {
		appFlagValue, err = screenshotMutationAppID(d, appFlagValue, "--replace")
		if err != nil {
			return nil, screenshotMutationAppUsageError(d, strings.TrimSpace(opts.AppID), err)
		}
		ctx = asc.WithNoRedirectReads(ctx)
	}
	if opts.Confirm && !opts.Replace {
		return nil, d.WithUsageHint(screenshotUsageError(d, "--confirm only applies to --replace", shared.DiagnosticInvalidInput, "--confirm"), "Remove --confirm to append the files, or add --replace to make the set match --path.")
	}
	if opts.MaxScreenshots < 0 {
		return nil, screenshotUsageError(d, "--max-screenshots must be zero or greater", shared.DiagnosticInvalidInput, "--max-screenshots")
	}
	if opts.MaxScreenshots > appScreenshotSetMaxScreenshots {
		return nil, screenshotUsageError(d, fmt.Sprintf("--max-screenshots cannot exceed %d; App Store screenshot sets allow at most %d images", appScreenshotSetMaxScreenshots, appScreenshotSetMaxScreenshots), shared.DiagnosticInvalidInput, "--max-screenshots")
	}

	displayType, err := normalizeScreenshotDisplayType(deviceValue)
	if err != nil {
		return nil, screenshotUsageError(d, err.Error(), shared.DiagnosticInvalidInput, "--device-type")
	}
	apiDisplayType := asc.CanonicalScreenshotDisplayTypeForAPI(displayType)
	warnSupersededDisplayType(d, displayType)
	if apiDisplayType != displayType && !opts.AssetLibrary {
		fmt.Fprintf(d.IO.ErrOut, "Note: --device-type %s uploads to the %s screenshot set; App Store Connect has no separate %s set and stores those screenshots there.\n", deviceValue, apiDisplayType, displayType)
	}

	if locID != "" {
		files, skipped, err := collectScreenshotUploadFiles(d.OSPath(pathValue), opts.MaxScreenshots)
		if err != nil {
			return nil, mediaPathValidationError(err)
		}
		warnSkippedScreenshotFiles(d.IO.ErrOut, pathValue, skipped)
		if !opts.AssetLibrary {
			if err := validateScreenshotDimensions(files, apiDisplayType); err != nil {
				return nil, mediaPathValidationError(err)
			}
		}
		client, err := d.Client()
		if err != nil {
			return nil, err
		}
		defer client.CloseUploadConnections()
		release, err := lockUploads()
		if err != nil {
			return nil, err
		}
		defer release()
		// A replacement checks the app itself, before every deletion.
		if appFlagValue != "" && !opts.Replace {
			if err := verifySelectedLocalizationApp(ctx, d, client, appSelector.Value, locID); err != nil {
				return nil, err
			}
		}

		if opts.AssetLibrary {
			placementType := "APP_SCREENSHOT"
			if strings.HasPrefix(apiDisplayType, "IMESSAGE_") {
				placementType = "IMESSAGE_APP_SCREENSHOT"
			}
			result, err := assetlibrary.UploadToLocalizationWith(ctx, d, client, assetlibrary.LocalizationUpload{
				Command: "screenshots upload", LocalizationID: locID, PlacementType: placementType, Slot: apiDisplayType,
				PlacementGroup: opts.PlacementGroup, Files: files, DryRun: opts.DryRun,
			})
			if result == nil {
				return nil, err
			}
			return result, err
		}

		result, err := deps.ExecuteUpload(ctx, screenshotUploadConfig[asc.AppScreenshotUploadResult]{
			Deps:           d,
			Client:         client,
			AppID:          appFlagValue,
			LocalizationID: locID,
			DisplayType:    apiDisplayType,
			RootPath:       d.OSPath(pathValue),
			Files:          files,
			SkipExisting:   opts.SkipExisting,
			SkipFinished:   !opts.UploadCopies,
			Replace:        opts.Replace,
			DryRun:         opts.DryRun,
			MaxScreenshots: opts.MaxScreenshots,
			RequestContext: d.Timeout,
			UploadContext:  assetUploadContext(d),
			Access:         appStoreVersionScreenshotSetAccess,
		}, "")
		return &result, err
	}

	normalizedPlatform, err := resolveAppScopedScreenshotPlatform(versionValue, platformValue)
	if err != nil {
		return nil, d.UsageErr(err)
	}

	var localeAssets []screenshotLocaleAssetFiles
	if localeValue != "" {
		// With --locale, --path holds that locale's screenshots directly and is
		// scanned like --version-localization uploads, not as a fan-out tree.
		files, skipped, err := collectScreenshotUploadFiles(d.OSPath(pathValue), opts.MaxScreenshots)
		if err != nil {
			return nil, mediaPathValidationError(err)
		}
		warnSkippedScreenshotFiles(d.IO.ErrOut, pathValue, skipped)
		localeAssets = []screenshotLocaleAssetFiles{{Locale: localeValue, Files: files}}
	} else {
		localeAssets, err = collectLocaleAssetFilesWithLimit(d.OSPath(pathValue), apiDisplayType, opts.MaxScreenshots)
		if err != nil {
			return nil, mediaPathValidationError(err)
		}
		localeAssets, err = limitScreenshotFanoutUploadFiles(localeAssets, opts.MaxScreenshots)
		if err != nil {
			return nil, shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--path")
		}
	}
	if err := validateScreenshotFanoutAssets(localeAssets, apiDisplayType); err != nil {
		return nil, mediaPathValidationError(err)
	}

	client, err := d.Client()
	if err != nil {
		return nil, err
	}

	defer client.CloseUploadConnections()
	release, err := lockUploads()
	if err != nil {
		return nil, err
	}
	defer release()

	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	replaceAppID := ""
	if opts.Replace {
		replaceAppID = appFlagValue
	}
	target, err := resolveMediaVersion(requestCtx, client, appSelector, replaceAppID, versionValue, versionIDValue, normalizedPlatform, nil)
	if err != nil {
		return nil, screenshotVersionSelectorError(err, opts.Version)
	}

	result, err := uploadScreenshotsFanout(ctx, screenshotUploadFanoutConfig{
		Deps:                  d,
		Client:                client,
		AppID:                 target.AppID,
		Version:               target.Version,
		VersionID:             target.ID,
		Platform:              target.Platform,
		RootPath:              d.OSPath(pathValue),
		LocaleAssets:          localeAssets,
		LocaleAssetsCanonical: true,
		SingleLocale:          localeValue != "",
		DisplayType:           apiDisplayType,
		SkipExisting:          opts.SkipExisting,
		SkipFinished:          !opts.UploadCopies,
		Replace:               opts.Replace,
		DryRun:                opts.DryRun,
		MaxScreenshots:        opts.MaxScreenshots,
		RequestContext:        d.Timeout,
		UploadScreenshot:      deps.UploadScreenshot,
		ExecuteUpload:         deps.ExecuteUpload,
	})
	if err != nil {
		return &result, err
	}
	return &result, nil
}
