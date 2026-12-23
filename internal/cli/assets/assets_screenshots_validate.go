package assets

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const (
	screenshotValidateSeverityInfo    = "info"
	screenshotValidateSeverityWarning = "warning"
	screenshotValidateSeverityError   = "error"
)

type screenshotValidateFile struct {
	Order    int    `json:"order"`
	FilePath string `json:"filePath"`
	FileName string `json:"fileName"`
	Hidden   bool   `json:"hidden,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Status   string `json:"status,omitempty"`
}

type screenshotValidateIssue struct {
	Code        string `json:"code"`
	Severity    string `json:"severity"`
	FilePath    string `json:"filePath,omitempty"`
	FileName    string `json:"fileName,omitempty"`
	DuplicateOf string `json:"duplicateOf,omitempty"`
	Match       string `json:"match,omitempty"`
	Message     string `json:"message"`
	Remediation string `json:"remediation,omitempty"`
}

type screenshotValidateResult struct {
	Path           string                    `json:"path"`
	DisplayType    string                    `json:"displayType"`
	APIDisplayType string                    `json:"apiDisplayType,omitempty"`
	TotalFiles     int                       `json:"totalFiles"`
	ReadyFiles     int                       `json:"readyFiles"`
	ErrorCount     int                       `json:"errorCount"`
	WarningCount   int                       `json:"warningCount"`
	Files          []screenshotValidateFile  `json:"files,omitempty"`
	Issues         []screenshotValidateIssue `json:"issues,omitempty"`
}

// NewAssetsScreenshotsValidateCommand returns the screenshots validate subcommand.
func NewAssetsScreenshotsValidateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("validate", flag.ExitOnError)

	path := fs.String("path", "", "Path to screenshot file or directory")
	deviceType := fs.String("device-type", "", "Device type (e.g., IPHONE_65 or IPAD_PRO_3GEN_129)")
	shared.BindFlagAlias(fs, "display-type", "device-type")
	fanOut := fs.Bool("fan-out", false, "Validate every locale directory under --path, using the layout of screenshots upload without --locale")
	locales := fs.String("locale", "", "With --fan-out: comma-separated locales that must be present, and no others")
	expect := fs.Int("expect", 0, fmt.Sprintf("Exact number of screenshots required, in each locale with --fan-out (1-%d)", appScreenshotSetMaxScreenshots))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "validate",
		ShortUsage: "asc screenshots validate --path \"./screenshots\" --device-type \"IPHONE_65\" [--expect N] [--fan-out [--locale \"en-US,de-DE\"]]",
		ShortHelp:  "Validate screenshot assets locally before upload.",
		LongHelp: `Validate screenshot assets locally before upload.

This preflight mirrors upload file ordering and reports common local problems
before any App Store Connect mutation happens, including hidden images,
unreadable assets, unsupported dimensions, images whose encoded format
contradicts their file extension, PNG alpha channels or transparency,
duplicate decoded pixels, and more than 10 screenshots for one set. In a directory, the .png, .jpg, and .jpeg files are
the screenshots; other files, such as the HTML a mockup was rendered from or
.DS_Store, are reported as skipped warnings.

--expect fails the check when the number of screenshots is different.

--fan-out checks a whole local listing in one run. It reads --path like
asc screenshots upload does without --locale: the immediate children are locale
directories, each is scanned recursively, and only files matching --device-type
count. Screenshots of another size are reported as skipped warnings. --locale
lists the locales that must be there; a missing one and an extra one are both
errors. Every locale is reported before the command exits non-zero.

Examples:
  asc screenshots validate --path "./screenshots" --device-type "IPHONE_65"
  asc screenshots validate --path "./screenshots/ipad" --device-type "IPAD_PRO_3GEN_129"
  asc screenshots validate --path "./screenshots" --device-type "IPHONE_65" --output table
  asc screenshots validate --path "./screenshots" --device-type "IPHONE_65" --fan-out --expect 10 --locale "en-US,de-DE"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			pathValue := strings.TrimSpace(*path)
			if pathValue == "" {
				return d.RequiredFlag("--path")
			}
			deviceValue := strings.TrimSpace(*deviceType)
			if deviceValue == "" {
				return d.RequiredFlag("--device-type")
			}

			displayType, err := normalizeScreenshotDisplayType(deviceValue)
			if err != nil {
				return screenshotUsageError(d, err.Error(), shared.DiagnosticInvalidInput, "--device-type")
			}

			if shared.FlagProvided(fs, "expect") && (*expect < 1 || *expect > appScreenshotSetMaxScreenshots) {
				return d.InvalidUsageErrorf("--expect must be between 1 and %d", appScreenshotSetMaxScreenshots)
			}
			if shared.FlagProvided(fs, "locale") && !*fanOut {
				return d.InvalidUsageError("--locale requires --fan-out")
			}
			expectedLocales, err := screenshotValidateLocales(d, *locales)
			if err != nil {
				return err
			}
			if shared.FlagProvided(fs, "locale") && len(expectedLocales) == 0 {
				return d.InvalidUsageError("--locale must name at least one locale")
			}

			var (
				result     any
				errorCount int
				render     func(markdown bool) error
			)
			if *fanOut {
				listing, listingErr := validateScreenshotListing(d, pathValue, displayType, expectedLocales, *expect)
				err = listingErr
				if err == nil {
					result, errorCount = listing, listing.ErrorCount
					render = func(markdown bool) error { return renderScreenshotValidateListing(d, listing, markdown) }
				}
			} else {
				single, singleErr := validateScreenshotAssets(d, pathValue, displayType)
				err = singleErr
				if err == nil {
					checkExpectedScreenshotCount(single, *expect)
					result, errorCount = single, single.ErrorCount
					render = func(markdown bool) error { return renderScreenshotValidateResult(d, single, markdown) }
				}
			}
			if err != nil {
				return fmt.Errorf("screenshots validate: %w", ClassifyMediaInputError(err, "--path"))
			}

			if err := d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return render(false) },
				func() error { return render(true) },
			); err != nil {
				return err
			}

			if errorCount > 0 {
				return shared.WithDiagnostic(
					shared.WithJSONRecoveryHint(
						shared.NewValidationReportedError(fmt.Errorf("screenshots validate: found %d error(s)", errorCount)),
						"Fix the validation errors reported on stdout, then rerun asc screenshots validate --path DIR --device-type DEVICE_TYPE with your other flags.",
					),
					shared.DiagnosticStateNotReady,
					"",
				)
			}

			return nil
		},
	}
}

func validateScreenshotAssets(d *shared.Deps, pathValue, displayType string) (*screenshotValidateResult, error) {
	rawPath := strings.TrimSpace(pathValue)
	apiDisplayType := asc.CanonicalScreenshotDisplayTypeForAPI(displayType)
	result := &screenshotValidateResult{
		Path:        rawPath,
		DisplayType: displayType,
		Files:       make([]screenshotValidateFile, 0),
		Issues:      make([]screenshotValidateIssue, 0),
	}
	if apiDisplayType != "" && apiDisplayType != displayType {
		result.APIDisplayType = apiDisplayType
	}

	paths, skipped, _, err := collectScreenshotPaths(d.OSPath(rawPath))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		appendScreenshotValidateIssue(result, screenshotValidateIssue{
			Code:        "no_files",
			Severity:    screenshotValidateSeverityError,
			Message:     noScreenshotFilesError(rawPath, skipped).Error(),
			Remediation: "Add screenshot image files or point --path at a specific screenshot.",
		})
		return result, nil
	}
	for _, name := range skipped {
		appendScreenshotValidateIssue(result, screenshotValidateIssue{
			Code:        "skipped_file",
			Severity:    screenshotValidateSeverityWarning,
			FilePath:    filepath.Join(rawPath, name),
			FileName:    name,
			Message:     fmt.Sprintf("skipped %q: not a .png, .jpg, or .jpeg screenshot", name),
			Remediation: "Upload skips this file. Nothing to do unless it should be a screenshot; then export it as PNG or JPEG.",
		})
	}
	checkScreenshotFiles(result, paths, apiDisplayType)
	checkScreenshotSetLimit(result)
	return result, nil
}

func checkScreenshotSetLimit(result *screenshotValidateResult) {
	if result.TotalFiles > appScreenshotSetMaxScreenshots {
		appendScreenshotValidateIssue(result, screenshotValidateIssue{
			Code:        "too_many_files",
			Severity:    screenshotValidateSeverityError,
			Message:     fmt.Sprintf("%q contains %d screenshots; App Store screenshot sets allow at most %d images", result.Path, result.TotalFiles, appScreenshotSetMaxScreenshots),
			Remediation: fmt.Sprintf("Keep %d or fewer screenshots for this set, or upload only the first %d sorted files with asc screenshots upload --max-screenshots %d.", appScreenshotSetMaxScreenshots, appScreenshotSetMaxScreenshots, appScreenshotSetMaxScreenshots),
		})
	}
}

// checkExpectedScreenshotCount reports a set whose size is not expected. An
// empty set already has its own error.
func checkExpectedScreenshotCount(result *screenshotValidateResult, expected int) {
	if expected == 0 || result.TotalFiles == 0 || result.TotalFiles == expected {
		return
	}
	appendScreenshotValidateIssue(result, screenshotValidateIssue{
		Code:        "unexpected_count",
		Severity:    screenshotValidateSeverityError,
		Message:     fmt.Sprintf("%q contains %d screenshots; expected %d", result.Path, result.TotalFiles, expected),
		Remediation: "Add the missing screenshots or remove the extra ones, or correct --expect.",
	})
}

type screenshotFileCheckOutcome struct {
	fileResult screenshotValidateFile
	issues     []screenshotValidateIssue
	hasError   bool
	hasWarning bool
	hasDigest  bool
	digest     screenshotPixelDigest
}

const maxConcurrentScreenshotDecodes = 4

// checkScreenshotFiles runs every local screenshot check on paths in upload
// order and records the outcome in result. Uploads run it too, so validate
// and upload accept and reject the same files.
func checkScreenshotFiles(result *screenshotValidateResult, paths []string, apiDisplayType string) {
	result.TotalFiles = len(paths)
	if len(paths) == 0 {
		return
	}

	outcomes := make([]screenshotFileCheckOutcome, len(paths))
	workers := min(len(paths), max(1, min(runtime.GOMAXPROCS(0), maxConcurrentScreenshotDecodes)))
	if workers == 1 {
		for index, filePath := range paths {
			outcomes[index] = checkSingleScreenshotFile(index, filePath, apiDisplayType)
		}
	} else {
		var nextIndex atomic.Int64
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for {
					index := int(nextIndex.Add(1) - 1)
					if index >= len(paths) {
						return
					}
					outcomes[index] = checkSingleScreenshotFile(index, paths[index], apiDisplayType)
				}
			}()
		}
		wg.Wait()
	}

	seenPixelDigests := make(map[screenshotPixelDigest][]string, len(paths))
	for index := range outcomes {
		outcome := &outcomes[index]
		for _, issue := range outcome.issues {
			appendScreenshotValidateIssue(result, issue)
		}
		hasError := outcome.hasError
		if !hasError && outcome.hasDigest {
			hasError = checkDecodedPixelDuplicateDigest(
				result,
				outcome.fileResult.FilePath,
				outcome.fileResult.FileName,
				outcome.digest,
				seenPixelDigests,
			)
		}

		switch {
		case hasError:
			outcome.fileResult.Status = screenshotValidateSeverityError
		case outcome.hasWarning:
			outcome.fileResult.Status = screenshotValidateSeverityWarning
		default:
			outcome.fileResult.Status = "ok"
		}

		if !hasError {
			result.ReadyFiles++
		}
		result.Files = append(result.Files, outcome.fileResult)
	}
}

func checkSingleScreenshotFile(index int, filePath, apiDisplayType string) screenshotFileCheckOutcome {
	fileName := filepath.Base(filePath)
	outcome := screenshotFileCheckOutcome{
		fileResult: screenshotValidateFile{
			Order:    index + 1,
			FilePath: filePath,
			FileName: fileName,
		},
	}

	if strings.HasPrefix(fileName, ".") {
		outcome.fileResult.Hidden = true
		outcome.hasWarning = true
		outcome.issues = append(outcome.issues, screenshotValidateIssue{
			Code:        "hidden_file",
			Severity:    screenshotValidateSeverityWarning,
			FilePath:    filePath,
			FileName:    fileName,
			Message:     fmt.Sprintf("hidden file %q will be included in upload ordering", fileName),
			Remediation: "Rename or remove the hidden image before uploading if it is not a screenshot.",
		})
	}

	if err := asc.ValidateImageFile(filePath); err != nil {
		outcome.hasError = true
		outcome.issues = append(outcome.issues, screenshotValidateIssue{
			Code:        "read_failure",
			Severity:    screenshotValidateSeverityError,
			FilePath:    filePath,
			FileName:    fileName,
			Message:     err.Error(),
			Remediation: "Keep only regular, readable screenshot image files in the upload directory.",
		})
		return outcome
	}

	file, err := rootfs.OpenFile(filePath)
	if err != nil {
		outcome.hasError = true
		outcome.issues = append(outcome.issues, screenshotValidateIssue{
			Code:        "read_failure",
			Severity:    screenshotValidateSeverityError,
			FilePath:    filePath,
			FileName:    fileName,
			Message:     err.Error(),
			Remediation: "Replace this file with a valid PNG or JPEG screenshot.",
		})
		return outcome
	}
	defer file.Close()

	if _, formatErr := asc.ReadAppStoreImageFormatFrom(file); formatErr != nil {
		outcome.hasError = true
		issue := screenshotValidateIssue{
			Code:        "read_failure",
			Severity:    screenshotValidateSeverityError,
			FilePath:    filePath,
			FileName:    fileName,
			Message:     fmt.Sprintf("%q: %v", filePath, formatErr),
			Remediation: "Replace this file with a valid PNG or JPEG screenshot.",
		}
		if errors.Is(formatErr, asc.ErrAppStoreImageAlpha) {
			issue.Code = "alpha_channel"
			issue.Remediation = "Flatten this image onto an opaque background and re-export it as an RGB PNG or a JPEG without an alpha channel; App Store Connect rejects an alpha channel even when every pixel is opaque."
		}
		outcome.issues = append(outcome.issues, issue)
		if issue.Code != "alpha_channel" {
			return outcome
		}
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		outcome.hasError = true
		outcome.issues = append(outcome.issues, screenshotValidateIssue{
			Code:        "read_failure",
			Severity:    screenshotValidateSeverityError,
			FilePath:    filePath,
			FileName:    fileName,
			Message:     err.Error(),
			Remediation: "Replace this file with a valid PNG or JPEG screenshot.",
		})
		return outcome
	}

	cfg, format, err := image.DecodeConfig(file)
	if err != nil {
		outcome.hasError = true
		outcome.issues = append(outcome.issues, screenshotValidateIssue{
			Code:        "read_failure",
			Severity:    screenshotValidateSeverityError,
			FilePath:    filePath,
			FileName:    fileName,
			Message:     fmt.Sprintf("decode image dimensions for %q: %v", filePath, err),
			Remediation: "Replace this file with a valid PNG or JPEG screenshot.",
		})
		return outcome
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		outcome.hasError = true
		outcome.issues = append(outcome.issues, screenshotValidateIssue{
			Code:        "read_failure",
			Severity:    screenshotValidateSeverityError,
			FilePath:    filePath,
			FileName:    fileName,
			Message:     fmt.Sprintf("invalid image dimensions %dx%d for %q", cfg.Width, cfg.Height, filePath),
			Remediation: "Replace this file with a valid PNG or JPEG screenshot.",
		})
		return outcome
	}
	outcome.fileResult.Width = cfg.Width
	outcome.fileResult.Height = cfg.Height

	if err := asc.ValidateImageFormatMatchesExtension(filePath, format); err != nil {
		outcome.hasError = true
		outcome.issues = append(outcome.issues, screenshotValidateIssue{
			Code:        "format_mismatch",
			Severity:    screenshotValidateSeverityError,
			FilePath:    filePath,
			FileName:    fileName,
			Message:     err.Error(),
			Remediation: screenshotFormatMismatchRemediation(filePath, format),
		})
	}

	if err := asc.ValidateScreenshotDimensionsForSize(filePath, cfg.Width, cfg.Height, apiDisplayType); err != nil {
		outcome.hasError = true
		outcome.issues = append(outcome.issues, screenshotValidateIssue{
			Code:        "dimension_mismatch",
			Severity:    screenshotValidateSeverityError,
			FilePath:    filePath,
			FileName:    fileName,
			Message:     err.Error(),
			Remediation: fmt.Sprintf("Resize or replace this file to match %s screenshot requirements.", apiDisplayType),
		})
	}

	if !outcome.hasError {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			outcome.hasError = true
			outcome.issues = append(outcome.issues, screenshotValidateIssue{
				Code:        "read_failure",
				Severity:    screenshotValidateSeverityError,
				FilePath:    filePath,
				FileName:    fileName,
				Message:     err.Error(),
				Remediation: "Replace this file with a valid PNG or JPEG screenshot.",
			})
			return outcome
		}
		img, _, err := image.Decode(file)
		if err != nil {
			outcome.hasError = true
			outcome.issues = append(outcome.issues, screenshotValidateIssue{
				Code:        "read_failure",
				Severity:    screenshotValidateSeverityError,
				FilePath:    filePath,
				FileName:    fileName,
				Message:     fmt.Sprintf("decode image pixels for %q: %v", filePath, err),
				Remediation: "Replace this file with a valid PNG or JPEG screenshot.",
			})
			return outcome
		}
		outcome.digest = screenshotPixelDigestFromImage(img)
		outcome.hasDigest = true
	}

	return outcome
}

const screenshotValidateHint = " Run asc screenshots validate --path SCREENSHOT_PATH --device-type DEVICE_TYPE for the full report."

// screenshotFilesError turns the error issues from checkScreenshotFiles into
// the error an upload returns before reserving anything.
func screenshotFilesError(result *screenshotValidateResult) error {
	messages := make([]string, 0, result.ErrorCount)
	var diagnostic shared.DiagnosticCode
	var hint shared.JSONHint
	for _, issue := range result.Issues {
		if issue.Severity != screenshotValidateSeverityError {
			continue
		}
		messages = append(messages, issue.Message)
		if diagnostic == "" {
			diagnostic = shared.DiagnosticFileInvalidFormat
			switch issue.Code {
			case "dimension_mismatch":
				diagnostic = shared.DiagnosticInvalidInput
				hint = "Check the required dimensions with asc screenshots sizes --display-type DEVICE_TYPE."
			case "format_mismatch":
				hint = "Match the file extension to the encoded image format."
			case "alpha_channel", "duplicate_content":
				hint = shared.JSONHint(issue.Remediation)
			default:
				hint = "Use a readable PNG or JPEG screenshot."
			}
		}
	}
	if len(messages) == 0 {
		return nil
	}
	err := errors.New(messages[0])
	if len(messages) > 1 {
		err = fmt.Errorf("%d screenshot problems; run asc screenshots validate for the full report:\n  %s", len(messages), strings.Join(messages, "\n  "))
	}
	return shared.WithJSONRecoveryHint(markMediaInput(err, diagnostic), hint+screenshotValidateHint)
}

// screenshotFormatMismatchRemediation keeps the structured advice in step with
// the message: a rename is only useful when screenshot uploads collect the
// real format's extension, which they do for PNG and JPEG but not for GIF.
func screenshotFormatMismatchRemediation(filePath, format string) string {
	if renamed, ok := asc.SuggestedImageFileName(filePath, format); ok {
		return fmt.Sprintf("Rename this file to %s, or re-export it in the format its extension names.", renamed)
	}
	return "Re-export this file in the format its extension names; screenshot uploads do not collect its real format."
}

func checkDecodedPixelDuplicateDigest(result *screenshotValidateResult, filePath, fileName string, digest screenshotPixelDigest, seenPixelDigests map[screenshotPixelDigest][]string) bool {
	duplicateOf, err := findDecodedScreenshotDuplicate(filePath, seenPixelDigests[digest])
	if err != nil {
		appendScreenshotValidateIssue(result, screenshotValidateIssue{
			Code:        "read_failure",
			Severity:    screenshotValidateSeverityError,
			FilePath:    filePath,
			FileName:    fileName,
			Message:     err.Error(),
			Remediation: "Replace this file with a valid PNG or JPEG screenshot.",
		})
		return true
	}
	if duplicateOf == "" {
		seenPixelDigests[digest] = append(seenPixelDigests[digest], filePath)
		return false
	}

	duplicateName := filepath.Base(duplicateOf)
	appendScreenshotValidateIssue(result, screenshotValidateIssue{
		Code:        "duplicate_content",
		Severity:    screenshotValidateSeverityError,
		FilePath:    filePath,
		FileName:    fileName,
		DuplicateOf: duplicateName,
		Match:       "pixels",
		Message:     fmt.Sprintf("screenshot %q has decoded pixels identical to %q", fileName, duplicateName),
		Remediation: "Remove one duplicate or replace it with a distinct screenshot before uploading.",
	})
	return true
}

func findDecodedScreenshotDuplicate(path string, candidates []string) (string, error) {
	for _, candidate := range candidates {
		equal, err := decodedScreenshotPixelsEqual(candidate, path)
		if err != nil {
			return "", err
		}
		if equal {
			return candidate, nil
		}
	}
	return "", nil
}

func appendScreenshotValidateIssue(result *screenshotValidateResult, issue screenshotValidateIssue) {
	if result == nil {
		return
	}
	result.Issues = append(result.Issues, issue)
	switch issue.Severity {
	case screenshotValidateSeverityError:
		result.ErrorCount++
	case screenshotValidateSeverityWarning:
		result.WarningCount++
	}
}

func renderScreenshotValidateResult(d *shared.Deps, result *screenshotValidateResult, markdown bool) error {
	if result == nil {
		return fmt.Errorf("result is nil")
	}

	apiDisplayType := result.DisplayType
	if strings.TrimSpace(result.APIDisplayType) != "" {
		apiDisplayType = result.APIDisplayType
	}

	summaryRows := [][]string{
		{"path", result.Path},
		{"displayType", result.DisplayType},
		{"totalFiles", fmt.Sprintf("%d", result.TotalFiles)},
		{"readyFiles", fmt.Sprintf("%d", result.ReadyFiles)},
		{"errorCount", fmt.Sprintf("%d", result.ErrorCount)},
		{"warningCount", fmt.Sprintf("%d", result.WarningCount)},
	}
	if strings.TrimSpace(result.APIDisplayType) != "" && result.APIDisplayType != result.DisplayType {
		summaryRows = append(summaryRows[0:2], append([][]string{{"apiDisplayType", apiDisplayType}}, summaryRows[2:]...)...)
	}
	d.RenderSection("Summary", []string{"field", "value"}, summaryRows, markdown)

	if len(result.Files) > 0 {
		rows := make([][]string, 0, len(result.Files))
		for _, file := range result.Files {
			dimensions := "n/a"
			if file.Width > 0 && file.Height > 0 {
				dimensions = fmt.Sprintf("%dx%d", file.Width, file.Height)
			}
			rows = append(rows, []string{
				fmt.Sprintf("%d", file.Order),
				file.FileName,
				dimensions,
				file.Status,
				fmt.Sprintf("%t", file.Hidden),
				file.FilePath,
			})
		}
		d.RenderSection("Files", []string{"order", "file", "dimensions", "status", "hidden", "path"}, rows, markdown)
	}

	issueRows := make([][]string, 0, len(result.Issues))
	for _, issue := range result.Issues {
		issueRows = append(issueRows, []string{
			issue.Severity,
			issue.Code,
			shared.OrNA(issue.FileName),
			issue.Message,
			shared.OrNA(issue.Remediation),
		})
	}
	if len(issueRows) == 0 {
		issueRows = append(issueRows, []string{screenshotValidateSeverityInfo, "ok", "n/a", "No issues found", "n/a"})
	}
	d.RenderSection("Issues", []string{"severity", "code", "file", "message", "remediation"}, issueRows, markdown)
	return nil
}
