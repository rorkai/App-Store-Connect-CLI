package performance

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newPerformanceDownloadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("download", flag.ExitOnError)

	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID (or ASC_APP_ID)")
	buildID := shared.BindResourceIDFlag(fs, "build-id", "builds", "Build ID to download metrics for")
	shared.BindFlagAlias(fs, "build", "build-id")
	diagnosticID := fs.String("diagnostic-id", "", "Diagnostic signature ID to download logs for")
	platform := fs.String("platform", "", "Platform filter (IOS)")
	metricType := fs.String("metric-type", "", "Metric types (comma-separated: "+strings.Join(perfPowerMetricTypeList(), ", ")+")")
	deviceType := fs.String("device-type", "", "Device types (comma-separated, e.g., iPhone15,2)")
	limit := fs.Int("limit", 0, "Limit number of logs (max 200, diagnostic logs only)")
	output := fs.String("output", "", "Output file path (default: metrics/diagnostic file name)")
	decompress := fs.Bool("decompress", false, "Decompress gzip output (if compressed)")
	outputFlags := shared.BindMetadataOutputFlags(fs)

	return &ffcli.Command{
		Name:       "download",
		ShortUsage: "asc performance download [flags]",
		ShortHelp:  "Download metrics or diagnostic logs.",
		LongHelp: `Download metrics or diagnostic logs.

Examples:
  asc performance download --app "APP_ID" --output ./metrics.json
  asc performance download --build-id "BUILD_ID" --output ./metrics.json
  asc performance download --diagnostic-id "SIGNATURE_ID" --output ./diagnostic.json --decompress`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) (resultErr error) {
			if err := d.RejectOutputFormatAsPath(*output, "--output-format"); err != nil {
				return err
			}
			if err := d.ValidatePaginationFlags(ctx, fs, "performance download", 200); err != nil {
				return err
			}
			appFlag := strings.TrimSpace(*appID)
			trimmedBuildID := strings.TrimSpace(*buildID)
			trimmedDiagnosticID := strings.TrimSpace(*diagnosticID)

			selectionCount := 0
			if appFlag != "" {
				selectionCount++
			}
			if trimmedBuildID != "" {
				selectionCount++
			}
			if trimmedDiagnosticID != "" {
				selectionCount++
			}
			if selectionCount == 0 {
				appFlag = d.ResolveAppID(*appID)
				if appFlag == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --app, --build-id, or --diagnostic-id is required")
					return shared.MissingRequiredUsageError("")
				}
				selectionCount = 1
			}
			if selectionCount > 1 {
				return d.InvalidUsageError("--app, --build-id, and --diagnostic-id are mutually exclusive")
			}
			if trimmedDiagnosticID != "" && (strings.TrimSpace(*platform) != "" || strings.TrimSpace(*metricType) != "" || strings.TrimSpace(*deviceType) != "") {
				return d.UsageError("metric filters are not valid with --diagnostic-id")
			}
			if trimmedDiagnosticID == "" && *limit > 0 {
				return d.UsageError("--limit is only valid with --diagnostic-id")
			}

			platforms, err := normalizePerfPowerMetricPlatforms(shared.SplitCSVUpper(*platform), "--platform")
			if err != nil {
				return d.UsageErr(err)
			}
			metricTypes, err := normalizePerfPowerMetricTypes(shared.SplitCSVUpper(*metricType))
			if err != nil {
				return d.UsageErr(err)
			}

			defaultOutput := fmt.Sprintf("perf_power_metrics_%s.json", shared.FirstNonEmpty(trimmedBuildID, appFlag))
			if trimmedDiagnosticID != "" {
				defaultOutput = fmt.Sprintf("diagnostic_logs_%s.json", trimmedDiagnosticID)
			}
			// Every download writes this path. A second one depends on whether the
			// response is compressed, so it is checked when it is written.
			outputPath, _ := shared.ResolveReportOutputPaths(*output, defaultOutput, ".json", false)
			if err := d.CheckReportOutputsAvailable(outputPath); err != nil {
				return fmt.Errorf("performance download: %w", err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("performance download: %w", err)
			}

			requestCtx, cancel := d.DownloadTimeout(ctx)
			defer cancel()
			defer func() {
				resultErr = shared.WithDownloadTimeoutHint(ctx, requestCtx, resultErr)
			}()

			switch {
			case trimmedDiagnosticID != "":
				download, err := client.DownloadDiagnosticSignatureLogs(requestCtx, trimmedDiagnosticID, asc.Limit[asc.DiagnosticLogsOption](*limit))
				if err != nil {
					return fmt.Errorf("performance download: %w", err)
				}
				defer download.Body.Close()

				reader, isGzip, err := preparePerformanceDownloadReader(download.Body, *decompress)
				if err != nil {
					return fmt.Errorf("performance download: %w", err)
				}
				shouldDecompress := *decompress && isGzip
				compressedPath, decompressedPath := shared.ResolveReportOutputPaths(*output, defaultOutput, ".json", shouldDecompress)

				compressedSize, err := d.WriteReportToFile(compressedPath, reader)
				if err != nil {
					return fmt.Errorf("performance download: %w", err)
				}

				var decompressedSize int64
				if shouldDecompress {
					decompressedSize, err = d.DecompressGzipFile(ctx, compressedPath, decompressedPath)
					if err != nil {
						return fmt.Errorf("performance download: %w", err)
					}
				}

				result := &asc.PerformanceDownloadResult{
					DownloadType:          "diagnostic-logs",
					DiagnosticSignatureID: trimmedDiagnosticID,
					FilePath:              compressedPath,
					FileSize:              compressedSize,
					Decompressed:          shouldDecompress,
					DecompressedPath:      decompressedPath,
					DecompressedSize:      decompressedSize,
				}

				return d.PrintOutput(result, *outputFlags.OutputFormat, *outputFlags.Pretty)
			case trimmedBuildID != "":
				download, err := client.DownloadPerfPowerMetricsForBuild(
					requestCtx, trimmedBuildID,
					asc.WithPerfPowerMetricsPlatforms(platforms),
					asc.WithPerfPowerMetricsMetricTypes(metricTypes),
					asc.WithPerfPowerMetricsDeviceTypes(shared.SplitCSV(*deviceType)),
				)
				if err != nil {
					return fmt.Errorf("performance download: %w", err)
				}
				defer download.Body.Close()

				reader, isGzip, err := preparePerformanceDownloadReader(download.Body, *decompress)
				if err != nil {
					return fmt.Errorf("performance download: %w", err)
				}
				shouldDecompress := *decompress && isGzip
				compressedPath, decompressedPath := shared.ResolveReportOutputPaths(*output, defaultOutput, ".json", shouldDecompress)

				compressedSize, err := d.WriteReportToFile(compressedPath, reader)
				if err != nil {
					return fmt.Errorf("performance download: %w", err)
				}

				var decompressedSize int64
				if shouldDecompress {
					decompressedSize, err = d.DecompressGzipFile(ctx, compressedPath, decompressedPath)
					if err != nil {
						return fmt.Errorf("performance download: %w", err)
					}
				}

				result := &asc.PerformanceDownloadResult{
					DownloadType:     "metrics",
					BuildID:          trimmedBuildID,
					FilePath:         compressedPath,
					FileSize:         compressedSize,
					Decompressed:     shouldDecompress,
					DecompressedPath: decompressedPath,
					DecompressedSize: decompressedSize,
				}

				return d.PrintOutput(result, *outputFlags.OutputFormat, *outputFlags.Pretty)
			default:
				download, err := client.DownloadPerfPowerMetricsForApp(
					requestCtx, appFlag,
					asc.WithPerfPowerMetricsPlatforms(platforms),
					asc.WithPerfPowerMetricsMetricTypes(metricTypes),
					asc.WithPerfPowerMetricsDeviceTypes(shared.SplitCSV(*deviceType)),
				)
				if err != nil {
					return fmt.Errorf("performance download: %w", err)
				}
				defer download.Body.Close()

				reader, isGzip, err := preparePerformanceDownloadReader(download.Body, *decompress)
				if err != nil {
					return fmt.Errorf("performance download: %w", err)
				}
				shouldDecompress := *decompress && isGzip
				compressedPath, decompressedPath := shared.ResolveReportOutputPaths(*output, defaultOutput, ".json", shouldDecompress)

				compressedSize, err := d.WriteReportToFile(compressedPath, reader)
				if err != nil {
					return fmt.Errorf("performance download: %w", err)
				}

				var decompressedSize int64
				if shouldDecompress {
					decompressedSize, err = d.DecompressGzipFile(ctx, compressedPath, decompressedPath)
					if err != nil {
						return fmt.Errorf("performance download: %w", err)
					}
				}

				result := &asc.PerformanceDownloadResult{
					DownloadType:     "metrics",
					AppID:            appFlag,
					FilePath:         compressedPath,
					FileSize:         compressedSize,
					Decompressed:     shouldDecompress,
					DecompressedPath: decompressedPath,
					DecompressedSize: decompressedSize,
				}

				return d.PrintOutput(result, *outputFlags.OutputFormat, *outputFlags.Pretty)
			}
		},
	}
}

func preparePerformanceDownloadReader(reader io.Reader, decompress bool) (io.Reader, bool, error) {
	reader, err := shared.RequireReportBody(reader)
	if err != nil || !decompress {
		return reader, false, err
	}

	buffered := bufio.NewReader(reader)
	header, err := buffered.Peek(2)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	isGzip := len(header) >= 2 && header[0] == 0x1f && header[1] == 0x8b
	return buffered, isGzip, nil
}
