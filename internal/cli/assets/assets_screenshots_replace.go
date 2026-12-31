package assets

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

type screenshotReplacement struct {
	Checksums map[string]string        `json:"checksums"`
	Remove    []screenshotPendingAsset `json:"remove,omitempty"`
}

type screenshotResumeKey struct{}

func screenshotRecoveryIDArgument(id string) (string, bool) {
	if segment, err := asc.ValidateResourcePathSegment(id); err != nil || segment != id {
		return "", false
	}
	return shared.ShellQuote(id)
}

func screenshotReservationRecoveryError(setID, assetID, state string) error {
	setArg, setOK := screenshotRecoveryIDArgument(setID)
	assetArg, assetOK := screenshotRecoveryIDArgument(assetID)
	if !setOK || !assetOK {
		return screenshotReservationConflict(fmt.Errorf("screenshot reservation %q in set %q is %s. Inspect the set in App Store Connect and remove the reservation only after confirming it is no longer in use, then preview a fresh replacement", assetID, setID, state))
	}
	return screenshotReservationConflict(fmt.Errorf("screenshot reservation %q is %s. Inspect the selected set with asc screenshots list --set-id %s --fields fileName,assetDeliveryState --paginate. If this reservation is no longer in use, remove it with asc screenshots delete --id %s --confirm, then run a fresh --replace --dry-run for the same app, localization, and device before using --replace --confirm", assetID, state, setArg, assetArg))
}

const (
	screenshotSetStateInspect = "asc screenshots list --set-id SET_ID --fields fileName,assetDeliveryState --paginate"

	screenshotReservationRecoveryHint = "A failed or unfinished screenshot reservation blocks the replacement. Inspect the set with `" + screenshotSetStateInspect + "`. If the reservation is no longer in use, delete it with `asc screenshots delete --id SCREENSHOT_ID --confirm`, then preview a fresh replacement with `" + screenshotReplacePreview + "`."

	screenshotReplacementNotReadyHint = "App Store Connect is still processing a screenshot in the set. Wait for it to finish, check it with `" + screenshotSetStateInspect + "`, then preview the replacement again with `" + screenshotReplacePreview + "`."

	screenshotLegacyReceiptHint = "This receipt predates scoped replacements and cannot be resumed. Inspect the set with `" + screenshotSetStateInspect + "`, then preview a fresh replacement with `" + screenshotReplacePreview + "`."
)

func screenshotReservationConflict(err error) error {
	return screenshotStateConflict(shared.WithJSONRecoveryHint(err, screenshotReservationRecoveryHint))
}

// screenshotReplacementConflict classifies a replacement whose set no longer
// matches what the command read.
func screenshotReplacementConflict(err error) error {
	return screenshotStateConflict(shared.WithJSONRecoveryHint(err, "The screenshot set changed since the replacement was planned. "+screenshotCleanupJSONHint(true)))
}

// screenshotReplacementNotReady classifies a replacement that must wait for
// App Store Connect to finish processing a screenshot.
func screenshotReplacementNotReady(err error) error {
	return screenshotStateNotReady(shared.WithJSONRecoveryHint(err, screenshotReplacementNotReadyHint))
}

// screenshotLegacyReceiptError classifies a pre-scoped replacement receipt
// that lacks what a resume needs.
func screenshotLegacyReceiptError(err error) error {
	return shared.WithDiagnostic(shared.NewValidationError(shared.WithJSONRecoveryHint(err, screenshotLegacyReceiptHint)), shared.DiagnosticFileInvalidFormat, "--resume")
}

func screenshotMutationAppID(d *shared.Deps, value, operation string) (string, error) {
	value = d.ResolveAppID(value)
	if value == "" {
		return "", fmt.Errorf("%s requires --app, ASC_APP_ID, or a configured default app", operation)
	}
	if !shared.IsNumericAppID(value) || strings.HasPrefix(value, "0") {
		return "", fmt.Errorf("%s requires a canonical numeric app ID; app names and bundle IDs are not accepted", operation)
	}
	return value, nil
}

func verifyScreenshotLocalizationApp(ctx context.Context, client *asc.Client, appID, localizationID string) error {
	query := url.Values{}
	query.Set("include", "appStoreVersion")
	query.Set("fields[appStoreVersionLocalizations]", "appStoreVersion")
	query.Set("fields[appStoreVersions]", "app")
	payload, err := client.RawRequestWithQuery(ctx, http.MethodGet, "/v1/appStoreVersionLocalizations/"+url.PathEscape(localizationID), query, nil)
	if err != nil {
		return withVersionLocalizationNotFoundRecovery(ctx, err)
	}
	var localization asc.AppStoreVersionLocalizationResponse
	if err := json.Unmarshal(payload, &localization); err != nil {
		return fmt.Errorf("cannot verify screenshot localization: %w", err)
	}
	if localization.Data.ID != localizationID || localization.Data.Type != asc.ResourceTypeAppStoreVersionLocalizations {
		return screenshotUnverifiableResponse(fmt.Errorf("cannot verify screenshot localization %q", localizationID))
	}
	var relationships struct {
		AppStoreVersion asc.Relationship `json:"appStoreVersion"`
	}
	if err := json.Unmarshal(localization.Data.Relationships, &relationships); err != nil {
		return fmt.Errorf("cannot verify screenshot localization version: %w", err)
	}
	version := relationships.AppStoreVersion.Data
	if version.Type != asc.ResourceTypeAppStoreVersions || strings.TrimSpace(version.ID) == "" {
		return screenshotUnverifiableResponse(fmt.Errorf("cannot verify the version owning screenshot localization %q", localizationID))
	}
	_, err = shared.ResolveOwnedAppStoreVersionByID(ctx, client, appID, version.ID, "")
	return err
}

// verifySelectedLocalizationApp checks an --app given next to
// --version-localization: the localization must belong to that app.
func verifySelectedLocalizationApp(ctx context.Context, d *shared.Deps, client *asc.Client, app, localizationID string) error {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	appID, err := shared.ResolveAppIDWithLookup(requestCtx, client, app)
	if err != nil {
		return err
	}
	err = verifyScreenshotLocalizationApp(requestCtx, client, appID, localizationID)
	if _, ok := errors.AsType[*shared.AppScopeMismatchError](err); ok {
		return shared.WithDiagnostic(err, shared.DiagnosticInvalidInput, "--version-localization")
	}
	return err
}

var errScreenshotInventoryChanged = errors.New("screenshot membership changed while reading the replacement set")

func verifiedReplacementSet[T any](ctx context.Context, cfg screenshotUploadConfig[T]) (asc.Resource[asc.AppScreenshotSetAttributes], error) {
	if cfg.AppID != "" {
		requestCtx, cancel := cfg.RequestContext(ctx)
		err := verifyScreenshotLocalizationApp(requestCtx, cfg.Client, cfg.AppID, cfg.LocalizationID)
		cancel()
		if err != nil {
			return asc.Resource[asc.AppScreenshotSetAttributes]{}, err
		}
	}
	return findScreenshotSetWithAccess(ctx, cfg.Client, cfg.LocalizationID, cfg.DisplayType, cfg.Access, cfg.RequestContext)
}

func replacementMembership[T any](ctx context.Context, cfg screenshotUploadConfig[T], setID string) ([]asc.Resource[asc.AppScreenshotAttributes], []string, error) {
	set, err := verifiedReplacementSet(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	if set.ID != setID {
		return nil, nil, screenshotStateConflict(errors.New("replacement screenshot set no longer belongs to the selected localization and device"))
	}
	return readScreenshotMembership(ctx, cfg.Client, setID, cfg.RequestContext)
}

// replacementInventory also reads the source checksums that the list left out.
func replacementInventory[T any](ctx context.Context, cfg screenshotUploadConfig[T], setID string) ([]asc.Resource[asc.AppScreenshotAttributes], []string, error) {
	items, order, err := replacementMembership(ctx, cfg, setID)
	if err != nil {
		return items, order, err
	}
	return items, order, fillScreenshotChecksums(ctx, cfg.Client, items, cfg.RequestContext)
}

func readScreenshotInventory(ctx context.Context, client *asc.Client, setID string, requestContext asc.RequestContextFunc) ([]asc.Resource[asc.AppScreenshotAttributes], []string, error) {
	items, order, err := readScreenshotMembership(ctx, client, setID, requestContext)
	if err != nil {
		return items, order, err
	}
	return items, order, fillScreenshotChecksums(ctx, client, items, requestContext)
}

// fillScreenshotChecksums reads each finished screenshot that the list shows
// without a source checksum, because the screenshot itself can have one.
func fillScreenshotChecksums(ctx context.Context, client *asc.Client, items []asc.Resource[asc.AppScreenshotAttributes], requestContext asc.RequestContextFunc) error {
	for index, item := range items {
		if !screenshotHasNoChecksum(item) {
			continue
		}
		requestCtx, cancel := requestContext(ctx)
		screenshot, err := client.GetAppScreenshot(requestCtx, item.ID)
		cancel()
		if asc.IsNotFound(err) {
			continue // a deleted screenshot can stay listed for a while
		}
		if err != nil {
			return err
		}
		if state := screenshot.Data.Attributes.AssetDeliveryState; screenshot.Data.ID != item.ID || state == nil || state.State != "COMPLETE" {
			return screenshotStateConflict(fmt.Errorf("screenshot %s is COMPLETE in the set but reads differently on its own; inspect it before retrying", item.ID))
		}
		items[index].Attributes.SourceFileChecksum = screenshot.Data.Attributes.SourceFileChecksum
		if item.Attributes.FileName == "" {
			items[index].Attributes.FileName = screenshot.Data.Attributes.FileName
		}
	}
	return nil
}

func screenshotHasNoChecksum(item asc.Resource[asc.AppScreenshotAttributes]) bool {
	state := item.Attributes.AssetDeliveryState
	return state != nil && state.State == "COMPLETE" && strings.TrimSpace(item.Attributes.SourceFileChecksum) == ""
}

func readScreenshotMembership(ctx context.Context, client *asc.Client, setID string, requestContext asc.RequestContextFunc) ([]asc.Resource[asc.AppScreenshotAttributes], []string, error) {
	response, err := getScopedAppScreenshots(ctx, client, setID, requestContext)
	if err != nil {
		return nil, nil, err
	}
	order, err := GetOrderedAppScreenshotIDs(ctx, client, setID)
	if err != nil {
		return nil, nil, err
	}
	members := make(map[string]bool, len(response.Data))
	for _, item := range response.Data {
		if item.ID == "" || members[item.ID] || item.Type != asc.ResourceTypeAppScreenshots {
			return nil, nil, screenshotUnverifiableResponse(errors.New("cannot verify replacement screenshot membership"))
		}
		members[item.ID] = true
	}
	for _, id := range order {
		if !members[id] {
			return response.Data, order, screenshotStateConflict(errScreenshotInventoryChanged)
		}
		delete(members, id)
	}
	if len(members) != 0 {
		return response.Data, order, screenshotStateConflict(errScreenshotInventoryChanged)
	}
	return response.Data, order, nil
}

func replacementChecksum(value string) (string, bool) {
	value = strings.ToLower(strings.TrimSpace(value))
	decoded, err := hex.DecodeString(value)
	return value, err == nil && len(decoded) == 16
}

func executeScreenshotReplacement(ctx context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], artifactPath string, previous *screenshotUploadFailureArtifact) (asc.AppScreenshotUploadResult, error) {
	if previous != nil && len(previous.Replacement.Remove) > 0 {
		return asc.AppScreenshotUploadResult{}, screenshotDestructiveRecoveryError(true)
	}
	if previous != nil {
		if scope, _ := ctx.Value(screenshotResumeScopeKey{}).(*screenshotResumeScope); scope == nil {
			return asc.AppScreenshotUploadResult{}, fmt.Errorf("screenshot resume requires an independently verified target")
		}
	}
	if cfg.Client == nil {
		return asc.AppScreenshotUploadResult{}, fmt.Errorf("client is %w", inputerror.ErrRequired)
	}
	if len(cfg.Files) == 0 {
		return asc.AppScreenshotUploadResult{}, fmt.Errorf("replacement requires at least one screenshot file")
	}
	if cfg.RequestContext == nil {
		cfg.RequestContext = cfg.Deps.Timeout
	}
	if cfg.UploadContext == nil {
		cfg.UploadContext = assetUploadContext(cfg.Deps)
	}
	root, err := resolveScreenshotUploadRoot(cfg.Deps, cfg.RootPath, cfg.Files)
	if err != nil {
		return asc.AppScreenshotUploadResult{}, err
	}
	cfg.RootPath = root
	opened, err := openAndValidateScreenshotFiles(root, cfg.DisplayType, cfg.Files)
	if err != nil {
		return asc.AppScreenshotUploadResult{}, err
	}
	defer closeOpenedScreenshotFiles(opened)
	plan := &screenshotReplacement{Checksums: make(map[string]string, len(cfg.Files))}
	for _, path := range cfg.Files {
		file := openedScreenshotFileForPath(opened, path)
		checksum, err := asc.ComputeChecksumFromReader(file, asc.ChecksumAlgorithmMD5)
		if err != nil {
			return asc.AppScreenshotUploadResult{}, err
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return asc.AppScreenshotUploadResult{}, err
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return asc.AppScreenshotUploadResult{}, err
		}
		plan.Checksums[path] = checksum.Hash
		if previous != nil && !strings.EqualFold(previous.Replacement.Checksums[path], checksum.Hash) {
			return asc.AppScreenshotUploadResult{}, screenshotStateConflict(fmt.Errorf("replacement source changed after failure: %q", path))
		}
	}
	if previous == nil {
		cfg.AppID, err = screenshotMutationAppID(cfg.Deps, cfg.AppID, "--replace")
		if err != nil {
			return asc.AppScreenshotUploadResult{}, err
		}
	}
	var sets []asc.Resource[asc.AppScreenshotSetAttributes]
	planCfg := cfg
	planCfg.Access = recordScreenshotSets(cfg.Access, &sets)
	set, err := verifiedReplacementSet(ctx, planCfg)
	if err != nil {
		return asc.AppScreenshotUploadResult{}, err
	}
	if previous != nil && (set.ID == "" || set.ID != previous.SetID) {
		return asc.AppScreenshotUploadResult{}, fmt.Errorf("resume target no longer matches the selected screenshot set")
	}
	var existing []asc.Resource[asc.AppScreenshotAttributes]
	var order []string
	if set.ID != "" {
		existing, order, err = readScreenshotInventory(ctx, cfg.Client, set.ID, cfg.RequestContext)
		for range screenshotListedTwiceReads {
			if err != nil && !errors.Is(err, errScreenshotInventoryChanged) || previous != nil || !screenshotListedTwice(existing, plan.Checksums) {
				break
			}
			if err = waitToReadScreenshotsAgain(ctx, cfg.Deps); err == nil {
				existing, order, err = readScreenshotInventory(ctx, cfg.Client, set.ID, cfg.RequestContext)
			}
		}
		if err == nil {
			err = unclearScreenshotTwin(existing, plan.Checksums)
		}
		if err != nil {
			return asc.AppScreenshotUploadResult{}, err
		}
	}
	known := make(map[string]bool)
	pending := make(map[string]screenshotPendingAsset)
	cleanup := make(map[string]bool)
	if previous != nil {
		for _, item := range previous.Results {
			if item.State != "deleted" {
				known[item.AssetID] = true
			}
		}
		for _, item := range previous.CleanupFailures {
			cleanup[item.AssetID] = true
		}
		for _, item := range append(append([]screenshotPendingAsset{}, previous.PendingAssets...), previous.CleanupFailures...) {
			known[item.AssetID], pending[item.AssetID] = true, item
		}
	}
	verified := make([]asc.Resource[asc.AppScreenshotAttributes], 0, len(existing))
	present := make(map[string]bool, len(existing))
	for _, item := range existing {
		present[item.ID] = true
		if previous != nil && !known[item.ID] {
			return asc.AppScreenshotUploadResult{}, screenshotReplacementConflict(fmt.Errorf("screenshot %s appeared after replacement failed; inspect the set before starting a new replacement", item.ID))
		}
		state := ""
		if item.Attributes.AssetDeliveryState != nil {
			state = item.Attributes.AssetDeliveryState.State
		}
		if owned, ok := pending[item.ID]; ok {
			source, err := filepath.Abs(owned.FilePath)
			if err != nil {
				return asc.AppScreenshotUploadResult{}, err
			}
			expected, ok := plan.Checksums[source]
			if !ok || (owned.Checksum != "" && !strings.EqualFold(owned.Checksum, expected)) {
				return asc.AppScreenshotUploadResult{}, screenshotReplacementConflict(fmt.Errorf("cannot verify pending screenshot %s against the replacement source", item.ID))
			}
			if err := validatePendingScreenshotRemoteChecksum(item.ID, item.Attributes.SourceFileChecksum, expected); err != nil {
				return asc.AppScreenshotUploadResult{}, err
			}
			switch state {
			case "COMPLETE", "FAILED":
			case "AWAITING_UPLOAD":
				if !cleanup[item.ID] && owned.hasUploadedBytes() {
					continue
				}
			case "UPLOAD_COMPLETE":
				if !cleanup[item.ID] {
					continue
				}
				return asc.AppScreenshotUploadResult{}, screenshotReplacementNotReady(fmt.Errorf("screenshot %s is still processing; wait for it to finish before resuming cleanup", item.ID))
			default:
				return asc.AppScreenshotUploadResult{}, screenshotReplacementNotReady(fmt.Errorf("cannot verify pending screenshot %s with state %q", item.ID, state))
			}
		}
		if state == "FAILED" || state == "AWAITING_UPLOAD" {
			err := screenshotReservationRecoveryError(set.ID, item.ID, state)
			if previous == nil {
				return asc.AppScreenshotUploadResult{}, err
			}
			return previous.blockedResume(artifactPath, item.Attributes.FileName, err)
		}
		checksum, valid := replacementChecksum(item.Attributes.SourceFileChecksum)
		if previous == nil && state == "COMPLETE" && checksum == "" {
			// App Store Connect has no source checksum for some finished
			// screenshots, so this one matches no local file and is replaced.
			verified = append(verified, item)
			continue
		}
		if !valid || state != "COMPLETE" {
			return asc.AppScreenshotUploadResult{}, screenshotReplacementNotReady(fmt.Errorf("cannot verify screenshot %s: replacement requires COMPLETE assets with source checksums; finish or inspect the existing upload first", item.ID))
		}
		item.Attributes.SourceFileChecksum = checksum
		verified = append(verified, item)
	}
	inspectCommand := cfg.InspectCommand
	if inspectCommand == "" {
		inspectCommand = screenshotInspectionCommand(cfg.LocalizationID)
	}
	files, kept, err := filterScreenshotFilesByChecksum(cfg.Files, verified, inspectCommand, cfg.JSONRecovery.Inspect, func(path string) (string, error) {
		absolute, err := filepath.Abs(path)
		return plan.Checksums[absolute], err
	})
	if err != nil {
		return asc.AppScreenshotUploadResult{}, err
	}
	retained := make(map[string]bool, len(kept))
	for _, item := range kept {
		retained[item.AssetID] = true
	}
	for _, item := range verified {
		if !retained[item.ID] {
			if previous != nil {
				return asc.AppScreenshotUploadResult{}, screenshotDestructiveRecoveryError(true)
			}
			plan.Remove = append(plan.Remove, screenshotPendingAsset{AssetID: item.ID, FileName: item.Attributes.FileName, Checksum: item.Attributes.SourceFileChecksum, State: "COMPLETE"})
		}
	}
	if previous == nil && len(files) > 0 {
		warnOtherScreenshots(ctx, cfg, set, sets, 0)
	}
	if err := cfg.WriteTurn.beginAlone(ctx); err != nil {
		return asc.AppScreenshotUploadResult{}, err
	}
	// The old screenshots stay until the new ones are in the set. Only a set
	// without enough free places loses some of them first.
	stay := 0
	if len(files) > 0 {
		stay = max(0, min(len(plan.Remove), appScreenshotSetMaxScreenshots-len(kept)-len(files)))
	}
	if cfg.DryRun {
		results := append([]asc.AssetUploadResultItem{}, kept...)
		if len(files) == 0 && len(plan.Remove) == 0 && !sameAssetIDOrder(order, orderAssetIDsForLocalFiles(nil, cfg.Files, kept, nil)) {
			for index := range results {
				results[index].State = "would-reorder"
			}
		} else if err := markScreenshotReorders(cfg.Files, files, results, order); err != nil {
			return asc.AppScreenshotUploadResult{}, err
		}
		wouldDelete := func(items []screenshotPendingAsset) {
			for _, item := range items {
				results = append(results, asc.AssetUploadResultItem{AssetID: item.AssetID, FileName: item.FileName, State: "would-delete"})
			}
		}
		wouldDelete(plan.Remove[:len(plan.Remove)-stay])
		for _, path := range files {
			results = append(results, asc.AssetUploadResultItem{FileName: filepath.Base(path), FilePath: path, State: "would-upload"})
		}
		wouldDelete(plan.Remove[len(plan.Remove)-stay:])
		result := buildAppScreenshotUploadResult(cfg.LocalizationID, set, true, results)
		existingCount := len(existing)
		result.ExistingCount = &existingCount
		return result, nil
	}
	if set.ID == "" {
		set, err = ensureScreenshotSetWithAccess(ctx, cfg.Client, cfg.LocalizationID, cfg.DisplayType, cfg.Access, cfg.RequestContext)
		if err != nil {
			return asc.AppScreenshotUploadResult{}, err
		}
		current, _, err := replacementInventory(ctx, cfg, set.ID)
		if err != nil {
			return asc.AppScreenshotUploadResult{}, err
		}
		if len(current) != 0 {
			return asc.AppScreenshotUploadResult{}, screenshotReplacementConflict(errors.New("new screenshot set is no longer empty; inspect it before replacing"))
		}
	}
	uploadCtx, cancel := cfg.UploadContext(withAssetUploadWork(ctx, files))
	defer cancel()
	progress := screenshotUploadProgress{PendingFiles: append([]string{}, files...)}
	if previous != nil {
		progress.PendingAssets = presentReplacementAssets(previous.PendingAssets, present, retained)
		progress.CleanupFailures = presentReplacementAssets(previous.CleanupFailures, present, retained)
	}
	if previous != nil && (len(plan.Remove) > 0 || len(progress.CleanupFailures) > 0) {
		return asc.AppScreenshotUploadResult{}, screenshotDestructiveRecoveryError(true)
	}
	var deleted []asc.AssetUploadResultItem
	removalFailure := asc.AssetUploadFailureItem{FailedPhase: "inventory"}
	finish := func(cause error) (asc.AppScreenshotUploadResult, error) {
		items := append(append([]asc.AssetUploadResultItem{}, kept...), progress.Results...)
		result := buildAppScreenshotUploadResult(cfg.LocalizationID, set, false, append(items, deleted...))
		result.Resumed = previous != nil
		if previous == nil {
			existingCount := len(existing)
			result.ExistingCount = &existingCount
		}
		if cause == nil {
			setCount := len(progress.OrderedIDs)
			result.SetCount = &setCount
			return result, nil
		}
		result.Pending = len(progress.PendingFiles)
		if len(plan.Remove) > 0 && progress.FailedFile == "" && len(progress.Refused) == 0 {
			removalFailure.Error = cause.Error()
			result.Failures = append(result.Failures, removalFailure)
		} else if len(progress.Refused) > 0 {
			result.Failures = append(result.Failures, progress.Refused...)
		} else {
			appendScreenshotUploadFailure(&result, progress, cause)
		}
		result.Total = len(result.Results) + result.Pending
		finalizeAppScreenshotUploadResult(&result)
		artifact := screenshotUploadFailureArtifact{VersionLocalizationID: cfg.LocalizationID, RootPath: root, Path: artifactPath, DisplayType: cfg.DisplayType, Replace: true, Replacement: plan, SetID: set.ID, Files: cfg.Files, OrderedIDs: progress.OrderedIDs, PendingFiles: progress.PendingFiles, PendingAssets: progress.PendingAssets, CleanupFailures: progress.CleanupFailures, Results: result.Results, Failures: result.Failures, Error: cause.Error(), GeneratedAt: cfg.Deps.Now().UTC().Format(time.RFC3339)}
		written, artifactErr := persistScreenshotUploadFailureArtifact(cfg.Deps, artifactPath, artifact)
		if artifactErr != nil {
			return result, screenshotUploadArtifactWriteError(cause, artifactErr)
		}
		result.FailureArtifactPath = written
		progress.PendingDeletions = len(plan.Remove)
		return result, screenshotUploadRetryError(cfg.Deps, result, progress, true, cause)
	}
	if len(plan.Remove) > 0 {
		current, currentOrder, err := replacementInventory(uploadCtx, cfg, set.ID)
		if err != nil {
			return finish(err)
		}
		if err := unclearScreenshotTwin(current, plan.Checksums); err != nil {
			return finish(err)
		}
		if !sameReplacementInventory(existing, current) || !sameAssetIDOrder(order, currentOrder) {
			return finish(screenshotStateConflict(errors.New("screenshot set changed before replacement deletion; inspect it before retrying")))
		}
	}
	removeUntil := func(left int) error {
		for len(plan.Remove) > left {
			item := plan.Remove[0]
			if err := cfg.Client.DeleteAppScreenshot(uploadCtx, item.AssetID); err != nil && !asc.IsNotFound(err) {
				removalFailure.FailedPhase = "delete"
				removalFailure.FileName = item.FileName
				return err
			}
			deleted = append(deleted, asc.AssetUploadResultItem{AssetID: item.AssetID, FileName: item.FileName, State: "deleted"})
			plan.Remove = plan.Remove[1:]
		}
		return nil
	}
	if err := removeUntil(stay); err != nil {
		return finish(err)
	}
	retainedOrder := retainedScreenshotOrder(order, retained)
	if previous != nil {
		progress, err = resumeScreenshotsWithOrderStateWithOpenedFiles(uploadCtx, cfg.Deps.IO.ErrOut, cfg.RequestContext, cfg.Client, set.ID, retainedOrder, files, progress.PendingAssets, root, false, false, opened)
	} else {
		progress, err = uploadScreenshotsWithOrderStateWithOpenedFiles(uploadCtx, cfg.Deps.IO.ErrOut, cfg.RequestContext, cfg.Client, set.ID, retainedOrder, files, root, false, false, opened)
	}
	if err != nil {
		return finish(err)
	}
	desired := orderAssetIDsForLocalFiles(nil, cfg.Files, kept, progress.Results)
	progress.OrderedIDs = desired
	readMembers := func(want []string) ([]asc.Resource[asc.AppScreenshotAttributes], []string, error) {
		inventory, current, err := replacementInventory(uploadCtx, cfg, set.ID)
		for range screenshotListedTwiceReads {
			stillListed := slices.ContainsFunc(deleted, func(item asc.AssetUploadResultItem) bool {
				return slices.Contains(current, item.AssetID) || slices.ContainsFunc(inventory, func(listed asc.Resource[asc.AppScreenshotAttributes]) bool { return listed.ID == item.AssetID })
			})
			if err != nil && !errors.Is(err, errScreenshotInventoryChanged) || !stillListed && (err == nil && len(current) <= len(want) || !screenshotListedTwice(inventory, plan.Checksums)) {
				break
			}
			if err = waitToReadScreenshotsAgain(uploadCtx, cfg.Deps); err == nil {
				inventory, current, err = replacementInventory(uploadCtx, cfg, set.ID)
			}
		}
		if err != nil {
			return nil, nil, err
		}
		if extra := screenshotsListedTwice(inventory, want); len(extra) > 0 {
			return nil, nil, screenshotStateConflict(fmt.Errorf("the set lists one picture under several IDs: %s", strings.Join(extra, "; ")))
		}
		if len(current) != len(want) {
			return nil, nil, screenshotStateConflict(errors.New("screenshot set changed before replacement ordering"))
		}
		for _, id := range current {
			if !slices.Contains(want, id) {
				return nil, nil, screenshotStateConflict(fmt.Errorf("screenshot %s appeared before replacement ordering", id))
			}
		}
		return inventory, current, nil
	}
	if len(plan.Remove) > 0 {
		want := slices.Clone(desired)
		for _, item := range plan.Remove {
			want = append(want, item.AssetID)
		}
		inventory, _, err := readMembers(want)
		if err != nil {
			return finish(err)
		}
		if err := progress.failUndelivered(inventory); err != nil {
			return finish(err)
		}
		// The screenshots from before must still be the same pictures.
		before := func(items []asc.Resource[asc.AppScreenshotAttributes]) []asc.Resource[asc.AppScreenshotAttributes] {
			return slices.DeleteFunc(slices.Clone(items), func(listed asc.Resource[asc.AppScreenshotAttributes]) bool {
				return !slices.Contains(want, listed.ID) || slices.ContainsFunc(progress.Results, func(item asc.AssetUploadResultItem) bool { return item.AssetID == listed.ID })
			})
		}
		if !sameReplacementInventory(before(existing), before(inventory)) {
			return finish(screenshotStateConflict(errors.New("a screenshot from before changed during the upload; inspect the set before retrying")))
		}
		if err := removeUntil(0); err != nil {
			return finish(err)
		}
	}
	inventory, current, err := readMembers(desired)
	if err != nil {
		return finish(err)
	}
	if err := progress.failUndelivered(inventory); err != nil {
		return finish(err)
	}
	if !sameAssetIDOrder(current, desired) {
		if err := SetOrderedAppScreenshots(uploadCtx, cfg.Client, set.ID, desired); err != nil {
			return finish(err)
		}
		var confirmed []string
		inventory, confirmed, err = replacementInventory(uploadCtx, cfg, set.ID)
		if err != nil {
			return finish(err)
		}
		if !sameAssetIDOrder(confirmed, desired) {
			return finish(screenshotStateNotReady(errors.New("replacement screenshot order was not confirmed by App Store Connect")))
		}
		return finish(progress.failUndelivered(inventory))
	}
	return finish(nil)
}

func retainedScreenshotOrder(order []string, retained map[string]bool) []string {
	kept := make([]string, 0, len(retained))
	for _, id := range order {
		if retained[id] {
			kept = append(kept, id)
		}
	}
	return kept
}

// One picture may be listed under two IDs for a while, so a replacement reads
// the set again before it reports copies.
const (
	screenshotListedTwiceReads = 3
	screenshotListedTwiceDelay = 5 * time.Second
)

func waitToReadScreenshotsAgain(ctx context.Context, d *shared.Deps) error {
	select {
	case <-d.After(screenshotListedTwiceDelay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// screenshotListedTwice reports whether two screenshots match one local file. A
// second one without a source checksum is recognized by its file name.
func screenshotListedTwice(inventory []asc.Resource[asc.AppScreenshotAttributes], localChecksums map[string]string) bool {
	seen := make(map[string]bool, len(localChecksums))
	for _, checksum := range localChecksums {
		seen[strings.ToLower(checksum)] = false
	}
	for _, item := range inventory {
		checksum := strings.ToLower(strings.TrimSpace(item.Attributes.SourceFileChecksum))
		found, local := seen[checksum]
		if found {
			return true
		}
		if local {
			seen[checksum] = true
		}
	}
	return unclearScreenshotTwin(inventory, localChecksums) != nil
}

// unclearScreenshotTwin refuses a screenshot without a source checksum that has
// the file name of one that matches a local file. Both IDs may stand for one
// picture, so deleting the first could delete the one to keep.
func unclearScreenshotTwin(inventory []asc.Resource[asc.AppScreenshotAttributes], localChecksums map[string]string) error {
	matches := make(map[string]string)
	for _, item := range inventory {
		for _, checksum := range localChecksums {
			if strings.EqualFold(checksum, strings.TrimSpace(item.Attributes.SourceFileChecksum)) {
				matches[item.Attributes.FileName] = item.ID
			}
		}
	}
	for _, item := range inventory {
		if own := matches[item.Attributes.FileName]; own != "" && screenshotHasNoChecksum(item) {
			return screenshotStateConflict(fmt.Errorf("the set lists %q as %q and %q, and the second has no source checksum, so both may be one picture; list the set again later, and if both stay, delete %q by hand and check the set before retrying", item.Attributes.FileName, own, item.ID, item.ID))
		}
	}
	return nil
}

// screenshotsListedTwice names each screenshot that is not in desired but has
// the file name and checksum of one that is, together with that one.
func screenshotsListedTwice(inventory []asc.Resource[asc.AppScreenshotAttributes], desired []string) []string {
	var listed []string
	for _, item := range inventory {
		if slices.Contains(desired, item.ID) || strings.TrimSpace(item.Attributes.SourceFileChecksum) == "" {
			continue
		}
		for _, own := range inventory {
			if slices.Contains(desired, own.ID) && own.Attributes.FileName == item.Attributes.FileName && strings.EqualFold(own.Attributes.SourceFileChecksum, item.Attributes.SourceFileChecksum) {
				listed = append(listed, fmt.Sprintf("%q as %q and %q", item.Attributes.FileName, own.ID, item.ID))
				break
			}
		}
	}
	return listed
}

// failUndelivered moves uploaded screenshots that App Store Connect has since
// failed to process from the results to the pending work and reports why.
func (progress *screenshotUploadProgress) failUndelivered(inventory []asc.Resource[asc.AppScreenshotAttributes]) error {
	failures := make(map[string]error)
	for _, item := range inventory {
		if delivery := item.Attributes.AssetDeliveryState; delivery != nil && strings.EqualFold(strings.TrimSpace(delivery.State), "FAILED") {
			failures[item.ID] = fmt.Errorf("%w; delete it with asc screenshots delete --id %s --confirm before replacing again", screenshotDeliveryFailedError(item.ID, delivery.Errors), item.ID)
		}
	}
	var delivered []asc.AssetUploadResultItem
	var errs []error
	for _, item := range progress.Results {
		err := failures[item.AssetID]
		if err == nil {
			delivered = append(delivered, item)
			continue
		}
		errs = append(errs, err)
		progress.Refused = append(progress.Refused, asc.AssetUploadFailureItem{FileName: item.FileName, FilePath: item.FilePath, Error: err.Error()})
		progress.PendingFiles = append(progress.PendingFiles, item.FilePath)
		progress.PendingAssets = append(progress.PendingAssets, screenshotPendingAsset{AssetID: item.AssetID, FileName: item.FileName, FilePath: item.FilePath, State: "FAILED"})
	}
	if len(errs) == 0 {
		return nil
	}
	progress.Results = delivered
	return errors.Join(errs...)
}

func presentReplacementAssets(assets []screenshotPendingAsset, present, retained map[string]bool) []screenshotPendingAsset {
	filtered := make([]screenshotPendingAsset, 0, len(assets))
	for _, item := range assets {
		if present[item.AssetID] && !retained[item.AssetID] {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func sameReplacementInventory(before, after []asc.Resource[asc.AppScreenshotAttributes]) bool {
	if len(before) != len(after) {
		return false
	}
	type identity struct{ checksum, state string }
	identities := make(map[string]identity, len(before))
	for _, item := range before {
		state := ""
		if item.Attributes.AssetDeliveryState != nil {
			state = item.Attributes.AssetDeliveryState.State
		}
		identities[item.ID] = identity{strings.ToLower(item.Attributes.SourceFileChecksum), state}
	}
	for _, item := range after {
		state := ""
		if item.Attributes.AssetDeliveryState != nil {
			state = item.Attributes.AssetDeliveryState.State
		}
		before, ok := identities[item.ID]
		if !ok || before != (identity{strings.ToLower(item.Attributes.SourceFileChecksum), state}) {
			return false
		}
	}
	return true
}

func prepareLegacyScreenshotReplacement(ctx context.Context, d *shared.Deps, client *asc.Client, artifact *screenshotUploadFailureArtifact, sourceRootPath string) error {
	if strings.TrimSpace(artifact.DisplayType) == "" && strings.TrimSpace(artifact.DeviceType) != "" {
		displayType, err := normalizeScreenshotDisplayType(artifact.DeviceType)
		if err != nil {
			return err
		}
		artifact.DisplayType = asc.CanonicalScreenshotDisplayTypeForAPI(displayType)
	}
	if strings.TrimSpace(artifact.VersionLocalizationID) == "" || strings.TrimSpace(artifact.DisplayType) == "" {
		return screenshotLegacyReceiptError(errors.New("cannot verify legacy replacement scope: the artifact needs versionLocalizationId and displayType; inspect the set and start a new scoped replacement"))
	}
	cfg := screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps: d, Client: client, LocalizationID: artifact.VersionLocalizationID,
		DisplayType: artifact.DisplayType, Access: appStoreVersionScreenshotSetAccess, RequestContext: d.Timeout,
	}
	current, order, err := replacementInventory(ctx, cfg, artifact.SetID)
	if err != nil {
		return err
	}
	known := make(map[string]bool)
	for _, id := range artifact.OrderedIDs {
		known[id] = true
	}
	for _, item := range artifact.Results {
		if item.State != "deleted" {
			known[item.AssetID] = true
		}
	}
	for _, item := range append(append([]screenshotPendingAsset{}, artifact.PendingAssets...), artifact.CleanupFailures...) {
		known[item.AssetID] = true
	}
	orderOnly := len(artifact.PendingFiles) == 0 && len(artifact.PendingAssets) == 0 && len(artifact.CleanupFailures) == 0
	for _, item := range current {
		if !known[item.ID] {
			return screenshotReplacementConflict(fmt.Errorf("screenshot %s is not recorded in the legacy replacement artifact; inspect the set before starting a new replacement", item.ID))
		}
		if orderOnly {
			if _, valid := replacementChecksum(item.Attributes.SourceFileChecksum); !valid || item.Attributes.AssetDeliveryState == nil || item.Attributes.AssetDeliveryState.State != "COMPLETE" {
				return screenshotReplacementNotReady(fmt.Errorf("cannot verify screenshot %s for legacy replacement ordering; inspect its state and checksum", item.ID))
			}
		}
	}
	if orderOnly {
		want := make(map[string]bool, len(artifact.OrderedIDs))
		for _, id := range artifact.OrderedIDs {
			want[id] = true
		}
		if len(want) != len(artifact.OrderedIDs) || len(order) != len(want) {
			return screenshotReplacementConflict(errors.New("legacy replacement membership changed; inspect the set before reordering"))
		}
		for _, id := range order {
			if !want[id] {
				return screenshotReplacementConflict(errors.New("legacy replacement membership changed; inspect the set before reordering"))
			}
		}
		return nil
	}
	if len(artifact.Files) == 0 {
		return screenshotLegacyReceiptError(errors.New("cannot verify legacy replacement source: the artifact has no complete file list; inspect the set and start a new scoped replacement"))
	}
	plan := &screenshotReplacement{Checksums: make(map[string]string, len(artifact.Files))}
	for _, path := range artifact.Files {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		checksum, err := computeFileChecksumInRoot(sourceRootPath, absolute)
		if err != nil {
			return fmt.Errorf("cannot verify legacy replacement source %q: %w; restore the original files or inspect the set before starting a new replacement", path, err)
		}
		plan.Checksums[absolute] = checksum
	}
	for _, item := range current {
		found := false
		for _, result := range artifact.Results {
			found = found || result.AssetID == item.ID
		}
		if !found {
			for _, id := range artifact.OrderedIDs {
				if id == item.ID {
					artifact.Results = append(artifact.Results, asc.AssetUploadResultItem{AssetID: item.ID, FileName: item.Attributes.FileName, State: "COMPLETE"})
				}
			}
		}
	}
	artifact.Replacement = plan
	return nil
}
