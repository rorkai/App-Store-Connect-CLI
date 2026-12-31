package assets

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/screenshotcatalog"
)

func normalizeScreenshotDisplayType(input string) (string, error) {
	value := strings.ToUpper(strings.TrimSpace(input))
	if value == "" {
		return "", fmt.Errorf("device type is %w", inputerror.ErrRequired)
	}
	if !strings.HasPrefix(value, "APP_") && !strings.HasPrefix(value, "IMESSAGE_") {
		value = "APP_" + value
	}
	if !asc.IsValidScreenshotDisplayType(value) {
		return "", fmt.Errorf("unsupported screenshot display type %q%s", value, suggestScreenshotDisplayTypes(value))
	}
	return value, nil
}

// suggestScreenshotDisplayTypes names the supported display types of the
// device family in an unsupported value, or the one whose size matches the
// value's digits, such as APP_IPHONE_69 for IPHONE-6.9.
func suggestScreenshotDisplayTypes(value string) string {
	prefix := "APP_"
	if strings.HasPrefix(value, "IMESSAGE_") {
		prefix = "IMESSAGE_APP_"
	}
	words := strings.FieldsFunc(strings.TrimPrefix(value, prefix), func(r rune) bool {
		return (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	})
	if len(words) == 0 {
		return ""
	}
	device := prefix + strings.TrimRight(words[0], "0123456789") + "_"
	var family []string
	for _, displayType := range screenshotcatalog.PreferCurrentDisplayTypes(asc.ScreenshotDisplayTypes()) {
		if strings.HasPrefix(displayType, device) {
			family = append(family, displayType)
		}
	}
	if len(family) == 0 {
		return ""
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, value)
	if exact := device + digits; digits != "" && slices.Contains(family, exact) {
		return "; use " + exact
	}
	// IPAD_129 stands for the one current type of that size, IPAD_PRO_3GEN_129.
	// The 12.9-inch and 13-inch iPads share it.
	if device == "APP_IPAD_" && digits == "13" {
		digits = "129"
	}
	if digits != "" {
		matches := slices.DeleteFunc(slices.Clone(family), func(displayType string) bool {
			return !strings.HasSuffix(displayType, "_"+digits)
		})
		if len(matches) == 1 {
			return "; use " + matches[0]
		}
	}
	return "; use one of " + strings.Join(family, ", ")
}

// warnSupersededDisplayType names the current display type when --device-type
// is the older slot of the same size.
func warnSupersededDisplayType(d *shared.Deps, displayType string) {
	if successor, ok := screenshotcatalog.SupersededDisplayType(displayType); ok {
		fmt.Fprintf(d.IO.ErrOut, "Warning: --device-type %s is the screenshot set of an older device; for current devices use %s, which takes the same images.\n", strings.TrimPrefix(displayType, "APP_"), strings.TrimPrefix(successor, "APP_"))
	}
}

func validateScreenshotDimensions(files []string, displayType string) error {
	result := &screenshotValidateResult{}
	checkScreenshotFiles(result, files, displayType)
	return screenshotFilesError(result)
}

func uploadScreenshots(ctx context.Context, d *shared.Deps, client *asc.Client, localizationID, displayType string, files []string, skipExisting, replace, dryRun bool) (asc.AppScreenshotUploadResult, error) {
	access := appStoreVersionScreenshotSetAccess
	access.recheckCreateConflict = false
	result, err := uploadScreenshotsWithConfig(ctx, screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps:           d,
		Client:         client,
		LocalizationID: localizationID,
		DisplayType:    displayType,
		Files:          files,
		SkipExisting:   skipExisting,
		Replace:        replace,
		DryRun:         dryRun,
		ReportDeleted:  true,
		InspectCommand: screenshotInspectionCommand(localizationID),
		RequestContext: d.Timeout,
		UploadContext:  assetUploadContext(d),
		Access:         access,
		BuildResult: func(localizationID string, set asc.Resource[asc.AppScreenshotSetAttributes], dryRun bool, results []asc.AssetUploadResultItem) asc.AppScreenshotUploadResult {
			return buildAppScreenshotUploadResult(localizationID, set, dryRun, results)
		},
	})
	return result, err
}

func findScreenshotSetWithAccess(ctx context.Context, client *asc.Client, localizationID, displayType string, access ScreenshotSetAccess, requestContext asc.RequestContextFunc) (asc.Resource[asc.AppScreenshotSetAttributes], error) {
	if access.List == nil {
		return asc.Resource[asc.AppScreenshotSetAttributes]{}, fmt.Errorf("screenshot set list function is %w", inputerror.ErrRequired)
	}
	if requestContext == nil {
		requestContext = shared.ContextWithTimeout
	}

	resp, err := access.List(ctx, client, localizationID, requestContext)
	if err != nil {
		return asc.Resource[asc.AppScreenshotSetAttributes]{}, err
	}
	var found asc.Resource[asc.AppScreenshotSetAttributes]
	for _, set := range resp.Data {
		if strings.EqualFold(set.Attributes.ScreenshotDisplayType, displayType) {
			if found.ID != "" || set.ID == "" {
				return asc.Resource[asc.AppScreenshotSetAttributes]{}, fmt.Errorf("cannot identify one screenshot set for localization %s and device %s", localizationID, displayType)
			}
			found = set
		}
	}
	if found.ID != "" {
		return found, nil
	}
	return asc.Resource[asc.AppScreenshotSetAttributes]{
		Attributes: asc.AppScreenshotSetAttributes{ScreenshotDisplayType: displayType},
	}, nil
}

func ensureScreenshotSetWithAccess(ctx context.Context, client *asc.Client, localizationID, displayType string, access ScreenshotSetAccess, requestContext asc.RequestContextFunc) (asc.Resource[asc.AppScreenshotSetAttributes], error) {
	set, _, err := ensureScreenshotSetWithCreated(ctx, client, localizationID, displayType, access, requestContext, nil)
	return set, err
}

func ensureScreenshotSetWithCreated(ctx context.Context, client *asc.Client, localizationID, displayType string, access ScreenshotSetAccess, requestContext asc.RequestContextFunc, turn *screenshotWriteTurn) (asc.Resource[asc.AppScreenshotSetAttributes], bool, error) {
	if access.Create == nil {
		return asc.Resource[asc.AppScreenshotSetAttributes]{}, false, fmt.Errorf("screenshot set create function is %w", inputerror.ErrRequired)
	}
	if requestContext == nil {
		requestContext = shared.ContextWithTimeout
	}

	set, err := findScreenshotSetWithAccess(ctx, client, localizationID, displayType, access, requestContext)
	if err != nil {
		return asc.Resource[asc.AppScreenshotSetAttributes]{}, false, err
	}
	if set.ID != "" {
		return set, false, nil
	}

	if err := turn.wait(ctx); err != nil {
		return asc.Resource[asc.AppScreenshotSetAttributes]{}, false, err
	}
	createCtx, cancel := requestContext(ctx)
	created, err := access.Create(createCtx, client, localizationID, displayType)
	cancel()
	if err == nil {
		return created.Data, true, nil
	}
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if access.recheckCreateConflict && ok && apiErr.StatusCode == http.StatusConflict && len(apiErr.Entries) == 1 && apiErr.Code == "STATE_ERROR" && ctx.Err() == nil {
		current, readErr := findScreenshotSetWithAccess(asc.WithNoRedirectReads(ctx), client, localizationID, displayType, access, requestContext)
		if ctx.Err() != nil {
			return asc.Resource[asc.AppScreenshotSetAttributes]{}, false, ctx.Err()
		}
		if readErr == nil && current.Type == asc.ResourceTypeAppScreenshotSets && strings.TrimSpace(current.ID) != "" {
			return current, false, nil
		}
	}
	return asc.Resource[asc.AppScreenshotSetAttributes]{}, false, err
}

func uploadScreenshotsWithConfig[T any](ctx context.Context, cfg screenshotUploadConfig[T]) (T, error) {
	var zero T

	if cfg.Client == nil {
		return zero, fmt.Errorf("client is %w", inputerror.ErrRequired)
	}
	if cfg.BuildResult == nil {
		return zero, fmt.Errorf("build result function is %w", inputerror.ErrRequired)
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
		if cfg.DryRun {
			cfg.ReplaceCommand = "--replace"
		}
	}

	sourceRootPath := ""
	if len(cfg.Files) > 0 {
		var err error
		sourceRootPath, err = resolveScreenshotUploadRoot(cfg.Deps, cfg.RootPath, cfg.Files)
		if err != nil {
			return zero, fmt.Errorf("resolve screenshot source root: %w", err)
		}
	}

	var (
		set     asc.Resource[asc.AppScreenshotSetAttributes]
		created bool
		err     error
	)
	if cfg.DryRun {
		set, err = findScreenshotSetWithAccess(ctx, cfg.Client, cfg.LocalizationID, cfg.DisplayType, cfg.Access, cfg.RequestContext)
	} else {
		set, created, err = ensureScreenshotSetWithCreated(ctx, cfg.Client, cfg.LocalizationID, cfg.DisplayType, cfg.Access, cfg.RequestContext, nil)
	}
	if err != nil {
		return zero, err
	}

	existingScreenshots := make([]asc.Resource[asc.AppScreenshotAttributes], 0)
	if !created && (cfg.SkipExisting || cfg.Replace || (!cfg.Replace && len(cfg.Files) > 0)) && set.ID != "" {
		existingResp, err := cfg.Client.GetAllAppScreenshots(ctx, set.ID, asc.WithAppScreenshotsRequestContext(cfg.RequestContext))
		if err != nil {
			return zero, err
		}
		existingScreenshots = existingResp.Data
	}
	if cfg.SkipExisting && len(existingScreenshots) > 0 {
		// Settling polls until Apple finishes processing, so it waits on the
		// media budget rather than one request's.
		settleCtx, settleCancel := cfg.UploadContext(ctx)
		existingScreenshots, err = settleExistingScreenshotChecksums(settleCtx, cfg.Deps.IO.ErrOut, cfg.Client, existingScreenshots)
		settleCancel()
		if err != nil {
			return zero, err
		}
	}

	skippedResults := make([]asc.AssetUploadResultItem, 0)
	files := cfg.Files
	if cfg.SkipExisting {
		var filterErr error
		files, skippedResults, filterErr = filterExistingScreenshotFiles(cfg.Deps.IO.ErrOut, cfg.Files, existingScreenshots, cfg.InspectCommand)
		if filterErr != nil {
			return zero, filterErr
		}
	}
	files, err = limitScreenshotUploadFilesForExistingSet(files, cfg.MaxScreenshots, existingScreenshots, cfg.Replace, set.ID, cfg.DisplayType, cfg.InspectCommand, cfg.ReplaceCommand, cfg.JSONRecovery)
	if err != nil {
		return zero, err
	}

	if cfg.DryRun {
		if len(skippedResults) > 0 && len(existingScreenshots)+len(files) > 1 {
			orderCtx, orderCancel := cfg.UploadContext(ctx)
			orderedIDs, err := GetOrderedAppScreenshotIDs(orderCtx, cfg.Client, set.ID)
			orderCancel()
			if err != nil {
				return zero, err
			}
			if err := markScreenshotReorders(cfg.Files, files, skippedResults, orderedIDs); err != nil {
				return zero, err
			}
		}
		results := make([]asc.AssetUploadResultItem, 0, len(skippedResults)+len(files)+len(existingScreenshots))
		if cfg.Replace {
			for _, screenshot := range existingScreenshots {
				results = append(results, asc.AssetUploadResultItem{
					FileName: screenshot.Attributes.FileName,
					AssetID:  screenshot.ID,
					State:    "would-delete",
				})
			}
		}
		for _, filePath := range files {
			results = append(results, asc.AssetUploadResultItem{
				FileName: filepath.Base(filePath),
				FilePath: filePath,
				State:    "would-upload",
			})
		}
		results = append(results, skippedResults...)
		return cfg.BuildResult(cfg.LocalizationID, set, true, results), nil
	}

	var openedFiles openedScreenshotFiles
	if cfg.Replace && len(files) > 0 {
		openedFiles, err = openAndValidateScreenshotFiles(sourceRootPath, cfg.DisplayType, files)
		if err != nil {
			return zero, err
		}
		defer closeOpenedScreenshotFiles(openedFiles)
	}

	uploadCtx, cancel := cfg.UploadContext(withAssetUploadWork(ctx, files))
	defer cancel()

	var deleted []asc.AssetUploadResultItem
	if cfg.Replace {
		deleted, err = deleteExistingScreenshots(uploadCtx, cfg.Client, existingScreenshots)
		if err != nil {
			if cfg.JSONRecovery.Inspect != "" {
				err = screenshotWriteRecovery(err, cfg.JSONRecovery.Inspect)
			}
			return cfg.BuildResult(cfg.LocalizationID, set, false, deleted), err
		}
	}

	results := make([]asc.AssetUploadResultItem, 0, len(skippedResults)+len(files))
	if len(files) > 0 {
		uploadedResults, err := uploadScreenshotsToSetFromRootWithOpenedFiles(uploadCtx, cfg.Deps.IO.ErrOut, cfg.RequestContext, cfg.Client, set.ID, files, sourceRootPath, !cfg.Replace, openedFiles)
		results = append(results, uploadedResults...)
		if err != nil {
			results = append(deleted, append(skippedResults, results...)...)
			if cfg.JSONRecovery.Inspect != "" {
				err = screenshotWriteRecovery(err, cfg.JSONRecovery.Inspect)
			}
			return cfg.BuildResult(cfg.LocalizationID, set, false, results), err
		}
	}
	if cfg.SkipExisting && len(skippedResults) > 0 {
		if _, err := syncSkippedScreenshotOrder(uploadCtx, cfg.Client, set.ID, cfg.Files, skippedResults, results); err != nil {
			results = append(skippedResults, results...)
			return cfg.BuildResult(cfg.LocalizationID, set, false, results), err
		}
	}
	results = append(skippedResults, results...)
	if cfg.ReportDeleted {
		results = append(deleted, results...)
	}

	return cfg.BuildResult(cfg.LocalizationID, set, false, results), nil
}

const screenshotDeleteConcurrency = 4

func deleteExistingScreenshots(ctx context.Context, client *asc.Client, screenshots []asc.Resource[asc.AppScreenshotAttributes]) ([]asc.AssetUploadResultItem, error) {
	if len(screenshots) == 0 {
		return make([]asc.AssetUploadResultItem, 0), nil
	}
	concurrency := min(len(screenshots), min(screenshotDeleteConcurrency, screenshotUploadConcurrencyFromContext(ctx)))
	if concurrency <= 1 {
		deleted := make([]asc.AssetUploadResultItem, 0, len(screenshots))
		for _, screenshot := range screenshots {
			if err := client.DeleteAppScreenshot(ctx, screenshot.ID); err != nil {
				return deleted, err
			}
			deleted = append(deleted, asc.AssetUploadResultItem{FileName: screenshot.Attributes.FileName, AssetID: screenshot.ID, State: "deleted"})
		}
		return deleted, nil
	}

	deletedFlags := make([]bool, len(screenshots))
	errs := make([]error, len(screenshots))
	var nextIndex atomic.Int64
	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(concurrency)
	for range concurrency {
		go func() {
			defer wg.Done()
			for {
				if stop.Load() || ctx.Err() != nil {
					return
				}
				index := int(nextIndex.Add(1) - 1)
				if index >= len(screenshots) {
					return
				}
				if err := client.DeleteAppScreenshot(ctx, screenshots[index].ID); err != nil {
					errs[index] = err
					stop.Store(true)
					return
				}
				deletedFlags[index] = true
			}
		}()
	}
	wg.Wait()

	deleted := make([]asc.AssetUploadResultItem, 0, len(screenshots))
	var firstErr error
	var canceledErr error
	for index, screenshot := range screenshots {
		if deletedFlags[index] {
			deleted = append(deleted, asc.AssetUploadResultItem{
				FileName: screenshot.Attributes.FileName,
				AssetID:  screenshot.ID,
				State:    "deleted",
			})
		}
		if err := errs[index]; err != nil {
			if !errors.Is(err, context.Canceled) {
				if firstErr == nil {
					firstErr = err
				}
			} else if canceledErr == nil {
				canceledErr = err
			}
		}
	}
	if firstErr != nil {
		return deleted, firstErr
	}
	if canceledErr != nil {
		return deleted, canceledErr
	}
	if len(deleted) < len(screenshots) && ctx.Err() != nil {
		return deleted, ctx.Err()
	}
	return deleted, nil
}

func screenshotWriteRecovery(err error, inspectCommand shared.JSONHint) error {
	hint := "The screenshot set may have changed. Check the receipt for acknowledged changes and " +
		"inspect the original set with `" + inspectCommand + "` before retrying. Upload only missing files after verifying the current set."
	if causeHint := shared.CarriedJSONHint(err); causeHint != "" {
		hint += " " + causeHint
	}
	return shared.WithJSONRecoveryHint(err, hint)
}

// filterExistingScreenshotFiles leaves out the files the set already holds.
// Several delivered copies of one file count as present, with a warning.
func filterExistingScreenshotFiles(stderr io.Writer, files []string, screenshots []asc.Resource[asc.AppScreenshotAttributes], inspectCommand string) ([]string, []asc.AssetUploadResultItem, error) {
	files, skipped, err := matchScreenshotFilesByChecksum(files, screenshots, inspectCommand, "", screenshotFileChecksumFunc, true)
	if err != nil {
		return nil, nil, err
	}
	matched := make(map[string]string, len(skipped))
	for _, item := range skipped {
		matched[item.AssetID] = item.FileName
	}
	names := make(map[string]string, len(skipped))
	for _, screenshot := range screenshots {
		if name, ok := matched[screenshot.ID]; ok {
			names[strings.ToLower(strings.TrimSpace(screenshot.Attributes.SourceFileChecksum))] = name
		}
	}
	var extra []string
	for _, screenshot := range screenshots {
		_, isMatched := matched[screenshot.ID]
		if name, ok := names[strings.ToLower(strings.TrimSpace(screenshot.Attributes.SourceFileChecksum))]; ok && !isMatched {
			extra = append(extra, fmt.Sprintf("%q (%s)", screenshot.ID, name))
		}
	}
	if len(extra) > 0 {
		fmt.Fprintf(stderr, "Warning: the screenshot set holds extra copies of files in --path: %s. Check them with %s, then delete the ones you do not want with asc screenshots delete --id SCREENSHOT_ID --confirm.\n", shared.SanitizeTerminal(strings.Join(extra, ", ")), inspectCommand)
	}
	return files, skipped, nil
}

func failedScreenshotSkipError(filePath string, screenshot asc.Resource[asc.AppScreenshotAttributes], inspectCommand string, inspectJSONCommand shared.JSONHint, filenameOnly bool) error {
	assetID := strings.TrimSpace(screenshot.ID)
	assetLabel := assetID
	deleteID := assetID
	if assetLabel == "" {
		assetLabel = "<missing asset ID>"
		deleteID = "SCREENSHOT_ID"
	}
	var recovery shared.JSONHint = screenshotSetInspectionRecovery + " Verify that the failed screenshot belongs to the intended file. Only after verifying the match, delete it with asc screenshots delete --id SCREENSHOT_ID --confirm and preview the upload again with --skip-existing --dry-run."
	if inspectJSONCommand != "" {
		recovery = screenshotOwnerInspectionRecovery(inspectJSONCommand) + " Verify the failed screenshot belongs to the intended file. Remove it only after verifying the match in this set."
	}
	if filenameOnly {
		if strings.TrimSpace(inspectCommand) == "" {
			inspectCommand = screenshotInspectionCommand("")
		}
		return shared.WithDiagnostic(shared.WithJSONRecoveryHint(shared.NewValidationError(fmt.Errorf(
			"local screenshot %q shares a filename with failed remote screenshot %q, but the remote checksum is unavailable; this may be a filename collision. Inspect it with %s before deleting any asset. If it is the failed asset for this file, delete it with asc screenshots delete --id %q --confirm, then retry --skip-existing",
			filepath.Base(filePath),
			assetLabel,
			inspectCommand,
			deleteID,
		)), recovery), shared.DiagnosticStateNotReady, "")
	}
	return shared.WithDiagnostic(shared.WithJSONRecoveryHint(shared.NewValidationError(fmt.Errorf(
		"local screenshot %q matches failed remote screenshot %q; no remote assets were changed for this screenshot set. Delete the failed asset with asc screenshots delete --id %q --confirm, then retry --skip-existing",
		filepath.Base(filePath),
		assetLabel,
		deleteID,
	)), recovery), shared.DiagnosticStateNotReady, "")
}

func filterScreenshotFilesByChecksum(files []string, screenshots []asc.Resource[asc.AppScreenshotAttributes], inspectCommand string, inspectJSONCommand shared.JSONHint, fileChecksum func(string) (string, error)) ([]string, []asc.AssetUploadResultItem, error) {
	return matchScreenshotFilesByChecksum(files, screenshots, inspectCommand, inspectJSONCommand, fileChecksum, false)
}

// matchScreenshotFilesByChecksum is filterScreenshotFilesByChecksum. With
// useCopies, a file that several COMPLETE screenshots match uses the first one.
func matchScreenshotFilesByChecksum(files []string, screenshots []asc.Resource[asc.AppScreenshotAttributes], inspectCommand string, inspectJSONCommand shared.JSONHint, fileChecksum func(string) (string, error), useCopies bool) ([]string, []asc.AssetUploadResultItem, error) {
	existingByChecksum := make(map[string][]asc.Resource[asc.AppScreenshotAttributes], len(screenshots))
	for _, screenshot := range screenshots {
		checksum := strings.ToLower(strings.TrimSpace(screenshot.Attributes.SourceFileChecksum))
		if checksum == "" {
			continue
		}
		matches := existingByChecksum[checksum]
		seen := false
		for _, existing := range matches {
			if screenshot.ID != "" && screenshot.ID == existing.ID {
				seen = true
				break
			}
		}
		if !seen {
			existingByChecksum[checksum] = append(matches, screenshot)
		}
	}

	for _, filePath := range files {
		for _, existing := range screenshots {
			delivery := existing.Attributes.AssetDeliveryState
			if delivery == nil || !strings.EqualFold(strings.TrimSpace(delivery.State), "FAILED") || strings.TrimSpace(existing.Attributes.SourceFileChecksum) != "" || !strings.EqualFold(strings.TrimSpace(existing.Attributes.FileName), filepath.Base(filePath)) {
				continue
			}
			return nil, nil, failedScreenshotSkipError(filePath, existing, inspectCommand, inspectJSONCommand, true)
		}
	}

	checksums := make([]string, len(files))
	checksumErrs := make([]error, len(files))
	workers := min(len(files), max(1, runtime.GOMAXPROCS(0)))
	if workers <= 1 {
		for index, filePath := range files {
			checksums[index], checksumErrs[index] = fileChecksum(filePath)
			if checksumErrs[index] != nil {
				return nil, nil, checksumErrs[index]
			}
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
					if index >= len(files) {
						return
					}
					checksums[index], checksumErrs[index] = fileChecksum(files[index])
				}
			}()
		}
		wg.Wait()
	}

	filtered := make([]string, 0, len(files))
	skipped := make([]asc.AssetUploadResultItem, 0)
	used := make(map[string]int)
	for index, filePath := range files {
		if err := checksumErrs[index]; err != nil {
			return nil, nil, err
		}
		checksum := checksums[index]
		matches := existingByChecksum[checksum]
		for _, existing := range matches {
			delivery := existing.Attributes.AssetDeliveryState
			if delivery == nil || !strings.EqualFold(strings.TrimSpace(delivery.State), "FAILED") {
				continue
			}
			return nil, nil, failedScreenshotSkipError(filePath, existing, inspectCommand, inspectJSONCommand, false)
		}
		if useCopies && len(matches) > 1 && !slices.ContainsFunc(matches, screenshotNotDelivered) {
			// Two equal local files stand for two of the copies.
			next := min(used[checksum], len(matches)-1)
			used[checksum]++
			matches = matches[next : next+1]
		}
		if len(matches) > 1 {
			ids := make([]string, 0, len(matches))
			for _, screenshot := range matches {
				id := strings.TrimSpace(screenshot.ID)
				if id == "" {
					id = "<missing asset ID>"
				}
				ids = append(ids, id)
			}
			sort.Strings(ids)
			quotedIDs := make([]string, 0, len(ids))
			deleteCommands := make([]string, 0, len(ids))
			for _, id := range ids {
				quotedIDs = append(quotedIDs, fmt.Sprintf("%q", id))
				if id != "<missing asset ID>" {
					deleteCommands = append(deleteCommands, fmt.Sprintf("asc screenshots delete --id %q --confirm", id))
				}
			}
			if strings.TrimSpace(inspectCommand) == "" {
				inspectCommand = screenshotInspectionCommand("")
			}
			deleteGuidance := fmt.Sprintf("delete only the unwanted duplicate with asc screenshots delete --id %q --confirm", "SCREENSHOT_ID")
			if len(deleteCommands) > 0 {
				deleteGuidance = fmt.Sprintf("retain one matching screenshot and delete every other duplicate by running each applicable command except the retained ID: %s", strings.Join(deleteCommands, "; "))
			}
			err := fmt.Errorf(
				"local screenshot %q matches multiple remote screenshots by checksum (asset IDs: %s); ASC cannot choose one safely, so no remote assets were changed for this screenshot set. Inspect them with %s, then %s, and rerun the same command",
				filepath.Base(filePath),
				strings.Join(quotedIDs, ", "),
				inspectCommand,
				deleteGuidance,
			)
			err = shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, "")
			if inspectJSONCommand != "" {
				return nil, nil, shared.WithJSONRecoveryHint(err, screenshotOwnerInspectionRecovery(inspectJSONCommand)+
					" Identify which matching screenshot to retain in this set. Remove only confirmed unwanted duplicates before retrying.")
			}
			return nil, nil, shared.WithJSONRecoveryHint(err, screenshotSetInspectionRecovery+
				" Identify which matching screenshot to retain. Remove only confirmed unwanted duplicates before rerunning the same command.")
		}
		if len(matches) == 1 {
			existing := matches[0]
			skipped = append(skipped, asc.AssetUploadResultItem{
				FileName: filepath.Base(filePath),
				FilePath: filePath,
				AssetID:  existing.ID,
				State:    "skipped",
				Skipped:  true,
			})
			continue
		}
		filtered = append(filtered, filePath)
	}

	return filtered, skipped, nil
}

func screenshotNotDelivered(screenshot asc.Resource[asc.AppScreenshotAttributes]) bool {
	delivery := screenshot.Attributes.AssetDeliveryState
	return strings.TrimSpace(screenshot.ID) == "" || delivery == nil || !strings.EqualFold(strings.TrimSpace(delivery.State), "COMPLETE")
}

const screenshotSetInspectionRecovery = "Find the intended device set with asc screenshots list --version-localization LOCALIZATION_ID --output json. If you selected by version and locale, use asc screenshots list --app APP_ID --version VERSION --locale LOCALE. Then inspect the selected set with asc screenshots list --set-id SET_ID --paginate --output json."

func screenshotOwnerInspectionRecovery(command shared.JSONHint) shared.JSONHint {
	return "Inspect the intended device set with `" + command + "`."
}

func screenshotInspectionCommand(localizationID string) string {
	localizationID = strings.TrimSpace(localizationID)
	if localizationID == "" {
		localizationID = "VERSION_LOCALIZATION_ID"
	}
	return fmt.Sprintf("asc screenshots list --version-localization %q --output json", localizationID)
}

func screenshotChecksumNotReady(ctx context.Context, id string) error {
	var hint shared.JSONHint = "Retry --skip-existing without --no-wait to check for duplicates before uploading."
	if ctx != nil && ctx.Value(screenshotResumeScopeKey{}) != nil {
		hint = "Retry --resume without --no-wait to check for duplicates before uploading."
	}
	err := shared.NewValidationError(fmt.Errorf("screenshot %q has no checksum yet. %s", id, hint))
	return shared.WithDiagnostic(shared.WithJSONRecoveryHint(err, hint), shared.DiagnosticStateNotReady, "")
}

func settleExistingScreenshotChecksums(ctx context.Context, stderr io.Writer, client *asc.Client, screenshots []asc.Resource[asc.AppScreenshotAttributes]) ([]asc.Resource[asc.AppScreenshotAttributes], error) {
	settled := append([]asc.Resource[asc.AppScreenshotAttributes](nil), screenshots...)
	var indices []int
	for index := range settled {
		if strings.TrimSpace(settled[index].Attributes.SourceFileChecksum) != "" {
			continue
		}
		deliveryState := settled[index].Attributes.AssetDeliveryState
		if deliveryState == nil {
			continue
		}
		state := strings.ToUpper(strings.TrimSpace(deliveryState.State))
		if state != "COMPLETE" && state != "UPLOAD_COMPLETE" {
			continue
		}
		if strings.TrimSpace(settled[index].ID) == "" {
			return nil, fmt.Errorf("cannot settle screenshot checksum: existing screenshot is missing its asset ID")
		}
		if state == "UPLOAD_COMPLETE" && screenshotNoWaitFromContext(ctx) {
			if scope, _ := ctx.Value(screenshotResumeScopeKey{}).(*screenshotResumeScope); scope != nil && scope.recordedUploads[settled[index].ID] {
				continue
			}
			return nil, screenshotChecksumNotReady(ctx, settled[index].ID)
		}
		indices = append(indices, index)
	}
	if len(indices) == 0 {
		return settled, nil
	}
	if len(indices) == 1 {
		index := indices[0]
		remote, err := waitForScreenshotSettlement(ctx, stderr, client, strings.TrimSpace(settled[index].ID), "")
		if err != nil {
			return nil, err
		}
		settled[index].Attributes.SourceFileChecksum = remote.Attributes.SourceFileChecksum
		settled[index].Attributes.AssetDeliveryState = remote.Attributes.AssetDeliveryState
		return settled, nil
	}

	settleCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	lockedStderr := newLockedWriter(stderr)
	remotes := make([]asc.Resource[asc.AppScreenshotAttributes], len(indices))
	errs := make([]error, len(indices))
	var wg sync.WaitGroup
	for pos, index := range indices {
		assetID := strings.TrimSpace(settled[index].ID)
		wg.Go(func() {
			remote, err := waitForScreenshotSettlement(settleCtx, lockedStderr, client, assetID, "")
			remotes[pos] = remote
			errs[pos] = err
			if err != nil {
				cancel()
			}
		})
	}
	wg.Wait()

	// A failed wait cancels the others, so report the failure itself.
	var canceled error
	for _, err := range errs {
		if err == nil {
			continue
		}
		if !errors.Is(err, context.Canceled) {
			return nil, err
		}
		if canceled == nil {
			canceled = err
		}
	}
	if canceled != nil {
		return nil, canceled
	}
	for pos, index := range indices {
		settled[index].Attributes.SourceFileChecksum = remotes[pos].Attributes.SourceFileChecksum
		settled[index].Attributes.AssetDeliveryState = remotes[pos].Attributes.AssetDeliveryState
	}
	return settled, nil
}

var errSkippedScreenshotMissing = errors.New("screenshot set changed during --skip-existing; inspect it before retrying")

// screenshotStateConflict classifies a local file or remote screenshot set
// that changed while an upload was in progress.
func screenshotStateConflict(err error) error {
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticResourceConflict, "")
}

// screenshotStateNotReady classifies a screenshot or set state that App Store
// Connect has not finished reaching.
func screenshotStateNotReady(err error) error {
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, "")
}

// screenshotUnverifiableResponse classifies an App Store Connect response that
// cannot prove the screenshot set's membership or ownership.
func screenshotUnverifiableResponse(err error) error {
	return shared.WithDiagnostic(err, shared.DiagnosticRequestFailed, "")
}

// uploadCommitNotConfirmed classifies a commit that App Store Connect has not
// confirmed yet.
func uploadCommitNotConfirmed(err error) error {
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, "")
}

func syncSkippedScreenshotOrder(ctx context.Context, client *asc.Client, setID string, files []string, skippedResults, uploadedResults []asc.AssetUploadResultItem) ([]string, error) {
	currentOrder, err := GetOrderedAppScreenshotIDs(ctx, client, setID)
	if err != nil {
		return nil, err
	}

	for _, skipped := range skippedResults {
		if !slices.Contains(currentOrder, skipped.AssetID) {
			return nil, screenshotStateConflict(errSkippedScreenshotMissing)
		}
	}
	orderedIDs := orderAssetIDsForLocalFiles(currentOrder, files, skippedResults, uploadedResults)
	if sameAssetIDOrder(currentOrder, orderedIDs) {
		return orderedIDs, nil
	}
	return orderedIDs, SetOrderedAppScreenshots(ctx, client, setID, orderedIDs)
}

func computeFileChecksum(filePath string) (string, error) {
	file, err := shared.OpenExistingNoFollow(filePath)
	if err != nil {
		return "", err
	}
	defer file.Close()

	checksum, err := asc.ComputeChecksumFromReader(file, asc.ChecksumAlgorithmMD5)
	if err != nil {
		return "", err
	}
	return checksum.Hash, nil
}

func computeFileChecksumInRoot(rootPath, filePath string) (string, error) {
	root, err := rootfs.New(rootPath)
	if err != nil {
		return "", err
	}
	defer root.Close()
	file, err := root.OpenFile(filePath)
	if err != nil {
		return "", err
	}
	defer file.Close()

	checksum, err := asc.ComputeChecksumFromReader(file, asc.ChecksumAlgorithmMD5)
	if err != nil {
		return "", err
	}
	return checksum.Hash, nil
}

func uploadScreenshotAsset(ctx context.Context, stderr io.Writer, client *asc.Client, setID, sourceRootPath, filePath string) (asc.AssetUploadResultItem, screenshotPendingAsset, error) {
	root, err := rootfs.New(sourceRootPath)
	if err != nil {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, err
	}
	defer root.Close()
	sourcePath, err := filepath.Abs(filePath)
	if err != nil {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, err
	}
	file, err := root.OpenFile(sourcePath)
	if err != nil {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, err
	}
	defer file.Close()
	return uploadScreenshotAssetFromFile(ctx, stderr, client, setID, filePath, file)
}

type openedScreenshotFiles map[string]*os.File

func openAndValidateScreenshotFiles(sourceRootPath, displayType string, filePaths []string) (openedScreenshotFiles, error) {
	if len(filePaths) == 0 {
		return nil, nil
	}
	root, err := rootfs.New(sourceRootPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	opened := make(openedScreenshotFiles, len(filePaths))
	closeOpened := func() {
		closeOpenedScreenshotFiles(opened)
	}
	for _, filePath := range filePaths {
		sourcePath, err := filepath.Abs(filePath)
		if err != nil {
			closeOpened()
			return nil, err
		}
		file, err := root.OpenFile(sourcePath)
		if err != nil {
			closeOpened()
			return nil, err
		}
		if err := validateOpenedScreenshotReplacement(filePath, displayType, file); err != nil {
			_ = file.Close()
			closeOpened()
			return nil, err
		}

		key := filepath.Clean(filePath)
		if existing := opened[key]; existing != nil {
			_ = file.Close()
			continue
		}
		opened[key] = file
	}
	return opened, nil
}

func validateOpenedScreenshotReplacement(filePath, displayType string, file *os.File) error {
	if err := validateOpenedScreenshotFileFormat(filePath, file); err != nil {
		return err
	}
	config, _, err := image.DecodeConfig(file)
	if err != nil {
		return markMediaInput(fmt.Errorf("%q: %w", filePath, err), shared.DiagnosticFileInvalidFormat)
	}
	if err := asc.ValidateScreenshotDimensionsForSize(filePath, config.Width, config.Height, displayType); err != nil {
		return markMediaInput(err, shared.DiagnosticInvalidInput)
	}
	_, err = file.Seek(0, io.SeekStart)
	return err
}

func closeOpenedScreenshotFiles(files openedScreenshotFiles) {
	for _, file := range files {
		if file != nil {
			_ = file.Close()
		}
	}
}

func openedScreenshotFileForPath(files openedScreenshotFiles, filePath string) *os.File {
	if len(files) == 0 {
		return nil
	}
	if file := files[filepath.Clean(filePath)]; file != nil {
		return file
	}
	absolute, err := filepath.Abs(filePath)
	if err != nil {
		return nil
	}
	return files[filepath.Clean(absolute)]
}

func uploadScreenshotAssetFromFile(ctx context.Context, stderr io.Writer, client *asc.Client, setID, filePath string, file *os.File) (asc.AssetUploadResultItem, screenshotPendingAsset, error) {
	if file == nil {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, fmt.Errorf("screenshot file is %w", inputerror.ErrRequired)
	}
	info, err := file.Stat()
	if err != nil {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, err
	}
	if !info.Mode().IsRegular() {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, fmt.Errorf("expected regular file: %q", filePath)
	}
	if info.Size() <= 0 {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, fmt.Errorf("file is empty: %q", filePath)
	}
	const maxScreenshotUploadFileSize = int64(1024 * 1024 * 1024)
	if info.Size() > maxScreenshotUploadFileSize {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, fmt.Errorf("file size exceeds %d bytes: %q", maxScreenshotUploadFileSize, filePath)
	}
	if err := validateOpenedScreenshotFileFormat(filePath, file); err != nil {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, err
	}

	checksum, err := asc.ComputeChecksumFromReader(file, asc.ChecksumAlgorithmMD5)
	if err != nil {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, err
	}

	if err := waitForScreenshotReservationTurn(ctx); err != nil {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, err
	}
	created, err := createScopedAppScreenshot(ctx, client, setID, info.Name(), info.Size())
	releaseScreenshotReservationTurn(ctx)
	if err != nil {
		return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, err
	}
	pending := screenshotPendingAsset{
		FileName: info.Name(),
		FilePath: filePath,
		AssetID:  created.Data.ID,
		Checksum: checksum.Hash,
		State:    "AWAITING_UPLOAD",
	}
	if len(created.Data.Attributes.UploadOperations) == 0 {
		err := asc.WithUploadPhase(asc.UploadPhaseReserve, shared.WithDiagnostic(fmt.Errorf("no upload operations returned for %q", info.Name()), shared.DiagnosticRequestFailed, ""))
		return discardScreenshotReservation(ctx, stderr, client, pending, err)
	}

	if err := client.UploadAssetFromFile(ctx, file, info.Size(), created.Data.Attributes.UploadOperations); err != nil {
		return discardScreenshotReservation(ctx, stderr, client, pending, asc.WithUploadPhase(asc.UploadPhaseTransfer, err))
	}
	// A commit's outcome can be unknown, so the reservation is kept from here on.
	pending.State = "UPLOADED"

	state, err := commitAndWaitForScreenshotDelivery(ctx, stderr, client, pending)
	pending.recordDeliveryState(state)
	if err != nil {
		return asc.AssetUploadResultItem{}, pending, err
	}

	return asc.AssetUploadResultItem{
		FileName: info.Name(),
		FilePath: filePath,
		AssetID:  created.Data.ID,
		State:    state,
	}, screenshotPendingAsset{}, nil
}

// discardScreenshotReservation deletes a reservation this upload created and
// never committed, so the file stays resumable with nothing left behind. When
// the delete fails, the reservation stays pending for the cleanup hint.
func discardScreenshotReservation(ctx context.Context, stderr io.Writer, client *asc.Client, pending screenshotPendingAsset, cause error) (asc.AssetUploadResultItem, screenshotPendingAsset, error) {
	deleteCtx, cancel := shared.ContextWithTimeout(context.WithoutCancel(shared.ContextWithoutTimeout(ctx)))
	defer cancel()
	if err := deleteScopedAppScreenshotReservation(deleteCtx, client, pending.AssetID); err != nil && !asc.IsNotFound(err) {
		deleteCommand := "asc screenshots delete --id SCREENSHOT_ID --confirm"
		if quoted, ok := shared.ShellQuote(pending.AssetID); ok {
			deleteCommand = "asc screenshots delete --id " + quoted + " --confirm"
		}
		return asc.AssetUploadResultItem{}, pending, fmt.Errorf("%w; deleting the reserved screenshot also failed, delete it with `%s`: %s", cause, deleteCommand, err.Error())
	}
	if stderr != nil {
		fmt.Fprintf(stderr, "Deleted reserved screenshot %s\n", asc.SanitizeTerminalText(pending.AssetID))
	}
	return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, cause
}

func validateOpenedScreenshotFileFormat(filePath string, file *os.File) error {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	format, err := asc.ReadAppStoreImageFormatFrom(file)
	if err != nil {
		return fmt.Errorf("%q: %w", filePath, err)
	}
	if err := asc.ValidateImageFormatMatchesExtension(filePath, format); err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return nil
}

func commitAndWaitForScreenshotDelivery(ctx context.Context, stderr io.Writer, client *asc.Client, pending screenshotPendingAsset) (string, error) {
	updated, err := commitScopedAppScreenshot(ctx, client, pending.AssetID, pending.Checksum)
	if err != nil {
		if !asc.UploadCommitMayHaveApplied(ctx, err) {
			return "", err
		}
		// The commit may have been applied without a usable receipt. Verify
		// the reserved asset with a read instead of replaying the mutation.
		remote, readErr := getScopedAppScreenshot(ctx, client, pending.AssetID)
		if readErr != nil || remote.Data.ID != pending.AssetID || remote.Data.Type != asc.ResourceTypeAppScreenshots {
			return "", err
		}
		delivery := remote.Data.Attributes.AssetDeliveryState
		checksum := strings.TrimSpace(remote.Data.Attributes.SourceFileChecksum)
		if delivery == nil || (checksum != "" && !strings.EqualFold(checksum, pending.Checksum)) {
			return "", err
		}
		state := strings.ToUpper(strings.TrimSpace(delivery.State))
		if state == "FAILED" {
			return state, err
		}
		if state != "UPLOAD_COMPLETE" && state != "COMPLETE" {
			return "", err
		}
		if screenshotNoWaitFromContext(ctx) || (state == "COMPLETE" && checksum != "") {
			return state, nil
		}
		updated = remote
	}

	state := "UPLOAD_COMPLETE"
	if delivery := updated.Data.Attributes.AssetDeliveryState; delivery != nil && strings.TrimSpace(delivery.State) != "" {
		state = strings.ToUpper(strings.TrimSpace(delivery.State))
	}
	settledState, err := waitForScreenshotDelivery(ctx, stderr, client, pending.AssetID, pending.Checksum)
	if strings.TrimSpace(settledState) != "" {
		return settledState, err
	}
	return state, err
}

func waitForScreenshotDelivery(ctx context.Context, stderr io.Writer, client *asc.Client, screenshotID, expectedChecksum string) (string, error) {
	if screenshotNoWaitFromContext(ctx) {
		state, err := currentScreenshotDeliveryState(ctx, client, screenshotID, expectedChecksum)
		return state, asc.WithUploadPhase(asc.UploadPhaseProcessing, err)
	}
	settled, err := waitForScreenshotSettlement(ctx, stderr, client, screenshotID, expectedChecksum)
	state := ""
	if settled.Attributes.AssetDeliveryState != nil {
		state = settled.Attributes.AssetDeliveryState.State
	}
	return state, asc.WithUploadPhase(asc.UploadPhaseProcessing, err)
}

// currentScreenshotDeliveryState checks once for a committed upload. An
// inconclusive read leaves the last known upload stage intact for resume.
func currentScreenshotDeliveryState(ctx context.Context, client *asc.Client, screenshotID, expectedChecksum string) (string, error) {
	resp, err := getScreenshotDelivery(ctx, client, strings.TrimSpace(screenshotID))
	if err != nil {
		return "", fmt.Errorf("fetch screenshot %s: %w", screenshotID, err)
	}
	delivery := resp.Data.Attributes.AssetDeliveryState
	state := ""
	if delivery != nil {
		state = strings.ToUpper(strings.TrimSpace(delivery.State))
	}
	switch state {
	case "UPLOAD_COMPLETE", "COMPLETE":
		return state, validatePendingScreenshotRemoteChecksum(screenshotID, resp.Data.Attributes.SourceFileChecksum, expectedChecksum)
	case "FAILED":
		return state, screenshotDeliveryFailedError(screenshotID, delivery.Errors)
	case "":
		return "", uploadCommitNotConfirmed(fmt.Errorf("screenshot %s upload commit not confirmed: missing delivery state", screenshotID))
	default:
		return "", uploadCommitNotConfirmed(fmt.Errorf("screenshot %s upload commit not confirmed: delivery state %q", screenshotID, state))
	}
}

func screenshotDeliveryFailedError(screenshotID string, errs []asc.ErrorDetail) error {
	err := fmt.Errorf("screenshot %s delivery failed: %s", screenshotID, formatAssetErrors(errs))
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticFileInvalidFormat, "")
}

func waitForScreenshotSettlement(ctx context.Context, stderr io.Writer, client *asc.Client, screenshotID, expectedChecksum string) (asc.Resource[asc.AppScreenshotAttributes], error) {
	assetID := strings.TrimSpace(screenshotID)
	if assetID == "" {
		return asc.Resource[asc.AppScreenshotAttributes]{}, fmt.Errorf("screenshot asset ID is %w for checksum settlement", inputerror.ErrRequired)
	}

	lastState := ""
	lastRemote := asc.Resource[asc.AppScreenshotAttributes]{}
	check := func(ctx context.Context) (asc.Resource[asc.AppScreenshotAttributes], bool, error) {
		resp, err := getScreenshotDelivery(ctx, client, assetID)
		if err != nil {
			return asc.Resource[asc.AppScreenshotAttributes]{}, false, fmt.Errorf("fetch screenshot %s during checksum settlement: %w", assetID, err)
		}
		lastRemote = resp.Data
		state := ""
		if resp.Data.Attributes.AssetDeliveryState != nil {
			state = strings.ToUpper(strings.TrimSpace(resp.Data.Attributes.AssetDeliveryState.State))
			lastState = state
		}
		switch state {
		case "FAILED":
			return asc.Resource[asc.AppScreenshotAttributes]{}, false, screenshotDeliveryFailedError(assetID, resp.Data.Attributes.AssetDeliveryState.Errors)
		case "COMPLETE":
			if checksum := strings.TrimSpace(resp.Data.Attributes.SourceFileChecksum); checksum != "" {
				if err := validatePendingScreenshotRemoteChecksum(assetID, checksum, expectedChecksum); err != nil {
					return resp.Data, false, err
				}
				return resp.Data, true, nil
			}
		}
		return resp.Data, false, nil
	}
	if screenshotNoWaitFromContext(ctx) {
		remote, ready, err := check(ctx)
		if err == nil && !ready {
			err = screenshotChecksumNotReady(ctx, assetID)
		}
		return remote, err
	}
	settled, err := asc.PollMediaUntil(ctx, check, asc.PollOptions{Tolerate: asc.IsTransientWaitError, Stderr: stderr})
	if err == nil {
		return settled, nil
	}
	stateDetail := ""
	if lastState != "" {
		stateDetail = fmt.Sprintf(" after delivery state %s", lastState)
	}
	if errors.Is(err, context.Canceled) {
		return lastRemote, fmt.Errorf("canceled waiting for screenshot %s checksum settlement%s: %w", assetID, stateDetail, err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("timed out waiting for screenshot %s checksum settlement%s: %w", assetID, stateDetail, err)
		if errors.Is(context.Cause(ctx), errAssetUploadDeadline) {
			err = asc.MarkUploadDeadline(fmt.Errorf("screenshot upload failed: %w", err))
		}
		return lastRemote, shared.MediaDeliveryTimeout(err, lastState)
	}
	return lastRemote, err
}
