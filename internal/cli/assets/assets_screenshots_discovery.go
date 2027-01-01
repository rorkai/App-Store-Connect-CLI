package assets

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// collectScreenshotUploadFiles returns the screenshots to upload from path and
// the names of the directory entries it skipped because they are not
// screenshot images.
func collectScreenshotUploadFiles(path string, maxScreenshots int) ([]string, []string, error) {
	files, skipped, hasSubdirs, err := collectScreenshotPaths(path)
	if err != nil {
		return nil, nil, withMissingScreenshotPathHint(err)
	}
	if len(files) == 0 {
		return nil, nil, emptyScreenshotPathError(path, skipped, hasSubdirs)
	}

	files, err = limitScreenshotUploadFiles(files, maxScreenshots, path)
	if err != nil {
		return nil, nil, markMediaInput(err, shared.DiagnosticInvalidInput)
	}
	for _, filePath := range files {
		if err := asc.ValidateImageFile(filePath); err != nil {
			return nil, nil, markMediaInput(err, shared.DiagnosticFileInvalidFormat)
		}
	}
	return files, skipped, nil
}

// collectScreenshotSetFiles returns the files at path for a product page or
// experiment screenshot set. Every file must be a screenshot.
func collectScreenshotSetFiles(path string) ([]string, error) {
	files, hasSubdirs, err := collectAssetPaths(path)
	if err != nil {
		return nil, withMissingScreenshotPathHint(err)
	}
	if len(files) == 0 {
		return nil, emptyScreenshotPathError(path, nil, hasSubdirs)
	}
	return validateAssetFiles(files)
}

func withMissingScreenshotPathHint(err error) error {
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	const hint = "Check that --path exists and points to the intended file or directory." + screenshotValidateHint
	return shared.WithRecoveryHints(err, hint, hint)
}

func emptyScreenshotPathError(path string, skipped []string, hasSubdirs bool) error {
	var hint shared.JSONHint = "The directory is empty. Add PNG or JPEG screenshots or point --path at a screenshot."
	if hasSubdirs {
		hint = "Single-locale uploads do not scan subdirectories. Point --path directly at the folder containing the PNG or JPEG screenshots."
	} else if len(skipped) > 0 {
		hint = "Use screenshots with a .png, .jpg or .jpeg extension in the --path directory."
	}
	hint += screenshotValidateHint
	return shared.WithRecoveryHints(markMediaInput(noScreenshotFilesError(path, skipped), shared.DiagnosticFileNotFound), string(hint), hint)
}

// collectScreenshotPaths lists the screenshot files at path. A file path is
// returned as given, so the screenshot checks say what is wrong with it. In a
// directory, screenshots are the .png, .jpg, and .jpeg files, the rule fan-out
// uploads already apply to locale directories. Other files, such as the HTML a
// mockup was rendered from or the .DS_Store Finder leaves, are returned by name
// in skipped. A hidden image stays in files, so its hidden_file warning and
// checks still apply.
func collectScreenshotPaths(path string) (files, skipped []string, hasSubdirs bool, err error) {
	paths, hasSubdirs, err := collectAssetPaths(path)
	if err != nil {
		return nil, nil, false, err
	}
	if info, statErr := os.Lstat(path); statErr != nil || !info.IsDir() {
		return paths, nil, false, nil
	}
	files = make([]string, 0, len(paths))
	for _, filePath := range paths {
		name := filepath.Base(filePath)
		if isSupportedScreenshotUploadFile(filePath) {
			files = append(files, filePath)
			continue
		}
		skipped = append(skipped, name)
	}
	return files, withoutScreenshotSources(files, skipped), hasSubdirs, nil
}

// withoutScreenshotSources drops the files that share their base name with a
// screenshot, such as the 01-home.html that 01-home.png was made from.
func withoutScreenshotSources(files, skipped []string) []string {
	base := func(path string) string {
		name := strings.ToLower(filepath.Base(path))
		return strings.TrimSuffix(name, filepath.Ext(name))
	}
	screenshots := make(map[string]bool, len(files))
	for _, path := range files {
		screenshots[base(path)] = true
	}
	return slices.DeleteFunc(skipped, func(name string) bool { return screenshots[base(name)] })
}

func noScreenshotFilesError(path string, skipped []string) error {
	if len(skipped) == 0 {
		return fmt.Errorf("no files found in %q", path)
	}
	return fmt.Errorf("no .png, .jpg, or .jpeg screenshots found in %q (skipped: %s)", path, strings.Join(skipped, ", "))
}

// warnSkippedScreenshotFiles tells the caller which directory entries an
// upload left out, so a missing screenshot is never a silent surprise.
func warnSkippedScreenshotFiles(w io.Writer, path string, skipped []string) {
	if len(skipped) == 0 {
		return
	}
	fmt.Fprintf(w, "Warning: screenshots upload: skipped %d file(s) in %q that are not .png, .jpg, or .jpeg screenshots: %s\n", len(skipped), shared.SanitizeTerminal(path), shared.SanitizeTerminal(strings.Join(skipped, ", ")))
}

func limitScreenshotUploadFiles(files []string, maxScreenshots int, source string) ([]string, error) {
	if maxScreenshots < 0 || maxScreenshots > appScreenshotSetMaxScreenshots {
		return nil, fmt.Errorf("--max-screenshots must be between 0 and %d", appScreenshotSetMaxScreenshots)
	}
	if maxScreenshots > 0 {
		if len(files) > maxScreenshots {
			return append([]string(nil), files[:maxScreenshots]...), nil
		}
		return files, nil
	}

	if len(files) > appScreenshotSetMaxScreenshots {
		validation := shared.NewValidationError(fmt.Errorf(
			"%q contains %d screenshots for one screenshot set; App Store screenshot sets allow at most %d images. Reduce the selected screenshots to %d or fewer before retrying",
			source,
			len(files),
			appScreenshotSetMaxScreenshots,
			appScreenshotSetMaxScreenshots,
		))
		return nil, shared.WithJSONRecoveryHint(validation, shared.JSONHint(fmt.Sprintf(
			"Reduce the selected screenshots to %d or fewer for each set before retrying.", appScreenshotSetMaxScreenshots)))
	}
	return files, nil
}

// validateScreenshotFanoutAssets runs the localization-scoped upload preflight
// over every collected locale group. Fan-out selection only compares decoded
// dimensions, so this is where a file whose encoded format contradicts its
// extension is caught. It must run before any client or API work: with
// --replace, the upload deletes a locale's existing screenshots first, and a
// file rejected later would cost the operator those screenshots.
func validateScreenshotFanoutAssets(localeAssets []screenshotLocaleAssetFiles, apiDisplayType string) error {
	for _, item := range localeAssets {
		if err := validateScreenshotDimensions(item.Files, apiDisplayType); err != nil {
			return fmt.Errorf("locale %s: %w", item.Locale, err)
		}
	}
	return nil
}

func limitScreenshotFanoutUploadFiles(localeAssets []screenshotLocaleAssetFiles, maxScreenshots int) ([]screenshotLocaleAssetFiles, error) {
	limited := make([]screenshotLocaleAssetFiles, 0, len(localeAssets))
	for _, item := range localeAssets {
		files, err := limitScreenshotUploadFiles(item.Files, maxScreenshots, item.Locale)
		if err != nil {
			return nil, err
		}
		item.Files = files
		limited = append(limited, item)
	}
	return limited, nil
}

func limitScreenshotUploadFilesForExistingSet(files []string, maxScreenshots int, existingScreenshots []asc.Resource[asc.AppScreenshotAttributes], replace bool, setID, displayType, inspectCommand, replaceCommand string, recovery ScreenshotSetJSONRecovery) ([]string, error) {
	setLabel := strings.TrimSpace(setID)
	if setLabel == "" {
		setLabel = "target set"
	}
	if replace {
		return limitScreenshotUploadFiles(files, maxScreenshots, setLabel)
	}

	setName := screenshotSetName(setLabel, displayType)
	if maxScreenshots < 0 || maxScreenshots > appScreenshotSetMaxScreenshots {
		return nil, fmt.Errorf("--max-screenshots must be between 0 and %d", appScreenshotSetMaxScreenshots)
	}
	if strings.TrimSpace(replaceCommand) == "" {
		replaceCommand = "--replace --confirm"
	}
	if len(files) > 0 && len(existingScreenshots) >= appScreenshotSetMaxScreenshots {
		if strings.TrimSpace(inspectCommand) == "" {
			inspectCommand = fmt.Sprintf("the localization listing containing screenshot set %q", setLabel)
		}
		return nil, shared.WithJSONRecoveryHint(screenshotSetCapacityError(fmt.Errorf(
			"%s already has %d screenshot(s), so no upload slots remain; no remote assets were changed for this screenshot set. Inspect the set with %s, then delete only an unwanted screenshot with asc screenshots delete --id %q --confirm, or rerun with %s",
			setName,
			len(existingScreenshots),
			inspectCommand,
			"SCREENSHOT_ID",
			replaceCommand,
		)), screenshotCapacityRecovery(recovery, "The set has no slots.", "Preview a replacement with `"+screenshotReplacePreview+"`, or free a slot only after independently identifying an unwanted screenshot."))
	}
	if maxScreenshots <= 0 {
		total := len(existingScreenshots) + len(files)
		if total > appScreenshotSetMaxScreenshots {
			return nil, shared.WithJSONRecoveryHint(screenshotSetCapacityError(fmt.Errorf(
				"%s already has %d screenshot(s); uploading %d more would exceed App Store screenshot set limit %d. Inspect the set with asc screenshots list --set-id %q, then rerun with %s to replace existing screenshots or reduce the selection to %d screenshot(s) to fit the remaining slots",
				setName,
				len(existingScreenshots),
				len(files),
				appScreenshotSetMaxScreenshots,
				setLabel,
				replaceCommand,
				max(0, appScreenshotSetMaxScreenshots-len(existingScreenshots)),
			)), screenshotCapacityRecovery(recovery, "Reduce the selection to fit the available slots.", "Or preview a replacement with `"+screenshotReplacePreview+"`."))
		}
		return files, nil
	}

	remaining := maxScreenshots - len(existingScreenshots)
	if remaining <= 0 {
		if len(files) == 0 {
			return files, nil
		}
		return nil, shared.WithJSONRecoveryHint(shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf(
			"%s already has %d screenshot(s); --max-screenshots %d leaves no upload slots. Inspect the set with asc screenshots list --set-id %q, then pass %s to replace existing screenshots or choose a higher limit up to %d",
			setName,
			len(existingScreenshots),
			maxScreenshots,
			setLabel,
			replaceCommand,
			appScreenshotSetMaxScreenshots,
		)), shared.DiagnosticInvalidInput, "--max-screenshots"), screenshotCapacityRecovery(recovery, "Adjust --max-screenshots to fit the intended total.", "Or preview a replacement with `"+screenshotReplacePreview+"`."))
	}
	if len(files) > remaining {
		return append([]string(nil), files[:remaining]...), nil
	}
	return files, nil
}

// screenshotSetName names a set by ID and, when known, by its size.
func screenshotSetName(setID, displayType string) string {
	name := fmt.Sprintf("screenshot set %q", setID)
	if displayType != "" {
		name += " (" + displayType + ")"
	}
	return name
}

// screenshotSetCapacityError classifies an append refused because the remote
// set already holds too many screenshots for the selected files.
func screenshotSetCapacityError(err error) error {
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticResourceConflict, "")
}

func screenshotCapacityRecovery(recovery ScreenshotSetJSONRecovery, instruction, appVersionAlternative shared.JSONHint) shared.JSONHint {
	if recovery.Inspect != "" {
		return screenshotOwnerInspectionRecovery(recovery.Inspect) + " " + instruction + " Before freeing a slot, independently verify which screenshot in this set is safe to remove. " + recovery.Replacement
	}
	return screenshotSetInspectionRecovery + " " + instruction + " " + appVersionAlternative
}

func uploadScreenshotsFanout(ctx context.Context, cfg screenshotUploadFanoutConfig) (asc.AppScreenshotFanoutUploadResult, error) {
	var zero asc.AppScreenshotFanoutUploadResult

	if cfg.Client == nil {
		return zero, fmt.Errorf("client is %w", inputerror.ErrRequired)
	}
	if cfg.RequestContext == nil {
		cfg.RequestContext = cfg.Deps.Timeout
	}
	cfg.ExecuteUpload = resolveScreenshotUploadExecutor(cfg.ExecuteUpload, cfg.UploadScreenshot)

	localeAssets := cfg.LocaleAssets
	var err error
	if localeAssets == nil {
		localeAssets, err = collectLocaleAssetFilesWithLimit(cfg.RootPath, cfg.DisplayType, cfg.MaxScreenshots)
		if err != nil {
			return zero, err
		}
		cfg.LocaleAssetsCanonical = true
	}
	if !cfg.LocaleAssetsCanonical {
		localeAssets, err = canonicalizeUniqueScreenshotFanoutLocaleAssets(localeAssets)
		if err != nil {
			return zero, err
		}
	}

	ctx = asc.WithNoRedirectReads(ctx)
	localizationIDsByLocale, err := uploadLocalizationIDs(ctx, cfg.Client, cfg.RequestContext, cfg.VersionID, localeAssets, cfg.SingleLocale)
	if err != nil {
		return zero, err
	}

	localeDeps := withLockedScreenshotErrOut(cfg.Deps)
	result := asc.AppScreenshotFanoutUploadResult{
		AppID:         cfg.AppID,
		Version:       cfg.Version,
		VersionID:     cfg.VersionID,
		Platform:      cfg.Platform,
		DisplayType:   cfg.DisplayType,
		DryRun:        cfg.DryRun,
		Localizations: make([]asc.AppScreenshotLocalizationUploadResult, 0, len(localeAssets)),
	}

	buildConfig := func(item screenshotLocaleAssetFiles, turn *screenshotWriteTurn) screenshotUploadConfig[asc.AppScreenshotUploadResult] {
		return screenshotUploadConfig[asc.AppScreenshotUploadResult]{
			WriteTurn:      turn,
			Deps:           localeDeps,
			Client:         cfg.Client,
			AppID:          cfg.AppID,
			LocalizationID: localizationIDsByLocale[normalizeFanoutLocaleKey(item.Locale)],
			Locale:         item.Locale,
			DisplayType:    cfg.DisplayType,
			RootPath:       cfg.RootPath,
			Files:          item.Files,
			SkipExisting:   cfg.SkipExisting,
			SkipFinished:   cfg.SkipFinished,
			Replace:        cfg.Replace,
			DryRun:         cfg.DryRun,
			MaxScreenshots: cfg.MaxScreenshots,
			RequestContext: cfg.RequestContext,
			UploadContext:  assetUploadContext(localeDeps),
			Access:         appStoreVersionScreenshotSetAccess,
		}
	}

	explain := func(item screenshotLocaleAssetFiles, err error) error {
		if !isScreenshotStateError(err, cfg.Replace) {
			return err
		}
		requestCtx, cancel := cfg.RequestContext(ctx)
		defer cancel()
		localizationID := localizationIDsByLocale[normalizeFanoutLocaleKey(item.Locale)]
		return explainScreenshotUploadVersion(requestCtx, localeDeps, cfg.Client, localizationID, err)
	}

	if len(localeAssets) == 1 {
		uploadResult, err := cfg.ExecuteUpload(ctx, buildConfig(localeAssets[0], nil), "")
		if err != nil {
			err = explain(localeAssets[0], err)
			if hasAppScreenshotUploadResultOutput(uploadResult) {
				result.Localizations = append(result.Localizations, buildFanoutLocalizationUploadResult(localeAssets[0].Locale, uploadResult))
			}
			return result, fmt.Errorf("upload locale %s: %w", localeAssets[0].Locale, err)
		}
		result.Localizations = append(result.Localizations, buildFanoutLocalizationUploadResult(localeAssets[0].Locale, uploadResult))
		return result, nil
	}

	type fanoutSlot struct {
		ran    bool
		result asc.AppScreenshotUploadResult
		err    error
	}
	slots := make([]fanoutSlot, len(localeAssets))
	turns := newScreenshotWriteTurns(len(localeAssets))
	ctx = withSharedScreenshotUploadLimit(ctx)
	// Locales can fail in the same instant, so each gets its own failure file.
	artifactPath := func(string) string { return "" }
	if cfg.Deps != nil && cfg.Deps.Now != nil {
		defaultPath := defaultScreenshotUploadFailureArtifactPath(cfg.Deps)
		artifactPath = func(locale string) string {
			return strings.TrimSuffix(defaultPath, ".json") + "-" + locale + ".json"
		}
	}
	var (
		nextIndex atomic.Int64
		stopped   atomic.Bool
		wg        sync.WaitGroup
	)
	workerCount := min(defaultScreenshotFanoutConcurrency, len(localeAssets))
	for range workerCount {
		wg.Go(func() {
			for {
				if stopped.Load() {
					return
				}
				index := int(nextIndex.Add(1) - 1)
				if index >= len(localeAssets) {
					return
				}
				uploadResult, uploadErr := cfg.ExecuteUpload(ctx, buildConfig(localeAssets[index], turns[index]), artifactPath(localeAssets[index].Locale))
				turns[index].finish(uploadErr)
				slots[index] = fanoutSlot{
					ran:    true,
					result: uploadResult,
					err:    uploadErr,
				}
				if uploadErr != nil {
					stopped.Store(true)
				}
			}
		})
	}
	wg.Wait()

	var failures []error
	for index, item := range localeAssets {
		slot := slots[index]
		if !slot.ran || errors.Is(slot.err, errScreenshotLocaleNotStarted) {
			continue
		}
		if slot.err != nil {
			if hasAppScreenshotUploadResultOutput(slot.result) {
				result.Localizations = append(result.Localizations, buildFanoutLocalizationUploadResult(item.Locale, slot.result))
			}
			// The first failure is the one a sequential run reports. A later
			// locale is added only if it had started writing.
			if len(failures) == 0 {
				slot.err = explain(item, slot.err)
			}
			if len(failures) == 0 || turns[index].began.Load() {
				failures = append(failures, fmt.Errorf("upload locale %s: %w", item.Locale, slot.err))
			}
			continue
		}
		result.Localizations = append(result.Localizations, buildFanoutLocalizationUploadResult(item.Locale, slot.result))
	}
	return result, localeUploadFailure(localeDeps, "screenshots upload", failures)
}

// uploadLocalizationIDs returns the version localization ID of every locale to
// upload, by normalized locale. A locale the version does not have is an error.
func uploadLocalizationIDs(ctx context.Context, client *asc.Client, requestContext asc.RequestContextFunc, versionID string, localeAssets []screenshotLocaleAssetFiles, singleLocale bool) (map[string]string, error) {
	requestCtx, cancel := requestContext(ctx)
	localizationsResp, err := client.GetAppStoreVersionLocalizations(requestCtx, versionID, asc.Limit[asc.AppStoreVersionLocalizationsOption](200))
	cancel()
	if err != nil {
		return nil, fmt.Errorf("fetch version localizations: %w", err)
	}

	localizationIDsByLocale := make(map[string]string, len(localizationsResp.Data))
	for _, item := range localizationsResp.Data {
		localeKey := normalizeFanoutLocaleKey(item.Attributes.Locale)
		if localeKey == "" {
			continue
		}
		localizationIDsByLocale[localeKey] = strings.TrimSpace(item.ID)
	}

	missingLocales := make([]string, 0)
	for _, item := range localeAssets {
		if localizationIDsByLocale[normalizeFanoutLocaleKey(item.Locale)] == "" {
			missingLocales = append(missingLocales, item.Locale)
		}
	}
	if singleLocale && len(missingLocales) == 1 {
		return nil, shared.WithDiagnostic(shared.NewValidationError(screenshotVersionLocalizationLocaleError(versionID, missingLocales[0], localizationsResp.Data)), shared.DiagnosticResourceNotFound, "--locale")
	}
	if len(missingLocales) > 0 {
		sort.Strings(missingLocales)
		return nil, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("no matching App Store version localizations found for locales: %s", strings.Join(missingLocales, ", "))), shared.DiagnosticResourceNotFound, "--path")
	}
	return localizationIDsByLocale, nil
}

// localeUploadFailure returns the error of a multi-locale upload. The root
// prints one failure and nothing once any is already on stderr, so with
// several, the ones not yet printed are written here.
func localeUploadFailure(d *shared.Deps, command string, failures []error) error {
	switch len(failures) {
	case 0:
		return nil
	case 1:
		return failures[0]
	}
	for _, failure := range failures {
		if !shared.IsPrintedToStderr(failure) {
			fmt.Fprint(d.IO.ErrOut, errfmt.FormatStderr(fmt.Errorf("%s: %w", command, failure)))
		}
	}
	return shared.NewStderrReportedError(errors.Join(failures...))
}

const defaultScreenshotFanoutConcurrency = 4

var errScreenshotLocaleNotStarted = errors.New("an earlier locale failed before this locale started writing")

// screenshotWriteTurn keeps the sequential rule for writes while locales are
// validated together: a locale starts writing only after every locale before
// it has passed validation, and never after one of them has failed.
type screenshotWriteTurn struct {
	earlier   []*screenshotWriteTurn
	validated chan struct{}
	done      chan struct{}
	settle    sync.Once
	began     atomic.Bool
	failed    atomic.Bool
}

func newScreenshotWriteTurns(count int) []*screenshotWriteTurn {
	turns := make([]*screenshotWriteTurn, count)
	for index := range turns {
		turns[index] = &screenshotWriteTurn{earlier: turns[:index], validated: make(chan struct{}), done: make(chan struct{})}
	}
	return turns
}

func (t *screenshotWriteTurn) waitFor(ctx context.Context, reached func(*screenshotWriteTurn) <-chan struct{}) error {
	if t == nil {
		return nil
	}
	for _, earlier := range t.earlier {
		select {
		case <-reached(earlier):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for _, earlier := range t.earlier {
		if earlier.failed.Load() {
			return errScreenshotLocaleNotStarted
		}
	}
	return nil
}

// wait blocks until the earlier locales have passed validation or failed.
func (t *screenshotWriteTurn) wait(ctx context.Context) error {
	return t.waitFor(ctx, func(earlier *screenshotWriteTurn) <-chan struct{} { return earlier.validated })
}

// begin is called once a locale has passed validation, before its first write.
func (t *screenshotWriteTurn) begin(ctx context.Context) error {
	if err := t.wait(ctx); err != nil || t == nil {
		return err
	}
	t.markValidated()
	return nil
}

// beginAlone is begin for a replacement, which deletes: it also waits for the
// earlier locales to finish, so only one locale is replaced at a time.
func (t *screenshotWriteTurn) beginAlone(ctx context.Context) error {
	err := t.waitFor(ctx, func(earlier *screenshotWriteTurn) <-chan struct{} { return earlier.done })
	if err != nil || t == nil {
		return err
	}
	t.markValidated()
	return nil
}

func (t *screenshotWriteTurn) markValidated() {
	t.began.Store(true)
	t.settle.Do(func() { close(t.validated) })
}

func (t *screenshotWriteTurn) finish(err error) {
	if err != nil {
		t.failed.Store(true)
	}
	t.settle.Do(func() { close(t.validated) })
	close(t.done)
}

func withLockedScreenshotErrOut(deps *shared.Deps) *shared.Deps {
	if deps == nil || deps.IO == nil {
		return deps
	}
	ioCopy := *deps.IO
	ioCopy.ErrOut = newLockedWriter(deps.IO.ErrOut)
	depsCopy := *deps
	depsCopy.IO = &ioCopy
	return &depsCopy
}

func screenshotLocaleLayoutError(err error) error {
	const hint = "For one locale, add --locale LOCALE and point --path at its file or directory. For several locales, use a directory with one folder per locale, such as en-US."
	return shared.WithJSONRecoveryHint(shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--path"), hint)
}

func collectLocaleAssetFilesWithLimit(rootPath, displayType string, maxScreenshots int) ([]screenshotLocaleAssetFiles, error) {
	return collectLocaleDirectories(rootPath, "screenshots",
		func(path string) (bool, error) { return directoryContainsMatchingScreenshotFiles(path, displayType) },
		func(path string) ([]string, error) {
			return collectLocaleAssetFilesRecursiveWithLimit(path, displayType, maxScreenshots)
		})
}

// collectLocaleDirectories collects the files of every locale directory in
// rootPath. A directory not named after a known locale is skipped unless
// hasMedia finds files to upload in it.
func collectLocaleDirectories(rootPath, media string, hasMedia func(string) (bool, error), collect func(string) ([]string, error)) ([]screenshotLocaleAssetFiles, error) {
	info, err := os.Lstat(rootPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = shared.WithJSONRecoveryHint(err, "Check that --path exists and contains one directory per locale, such as en-US.")
		}
		return nil, markMediaInput(err, shared.DiagnosticFileNotFound)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("refusing to read symlink %q", rootPath)), shared.DiagnosticInvalidInput, "--path")
	}
	if !info.IsDir() {
		return nil, screenshotLocaleLayoutError(fmt.Errorf("fan-out upload path %q must be a directory containing locale subdirectories; to upload this file to one locale, add --locale LOCALE", rootPath))
	}

	entries, err := os.ReadDir(rootPath)
	if err != nil {
		return nil, err
	}

	results := make([]screenshotLocaleAssetFiles, 0, len(entries))
	seenLocales := make(map[string]string, len(entries))
	for _, entry := range entries {
		if shouldIgnoreFanoutEntryName(entry.Name()) {
			continue
		}

		entryPath := filepath.Join(rootPath, entry.Name())
		info, err := os.Lstat(entryPath)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("refusing to read symlink %q", entryPath)
		}
		if !info.IsDir() {
			continue
		}

		locale, skip, nameErr, err := fanoutDirectoryLocale(entryPath, hasMedia)
		if err != nil {
			return nil, err
		}
		if skip {
			continue
		}
		if nameErr != nil {
			return nil, screenshotLocaleLayoutError(fmt.Errorf("invalid locale directory %q: %w; fan-out uploads expect canonical locale subdirectories such as en-US/. To upload %s in %q to one locale, add --locale LOCALE", entry.Name(), nameErr, media, entryPath))
		}
		files, err := collect(entryPath)
		if err != nil {
			return nil, fmt.Errorf("locale %s: %w", locale, err)
		}
		if err := registerUniqueCanonicalFanoutLocale(locale, entry.Name(), "fan-out path", "dirs", seenLocales); err != nil {
			return nil, shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--path")
		}
		results = append(results, screenshotLocaleAssetFiles{
			Locale: locale,
			Files:  files,
		})
	}

	if len(results) == 0 {
		return nil, screenshotLocaleLayoutError(fmt.Errorf("no locale directories found in %q; without --locale, --path must contain one subdirectory per locale, such as en-US/. To upload the %s in this directory to one locale, add --locale LOCALE", rootPath, media))
	}

	sort.Slice(results, func(i, j int) bool {
		return strings.ToLower(results[i].Locale) < strings.ToLower(results[j].Locale)
	})
	return results, nil
}

// screenshotFanoutDirectoryLocale reads the locale a fan-out directory is named
// after. A directory that is not named after a known locale is skipped unless it
// holds screenshots for displayType; nameErr says its name is not a locale.
func screenshotFanoutDirectoryLocale(path, displayType string) (locale string, skip bool, nameErr, err error) {
	return fanoutDirectoryLocale(path, func(path string) (bool, error) { return directoryContainsMatchingScreenshotFiles(path, displayType) })
}

func fanoutDirectoryLocale(path string, hasMedia func(string) (bool, error)) (locale string, skip bool, nameErr, err error) {
	locale, nameErr = shared.CanonicalizeAppStoreLocalizationLocale(filepath.Base(path))
	if nameErr == nil && isKnownAppStoreLocalizationLocale(locale) {
		return locale, false, nil, nil
	}
	hasMatchingFiles, err := hasMedia(path)
	return locale, !hasMatchingFiles, nameErr, err
}

type screenshotMatchWalkOptions struct {
	ignoreInvalidFiles bool
	ignoreSymlinks     bool
	onMatch            func(path string) error
}

func walkMatchingScreenshotFiles(rootPath, displayType string, opts screenshotMatchWalkOptions) (bool, error) {
	sawCandidate := false
	err := filepath.WalkDir(rootPath, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path != rootPath && shouldIgnoreFanoutEntryName(entry.Name()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if opts.ignoreSymlinks {
				return nil
			}
			return fmt.Errorf("refusing to read symlink %q", path)
		}
		if entry.IsDir() {
			return nil
		}

		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || !isSupportedScreenshotUploadFile(path) {
			return nil
		}
		sawCandidate = true
		isMatch, err := screenshotMatchesDisplayType(path, displayType)
		if err != nil {
			if opts.ignoreInvalidFiles {
				return nil
			}
			return err
		}
		if !isMatch || opts.onMatch == nil {
			return nil
		}
		if err := opts.onMatch(path); err != nil {
			return err
		}
		return nil
	})
	return sawCandidate, err
}

func noMatchingScreenshotFilesError(rootPath, displayType string, sawCandidate bool) error {
	err := fmt.Errorf("no screenshot files matching %s found in %q", displayType, rootPath)
	if !sawCandidate {
		return shared.WithJSONRecoveryHint(markMediaInput(err, shared.DiagnosticFileNotFound), "Add PNG or JPEG screenshots to the locale directory under --path.")
	}
	return shared.WithJSONRecoveryHint(markMediaInput(err, shared.DiagnosticInvalidInput), "Check the required dimensions with asc screenshots sizes --display-type DEVICE_TYPE."+screenshotValidateHint)
}

func collectLocaleAssetFilesRecursiveWithLimit(rootPath, displayType string, maxScreenshots int) ([]string, error) {
	if maxScreenshots > 0 {
		return collectLimitedLocaleAssetFilesRecursive(rootPath, displayType, maxScreenshots)
	}

	files := make([]string, 0)
	sawCandidate, err := walkMatchingScreenshotFiles(rootPath, displayType, screenshotMatchWalkOptions{
		onMatch: func(path string) error {
			files = append(files, path)
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, noMatchingScreenshotFilesError(rootPath, displayType, sawCandidate)
	}
	SortMediaPaths(files)
	if err := validateUniqueScreenshotUploadFileNames(files); err != nil {
		return nil, err
	}
	return files, nil
}

func collectLimitedLocaleAssetFilesRecursive(rootPath, displayType string, maxScreenshots int) ([]string, error) {
	candidates, err := collectSupportedScreenshotCandidateFiles(rootPath)
	if err != nil {
		return nil, err
	}

	files := make([]string, 0, min(maxScreenshots, len(candidates)))
	for _, path := range candidates {
		if len(files) >= maxScreenshots {
			break
		}
		matches, err := screenshotMatchesDisplayType(path, displayType)
		if err != nil {
			return nil, err
		}
		if matches {
			files = append(files, path)
		}
	}
	if len(files) == 0 {
		return nil, noMatchingScreenshotFilesError(rootPath, displayType, len(candidates) > 0)
	}
	if err := validateUniqueScreenshotUploadFileNames(files); err != nil {
		return nil, err
	}
	return files, nil
}

func validateUniqueScreenshotUploadFileNames(files []string) error {
	seen := make(map[string]string, len(files))
	for _, filePath := range files {
		fileName := filepath.Base(filePath)
		key := strings.ToLower(fileName)
		if previous, ok := seen[key]; ok {
			return fmt.Errorf(
				"duplicate screenshot file name %q (%q, %q); App Store screenshot ordering uses uploaded file names, so rename one file before uploading",
				fileName,
				previous,
				filePath,
			)
		}
		seen[key] = filePath
	}
	return nil
}

func collectSupportedScreenshotCandidateFiles(rootPath string) ([]string, error) {
	files := make([]string, 0)
	err := filepath.WalkDir(rootPath, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path != rootPath && shouldIgnoreFanoutEntryName(entry.Name()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to read symlink %q", path)
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || !isSupportedScreenshotUploadFile(path) {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	SortMediaPaths(files)
	return files, nil
}

func directoryContainsMatchingScreenshotFiles(rootPath, displayType string) (bool, error) {
	found := false
	_, err := walkMatchingScreenshotFiles(rootPath, displayType, screenshotMatchWalkOptions{
		ignoreInvalidFiles: true,
		ignoreSymlinks:     true,
		onMatch: func(path string) error {
			found = true
			return filepath.SkipAll
		},
	})
	if err != nil && !errors.Is(err, filepath.SkipAll) {
		return false, err
	}
	return found, nil
}

func canonicalizeUniqueScreenshotFanoutLocaleAssets(localeAssets []screenshotLocaleAssetFiles) ([]screenshotLocaleAssetFiles, error) {
	result := make([]screenshotLocaleAssetFiles, 0, len(localeAssets))
	seen := make(map[string]string, len(localeAssets))
	for _, item := range localeAssets {
		canonicalLocale, err := shared.CanonicalizeAppStoreLocalizationLocale(item.Locale)
		if err != nil {
			return nil, fmt.Errorf("invalid locale %q in fan-out upload: %w", item.Locale, err)
		}
		if err := registerUniqueCanonicalFanoutLocale(canonicalLocale, item.Locale, "fan-out upload", "inputs", seen); err != nil {
			return nil, err
		}
		if err := validateUniqueScreenshotUploadFileNames(item.Files); err != nil {
			return nil, fmt.Errorf("locale %s: %w", canonicalLocale, err)
		}
		result = append(result, screenshotLocaleAssetFiles{
			Locale: canonicalLocale,
			Files:  item.Files,
		})
	}
	return result, nil
}

func registerUniqueCanonicalFanoutLocale(canonicalLocale, source, scope, itemLabel string, seen map[string]string) error {
	localeKey := normalizeFanoutLocaleKey(canonicalLocale)
	if previous, ok := seen[localeKey]; ok {
		return fmt.Errorf("duplicate locale %q in %s (%s: %q, %q)", canonicalLocale, scope, itemLabel, previous, source)
	}
	seen[localeKey] = source
	return nil
}

func normalizeFanoutLocaleKey(locale string) string {
	return strings.ToLower(shared.NormalizeLocaleCode(locale))
}

func isKnownAppStoreLocalizationLocale(locale string) bool {
	_, ok := knownAppStoreLocalizationLocales[normalizeFanoutLocaleKey(locale)]
	return ok
}

func screenshotMatchesDisplayType(path, displayType string) (bool, error) {
	allowed, ok := asc.ScreenshotDimensions(displayType)
	if !ok {
		return false, fmt.Errorf("unsupported screenshot display type %q", displayType)
	}

	dims, err := asc.ReadImageDimensions(path)
	if err != nil {
		if code, ok := shared.LocalFileDiagnostic(err, shared.DiagnosticFileInvalidFormat); ok && code == shared.DiagnosticFileInvalidFormat {
			err = shared.WithJSONRecoveryHint(err, "Use a readable PNG or JPEG screenshot."+screenshotValidateHint)
		}
		return false, markMediaInput(err, shared.DiagnosticFileInvalidFormat)
	}

	for _, dim := range allowed {
		if dim.Width == dims.Width && dim.Height == dims.Height {
			return true, nil
		}
	}
	return false, nil
}

func shouldIgnoreFanoutEntryName(name string) bool {
	return strings.HasPrefix(name, ".")
}

func isSupportedScreenshotUploadFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg":
		return true
	default:
		return false
	}
}
