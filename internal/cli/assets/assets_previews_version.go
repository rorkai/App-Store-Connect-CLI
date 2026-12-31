package assets

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

const (
	previewRerunMissingHint shared.JSONHint = "Rerun the command with --skip-existing to upload only the files that are still missing."
	previewRerunReplaceHint shared.JSONHint = "Languages without an error are finished. For a failed one, follow the advice in its error, or rerun it alone with --locale LOCALE and --path set to its folder; check with --dry-run first."
)

// singleLocaleValue is a --locale flag that refuses a second value.
type singleLocaleValue struct {
	value string
	set   bool
	list  bool // the command lists every locale without the flag
}

func (v *singleLocaleValue) String() string { return v.value }

func (v *singleLocaleValue) Set(value string) error {
	if v.set && v.list {
		return errors.New("--locale specified multiple times; it accepts exactly one locale. Omit it to list every localization of the version")
	}
	if v.set {
		return errors.New("--locale specified multiple times; it accepts exactly one locale. To upload several, omit --locale and point --path at a directory with one folder per locale")
	}
	v.value, v.set = value, true
	return nil
}

// previewUploadRoot opens the files of a run below its --path only.
type previewUploadRoot struct {
	path string
	root rootfs.Root
}

func openPreviewUploadRoot(path string) (*previewUploadRoot, error) {
	if info, err := os.Lstat(path); err == nil && !info.IsDir() {
		path = filepath.Dir(path)
	}
	root, err := rootfs.NewExisting(path)
	return &previewUploadRoot{path: path, root: root}, err
}

func openPreviewFile(ctx context.Context, path string) (*os.File, error) {
	mode, _ := ctx.Value(previewUploadModeKey{}).(previewUploadMode)
	if mode.root == nil {
		return shared.OpenExistingNoFollow(path)
	}
	relative, err := filepath.Rel(mode.root.path, path)
	if err != nil {
		return nil, err
	}
	return mode.root.root.OpenFile(relative)
}

type previewVersionUploadOptions struct {
	App, Version, VersionID, Platform, Locale string
	Replace                                   bool
}

func (o previewVersionUploadOptions) requested() bool {
	return cmp.Or(strings.TrimSpace(o.App), strings.TrimSpace(o.Version), strings.TrimSpace(o.VersionID),
		strings.TrimSpace(o.Platform), strings.TrimSpace(o.Locale)) != ""
}

type previewVersionUpload struct {
	appSelector                          shared.AppSelector
	replaceAppID                         string
	version, versionID, platform, locale string
	rawVersion                           string

	path, previewType, timeCode           string
	skipExisting, replace, dryRun, noWait bool
}

// parse checks the version flags with the rules of screenshots upload.
func (o previewVersionUploadOptions) parse(d *shared.Deps) (previewVersionUpload, error) {
	request := previewVersionUpload{appSelector: d.ResolveAppSelector(o.App), replace: o.Replace, rawVersion: o.Version}
	var err error
	if locale := strings.TrimSpace(o.Locale); locale != "" {
		if strings.Contains(locale, ",") {
			const hint = "--locale accepts exactly one locale; to upload several locales, omit --locale and point --path at a directory of locale subdirectories"
			return request, shared.WithJSONRecoveryHint(screenshotUsageError(d, hint, shared.DiagnosticInvalidInput, "--locale"), hint)
		}
		if request.locale, err = shared.CanonicalizeAppStoreLocalizationLocale(locale); err != nil {
			return request, d.WithUsageHint(screenshotUsageError(d, fmt.Sprintf("--locale: %v", err), shared.DiagnosticInvalidInput, "--locale"), "Pass one App Store localization code with --locale, for example en-US.")
		}
	}
	request.version, request.versionID, err = selectMediaVersion(d, strings.TrimSpace(request.appSelector.Value), strings.TrimSpace(o.Version), strings.TrimSpace(o.VersionID), o.Replace, screenshotUploadAppHint(o.Replace))
	if err != nil {
		return request, err
	}
	if o.Replace {
		if request.replaceAppID, err = screenshotMutationAppID(d, strings.TrimSpace(o.App), "--replace"); err != nil {
			return request, screenshotMutationAppUsageError(d, strings.TrimSpace(o.App), err)
		}
	}
	if request.platform, err = resolveAppScopedScreenshotPlatform(request.version, o.Platform); err != nil {
		return request, d.UsageErr(err)
	}
	return request, nil
}

// uploadVersionPreviews uploads the previews of every selected locale of one
// version. The result is nil when nothing was read from the preview sets.
func uploadVersionPreviews(ctx context.Context, d *shared.Deps, request previewVersionUpload, deps previewUploadDependencies) (*asc.AppPreviewFanoutUploadResult, error) {
	localeFiles, err := collectVersionPreviewFiles(d, request.path, request.locale)
	if err != nil {
		return nil, ClassifyMediaInputError(err, "--path")
	}
	for _, item := range localeFiles {
		if err := validatePreviewFiles(item.Files, !request.skipExisting); err != nil {
			return nil, ClassifyMediaInputError(fmt.Errorf("locale %s: %w", item.Locale, err), "--path")
		}
	}

	root, err := openPreviewUploadRoot(d.OSPath(request.path))
	if err != nil {
		return nil, ClassifyMediaInputError(err, "--path")
	}
	defer root.root.Close()

	client, err := d.Client()
	if err != nil {
		return nil, err
	}
	defer client.CloseUploadConnections()
	if !request.dryRun && deps.AcquireUploadLock != nil {
		release, err := deps.AcquireUploadLock(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
	}

	readCtx := asc.WithNoRedirectReads(ctx)
	requestCtx, cancel := d.Timeout(readCtx)
	target, err := resolveMediaVersion(requestCtx, client, request.appSelector, request.replaceAppID, request.version, request.versionID, request.platform, nil)
	cancel()
	if err != nil {
		return nil, screenshotVersionSelectorError(err, request.rawVersion)
	}
	localizationIDs, err := uploadLocalizationIDs(readCtx, client, d.Timeout, target.ID, localeFiles, request.locale != "")
	if err != nil {
		return nil, err
	}

	uploads := make([]previewLocaleUpload, len(localeFiles))
	slots := make(chan struct{}, defaultScreenshotFanoutConcurrency)
	var wg sync.WaitGroup
	for i, item := range localeFiles {
		uploads[i] = previewLocaleUpload{locale: item.Locale, localizationID: localizationIDs[normalizeFanoutLocaleKey(item.Locale)], total: len(item.Files)}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			uploads[i].plan, uploads[i].err = planPreviewUpload(readCtx, d, client, uploads[i].localizationID, request.previewType, item.Files, request.skipExisting, request.replace)
			if plan := uploads[i].plan; uploads[i].err == nil && request.replace && previewsFittingBesideReplaced(len(plan.files), len(plan.existing)) < len(plan.files) {
				orderCtx, orderCancel := d.Timeout(readCtx)
				uploads[i].err = sortPreviewsInSetOrder(orderCtx, client, plan.set.ID, plan.existing)
				orderCancel()
			}
			if uploads[i].err == nil && request.dryRun {
				uploads[i].result = uploads[i].plan.dryRunResult(request.timeCode)
			}
		})
	}
	wg.Wait()

	planned := true
	for _, upload := range uploads {
		planned = planned && upload.err == nil
	}
	if planned && !request.dryRun {
		runPreviewLocaleUploads(ctx, d, client, request, root, uploads, slots)
	}

	result := &asc.AppPreviewFanoutUploadResult{
		AppID: target.AppID, Version: target.Version, VersionID: target.ID, Platform: target.Platform,
		PreviewType: request.previewType, PreviewFrameTimeCode: request.timeCode, DryRun: request.dryRun,
	}
	var failures []error
	for _, upload := range uploads {
		if upload.err != nil {
			failure := fmt.Errorf("upload locale %s: %w", upload.locale, upload.err)
			if !planned && !request.dryRun {
				failure = fmt.Errorf("upload locale %s: %w; no language was changed", upload.locale, upload.err)
			}
			failures = append(failures, failure)
		}
		result.Localizations = append(result.Localizations, upload.receipt(request.dryRun))
	}
	err = localeUploadFailure(d, "video-previews upload", failures)
	if err == nil || !planned || request.dryRun {
		return result, err
	}
	hint := previewRerunMissingHint
	if request.replace {
		hint = previewRerunReplaceHint
	}
	switch {
	case len(failures) > 1:
		err = d.WithUsageHint(err, hint)
	case shared.CarriedJSONHint(err) == "":
		err = shared.WithRecoveryHints(err, string(hint), hint)
	}
	return result, err
}

type previewLocaleUpload struct {
	locale, localizationID string
	total                  int
	plan                   previewUploadPlan
	result                 asc.AppPreviewUploadResult
	err                    error
}

func (u previewLocaleUpload) receipt(dryRun bool) asc.AppPreviewLocalizationUploadResult {
	receipt := asc.AppPreviewLocalizationUploadResult{
		Locale:                u.locale,
		VersionLocalizationID: u.localizationID,
		SetID:                 cmp.Or(u.result.SetID, u.plan.set.ID),
		PreviewType:           cmp.Or(u.result.PreviewType, u.plan.previewType),
		DryRun:                dryRun,
		Total:                 u.total,
		Results:               append([]asc.AssetUploadResultItem{}, u.result.Results...),
		Failures:              u.result.Failures,
	}
	for _, item := range u.result.Results {
		if item.Skipped {
			receipt.Skipped++
		} else if previewCommitted(item.State) && !slices.ContainsFunc(u.result.Failures, func(failure asc.AssetUploadFailureItem) bool { return failure.FilePath == item.FilePath }) {
			receipt.Uploaded++
		}
	}
	if u.err != nil {
		receipt.Error = u.err.Error()
		receipt.Failed = u.total - receipt.Uploaded - receipt.Skipped
	}
	return receipt
}

// runPreviewLocaleUploads carries out every plan, a few locales at a time. No
// locale waits for processing until the files of all locales are uploaded, and
// a failed locale does not stop the others.
func runPreviewLocaleUploads(ctx context.Context, d *shared.Deps, client *asc.Client, request previewVersionUpload, root *previewUploadRoot, uploads []previewLocaleUpload, slots chan struct{}) {
	telemetry.MarkVideoUploadsOverlap(ctx)
	var transfers, wg sync.WaitGroup
	transfers.Add(len(uploads))
	for i := range uploads {
		wg.Go(func() {
			slots <- struct{}{}
			stage := &previewWaitStage{}
			stage.transferred = sync.OnceFunc(func() {
				<-slots
				transfers.Done()
			})
			stage.wait = func() {
				transfers.Wait()
				slots <- struct{}{}
			}
			defer func() {
				stage.transferred()
				if stage.ctx != nil {
					stage.cancel()
					<-slots
				}
			}()
			mode := previewUploadMode{noWait: request.noWait, posterFrame: request.timeCode != "", root: root}
			if !request.noWait {
				mode.stage = stage
			}
			uploads[i].result, uploads[i].err = runPreviewUpload(context.WithValue(ctx, previewUploadModeKey{}, mode), d, client, uploads[i].plan, request.timeCode)
		})
	}
	wg.Wait()
}

// previewWaitStage separates one locale's transfers from everything that has to
// wait for App Store Connect to process them.
type previewWaitStage struct {
	transferred func() // says that this locale's transfers are over
	wait        func() // returns when every locale's transfers are over
	base        context.Context
	uploadCtx   context.Context // base with the locale's deadline
	ctx         context.Context
	cancel      context.CancelFunc
}

func previewWaitStageFrom(ctx context.Context) *previewWaitStage {
	mode, _ := ctx.Value(previewUploadModeKey{}).(previewUploadMode)
	return mode.stage
}

func (s *previewWaitStage) start(base, uploadCtx context.Context) {
	s.base, s.uploadCtx = base, uploadCtx
}

// begin starts the wait on its first call and returns the context for it, with
// what is left of the locale's deadline. Waiting for other locales is free.
func (s *previewWaitStage) begin() context.Context {
	if s.ctx == nil {
		deadline, _ := s.uploadCtx.Deadline()
		left := time.Until(deadline)
		s.transferred()
		s.wait()
		s.ctx, s.cancel = context.WithTimeoutCause(s.base, left, errAssetUploadDeadline)
	}
	return s.ctx
}

func collectVersionPreviewFiles(d *shared.Deps, rawPath, locale string) ([]screenshotLocaleAssetFiles, error) {
	collect := func(path string) ([]string, error) { return collectLocalePreviewFiles(d, path) }
	if locale == "" {
		return collectLocaleDirectories(d.OSPath(rawPath), "previews", func(path string) (bool, error) {
			nested, err := findPreviewVideo(path)
			return nested != "", err
		}, collect)
	}
	files, err := collect(d.OSPath(rawPath))
	return []screenshotLocaleAssetFiles{{Locale: locale, Files: files}}, err
}

// collectLocalePreviewFiles lists the videos of one locale directory, or the
// file at path as given.
func collectLocalePreviewFiles(d *shared.Deps, path string) ([]string, error) {
	paths, _, err := collectAssetPaths(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, markMediaInput(err, shared.DiagnosticFileNotFound)
	}
	if !info.IsDir() {
		return paths, nil
	}
	var files, skipped []string
	for _, filePath := range paths {
		name := filepath.Base(filePath)
		if shouldIgnoreFanoutEntryName(name) {
			continue
		}
		if _, err := detectPreviewMimeType(filePath); err != nil {
			skipped = append(skipped, name)
			continue
		}
		files = append(files, filePath)
	}
	nested, err := findPreviewVideo(path)
	if err != nil {
		return nil, err
	}
	if nested != "" && filepath.Dir(nested) != filepath.Clean(path) {
		const hint = "Put the videos for --device-type directly in each locale folder. With one folder per device type, point --path at the device folder that holds the locale folders."
		return nil, shared.WithJSONRecoveryHint(markMediaInput(fmt.Errorf("%q is in a subfolder of %q; asc cannot tell which device type it is for. %s", nested, path, hint), shared.DiagnosticInvalidInput), hint)
	}
	if len(files) == 0 {
		return nil, shared.WithJSONRecoveryHint(markMediaInput(fmt.Errorf("no .mov, .m4v, or .mp4 previews found in %q", path), shared.DiagnosticFileNotFound), "Add the locale's previews to its folder under --path, or move the folder away.")
	}
	if len(skipped) > 0 {
		fmt.Fprintf(d.IO.ErrOut, "Warning: video-previews upload: skipped %d file(s) in %q that are not .mov, .m4v, or .mp4 previews: %s\n", len(skipped), shared.SanitizeTerminal(path), shared.SanitizeTerminal(strings.Join(skipped, ", ")))
	}
	return files, nil
}

// findPreviewVideo returns a video in a subfolder of root if there is one,
// else a video directly in root, else nothing.
func findPreviewVideo(root string) (string, error) {
	found := ""
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != root && shouldIgnoreFanoutEntryName(entry.Name()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if _, err := detectPreviewMimeType(path); err == nil {
			found = path
			if filepath.Dir(path) != filepath.Clean(root) {
				return filepath.SkipAll
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, filepath.SkipAll) {
		return "", err
	}
	return found, nil
}
