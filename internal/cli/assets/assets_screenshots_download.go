package assets

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const screenshotDownloadConcurrency = 4

type screenshotDownloadItem struct {
	Locale      string `json:"locale,omitempty"`
	ID          string `json:"id"`
	DisplayType string `json:"displayType,omitempty"`
	FileName    string `json:"fileName,omitempty"`
	URL         string `json:"url,omitempty"`
	OutputPath  string `json:"outputPath"`
	Unchanged   bool   `json:"unchanged"`

	ContentType  string `json:"contentType,omitempty"`
	BytesWritten int64  `json:"bytesWritten,omitempty"`

	relPath string
}

type screenshotDownloadFailure struct {
	Locale      string `json:"locale,omitempty"`
	ID          string `json:"id,omitempty"`
	DisplayType string `json:"displayType,omitempty"`
	URL         string `json:"url,omitempty"`
	OutputPath  string `json:"outputPath,omitempty"`
	Error       string `json:"error"`
}

type screenshotDownloadResult struct {
	AppID     string `json:"appId,omitempty"`
	Version   string `json:"version,omitempty"`
	VersionID string `json:"versionId,omitempty"`
	Platform  string `json:"platform,omitempty"`

	VersionLocalizationID string `json:"versionLocalizationId,omitempty"`
	OutputDir             string `json:"outputDir,omitempty"`
	Overwrite             bool   `json:"overwrite"`

	Total      int `json:"total"`
	Downloaded int `json:"downloaded"`
	Unchanged  int `json:"unchanged"`
	Failed     int `json:"failed"`

	Items    []screenshotDownloadItem    `json:"items,omitempty"`
	Failures []screenshotDownloadFailure `json:"failures,omitempty"`

	SkippedPlacements    []screenshotDownloadPlacement `json:"skippedPlacements,omitempty"`
	PlacementsNotChecked []string                      `json:"placementsNotChecked,omitempty"`
}

// addScreenshot lists shot as item. A screenshot without a file to download is
// also listed as a failure, which is returned.
func (r *screenshotDownloadResult) addScreenshot(ctx context.Context, d *shared.Deps, client *asc.Client, shot asc.Resource[asc.AppScreenshotAttributes], item screenshotDownloadItem) error {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	var err error
	item.URL, err = resolveScreenshotDownloadURL(requestCtx, client, shot)
	r.Items = append(r.Items, item)
	if err != nil {
		r.Failures = append(r.Failures, screenshotDownloadFailure{
			Locale: item.Locale, ID: item.ID, DisplayType: item.DisplayType, OutputPath: item.OutputPath, Error: err.Error(),
		})
	}
	return err
}

// NewAssetsScreenshotsDownloadCommand returns the screenshots download subcommand.
func NewAssetsScreenshotsDownloadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("download", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "id", "appScreenshots", "Screenshot ID to download")
	localizationID := shared.BindResourceIDFlag(fs, "version-localization", "appStoreVersionLocalizations", "App Store version localization ID (download all screenshots)")
	outputPath := fs.String("output", "", "Output file path (required with --id); with --output-dir, the summary format: json, table, markdown")
	outputDir := fs.String("output-dir", "", "Output directory (required with --version-localization and with --version or --version-id)")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID env); optional with a version ID")
	version := fs.String("version", "", "App Store version string or version ID (download the screenshots of the whole version)")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (download the screenshots of the whole version)")
	platform := fs.String("platform", "", "Platform of the version: IOS, MAC_OS, TV_OS, VISION_OS (defaults to IOS for version strings; IDs use their actual platform)")
	locale := shared.BindOnceCSVFlag(fs, "locale", "Comma-separated locales to download from the version (default: every localization)")
	deviceType := shared.BindOnceCSVFlag(fs, "device-type", "Comma-separated device types to download from the version, e.g. IPHONE_65,IPAD_PRO_3GEN_129 (default: all)")
	overwrite := fs.Bool("overwrite", false, "Overwrite existing files")
	format := shared.BindOutputFlagsWith(fs, "format", "json", "Summary output format: json (default), table, markdown")

	return &ffcli.Command{
		Name:       "download",
		ShortUsage: "asc screenshots download (--id \"SCREENSHOT_ID\" --output \"./screenshot.png\") | (--version-localization \"VERSION_LOCALIZATION_ID\" --output-dir \"./screenshots\") | (--app \"APP_ID\" (--version \"1.2.3\" | --version-id \"VERSION_ID\") [--locale \"en-US,de-DE\"] [--device-type \"IPHONE_65\"] --output-dir \"./screenshots\")",
		ShortHelp:  "Download App Store screenshots to disk.",
		LongHelp: `Download App Store screenshots to disk.

--version-localization is the App Store version localization resource ID
returned as data[].id by "asc localizations list --version VERSION_ID --output json".
It is not the locale code such as en-US.

--app with --version or --version-id downloads every localization of the
version. With a version ID, --app may be omitted; a default app must own the
version. --locale and --device-type narrow the download. Files are saved as
  OUTPUT_DIR/DEVICE_TYPE/LOCALE/01_name.png
where the number is the position in the screenshot set. Each device folder is a
--path for asc screenshots upload --app, which reads the files back in the same
order. Start with an empty directory: files left from an earlier download are
not removed, and an upload would include them.

Asset Library placements whose image is in none of the localization's
screenshot sets are not downloaded. They are listed in "skippedPlacements".
A localization whose placements could not be read is listed in
"placementsNotChecked"; its screenshots are still downloaded.

Existing files are not replaced: without --overwrite, each one is reported as a
failure. With --overwrite, every file is downloaded again, and a PNG with the
same image is left untouched and marked "unchanged".

Examples:
  asc screenshots download --app "123456789" --version "1.2.3" --output-dir "./screenshots"
  asc screenshots download --app "123456789" --version "1.2.3" --locale "en-US,de-DE" --device-type "IPHONE_65" --output-dir "./screenshots"
  asc screenshots upload --app "123456789" --version "1.2.4" --path "./screenshots/APP_IPHONE_65" --device-type "IPHONE_65" --dry-run
  asc screenshots download --id "SCREENSHOT_ID" --output "./screenshot.png"
  asc localizations list --version "VERSION_ID" --output json --locale "en-US"
  asc screenshots download --version-localization "VERSION_LOCALIZATION_ID" --output-dir "./screenshots"
  asc screenshots download --version-localization "VERSION_LOCALIZATION_ID" --output-dir "./screenshots" --overwrite`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			outputFile, err := downloadOutputPath(d, fs, *id, *outputPath, *outputDir, format)
			if err != nil {
				return err
			}
			idValue := strings.TrimSpace(*id)
			locID := strings.TrimSpace(*localizationID)

			versionOptions := screenshotVersionDownloadOptions{
				App: *appID, Version: *version, VersionID: *versionID, Platform: *platform, Locales: locale.String(), DeviceTypes: deviceType.String(),
			}
			versionMode := versionOptions.requested()
			if err := d.RejectBlankFlags(fs, "app", "version", "version-id", "platform", "locale", "device-type"); err != nil {
				return err
			}
			if versionMode {
				// A blank ID must not turn the download of one screenshot or localization into a whole version.
				if err := d.RejectBlankFlags(fs, "id", "version-localization"); err != nil {
					return err
				}
			}

			if idValue == "" && locID == "" && !versionMode {
				fmt.Fprintln(d.IO.ErrOut, "Error: --id, --version-localization, or --app with --version is required")
				return shared.MissingRequiredUsageError("")
			}
			if versionMode && (idValue != "" || locID != "") {
				return d.InvalidUsageError("--id and --version-localization cannot be combined with --app, --version, --version-id, --platform, --locale, or --device-type")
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
			var versionRequest screenshotVersionDownload
			if versionMode {
				var err error
				if versionRequest, err = versionOptions.parse(d); err != nil {
					return err
				}
				versionRequest.appSelector.WritesFiles = true
				if outputFile != "" {
					return d.InvalidUsageError("--output only applies to --id; pass a directory with --output-dir")
				}
				if outputDirValue == "" {
					return d.RequiredFlag("--output-dir")
				}
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("screenshots download: %w", err)
			}

			cleanOutputDir := ""
			if outputDirValue != "" {
				cleanOutputDir = filepath.Clean(outputDirValue)
			}
			result := &screenshotDownloadResult{
				VersionLocalizationID: locID,
				OutputDir:             cleanOutputDir,
				Overwrite:             *overwrite,
			}

			items := make([]screenshotDownloadItem, 0, 8)
			var outputRoot *rootfs.Root
			var failureCause error
			outputParameter := "--output"

			if idValue != "" {
				requestCtx, cancel := d.Timeout(ctx)
				resp, err := client.GetAppScreenshot(requestCtx, idValue)
				cancel()
				if err != nil {
					return fmt.Errorf("screenshots download: failed to fetch screenshot: %w", err)
				}

				downloadURL, err := resolveImageAssetDownloadURL(resp.Data.Attributes.ImageAsset, resp.Data.Attributes.FileName)
				if err != nil {
					items = append(items, screenshotDownloadItem{
						ID:         idValue,
						FileName:   strings.TrimSpace(resp.Data.Attributes.FileName),
						OutputPath: outputFile,
					})
					result.Items = items
					result.Failures = append(result.Failures, screenshotDownloadFailure{
						ID:         idValue,
						OutputPath: outputFile,
						Error:      err.Error(),
					})
					result.Total = 1
					result.Failed = 1

					if printErr := d.PrintOutputWithRenderers(
						result,
						*format.Output,
						*format.Pretty,
						func() error { return renderScreenshotDownloadResult(d.IO.Out, result, false) },
						func() error { return renderScreenshotDownloadResult(d.IO.Out, result, true) },
					); printErr != nil {
						return printErr
					}
					return mediaDownloadFailure("screenshots download: 1 file failed", err, "--output")
				}

				items = append(items, screenshotDownloadItem{
					ID:         idValue,
					FileName:   strings.TrimSpace(resp.Data.Attributes.FileName),
					URL:        downloadURL,
					OutputPath: outputFile,
				})
			} else {
				outputParameter = "--output-dir"
				root, err := rootfs.New(d.OSPath(outputDirValue))
				if err != nil {
					return shared.ClassifyLocalFileError(fmt.Errorf("screenshots download: failed to prepare output directory: %w", err), "--output-dir", shared.DiagnosticInvalidInput)
				}
				defer root.Close()
				outputRoot = &root
			}
			prepareOutputDir := func() error {
				if err := outputRoot.MkdirAll(".", 0o755); err != nil {
					return shared.ClassifyLocalFileError(fmt.Errorf("screenshots download: failed to prepare output directory: %w", err), "--output-dir", shared.DiagnosticInvalidInput)
				}
				return nil
			}

			switch {
			case versionMode:
				failureCause, err = collectVersionScreenshots(ctx, d, client, versionRequest, outputDirValue, result)
				if err != nil {
					return fmt.Errorf("screenshots download: %w", err)
				}
				// Only now, so a wrong version or locale leaves no empty directory.
				if err := prepareOutputDir(); err != nil {
					return err
				}
			case locID != "":
				if err := prepareOutputDir(); err != nil {
					return err
				}
				setsResp, err := client.GetAllAppScreenshotSets(ctx, locID, asc.WithAppScreenshotSetsIncludeScreenshots(), asc.WithAppScreenshotSetsRequestContext(d.Timeout))
				if err != nil {
					return fmt.Errorf("screenshots download: failed to fetch sets: %w", err)
				}
				includedShots := asc.IncludedAppScreenshots(setsResp)

				sets := make([]asc.Resource[asc.AppScreenshotSetAttributes], 0, len(setsResp.Data))
				sets = append(sets, setsResp.Data...)
				sort.Slice(sets, func(i, j int) bool {
					di := strings.ToUpper(strings.TrimSpace(sets[i].Attributes.ScreenshotDisplayType))
					dj := strings.ToUpper(strings.TrimSpace(sets[j].Attributes.ScreenshotDisplayType))
					if di == dj {
						return sets[i].ID < sets[j].ID
					}
					return di < dj
				})

				for _, set := range sets {
					displayType := strings.TrimSpace(set.Attributes.ScreenshotDisplayType)
					safeDisplayType := shared.SanitizePathSegment(displayType)
					if safeDisplayType == "" {
						safeDisplayType = "unknown"
					}

					shots, ok := includedShots[set.ID]
					if !ok {
						shotsResp, err := client.GetAllAppScreenshots(ctx, set.ID, asc.WithAppScreenshotsRequestContext(d.Timeout))
						if err != nil {
							return fmt.Errorf("screenshots download: failed to fetch screenshots for set %s: %w", set.ID, err)
						}

						requestCtx, cancel := d.Timeout(ctx)
						orderedIDs, err := GetOrderedAppScreenshotIDs(requestCtx, client, set.ID)
						cancel()
						if err != nil {
							return fmt.Errorf("screenshots download: failed to fetch screenshot order for set %s: %w", set.ID, err)
						}
						shots = orderMediaForDownload(shotsResp.Data, orderedIDs, func(a asc.AppScreenshotAttributes) string { return a.FileName })
					}

					for idx, shot := range shots {
						safeShotID := shared.SanitizePathSegment(shot.ID)
						if safeShotID == "" {
							safeShotID = fmt.Sprintf("item-%d", idx+1)
						}
						base := sanitizeBaseFileName(shot.Attributes.FileName)
						if base == "" {
							base = safeShotID
						}
						if base == "" {
							base = fmt.Sprintf("screenshot-%d", idx+1)
						}

						destName := fmt.Sprintf("%02d_%s_%s", idx+1, safeShotID, base)
						relPath := filepath.Join(safeDisplayType, destName)
						destPath := filepath.Join(outputDirValue, relPath)

						err := result.addScreenshot(ctx, d, client, shot, screenshotDownloadItem{
							ID:          strings.TrimSpace(shot.ID),
							DisplayType: displayType,
							FileName:    strings.TrimSpace(shot.Attributes.FileName),
							OutputPath:  destPath,
							relPath:     relPath,
						})
						if err != nil {
							failureCause = cmp.Or(failureCause, err)
						}
					}
				}
			}

			if outputRoot != nil {
				items = result.Items
			}

			type downloadOutcome struct {
				written     int64
				contentType string
				unchanged   bool
				err         error
			}
			outcomes := make([]downloadOutcome, len(items))
			slots := make(chan struct{}, screenshotDownloadConcurrency)
			var wg sync.WaitGroup
			for i := range items {
				item := items[i]
				if strings.TrimSpace(item.URL) == "" {
					continue
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					slots <- struct{}{}
					defer func() { <-slots }()
					downloadCtx, cancel := d.DownloadTimeout(ctx)
					defer cancel()
					outcome := &outcomes[i]
					if outputRoot != nil {
						outcome.written, outcome.contentType, outcome.unchanged, outcome.err = downloadScreenshotURLToFileInRoot(downloadCtx, d, item.URL, outputRoot, item.relPath, *overwrite)
					} else {
						outcome.written, outcome.contentType, outcome.unchanged, outcome.err = downloadScreenshotURLToFile(downloadCtx, d, item.URL, item.OutputPath, *overwrite)
					}
				}()
			}
			wg.Wait()

			for i := range items {
				item := &items[i]
				if strings.TrimSpace(item.URL) == "" {
					continue
				}

				outcome := outcomes[i]
				written, contentType, unchanged, err := outcome.written, outcome.contentType, outcome.unchanged, outcome.err
				if err != nil {
					failureCause = cmp.Or(failureCause, err)
					result.Failures = append(result.Failures, screenshotDownloadFailure{
						Locale:      item.Locale,
						ID:          item.ID,
						DisplayType: item.DisplayType,
						URL:         item.URL,
						OutputPath:  item.OutputPath,
						Error:       err.Error(),
					})
					continue
				}

				item.BytesWritten = written
				item.ContentType = contentType
				item.Unchanged = unchanged
				result.Downloaded++
				if unchanged {
					result.Unchanged++
				}
			}

			result.Items = items
			result.Total = len(items)
			result.Failed = len(result.Failures)

			if err := d.PrintOutputWithRenderers(
				result,
				*format.Output,
				*format.Pretty,
				func() error { return renderScreenshotDownloadResult(d.IO.Out, result, false) },
				func() error { return renderScreenshotDownloadResult(d.IO.Out, result, true) },
			); err != nil {
				return err
			}

			if result.Failed > 0 {
				return mediaDownloadFailure(fmt.Sprintf("screenshots download: %d file(s) failed", result.Failed), failureCause, outputParameter)
			}
			return nil
		},
	}
}

func resolveScreenshotDownloadURL(ctx context.Context, client *asc.Client, shot asc.Resource[asc.AppScreenshotAttributes]) (string, error) {
	imageAsset := shot.Attributes.ImageAsset
	if imageAsset == nil || strings.TrimSpace(imageAsset.TemplateURL) == "" {
		full, err := client.GetAppScreenshot(ctx, shot.ID)
		if err != nil {
			return "", fmt.Errorf("fetch screenshot metadata: %w", err)
		}
		imageAsset = full.Data.Attributes.ImageAsset
	}
	return resolveImageAssetDownloadURL(imageAsset, shot.Attributes.FileName)
}

func orderMediaForDownload[T any](items []asc.Resource[T], orderedIDs []string, fileName func(T) string) []asc.Resource[T] {
	ordered := append([]asc.Resource[T](nil), items...)
	orderByID := make(map[string]int, len(orderedIDs))
	for idx, id := range orderedIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, exists := orderByID[id]; exists {
			continue
		}
		orderByID[id] = idx
	}

	sort.SliceStable(ordered, func(i, j int) bool {
		iOrder, iOK := orderByID[strings.TrimSpace(ordered[i].ID)]
		jOrder, jOK := orderByID[strings.TrimSpace(ordered[j].ID)]
		switch {
		case iOK && jOK:
			return iOrder < jOrder
		case iOK:
			return true
		case jOK:
			return false
		}

		fi := strings.ToLower(strings.TrimSpace(fileName(ordered[i].Attributes)))
		fj := strings.ToLower(strings.TrimSpace(fileName(ordered[j].Attributes)))
		if fi == fj {
			return ordered[i].ID < ordered[j].ID
		}
		return fi < fj
	})

	return ordered
}

func renderScreenshotDownloadResult(w io.Writer, result *screenshotDownloadResult, markdown bool) error {
	if result == nil {
		return fmt.Errorf("result is nil")
	}

	render := asc.RenderTableTo
	if markdown {
		render = asc.MarkdownTables()
	}

	targetHeaders, target := []string{"Version Localization"}, []string{result.VersionLocalizationID}
	withLocale := func(_ string, cells ...string) []string { return cells }
	if result.VersionID != "" {
		targetHeaders = []string{"App ID", "Version", "Version ID", "Platform"}
		target = []string{result.AppID, result.Version, result.VersionID, result.Platform}
		withLocale = func(locale string, cells ...string) []string { return append([]string{locale}, cells...) }
	}
	render(w,
		append(targetHeaders, "Output Dir", "Overwrite", "Total", "Downloaded", "Unchanged", "Failed"),
		[][]string{append(target,
			result.OutputDir,
			fmt.Sprintf("%t", result.Overwrite),
			fmt.Sprintf("%d", result.Total),
			fmt.Sprintf("%d", result.Downloaded),
			fmt.Sprintf("%d", result.Unchanged),
			fmt.Sprintf("%d", result.Failed),
		)},
	)

	if len(result.Items) > 0 {
		rows := make([][]string, 0, len(result.Items))
		for _, item := range result.Items {
			rows = append(rows, withLocale(item.Locale,
				item.ID,
				item.DisplayType,
				item.FileName,
				item.OutputPath,
				fmt.Sprintf("%t", item.Unchanged),
				fmt.Sprintf("%d", item.BytesWritten),
			))
		}
		render(w, withLocale("Locale", "ID", "Display Type", "File Name", "Output Path", "Unchanged", "Bytes"), rows)
	}

	if len(result.Failures) > 0 {
		rows := make([][]string, 0, len(result.Failures))
		for _, f := range result.Failures {
			rows = append(rows, withLocale(f.Locale,
				f.ID,
				f.DisplayType,
				f.OutputPath,
				f.Error,
			))
		}
		render(w, withLocale("Locale", "ID", "Display Type", "Output Path", "Error"), rows)
	}

	if len(result.SkippedPlacements) > 0 {
		rows := make([][]string, 0, len(result.SkippedPlacements))
		for _, p := range result.SkippedPlacements {
			rows = append(rows, []string{p.Locale, p.PlacementID, p.PlacementType, p.PlacementGroup, p.State, p.ImageID})
		}
		render(w, []string{"Locale", "Skipped Placement", "Placement Type", "Placement Group", "State", "Image ID"}, rows)
	}
	if len(result.PlacementsNotChecked) > 0 {
		render(w, []string{"Placements Not Checked"}, [][]string{{strings.Join(result.PlacementsNotChecked, ", ")}})
	}

	return nil
}
