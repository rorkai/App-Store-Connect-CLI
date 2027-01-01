package assets

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

type screenshotUploadFailureArtifact struct {
	VersionLocalizationID string                       `json:"versionLocalizationId"`
	Path                  string                       `json:"path,omitempty"`
	RootPath              string                       `json:"rootPath,omitempty"`
	DeviceType            string                       `json:"deviceType,omitempty"`
	DisplayType           string                       `json:"displayType,omitempty"`
	SkipExisting          bool                         `json:"skipExisting,omitempty"`
	Replace               bool                         `json:"replace,omitempty"`
	Replacement           *screenshotReplacement       `json:"replacement,omitempty"`
	SetID                 string                       `json:"setId,omitempty"`
	Files                 []string                     `json:"files,omitempty"`
	OrderedIDs            []string                     `json:"orderedIds,omitempty"`
	PendingFiles          []string                     `json:"pendingFiles,omitempty"`
	PendingAssets         []screenshotPendingAsset     `json:"pendingAssets,omitempty"`
	CleanupFailures       []screenshotPendingAsset     `json:"cleanupFailures,omitempty"`
	Results               []asc.AssetUploadResultItem  `json:"results,omitempty"`
	Failures              []asc.AssetUploadFailureItem `json:"failures,omitempty"`
	Error                 string                       `json:"error,omitempty"`
	GeneratedAt           string                       `json:"generatedAt"`
}

type screenshotPendingAsset struct {
	FileName string `json:"fileName"`
	FilePath string `json:"filePath"`
	AssetID  string `json:"assetId"`
	Checksum string `json:"checksum"`
	State    string `json:"state"`
}

type screenshotUploadPreparedState struct {
	Set            asc.Resource[asc.AppScreenshotSetAttributes]
	Files          []string
	SkippedResults []asc.AssetUploadResultItem
	OrderedIDs     []string
	ExistingCount  int
}

func buildAppScreenshotUploadResult(localizationID string, set asc.Resource[asc.AppScreenshotSetAttributes], dryRun bool, results []asc.AssetUploadResultItem) asc.AppScreenshotUploadResult {
	result := asc.AppScreenshotUploadResult{
		VersionLocalizationID: localizationID,
		SetID:                 set.ID,
		DisplayType:           set.Attributes.ScreenshotDisplayType,
		DryRun:                dryRun,
		Results:               results,
	}
	finalizeAppScreenshotUploadResult(&result)
	return result
}

func finalizeAppScreenshotUploadResult(result *asc.AppScreenshotUploadResult) {
	if result == nil {
		return
	}

	uploaded := 0
	skipped := 0
	for _, item := range result.Results {
		state := strings.ToLower(strings.TrimSpace(item.State))
		switch {
		case item.Skipped || state == "skipped":
			skipped++
		case state == "would-delete" || state == "deleted":
			continue
		case strings.TrimSpace(item.AssetID) != "":
			uploaded++
		}
	}

	result.Uploaded = uploaded
	result.Skipped = skipped
	if result.Failed == 0 {
		result.Failed = len(result.Failures)
	}
	if result.Total == 0 {
		result.Total = len(result.Results) + result.Pending
	}
}

func hasAppScreenshotUploadResultOutput(result asc.AppScreenshotUploadResult) bool {
	return strings.TrimSpace(result.VersionLocalizationID) != "" ||
		strings.TrimSpace(result.SetID) != "" ||
		strings.TrimSpace(result.DisplayType) != "" ||
		result.Pending > 0 ||
		result.Failed > 0 ||
		result.Total > 0 ||
		len(result.Results) > 0 ||
		len(result.Failures) > 0 ||
		strings.TrimSpace(result.FailureArtifactPath) != ""
}

func appendScreenshotUploadFailure(result *asc.AppScreenshotUploadResult, progress screenshotUploadProgress, uploadErr error) {
	if result == nil || uploadErr == nil {
		return
	}

	if len(progress.Refused) > 0 {
		result.Failures = append(result.Failures, progress.Refused...)
		return
	}
	if strings.TrimSpace(progress.FailedFile) != "" {
		result.Failures = append(result.Failures, asc.AssetUploadFailureItem{
			FileName: filepath.Base(progress.FailedFile),
			FilePath: progress.FailedFile,
			Error:    uploadErr.Error(),
		})
	}
	if len(progress.CleanupFailures) > 0 {
		result.Failures = append(result.Failures, asc.AssetUploadFailureItem{
			FileName: "screenshot cleanup",
			Error:    uploadErr.Error(),
		})
		return
	}
	if strings.TrimSpace(progress.FailedFile) != "" {
		return
	}

	result.Failures = append(result.Failures, asc.AssetUploadFailureItem{
		FileName: "screenshot ordering",
		Error:    uploadErr.Error(),
	})
}

var errScreenshotReceiptCannotDelete = screenshotStateConflict(errors.New("resume receipts do not authorize screenshot deletion"))

func screenshotCleanupHint(replace bool) string {
	if replace {
		return "inspect the intended app, localization, and device, then run a fresh explicitly targeted screenshots upload --replace --dry-run and a separately confirmed --replace --confirm for that exact target"
	}
	return "inspect the intended screenshot set with `" + screenshotSetInspect + "`, keep completed screenshots, and delete only reservations you have verified are stuck and no longer in use with `" + screenshotReservationDelete + "`. Preview the missing files with asc screenshots upload --skip-existing --dry-run, then upload them with --skip-existing"
}

const (
	screenshotReplacePreview = "asc screenshots upload --app APP_ID --version-localization LOCALIZATION_ID --device-type DEVICE_TYPE --path SCREENSHOT_PATH --replace --dry-run"
	screenshotAppendPreview  = "asc screenshots upload --version-localization LOCALIZATION_ID --device-type DEVICE_TYPE --path SCREENSHOT_PATH --skip-existing --dry-run"

	screenshotSetInspect        = "asc screenshots list --version-localization LOCALIZATION_ID --output json"
	screenshotReservationDelete = "asc screenshots delete --id SCREENSHOT_ID --confirm"
)

func screenshotCleanupJSONHint(replace bool) shared.JSONHint {
	if replace {
		return "Inspect the intended app, localization and device. Preview a fresh replacement with `" + screenshotReplacePreview + "`. Review the preview before separately confirming a replacement."
	}
	return "Inspect the intended set with `" + screenshotSetInspect + "` and keep completed screenshots. Delete only independently verified stuck reservations, with `" + screenshotReservationDelete + "`. Preview the missing files with `" + screenshotAppendPreview + "` before uploading them."
}

func screenshotDestructiveRecoveryError(replace bool) error {
	return shared.WithJSONRecoveryHint(
		fmt.Errorf("%w; %s", errScreenshotReceiptCannotDelete, screenshotCleanupHint(replace)),
		screenshotCleanupJSONHint(replace),
	)
}

func (artifact *screenshotUploadFailureArtifact) blockedResume(path, failureName string, err error) (asc.AppScreenshotUploadResult, error) {
	result := asc.AppScreenshotUploadResult{
		VersionLocalizationID: artifact.VersionLocalizationID,
		SetID:                 artifact.SetID,
		DisplayType:           artifact.DisplayType,
		Resumed:               true,
		FailureArtifactPath:   path,
		Pending:               len(artifact.PendingFiles),
		Results:               artifact.Results,
		Failures:              []asc.AssetUploadFailureItem{{FileName: failureName, Error: err.Error()}},
	}
	finalizeAppScreenshotUploadResult(&result)
	return result, err
}

func screenshotUploadRetryError(d *shared.Deps, result asc.AppScreenshotUploadResult, progress screenshotUploadProgress, replace bool, cause error) error {
	var summary string
	switch {
	case progress.PendingDeletions > 0 && progress.FailedFile == "":
		summary = fmt.Sprintf("screenshots upload: %d screenshot deletion(s) pending", progress.PendingDeletions)
	case len(progress.PendingFiles) > 0:
		summary = fmt.Sprintf("screenshots upload: %d of %d file(s) not uploaded", result.Pending, result.Total)
	case len(progress.CleanupFailures) > 0:
		summary = fmt.Sprintf("screenshots upload: %d remote asset(s) pending cleanup", len(progress.CleanupFailures))
	case len(progress.Refused) > 0:
		summary = "screenshots upload: an uploaded screenshot is not processed yet"
	default:
		summary = "screenshots upload: retry needed to sync screenshot ordering"
	}
	err := fmt.Errorf("%s: %w", summary, cause)
	fmt.Fprint(d.IO.ErrOut, errfmt.FormatStderr(err))
	// A FAILED asset, or a reservation that never received its bytes, cannot be
	// resumed from a receipt: --resume refuses both.
	hasUnresumableAsset := slices.ContainsFunc(progress.PendingAssets, func(asset screenshotPendingAsset) bool {
		state := strings.TrimSpace(asset.State)
		return strings.EqualFold(state, "FAILED") || strings.EqualFold(state, "AWAITING_UPLOAD")
	})
	receiptCannotDelete := errors.Is(cause, errScreenshotReceiptCannotDelete)
	var hint shared.JSONHint = "Check the intended target independently. Read failureArtifactPath from stdout and run asc screenshots upload --resume FILE --app APP_ID --version-localization VERSION_LOCALIZATION_ID --device-type DEVICE_TYPE."
	if errors.Is(cause, errSkippedScreenshotMissing) {
		hint = screenshotSetInspectionRecovery
		fmt.Fprintln(d.IO.ErrOut, "Hint:", hint)
	} else if diagnostic, ok := shared.DiagnosticFromError(cause); ok && diagnostic.Code == shared.DiagnosticResourceConflict && !receiptCannotDelete {
		hint = "A screenshot file or the screenshot set changed during the upload and no longer matches this receipt. " + screenshotCleanupJSONHint(replace)
		fmt.Fprintln(d.IO.ErrOut, "Hint: a screenshot file or the screenshot set changed during the upload and no longer matches this receipt;", screenshotCleanupHint(replace))
	} else if progress.PendingDeletions > 0 || len(progress.CleanupFailures) > 0 || hasUnresumableAsset || receiptCannotDelete {
		hint = screenshotCleanupJSONHint(replace)
		fmt.Fprintln(d.IO.ErrOut, "Hint:", screenshotCleanupHint(replace))
	} else if quotedPath, ok := shared.ShellQuote(result.FailureArtifactPath); ok {
		fmt.Fprintf(d.IO.ErrOut, "Hint: verify the target, then resume with `asc screenshots upload --resume %s --app APP_ID --version-localization VERSION_LOCALIZATION_ID --device-type DEVICE_TYPE`\n", quotedPath)
	} else {
		fmt.Fprintln(d.IO.ErrOut, "Hint: verify the target, then use --resume with the failure artifact path from the JSON result and independently selected --app, --version-localization, and --device-type.")
	}
	return shared.WithJSONRecoveryHint(shared.NewStderrReportedError(err), hint)
}

// skipFinishedScreenshots leaves out files whose picture is already COMPLETE in
// the set, so that repeating an upload adds no copies.
func skipFinishedScreenshots(ctx context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], existing []asc.Resource[asc.AppScreenshotAttributes]) ([]string, []asc.AssetUploadResultItem, error) {
	finished := make(map[string]string)
	for i, screenshot := range existing {
		if strings.TrimSpace(screenshot.Attributes.SourceFileChecksum) == "" && !screenshotNotDelivered(screenshot) {
			// The set can leave out a checksum that the screenshot itself has.
			requestCtx, cancel := cfg.RequestContext(ctx)
			remote, err := cfg.Client.GetAppScreenshot(requestCtx, screenshot.ID)
			cancel()
			if asc.IsNotFound(err) {
				continue
			}
			if err != nil {
				return nil, nil, err
			}
			screenshot = remote.Data
			existing[i] = screenshot
		}
		if checksum := strings.ToLower(strings.TrimSpace(screenshot.Attributes.SourceFileChecksum)); checksum != "" && !screenshotNotDelivered(screenshot) && finished[checksum] == "" {
			finished[checksum] = screenshot.ID
		}
	}
	var skipped []asc.AssetUploadResultItem
	var names []string
	left := make([]string, 0, len(cfg.Files))
	for _, file := range cfg.Files {
		id := ""
		if len(finished) > 0 {
			path, err := filepath.Abs(file)
			if err != nil {
				return nil, nil, err
			}
			checksum, err := computeFileChecksumInRoot(cfg.RootPath, path)
			if err != nil {
				return nil, nil, err
			}
			id = finished[strings.ToLower(checksum)]
		}
		if id == "" {
			left = append(left, file)
			continue
		}
		names = append(names, filepath.Base(file))
		skipped = append(skipped, asc.AssetUploadResultItem{FileName: filepath.Base(file), FilePath: file, AssetID: id, State: "skipped", Skipped: true})
	}
	if len(names) > 0 {
		fmt.Fprintf(cfg.Deps.IO.ErrOut, "Note: skipped %d file(s) whose picture is already in the target screenshot set: %s. To upload another copy, add --skip-existing=false.\n", len(names), shared.SanitizeTerminal(strings.Join(names, ", ")))
	}
	return left, skipped, nil
}

func warnScreenshotFileNamesAlreadyInSet(d *shared.Deps, files []string, existing []asc.Resource[asc.AppScreenshotAttributes]) {
	existingNames := make(map[string]struct{}, len(existing))
	for _, screenshot := range existing {
		existingNames[screenshot.Attributes.FileName] = struct{}{}
	}
	var duplicates []string
	for _, file := range files {
		if _, ok := existingNames[filepath.Base(file)]; ok {
			duplicates = append(duplicates, filepath.Base(file))
		}
	}
	if len(duplicates) == 0 {
		return
	}
	fmt.Fprintf(d.IO.ErrOut, "Warning: screenshots upload: %d file(s) already in the target screenshot set (%s); uploading them again creates duplicates. Use --skip-existing to upload only missing files, --replace --confirm to replace the set, or --resume with the failure artifact to finish a failed upload. If the set already holds copies of the same file, --skip-existing keeps them and names them, and --replace stops and lists them.\n", len(duplicates), shared.SanitizeTerminal(strings.Join(duplicates, ", ")))
}

// recordScreenshotSets keeps the screenshot sets of the localization that an
// upload lists to find its target.
func recordScreenshotSets(access ScreenshotSetAccess, sets *[]asc.Resource[asc.AppScreenshotSetAttributes]) ScreenshotSetAccess {
	list := access.List
	if list == nil {
		return access
	}
	access.List = func(ctx context.Context, client *asc.Client, localizationID string, requestContext asc.RequestContextFunc) (*asc.AppScreenshotSetsResponse, error) {
		resp, err := list(ctx, client, localizationID, requestContext)
		if err == nil && resp != nil {
			*sets = resp.Data
		}
		return resp, err
	}
	return access
}

// countOtherScreenshots counts the screenshots that match no selected file by
// name or content. Pass no files to match by content only.
func countOtherScreenshots(existing []asc.Resource[asc.AppScreenshotAttributes], files []string, skipped []asc.AssetUploadResultItem) int {
	names := make(map[string]bool, len(files))
	for _, file := range files {
		names[filepath.Base(file)] = true
	}
	matchedIDs := make(map[string]bool, len(skipped))
	for _, item := range skipped {
		matchedIDs[item.AssetID] = true
	}
	checksums := make(map[string]bool, len(skipped))
	for _, screenshot := range existing {
		if matchedIDs[screenshot.ID] {
			checksums[strings.ToLower(strings.TrimSpace(screenshot.Attributes.SourceFileChecksum))] = true
		}
	}
	count := 0
	for _, screenshot := range existing {
		if !names[screenshot.Attributes.FileName] && !checksums[strings.ToLower(strings.TrimSpace(screenshot.Attributes.SourceFileChecksum))] {
			count++
		}
	}
	return count
}

var screenshotDeviceFamilies = []string{"APP_IPHONE_", "APP_IPAD_", "APP_WATCH_", "IMESSAGE_APP_IPHONE_", "IMESSAGE_APP_IPAD_"}

func sameScreenshotDeviceFamily(left, right string) bool {
	return slices.ContainsFunc(screenshotDeviceFamilies, func(family string) bool {
		return strings.HasPrefix(left, family) && strings.HasPrefix(right, family)
	})
}

// warnOtherScreenshots names the screenshots of the device family that the
// localization keeps next to the uploaded ones: others in the target set, and
// those in the sets of other sizes. A new version starts with the screenshots
// of the previous one, so they are easy to miss.
func warnOtherScreenshots(ctx context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], target asc.Resource[asc.AppScreenshotSetAttributes], sets []asc.Resource[asc.AppScreenshotSetAttributes], others int) {
	var kept, advice []string
	if others > 0 {
		kept = append(kept, fmt.Sprintf("%d in %s", others, screenshotSetName(target.ID, cfg.DisplayType)))
		if cfg.SkipExisting {
			advice = append(advice, "to show only the files in --path there, first delete the extra copies if this command named any, then rerun with --replace --dry-run in place of --skip-existing, then with --replace --confirm")
		} else {
			advice = append(advice, "to show only the new ones there, rerun with --replace --dry-run, then with --replace --confirm")
		}
	}
	otherSizes := false
	for _, set := range sets {
		displayType := set.Attributes.ScreenshotDisplayType
		if set.ID == "" || set.ID == target.ID || strings.EqualFold(displayType, cfg.DisplayType) || !sameScreenshotDeviceFamily(displayType, cfg.DisplayType) {
			continue
		}
		// The warning is extra: a failed read must not stop the upload.
		screenshots, err := cfg.Client.GetAllAppScreenshots(ctx, set.ID, asc.WithAppScreenshotsRequestContext(cfg.RequestContext))
		if err != nil || len(screenshots.Data) == 0 {
			continue
		}
		kept = append(kept, fmt.Sprintf("%d in %s", len(screenshots.Data), screenshotSetName(set.ID, displayType)))
		otherSizes = true
	}
	if len(kept) == 0 {
		return
	}
	if otherSizes {
		advice = append(advice, "check another size with asc screenshots list --set-id SET_ID and delete what should not show with asc screenshots delete --id SCREENSHOT_ID --confirm")
	}
	language := cfg.Locale
	if language == "" {
		language = fmt.Sprintf("localization %q", cfg.LocalizationID)
	}
	fmt.Fprintf(cfg.Deps.IO.ErrOut, "Warning: %s keeps screenshots that this upload does not change: %s; %s.\n", language, strings.Join(kept, ", "), strings.Join(advice, "; "))
}

func prepareAppScreenshotUpload(ctx context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult]) (screenshotUploadPreparedState, error) {
	if cfg.Client == nil {
		return screenshotUploadPreparedState{}, fmt.Errorf("client is %w", inputerror.ErrRequired)
	}
	if cfg.RequestContext == nil {
		cfg.RequestContext = cfg.Deps.Timeout
	}
	if cfg.UploadContext == nil {
		cfg.UploadContext = assetUploadContext(cfg.Deps)
	}
	if strings.TrimSpace(cfg.InspectCommand) == "" {
		cfg.InspectCommand = screenshotInspectionCommand(cfg.LocalizationID)
	}
	if strings.TrimSpace(cfg.ReplaceCommand) == "" {
		cfg.ReplaceCommand = "--replace --confirm"
	}

	var (
		set     asc.Resource[asc.AppScreenshotSetAttributes]
		sets    []asc.Resource[asc.AppScreenshotSetAttributes]
		created bool
		err     error
	)
	cfg.Access = recordScreenshotSets(cfg.Access, &sets)
	if cfg.DryRun {
		set, err = findScreenshotSetWithAccess(ctx, cfg.Client, cfg.LocalizationID, cfg.DisplayType, cfg.Access, cfg.RequestContext)
	} else {
		set, created, err = ensureScreenshotSetWithCreated(ctx, cfg.Client, cfg.LocalizationID, cfg.DisplayType, cfg.Access, cfg.RequestContext, cfg.WriteTurn)
	}
	if err != nil {
		return screenshotUploadPreparedState{}, err
	}

	existingScreenshots := make([]asc.Resource[asc.AppScreenshotAttributes], 0)
	if !created && (cfg.SkipExisting || len(cfg.Files) > 0) && set.ID != "" {
		existingResp, err := cfg.Client.GetAllAppScreenshots(ctx, set.ID, asc.WithAppScreenshotsRequestContext(cfg.RequestContext))
		if err != nil {
			return screenshotUploadPreparedState{}, err
		}
		existingScreenshots = existingResp.Data
	}
	skippedResults := make([]asc.AssetUploadResultItem, 0)
	files := cfg.Files
	if !cfg.SkipExisting {
		if cfg.SkipFinished {
			files, skippedResults, err = skipFinishedScreenshots(ctx, cfg, existingScreenshots)
			if err != nil {
				return screenshotUploadPreparedState{}, err
			}
		}
		warnScreenshotFileNamesAlreadyInSet(cfg.Deps, files, existingScreenshots)
	}
	if cfg.SkipExisting && len(existingScreenshots) > 0 {
		// Settling polls until Apple finishes processing, so it waits on the
		// media budget rather than one request's.
		settleCtx, settleCancel := cfg.UploadContext(ctx)
		existingScreenshots, err = settleExistingScreenshotChecksums(settleCtx, cfg.Deps.IO.ErrOut, cfg.Client, existingScreenshots)
		settleCancel()
		if err != nil {
			return screenshotUploadPreparedState{}, err
		}
	}

	if cfg.SkipExisting {
		var filterErr error
		files, skippedResults, filterErr = filterExistingScreenshotFiles(cfg.Deps.IO.ErrOut, cfg.Files, existingScreenshots, cfg.InspectCommand)
		if filterErr != nil {
			return screenshotUploadPreparedState{}, filterErr
		}
	}
	files, err = limitScreenshotUploadFilesForExistingSet(files, cfg.MaxScreenshots, existingScreenshots, false, set.ID, cfg.DisplayType, cfg.InspectCommand, cfg.ReplaceCommand, cfg.JSONRecovery)
	if err != nil {
		return screenshotUploadPreparedState{}, err
	}
	if len(files) > 0 {
		sameNameFiles := cfg.Files
		if cfg.SkipExisting {
			sameNameFiles = nil // a changed file is uploaded next to the old one
		}
		warnOtherScreenshots(ctx, cfg, set, sets, countOtherScreenshots(existingScreenshots, sameNameFiles, skippedResults))
	}
	if err := cfg.WriteTurn.begin(ctx); err != nil {
		return screenshotUploadPreparedState{}, err
	}

	orderedIDs := make([]string, 0)
	previewOrder := cfg.DryRun && cfg.SkipExisting && len(skippedResults) > 0 && len(existingScreenshots)+len(files) > 1
	checkSkipped := !cfg.SkipExisting && !cfg.DryRun && len(skippedResults) > 0
	if previewOrder || checkSkipped || (!created && !cfg.DryRun && set.ID != "" && len(files) > 0) {
		orderCtx, orderCancel := cfg.UploadContext(ctx)
		orderedIDs, err = GetOrderedAppScreenshotIDs(orderCtx, cfg.Client, set.ID)
		orderCancel()
		if err != nil {
			return screenshotUploadPreparedState{}, err
		}
	}

	if checkSkipped {
		for _, item := range skippedResults {
			if !slices.Contains(orderedIDs, item.AssetID) {
				return screenshotUploadPreparedState{}, shared.WithJSONRecoveryHint(screenshotStateConflict(fmt.Errorf("screenshot %q (%s) left the set during the upload; nothing was uploaded, run the command again", item.FileName, item.AssetID)), screenshotSetInspectionRecovery)
			}
		}
	}
	if previewOrder {
		if err := markScreenshotReorders(cfg.Files, files, skippedResults, orderedIDs); err != nil {
			return screenshotUploadPreparedState{}, err
		}
	}

	return screenshotUploadPreparedState{
		Set:            set,
		Files:          files,
		SkippedResults: skippedResults,
		OrderedIDs:     orderedIDs,
		ExistingCount:  len(existingScreenshots),
	}, nil
}

// markScreenshotReorders marks the skipped screenshots that an upload would move
// from their place in orderedIDs.
func markScreenshotReorders(selected, uploads []string, skippedResults []asc.AssetUploadResultItem, orderedIDs []string) error {
	position := 0
	for _, path := range selected {
		if slices.Contains(uploads, path) {
			position++
			continue
		}
		i := slices.IndexFunc(skippedResults, func(item asc.AssetUploadResultItem) bool { return item.FilePath == path })
		if i < 0 {
			continue
		}
		current := slices.Index(orderedIDs, skippedResults[i].AssetID)
		if current < 0 {
			return shared.WithJSONRecoveryHint(screenshotStateConflict(errSkippedScreenshotMissing), screenshotSetInspectionRecovery)
		}
		if current != position {
			skippedResults[i].State = "would-reorder"
		}
		position++
	}
	return nil
}

// sortScreenshotResults puts results in the order of their files.
func sortScreenshotResults(results []asc.AssetUploadResultItem, files []string) {
	slices.SortStableFunc(results, func(left, right asc.AssetUploadResultItem) int {
		return cmp.Compare(slices.Index(files, left.FilePath), slices.Index(files, right.FilePath))
	})
}

func executeAppScreenshotUpload(ctx context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], artifactPath string) (asc.AppScreenshotUploadResult, error) {
	if cfg.Replace {
		return executeScreenshotReplacement(ctx, cfg, artifactPath, nil)
	}
	if cfg.RequestContext == nil {
		cfg.RequestContext = cfg.Deps.Timeout
	}
	if cfg.UploadContext == nil {
		cfg.UploadContext = assetUploadContext(cfg.Deps)
	}
	if len(cfg.Files) > 0 {
		sourceRootPath, err := resolveScreenshotUploadRoot(cfg.Deps, cfg.RootPath, cfg.Files)
		if err != nil {
			return asc.AppScreenshotUploadResult{}, fmt.Errorf("resolve screenshot source root: %w", err)
		}
		cfg.RootPath = sourceRootPath
	}
	prepared, err := prepareAppScreenshotUpload(ctx, cfg)
	if err != nil {
		return asc.AppScreenshotUploadResult{}, err
	}

	if cfg.DryRun {
		results := make([]asc.AssetUploadResultItem, 0, len(prepared.SkippedResults)+len(prepared.Files))
		for _, filePath := range prepared.Files {
			results = append(results, asc.AssetUploadResultItem{
				FileName: filepath.Base(filePath),
				FilePath: filePath,
				State:    "would-upload",
			})
		}
		results = append(results, prepared.SkippedResults...)
		if !cfg.SkipExisting {
			sortScreenshotResults(results, cfg.Files)
		}
		result := buildAppScreenshotUploadResult(cfg.LocalizationID, prepared.Set, true, results)
		result.ExistingCount = &prepared.ExistingCount
		return result, nil
	}

	uploadCtx, cancel := cfg.UploadContext(withAssetUploadWork(ctx, prepared.Files))
	defer cancel()

	syncSkipped := cfg.SkipExisting && len(prepared.SkippedResults) > 0
	progress, uploadErr := uploadScreenshotsWithOrderState(uploadCtx, cfg.Deps.IO.ErrOut, cfg.RequestContext, cfg.Client, prepared.Set.ID, prepared.OrderedIDs, prepared.Files, cfg.RootPath, false, !syncSkipped)
	if uploadErr == nil && syncSkipped {
		desiredIDs, err := syncSkippedScreenshotOrder(uploadCtx, cfg.Client, prepared.Set.ID, cfg.Files, prepared.SkippedResults, progress.Results)
		if err != nil {
			if len(desiredIDs) > 0 {
				progress.OrderedIDs = desiredIDs
			}
			uploadErr = err
		} else {
			progress.OrderedIDs = desiredIDs
		}
	}

	results := append(append([]asc.AssetUploadResultItem{}, prepared.SkippedResults...), progress.Results...)
	if !cfg.SkipExisting {
		sortScreenshotResults(results, cfg.Files)
	}
	result := buildAppScreenshotUploadResult(cfg.LocalizationID, prepared.Set, false, results)
	result.ExistingCount = &prepared.ExistingCount

	if uploadErr == nil {
		setCount := len(progress.OrderedIDs)
		if len(prepared.Files) == 0 && !syncSkipped {
			setCount = prepared.ExistingCount
		}
		result.SetCount = &setCount
		return result, nil
	}

	result.Pending = len(progress.PendingFiles)
	appendScreenshotUploadFailure(&result, progress, uploadErr)
	result.Total = len(result.Results) + result.Pending
	finalizeAppScreenshotUploadResult(&result)

	orderedIDs := append([]string(nil), progress.OrderedIDs...)
	if cfg.SkipExisting && len(prepared.SkippedResults) > 0 && (len(prepared.Files) > 0 || strings.TrimSpace(progress.FailedFile) != "") {
		desiredIDs := orderAssetIDsForLocalFiles(prepared.OrderedIDs, cfg.Files, prepared.SkippedResults, progress.Results)
		if len(desiredIDs) > 0 {
			orderedIDs = desiredIDs
		}
	}

	artifact := screenshotUploadFailureArtifact{
		VersionLocalizationID: cfg.LocalizationID,
		Path:                  artifactPath,
		RootPath:              cfg.RootPath,
		DeviceType:            strings.TrimPrefix(cfg.DisplayType, "APP_"),
		DisplayType:           cfg.DisplayType,
		SkipExisting:          cfg.SkipExisting,
		SetID:                 prepared.Set.ID,
		Files:                 append([]string(nil), cfg.Files...),
		OrderedIDs:            orderedIDs,
		PendingFiles:          append([]string(nil), progress.PendingFiles...),
		PendingAssets:         append([]screenshotPendingAsset(nil), progress.PendingAssets...),
		CleanupFailures:       append([]screenshotPendingAsset(nil), progress.CleanupFailures...),
		Results:               append([]asc.AssetUploadResultItem(nil), result.Results...),
		Failures:              append([]asc.AssetUploadFailureItem(nil), result.Failures...),
		Error:                 uploadErr.Error(),
		GeneratedAt:           cfg.Deps.Now().UTC().Format(time.RFC3339),
	}
	if len(artifact.PendingFiles) == 0 && strings.TrimSpace(progress.FailedFile) != "" {
		artifact.PendingFiles = []string{progress.FailedFile}
	}

	writtenPath, artifactErr := persistScreenshotUploadFailureArtifact(cfg.Deps, artifactPath, artifact)
	if artifactErr != nil {
		return result, screenshotUploadArtifactWriteError(uploadErr, artifactErr)
	}
	result.FailureArtifactPath = writtenPath
	return result, screenshotUploadRetryError(cfg.Deps, result, progress, false, uploadErr)
}

// screenshotUploadArtifactWriteError reports that the upload failed and that no
// resume artifact could be written for it. The upload error is kept because it
// is the actionable cause, and the pending-retry framing is dropped because
// there is no artifact left to resume from.
func screenshotUploadArtifactWriteError(uploadErr, artifactErr error) error {
	return errors.Join(uploadErr, fmt.Errorf("write screenshot upload failure artifact: %w", artifactErr))
}

func screenshotResumeInputError(err error) error {
	err = shared.ClassifyLocalFileError(err, "--resume", shared.DiagnosticFileInvalidFormat)
	if !shared.IsValidationError(err) {
		return err
	}
	return shared.WithJSONRecoveryHint(err, "Find failureArtifactPath in the failed upload result. Pass that unmodified JSON file to --resume.")
}

// screenshotResumePendingFileError classifies a pendingFiles entry of the
// --resume artifact that is missing, unreadable as an image, or a duplicate.
func screenshotResumePendingFileError(err error) error {
	classified, ok := classifyMediaInput(markMediaInput(err, ""), "--resume")
	if !ok {
		return shared.NewValidationError(err)
	}
	return shared.WithJSONRecoveryHint(classified, "Each pendingFiles entry in the --resume file must exist at its recorded path and be a distinct PNG or JPEG for --device-type. Restore or fix those files, or start a new upload with asc screenshots upload --path.")
}

// resumeAppScreenshotUpload validates the failure artifact and its pending
// files, then takes the upload lock with acquireUploadLock (nil skips it)
// before resuming.
func resumeAppScreenshotUpload(ctx context.Context, d *shared.Deps, client *asc.Client, artifactPath string, target screenshotResumeTarget, acquireUploadLock func(context.Context) (func(), error)) (asc.AppScreenshotUploadResult, error) {
	ctx = context.WithValue(ctx, screenshotResumeKey{}, true)
	artifact, err := loadScreenshotUploadFailureArtifact(d, artifactPath)
	if err != nil {
		return asc.AppScreenshotUploadResult{}, screenshotResumeInputError(fmt.Errorf("load resume artifact: %w", err))
	}
	if strings.TrimSpace(artifact.SetID) == "" {
		return asc.AppScreenshotUploadResult{}, screenshotResumeInputError(fmt.Errorf("resume artifact %q is missing setId", artifactPath))
	}
	canRetrySkippedOrdering := (artifact.SkipExisting && len(artifact.Results) > 0 || artifact.Replacement != nil) && len(artifact.Files) > 0
	if len(artifact.PendingFiles) == 0 && len(artifact.OrderedIDs) == 0 && len(artifact.CleanupFailures) == 0 && !canRetrySkippedOrdering {
		err := fmt.Errorf("resume artifact %q has no pending files or ordering work", artifactPath)
		err = shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--resume")
		return asc.AppScreenshotUploadResult{}, shared.WithJSONRecoveryHint(err, "This file has no work to resume. Check the current set with asc screenshots list and verify the failureArtifactPath before retrying.")
	}
	syncAfterUpload := !artifact.SkipExisting || len(artifact.Files) == 0
	sourceRootPath := strings.TrimSpace(artifact.RootPath)
	if screenshotArtifactNeedsSourceFiles(artifact) {
		sourceRootPath, err = resolveScreenshotUploadRoot(d, artifact.RootPath, screenshotArtifactSourcePaths(artifact))
		if err != nil {
			return asc.AppScreenshotUploadResult{}, fmt.Errorf("resolve resume source root: %w", err)
		}
	}
	opened, err := openResumedScreenshotFiles(sourceRootPath, target.DisplayType, artifact.PendingFiles)
	if err != nil {
		return asc.AppScreenshotUploadResult{}, screenshotResumePendingFileError(err)
	}
	defer closeOpenedScreenshotFiles(opened)
	if acquireUploadLock != nil {
		release, err := acquireUploadLock(ctx)
		if err != nil {
			return asc.AppScreenshotUploadResult{}, err
		}
		defer release()
	}
	if artifact.Replacement != nil && len(artifact.Replacement.Remove) > 0 {
		return asc.AppScreenshotUploadResult{}, screenshotDestructiveRecoveryError(true)
	}
	if !artifact.Replace && artifact.Replacement == nil && len(artifact.CleanupFailures) > 0 {
		return artifact.blockedResume(artifactPath, "screenshot cleanup", screenshotDestructiveRecoveryError(false))
	}
	ctx, err = prepareScreenshotResumeScope(asc.WithNoRedirectReads(ctx), d, client, artifact, target)
	if err != nil {
		return asc.AppScreenshotUploadResult{}, err
	}
	if artifact.Replace && artifact.Replacement == nil {
		if err := prepareLegacyScreenshotReplacement(ctx, d, client, &artifact, sourceRootPath); err != nil {
			return asc.AppScreenshotUploadResult{}, err
		}
	}
	if artifact.Replacement != nil {
		return executeScreenshotReplacement(ctx, screenshotUploadConfig[asc.AppScreenshotUploadResult]{
			Deps: d, Client: client, AppID: target.AppID, LocalizationID: target.LocalizationID,
			DisplayType: target.DisplayType, Files: artifact.Files, RootPath: sourceRootPath,
			Replace: true, Access: appStoreVersionScreenshotSetAccess,
		}, artifactPath, &artifact)
	}

	uploadCtx, cancel := ContextWithAssetUploadTimeoutWith(withAssetUploadWork(ctx, artifact.PendingFiles), d)
	defer cancel()

	progress, uploadErr := resumeScreenshotsWithOrderStateWithOpenedFiles(uploadCtx, d.IO.ErrOut, d.Timeout, client, artifact.SetID, artifact.OrderedIDs, artifact.PendingFiles, artifact.PendingAssets, sourceRootPath, true, syncAfterUpload, opened)

	result := asc.AppScreenshotUploadResult{
		VersionLocalizationID: artifact.VersionLocalizationID,
		SetID:                 artifact.SetID,
		DisplayType:           artifact.DisplayType,
		Resumed:               true,
		Results:               append(append([]asc.AssetUploadResultItem(nil), artifact.Results...), progress.Results...),
	}

	if uploadErr == nil && artifact.SkipExisting && len(artifact.Files) > 0 {
		skippedResults, uploadedResults := splitSkippedScreenshotResults(result.Results)
		currentOrder, err := GetOrderedAppScreenshotIDs(uploadCtx, client, artifact.SetID)
		if err != nil {
			uploadErr = err
		} else if desiredIDs := orderAssetIDsForLocalFiles(currentOrder, artifact.Files, skippedResults, uploadedResults); len(desiredIDs) > 0 && !sameAssetIDOrder(currentOrder, desiredIDs) {
			if err := SetOrderedAppScreenshots(uploadCtx, client, artifact.SetID, desiredIDs); err != nil {
				progress.OrderedIDs = desiredIDs
				uploadErr = err
			} else {
				progress.OrderedIDs = desiredIDs
			}
		}
	}

	if uploadErr == nil && artifact.Replace {
		_, order, readErr := replacementInventory(uploadCtx, screenshotUploadConfig[asc.AppScreenshotUploadResult]{
			Deps: d, Client: client, LocalizationID: artifact.VersionLocalizationID,
			DisplayType: artifact.DisplayType, Access: appStoreVersionScreenshotSetAccess, RequestContext: d.Timeout,
		}, artifact.SetID)
		uploadErr = readErr
		if uploadErr == nil && !sameAssetIDOrder(order, progress.OrderedIDs) {
			uploadErr = fmt.Errorf("legacy replacement screenshot order was not confirmed")
		}
	}
	if uploadErr == nil {
		uploadErr = settleRecordedScreenshots(uploadCtx, d.IO.ErrOut, client, len(artifact.Results), &result, &progress)
	}
	if !artifact.SkipExisting {
		sortScreenshotResults(result.Results, artifact.Files)
	}
	if uploadErr == nil {
		finalizeAppScreenshotUploadResult(&result)
		return result, nil
	}

	result.Pending = len(progress.PendingFiles)
	appendScreenshotUploadFailure(&result, progress, uploadErr)
	result.Total = len(result.Results) + result.Pending
	finalizeAppScreenshotUploadResult(&result)

	nextArtifact := screenshotUploadFailureArtifact{
		VersionLocalizationID: artifact.VersionLocalizationID,
		Path:                  artifactPath,
		RootPath:              sourceRootPath,
		DeviceType:            artifact.DeviceType,
		DisplayType:           artifact.DisplayType,
		SkipExisting:          artifact.SkipExisting,
		Replace:               artifact.Replace,
		SetID:                 artifact.SetID,
		Files:                 append([]string(nil), artifact.Files...),
		OrderedIDs:            append([]string(nil), progress.OrderedIDs...),
		PendingFiles:          append([]string(nil), progress.PendingFiles...),
		PendingAssets:         append([]screenshotPendingAsset(nil), progress.PendingAssets...),
		CleanupFailures:       append([]screenshotPendingAsset(nil), progress.CleanupFailures...),
		Results:               append([]asc.AssetUploadResultItem(nil), result.Results...),
		Failures:              append([]asc.AssetUploadFailureItem(nil), result.Failures...),
		Error:                 uploadErr.Error(),
		GeneratedAt:           d.Now().UTC().Format(time.RFC3339),
	}
	if len(nextArtifact.PendingFiles) == 0 && strings.TrimSpace(progress.FailedFile) != "" {
		nextArtifact.PendingFiles = []string{progress.FailedFile}
	}

	writtenPath, artifactErr := persistScreenshotUploadFailureArtifact(d, artifactPath, nextArtifact)
	if artifactErr != nil {
		return result, screenshotUploadArtifactWriteError(uploadErr, artifactErr)
	}
	result.FailureArtifactPath = writtenPath
	return result, screenshotUploadRetryError(d, result, progress, artifact.Replace, uploadErr)
}

// settleRecordedScreenshots checks the screenshots among the first recorded
// results that an earlier run uploaded but did not see processed. FAILED ones
// move from the results to the pending assets. Others that are not delivered
// stay in the results, so the next resume checks them again.
func settleRecordedScreenshots(ctx context.Context, stderr io.Writer, client *asc.Client, recorded int, result *asc.AppScreenshotUploadResult, progress *screenshotUploadProgress) error {
	var errs []error
	kept := make([]asc.AssetUploadResultItem, 0, len(result.Results))
	for i, item := range result.Results {
		if i >= recorded || item.Skipped || !strings.EqualFold(strings.TrimSpace(item.State), "UPLOAD_COMPLETE") {
			kept = append(kept, item)
			continue
		}
		state, err := waitForScreenshotDelivery(ctx, stderr, client, item.AssetID, "")
		if err == nil {
			item.State = state
			kept = append(kept, item)
			continue
		}
		errs = append(errs, err)
		progress.Refused = append(progress.Refused, asc.AssetUploadFailureItem{FileName: item.FileName, FilePath: item.FilePath, Error: err.Error()})
		if !strings.EqualFold(state, "FAILED") {
			kept = append(kept, item)
			if ctx.Err() != nil {
				kept = append(kept, result.Results[i+1:]...)
				break
			}
			continue
		}
		progress.PendingFiles = append(progress.PendingFiles, item.FilePath)
		progress.PendingAssets = append(progress.PendingAssets, screenshotPendingAsset{AssetID: item.AssetID, FileName: item.FileName, FilePath: item.FilePath, State: "FAILED"})
	}
	result.Results = kept
	return errors.Join(errs...)
}

func splitSkippedScreenshotResults(results []asc.AssetUploadResultItem) ([]asc.AssetUploadResultItem, []asc.AssetUploadResultItem) {
	skipped := make([]asc.AssetUploadResultItem, 0)
	uploaded := make([]asc.AssetUploadResultItem, 0, len(results))
	for _, item := range results {
		state := strings.ToLower(strings.TrimSpace(item.State))
		if item.Skipped || state == "skipped" {
			skipped = append(skipped, item)
			continue
		}
		uploaded = append(uploaded, item)
	}
	return skipped, uploaded
}

func defaultScreenshotUploadFailureArtifactPath(d *shared.Deps) string {
	return filepath.Join(
		".asc",
		"reports",
		"screenshots-upload",
		fmt.Sprintf("failures-%d.json", d.Now().UTC().UnixNano()),
	)
}

func normalizeScreenshotUploadArtifactFilePath(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", nil
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed), nil
	}
	return filepath.Abs(trimmed)
}

func normalizeScreenshotUploadFailureArtifactPaths(d *shared.Deps, artifact screenshotUploadFailureArtifact) (screenshotUploadFailureArtifact, error) {
	for i := range artifact.Files {
		normalized, err := normalizeScreenshotUploadArtifactFilePath(artifact.Files[i])
		if err != nil {
			return screenshotUploadFailureArtifact{}, err
		}
		artifact.Files[i] = normalized
	}

	for i := range artifact.PendingFiles {
		normalized, err := normalizeScreenshotUploadArtifactFilePath(artifact.PendingFiles[i])
		if err != nil {
			return screenshotUploadFailureArtifact{}, err
		}
		artifact.PendingFiles[i] = normalized
	}

	for i := range artifact.PendingAssets {
		normalized, err := normalizeScreenshotUploadArtifactFilePath(artifact.PendingAssets[i].FilePath)
		if err != nil {
			return screenshotUploadFailureArtifact{}, err
		}
		artifact.PendingAssets[i].FilePath = normalized
	}

	for i := range artifact.CleanupFailures {
		normalized, err := normalizeScreenshotUploadArtifactFilePath(artifact.CleanupFailures[i].FilePath)
		if err != nil {
			return screenshotUploadFailureArtifact{}, err
		}
		artifact.CleanupFailures[i].FilePath = normalized
	}

	for i := range artifact.Results {
		normalized, err := normalizeScreenshotUploadArtifactFilePath(artifact.Results[i].FilePath)
		if err != nil {
			return screenshotUploadFailureArtifact{}, err
		}
		artifact.Results[i].FilePath = normalized
	}

	for i := range artifact.Failures {
		normalized, err := normalizeScreenshotUploadArtifactFilePath(artifact.Failures[i].FilePath)
		if err != nil {
			return screenshotUploadFailureArtifact{}, err
		}
		artifact.Failures[i].FilePath = normalized
	}

	if screenshotArtifactNeedsSourceFiles(artifact) {
		rootPath, err := resolveScreenshotUploadRoot(d, artifact.RootPath, screenshotArtifactSourcePaths(artifact))
		if err != nil {
			return screenshotUploadFailureArtifact{}, err
		}
		artifact.RootPath = rootPath
	} else if strings.TrimSpace(artifact.RootPath) != "" {
		rootPath, err := filepath.Abs(artifact.RootPath)
		if err != nil {
			return screenshotUploadFailureArtifact{}, err
		}
		artifact.RootPath = filepath.Clean(rootPath)
	}

	return artifact, nil
}

func openResumedScreenshotFiles(root, displayType string, paths []string) (openedScreenshotFiles, error) {
	if len(paths) > appScreenshotSetMaxScreenshots {
		return nil, fmt.Errorf("resume exceeds the limit of %d screenshots per set", appScreenshotSetMaxScreenshots)
	}
	opened, err := openAndValidateScreenshotFiles(root, displayType, paths)
	if err != nil {
		return nil, err
	}
	seen := make(map[screenshotPixelDigest]string, len(paths))
	for _, path := range paths {
		file := openedScreenshotFileForPath(opened, path)
		img, _, err := image.Decode(file)
		if err != nil {
			closeOpenedScreenshotFiles(opened)
			return nil, markMediaInput(fmt.Errorf("decode image pixels for %q: %w", path, err), shared.DiagnosticFileInvalidFormat)
		}
		if len(paths) > 1 {
			digest := screenshotPixelDigestFromImage(img)
			if original, ok := seen[digest]; ok {
				closeOpenedScreenshotFiles(opened)
				return nil, markMediaInput(fmt.Errorf("screenshot %q has decoded pixels identical to %q", filepath.Base(path), filepath.Base(original)), shared.DiagnosticInvalidInput)
			}
			seen[digest] = path
		}
	}
	return opened, nil
}

func screenshotArtifactNeedsSourceFiles(artifact screenshotUploadFailureArtifact) bool {
	return len(artifact.PendingFiles) > 0 || len(artifact.PendingAssets) > 0 || artifact.Replacement != nil
}

func screenshotArtifactSourcePaths(artifact screenshotUploadFailureArtifact) []string {
	paths := make([]string, 0, len(artifact.Files)+len(artifact.PendingFiles)+len(artifact.PendingAssets))
	paths = append(paths, artifact.Files...)
	paths = append(paths, artifact.PendingFiles...)
	for _, pending := range artifact.PendingAssets {
		paths = append(paths, pending.FilePath)
	}
	return paths
}

func resolveScreenshotUploadRoot(d *shared.Deps, rootPath string, filePaths []string) (string, error) {
	if err := validateScreenshotSourceAncestry(d, filePaths); err != nil {
		return "", err
	}

	rootPath = strings.TrimSpace(rootPath)
	if rootPath != "" {
		absolute, err := filepath.Abs(rootPath)
		if err != nil {
			return "", err
		}
		absolute = filepath.Clean(absolute)
		for _, filePath := range filePaths {
			fileAbsolute, err := filepath.Abs(strings.TrimSpace(filePath))
			if err != nil {
				return "", err
			}
			if filepath.Clean(fileAbsolute) == absolute {
				absolute = filepath.Dir(absolute)
				break
			}
		}
		root, err := rootfs.New(absolute)
		if err != nil {
			return "", err
		}
		defer root.Close()
		if err := root.CheckContained("."); err != nil {
			return "", err
		}
		for _, filePath := range filePaths {
			if strings.TrimSpace(filePath) == "" {
				continue
			}
			fileAbsolute, err := filepath.Abs(filePath)
			if err != nil {
				return "", err
			}
			if err := root.CheckContained(fileAbsolute); err != nil {
				return "", err
			}
		}
		return root.Path(), nil
	}

	cleaned := make([]string, 0, len(filePaths))
	for _, filePath := range filePaths {
		filePath = strings.TrimSpace(filePath)
		if filePath == "" {
			continue
		}
		absolute, err := filepath.Abs(filePath)
		if err != nil {
			return "", err
		}
		cleaned = append(cleaned, filepath.Clean(absolute))
	}
	if len(cleaned) == 0 {
		return "", nil
	}

	root := filepath.Dir(cleaned[0])
	for _, filePath := range cleaned[1:] {
		for {
			relative, err := filepath.Rel(root, filePath)
			if err != nil {
				return "", err
			}
			if relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				break
			}
			parent := filepath.Dir(root)
			if parent == root {
				return "", fmt.Errorf("screenshot files do not share a common source root")
			}
			root = parent
		}
	}
	trustedRoot, err := rootfs.New(root)
	if err != nil {
		return "", err
	}
	defer trustedRoot.Close()
	if err := trustedRoot.CheckContained("."); err != nil {
		return "", err
	}
	for _, filePath := range cleaned {
		if err := trustedRoot.CheckContained(filePath); err != nil {
			return "", err
		}
	}
	return trustedRoot.Path(), nil
}

func validateScreenshotSourceAncestry(d *shared.Deps, filePaths []string) error {
	for _, filePath := range filePaths {
		filePath = strings.TrimSpace(filePath)
		if filePath == "" {
			continue
		}
		absolute, err := filepath.Abs(filePath)
		if err != nil {
			return err
		}
		validationRoot, ok := screenshotSourceValidationRoot(d, absolute)
		if !ok {
			// The source lives outside the working, home and system temporary
			// directories, so every remaining ancestor is one the operator
			// named. Platform aliases live there too (macOS reaches /tmp, /var
			// and /etc through symlinks into /private), and auditing that chain
			// only produces errors about paths the caller never wrote. Anchor
			// on the file's physical parent instead: the file itself is still
			// refused when it is a symlink, and resolveScreenshotUploadRoot
			// still refuses a symlinked source root and any symlink below it.
			validationRoot = physicalParentDir(absolute)
			absolute = filepath.Join(validationRoot, filepath.Base(absolute))
		}
		root, err := rootfs.New(validationRoot)
		if err != nil {
			return err
		}
		checkErr := root.CheckContained(absolute)
		closeErr := root.Close()
		if checkErr != nil {
			return checkErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// screenshotSourceValidationRoot returns the deepest directory the operator
// controls for this process that contains absolutePath, reporting false when
// the path lives outside all of them.
func screenshotSourceValidationRoot(d *shared.Deps, absolutePath string) (string, bool) {
	absolutePath = filepath.Clean(absolutePath)

	candidates := make([]string, 0, 3)
	if cwd, err := d.Getwd(); err == nil {
		candidates = append(candidates, cwd)
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, home)
	}
	if temporary := strings.TrimSpace(os.TempDir()); temporary != "" {
		candidates = append(candidates, temporary)
	}

	best := ""
	for _, candidate := range candidates {
		candidate, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		candidate = filepath.Clean(candidate)
		relative, err := filepath.Rel(candidate, absolutePath)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			continue
		}
		if len(candidate) > len(best) {
			best = candidate
		}
	}
	return best, best != ""
}

// physicalParentDir resolves the parent directory of absolutePath through any
// symlinks so platform aliases do not read as untrusted path components. The
// base name is deliberately left unresolved so a symlinked source file is still
// rejected.
func physicalParentDir(absolutePath string) string {
	parent := filepath.Dir(absolutePath)
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return parent
	}
	return resolved
}

func persistScreenshotUploadFailureArtifact(d *shared.Deps, path string, artifact screenshotUploadFailureArtifact) (string, error) {
	target := strings.TrimSpace(path)
	if target == "" {
		target = defaultScreenshotUploadFailureArtifactPath(d)
	}
	artifact.Path = filepath.Clean(target)

	artifact, err := normalizeScreenshotUploadFailureArtifactPaths(d, artifact)
	if err != nil {
		return "", err
	}

	data, err := json.MarshalIndent(artifact, "", "  ")
	if err != nil {
		return "", err
	}

	if _, err := shared.WriteFileNoSymlinkOverwrite(
		d.OSPath(artifact.Path),
		bytes.NewReader(data),
		0o600,
		".screenshots-upload-*",
		".screenshots-upload-backup-*",
	); err != nil {
		return "", err
	}

	return artifact.Path, nil
}

func loadScreenshotUploadFailureArtifact(d *shared.Deps, path string) (screenshotUploadFailureArtifact, error) {
	if path != "-" {
		path = d.OSPath(path)
	}
	payload, err := d.ReadJSONFilePayload(path)
	if err != nil {
		return screenshotUploadFailureArtifact{}, err
	}

	var artifact screenshotUploadFailureArtifact
	if err := json.Unmarshal(payload, &artifact); err != nil {
		return screenshotUploadFailureArtifact{}, err
	}
	return artifact, nil
}
