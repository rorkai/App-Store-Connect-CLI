package assets

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/assetlibrary"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/localizations"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

// NewAssetsPreviewsListCommand returns the previews list subcommand.
func NewAssetsPreviewsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	localizationID := shared.BindResourceIDFlag(fs, "version-localization", "appStoreVersionLocalizations", "App Store version localization ID")
	shared.BindFlagAlias(fs, "localization-id", "version-localization")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID env)")
	version := fs.String("version", "", "App Store version ID or numeric version string (strings require --app or ASC_APP_ID)")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID")
	platform := fs.String("platform", "", "Platform: IOS, MAC_OS, TV_OS, VISION_OS (defaults to IOS with version strings; with version IDs requires --app or ASC_APP_ID)")
	locale := &singleLocaleValue{list: true}
	fs.Var(locale, "locale", "Localization locale (optional with --version or --version-id; omit to list every localization of the version)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc video-previews list (--version-localization \"VERSION_LOCALIZATION_ID\" | --version-id \"VERSION_ID\" [--locale \"LOCALE\"] | --app \"APP_ID\" --version \"VERSION\" [--locale \"LOCALE\"])",
		ShortHelp:  "List previews for a localization or a whole version.",
		LongHelp: `List previews for a localization or a whole version.

--version-localization is the App Store version localization resource ID
returned as data[].id by:
  asc localizations list --version "VERSION_ID" --output json --locale "en-US"
It is not the locale code such as en-US.

With --version or --version-id, --locale is optional. When it is omitted every
localization of the version is listed: JSON output fills the "localizations"
array with one entry per locale and leaves the top-level "versionLocalizationId"
and "sets" keys empty, and table output gains a leading Locale column. Pass
--locale to scope the listing to one localization.

Examples:
  asc video-previews list --version-localization "VERSION_LOCALIZATION_ID"
  asc video-previews list --version-id "VERSION_ID" --locale "en-US"
  asc video-previews list --app "123456789" --version "1.2.3"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RejectBlankFlags(fs, "version-localization", "app", "version", "version-id", "platform", "locale"); err != nil {
				return err
			}
			result, err := executePreviewListCommand(ctx, screenshotListCommandOptions{
				VersionLocalizationID: *localizationID,
				AppID:                 *appID,
				Version:               *version,
				VersionID:             *versionID,
				Platform:              *platform,
				Locale:                locale.value,
			}, d)
			if err != nil {
				if errors.Is(err, flag.ErrHelp) {
					return err
				}
				return fmt.Errorf("video-previews list: %w", err)
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func executePreviewListCommand(ctx context.Context, opts screenshotListCommandOptions, d *shared.Deps) (*asc.AppPreviewListResult, error) {
	target, err := resolveMediaListTarget(ctx, opts, d)
	if err != nil {
		return nil, err
	}
	ctx = target.readContext(ctx)
	if target.localizationID != "" {
		sets, err := fetchPreviewList(ctx, target.client, target.localizationID, d.Timeout)
		if err != nil {
			return nil, err
		}
		return &asc.AppPreviewListResult{VersionLocalizationID: target.localizationID, Locale: target.locale, Sets: sets}, nil
	}
	lists, err := fetchMediaListForAllLocalizations(d, "previews", target.versionID, target.localizations, func(locale, localizationID string) (asc.AppPreviewLocalizationListResult, error) {
		sets, err := fetchPreviewList(ctx, target.client, localizationID, d.Timeout)
		return asc.AppPreviewLocalizationListResult{Locale: locale, VersionLocalizationID: localizationID, Sets: sets}, err
	})
	if err != nil {
		return nil, err
	}
	return &asc.AppPreviewListResult{Sets: []asc.AppPreviewSetWithPreviews{}, Localizations: lists}, nil
}

func fetchPreviewList(ctx context.Context, client *asc.Client, localizationID string, requestContext asc.RequestContextFunc) ([]asc.AppPreviewSetWithPreviews, error) {
	requestCtx, cancel := requestContext(ctx)
	firstPage, err := client.GetAppStoreVersionLocalizationPreviewSets(requestCtx, localizationID, asc.WithAppStoreVersionLocalizationPreviewSetsIncludePreviews())
	cancel()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch sets: %w", err)
	}
	allPages, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		nextURL, err := client.ValidateNoRedirectReadContinuation(ctx, nextURL, "/v1/appStoreVersionLocalizations/"+url.PathEscape(localizationID)+"/appPreviewSets")
		if err != nil {
			return nil, err
		}
		requestCtx, cancel := requestContext(ctx)
		defer cancel()
		return client.GetAppStoreVersionLocalizationPreviewSets(requestCtx, "", asc.NextURL[asc.AppStoreVersionLocalizationPreviewSetsOption](nextURL))
	})
	if err != nil {
		return nil, fmt.Errorf("failed to fetch sets: %w", err)
	}
	setsResp, ok := allPages.(*asc.AppPreviewSetsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected sets response type %T", allPages)
	}
	return client.AppPreviewSetsWithPreviews(ctx, setsResp, requestContext)
}

type previewUploadDependencies struct {
	// AcquireUploadLock waits for other asc uploads on this machine; nil
	// uploads without waiting.
	AcquireUploadLock func(context.Context) (func(), error)
}

const maxPreviewsPerSet = 3

// NewAssetsPreviewsUploadCommand returns the previews upload subcommand.
func NewAssetsPreviewsUploadCommand(d *shared.Deps) *ffcli.Command {
	return assetsPreviewsUploadCommandWithDependencies(d, previewUploadDependencies{
		AcquireUploadLock: acquireAssetUploadLock(d),
	})
}

func assetsPreviewsUploadCommandWithDependencies(d *shared.Deps, deps previewUploadDependencies) *ffcli.Command {
	fs := d.NewFlagSet("upload", flag.ExitOnError)

	localizationID := shared.BindResourceIDFlag(fs, "version-localization", "appStoreVersionLocalizations", "App Store version localization ID")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID env); optional with a version ID; --replace needs the numeric ID")
	version := fs.String("version", "", "App Store version string or version ID; uploads every locale directory in --path")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID; uploads every locale directory in --path")
	platform := fs.String("platform", "", "Platform of the version: IOS, MAC_OS, TV_OS, VISION_OS (defaults to IOS for version strings; IDs use their actual platform)")
	locale := &singleLocaleValue{}
	fs.Var(locale, "locale", "Upload one locale of the version; --path then points at that locale's previews")
	path := fs.String("path", "", "Path to preview file or directory; with a version and no --locale, a directory with one folder per locale")
	deviceType := fs.String("device-type", "", "Device type (e.g., IPHONE_DUO or IPHONE_65)")
	skipExisting := fs.Bool("skip-existing", false, "Skip files whose MD5 checksum already exists in the target preview set")
	replace := fs.Bool("replace", false, "Replace all existing previews in the target set (requires --confirm)")
	confirm := fs.Bool("confirm", false, "Confirm the deletions performed by --replace (required with --replace)")
	dryRun := fs.Bool("dry-run", false, "Show what would be uploaded, skipped, or deleted without making changes")
	assetLibrary := fs.Bool("asset-library", false, "Upload to the Asset Library and place on the localization instead of using a preview set")
	placementGroup := fs.String("placement-group", "", "Placement group to use with --asset-library (defaults to the group Apple publishes for --device-type)")
	timeCode := fs.String("time-code", "", "Poster frame timecode, set after Apple finishes processing each video HH:MM:SS:FF, where FF is a frame number (e.g., 00:00:05:00); not available with --asset-library")
	noWait := fs.Bool("no-wait", false, "Return once each preview is uploaded and committed instead of waiting for its asset delivery state to reach COMPLETE; check later with `asc video-previews list --version-localization VERSION_LOCALIZATION_ID`")
	pollInterval := shared.BindMediaPollIntervalFlag(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "upload",
		ShortUsage: "asc video-previews upload (--version-localization \"VERSION_LOCALIZATION_ID\" | --app \"APP_ID\" (--version \"1.2.3\" | --version-id \"VERSION_ID\") [--locale \"en-US\"]) --path \"./previews\" --device-type \"IPHONE_65\"",
		ShortHelp:  "Upload previews for one or more localizations.",
		LongHelp: `Upload previews for one or more localizations.

--app with --version or --version-id uploads to every language in one run.
--path then holds one folder per locale, with the videos for --device-type
directly in it, such as ./previews/en-US/01-intro.mp4. Several device types
share video sizes, so asc does not sort videos by device: a video in a deeper
folder is an error. For ./previews/iphone/en-US, pass --path ./previews/iphone.
Hidden files are ignored and other files are skipped with a warning. With
--locale, --path points at that locale's file or folder. The version must have a
localization for every locale. With a version ID, --app may be omitted unless
--replace is set; --replace needs the numeric app ID.

Such a run first reads every language and stops before any change if one cannot
be uploaded. It then uploads the files of all languages before it waits for App
Store Connect to process them. In a full set, --replace still waits for a new
preview before it deletes the next old one. A failure in one language does not
stop the others. The receipt has one "localizations" entry per language with its
results, failures and error; the command exits non-zero if any failed. A file
that was uploaded but could not be processed counts as failed. Preview the
uploads and deletions of every language with --dry-run. ASC_UPLOAD_TIMEOUT covers
the uploads and the processing of one language; the time it waits for other
languages does not count.

--version-localization is the App Store version localization resource ID
returned as data[].id by:
  asc localizations list --version "VERSION_ID" --output json --locale "en-US"
It is not the locale code such as en-US.
Each preview set supports at most three files.

--asset-library uses Apple's Asset Library instead of the deprecated preview
sets; preview sets stay the default. It requires ffprobe (FFmpeg). Sorted files
are validated against Apple's current specifications, uploaded one at a time
(ASC_UPLOAD_TIMEOUT bounds each file, default 30m), placed in the placement
group Apple publishes for --device-type, then ordered after the group's existing
placements. Existing placements are kept. If upload or placement fails, the
command exits non-zero and prints a receipt with each file's asset and placement
ID. Nothing is deleted automatically; inspect the placements before retrying.
Use --dry-run to see the library, group and capacity without changing anything.

--no-wait returns once each preview is uploaded and committed instead of
waiting for its asset delivery state to reach COMPLETE; check later with
asc video-previews list --version-localization VERSION_LOCALIZATION_ID.
--no-wait cannot be combined with --asset-library, --time-code, or
--poll-interval.

--replace deletes the existing previews only after App Store Connect processed the
videos of the new ones, which can take minutes, so a refused file leaves them in
place. When the set has no room for both, it deletes the last existing preview
right before each file that needs its slot, and keeps the new previews already
accepted if a later file is refused. With --no-wait it deletes them once the new
ones are uploaded. If only the poster frame or the order cannot be set, the
existing previews not yet deleted stay next to the new ones; the error names them
and the command that deletes them.

If App Store Connect does not finish processing before ASC_UPLOAD_TIMEOUT, the
command exits non-zero and removes the previews it uploaded, so running it again
does not add them twice. With --skip-existing or --replace it keeps them; rerun
with --skip-existing and without --replace or --confirm to upload any remaining files.

Files are uploaded in name order. Numbers in names count as numbers, so 2.mp4
comes before 10.mp4.

--time-code sets the poster frame of every uploaded file after Apple finishes
processing its video, which can take minutes and counts against
ASC_UPLOAD_TIMEOUT, then checks that Apple reports the requested value.
The format is HH:MM:SS:FF, where FF is a frame number. If processing fails or does
not finish in time, or Apple rejects or does not keep the value, the command
exits non-zero with a failure in the receipt, but the delivered preview is
kept; retry with asc video-previews set-poster-frame. Files skipped by
--skip-existing keep their poster frame. --asset-library does not support it.

Only one asc upload runs at a time on a machine. While another screenshots or
video-previews upload is running, this command waits up to 30 minutes before
it sends any request; ASC_UPLOAD_LOCK=0 skips the wait.

Examples:
  asc video-previews upload --app "123456789" --version "1.2.3" --path "./previews" --device-type "IPHONE_67" --dry-run
  asc video-previews upload --app "123456789" --version "1.2.3" --path "./previews" --device-type "IPHONE_67" --skip-existing
  asc video-previews upload --app "123456789" --version "1.2.3" --path "./previews" --device-type "IPHONE_67" --replace --confirm
  asc video-previews upload --app "123456789" --version "1.2.3" --locale "en-US" --path "./previews/en-US" --device-type "IPHONE_67"
  asc video-previews upload --version-localization "VERSION_LOCALIZATION_ID" --path "./previews/duo.mp4" --device-type "IPHONE_DUO" --asset-library --dry-run
  asc video-previews upload --version-localization "VERSION_LOCALIZATION_ID" --path "./previews/duo.mp4" --device-type "IPHONE_DUO" --asset-library
  asc video-previews upload --version-localization "VERSION_LOCALIZATION_ID" --path "./previews/duo.mp4" --device-type "IPHONE_DUO"
  asc video-previews upload --version-localization "VERSION_LOCALIZATION_ID" --path "./previews" --device-type "IPHONE_65"
  asc video-previews upload --version-localization "VERSION_LOCALIZATION_ID" --path "./previews/preview.mov" --device-type "IPHONE_65"
  asc video-previews upload --version-localization "VERSION_LOCALIZATION_ID" --path "./previews/preview.mov" --device-type "IPHONE_65" --no-wait
  asc video-previews upload --version-localization "VERSION_LOCALIZATION_ID" --path "./previews/preview.mov" --device-type "IPHONE_65" --time-code "00:00:05:00"
  asc video-previews upload --version-localization "VERSION_LOCALIZATION_ID" --path "./previews" --device-type "IPHONE_65" --skip-existing
  asc video-previews upload --version-localization "VERSION_LOCALIZATION_ID" --path "./previews" --device-type "IPHONE_65" --replace --confirm
  asc video-previews upload --version-localization "VERSION_LOCALIZATION_ID" --path "./previews" --device-type "IPHONE_65" --replace --dry-run
  asc video-previews upload --version-localization "VERSION_LOCALIZATION_ID" --path "./previews" --device-type "IPHONE_65" --skip-existing --dry-run`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			ctx, pollErr := pollInterval.ApplyWith(ctx, d)
			if pollErr != nil {
				return pollErr
			}
			locID := strings.TrimSpace(*localizationID)
			versionOptions := previewVersionUploadOptions{
				App: *appID, Version: *version, VersionID: *versionID, Platform: *platform, Locale: locale.String(), Replace: *replace,
			}
			versionMode := versionOptions.requested()
			if err := d.RejectBlankFlags(fs, "app", "version", "version-id", "platform", "locale"); err != nil {
				return err
			}
			if versionMode {
				// A blank ID must not turn the upload of one localization into a whole version.
				if err := d.RejectBlankFlags(fs, "version-localization"); err != nil {
					return err
				}
			}
			if locID == "" && !versionMode {
				return d.WithUsageHint(d.RequiredFlag("--version-localization"), "Pass --version-localization VERSION_LOCALIZATION_ID, or upload to every language of a version with --app APP_ID --version VERSION.")
			}
			var versionRequest previewVersionUpload
			if versionMode {
				if locID != "" {
					return shared.WithDiagnostic(d.UsageError("--version-localization cannot be combined with --app, --version, --version-id, --platform, or --locale"), shared.DiagnosticConflictingInput, "--version-localization")
				}
				if *assetLibrary {
					return shared.WithDiagnostic(d.UsageError("--asset-library requires --version-localization"), shared.DiagnosticRequiredInputMissing, "--version-localization")
				}
				var err error
				if versionRequest, err = versionOptions.parse(d); err != nil {
					return err
				}
			}
			pathValue := strings.TrimSpace(*path)
			if pathValue == "" {
				return d.RequiredFlag("--path")
			}
			deviceValue := strings.TrimSpace(*deviceType)
			if deviceValue == "" {
				return d.RequiredFlag("--device-type")
			}
			if err := validateLibraryUploadFlags(d, *assetLibrary, *placementGroup, *skipExisting, *replace); err != nil {
				return err
			}
			if *skipExisting && *replace {
				return mediaUploadModeConflict(d)
			}
			if *replace && !*dryRun && !*confirm {
				fmt.Fprintln(d.IO.ErrOut, "Error: --confirm is required to delete existing previews with --replace")
				return d.WithUsageHint(shared.MissingRequiredUsageError("--confirm"), "--replace deletes every existing preview in the target set. Preview the changes with --replace --dry-run, then rerun with --replace --confirm.")
			}
			if *confirm && !*replace {
				return d.UsageError("--confirm only applies to --replace")
			}
			if *noWait && *assetLibrary {
				return d.InvalidUsageError("--no-wait cannot be combined with --asset-library; use asc asset-library videos upload --no-wait")
			}
			if *noWait && shared.FlagProvided(fs, "poll-interval") {
				return d.InvalidUsageError("--no-wait cannot be combined with --poll-interval")
			}
			frameTimeCode := strings.TrimSpace(*timeCode)
			if shared.FlagProvided(fs, "time-code") {
				if *assetLibrary {
					return d.InvalidUsageError("--time-code cannot be combined with --asset-library; set the poster frame with asc asset-library videos set-poster-frame")
				}
				if *noWait {
					return d.InvalidUsageError("--no-wait cannot be combined with --time-code; set the poster frame later with asc video-previews set-poster-frame")
				}
				if !ValidPreviewFrameTimeCode(frameTimeCode) {
					return d.InvalidUsageError("--time-code must be in HH:MM:SS:FF format, where FF is a frame number (e.g., 00:00:05:00)")
				}
			}

			previewType, err := normalizePreviewType(deviceValue)
			if err != nil {
				return invalidDeviceTypeError(fmt.Errorf("video-previews upload: %w", err))
			}

			if versionMode {
				versionRequest.path, versionRequest.previewType, versionRequest.timeCode = pathValue, previewType, frameTimeCode
				versionRequest.skipExisting, versionRequest.dryRun, versionRequest.noWait = *skipExisting, *dryRun, *noWait
				result, err := uploadVersionPreviews(ctx, d, versionRequest, deps)
				if result != nil {
					if printErr := d.PrintOutput(result, *output.Output, *output.Pretty); printErr != nil {
						return printErr
					}
				}
				if err != nil {
					return fmt.Errorf("video-previews upload: %w", err)
				}
				return nil
			}

			files, err := collectAssetFiles(d.OSPath(pathValue))
			if err != nil {
				return ClassifyMediaInputError(fmt.Errorf("video-previews upload: %w", err), "--path")
			}
			if err := validatePreviewFiles(files, !*skipExisting); err != nil {
				return ClassifyMediaInputError(fmt.Errorf("video-previews upload: %w", err), "--path")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("video-previews upload: %w", err)
			}

			defer client.CloseUploadConnections()
			if !*dryRun && deps.AcquireUploadLock != nil {
				release, err := deps.AcquireUploadLock(ctx)
				if err != nil {
					return fmt.Errorf("video-previews upload: %w", err)
				}
				defer release()
			}

			if *assetLibrary {
				result, err := assetlibrary.UploadToLocalizationWith(ctx, d, client, assetlibrary.LocalizationUpload{
					Command: "video-previews upload", LocalizationID: locID, PlacementType: "APP_PREVIEW", Slot: previewType,
					PlacementGroup: strings.TrimSpace(*placementGroup), Files: files, DryRun: *dryRun,
				})
				if result != nil {
					if printErr := d.PrintOutput(result, *output.Output, *output.Pretty); printErr != nil {
						return printErr
					}
				}
				if err != nil {
					return fmt.Errorf("video-previews upload: %w", err)
				}
				return nil
			}

			ctx = context.WithValue(ctx, previewUploadModeKey{}, previewUploadMode{noWait: *noWait, posterFrame: frameTimeCode != ""})
			result, err := uploadPreviews(ctx, d, client, locID, previewType, files, *skipExisting, *replace, *dryRun, frameTimeCode)
			if hasAppPreviewUploadResultOutput(result) {
				if printErr := d.PrintOutput(&result, *output.Output, *output.Pretty); printErr != nil {
					return printErr
				}
			}
			if err != nil {
				return fmt.Errorf("video-previews upload: %w", err)
			}

			return nil
		},
	}
}

var errPreviewHasNoVideo = mediaNotReadyError{"preview has no videoUrl"}

type previewDownloadItem struct {
	ID          string `json:"id"`
	PreviewType string `json:"previewType,omitempty"`
	FileName    string `json:"fileName,omitempty"`
	URL         string `json:"url,omitempty"`
	OutputPath  string `json:"outputPath"`

	ContentType  string `json:"contentType,omitempty"`
	BytesWritten int64  `json:"bytesWritten,omitempty"`

	relPath string
}

type previewDownloadFailure struct {
	ID          string `json:"id,omitempty"`
	PreviewType string `json:"previewType,omitempty"`
	URL         string `json:"url,omitempty"`
	OutputPath  string `json:"outputPath,omitempty"`
	Error       string `json:"error"`
}

type previewDownloadResult struct {
	VersionLocalizationID string `json:"versionLocalizationId,omitempty"`
	OutputDir             string `json:"outputDir,omitempty"`
	Overwrite             bool   `json:"overwrite"`

	Total      int `json:"total"`
	Downloaded int `json:"downloaded"`
	Failed     int `json:"failed"`

	Items    []previewDownloadItem    `json:"items,omitempty"`
	Failures []previewDownloadFailure `json:"failures,omitempty"`
}

// NewAssetsPreviewsDownloadCommand returns the previews download subcommand.
func NewAssetsPreviewsDownloadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("download", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "id", "appPreviews", "Preview ID to download")
	localizationID := shared.BindResourceIDFlag(fs, "version-localization", "appStoreVersionLocalizations", "App Store version localization ID (download all previews)")
	outputPath := fs.String("output", "", "Output file path (required with --id); with --output-dir, the summary format: json, table, markdown")
	outputDir := fs.String("output-dir", "", "Output directory (required with --version-localization)")
	overwrite := fs.Bool("overwrite", false, "Overwrite existing files")
	format := shared.BindOutputFlagsWith(fs, "format", "json", "Summary output format: json (default), table, markdown")

	return &ffcli.Command{
		Name:       "download",
		ShortUsage: "asc video-previews download (--id \"PREVIEW_ID\" --output \"./preview.mov\") | (--version-localization \"VERSION_LOCALIZATION_ID\" --output-dir \"./previews\")",
		ShortHelp:  "Download App Store app preview videos to disk.",
		LongHelp: `Download App Store app preview videos to disk.

--version-localization is the App Store version localization resource ID
returned as data[].id by:
  asc localizations list --version "VERSION_ID" --output json --locale "en-US"
It is not the locale code such as en-US.

App Store Connect exposes processed previews only as HLS streaming playlists,
not as the original video file. With --version-localization, playlists are
saved with a .m3u8 extension. With --id, the file is written to --output as
given and a warning notes that it is a .m3u8 playlist.

Examples:
  asc video-previews download --id "PREVIEW_ID" --output "./preview.mov"
  asc video-previews download --version-localization "VERSION_LOCALIZATION_ID" --output-dir "./previews"
  asc video-previews download --version-localization "VERSION_LOCALIZATION_ID" --output-dir "./previews" --overwrite`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			outputFile, err := downloadOutputPath(d, fs, *id, *outputPath, *outputDir, format)
			if err != nil {
				return err
			}
			idValue := strings.TrimSpace(*id)
			locID := strings.TrimSpace(*localizationID)

			if idValue == "" && locID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --id or --version-localization is required")
				return shared.MissingRequiredUsageError("")
			}
			if idValue != "" && locID != "" {
				return d.InvalidUsageError("--id and --version-localization are mutually exclusive")
			}

			outputFile = strings.TrimSpace(outputFile)
			outputDirValue := strings.TrimSpace(*outputDir)
			if idValue != "" {
				if outputFile == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --output is required with --id")
					return shared.MissingRequiredUsageError("--output")
				}
				if strings.HasSuffix(outputFile, string(filepath.Separator)) {
					return d.InvalidUsageError("--output must be a file path")
				}
			}
			if locID != "" {
				if outputDirValue == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --output-dir is required with --version-localization")
					return shared.MissingRequiredUsageError("--output-dir")
				}
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("video-previews download: %w", err)
			}

			cleanOutputDir := ""
			if outputDirValue != "" {
				cleanOutputDir = filepath.Clean(outputDirValue)
			}
			result := &previewDownloadResult{
				VersionLocalizationID: locID,
				OutputDir:             cleanOutputDir,
				Overwrite:             *overwrite,
			}

			items := make([]previewDownloadItem, 0, 8)
			var outputRoot *rootfs.Root
			var failureCause error
			outputParameter := "--output"

			if idValue != "" {
				requestCtx, cancel := d.Timeout(ctx)
				resp, err := client.GetAppPreview(requestCtx, idValue)
				cancel()
				if err != nil {
					return fmt.Errorf("video-previews download: failed to fetch preview: %w", err)
				}

				downloadURL := strings.TrimSpace(resp.Data.Attributes.VideoURL)
				if downloadURL == "" {
					items = append(items, previewDownloadItem{
						ID:         idValue,
						FileName:   strings.TrimSpace(resp.Data.Attributes.FileName),
						OutputPath: outputFile,
					})
					result.Items = items
					result.Failures = append(result.Failures, previewDownloadFailure{
						ID:         idValue,
						OutputPath: outputFile,
						Error:      errPreviewHasNoVideo.Error(),
					})
					result.Total = 1
					result.Failed = 1

					if err := d.PrintOutputWithRenderers(
						result,
						*format.Output,
						*format.Pretty,
						func() error { return renderPreviewDownloadResult(d.IO.Out, result, false) },
						func() error { return renderPreviewDownloadResult(d.IO.Out, result, true) },
					); err != nil {
						return err
					}
					return mediaDownloadFailure("video-previews download: 1 file failed", errPreviewHasNoVideo, "--output")
				}

				items = append(items, previewDownloadItem{
					ID:         idValue,
					FileName:   strings.TrimSpace(resp.Data.Attributes.FileName),
					URL:        downloadURL,
					OutputPath: outputFile,
				})
			} else {
				outputParameter = "--output-dir"
				root, err := rootfs.New(d.OSPath(outputDirValue))
				if err != nil {
					return shared.ClassifyLocalFileError(fmt.Errorf("video-previews download: failed to prepare output directory: %w", err), "--output-dir", shared.DiagnosticInvalidInput)
				}
				if err := root.MkdirAll(".", 0o755); err != nil {
					_ = root.Close()
					return shared.ClassifyLocalFileError(fmt.Errorf("video-previews download: failed to prepare output directory: %w", err), "--output-dir", shared.DiagnosticInvalidInput)
				}
				defer root.Close()
				outputRoot = &root

				requestCtx, cancel := d.Timeout(ctx)
				firstPage, err := client.GetAppStoreVersionLocalizationPreviewSets(requestCtx, locID, asc.WithAppStoreVersionLocalizationPreviewSetsIncludePreviews())
				cancel()
				if err != nil {
					return fmt.Errorf("video-previews download: failed to fetch sets: %w", err)
				}
				allPages, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					requestCtx, cancel := d.Timeout(ctx)
					defer cancel()
					return client.GetAppStoreVersionLocalizationPreviewSets(requestCtx, "", asc.NextURL[asc.AppStoreVersionLocalizationPreviewSetsOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("video-previews download: failed to fetch sets: %w", err)
				}
				setsResp, ok := allPages.(*asc.AppPreviewSetsResponse)
				if !ok {
					return fmt.Errorf("video-previews download: unexpected sets response type %T", allPages)
				}
				includedPreviews := asc.IncludedAppPreviews(setsResp)

				sets := make([]asc.Resource[asc.AppPreviewSetAttributes], 0, len(setsResp.Data))
				sets = append(sets, setsResp.Data...)
				sort.Slice(sets, func(i, j int) bool {
					ti := strings.ToUpper(strings.TrimSpace(sets[i].Attributes.PreviewType))
					tj := strings.ToUpper(strings.TrimSpace(sets[j].Attributes.PreviewType))
					if ti == tj {
						return sets[i].ID < sets[j].ID
					}
					return ti < tj
				})

				for _, set := range sets {
					previewType := strings.TrimSpace(set.Attributes.PreviewType)
					safePreviewType := shared.SanitizePathSegment(previewType)
					if safePreviewType == "" {
						safePreviewType = "unknown"
					}

					previews, ok := includedPreviews[set.ID]
					if !ok {
						fetched, err := client.GetAllAppPreviews(ctx, set.ID, d.Timeout)
						if err != nil {
							return fmt.Errorf("video-previews download: failed to fetch previews for set %s: %w", set.ID, err)
						}

						requestCtx, cancel := d.Timeout(ctx)
						orderedIDs, err := getOrderedAppPreviewIDs(requestCtx, client, set.ID)
						cancel()
						if err != nil {
							return fmt.Errorf("video-previews download: failed to fetch preview order for set %s: %w", set.ID, err)
						}
						previews = orderMediaForDownload(fetched, orderedIDs, func(a asc.AppPreviewAttributes) string { return a.FileName })
					}

					for idx, preview := range previews {
						safePreviewID := shared.SanitizePathSegment(preview.ID)
						if safePreviewID == "" {
							safePreviewID = fmt.Sprintf("item-%d", idx+1)
						}
						base := sanitizeBaseFileName(preview.Attributes.FileName)
						if base == "" {
							base = safePreviewID
						}
						if base == "" {
							base = fmt.Sprintf("preview-%d.mov", idx+1)
						}

						destName := fmt.Sprintf("%02d_%s_%s", idx+1, safePreviewID, base)
						relPath := filepath.Join(safePreviewType, destName)
						destPath := filepath.Join(outputDirValue, relPath)

						videoURL := strings.TrimSpace(preview.Attributes.VideoURL)
						var fetchErr error = errPreviewHasNoVideo
						if videoURL == "" {
							requestCtx, cancel := d.Timeout(ctx)
							full, err := client.GetAppPreview(requestCtx, preview.ID)
							cancel()
							if err != nil {
								fetchErr = fmt.Errorf("failed to fetch preview details: %w", err)
							} else {
								videoURL = strings.TrimSpace(full.Data.Attributes.VideoURL)
							}
						}

						if videoURL == "" {
							failureCause = cmp.Or(failureCause, fetchErr)
							items = append(items, previewDownloadItem{
								ID:          strings.TrimSpace(preview.ID),
								PreviewType: previewType,
								FileName:    strings.TrimSpace(preview.Attributes.FileName),
								OutputPath:  destPath,
								relPath:     relPath,
							})
							result.Failures = append(result.Failures, previewDownloadFailure{
								ID:          strings.TrimSpace(preview.ID),
								PreviewType: previewType,
								OutputPath:  destPath,
								Error:       fetchErr.Error(),
							})
							continue
						}

						items = append(items, previewDownloadItem{
							ID:          strings.TrimSpace(preview.ID),
							PreviewType: previewType,
							FileName:    strings.TrimSpace(preview.Attributes.FileName),
							URL:         videoURL,
							OutputPath:  destPath,
							relPath:     relPath,
						})
					}
				}
			}

			for i := range items {
				item := &items[i]
				if strings.TrimSpace(item.URL) == "" {
					continue
				}
				requestedPath := item.OutputPath
				requestedRelPath := item.relPath
				resolvePath := func(contentType string) string {
					if idValue == "" && IsHLSPlaylist(contentType, item.URL) {
						return strings.TrimSuffix(requestedPath, filepath.Ext(requestedPath)) + ".m3u8"
					}
					return requestedPath
				}
				resolveRelPath := func(contentType string) string {
					if idValue == "" && IsHLSPlaylist(contentType, item.URL) {
						return strings.TrimSuffix(requestedRelPath, filepath.Ext(requestedRelPath)) + ".m3u8"
					}
					return requestedRelPath
				}

				downloadCtx, cancel := d.DownloadTimeout(ctx)
				var (
					written     int64
					contentType string
					err         error
				)
				if outputRoot != nil {
					written, contentType, err = downloadURLToResolvedFileInRoot(downloadCtx, d, item.URL, outputRoot, resolveRelPath, *overwrite)
				} else {
					written, contentType, err = downloadURLToResolvedFile(downloadCtx, d, item.URL, resolvePath, *overwrite)
				}
				cancel()
				item.OutputPath = resolvePath(contentType)
				if err != nil {
					failureCause = cmp.Or(failureCause, err)
					result.Failures = append(result.Failures, previewDownloadFailure{
						ID:          item.ID,
						PreviewType: item.PreviewType,
						URL:         item.URL,
						OutputPath:  item.OutputPath,
						Error:       err.Error(),
					})
					continue
				}

				item.BytesWritten = written
				item.ContentType = contentType
				result.Downloaded++
				if idValue != "" && IsHLSPlaylist(contentType, item.URL) && !strings.EqualFold(filepath.Ext(item.OutputPath), ".m3u8") {
					fmt.Fprintf(d.IO.ErrOut, "Warning: App Store Connect only exposes an HLS streaming playlist for previews; %s is a .m3u8 playlist, not a video file\n", item.OutputPath)
				}
			}

			result.Items = items
			result.Total = len(items)
			result.Failed = len(result.Failures)

			if err := d.PrintOutputWithRenderers(
				result,
				*format.Output,
				*format.Pretty,
				func() error { return renderPreviewDownloadResult(d.IO.Out, result, false) },
				func() error { return renderPreviewDownloadResult(d.IO.Out, result, true) },
			); err != nil {
				return err
			}

			if result.Failed > 0 {
				return mediaDownloadFailure(fmt.Sprintf("video-previews download: %d file(s) failed", result.Failed), failureCause, outputParameter)
			}
			return nil
		},
	}
}

// IsHLSPlaylist reports whether a preview download is an HLS playlist; pass an
// empty contentType to decide from the URL alone before downloading.
func IsHLSPlaylist(contentType, rawURL string) bool {
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil {
		switch strings.ToLower(mediaType) {
		case "application/vnd.apple.mpegurl", "audio/mpegurl":
			return true
		}
	}
	parsed, err := url.Parse(rawURL)
	return err == nil && strings.EqualFold(path.Ext(parsed.Path), ".m3u8")
}

func renderPreviewDownloadResult(w io.Writer, result *previewDownloadResult, markdown bool) error {
	if result == nil {
		return fmt.Errorf("result is nil")
	}

	render := asc.RenderTableTo
	if markdown {
		render = asc.RenderMarkdownTo
	}

	render(w,
		[]string{"Version Localization", "Output Dir", "Overwrite", "Total", "Downloaded", "Failed"},
		[][]string{{
			result.VersionLocalizationID,
			result.OutputDir,
			fmt.Sprintf("%t", result.Overwrite),
			fmt.Sprintf("%d", result.Total),
			fmt.Sprintf("%d", result.Downloaded),
			fmt.Sprintf("%d", result.Failed),
		}},
	)

	if len(result.Items) > 0 {
		rows := make([][]string, 0, len(result.Items))
		for _, item := range result.Items {
			rows = append(rows, []string{
				item.ID,
				item.PreviewType,
				item.FileName,
				item.OutputPath,
				fmt.Sprintf("%d", item.BytesWritten),
			})
		}
		render(w, []string{"ID", "Preview Type", "File Name", "Output Path", "Bytes"}, rows)
	}

	if len(result.Failures) > 0 {
		rows := make([][]string, 0, len(result.Failures))
		for _, f := range result.Failures {
			rows = append(rows, []string{
				f.ID,
				f.PreviewType,
				f.OutputPath,
				f.Error,
			})
		}
		render(w, []string{"ID", "Preview Type", "Output Path", "Error"}, rows)
	}

	return nil
}

// NewAssetsPreviewsDeleteCommand returns the preview delete subcommand.
func NewAssetsPreviewsDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:       d,
		Name:       "delete",
		ShortUsage: "asc video-previews delete --id \"PREVIEW_ID\" --confirm",
		ShortHelp:  "Delete a preview by ID.",
		LongHelp: `Delete a preview by ID.

Examples:
  asc video-previews delete --id "PREVIEW_ID" --confirm`,
		IDFlag:            "id",
		IDUsage:           "Preview ID",
		IDType:            "appPreviews",
		DeleteErrorPrefix: "video-previews delete",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteAppPreview(ctx, id)
		},
		Result: func(id string) any {
			return &asc.AssetDeleteResult{ID: id, Deleted: true}
		},
	})
}

// NewAssetsPreviewsSetPosterFrameCommand returns the set-poster-frame subcommand.
func NewAssetsPreviewsSetPosterFrameCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("set-poster-frame", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "id", "appPreviews", "Preview ID")
	timeCode := fs.String("time-code", "", "Poster frame timecode HH:MM:SS:FF, where FF is a frame number (e.g., 00:00:05:00)")
	wait := fs.Bool("wait", false, "Wait until App Store Connect has processed the video, then set the poster frame")
	timeout := fs.Duration("timeout", posterFrameWaitTimeout, "Maximum time to wait with --wait")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "set-poster-frame",
		ShortUsage: `asc video-previews set-poster-frame --id "PREVIEW_ID" --time-code "00:00:05:00" [--wait]`,
		ShortHelp:  "Set the poster frame timecode for a preview.",
		LongHelp: `Set the poster frame timecode for a preview.

The poster frame is the still image shown before the video plays on the
App Store product page. The timecode format is HH:MM:SS:FF, where FF is a
frame number.

App Store Connect refuses a poster frame while it processes the video, which
can take minutes after the upload. --wait waits for that first, up to --timeout.

Examples:
  asc video-previews set-poster-frame --id "PREVIEW_ID" --time-code "00:00:05:00"
  asc video-previews set-poster-frame --id "PREVIEW_ID" --time-code "00:00:05:00" --wait`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			previewID := strings.TrimSpace(*id)
			if previewID == "" {
				return d.RequiredFlag("--id")
			}
			tc := strings.TrimSpace(*timeCode)
			if tc == "" {
				return d.RequiredFlag("--time-code")
			}
			if !ValidPreviewFrameTimeCode(tc) {
				fmt.Fprintln(d.IO.ErrOut, "Error: --time-code must be in HH:MM:SS:FF format, where FF is a frame number (e.g., 00:00:05:00)")
				return flag.ErrHelp
			}
			if shared.FlagProvided(fs, "timeout") && !*wait {
				return d.UsageError("--timeout requires --wait")
			}
			if *timeout <= 0 {
				return d.InvalidUsageError("--timeout must be greater than 0")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("video-previews set-poster-frame: %w", err)
			}

			if *wait {
				result, err := setPosterFrameAfterProcessing(ctx, client, previewID, tc, *timeout)
				if err != nil {
					return withPosterFrameStateFacts(ctx, d, client, previewID, fmt.Errorf("video-previews set-poster-frame: %w", err))
				}
				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			result, err := client.SetAppPreviewFrameTimeCode(requestCtx, previewID, tc)
			if err != nil {
				return withPosterFrameStateFacts(ctx, d, client, previewID, fmt.Errorf("video-previews set-poster-frame: %w", err))
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

const posterFrameWaitTimeout = 30 * time.Minute

func setPosterFrameAfterProcessing(ctx context.Context, client *asc.Client, previewID, timeCode string, timeout time.Duration) (*asc.AppPreviewResponse, error) {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	preview, err := setAndConfirmPreviewFrame(waitCtx, client, previewID, timeCode, nil)
	if err != nil && ctx.Err() == nil && errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
		err = shared.MarkTimeoutFlagDeadline(shared.WithJSONRecoveryHint(
			fmt.Errorf("the poster frame of preview %s was not confirmed within --timeout %s: %w", previewID, timeout, err),
			"Read videoDeliveryState and previewFrameTimeCode with asc api GET /v1/appPreviews/PREVIEW_ID, then rerun with a longer --timeout if the poster frame is not set."))
	}
	return preview, err
}

const (
	posterFrameProcessingHint shared.JSONHint = "Apple is still processing this preview's video and accepts a poster frame only afterwards. Rerun the same command with --wait, or check its videoDeliveryState with asc api GET /v1/appPreviews/PREVIEW_ID and retry once it is COMPLETE."
	posterFrameFailedHint     shared.JSONHint = "This preview's video failed processing, so waiting does not help. Delete it with asc video-previews delete --id PREVIEW_ID --confirm and upload the video again."
	posterFrameReadyHint      shared.JSONHint = "This preview's video finished processing, so waiting does not help. App Store Connect changes a preview only while the version, custom product page version or experiment it belongs to is editable."
	posterFrameEditableHint   shared.JSONHint = "The App Store version this preview belongs to is not editable, but another version is. Find it with asc versions list --app APP_ID and set the poster frame on its preview, which has its own ID."
	posterFrameInFlightHint   shared.JSONHint = "The App Store version this preview belongs to is not editable, and App Store Connect creates no new version on its platform until the version in progress is released or leaves review. Find that version with asc versions list --app APP_ID --platform PLATFORM."
	posterFrameCreateNextHint shared.JSONHint = "The App Store version this preview belongs to is not editable, and no version on its platform is. Create the next one with asc versions create --app APP_ID --version NEXT_VERSION --platform PLATFORM."
)

// withPosterFrameStateFacts says which state made App Store Connect refuse a
// poster frame: the preview's video, or the App Store version that owns the
// preview. The reads are best effort; when one fails, err is returned
// unchanged or explained by what was read.
func withPosterFrameStateFacts(ctx context.Context, d *shared.Deps, client *asc.Client, previewID string, err error) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if errfmt.PosterFrameRefused(err) || !ok || apiErr.StatusCode != http.StatusConflict ||
		!slices.ContainsFunc(apiErr.AllCodes, func(code string) bool { return strings.HasPrefix(code, "STATE_ERROR") }) {
		return err
	}
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	preview, readErr := client.GetAppPreview(requestCtx, previewID)
	if readErr != nil {
		return err
	}
	video := previewVideoState(preview.Data.Attributes)
	if video == nil {
		return err
	}
	switch video.State {
	case "UPLOAD_COMPLETE", "PROCESSING":
		return shared.WithRecoveryHints(err, fmt.Sprintf("Apple is still processing the video of preview %s (videoDeliveryState %s) and accepts a poster frame only afterwards. Rerun the same command with --wait, or check it with `asc api GET /v1/appPreviews/%s` and retry once it is COMPLETE.",
			previewID, video.State, previewID), posterFrameProcessingHint)
	case "FAILED":
		return shared.WithRecoveryHints(err, fmt.Sprintf("The video of preview %s failed processing, so waiting does not help. Delete it with `asc video-previews delete --id %s --confirm` and upload the video again.",
			previewID, previewID), posterFrameFailedHint)
	case "COMPLETE":
	default:
		return err
	}
	localizationID := ""
	if setID := screenshotRelatedID(requestCtx, client, "/v1/appPreviews/", previewID, "appPreviewSet"); setID != "" {
		localizationID = screenshotRelatedID(requestCtx, client, "/v1/appPreviewSets/", setID, "appStoreVersionLocalization")
	}
	var owner localizations.VersionLocalizationOwner
	locked := false
	if localizationID != "" {
		owner, locked = localizations.NotEditableVersionLocalizationOwner(requestCtx, client, localizationID)
	}
	if !locked {
		return shared.WithRecoveryHints(err, fmt.Sprintf("The video of preview %s is COMPLETE, so waiting does not help. App Store Connect changes a preview only while the version, custom product page version or experiment it belongs to is editable.", previewID), posterFrameReadyHint)
	}
	line := fmt.Sprintf("Preview %s belongs to version %s (%s, id %s), which is %s, and App Store Connect changes previews only on an editable version.",
		previewID, owner.VersionString, owner.Platform, owner.VersionID, owner.State)
	hint := posterFrameEditableHint
	switch {
	case owner.EditableLocalizationID != "":
		line += fmt.Sprintf(" Version %s (%s) is editable: find its preview with `asc video-previews list --version-localization %s` and set the poster frame there.", owner.EditableVersionString, owner.EditableState, owner.EditableLocalizationID)
	case owner.EditableVersionID != "":
		line += fmt.Sprintf(" Version %s (%s) is editable: find its localizations with `asc localizations list --version %s`.", owner.EditableVersionString, owner.EditableState, owner.EditableVersionID)
	case owner.InFlight != "":
		line += " " + owner.InFlight
		hint = posterFrameInFlightHint
	default:
		hint = posterFrameCreateNextHint
		line += fmt.Sprintf(" No %s version is editable: create the next one with `asc versions create --app %s --version NEXT_VERSION --platform %s`.", owner.Platform, owner.AppID, owner.Platform)
	}
	return shared.WithRecoveryHints(err, line, hint)
}

func normalizePreviewType(input string) (string, error) {
	value := strings.ToUpper(strings.TrimSpace(input))
	if value == "" {
		return "", fmt.Errorf("device type is %w", inputerror.ErrRequired)
	}
	value = strings.TrimPrefix(value, "APP_")
	if value == "IPHONE_69" {
		value = "IPHONE_67"
	}
	if !asc.IsValidPreviewType(value) {
		return "", fmt.Errorf("unsupported preview type %q", value)
	}
	return value, nil
}

// ValidPreviewFrameTimeCode reports whether tc is HH:MM:SS:FF, the only poster
// frame format App Store Connect accepts.
func ValidPreviewFrameTimeCode(tc string) bool {
	parts := strings.Split(tc, ":")
	if len(parts) != 4 {
		return false
	}

	return isTwoDigitNumber(parts[0], 99) &&
		isTwoDigitNumber(parts[1], 59) &&
		isTwoDigitNumber(parts[2], 59) &&
		isTwoDigitNumber(parts[3], 29)
}

func isTwoDigitNumber(value string, max int) bool {
	if len(value) != 2 {
		return false
	}

	result := 0
	for _, c := range value {
		if c < '0' || c > '9' {
			return false
		}
		result = result*10 + int(c-'0')
	}

	return result <= max
}

// NormalizePreviewType normalizes and validates a preview type.
func NormalizePreviewType(input string) (string, error) {
	return normalizePreviewType(input)
}

// AllPreviewSets reads every page of the preview sets of one localization,
// whose resource type is parent. page returns the first page for an empty next
// URL; a next URL of another localization is refused.
func AllPreviewSets(ctx context.Context, client *asc.Client, parent, localizationID string, page func(ctx context.Context, next string) (*asc.AppPreviewSetsResponse, error)) (*asc.AppPreviewSetsResponse, error) {
	collectionPath := "/v1/" + parent + "/" + url.PathEscape(localizationID) + "/appPreviewSets"
	return collectScopedScreenshotPages(ctx, client, collectionPath, nil, page)
}

func findPreviewSet(ctx context.Context, client *asc.Client, localizationID, previewType string) (asc.Resource[asc.AppPreviewSetAttributes], error) {
	resp, err := AllPreviewSets(ctx, client, "appStoreVersionLocalizations", localizationID, func(ctx context.Context, next string) (*asc.AppPreviewSetsResponse, error) {
		return client.GetAppStoreVersionLocalizationPreviewSets(ctx, localizationID, asc.NextURL[asc.AppStoreVersionLocalizationPreviewSetsOption](next))
	})
	if err != nil {
		return asc.Resource[asc.AppPreviewSetAttributes]{}, err
	}
	for _, set := range resp.Data {
		if strings.EqualFold(set.Attributes.PreviewType, previewType) {
			return set, nil
		}
	}
	return asc.Resource[asc.AppPreviewSetAttributes]{
		Attributes: asc.AppPreviewSetAttributes{PreviewType: previewType},
	}, nil
}

type previewUploadModeKey struct{}

type previewUploadMode struct {
	noWait      bool
	posterFrame bool
	videoReady  bool // wait for processed videos, because previews they replace are deleted next
	stage       *previewWaitStage
	root        *previewUploadRoot
}

func previewVideoState(attrs asc.AppPreviewAttributes) *asc.AssetDeliveryState {
	video := attrs.VideoDeliveryState
	if video == nil {
		return nil
	}
	state := ""
	if video.State != nil {
		state = strings.ToUpper(strings.TrimSpace(*video.State))
	}
	if state == "" && len(video.Errors) == 0 {
		return nil
	}
	if state == "" {
		state = "FAILED"
	}
	result := &asc.AssetDeliveryState{State: state}
	for _, detail := range video.Errors {
		result.Errors = append(result.Errors, asc.ErrorDetail{Code: detail.Code, Message: detail.Message, Description: detail.Description})
	}
	return result
}

type previewVideoStateTracker struct {
	mu     sync.Mutex
	states map[string]*asc.AssetDeliveryState
}

func (t *previewVideoStateTracker) observe(assetID string, attrs asc.AppPreviewAttributes) {
	state := previewVideoState(attrs)
	if t == nil || state == nil || strings.TrimSpace(assetID) == "" {
		return
	}
	t.mu.Lock()
	if t.states == nil {
		t.states = make(map[string]*asc.AssetDeliveryState)
	}
	t.states[assetID] = state
	t.mu.Unlock()
}

func (t *previewVideoStateTracker) observed(assetID string) *asc.AssetDeliveryState {
	if t == nil || strings.TrimSpace(assetID) == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.states[assetID]
}

type previewVideoStateTrackerKey struct{}

// WithPreviewVideoStateTracking attaches a videoDeliveryState tracker to ctx
// so SetPreviewFrame remembers video states observed during UploadPreviewAsset.
func WithPreviewVideoStateTracking(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(previewVideoStateTrackerKey{}).(*previewVideoStateTracker); ok {
		return ctx
	}
	return context.WithValue(ctx, previewVideoStateTrackerKey{}, &previewVideoStateTracker{})
}

// ObservePreviewVideoState records that previewID exposed a videoDeliveryState
// in attrs so a subsequent SetPreviewFrame call on ctx does not treat sparse
// follow-up polls as a legacy response.
func ObservePreviewVideoState(ctx context.Context, previewID string, attrs asc.AppPreviewAttributes) {
	if ctx == nil {
		return
	}
	if tracker, _ := ctx.Value(previewVideoStateTrackerKey{}).(*previewVideoStateTracker); tracker != nil {
		tracker.observe(previewID, attrs)
	}
}

// PreviewVideoFailureObserved reports whether the newest videoDeliveryState
// tracked on ctx for previewID is a failure, even if later reads omitted it.
func PreviewVideoFailureObserved(ctx context.Context, previewID string) bool {
	tracker, _ := ctx.Value(previewVideoStateTrackerKey{}).(*previewVideoStateTracker)
	state := tracker.observed(previewID)
	return state != nil && state.State == "FAILED"
}

func previewDeliveryState(attrs asc.AppPreviewAttributes) (string, []asc.ErrorDetail) {
	if video := previewVideoState(attrs); video != nil {
		return video.State, video.Errors
	}
	if attrs.AssetDeliveryState != nil {
		if state := strings.ToUpper(strings.TrimSpace(attrs.AssetDeliveryState.State)); state != "" {
			return state, attrs.AssetDeliveryState.Errors
		}
	}
	return "", nil
}

func readCommittedPreview(ctx context.Context, client *asc.Client, id, checksum string, commitErr error) *asc.AppPreviewResponse {
	if id == "" || !asc.UploadCommitMayHaveApplied(ctx, commitErr) {
		return nil
	}
	current, err := client.GetAppPreview(ctx, id)
	if err != nil || current.Data.Type != asc.ResourceTypeAppPreviews || current.Data.ID != id ||
		!strings.EqualFold(current.Data.Attributes.SourceFileChecksum, checksum) {
		return nil
	}
	if state, _ := previewDeliveryState(current.Data.Attributes); previewCommitted(state) {
		return current
	}
	return nil
}

// previewCommitted reports whether App Store Connect accepted the upload and
// has not failed it.
func previewCommitted(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "UPLOAD_COMPLETE", "PROCESSING", "COMPLETE":
		return true
	}
	return false
}

func uploadPreviewAsset(ctx context.Context, client *asc.Client, setID, filePath string) (asc.AssetUploadResultItem, error) {
	if err := asc.ValidateImageFile(filePath); err != nil {
		return asc.AssetUploadResultItem{}, err
	}

	mimeType, err := detectPreviewMimeType(filePath)
	if err != nil {
		return asc.AssetUploadResultItem{}, err
	}

	file, err := openPreviewFile(ctx, filePath)
	if err != nil {
		return asc.AssetUploadResultItem{}, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return asc.AssetUploadResultItem{}, err
	}
	result := asc.AssetUploadResultItem{
		FileName: info.Name(),
		FilePath: filePath,
	}

	checksum, err := asc.ComputeChecksumFromReader(file, asc.ChecksumAlgorithmMD5)
	if err != nil {
		return asc.AssetUploadResultItem{}, err
	}

	telemetry.RecordVideoUpload(ctx, info.Size())
	created, err := client.CreateAppPreview(ctx, setID, info.Name(), info.Size(), mimeType)
	if err != nil {
		return result, asc.WithUploadPhase(asc.UploadPhaseReserve, fmt.Errorf("reserve preview: %w", err))
	}
	result.AssetID = created.Data.ID
	tracker, _ := ctx.Value(previewVideoStateTrackerKey{}).(*previewVideoStateTracker)
	tracker.observe(created.Data.ID, created.Data.Attributes)
	if state, _ := previewDeliveryState(created.Data.Attributes); state != "" {
		result.State = state
	}
	if len(created.Data.Attributes.UploadOperations) == 0 {
		return result, asc.WithUploadPhase(asc.UploadPhaseReserve, shared.WithDiagnostic(fmt.Errorf("reserve preview: no upload operations returned for %q", info.Name()), shared.DiagnosticRequestFailed, ""))
	}

	if err := client.UploadAssetFromFile(ctx, file, info.Size(), created.Data.Attributes.UploadOperations); err != nil {
		return result, asc.WithUploadPhase(asc.UploadPhaseTransfer, fmt.Errorf("transfer preview %s: %w", created.Data.ID, err))
	}

	updated, commitErr := client.UpdateAppPreview(ctx, created.Data.ID, true, checksum.Hash)
	if commitErr != nil {
		updated = readCommittedPreview(ctx, client, created.Data.ID, checksum.Hash, commitErr)
		if updated == nil {
			return result, asc.WithUploadPhase(asc.UploadPhaseCommit, fmt.Errorf("commit preview %s: %w", created.Data.ID, commitErr))
		}
	}
	state, stateErrs := previewDeliveryState(updated.Data.Attributes)
	tracker.observe(created.Data.ID, updated.Data.Attributes)
	if state != "" {
		result.State = state
	}
	if commitErr != nil && state == "COMPLETE" {
		return result, nil
	}
	mode, _ := ctx.Value(previewUploadModeKey{}).(previewUploadMode)
	checkVideoFailure := !mode.posterFrame
	if mode.stage != nil && (!checkVideoFailure || state != "FAILED") {
		return result, nil
	}
	if mode.noWait || (checkVideoFailure && state == "FAILED") {
		if state == "" {
			fetched, err := client.GetAppPreview(ctx, created.Data.ID)
			if err != nil {
				return result, asc.WithUploadPhase(asc.UploadPhaseCommit, fmt.Errorf("fetch preview %s after commit: %w", created.Data.ID, err))
			}
			state, stateErrs = previewDeliveryState(fetched.Data.Attributes)
			tracker.observe(created.Data.ID, fetched.Data.Attributes)
			if state != "" {
				result.State = state
			}
		}
		switch state {
		case "FAILED":
			err := fmt.Errorf("preview %s delivery failed: %s", created.Data.ID, formatAssetErrors(stateErrs))
			return result, asc.WithUploadPhase(asc.UploadPhaseProcessing, shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticFileInvalidFormat, ""))
		case "":
			return result, asc.WithUploadPhase(asc.UploadPhaseCommit, uploadCommitNotConfirmed(previewCommitHint(fmt.Errorf("preview %s upload commit not confirmed: missing delivery state", created.Data.ID))))
		case "AWAITING_UPLOAD":
			return result, asc.WithUploadPhase(asc.UploadPhaseCommit, uploadCommitNotConfirmed(previewCommitHint(fmt.Errorf("preview %s upload commit not confirmed: delivery state %q", created.Data.ID, state))))
		}
		return result, nil
	}

	return waitForUploadedPreview(ctx, client, result)
}

// waitForUploadedPreview waits for App Store Connect to process a committed
// preview.
func waitForUploadedPreview(ctx context.Context, client *asc.Client, result asc.AssetUploadResultItem) (asc.AssetUploadResultItem, error) {
	mode, _ := ctx.Value(previewUploadModeKey{}).(previewUploadMode)
	waitedState, err := waitForPreviewDelivery(ctx, client, result.AssetID, !mode.posterFrame)
	if waitedState != "" {
		result.State = waitedState
	}
	if err != nil {
		return result, asc.WithUploadPhase(asc.UploadPhaseProcessing, fmt.Errorf("wait for preview %s processing: %w", result.AssetID, err))
	}

	return result, nil
}

// waitForReplacementVideo waits until App Store Connect reports the video of a
// delivered preview as COMPLETE. The asset delivery state turns COMPLETE minutes
// earlier and says nothing about the video, so a missing video state is no proof.
func waitForReplacementVideo(ctx context.Context, client *asc.Client, item asc.AssetUploadResultItem) (asc.AssetUploadResultItem, error) {
	tracker, _ := ctx.Value(previewVideoStateTrackerKey{}).(*previewVideoStateTracker)
	if video := tracker.observed(item.AssetID); video != nil && video.State == "COMPLETE" {
		return item, nil
	}
	state, err := waitForAssetDeliveryState(ctx, item.AssetID, func(ctx context.Context) (*asc.AssetDeliveryState, error) {
		if video := tracker.observed(item.AssetID); video != nil && video.State == "FAILED" {
			return video, nil
		}
		resp, err := client.GetAppPreview(ctx, item.AssetID)
		if err != nil {
			return nil, err
		}
		tracker.observe(item.AssetID, resp.Data.Attributes)
		if delivery := resp.Data.Attributes.AssetDeliveryState; delivery != nil && strings.EqualFold(strings.TrimSpace(delivery.State), "FAILED") {
			return &asc.AssetDeliveryState{State: "FAILED", Errors: delivery.Errors}, nil
		}
		return previewVideoState(resp.Data.Attributes), nil
	})
	if err != nil {
		// A stale or missing video state does not undo the confirmed upload.
		if state == "FAILED" || previewCommitted(state) {
			item.State = state
		}
		if state == "" {
			err = fmt.Errorf("no video state from App Store Connect, so it is not known whether the video is processed: %w", err)
		}
		return item, asc.WithUploadPhase(asc.UploadPhaseProcessing, fmt.Errorf("wait for preview %s video processing: %w", item.AssetID, err))
	}
	return item, nil
}

// UploadPreviewAsset uploads a preview file to a set and never deletes it.
func UploadPreviewAsset(ctx context.Context, client *asc.Client, setID, filePath string) (asc.AssetUploadResultItem, error) {
	item, err := uploadPreviewAsset(ctx, client, setID, filePath)
	if err != nil && previewCommitted(item.State) {
		err = keptPreviewError(err, item.State)
	}
	return item, err
}

// keptPreviewError says that a preview whose processing wait ended was kept.
func keptPreviewError(err error, state string) error {
	return shared.MediaDeliveryTimeout(fmt.Errorf("%w; the preview was uploaded and App Store Connect may still finish processing it", err), state)
}

func detectPreviewMimeType(path string) (string, error) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" {
		return "", fmt.Errorf("preview file %q is missing an extension", path)
	}
	switch ext {
	case ".mov":
		return "video/quicktime", nil
	case ".m4v":
		return "video/x-m4v", nil
	case ".mp4":
		return "video/mp4", nil
	default:
		return "", fmt.Errorf("unsupported preview file extension %q; supported extensions are .mov, .m4v, and .mp4", ext)
	}
}

// ValidatePreviewFiles checks preview capacity, image contents, and extension
// before any destructive sync. enforceCapacity rejects more than three files.
func ValidatePreviewFiles(files []string, enforceCapacity bool) error {
	return validatePreviewFiles(files, enforceCapacity)
}

func validatePreviewFiles(files []string, enforceCapacity bool) error {
	if enforceCapacity && len(files) > maxPreviewsPerSet {
		return markMediaInput(fmt.Errorf("preview sets accept at most %d files; got %d", maxPreviewsPerSet, len(files)), shared.DiagnosticInvalidInput)
	}
	for _, filePath := range files {
		if err := asc.ValidateImageFile(filePath); err != nil {
			return markMediaInput(err, shared.DiagnosticFileInvalidFormat)
		}
		if _, err := detectPreviewMimeType(filePath); err != nil {
			return markMediaInput(err, shared.DiagnosticFileInvalidFormat)
		}
		playlist, err := IsStreamingPlaylist(filePath)
		if err != nil {
			return markMediaInput(err, shared.DiagnosticFileInvalidFormat)
		}
		if playlist {
			return markMediaInput(fmt.Errorf("%q is an App Store Connect streaming playlist, not a video; App Store Connect does not provide original preview videos, so upload the original video file", filePath), shared.DiagnosticFileInvalidFormat)
		}
	}
	return nil
}

// IsStreamingPlaylist reports whether the file is an HLS playlist, which App
// Store Connect serves instead of the uploaded preview video.
func IsStreamingPlaylist(path string) (bool, error) {
	file, err := shared.OpenExistingNoFollow(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	header := make([]byte, len("#EXTM3U"))
	n, err := io.ReadFull(file, header)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false, err
	}
	return string(header[:n]) == "#EXTM3U", nil
}

func uploadPreviews(ctx context.Context, d *shared.Deps, client *asc.Client, localizationID, previewType string, files []string, skipExisting, replace, dryRun bool, timeCode string) (asc.AppPreviewUploadResult, error) {
	if client == nil {
		return asc.AppPreviewUploadResult{}, fmt.Errorf("client is %w", inputerror.ErrRequired)
	}
	if err := validatePreviewFiles(files, !skipExisting); err != nil {
		return asc.AppPreviewUploadResult{}, err
	}
	plan, err := planPreviewUpload(ctx, d, client, localizationID, previewType, files, skipExisting, replace)
	if err != nil {
		return asc.AppPreviewUploadResult{}, err
	}
	if dryRun {
		return plan.dryRunResult(timeCode), nil
	}
	return runPreviewUpload(ctx, d, client, plan, timeCode)
}

// previewUploadPlan is what an upload to one preview set will do, read without
// changing anything.
type previewUploadPlan struct {
	localizationID, previewType string
	set                         asc.Resource[asc.AppPreviewSetAttributes]
	existing                    []asc.Resource[asc.AppPreviewAttributes]
	runFiles                    []string // every selected file, in order
	files                       []string // the files still to upload
	skipped                     []asc.AssetUploadResultItem
	skipExisting, replace       bool
}

func planPreviewUpload(ctx context.Context, d *shared.Deps, client *asc.Client, localizationID, previewType string, files []string, skipExisting, replace bool) (previewUploadPlan, error) {
	requestCtx, reqCancel := d.Timeout(ctx)
	set, err := findPreviewSet(requestCtx, client, localizationID, previewType)
	reqCancel()
	if err != nil {
		return previewUploadPlan{}, err
	}

	existingPreviews := make([]asc.Resource[asc.AppPreviewAttributes], 0)
	if set.ID != "" {
		existingPreviews, err = client.GetAllAppPreviews(asc.WithNoRedirectReads(ctx), set.ID, d.Timeout)
		if err != nil {
			return previewUploadPlan{}, err
		}
	}

	runFiles := append([]string(nil), files...)
	skippedResults := make([]asc.AssetUploadResultItem, 0)
	if skipExisting {
		files, skippedResults, err = filterExistingPreviewFiles(files, existingPreviews)
		if err != nil {
			return previewUploadPlan{}, err
		}
	}
	if len(files) > maxPreviewsPerSet {
		return previewUploadPlan{}, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf(
			"preview sets accept at most %d files after checksum filtering; got %d",
			maxPreviewsPerSet,
			len(files),
		)), shared.DiagnosticInvalidInput, "--path")
	}
	if !replace && len(existingPreviews)+len(files) > maxPreviewsPerSet {
		return previewUploadPlan{}, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf(
			"preview set %q already contains %d preview(s); uploading %d more would exceed the preview set limit of %d; use --replace --confirm or remove existing previews first",
			set.ID,
			len(existingPreviews),
			len(files),
			maxPreviewsPerSet,
		)), shared.DiagnosticResourceConflict, "")
	}

	return previewUploadPlan{
		localizationID: localizationID, previewType: previewType, set: set, existing: existingPreviews,
		runFiles: runFiles, files: files, skipped: skippedResults, skipExisting: skipExisting, replace: replace,
	}, nil
}

func (p previewUploadPlan) dryRunResult(timeCode string) asc.AppPreviewUploadResult {
	results := make([]asc.AssetUploadResultItem, 0, len(p.skipped)+len(p.files)+len(p.existing))
	if p.replace {
		for _, preview := range p.existing {
			results = append(results, asc.AssetUploadResultItem{
				FileName: preview.Attributes.FileName,
				AssetID:  preview.ID,
				State:    "would-delete",
			})
		}
	}
	for _, filePath := range p.files {
		results = append(results, asc.AssetUploadResultItem{
			FileName: filepath.Base(filePath),
			FilePath: filePath,
			State:    "would-upload",
		})
	}
	return asc.AppPreviewUploadResult{
		VersionLocalizationID: p.localizationID,
		SetID:                 p.set.ID,
		PreviewType:           p.set.Attributes.PreviewType,
		PreviewFrameTimeCode:  timeCode,
		DryRun:                true,
		Results:               append(results, p.skipped...),
	}
}

// runPreviewUpload carries out plan. With a previewWaitStage in ctx, the wait
// for processing starts once every language's files are uploaded.
func runPreviewUpload(ctx context.Context, d *shared.Deps, client *asc.Client, plan previewUploadPlan, timeCode string) (asc.AppPreviewUploadResult, error) {
	localizationID, set, files, skippedResults := plan.localizationID, plan.set, plan.files, plan.skipped
	setCreated := false
	if set.ID == "" && len(files) > 0 {
		createCtx, createCancel := d.Timeout(ctx)
		created, createErr := client.CreateAppPreviewSet(createCtx, localizationID, plan.previewType)
		createCancel()
		if createErr != nil {
			return asc.AppPreviewUploadResult{}, createErr
		}
		set = created.Data
		setCreated = true
	}

	videoStateTracker := &previewVideoStateTracker{}
	workCtx := withAssetUploadWork(context.WithValue(ctx, previewVideoStateTrackerKey{}, videoStateTracker), files)
	uploadCtx, cancel := ContextWithAssetUploadTimeoutWith(workCtx, d)
	defer cancel()
	stage := previewWaitStageFrom(ctx)
	if stage != nil {
		stage.start(workCtx, uploadCtx)
	}

	var replaced []asc.Resource[asc.AppPreviewAttributes]
	if plan.replace {
		replaced = plan.existing
	}
	var frameFailures []asc.AssetUploadFailureItem
	finished := false
	finish := func(ctx context.Context, uploadedResults []asc.AssetUploadResultItem) error {
		finished = true
		err := syncPreviewOrder(ctx, client, set.ID, plan.runFiles, skippedResults, uploadedResults)
		if err != nil {
			recovery := "rerun with --skip-existing and without --replace or --confirm to set their order"
			if !plan.replace && !plan.skipExisting && len(plan.existing) > 0 {
				recovery = "check that they come after the existing previews with asc video-previews list --version-localization " + strconv.Quote(localizationID)
			}
			err = fmt.Errorf("preview order: %w; the previews were kept, %s", err, recovery)
		}
		if timeCode == "" {
			return err
		}
		var frameErr error
		frameFailures, frameErr = setPreviewFrames(ctx, client, uploadedResults, timeCode, videoStateTracker)
		return errors.Join(err, frameErr)
	}
	// Without these flags, running the same command again uploads every file again.
	keepProcessing := plan.skipExisting || plan.replace
	uploadedResults, err := replacePreviewFiles(uploadCtx, ctx, d.Timeout, client, set.ID, setCreated, keepProcessing, replaced, files, uploadPreviewAsset, finish)
	if err != nil && len(uploadedResults) == 0 && len(skippedResults) == 0 {
		if _, ok := errors.AsType[*previewUploadFailure](err); !ok {
			return asc.AppPreviewUploadResult{}, err
		}
	}
	result := asc.AppPreviewUploadResult{
		VersionLocalizationID: localizationID,
		SetID:                 set.ID,
		PreviewType:           set.Attributes.PreviewType,
		PreviewFrameTimeCode:  timeCode,
		Results:               append(append([]asc.AssetUploadResultItem{}, skippedResults...), uploadedResults...),
		Failures:              frameFailures,
	}
	if failure, ok := errors.AsType[*previewUploadFailure](err); ok {
		result.Results, result.Failures = previewUploadFailureReceipt(result.Results, err)
		if keepProcessing && previewCommitted(failure.Item.State) {
			if finished {
				timeCode = "" // the poster frames are set
			}
			err = previewProcessingHint(err, localizationID, uploadedResults, previewsNotAmongFiles(failure.Left, files[len(uploadedResults):]), timeCode)
			return result, err
		}
	}
	if err != nil && !finished && timeCode != "" {
		kept := slices.DeleteFunc(slices.Clone(uploadedResults), func(item asc.AssetUploadResultItem) bool { return !strings.EqualFold(item.State, "COMPLETE") })
		if stage != nil {
			uploadCtx = stage.begin()
		}
		failures, frameErr := setPreviewFrames(uploadCtx, client, kept, timeCode, videoStateTracker)
		result.Failures = append(result.Failures, failures...)
		if frameErr != nil {
			err = fmt.Errorf("%w\n%s", err, frameErr.Error()) // the first failure decides the exit code
		}
	}
	return result, err
}

func hasAppPreviewUploadResultOutput(result asc.AppPreviewUploadResult) bool {
	return strings.TrimSpace(result.VersionLocalizationID) != "" ||
		strings.TrimSpace(result.SetID) != "" ||
		strings.TrimSpace(result.PreviewType) != "" ||
		len(result.Results) > 0 ||
		len(result.Failures) > 0
}

const previewCommitRecovery = "App Store Connect has not confirmed the preview upload. Check the set with `asc video-previews list --version-localization VERSION_LOCALIZATION_ID`, then rerun the upload for any preview that is missing."

func previewCommitHint(err error) error {
	return shared.WithRecoveryHints(err, previewCommitRecovery, previewCommitRecovery)
}

const (
	previewProcessingRecovery  shared.JSONHint = "Check videoDeliveryState of the preview with asc video-previews list --version-localization VERSION_LOCALIZATION_ID --output json. To upload any remaining files, rerun with --skip-existing and without --replace or --confirm, which skips the files already uploaded."
	previewPosterFrameRecovery shared.JSONHint = " That rerun does not set the poster frame of the files it skips. When processing finishes, set it on every preview this run uploaded: " + previewSetFrameCommand
	previewReplacedRecovery    shared.JSONHint = " The previews this run was replacing are still in the set and can take the slots of the remaining files. When videoDeliveryState of the uploaded ones is COMPLETE, delete the old ones before that rerun: " + previewDeleteCommand
	previewDeleteCommand                       = "asc video-previews delete --id PREVIEW_ID --confirm"
	previewSetFrameCommand                     = "asc video-previews set-poster-frame --id PREVIEW_ID --time-code TIMECODE"
)

func previewProcessingHint(err error, localizationID string, kept []asc.AssetUploadResultItem, left []asc.Resource[asc.AppPreviewAttributes], timeCode string) error {
	hint := previewProcessingRecovery
	replacements := []string{}
	if timeCode != "" {
		hint += previewPosterFrameRecovery
		commands := make([]string, len(kept))
		for i, item := range kept {
			commands[i] = strings.NewReplacer("PREVIEW_ID", item.AssetID, "TIMECODE", timeCode).Replace(previewSetFrameCommand)
		}
		replacements = append(replacements, previewSetFrameCommand, strings.Join(commands, "; "))
	}
	if len(left) > 0 {
		hint += previewReplacedRecovery
		commands := make([]string, len(left))
		for i, preview := range left {
			commands[i] = strings.ReplaceAll(previewDeleteCommand, "PREVIEW_ID", preview.ID)
		}
		replacements = append(replacements, previewDeleteCommand, strings.Join(commands, "; "))
	}
	if quoted, ok := shared.ShellQuoteFlagValue(localizationID); ok {
		replacements = append(replacements, "VERSION_LOCALIZATION_ID", quoted)
	}
	return shared.WithRecoveryTemplate(err, hint, replacements...)
}

type previewAssetUploadFunc func(context.Context, *asc.Client, string, string) (asc.AssetUploadResultItem, error)

type previewUploadFailure struct {
	FilePath string
	Item     asc.AssetUploadResultItem
	Err      error
	Left     []asc.Resource[asc.AppPreviewAttributes] // replaced previews still in the set
	Kept     bool                                     // the new previews were not rolled back
}

func (e *previewUploadFailure) Error() string {
	if e == nil || e.Err == nil {
		return "preview upload failed"
	}
	return e.Err.Error()
}

func (e *previewUploadFailure) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// UploadPreviewFiles uploads previews and rolls back resources created by this
// run on failure. keepProcessing makes one exception: when the wait for a
// committed preview ends without a result, App Store Connect can still finish
// it, so all are kept. Set it only when a rerun does not upload them again.
// setCreated must be true only when this run created the preview set. replaced
// lists the previews the files take the place of.
func UploadPreviewFiles(uploadCtx, rollbackBase context.Context, client *asc.Client, setID string, setCreated, keepProcessing bool, replaced []asc.Resource[asc.AppPreviewAttributes], files []string) ([]asc.AssetUploadResultItem, []asc.AssetUploadFailureItem, error) {
	results, err := replacePreviewFiles(WithPreviewVideoStateTracking(uploadCtx), rollbackBase, shared.ContextWithTimeout, client, setID, setCreated, keepProcessing, replaced, files, uploadPreviewAsset, nil)
	results, failures := previewUploadFailureReceipt(results, err)
	return results, failures, err
}

// previewsFittingBesideReplaced returns how many of the files a set has room
// for while the previews they replace are still in it.
func previewsFittingBesideReplaced(files, replaced int) int {
	if replaced == 0 {
		return files
	}
	return min(files, max(0, maxPreviewsPerSet-replaced))
}

// sortPreviewsInSetOrder sorts previews, all of a set's, into the set's order.
func sortPreviewsInSetOrder(ctx context.Context, client *asc.Client, setID string, previews []asc.Resource[asc.AppPreviewAttributes]) error {
	order, err := getOrderedAppPreviewIDs(ctx, client, setID)
	if err != nil {
		return fmt.Errorf("read the preview order before replacing a full set: %w; nothing was changed", err)
	}
	if len(order) != len(previews) || slices.ContainsFunc(previews, func(preview asc.Resource[asc.AppPreviewAttributes]) bool { return !slices.Contains(order, preview.ID) }) {
		return fmt.Errorf("the previews in set %q changed while they were read; nothing was changed, so rerun the command", setID)
	}
	slices.SortStableFunc(previews, func(a, b asc.Resource[asc.AppPreviewAttributes]) int {
		return cmp.Compare(slices.Index(order, a.ID), slices.Index(order, b.ID))
	})
	return nil
}

// replacePreviewFiles uploads files, runs finish on them, and only then deletes
// the replaced previews, so files App Store Connect refuses leave them in place.
// It deletes none while the video of a new preview is processing, unless the run
// does not wait.
// In a full set, each file that needs a slot first takes the one of the last
// replaced preview, and from then on accepted files are kept when a later one is
// refused.
func replacePreviewFiles(uploadCtx, rollbackBase context.Context, timeout func(context.Context) (context.Context, context.CancelFunc), client *asc.Client, setID string, setCreated, keepProcessing bool, replaced []asc.Resource[asc.AppPreviewAttributes], files []string, upload previewAssetUploadFunc, finish func(context.Context, []asc.AssetUploadResultItem) error) ([]asc.AssetUploadResultItem, error) {
	fitting := previewsFittingBesideReplaced(len(files), len(replaced))
	left := slices.Clone(replaced)
	if fitting < len(files) {
		if err := sortPreviewsInSetOrder(uploadCtx, client, setID, left); err != nil {
			return nil, err
		}
	}
	var deleted []asc.Resource[asc.AppPreviewAttributes]
	var results []asc.AssetUploadResultItem
	explain := func(err error) error {
		if len(deleted) > 0 {
			err = fmt.Errorf("%w; existing previews already deleted: %s", err, previewIDs(deleted))
		}
		if len(left) > 0 && !slices.ContainsFunc(results, func(item asc.AssetUploadResultItem) bool { return previewCommitted(item.State) }) {
			return fmt.Errorf("%w; previews still in the set: %s", err, previewIDs(left))
		}
		return replacedPreviewsLeft(err, left)
	}
	// uploadNext uploads the next files. finish checks the last videos itself
	// when it sets poster frames.
	uploadNext := func(files []string, setCreated, last bool) ([]asc.AssetUploadResultItem, error) {
		mode, _ := uploadCtx.Value(previewUploadModeKey{}).(previewUploadMode)
		mode.videoReady = len(left) > 0 && !mode.noWait && (!mode.posterFrame || !last)
		return uploadPreviewFilesWithSetCleanup(context.WithValue(uploadCtx, previewUploadModeKey{}, mode), rollbackBase, timeout, client, setID, setCreated, keepProcessing, files, upload)
	}
	var err error
	results, err = uploadNext(files[:fitting], setCreated, fitting == len(files))
	if stage := previewWaitStageFrom(uploadCtx); stage != nil {
		uploadCtx = stage.begin()
	}
	for i, file := range files[fitting:] {
		if err != nil {
			break
		}
		// A file that is gone must not cost a preview.
		opened, openErr := openPreviewFile(uploadCtx, file)
		if openErr != nil {
			return results, &previewUploadFailure{FilePath: file, Err: explain(fmt.Errorf("open %q: %w", file, openErr)), Left: left}
		}
		_ = opened.Close()
		last := len(left) - 1
		if _, err := deleteExistingPreviews(uploadCtx, client, left[last:]); err != nil {
			return results, explain(err)
		}
		deleted, left = append(deleted, left[last]), left[:last]
		var item []asc.AssetUploadResultItem
		item, err = uploadNext([]string{file}, false, fitting+i == len(files)-1)
		results = append(results, item...)
	}
	if failure, ok := errors.AsType[*previewUploadFailure](err); ok {
		if len(deleted) > 0 || failure.Kept || keepProcessing && previewCommitted(failure.Item.State) {
			failure.Err, failure.Left = explain(failure.Err), left
		}
		return results, err
	}
	if finish != nil {
		if err := finish(uploadCtx, results); err != nil {
			return results, explain(err)
		}
		// finish set the poster frames, but only the video state proves that a
		// replaced preview can go.
		if mode, _ := uploadCtx.Value(previewUploadModeKey{}).(previewUploadMode); len(left) > 0 && !mode.noWait {
			for i := range results {
				if results[i], err = waitForReplacementVideo(uploadCtx, client, results[i]); err != nil {
					return results, &previewUploadFailure{FilePath: files[i], Item: results[i], Err: explain(err), Left: left, Kept: true}
				}
			}
		}
	}
	remaining, err := deleteExistingPreviews(uploadCtx, client, left)
	if err != nil {
		deleted = append(deleted, left[:len(left)-len(remaining)]...)
		left = remaining
		return results, explain(err)
	}
	return results, nil
}

// previewsNotAmongFiles leaves out the previews a --skip-existing rerun with
// files would reuse.
func previewsNotAmongFiles(previews []asc.Resource[asc.AppPreviewAttributes], files []string) []asc.Resource[asc.AppPreviewAttributes] {
	_, reused, err := filterExistingPreviewFiles(files, previews)
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(previews), func(preview asc.Resource[asc.AppPreviewAttributes]) bool {
		return slices.ContainsFunc(reused, func(item asc.AssetUploadResultItem) bool { return item.AssetID == preview.ID })
	})
}

func replacedPreviewsLeft(err error, previews []asc.Resource[asc.AppPreviewAttributes]) error {
	if len(previews) == 0 {
		return err
	}
	return fmt.Errorf("%w; previews not replaced yet: %s; once videoDeliveryState of the new ones is COMPLETE, delete each one that is not among your files with asc video-previews delete --id PREVIEW_ID --confirm", err, previewIDs(previews))
}

func previewIDs(previews []asc.Resource[asc.AppPreviewAttributes]) string {
	ids := make([]string, len(previews))
	for i, preview := range previews {
		ids[i] = preview.ID
	}
	return strings.Join(ids, ", ")
}

func previewUploadFailureReceipt(results []asc.AssetUploadResultItem, err error) ([]asc.AssetUploadResultItem, []asc.AssetUploadFailureItem) {
	var failureErr *previewUploadFailure
	if !errors.As(err, &failureErr) {
		return results, nil
	}
	failedResult := failureErr.Item
	if failedResult.FileName == "" {
		failedResult.FileName = filepath.Base(failureErr.FilePath)
	}
	if failedResult.FilePath == "" {
		failedResult.FilePath = failureErr.FilePath
	}
	if failedResult.State == "" {
		failedResult.State = "failed"
	}
	if !containsAssetUploadResult(results, failedResult) {
		results = append(results, failedResult)
	}
	return results, []asc.AssetUploadFailureItem{{
		FileName:    failedResult.FileName,
		FilePath:    failedResult.FilePath,
		Error:       err.Error(),
		FailedPhase: string(asc.UploadPhaseOf(err)),
	}}
}

func uploadPreviewFilesWithSetCleanup(uploadCtx, rollbackBase context.Context, timeout func(context.Context) (context.Context, context.CancelFunc), client *asc.Client, setID string, setCreated, keepProcessing bool, files []string, upload previewAssetUploadFunc) ([]asc.AssetUploadResultItem, error) {
	results := make([]asc.AssetUploadResultItem, 0, len(files))
	// fail ends the run at item. uploaded lists every preview this run reserved.
	fail := func(filePath string, item asc.AssetUploadResultItem, err error, uploaded []asc.AssetUploadResultItem) ([]asc.AssetUploadResultItem, error) {
		failure := &previewUploadFailure{
			FilePath: filePath,
			Item:     item,
			Err:      err,
		}
		if keepProcessing && previewCommitted(item.State) {
			failure.Err = keptPreviewError(err, item.State)
			return uploaded, failure
		}
		rollbackItems := uploaded
		if len(rollbackItems) > 0 || setCreated {
			var rollbackErr error
			rollbackItems, rollbackErr = func() ([]asc.AssetUploadResultItem, error) {
				rollbackParent := context.WithoutCancel(shared.ContextWithoutTimeout(rollbackBase))
				rollbackCtx, rollbackCancel := timeout(rollbackParent)
				defer rollbackCancel()
				items, cleanupErr := deleteUploadedPreviews(rollbackCtx, client, rollbackItems)
				if cleanupErr == nil && setCreated {
					verifyFailed := false
					_, deleteErr := asc.RetryGuardedMutation(rollbackCtx, func(attemptCtx context.Context, _ bool) (struct{}, error) {
						verifyFailed = false
						remaining, listErr := client.GetAppPreviews(asc.WithNoRedirectReads(attemptCtx), setID)
						if listErr != nil {
							if asc.IsNotFound(listErr) {
								return struct{}{}, nil
							}
							verifyFailed = true
							return struct{}{}, fmt.Errorf("verify preview set %q before delete: %w", setID, listErr)
						}
						if remaining == nil || remaining.Data == nil {
							verifyFailed = true
							return struct{}{}, fmt.Errorf("verify preview set %q before delete: incomplete preview list response", setID)
						}
						if len(remaining.Data) > 0 || previewListHasRemainingPages(remaining) {
							return struct{}{}, nil
						}
						if err := client.DeleteAppPreviewSet(attemptCtx, setID); err != nil && !asc.IsNotFound(err) {
							return struct{}{}, err
						}
						return struct{}{}, nil
					})
					if deleteErr != nil {
						if verifyFailed {
							cleanupErr = deleteErr
						} else {
							cleanupErr = fmt.Errorf("delete preview set %q: %w", setID, deleteErr)
						}
					}
				}
				return items, cleanupErr
			}()
			if rollbackErr != nil {
				failure.Err = errors.Join(err, fmt.Errorf("roll back previews created by this upload: %w", rollbackErr))
			}
		}
		return rollbackItems, failure
	}
	for _, filePath := range files {
		item, err := upload(uploadCtx, client, setID, filePath)
		if err != nil {
			uploaded := results
			if strings.TrimSpace(item.AssetID) != "" {
				uploaded = append(uploaded, item)
			}
			return fail(filePath, item, err, uploaded)
		}
		results = append(results, item)
	}
	mode, _ := uploadCtx.Value(previewUploadModeKey{}).(previewUploadMode)
	if mode.stage != nil {
		uploadCtx = mode.stage.begin()
		for i := range results {
			var err error
			if results[i], err = waitForUploadedPreview(uploadCtx, client, results[i]); err != nil {
				return fail(files[i], results[i], err, results)
			}
		}
	}
	if mode.videoReady {
		for i := range results {
			var err error
			if results[i], err = waitForReplacementVideo(uploadCtx, client, results[i]); err != nil {
				if mode.posterFrame {
					// With --time-code, delivered previews stay even if a video fails.
					return results, &previewUploadFailure{FilePath: files[i], Item: results[i], Err: err, Kept: true}
				}
				return fail(files[i], results[i], err, results)
			}
		}
	}
	return results, nil
}

func previewListHasRemainingPages(resp *asc.AppPreviewsResponse) bool {
	if resp == nil {
		return false
	}
	if strings.TrimSpace(resp.Links.Next) != "" || asc.ParsePagingTotal(resp.Meta) > 0 {
		return true
	}
	if len(resp.Meta) == 0 {
		return false
	}
	var meta struct {
		Paging struct {
			NextCursor string `json:"nextCursor"`
		} `json:"paging"`
	}
	return json.Unmarshal(resp.Meta, &meta) == nil && strings.TrimSpace(meta.Paging.NextCursor) != ""
}

func containsAssetUploadResult(results []asc.AssetUploadResultItem, item asc.AssetUploadResultItem) bool {
	for _, existing := range results {
		if strings.TrimSpace(item.AssetID) != "" && existing.AssetID == item.AssetID {
			return true
		}
		if item.AssetID == "" && item.FilePath != "" && existing.FilePath == item.FilePath {
			return true
		}
	}
	return false
}

// getOrderedAppPreviewIDs returns preview IDs in the current remote order.
func getOrderedAppPreviewIDs(ctx context.Context, client *asc.Client, setID string) ([]string, error) {
	if client == nil {
		return nil, fmt.Errorf("client is %w", inputerror.ErrRequired)
	}

	firstPage, err := client.GetAppPreviewSetAppPreviewsRelationships(ctx, setID, asc.Limit[asc.LinkagesOption](200))
	if err != nil {
		return nil, err
	}

	return collectOrderedLinkageIDs(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetAppPreviewSetAppPreviewsRelationships(ctx, "", asc.NextURL[asc.LinkagesOption](nextURL))
	})
}

// setOrderedAppPreviews replaces the preview relationships for a set in the provided order.
func setOrderedAppPreviews(ctx context.Context, client *asc.Client, setID string, orderedIDs []string) error {
	if client == nil {
		return fmt.Errorf("client is %w", inputerror.ErrRequired)
	}
	return client.UpdateAppPreviewSetAppPreviewsRelationship(ctx, setID, normalizeAssetIDs(orderedIDs))
}

// syncPreviewOrder pins the on-store preview order to the sorted file order of
// this run instead of the order App Store Connect happens to assign. The PATCH
// is skipped when the set is already in the desired order.
func syncPreviewOrder(ctx context.Context, client *asc.Client, setID string, files []string, skippedResults, uploadedResults []asc.AssetUploadResultItem) error {
	if client == nil {
		return fmt.Errorf("client is %w", inputerror.ErrRequired)
	}
	setID = strings.TrimSpace(setID)
	if setID == "" || (len(skippedResults) == 0 && len(uploadedResults) == 0) {
		return nil
	}

	currentOrder, err := getOrderedAppPreviewIDs(ctx, client, setID)
	if err != nil {
		return err
	}

	orderedIDs := appendUploadedAssetIDs(currentOrder, uploadedResults)
	if len(skippedResults) > 0 {
		orderedIDs = orderAssetIDsForLocalFiles(currentOrder, files, skippedResults, uploadedResults)
	}
	if len(orderedIDs) == 0 || sameAssetIDOrder(currentOrder, orderedIDs) {
		return nil
	}

	return setOrderedAppPreviews(ctx, client, setID, orderedIDs)
}

func deleteUploadedPreviews(ctx context.Context, client *asc.Client, previews []asc.AssetUploadResultItem) ([]asc.AssetUploadResultItem, error) {
	results := append([]asc.AssetUploadResultItem(nil), previews...)
	var rollbackErrs []error
	for i := len(results) - 1; i >= 0; i-- {
		previewID := strings.TrimSpace(results[i].AssetID)
		if previewID == "" {
			continue
		}
		if err := client.DeleteAppPreview(ctx, previewID); err != nil {
			results[i].State = "rollback-failed"
			rollbackErrs = append(rollbackErrs, fmt.Errorf("delete preview %q: %w", previewID, err))
			continue
		}
		results[i].State = "rolled-back"
	}
	return results, errors.Join(rollbackErrs...)
}

// deleteExistingPreviews returns the previews a failure left in place.
func deleteExistingPreviews(ctx context.Context, client *asc.Client, previews []asc.Resource[asc.AppPreviewAttributes]) ([]asc.Resource[asc.AppPreviewAttributes], error) {
	for i, preview := range previews {
		if err := client.DeleteAppPreview(ctx, preview.ID); err != nil && !asc.IsNotFound(err) {
			return previews[i:], fmt.Errorf("delete existing preview %s: %w", preview.ID, err)
		}
	}
	return nil, nil
}

// IsFailedPreview reports whether App Store Connect could not process a preview.
func IsFailedPreview(attrs asc.AppPreviewAttributes) bool {
	if video := previewVideoState(attrs); video != nil && video.State == "FAILED" {
		return true
	}
	return attrs.AssetDeliveryState != nil &&
		strings.EqualFold(strings.TrimSpace(attrs.AssetDeliveryState.State), "FAILED")
}

func failedPreviewSkipError(filePath string, preview asc.Resource[asc.AppPreviewAttributes], filenameOnly bool) error {
	assetID := strings.TrimSpace(preview.ID)
	assetLabel := assetID
	deleteID := assetID
	if assetLabel == "" {
		assetLabel = "<missing asset ID>"
		deleteID = "PREVIEW_ID"
	}
	if filenameOnly {
		return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf(
			"local preview %q shares a filename with failed remote preview %q, but the remote checksum is unavailable; this may be a filename collision. Inspect it before deleting any asset. If it is the failed asset for this file, delete it with asc video-previews delete --id %q --confirm, then retry --skip-existing",
			filepath.Base(filePath),
			assetLabel,
			deleteID,
		)), shared.DiagnosticStateNotReady, "")
	}
	return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf(
		"local preview %q matches failed remote preview %q; no remote assets were changed for this preview set. Delete the failed asset with asc video-previews delete --id %q --confirm, then retry --skip-existing",
		filepath.Base(filePath),
		assetLabel,
		deleteID,
	)), shared.DiagnosticStateNotReady, "")
}

func filterExistingPreviewFiles(files []string, previews []asc.Resource[asc.AppPreviewAttributes]) ([]string, []asc.AssetUploadResultItem, error) {
	existingByChecksum := make(map[string][]asc.Resource[asc.AppPreviewAttributes], len(previews))
	for _, preview := range previews {
		checksum := strings.ToLower(strings.TrimSpace(preview.Attributes.SourceFileChecksum))
		if checksum == "" {
			continue
		}
		matches := existingByChecksum[checksum]
		seen := false
		for _, existing := range matches {
			if preview.ID != "" && preview.ID == existing.ID {
				seen = true
				break
			}
		}
		if !seen {
			existingByChecksum[checksum] = append(matches, preview)
		}
	}

	filtered := make([]string, 0, len(files))
	skipped := make([]asc.AssetUploadResultItem, 0)
	for _, filePath := range files {
		checksum, err := computeFileChecksum(filePath)
		if err != nil {
			return nil, nil, err
		}
		if matches := existingByChecksum[checksum]; len(matches) > 0 {
			usableIndex := -1
			for i, existing := range matches {
				if !IsFailedPreview(existing.Attributes) {
					usableIndex = i
					break
				}
			}
			if usableIndex < 0 {
				return nil, nil, failedPreviewSkipError(filePath, matches[0], false)
			}
			skipped = append(skipped, asc.AssetUploadResultItem{
				FileName: filepath.Base(filePath),
				FilePath: filePath,
				AssetID:  matches[usableIndex].ID,
				State:    "skipped",
				Skipped:  true,
			})
			continue
		}
		for _, existing := range previews {
			if !IsFailedPreview(existing.Attributes) || strings.TrimSpace(existing.Attributes.SourceFileChecksum) != "" || !strings.EqualFold(strings.TrimSpace(existing.Attributes.FileName), filepath.Base(filePath)) {
				continue
			}
			return nil, nil, failedPreviewSkipError(filePath, existing, true)
		}
		filtered = append(filtered, filePath)
	}

	return filtered, skipped, nil
}

func waitForPreviewDelivery(ctx context.Context, client *asc.Client, previewID string, checkVideoFailure bool) (string, error) {
	tracker, _ := ctx.Value(previewVideoStateTrackerKey{}).(*previewVideoStateTracker)
	return waitForAssetDeliveryState(ctx, previewID, func(ctx context.Context) (*asc.AssetDeliveryState, error) {
		resp, err := client.GetAppPreview(ctx, previewID)
		if err != nil {
			return nil, err
		}
		tracker.observe(previewID, resp.Data.Attributes)
		delivery := resp.Data.Attributes.AssetDeliveryState
		state, details := previewDeliveryState(resp.Data.Attributes)
		if delivery == nil || strings.TrimSpace(delivery.State) == "" || (checkVideoFailure && state == "FAILED") {
			return &asc.AssetDeliveryState{State: state, Errors: details}, nil
		}
		return delivery, nil
	})
}

// setPreviewFrames PATCHes the poster frame once Apple finishes processing the
// video. Apple ignores previewFrameTimeCode on POST /v1/appPreviews (live:
// requested 00:00:07:00, read back its default 00:00:05:01), and
// previewFrameImage.state reads COMPLETE with an empty image, so neither proves
// the frame. A PATCH while videoDeliveryState is PROCESSING (about 3 minutes
// after assetDeliveryState COMPLETE for a 20 MB file) gets 409 "Asset Not in
// Complete state! can't update Image!". A PATCH after COMPLETE returns 200 with
// the old time code in its body, but GET then reads the new one. A failure
// keeps the delivered preview.
func setPreviewFrames(ctx context.Context, client *asc.Client, items []asc.AssetUploadResultItem, timeCode string, tracker *previewVideoStateTracker) ([]asc.AssetUploadFailureItem, error) {
	var failures []asc.AssetUploadFailureItem
	var errs []error
	for _, item := range items {
		err := setPreviewFrameWithInitialVideoState(ctx, client, item.AssetID, timeCode, tracker.observed(item.AssetID))
		if err == nil {
			continue
		}
		if errfmt.PosterFrameRefused(err) {
			err = fmt.Errorf("preview %s poster frame: %w; the preview was kept, set a different frame with asc video-previews set-poster-frame --id %s --time-code TIMECODE", item.AssetID, err, item.AssetID)
		} else {
			err = fmt.Errorf("preview %s poster frame: %w; the preview was kept, retry with asc video-previews set-poster-frame --id %s --time-code %s", item.AssetID, err, item.AssetID, timeCode)
		}
		failures = append(failures, asc.AssetUploadFailureItem{FileName: item.FileName, FilePath: item.FilePath, Error: err.Error()})
		errs = append(errs, err)
	}
	return failures, errors.Join(errs...)
}

// SetPreviewFrame waits for Apple to finish video processing and sets the preview poster frame timecode.
func SetPreviewFrame(ctx context.Context, client *asc.Client, previewID, timeCode string) error {
	var tracker *previewVideoStateTracker
	if ctx != nil {
		tracker, _ = ctx.Value(previewVideoStateTrackerKey{}).(*previewVideoStateTracker)
	}
	return setPreviewFrameWithInitialVideoState(ctx, client, previewID, timeCode, tracker.observed(previewID))
}

const previewLegacyCompleteFallbackPolls = 3

func isPreviewNotInCompleteStateError(err error) bool {
	if err == nil || errfmt.PosterFrameRefused(err) {
		return false
	}
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.HTTPStatusCode() != http.StatusConflict {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "not in complete state")
}

func setPreviewFrameWithInitialVideoState(ctx context.Context, client *asc.Client, previewID, timeCode string, initialVideoState *asc.AssetDeliveryState) error {
	_, err := setAndConfirmPreviewFrame(ctx, client, previewID, timeCode, initialVideoState)
	return err
}

// setAndConfirmPreviewFrame returns the response that showed the new frame.
func setAndConfirmPreviewFrame(ctx context.Context, client *asc.Client, previewID, timeCode string, initialVideoState *asc.AssetDeliveryState) (*asc.AppPreviewResponse, error) {
	tracker, _ := ctx.Value(previewVideoStateTrackerKey{}).(*previewVideoStateTracker)
	lastVideoState := initialVideoState
	legacyCompletePolls := 0
	var patchedResp *asc.AppPreviewResponse
	var terminalPatchErr error
	if _, err := waitForAssetDeliveryState(ctx, previewID, func(ctx context.Context) (*asc.AssetDeliveryState, error) {
		resp, err := client.GetAppPreview(ctx, previewID)
		if err != nil {
			return nil, err
		}
		if video := previewVideoState(resp.Data.Attributes); video != nil {
			tracker.observe(previewID, resp.Data.Attributes)
			lastVideoState = video
			legacyCompletePolls = 0
			return video, nil
		}
		if lastVideoState != nil && lastVideoState.State == "FAILED" {
			return lastVideoState, nil
		}
		asset := resp.Data.Attributes.AssetDeliveryState
		if (asset == nil || strings.TrimSpace(asset.State) == "") && lastVideoState != nil {
			return lastVideoState, nil
		}
		if asset != nil {
			switch strings.ToUpper(strings.TrimSpace(asset.State)) {
			case "FAILED":
				return asset, nil
			case "COMPLETE":
				if lastVideoState != nil && lastVideoState.State == "COMPLETE" {
					return lastVideoState, nil
				}
				if lastVideoState == nil {
					legacyCompletePolls++
					if legacyCompletePolls >= previewLegacyCompleteFallbackPolls {
						patched, patchErr := client.SetAppPreviewFrameTimeCode(ctx, previewID, timeCode)
						if patchErr == nil {
							patchedResp = patched
							return &asc.AssetDeliveryState{State: "COMPLETE"}, nil
						}
						if isPreviewNotInCompleteStateError(patchErr) {
							legacyCompletePolls = 0
							return nil, nil
						}
						terminalPatchErr = patchErr
						return nil, patchErr
					}
				}
				return lastVideoState, nil
			}
		}
		legacyCompletePolls = 0
		return nil, nil
	}); err != nil {
		if terminalPatchErr != nil {
			return nil, terminalPatchErr
		}
		return nil, fmt.Errorf("waiting for Apple to process the video: %w", err)
	}
	resp := patchedResp
	if resp == nil {
		var err error
		resp, err = client.SetAppPreviewFrameTimeCode(ctx, previewID, timeCode)
		if err != nil {
			return nil, err
		}
	}
	return confirmPreviewFrame(ctx, client, previewID, timeCode, resp)
}

func confirmPreviewFrame(ctx context.Context, client *asc.Client, previewID, timeCode string, confirmed *asc.AppPreviewResponse) (*asc.AppPreviewResponse, error) {
	tracker, _ := ctx.Value(previewVideoStateTrackerKey{}).(*previewVideoStateTracker)
	var lastVideoState *asc.AssetDeliveryState
	settle := func(attrs asc.AppPreviewAttributes) *asc.AssetDeliveryState {
		tracker.observe(previewID, attrs)
		if video := previewVideoState(attrs); video != nil {
			lastVideoState = video
		} else if asset := attrs.AssetDeliveryState; asset != nil && strings.EqualFold(strings.TrimSpace(asset.State), "FAILED") {
			return asset
		}
		if lastVideoState != nil && lastVideoState.State != "COMPLETE" {
			return lastVideoState
		}
		if attrs.PreviewFrameTimeCode == timeCode {
			return &asc.AssetDeliveryState{State: "COMPLETE"}
		}
		return nil
	}
	checkedPatch := false
	var readBackErr error
	if _, err := waitForAssetDeliveryState(ctx, previewID, func(ctx context.Context) (*asc.AssetDeliveryState, error) {
		if !checkedPatch {
			checkedPatch = true
			if state := settle(confirmed.Data.Attributes); state != nil {
				return state, nil
			}
		}
		readBack, err := client.GetAppPreview(ctx, previewID)
		if err != nil {
			return nil, err
		}
		confirmed = readBack
		if state := settle(readBack.Data.Attributes); state != nil {
			return state, nil
		}
		readBackErr = fmt.Errorf("read back %q, want %q", readBack.Data.Attributes.PreviewFrameTimeCode, timeCode)
		return nil, readBackErr
	}); err != nil {
		if readBackErr != nil {
			return nil, readBackErr
		}
		return nil, fmt.Errorf("waiting for Apple to process the video: %w", err)
	}
	return confirmed, nil
}
