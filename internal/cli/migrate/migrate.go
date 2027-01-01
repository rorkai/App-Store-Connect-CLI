package migrate

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/storeassets"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// NewMigrateCommand returns the migrate command with subcommands.
func NewMigrateCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "migrate",
		ShortUsage: "asc migrate <subcommand> [flags]",
		ShortHelp:  "Migrate metadata from/to fastlane format.",
		LongHelp: `Migrate metadata from/to fastlane directory structure.

This enables transitioning from fastlane's deliver tool to asc.

App Preview validation requires ffprobe on PATH (provided by FFmpeg).
Headers must be PNG at 1800 x 1200; previews are checked for size, dimensions, and duration.

Examples:
  asc migrate import --app "APP_ID" --version-id "VERSION_ID" --fastlane-dir ./fastlane --confirm
  asc migrate export --app "APP_ID" --version-id "VERSION_ID" --output-dir ./fastlane`,
	},
		newMigrateImportCommand(d),
		newMigrateExportCommand(d),
		newMigrateValidateCommand(d),
		newMigrateMetadataCommand(d),
	)
}

// newMigrateImportCommand returns the migrate import subcommand.
func newMigrateImportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("migrate import", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (required unless Deliverfile app_version + platform)")
	fastlaneDir := fs.String("fastlane-dir", "", "Path to fastlane directory (optional)")
	dryRun := fs.Bool("dry-run", false, "Preview changes without uploading")
	checkRemote := fs.Bool("check-remote", false, "Compare remote store assets during a dry run (requires --dry-run)")
	confirm := fs.Bool("confirm", false, "Confirm uploading the imported metadata, screenshots, and assets (required unless --dry-run)")
	skipScreenshots := fs.Bool("skip-screenshots", false, "Skip screenshot discovery and upload")
	skipAppClip := fs.Bool("skip-app-clip", false, "Skip App Clip metadata and header images")
	skipPreviews := fs.Bool("skip-previews", false, "Skip App Preview videos")
	allowExternalMetadata := fs.Bool("allow-external-metadata", false, "Trust Deliverfile metadata paths and symlinks outside the selected Fastlane directory")
	allowExternalScreenshots := fs.Bool("allow-external-screenshots", false, "Trust Deliverfile screenshot paths and symlinks outside the selected Fastlane directory")
	allowSymlinkedDeliverfile := fs.Bool("allow-symlinked-deliverfile", false, "Trust and follow a symlinked Deliverfile")
	includeSensitive := shared.BindIncludeSensitiveFlag(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "import",
		ShortUsage: "asc migrate import [flags]",
		ShortHelp:  "Import metadata from fastlane directory structure.",
		LongHelp: `Import metadata from fastlane directory structure.

Reads from Deliver-style structure using --fastlane-dir, Deliverfile values,
or conventional metadata/ and screenshots/ directories:
  fastlane/
  ├── Deliverfile
  ├── metadata/
  │   ├── en-US/
  │   │   ├── name.txt            (App Info)
  │   │   ├── subtitle.txt        (App Info)
  │   │   ├── privacy_url.txt     (App Info)
  │   │   ├── description.txt     (Version)
  │   │   ├── keywords.txt        (Version)
  │   │   ├── release_notes.txt   (Version)
  │   │   ├── promotional_text.txt (Version)
  │   │   ├── support_url.txt     (Version)
  │   │   ├── marketing_url.txt   (Version)
  │   │   └── app_clip/
  │   │       ├── subtitle.txt
  │   │       └── header_image.png
  │   ├── review_information/
  │   │   ├── first_name.txt
  │   │   ├── last_name.txt
  │   │   ├── email_address.txt
  │   │   ├── phone_number.txt
  │   │   ├── demo_user.txt
  │   │   ├── demo_password.txt
  │   │   ├── demo_required.txt
  │   │   └── notes.txt
  │   └── app_clip/action.txt
  ├── app_previews/
  │   └── en-US/
  │       └── iphone_65/
  │           ├── preview.mp4
  │           └── preview.poster_frame.txt
  ├── screenshots/
  │   ├── en-US/
  │   │   ├── iphone_65_1.png
  │   │   └── ...

metadata/copyright.txt sets the version's copyright; an empty file is skipped.
The category files directly in metadata/ and a locale or default folder's
apple_tv_privacy_policy.txt are not imported; non-empty ones are listed in
skipped with the asc command that sets each value.

App Preview validation requires ffprobe on PATH (provided by FFmpeg).
Headers must be PNG at 1800 x 1200; previews must be 15-30 seconds.
Shared metadata/default values are retained in the defaults receipt.
Offline previews do not guess target languages. Remote previews and imports
apply those values to existing version and App Info locales; locale-specific
values take precedence.

By default, dry-run lists local inputs without comparing remote assets.
Add --check-remote to read remote store assets and plan their changes without writes.
This requires authentication and may download delivered media for comparison.

Examples:
  asc migrate import --app "APP_ID" --version-id "VERSION_ID" --fastlane-dir ./fastlane --confirm
  asc migrate import --app "APP_ID" --version-id "VERSION_ID" --fastlane-dir ./fastlane --dry-run
  asc migrate import --app "APP_ID" --version-id "VERSION_ID" --fastlane-dir ./fastlane --dry-run --check-remote
  asc migrate import --app "APP_ID" --version-id "VERSION_ID" --fastlane-dir ./fastlane --skip-screenshots --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if *checkRemote && !*dryRun {
				const message = "--check-remote requires --dry-run"
				fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
				return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message)
			}

			// A fastlane directory turns into localization updates, review
			// information changes, and screenshot uploads, so the same apply
			// decision the other file-driven importers require is enforced
			// here before the directory is even read.
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}

			workDir, err := d.Getwd()
			if err != nil {
				return fmt.Errorf("migrate import: %w", err)
			}
			// An omitted --fastlane-dir stays empty so the layout is discovered.
			fastlaneDirValue := *fastlaneDir
			if strings.TrimSpace(fastlaneDirValue) != "" {
				fastlaneDirValue = d.OSPath(fastlaneDirValue)
			}

			inputs, skipped, err := resolveImportInputs(importInputOptions{
				WorkDir:                   workDir,
				FastlaneDir:               fastlaneDirValue,
				SkipScreenshots:           *skipScreenshots,
				AllowExternalMetadata:     *allowExternalMetadata,
				AllowExternalScreenshots:  *allowExternalScreenshots,
				AllowSymlinkedDeliverfile: *allowSymlinkedDeliverfile,
			})
			if err != nil {
				return localInputError("migrate import", err)
			}

			metadataDir := inputs.MetadataDir
			screenshotsDir := inputs.ScreenshotsDir
			if inputs.DeliverfileConfig.SkipMetadata && metadataDir != "" {
				skipped = append(skipped, SkippedItem{
					Path:   metadataDir,
					Reason: "skip_metadata in Deliverfile",
				})
				metadataDir = ""
			}
			if inputs.DeliverfileConfig.SkipScreenshots && screenshotsDir != "" {
				skipped = append(skipped, SkippedItem{
					Path:   screenshotsDir,
					Reason: "skip_screenshots in Deliverfile",
				})
				screenshotsDir = ""
			}
			if *skipScreenshots && screenshotsDir != "" {
				skipped = append(skipped, SkippedItem{
					Path:   screenshotsDir,
					Reason: "skipped by --skip-screenshots",
				})
				screenshotsDir = ""
			}

			var defaults *ImportMetadataDefaults
			var localizations []FastlaneLocalization
			var appInfoLocs []AppInfoFastlaneLocalization
			var reviewInfo *ReviewInformation
			var copyright string
			if metadataDir != "" {
				localeDirs, metadataSkipped, err := scanFastlaneMetadataLocaleDirs(d, metadataDir)
				if err != nil {
					return localInputError("migrate import", err)
				}
				localeDirs = appendDefaultTemplateDir(localeDirs)

				localizations, err = readFastlaneMetadataFromLocaleDirs(d, metadataDir, localeDirs)
				if err != nil {
					return localInputError("migrate import", err)
				}
				appInfoLocs, err = readFastlaneAppInfoMetadataFromLocaleDirs(d, metadataDir, localeDirs)
				if err != nil {
					return localInputError("migrate import", err)
				}

				defaults = &ImportMetadataDefaults{}
				for i, value := range localizations {
					if value.Locale == defaultMetadataDirName {
						if countNonEmptyFields(value) > 0 {
							prepared, err := prepareVersionLocalizations(localizations[i : i+1])
							if err != nil {
								return err
							}
							defaults.version = prepared[0]
							defaults.version.attributes.Locale = ""
							defaults.Version = &defaults.version.attributes
						}
						localizations = slices.Delete(localizations, i, i+1)
						break
					}
				}
				for i, value := range appInfoLocs {
					if value.Locale == defaultMetadataDirName {
						prepared, err := prepareAppInfoLocalizationAttributes(appInfoLocs[i : i+1])
						if err != nil {
							return err
						}
						defaults.appInfo = prepared[0]
						defaults.appInfo.attributes.Locale = ""
						defaults.AppInfo = &defaults.appInfo.attributes
						appInfoLocs = slices.Delete(appInfoLocs, i, i+1)
						break
					}
				}
				if defaults.Version == nil && defaults.AppInfo == nil {
					defaults = nil
				} else {
					metadataSkipped = slices.DeleteFunc(metadataSkipped, func(item SkippedItem) bool { return item.Path == filepath.Join(metadataDir, defaultMetadataDirName) })
				}
				skipped = append(skipped, metadataSkipped...)

				reviewInfo, err = readFastlaneReviewInformation(d, metadataDir)
				if err != nil {
					return localInputError("migrate import", err)
				}

				var copyrightSkipped []SkippedItem
				copyright, copyrightSkipped, err = readCopyrightFile(d, metadataDir)
				if err != nil {
					return localInputError("migrate import", err)
				}
				skipped = append(skipped, copyrightSkipped...)
			}
			var appClip *AppClipLayout
			if metadataDir != "" && !*skipAppClip {
				layout, present, err := readAppClipLayout(metadataDir)
				if err != nil {
					return localInputError("migrate import", err)
				}
				if present {
					appClip = &layout
					defer appClip.Close()
				}
			}
			var previews []PreviewLayout
			fastlaneRoot := strings.TrimSpace(*fastlaneDir)
			if fastlaneRoot == "" {
				fastlaneRoot = workDir
				if inputs.DeliverfilePath != "" {
					fastlaneRoot = filepath.Dir(inputs.DeliverfilePath)
				}
			} else {
				fastlaneRoot = d.OSPath(fastlaneRoot)
			}
			if !*skipPreviews {
				previews, err = readPreviewLayout(fastlaneRoot)
				if err != nil {
					return localInputError("migrate import", err)
				}
				outsideDevice, err := storeassets.PreviewsOutsideDeviceFolders(fastlaneRoot)
				if err != nil {
					storeassets.ClosePreviews(previews)
					return localInputError("migrate import", err)
				}
				for _, name := range outsideDevice {
					skipped = append(skipped, SkippedItem{Path: filepath.Join(fastlaneRoot, name), Reason: "preview video is not in a device folder; asc reads app_previews/<locale>/<device>/<file>"})
				}
			}

			if *skipAppClip {
				skipped = append(skipped, SkippedItem{Path: filepath.Join(fastlaneRoot, "metadata", "app_clip"), Reason: "skipped by --skip-app-clip"})
			}
			if *skipPreviews {
				skipped = append(skipped, SkippedItem{Path: filepath.Join(fastlaneRoot, "app_previews"), Reason: "skipped by --skip-previews"})
			}

			defer storeassets.ClosePreviews(previews)
			cleanupAssets, err := storeassets.Validate(ctx, appClip, previews)
			if err != nil {
				return localInputError("migrate import", err)
			}
			defer cleanupAssets()

			var screenshotPlan []ScreenshotPlan
			var skippedScreenshots []SkippedItem
			if screenshotsDir != "" {
				screenshotPlan, skippedScreenshots, err = discoverScreenshotPlanForUpload(d, screenshotsDir)
				if err != nil {
					return localInputError("migrate import", err)
				}
				defer closeScreenshotPlans(screenshotPlan)
				skipped = append(skipped, skippedScreenshots...)
			}

			localizations, emptyLocales := splitEmptyLocalizations(metadataDir, localizations, collectLocales(nil, appInfoLocs, screenshotPlan), previews)
			skipped = append(skipped, emptyLocales...)

			locales := collectLocales(localizations, appInfoLocs, screenshotPlan)
			localeSet := map[string]bool{}
			for _, locale := range locales {
				localeSet[locale] = true
			}
			if appClip != nil {
				for locale := range appClip.Subtitles {
					localeSet[locale] = true
				}
				for locale := range appClip.HeaderImages {
					localeSet[locale] = true
				}
			}
			for _, preview := range previews {
				localeSet[preview.Locale] = true
			}
			locales = locales[:0]
			for locale := range localeSet {
				locales = append(locales, locale)
			}
			sort.Strings(locales)
			metadataFiles := buildMetadataFilePlans(localizations)
			if defaults != nil && defaults.Version != nil {
				metadataFiles = append(metadataFiles, LocalizationFilePlan{Locale: defaultMetadataDirName, Files: versionLocalizationFiles(defaults.version.localization)})
			}
			appInfoFiles := buildAppInfoFilePlans(appInfoLocs)
			if defaults != nil && defaults.AppInfo != nil {
				appInfoFiles = append(appInfoFiles, LocalizationFilePlan{Locale: defaultMetadataDirName, Files: appInfoLocalizationFiles(defaults.appInfo.localization)})
			}

			if strings.TrimSpace(*versionID) == "" && (strings.TrimSpace(inputs.DeliverfileConfig.AppVersion) == "" || strings.TrimSpace(inputs.DeliverfileConfig.Platform) == "") {
				fmt.Fprintln(d.IO.ErrOut, "Error: --version-id is required (or set Deliverfile app_version and platform)")
				return shared.MissingRequiredUsageError("--version-id")
			}
			if strings.TrimSpace(*appID) == "" && strings.TrimSpace(inputs.DeliverfileConfig.AppIdentifier) == "" && d.ResolveAppID("") == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID or Deliverfile app_identifier)")
				return shared.MissingRequiredUsageError("--app")
			}
			preparedLocalizations, err := prepareVersionLocalizations(localizations)
			if err != nil {
				return err
			}
			preparedAppInfoLocalizations, err := prepareAppInfoLocalizationAttributes(appInfoLocs)
			if err != nil {
				return err
			}
			if *dryRun && !*checkRemote {
				// A preview has no remote localization list that could exempt an
				// already existing locale, so run the locale half of the apply
				// preflight here. Without it a clean plan is followed by a hard
				// failure on the --confirm run for a purely local reason.
				if err := validateCreateTargetLocales(preparedLocalizations, preparedAppInfoLocalizations, screenshotPlan); err != nil {
					return err
				}
			}

			var client *asc.Client
			// Resolution reads share one request budget. Every later call
			// derives its own from ctx, so a long import is not capped by this
			// deadline.
			requestCtx := ctx
			needsClient := !*dryRun || *checkRemote ||
				(strings.TrimSpace(*appID) == "" && strings.TrimSpace(inputs.DeliverfileConfig.AppIdentifier) != "") ||
				(strings.TrimSpace(*versionID) == "" && strings.TrimSpace(inputs.DeliverfileConfig.AppVersion) != "" && strings.TrimSpace(inputs.DeliverfileConfig.Platform) != "")
			if needsClient {
				client, err = d.Client()
				if err != nil {
					return fmt.Errorf("migrate import: %w", err)
				}
				defer client.CloseUploadConnections()
				resolveCtx, cancelResolve := migrateRequestContext(ctx, d)
				defer cancelResolve()
				requestCtx = resolveCtx
			}

			resolvedAppID, err := resolveAppID(requestCtx, d, client, *appID, inputs.DeliverfileConfig)
			if err != nil {
				return fmt.Errorf("migrate import: %w", err)
			}
			resolvedVersionID, err := resolveVersionID(requestCtx, client, *versionID, resolvedAppID, inputs.DeliverfileConfig)
			if err != nil {
				return fmt.Errorf("migrate import: %w", err)
			}

			result := &MigrateImportResult{
				DryRun:               *dryRun,
				Defaults:             defaults,
				VersionID:            resolvedVersionID,
				AppID:                resolvedAppID,
				DeliverfilePath:      inputs.DeliverfilePath,
				MetadataDir:          metadataDir,
				ScreenshotsDir:       screenshotsDir,
				Locales:              locales,
				Localizations:        localizations,
				AppInfoLocalizations: appInfoLocs,
				MetadataFiles:        metadataFiles,
				AppInfoFiles:         appInfoFiles,
				ReviewInformation:    reviewInfo,
				Copyright:            copyright,
				ScreenshotPlan:       screenshotPlan,
				AppClip:              appClip,
				Previews:             previews,
				Skipped:              skipped,
			}

			if *dryRun && !*checkRemote {
				shared.WarnIncludeSensitive(d.IO.ErrOut, *includeSensitive)
				return printMigrateOutput(d, presentableImportResult(result, *includeSensitive), *output.Output, *output.Pretty)
			}

			ownershipCtx, cancelOwnership := migrateRequestContext(ctx, d)
			err = verifyExplicitVersionOwnership(ownershipCtx, client, *versionID, resolvedAppID, resolvedVersionID)
			cancelOwnership()
			if err != nil {
				return fmt.Errorf("migrate import: %w", err)
			}

			localeToID := make(map[string]string)
			var existingLocs []asc.Resource[asc.AppStoreVersionLocalizationAttributes]
			if len(localizations) > 0 || len(screenshotPlan) > 0 || len(previews) > 0 || (defaults != nil && defaults.Version != nil) {
				existingCtx, cancelExisting := migrateRequestContext(ctx, d)
				existingLocs, err = fetchVersionLocalizationsForPlan(existingCtx, d, client, strings.TrimSpace(resolvedVersionID))
				cancelExisting()
				if err != nil {
					return fmt.Errorf("migrate import: failed to fetch existing localizations: %w", err)
				}
				for _, loc := range existingLocs {
					localeToID[loc.Attributes.Locale] = loc.ID
				}
			}

			assetPlan, err := storeassets.PrepareImport(ctx, d, client, resolvedAppID, resolvedVersionID, appClip, previews, existingLocs)
			if err != nil {
				return fmt.Errorf("migrate import: %w", err)
			}
			if defaults != nil {
				preparedLocalizations = appendDefaultVersionLocales(preparedLocalizations, defaults, localeToID)
				localizations = localizations[:0]
				for _, item := range preparedLocalizations {
					localizations = append(localizations, item.localization)
				}
			}

			if err := validateVersionLocalizationCreateLocales(preparedLocalizations, localeToID); err != nil {
				return err
			}
			if err := validateScreenshotLocalizationCreateLocales(screenshotPlan, localeToID); err != nil {
				return err
			}
			appInfoCtx, cancelAppInfo := migrateRequestContext(ctx, d)
			appInfoPlan, err := prepareAppInfoLocalizations(appInfoCtx, d, client, resolvedAppID, preparedAppInfoLocalizations, defaults)
			cancelAppInfo()
			if err != nil {
				return err
			}

			if defaults != nil {
				result.Localizations = localizations
				result.AppInfoLocalizations = nil
				for _, item := range appInfoPlan.localizations {
					result.AppInfoLocalizations = append(result.AppInfoLocalizations, item.localization)
				}
				result.Locales = append(result.Locales, collectLocales(localizations, result.AppInfoLocalizations, screenshotPlan)...)
				sort.Strings(result.Locales)
				result.Locales = slices.Compact(result.Locales)
				result.MetadataFiles = buildMetadataFilePlans(localizations)
				result.AppInfoFiles = buildAppInfoFilePlans(result.AppInfoLocalizations)
			}

			if *dryRun {
				result.RemoteChecked = true
				for _, change := range assetPlan.Changes() {
					result.AssetResults = append(result.AssetResults, asc.StoreAssetResult{
						Kind: change.Kind, Locale: change.Locale, Path: change.Path,
						Action: change.Action, Status: "planned",
					})
				}
				shared.WarnIncludeSensitive(d.IO.ErrOut, *includeSensitive)
				return printMigrateOutput(d, presentableImportResult(result, *includeSensitive), *output.Output, *output.Pretty)
			}

			submitOpts := shared.SubmitReadinessOptions{}
			if migrateVersionLocalizationsNeedUpdateContext(localizations, localeToID) {
				readinessCtx, cancelReadiness := migrateRequestContext(ctx, d)
				submitOpts = shared.ResolveSubmitReadinessOptionsForVersionBestEffort(readinessCtx, client, resolvedVersionID, resolvedAppID, "")
				cancelReadiness()
			}
			// Each stage records what it applied before the failure so an
			// interrupted import still reports the App Store Connect state it
			// left behind instead of printing nothing.
			completedStages := make([]string, 0, 4)
			var createWarnings []shared.SubmitReadinessCreateWarning
			reportPartialFailure := func(stage string, failure error) error {
				if !migrateImportAppliedAnything(result) && stage != "store_assets" {
					return failure
				}
				result.Status = migratePartialStatus
				if !migrateImportAppliedAnything(result) {
					result.Status = "failed"
				}
				result.FailureStage = stage
				result.Failure = shared.SanitizeTerminal(failure.Error())
				result.CompletedStages = append([]string(nil), completedStages...)
				shared.WarnIncludeSensitive(d.IO.ErrOut, *includeSensitive)
				if printErr := printMigrateOutput(d, presentableImportResult(result, *includeSensitive), *output.Output, *output.Pretty); printErr != nil {
					return errors.Join(failure, fmt.Errorf("print partial migrate import result: %w", printErr))
				}
				// Locales created before the failure still need the submission
				// fields the warning names, so report them here too.
				if warnErr := shared.PrintSubmitReadinessCreateWarnings(d.IO.ErrOut, createWarnings); warnErr != nil {
					return errors.Join(failure, warnErr)
				}
				return failure
			}

			uploaded, warnings, err := uploadVersionLocalizations(ctx, d, client, resolvedVersionID, preparedLocalizations, localeToID, submitOpts)
			result.Uploaded = uploaded
			createWarnings = warnings
			if err != nil {
				return reportPartialFailure(migrateStageVersionLocalizations, err)
			}
			if len(uploaded) > 0 {
				completedStages = append(completedStages, migrateStageVersionLocalizations)
			}

			if err := adoptAppInfoLocalizations(ctx, d, client, appInfoPlan, uploaded); err != nil {
				return reportPartialFailure(migrateStageAppInfoLocalizations, err)
			}
			appInfoUploaded, err := uploadAppInfoLocalizations(ctx, d, client, appInfoPlan)
			result.AppInfoUploaded = appInfoUploaded
			if err != nil {
				return reportPartialFailure(migrateStageAppInfoLocalizations, err)
			}
			if len(appInfoUploaded) > 0 {
				completedStages = append(completedStages, migrateStageAppInfoLocalizations)
			}

			reviewResult, err := uploadReviewInformation(ctx, d, client, resolvedVersionID, reviewInfo)
			result.ReviewInfoResult = reviewResult
			if err != nil {
				return reportPartialFailure(migrateStageReviewInformation, err)
			}
			if migrateReviewInfoApplied(reviewResult) {
				completedStages = append(completedStages, migrateStageReviewInformation)
			}

			if copyright != "" {
				copyrightCtx, cancelCopyright := migrateRequestContext(ctx, d)
				_, err = client.UpdateAppStoreVersion(copyrightCtx, resolvedVersionID, asc.AppStoreVersionUpdateAttributes{Copyright: &copyright})
				cancelCopyright()
				if err != nil {
					return reportPartialFailure(migrateStageCopyright, fmt.Errorf("migrate import: failed to update copyright: %w", err))
				}
				result.CopyrightUpdated = true
				completedStages = append(completedStages, migrateStageCopyright)
			}

			screenshotResults, err := uploadScreenshots(ctx, d, client, resolvedVersionID, localeToID, screenshotPlan)
			result.ScreenshotResults = screenshotResults
			if err != nil {
				return reportPartialFailure(migrateStageScreenshots, err)
			}
			if migrateScreenshotsApplied(screenshotResults) {
				completedStages = append(completedStages, migrateStageScreenshots)
			}

			result.AssetResults, err = assetPlan.Apply(ctx, client, localeToID)
			if err != nil {
				return reportPartialFailure("store_assets", err)
			}

			shared.WarnIncludeSensitive(d.IO.ErrOut, *includeSensitive)
			if err := printMigrateOutput(d, presentableImportResult(result, *includeSensitive), *output.Output, *output.Pretty); err != nil {
				return err
			}
			return shared.PrintSubmitReadinessCreateWarnings(d.IO.ErrOut, createWarnings)
		},
	}
}

// migrateImportAppliedAnything reports whether the run already changed App
// Store Connect. A failure before the first mutation keeps the plain error and
// an empty stdout.
func migrateImportAppliedAnything(result *MigrateImportResult) bool {
	if result == nil {
		return false
	}
	for _, item := range result.AssetResults {
		if item.PreviousDeleted || (item.Status == "applied" || (item.ID != "" && (item.Action == "upload" || item.Action == "create"))) {
			return true
		}
	}
	return len(result.Uploaded) > 0 ||
		len(result.AppInfoUploaded) > 0 ||
		migrateReviewInfoApplied(result.ReviewInfoResult) ||
		result.CopyrightUpdated ||
		migrateScreenshotsApplied(result.ScreenshotResults)
}

// migrateReviewInfoApplied reports whether the review information stage changed
// the remote detail. A skip means App Store Connect already carried the
// imported values, so nothing was written.
func migrateReviewInfoApplied(result *ReviewInfoResult) bool {
	return result != nil && result.Action != migrateReviewInfoActionSkip
}

// migrateScreenshotsApplied reports whether the screenshot stage changed App
// Store Connect. A result that only lists assets which already existed left the
// version untouched, while a created set counts even when no asset finished
// uploading into it, and so does a new order of existing screenshots.
func migrateScreenshotsApplied(results []ScreenshotUploadResult) bool {
	for _, result := range results {
		if len(result.Uploaded) > 0 || len(result.Pending) > 0 || result.Reordered || result.createdSet {
			return true
		}
	}
	return false
}

func migrateVersionLocalizationsNeedUpdateContext(localizations []FastlaneLocalization, localeToID map[string]string) bool {
	for _, loc := range localizations {
		if strings.TrimSpace(localeToID[loc.Locale]) != "" {
			continue
		}
		if strings.TrimSpace(loc.WhatsNew) == "" {
			return true
		}
	}
	return false
}

// newMigrateExportCommand returns the migrate export subcommand.
func newMigrateExportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("migrate export", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (required)")
	outputDir := fs.String("output-dir", "", "Output directory for fastlane structure (required)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "export",
		ShortUsage: "asc migrate export [flags]",
		ShortHelp:  "Export metadata to fastlane directory structure.",
		LongHelp: `Export current App Store metadata to fastlane directory structure.

Creates the standard fastlane structure with all localizations.
The version's App Review details go to metadata/review_information/ in the
files import reads; the demo account password is not written.

Examples:
  asc migrate export --app "APP_ID" --version-id "VERSION_ID" --output-dir ./fastlane`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*versionID) == "" {
				return d.RequiredFlag("--version-id")
			}
			if strings.TrimSpace(*outputDir) == "" {
				return d.RequiredFlag("--output-dir")
			}

			appSelector := d.ResolveAppSelector(*appID)
			appSelector.ReplacesFiles = true
			if appSelector.Value == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("migrate export: %w", err)
			}

			requestCtx, cancel := migrateRequestContext(ctx, d)
			resolvedAppID, _, err := shared.ResolveAppStoreVersionForRead(requestCtx, client, appSelector, *versionID, "")
			cancel()
			if err != nil {
				return fmt.Errorf("migrate export: %w", err)
			}

			localizations, err := fetchVersionLocalizationsForPlan(ctx, d, client, strings.TrimSpace(*versionID))
			if err != nil {
				return fmt.Errorf("migrate export: %w", err)
			}

			// App info is optional, but a selected localization collection must be complete.
			var appInfoLocalizations []asc.Resource[asc.AppInfoLocalizationAttributes]
			appInfos, err := fetchAppInfosForExport(ctx, d, client, resolvedAppID)
			if err != nil {
				return fmt.Errorf("migrate export: failed to fetch app info: %w", err)
			}
			if len(appInfos.Data) > 0 {
				appInfoID := shared.SelectBestAppInfoID(appInfos)
				if strings.TrimSpace(appInfoID) == "" {
					return fmt.Errorf("migrate export: failed to select app info for app")
				}
				appInfoLocalizations, err = fetchAppInfoLocalizationsForPlan(ctx, d, client, appInfoID)
				if err != nil {
					return fmt.Errorf("migrate export: %w", err)
				}
			}

			reviewDetail, err := fetchExportReviewDetail(ctx, d, client, strings.TrimSpace(*versionID))
			if err != nil {
				return fmt.Errorf("migrate export: %w", err)
			}
			if reviewDetail != nil && reviewDetail.DemoAccountPassword != "" {
				fmt.Fprintln(d.IO.ErrOut, "Warning: demo account password not exported to metadata/review_information/demo_password.txt")
			}

			assetPlan, assetWarnings, err := storeassets.ExportPlanWithVersionLocalizations(ctx, d, client, strings.TrimSpace(*versionID), "metadata", true, true, localizations)
			if err != nil {
				return fmt.Errorf("migrate export: %w", err)
			}
			for _, warning := range assetWarnings {
				fmt.Fprintln(d.IO.ErrOut, "Warning: "+warning)
			}

			// Create output directory structure beneath the operator-selected root
			root, err := newMigrateExportRoot(d.OSPath(*outputDir))
			if err != nil {
				return fmt.Errorf("migrate export: %w", err)
			}
			defer root.Close()
			assetExport, err := storeassets.PrepareExport(d, root, assetPlan, storeassets.ExportOptions{AppID: resolvedAppID, VersionID: strings.TrimSpace(*versionID), MetadataPrefix: "metadata", Clip: true, Previews: true, Overwrite: true})
			if err != nil {
				return fmt.Errorf("migrate export: %w", err)
			}
			if err := root.MkdirAll("metadata", 0o755); err != nil {
				return fmt.Errorf("migrate export: failed to create directory: %w", err)
			}

			// Write each localization
			exported := make([]string, 0, len(localizations))
			totalFiles := 0
			for _, loc := range localizations {
				locale := loc.Attributes.Locale
				localeDir, err := migrateExportLocaleDir(locale)
				if err != nil {
					return fmt.Errorf("migrate export: %w", err)
				}
				if err := root.MkdirAll(localeDir, 0o755); err != nil {
					return fmt.Errorf("migrate export: failed to create locale directory: %w", err)
				}

				// Write files (only non-empty content creates files)
				files := []struct {
					name    string
					content string
				}{
					{"description.txt", loc.Attributes.Description},
					{"keywords.txt", loc.Attributes.Keywords},
					{"release_notes.txt", loc.Attributes.WhatsNew},
					{"promotional_text.txt", loc.Attributes.PromotionalText},
					{"support_url.txt", loc.Attributes.SupportURL},
					{"marketing_url.txt", loc.Attributes.MarketingURL},
				}
				for _, file := range files {
					written, err := writeAndCount(root, filepath.Join(localeDir, file.name), file.content)
					if err != nil {
						return fmt.Errorf("migrate export: %w", err)
					}
					totalFiles += written
				}

				exported = append(exported, locale)
			}

			// Export App Info localizations (name, subtitle)
			for _, loc := range appInfoLocalizations {
				localeDir, err := migrateExportLocaleDir(loc.Attributes.Locale)
				if err != nil {
					return fmt.Errorf("migrate export: %w", err)
				}
				// Create locale dir if it doesn't exist (may have App Info but no version localizations)
				if err := root.MkdirAll(localeDir, 0o755); err != nil {
					return fmt.Errorf("migrate export: failed to create locale directory: %w", err)
				}
				files := []struct {
					name    string
					content string
				}{
					{"name.txt", loc.Attributes.Name},
					{"subtitle.txt", loc.Attributes.Subtitle},
					{"privacy_url.txt", loc.Attributes.PrivacyPolicyURL},
				}
				for _, file := range files {
					written, err := writeAndCount(root, filepath.Join(localeDir, file.name), file.content)
					if err != nil {
						return fmt.Errorf("migrate export: %w", err)
					}
					totalFiles += written
				}
			}

			written, err := writeExportReviewInformation(root, reviewDetail)
			if err != nil {
				return fmt.Errorf("migrate export: %w", err)
			}
			totalFiles += written

			assetFiles, cleanupWarnings, exportErr := assetExport.Write(ctx)
			for _, warning := range cleanupWarnings {
				fmt.Fprintln(d.IO.ErrOut, "Warning:", warning)
			}
			totalFiles += len(assetFiles)
			result := &MigrateExportResult{
				VersionID:  strings.TrimSpace(*versionID),
				OutputDir:  *outputDir,
				Locales:    exported,
				TotalFiles: totalFiles,
				AssetFiles: assetFiles,
			}

			if exportErr != nil {
				result.Status = "partial"
				result.Failure = shared.SanitizeTerminal(exportErr.Error())
				if printErr := printMigrateOutput(d, result, *output.Output, *output.Pretty); printErr != nil {
					return errors.Join(exportErr, printErr)
				}
				return storeassets.PartialExportError("migrate export: "+exportErr.Error(), exportErr)
			}
			return printMigrateOutput(d, result, *output.Output, *output.Pretty)
		},
	}
}

// FastlaneLocalization holds version-level metadata read from fastlane structure.
type FastlaneLocalization struct {
	Locale          string `json:"locale"`
	Description     string `json:"description,omitempty"`
	Keywords        string `json:"keywords,omitempty"`
	WhatsNew        string `json:"whatsNew,omitempty"`
	PromotionalText string `json:"promotionalText,omitempty"`
	SupportURL      string `json:"supportUrl,omitempty"`
	MarketingURL    string `json:"marketingUrl,omitempty"`

	defaultFiles []string
	dirName      string
}

// AppInfoFastlaneLocalization holds app-level metadata (name, subtitle) from fastlane.
type AppInfoFastlaneLocalization struct {
	Locale     string `json:"locale"`
	Name       string `json:"name,omitempty"`
	Subtitle   string `json:"subtitle,omitempty"`
	PrivacyURL string `json:"privacyUrl,omitempty"`

	defaultFiles []string
}

// LocalizationUploadItem represents an uploaded localization.
type LocalizationUploadItem struct {
	Locale         string `json:"locale"`
	Fields         int    `json:"fields"`
	Action         string `json:"action,omitempty"`
	LocalizationID string `json:"localizationId,omitempty"`
}

type LocalizationFilePlan struct {
	Locale string   `json:"locale"`
	Files  []string `json:"files"`
}

type ReviewInfoResult struct {
	Action   string `json:"action,omitempty"`
	DetailID string `json:"detailId,omitempty"`
}

type SkippedItem struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

const (
	migratePartialStatus             = "partial"
	migrateStageVersionLocalizations = "version_localizations"
	migrateStageAppInfoLocalizations = "app_info_localizations"
	migrateStageReviewInformation    = "review_information"
	migrateStageCopyright            = "copyright"
	migrateStageScreenshots          = "screenshots"
)

// Review information outcomes. Only create and update write to App Store
// Connect; skip means the remote detail already matched the imported values.
const (
	migrateReviewInfoActionCreate = "create"
	migrateReviewInfoActionUpdate = "update"
	migrateReviewInfoActionSkip   = "skip"
)

// MigrateImportResult is the result of a migrate import operation.
type MigrateImportResult struct {
	Defaults             *ImportMetadataDefaults       `json:"defaults,omitempty"`
	RemoteChecked        bool                          `json:"remoteChecked,omitempty"`
	AssetResults         []asc.StoreAssetResult        `json:"assetResults,omitempty"`
	DryRun               bool                          `json:"dryRun"`
	Status               string                        `json:"status,omitempty"`
	FailureStage         string                        `json:"failureStage,omitempty"`
	Failure              string                        `json:"failure,omitempty"`
	CompletedStages      []string                      `json:"completedStages,omitempty"`
	VersionID            string                        `json:"versionId"`
	AppID                string                        `json:"appId,omitempty"`
	DeliverfilePath      string                        `json:"deliverfilePath,omitempty"`
	MetadataDir          string                        `json:"metadataDir,omitempty"`
	ScreenshotsDir       string                        `json:"screenshotsDir,omitempty"`
	Locales              []string                      `json:"locales,omitempty"`
	Localizations        []FastlaneLocalization        `json:"localizations,omitempty"`
	AppInfoLocalizations []AppInfoFastlaneLocalization `json:"appInfoLocalizations,omitempty"`
	MetadataFiles        []LocalizationFilePlan        `json:"metadataFiles,omitempty"`
	AppInfoFiles         []LocalizationFilePlan        `json:"appInfoFiles,omitempty"`
	ReviewInformation    *ReviewInformation            `json:"reviewInformation,omitempty"`
	Copyright            string                        `json:"copyright,omitempty"`
	ScreenshotPlan       []ScreenshotPlan              `json:"screenshotPlan,omitempty"`
	AppClip              *AppClipLayout                `json:"appClip,omitempty"`
	Previews             []PreviewLayout               `json:"previews,omitempty"`
	Skipped              []SkippedItem                 `json:"skipped,omitempty"`
	Uploaded             []LocalizationUploadItem      `json:"uploaded,omitempty"`
	AppInfoUploaded      []LocalizationUploadItem      `json:"appInfoUploaded,omitempty"`
	ReviewInfoResult     *ReviewInfoResult             `json:"reviewInfoResult,omitempty"`
	CopyrightUpdated     bool                          `json:"copyrightUpdated,omitempty"`
	ScreenshotResults    []ScreenshotUploadResult      `json:"screenshotResults,omitempty"`
}

// MigrateExportResult is the result of a migrate export operation.
type MigrateExportResult struct {
	Status     string   `json:"status,omitempty"`
	Failure    string   `json:"failure,omitempty"`
	AssetFiles []string `json:"assetFiles,omitempty"`
	VersionID  string   `json:"versionId"`
	OutputDir  string   `json:"outputDir"`
	Locales    []string `json:"locales"`
	TotalFiles int      `json:"totalFiles"`
}

// newMigrateContentRoot anchors metadata and screenshot reads for dir so
// repository-controlled directories and files cannot redirect reads to local
// secrets before they are published upstream. A directory inside the working
// directory (including the default fastlane/metadata and fastlane/screenshots
// layouts, whose components ship with the checkout) is anchored at the working
// directory so every component below it is validated; an operator-selected
// directory outside the working directory is its own trusted root. The returned
// prefix is the root-relative content directory.
func newMigrateContentRoot(d *shared.Deps, dir string) (rootfs.Root, string, error) {
	absolute, err := d.Abs(dir)
	if err != nil {
		return rootfs.Root{}, "", err
	}
	if cwd, cwdErr := d.Getwd(); cwdErr == nil {
		if root, rootErr := rootfs.New(cwd); rootErr == nil {
			if relative, relErr := filepath.Rel(root.Path(), absolute); relErr == nil {
				if relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
					return root, relative, nil
				}
			}
			_ = root.Close()
		}
	}
	root, err := rootfs.New(absolute)
	if err != nil {
		return rootfs.Root{}, "", err
	}
	return root, ".", nil
}

// checkContentRootContained refuses a repository-controlled content directory
// whose components below the trusted root traverse a symlink. The prefix "."
// marks an operator-selected external directory, which is trusted as given.
func checkContentRootContained(root rootfs.Root, prefix string) error {
	if prefix == "." {
		return nil
	}
	return root.CheckContained(prefix)
}

// newMigrateExportRoot anchors export writes to the operator-selected output
// directory, which may legitimately live outside the current repository.
func newMigrateExportRoot(outputDir string) (rootfs.Root, error) {
	return rootfs.New(outputDir)
}

// migrateExportLocaleDir builds the export-relative locale directory for a
// locale returned by App Store Connect.
func migrateExportLocaleDir(locale string) (string, error) {
	trimmed := strings.TrimSpace(locale)
	if trimmed == "" {
		return "", fmt.Errorf("app store connect returned an empty locale")
	}
	if err := rootfs.ValidateRelative(trimmed); err != nil {
		return "", err
	}
	return filepath.Join("metadata", trimmed), nil
}

// screenshotsFolderError adds how migrate validate can go on without the folder.
func screenshotsFolderError(err error) error {
	const hint = "Fix the screenshots folder, or rerun with --skip-screenshots to check only the metadata."
	return shared.WithRecoveryHints(err, hint, hint)
}

func localInputError(command string, err error) error {
	return storeassets.LocalInputError(fmt.Errorf("%s: %w", command, err), "--fastlane-dir")
}

// readMetadataFile reads an optional metadata file beneath the metadata root.
// A missing file yields an empty value; a symlinked file is an error.
func readMetadataFile(root rootfs.Root, name string) (string, error) {
	data, found, err := root.ReadFileOptional(name)
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	value := metadataFileText(data)
	return value, shared.RejectValueReference(name, value)
}

// fetchAppInfosForExport reads every app info of the app, because the current
// one may follow older ones on a later page.
func fetchAppInfosForExport(ctx context.Context, d *shared.Deps, client *asc.Client, appID string) (*asc.AppInfosResponse, error) {
	fetch := func(ctx context.Context, opts ...asc.AppInfoOption) (*asc.AppInfosResponse, error) {
		requestCtx, cancel := migrateRequestContext(ctx, d)
		defer cancel()
		return client.GetAppInfos(requestCtx, appID, opts...)
	}
	ctx = asc.WithNoRedirectReads(ctx)
	firstPage, err := fetch(ctx)
	if err != nil {
		return nil, err
	}
	all, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		nextURL, err := client.ValidateNoRedirectReadContinuation(ctx, nextURL, fmt.Sprintf("/v1/apps/%s/appInfos", appID))
		if err != nil {
			return nil, err
		}
		return fetch(ctx, asc.NextURL[asc.AppInfoOption](nextURL))
	})
	if err != nil {
		return nil, err
	}
	appInfos, ok := all.(*asc.AppInfosResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected app info pagination response type: %T", all)
	}
	return appInfos, nil
}

// metadataFileText is the text of a metadata file without surrounding
// whitespace or the byte order mark some Windows editors save first.
func metadataFileText(data []byte) string {
	return strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
}

// writeAndCount writes content beneath root and returns 1 when a file was
// written and 0 when the content was empty. An existing destination keeps its
// permissions, matching the previous in-place write.
func writeAndCount(root rootfs.Root, name, content string) (int, error) {
	if content == "" {
		if err := removeEmptyExportFile(root, name); err != nil {
			return 0, err
		}
		return 0, nil
	}
	if err := root.WriteFilePreservingMode(name, []byte(content+"\n"), 0o644); err != nil {
		return 0, err
	}
	return 1, nil
}

// removeEmptyExportFile removes an old export only after rootfs captures and
// rechecks the exact rooted regular file identity. A missing destination is
// already in the desired state; symlinks, directories, replacements, and
// other identity changes remain errors so an empty provider value cannot
// delete an unrelated target.
func removeEmptyExportFile(root rootfs.Root, name string) error {
	identity, err := root.CaptureFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	err = root.RemoveFileIfSameIdentity(name, identity)
	if errors.Is(err, rootfs.ErrFileIdentityMutationUnsupported) {
		// Preserve the historical Windows behavior until rootfs can provide an
		// identity-safe deletion primitive there. Empty values remain skipped,
		// rather than turning a repeat export into a command failure.
		return nil
	}
	return err
}

// printMigrateOutput handles output for migrate-specific result types.
func printMigrateOutput(d *shared.Deps, data any, format string, pretty bool) error {
	normalizedFormat := shared.NormalizeOutputFormat(format)
	return d.PrintOutputWithRenderers(
		data,
		normalizedFormat,
		pretty,
		func() error {
			switch v := data.(type) {
			case *MigrateImportResult:
				return printMigrateImportResultTable(d, v)
			case *MigrateExportResult:
				return printMigrateExportResultTable(d, v)
			case *MigrateValidateResult:
				return printMigrateValidateResultTable(d, v)
			default:
				return fmt.Errorf("unsupported format: %s", normalizedFormat)
			}
		},
		func() error {
			switch v := data.(type) {
			case *MigrateImportResult:
				return printMigrateImportResultMarkdown(d, v)
			case *MigrateExportResult:
				return printMigrateExportResultMarkdown(d, v)
			case *MigrateValidateResult:
				return printMigrateValidateResultMarkdown(d, v)
			default:
				return fmt.Errorf("unsupported format: %s", normalizedFormat)
			}
		},
	)
}

// splitEmptyLocalizations reports locale folders without any value as skipped.
// Importing one would create an empty localization on the version. A locale
// that usedLocales or previews name is kept.
func splitEmptyLocalizations(metadataDir string, localizations []FastlaneLocalization, usedLocales []string, previews []PreviewLayout) ([]FastlaneLocalization, []SkippedItem) {
	kept := localizations[:0]
	var skipped []SkippedItem
	for _, preview := range previews {
		usedLocales = append(usedLocales, preview.Locale)
	}
	for _, loc := range localizations {
		if countNonEmptyFields(loc) > 0 || loc.Locale == defaultMetadataDirName || slices.Contains(usedLocales, loc.Locale) {
			kept = append(kept, loc)
			continue
		}
		skipped = append(skipped, SkippedItem{Path: filepath.Join(metadataDir, loc.dirName), Reason: "no metadata values to import"})
	}
	return kept, skipped
}

// countNonEmptyFields counts the number of non-empty fields in a localization.
func countNonEmptyFields(loc FastlaneLocalization) int {
	count := 0
	fields := []string{
		loc.Description,
		loc.Keywords,
		loc.WhatsNew,
		loc.PromotionalText,
		loc.SupportURL,
		loc.MarketingURL,
	}
	for _, f := range fields {
		if f != "" {
			count++
		}
	}
	return count
}

func countAppInfoFields(loc AppInfoFastlaneLocalization) int {
	count := 0
	if loc.Name != "" {
		count++
	}
	if loc.Subtitle != "" {
		count++
	}
	if loc.PrivacyURL != "" {
		count++
	}
	return count
}

func versionLocalizationFiles(loc FastlaneLocalization) []string {
	files := []string{}
	if loc.Description != "" {
		files = append(files, "description.txt")
	}
	if loc.Keywords != "" {
		files = append(files, "keywords.txt")
	}
	if loc.WhatsNew != "" {
		files = append(files, "release_notes.txt")
	}
	if loc.PromotionalText != "" {
		files = append(files, "promotional_text.txt")
	}
	if loc.SupportURL != "" {
		files = append(files, "support_url.txt")
	}
	if loc.MarketingURL != "" {
		files = append(files, "marketing_url.txt")
	}
	return markDefaultFiles(files, loc.defaultFiles)
}

func appInfoLocalizationFiles(loc AppInfoFastlaneLocalization) []string {
	files := []string{}
	if loc.Name != "" {
		files = append(files, "name.txt")
	}
	if loc.Subtitle != "" {
		files = append(files, "subtitle.txt")
	}
	if loc.PrivacyURL != "" {
		files = append(files, "privacy_url.txt")
	}
	return markDefaultFiles(files, loc.defaultFiles)
}

// markDefaultFiles rewrites files whose value came from the default directory
// as paths relative to the locale directory.
func markDefaultFiles(files, defaultFiles []string) []string {
	for i, file := range files {
		if slices.Contains(defaultFiles, file) {
			files[i] = "../" + defaultMetadataDirName + "/" + file
		}
	}
	return files
}

// ValidationIssue represents a validation error or warning.
type ValidationIssue struct {
	Locale   string `json:"locale"`
	Field    string `json:"field"`
	Severity string `json:"severity"` // "error" or "warning"
	Message  string `json:"message"`
	Length   int    `json:"length,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// MigrateValidateResult is the result of a migrate validate operation.
type MigrateValidateResult struct {
	FastlaneDir string            `json:"fastlaneDir"`
	Locales     []string          `json:"locales"`
	Issues      []ValidationIssue `json:"issues"`
	Skipped     []SkippedItem     `json:"skipped,omitempty"`
	ErrorCount  int               `json:"errorCount"`
	WarnCount   int               `json:"warnCount"`
	Valid       bool              `json:"valid"`
}

type fastlaneLocaleDir struct {
	DirName string
	Locale  string
	// Default marks the metadata directory's default folder, whose files fill
	// fields that a locale directory leaves missing or empty.
	Default bool
}

const defaultMetadataDirName = "default"

// appLevelMetadataFiles maps the metadata folder's app-level text files, which
// import does not apply, to the command that sets each value.
var appLevelMetadataFiles = map[string]string{
	"primary_category.txt":              "asc app-setup categories set --app APP_ID --primary CATEGORY_ID",
	"secondary_category.txt":            "asc app-setup categories set --app APP_ID --primary CATEGORY_ID --secondary CATEGORY_ID",
	"primary_first_sub_category.txt":    "asc app-setup categories set --app APP_ID --primary CATEGORY_ID --primary-subcategory-one SUBCATEGORY_ID",
	"primary_second_sub_category.txt":   "asc app-setup categories set --app APP_ID --primary CATEGORY_ID --primary-subcategory-two SUBCATEGORY_ID",
	"secondary_first_sub_category.txt":  "asc app-setup categories set --app APP_ID --primary CATEGORY_ID --secondary CATEGORY_ID --secondary-subcategory-one SUBCATEGORY_ID",
	"secondary_second_sub_category.txt": "asc app-setup categories set --app APP_ID --primary CATEGORY_ID --secondary CATEGORY_ID --secondary-subcategory-two SUBCATEGORY_ID",
}

// readCopyrightFile reads the metadata folder's copyright.txt. An empty file
// is reported as skipped so it never clears the version's copyright.
func readCopyrightFile(d *shared.Deps, metadataDir string) (string, []SkippedItem, error) {
	root, prefix, err := newMigrateContentRoot(d, metadataDir)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	value, found, err := readOptionalFile(root, filepath.Join(prefix, "copyright.txt"))
	if err != nil {
		return "", nil, err
	}
	if found && value == "" {
		return "", []SkippedItem{{Path: filepath.Join(metadataDir, "copyright.txt"), Reason: "copyright.txt is empty; not applied"}}, nil
	}
	return value, nil, nil
}

// localePrivacyPolicyTextFile is a locale folder's privacy policy text, which
// import does not apply either.
const localePrivacyPolicyTextFile = "apple_tv_privacy_policy.txt"

// unimportedMetadataFile reports a metadata text file that import does not
// apply, unless it is missing or empty. An unreadable file is still reported.
func unimportedMetadataFile(root rootfs.Root, name, displayPath, command string) (SkippedItem, bool) {
	fileName := filepath.Base(name)
	reason := fmt.Sprintf("%s is not imported; set it with %s", fileName, command)
	value, err := readMetadataFile(root, name)
	if err != nil {
		reason = fmt.Sprintf("%s is not imported and could not be read; set it with %s", fileName, command)
	} else if value == "" {
		return SkippedItem{}, false
	}
	return SkippedItem{Path: displayPath, Reason: reason}, true
}

var localeMetadataFiles = []string{
	"description.txt", "keywords.txt", "release_notes.txt", "promotional_text.txt",
	"support_url.txt", "marketing_url.txt", "name.txt", "subtitle.txt", "privacy_url.txt",
}

func scanFastlaneMetadataLocaleDirs(d *shared.Deps, metadataDir string) ([]fastlaneLocaleDir, []SkippedItem, error) {
	root, prefix, err := newMigrateContentRoot(d, metadataDir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	if err := checkContentRootContained(root, prefix); err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(metadataDir)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read metadata directory: %w", err)
	}

	seen := make(map[string]string)
	dirs := make([]fastlaneLocaleDir, 0, len(entries))
	skipped := []SkippedItem{}
	for _, entry := range entries {
		dirName := entry.Name()
		if entry.Type()&os.ModeSymlink != 0 {
			// A symlinked locale directory would read metadata from outside the
			// metadata root, so report it instead of silently following it.
			skipped = append(skipped, SkippedItem{
				Path:   filepath.Join(metadataDir, dirName),
				Reason: fmt.Sprintf("skipped symlinked metadata entry %q", dirName),
			})
			continue
		}
		if !entry.IsDir() {
			if command, ok := appLevelMetadataFiles[dirName]; ok {
				if item, ok := unimportedMetadataFile(root, filepath.Join(prefix, dirName), filepath.Join(metadataDir, dirName), command); ok {
					skipped = append(skipped, item)
				}
			}
			continue
		}

		if dirName == defaultMetadataDirName {
			dirs = append(dirs, fastlaneLocaleDir{DirName: dirName, Default: true})
			policyText := filepath.Join(dirName, localePrivacyPolicyTextFile)
			if item, ok := unimportedMetadataFile(root, filepath.Join(prefix, policyText), filepath.Join(metadataDir, policyText), "asc app-setup info set --app APP_ID --locale LOCALE --privacy-policy-text TEXT"); ok {
				skipped = append(skipped, item)
			}
			continue
		}
		if dirName == "review_information" || dirName == "app_clip" {
			continue // Skip special directories
		}
		if dirName == "app_clip_review_information" {
			skipped = append(skipped, SkippedItem{
				Path:   filepath.Join(metadataDir, dirName),
				Reason: "App Clip review information is not imported; set invocation URLs with asc app-clips review-details",
			})
			continue
		}

		if err := rootfs.ValidateRelative(dirName); err != nil {
			return nil, nil, err
		}

		normalized, err := normalizeLocale(dirName)
		if err != nil {
			// Keep import/validate running, but surface a warning via structured output.
			skipped = append(skipped, SkippedItem{
				Path:   filepath.Join(metadataDir, dirName),
				Reason: fmt.Sprintf("skipped non-locale directory %q: %v", dirName, err),
			})
			continue
		}

		if other, ok := seen[normalized]; ok {
			return nil, nil, fmt.Errorf("duplicate locale %q in metadata (dirs: %q, %q)", normalized, other, dirName)
		}
		seen[normalized] = dirName

		dirs = append(dirs, fastlaneLocaleDir{
			DirName: dirName,
			Locale:  normalized,
		})
		policyText := filepath.Join(dirName, localePrivacyPolicyTextFile)
		if item, ok := unimportedMetadataFile(root, filepath.Join(prefix, policyText), filepath.Join(metadataDir, policyText), "asc app-setup info set --app APP_ID --locale "+normalized+" --privacy-policy-text TEXT"); ok {
			skipped = append(skipped, item)
		}
	}

	if len(dirs) == 1 && dirs[0].Default {
		defaultDir := filepath.Join(metadataDir, defaultMetadataDirName)
		defaultEntries, err := os.ReadDir(defaultDir)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read default metadata directory: %w", err)
		}
		for _, entry := range defaultEntries {
			if slices.Contains(localeMetadataFiles, entry.Name()) {
				skipped = append(skipped, SkippedItem{
					Path:   defaultDir,
					Reason: "default metadata not applied: no locale directories to fill",
				})
				break
			}
		}
	}

	return dirs, skipped, nil
}

// localeDirEntryNames lists the entry names directly inside a locale directory.
func localeDirEntryNames(root rootfs.Root, dir string) (map[string]bool, error) {
	directory, err := root.OpenDir(dir)
	if err != nil {
		return nil, err
	}
	entries, err := directory.ReadDir(-1)
	directory.Close()
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		names[entry.Name()] = true
	}
	return names, nil
}

// isAppClipOnlyLocaleDir reports whether a locale directory holds App Clip
// files and none of the locale metadata files.
func isAppClipOnlyLocaleDir(names map[string]bool) bool {
	if !names["app_clip"] {
		return false
	}
	for _, file := range localeMetadataFiles {
		if names[file] {
			return false
		}
	}
	return true
}

// readLocaleMetadataFile reads a locale's metadata file and, when it is missing
// or empty, the same file in the default directory. It reports whether the
// value came from the default directory.
func readLocaleMetadataFile(root rootfs.Root, prefix, dirName, defaultDir, file string) (string, bool, error) {
	value, err := readMetadataFile(root, filepath.Join(prefix, dirName, file))
	if err != nil || value != "" || defaultDir == "" {
		return value, false, err
	}
	value, err = readMetadataFile(root, filepath.Join(prefix, defaultDir, file))
	return value, value != "", err
}

func defaultLocaleDirName(localeDirs []fastlaneLocaleDir) string {
	for _, ld := range localeDirs {
		if ld.Default {
			return ld.DirName
		}
	}
	return ""
}

func readFastlaneMetadataFromLocaleDirs(d *shared.Deps, metadataDir string, localeDirs []fastlaneLocaleDir) ([]FastlaneLocalization, error) {
	root, prefix, err := newMigrateContentRoot(d, metadataDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := checkContentRootContained(root, prefix); err != nil {
		return nil, err
	}

	defaultDir := defaultLocaleDirName(localeDirs)
	localizations := make([]FastlaneLocalization, 0, len(localeDirs))
	for _, ld := range localeDirs {
		if ld.Default {
			continue
		}
		loc := FastlaneLocalization{Locale: ld.Locale, dirName: ld.DirName}

		// Read each metadata file (version-level localization fields only)
		fields := []struct {
			file  string
			field *string
		}{
			{"description.txt", &loc.Description},
			{"keywords.txt", &loc.Keywords},
			{"release_notes.txt", &loc.WhatsNew},
			{"promotional_text.txt", &loc.PromotionalText},
			{"support_url.txt", &loc.SupportURL},
			{"marketing_url.txt", &loc.MarketingURL},
		}
		for _, field := range fields {
			value, fromDefault, err := readLocaleMetadataFile(root, prefix, ld.DirName, defaultDir, field.file)
			if err != nil {
				return nil, err
			}
			*field.field = value
			if fromDefault {
				loc.defaultFiles = append(loc.defaultFiles, field.file)
			}
		}

		// A locale introduced only for App Clip files is not a request to
		// create or patch an ordinary App Store version localization.
		names, err := localeDirEntryNames(root, filepath.Join(prefix, ld.DirName))
		if err != nil {
			return nil, err
		}
		hasVersionFile := false
		for _, field := range fields {
			if names[field.file] {
				hasVersionFile = true
			}
		}
		if names["app_clip"] && !hasVersionFile && (len(loc.defaultFiles) == 0 || isAppClipOnlyLocaleDir(names)) {
			continue
		}
		localizations = append(localizations, loc)
	}
	return localizations, nil
}

func readFastlaneAppInfoMetadataFromLocaleDirs(d *shared.Deps, metadataDir string, localeDirs []fastlaneLocaleDir) ([]AppInfoFastlaneLocalization, error) {
	root, prefix, err := newMigrateContentRoot(d, metadataDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := checkContentRootContained(root, prefix); err != nil {
		return nil, err
	}

	sharedDefaultDir := defaultLocaleDirName(localeDirs)
	localizations := make([]AppInfoFastlaneLocalization, 0, len(localeDirs))
	for _, ld := range localeDirs {
		if ld.Default {
			continue
		}
		defaultDir := sharedDefaultDir
		if defaultDir != "" {
			names, err := localeDirEntryNames(root, filepath.Join(prefix, ld.DirName))
			if err != nil {
				return nil, err
			}
			if isAppClipOnlyLocaleDir(names) {
				defaultDir = ""
			}
		}
		loc := AppInfoFastlaneLocalization{Locale: ld.Locale}
		for _, field := range []struct {
			file  string
			field *string
		}{
			{"name.txt", &loc.Name},
			{"subtitle.txt", &loc.Subtitle},
			{"privacy_url.txt", &loc.PrivacyURL},
		} {
			value, fromDefault, err := readLocaleMetadataFile(root, prefix, ld.DirName, defaultDir, field.file)
			if err != nil {
				return nil, err
			}
			*field.field = value
			if fromDefault {
				loc.defaultFiles = append(loc.defaultFiles, field.file)
			}
		}

		// Only include if at least one field has content
		if loc.Name != "" || loc.Subtitle != "" || loc.PrivacyURL != "" {
			localizations = append(localizations, loc)
		}
	}
	return localizations, nil
}

// newMigrateValidateCommand returns the migrate validate subcommand.
func newMigrateValidateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("migrate validate", flag.ExitOnError)

	fastlaneDir := fs.String("fastlane-dir", "", "Path to fastlane directory (required)")
	allowExternalMetadata := fs.Bool("allow-external-metadata", false, "Trust a metadata symlink outside the selected Fastlane directory")
	skipScreenshots := fs.Bool("skip-screenshots", false, "Do not read the screenshots folder")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "validate",
		ShortUsage: "asc migrate validate [flags]",
		ShortHelp:  "Validate fastlane metadata without uploading.",
		LongHelp: `Validate fastlane metadata without making any API calls.

Checks character limits for App Store Connect metadata:
  - Description: 4000 characters
  - Keywords: 100 characters
  - What's New (release notes): 4000 characters
  - Promotional Text: 170 characters
  - Name: 30 characters
  - Subtitle: 30 characters

It also reads the locales of the screenshots folder, and fails when migrate
import could not read that folder. --skip-screenshots leaves the folder out.

Examples:
  asc migrate validate --fastlane-dir ./fastlane
  asc migrate validate --fastlane-dir ./fastlane --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*fastlaneDir) == "" {
				return d.RequiredFlag("--fastlane-dir")
			}

			workDir, err := d.Getwd()
			if err != nil {
				return fmt.Errorf("migrate validate: %w", err)
			}

			// Resolve the metadata directory exactly the way migrate import
			// does, so a Deliverfile metadata_path cannot leave validate
			// checking a directory the import step never reads.
			inputs, skipped, err := resolveImportInputs(importInputOptions{
				WorkDir:               workDir,
				FastlaneDir:           d.OSPath(*fastlaneDir),
				MetadataOnly:          true,
				SkipScreenshots:       *skipScreenshots,
				AllowExternalMetadata: *allowExternalMetadata,
			})
			if err != nil {
				return localInputError("migrate validate", err)
			}

			metadataDir := inputs.MetadataDir
			if metadataDir == "" {
				return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("migrate validate: metadata directory not found: %s", filepath.Join(*fastlaneDir, "metadata"))), shared.DiagnosticFileNotFound, "--fastlane-dir")
			}
			if inputs.DeliverfileConfig.SkipMetadata {
				skipped = append(skipped, SkippedItem{
					Path:   metadataDir,
					Reason: "skip_metadata in Deliverfile",
				})
				metadataDir = ""
			}

			// Read metadata from fastlane structure
			var localizations []FastlaneLocalization
			var appInfoLocs []AppInfoFastlaneLocalization
			if metadataDir != "" {
				localeDirs, metadataSkipped, err := scanFastlaneMetadataLocaleDirs(d, metadataDir)
				if err != nil {
					if os.IsNotExist(err) {
						return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("migrate validate: metadata directory not found: %s", metadataDir)), shared.DiagnosticFileNotFound, "--fastlane-dir")
					}
					return localInputError("migrate validate", err)
				}
				skipped = append(skipped, metadataSkipped...)
				localeDirs = appendDefaultTemplateDir(localeDirs)

				localizations, err = readFastlaneMetadataFromLocaleDirs(d, metadataDir, localeDirs)
				if err != nil {
					return localInputError("migrate validate", err)
				}

				// Read App Info metadata (name, subtitle)
				appInfoLocs, err = readFastlaneAppInfoMetadataFromLocaleDirs(d, metadataDir, localeDirs)
				if err != nil {
					return localInputError("migrate validate", err)
				}

				_, copyrightSkipped, err := readCopyrightFile(d, metadataDir)
				if err != nil {
					return localInputError("migrate validate", err)
				}
				skipped = append(skipped, copyrightSkipped...)
			}
			var clip *AppClipLayout
			if metadataDir != "" {
				layout, present, err := readAppClipLayout(metadataDir)
				if err != nil {
					return localInputError("migrate validate", err)
				}
				if present {
					clip = &layout
					defer clip.Close()
				}
			}
			previews, err := readPreviewLayout(d.OSPath(*fastlaneDir))
			if err != nil {
				return localInputError("migrate validate", err)
			}
			defer storeassets.ClosePreviews(previews)
			cleanup, err := storeassets.Validate(ctx, clip, previews)
			if err != nil {
				return localInputError("migrate validate", err)
			}
			defer cleanup()

			// Import also creates the locales that only screenshots need. It
			// reports screenshot files it cannot use; this checks metadata.
			var screenshotPlan []ScreenshotPlan
			if inputs.ScreenshotsDir != "" {
				screenshotPlan, _, err = discoverScreenshotPlanWithOpenFiles(d, inputs.ScreenshotsDir, false)
				if err != nil {
					return localInputError("migrate validate", screenshotsFolderError(err))
				}
			}
			localizations, emptyLocales := splitEmptyLocalizations(metadataDir, localizations, collectLocales(nil, appInfoLocs, screenshotPlan), previews)
			skipped = append(skipped, emptyLocales...)

			// Validate and collect issues
			var issues []ValidationIssue
			var locales []string

			for _, loc := range localizations {
				if loc.Locale == defaultMetadataDirName {
					// The template is checked like the import does; it need
					// not have a description.
					issues = append(issues, slices.DeleteFunc(validateVersionLocalization(loc), func(issue ValidationIssue) bool { return issue.Severity != "error" })...)
					continue
				}
				locales = append(locales, loc.Locale)
				// migrate import rejects these locales when it has to create a
				// localization, so report them here instead of passing a tree
				// the import step refuses.
				if issue := localeCreateIssue(loc.Locale); issue != nil {
					issues = append(issues, *issue)
				}
				issues = append(issues, validateVersionLocalization(loc)...)
			}

			for _, locale := range collectLocales(nil, nil, screenshotPlan) {
				if slices.Contains(locales, locale) {
					continue
				}
				locales = append(locales, locale)
				if issue := localeCreateIssue(locale); issue != nil {
					issues = append(issues, *issue)
				}
			}
			slices.Sort(locales)

			for _, loc := range appInfoLocs {
				issues = append(issues, validateAppInfoLocalization(loc)...)
			}

			// Count errors and warnings
			errorCount := 0
			warnCount := 0
			for _, issue := range issues {
				if issue.Severity == "error" {
					errorCount++
				} else {
					warnCount++
				}
			}

			result := &MigrateValidateResult{
				FastlaneDir: *fastlaneDir,
				Locales:     locales,
				Issues:      issues,
				Skipped:     skipped,
				ErrorCount:  errorCount,
				WarnCount:   warnCount,
				Valid:       errorCount == 0,
			}

			return printMigrateOutput(d, result, *output.Output, *output.Pretty)
		},
	}
}

// validateVersionLocalization checks version-level metadata for issues.
func validateVersionLocalization(loc FastlaneLocalization) []ValidationIssue {
	var issues []ValidationIssue

	descriptionLength := utf8.RuneCountInString(loc.Description)
	if descriptionLength > validation.LimitDescription {
		issues = append(issues, ValidationIssue{
			Locale:   loc.Locale,
			Field:    "description",
			Severity: "error",
			Message:  fmt.Sprintf("exceeds %d character limit", validation.LimitDescription),
			Length:   descriptionLength,
			Limit:    validation.LimitDescription,
		})
	}

	if issue := validation.KeywordFieldLengthIssue(loc.Keywords); issue != nil {
		limitUnit := strings.TrimSuffix(issue.Unit, "s")
		issues = append(issues, ValidationIssue{
			Locale:   loc.Locale,
			Field:    "keywords",
			Severity: "error",
			Message:  fmt.Sprintf("exceeds %d-%s limit", issue.Limit, limitUnit),
			Length:   issue.Length,
			Limit:    issue.Limit,
		})
	}

	whatsNewLength := utf8.RuneCountInString(loc.WhatsNew)
	if whatsNewLength > validation.LimitWhatsNew {
		issues = append(issues, ValidationIssue{
			Locale:   loc.Locale,
			Field:    "whatsNew",
			Severity: "error",
			Message:  fmt.Sprintf("exceeds %d character limit", validation.LimitWhatsNew),
			Length:   whatsNewLength,
			Limit:    validation.LimitWhatsNew,
		})
	}

	promotionalTextLength := utf8.RuneCountInString(loc.PromotionalText)
	if promotionalTextLength > validation.LimitPromotionalText {
		issues = append(issues, ValidationIssue{
			Locale:   loc.Locale,
			Field:    "promotionalText",
			Severity: "error",
			Message:  fmt.Sprintf("exceeds %d character limit", validation.LimitPromotionalText),
			Length:   promotionalTextLength,
			Limit:    validation.LimitPromotionalText,
		})
	}

	issues = append(issues, localizationURLIssue(loc.Locale, "supportUrl", loc.SupportURL)...)
	issues = append(issues, localizationURLIssue(loc.Locale, "marketingUrl", loc.MarketingURL)...)

	// Warn if description is empty (usually required)
	if loc.Description == "" {
		issues = append(issues, ValidationIssue{
			Locale:   loc.Locale,
			Field:    "description",
			Severity: "warning",
			Message:  "description is empty (usually required)",
		})
	}

	return issues
}

// validateAppInfoLocalization checks app-level metadata for issues.
func validateAppInfoLocalization(loc AppInfoFastlaneLocalization) []ValidationIssue {
	var issues []ValidationIssue

	nameLength := utf8.RuneCountInString(loc.Name)
	if nameLength > validation.LimitName {
		issues = append(issues, ValidationIssue{
			Locale:   loc.Locale,
			Field:    "name",
			Severity: "error",
			Message:  fmt.Sprintf("exceeds %d character limit", validation.LimitName),
			Length:   nameLength,
			Limit:    validation.LimitName,
		})
	}

	subtitleLength := utf8.RuneCountInString(loc.Subtitle)
	if subtitleLength > validation.LimitSubtitle {
		issues = append(issues, ValidationIssue{
			Locale:   loc.Locale,
			Field:    "subtitle",
			Severity: "error",
			Message:  fmt.Sprintf("exceeds %d character limit", validation.LimitSubtitle),
			Length:   subtitleLength,
			Limit:    validation.LimitSubtitle,
		})
	}

	return append(issues, localizationURLIssue(loc.Locale, "privacyPolicyUrl", loc.PrivacyURL)...)
}

// localizationURLIssue reports a URL that migrate import refuses to send.
func localizationURLIssue(locale, field, value string) []ValidationIssue {
	if err := shared.ValidateLocalizationURI(field, value); err != nil {
		return []ValidationIssue{{Locale: locale, Field: field, Severity: "error", Message: err.Error()}}
	}
	return nil
}
