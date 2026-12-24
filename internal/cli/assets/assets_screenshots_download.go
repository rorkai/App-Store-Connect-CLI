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
	ID          string `json:"id,omitempty"`
	DisplayType string `json:"displayType,omitempty"`
	URL         string `json:"url,omitempty"`
	OutputPath  string `json:"outputPath,omitempty"`
	Error       string `json:"error"`
}

type screenshotDownloadResult struct {
	VersionLocalizationID string `json:"versionLocalizationId,omitempty"`
	OutputDir             string `json:"outputDir,omitempty"`
	Overwrite             bool   `json:"overwrite"`

	Total      int `json:"total"`
	Downloaded int `json:"downloaded"`
	Unchanged  int `json:"unchanged"`
	Failed     int `json:"failed"`

	Items    []screenshotDownloadItem    `json:"items,omitempty"`
	Failures []screenshotDownloadFailure `json:"failures,omitempty"`
}

// NewAssetsScreenshotsDownloadCommand returns the screenshots download subcommand.
func NewAssetsScreenshotsDownloadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("download", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "id", "appScreenshots", "Screenshot ID to download")
	localizationID := shared.BindResourceIDFlag(fs, "version-localization", "appStoreVersionLocalizations", "App Store version localization ID (download all screenshots)")
	outputPath := fs.String("output", "", "Output file path (required with --id)")
	outputDir := fs.String("output-dir", "", "Output directory (required with --version-localization)")
	overwrite := fs.Bool("overwrite", false, "Overwrite existing files")
	format := shared.BindOutputFlagsWith(fs, "format", "json", "Summary output format: json (default), table, markdown")

	return &ffcli.Command{
		Name:       "download",
		ShortUsage: "asc screenshots download (--id \"SCREENSHOT_ID\" --output \"./screenshot.png\") | (--version-localization \"VERSION_LOCALIZATION_ID\" --output-dir \"./screenshots\")",
		ShortHelp:  "Download App Store screenshots to disk.",
		LongHelp: `Download App Store screenshots to disk.

--version-localization is the App Store version localization resource ID
returned as data[].id by "asc localizations list --version VERSION_ID --output json".
It is not the locale code such as en-US.

Examples:
  asc screenshots download --id "SCREENSHOT_ID" --output "./screenshot.png"
  asc localizations list --version "VERSION_ID" --output json --locale "en-US"
  asc screenshots download --version-localization "VERSION_LOCALIZATION_ID" --output-dir "./screenshots"
  asc screenshots download --version-localization "VERSION_LOCALIZATION_ID" --output-dir "./screenshots" --overwrite`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RejectOutputFormatAsPath(*outputPath, "--format"); err != nil {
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

			outputFile := strings.TrimSpace(*outputPath)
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
				if err := root.MkdirAll(".", 0o755); err != nil {
					_ = root.Close()
					return shared.ClassifyLocalFileError(fmt.Errorf("screenshots download: failed to prepare output directory: %w", err), "--output-dir", shared.DiagnosticInvalidInput)
				}
				defer root.Close()
				outputRoot = &root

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

						requestCtx, cancel := d.Timeout(ctx)
						downloadURL, err := resolveScreenshotDownloadURL(requestCtx, client, shot)
						cancel()
						if err != nil {
							failureCause = cmp.Or(failureCause, err)
							items = append(items, screenshotDownloadItem{
								ID:          strings.TrimSpace(shot.ID),
								DisplayType: displayType,
								FileName:    strings.TrimSpace(shot.Attributes.FileName),
								OutputPath:  destPath,
								relPath:     relPath,
							})
							result.Failures = append(result.Failures, screenshotDownloadFailure{
								ID:          strings.TrimSpace(shot.ID),
								DisplayType: displayType,
								OutputPath:  destPath,
								Error:       err.Error(),
							})
							continue
						}

						items = append(items, screenshotDownloadItem{
							ID:          strings.TrimSpace(shot.ID),
							DisplayType: displayType,
							FileName:    strings.TrimSpace(shot.Attributes.FileName),
							URL:         downloadURL,
							OutputPath:  destPath,
							relPath:     relPath,
						})
					}
				}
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
		render = asc.RenderMarkdownTo
	}

	render(w,
		[]string{"Version Localization", "Output Dir", "Overwrite", "Total", "Downloaded", "Unchanged", "Failed"},
		[][]string{{
			result.VersionLocalizationID,
			result.OutputDir,
			fmt.Sprintf("%t", result.Overwrite),
			fmt.Sprintf("%d", result.Total),
			fmt.Sprintf("%d", result.Downloaded),
			fmt.Sprintf("%d", result.Unchanged),
			fmt.Sprintf("%d", result.Failed),
		}},
	)

	if len(result.Items) > 0 {
		rows := make([][]string, 0, len(result.Items))
		for _, item := range result.Items {
			rows = append(rows, []string{
				item.ID,
				item.DisplayType,
				item.FileName,
				item.OutputPath,
				fmt.Sprintf("%t", item.Unchanged),
				fmt.Sprintf("%d", item.BytesWritten),
			})
		}
		render(w, []string{"ID", "Display Type", "File Name", "Output Path", "Unchanged", "Bytes"}, rows)
	}

	if len(result.Failures) > 0 {
		rows := make([][]string, 0, len(result.Failures))
		for _, f := range result.Failures {
			rows = append(rows, []string{
				f.ID,
				f.DisplayType,
				f.OutputPath,
				f.Error,
			})
		}
		render(w, []string{"ID", "Display Type", "Output Path", "Error"}, rows)
	}

	return nil
}
