package assetlibrary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // Registers JPEG for image.DecodeConfig.
	_ "image/png"  // Registers PNG for image.DecodeConfig.
	"io"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/localizations"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

const (
	localizationResource = "appStoreVersionLocalizations"
	nativeMediaCategory  = "APP_SCREENSHOTS_AND_PREVIEWS"
)

// LocalizationUpload describes media to upload to the Asset Library and place
// on one App Store version localization, in the order of Files.
type LocalizationUpload struct {
	Command        string
	LocalizationID string
	PlacementType  string
	Slot           string
	PlacementGroup string
	Files          []string
	DryRun         bool
}

// libraryFile is a validated file ready to send to the library.
type libraryFile struct {
	path  string
	send  func(ctx context.Context, client *asc.Client, libraryID string) (string, error)
	close func()
}

// UploadToLocalizationWith validates everything it can before its first write,
// then uploads every file before placing any, so that an upload failure leaves
// the localization unchanged. A returned non-nil result is a receipt to print
// even when the error is also non-nil. Nothing is deleted automatically. Its
// requests, timeouts and messages are taken from d.
func UploadToLocalizationWith(ctx context.Context, d *shared.Deps, client *asc.Client, upload LocalizationUpload) (*asc.AssetLibraryLocalizationUploadResult, error) {
	return uploadToLocalization(ctx, d, client, upload)
}

func uploadToLocalization(ctx context.Context, d *shared.Deps, client *asc.Client, upload LocalizationUpload) (*asc.AssetLibraryLocalizationUploadResult, error) {
	libraryID, err := localizationLibraryID(ctx, d, client, upload.LocalizationID)
	if err != nil {
		return nil, err
	}
	reference, err := getLibraryResource(ctx, d, client, "/v1/appAssetLibraryRefData")
	if err != nil {
		return nil, fmt.Errorf("read specifications: %w", err)
	}
	group, maxCount, err := resolvePlacementGroup(d, reference, upload)
	if err != nil {
		return nil, err
	}
	existing, err := existingGroupPlacements(ctx, d, client, upload.LocalizationID, upload.PlacementType, group)
	if err != nil {
		return nil, err
	}
	if total := len(existing) + len(upload.Files); total > maxCount {
		return nil, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("placement group %s allows %d placement(s) for %s; the localization has %d and this upload adds %d. Remove placements with asc asset-library placements delete, or upload fewer files", group, maxCount, upload.PlacementType, len(existing), len(upload.Files))), shared.DiagnosticResourceConflict, "")
	}
	files, err := prepareLibraryFiles(ctx, d, upload, group, reference)
	defer func() {
		for _, file := range files {
			file.close()
		}
	}()
	if err != nil {
		return nil, err
	}
	result := &asc.AssetLibraryLocalizationUploadResult{
		VersionLocalizationID: upload.LocalizationID, LibraryID: libraryID, PlacementType: upload.PlacementType,
		PlacementGroup: group, MaxCount: maxCount, ExistingPlacementIDs: existing, DryRun: upload.DryRun,
		Items: make([]asc.AssetLibraryLocalizationUploadItem, len(files)),
	}
	initialState := "pending"
	if upload.DryRun {
		initialState = "would-upload"
	}
	for i, file := range files {
		result.Items[i] = asc.AssetLibraryLocalizationUploadItem{FileName: filepath.Base(file.path), FilePath: file.path, State: initialState}
	}
	if upload.DryRun {
		return result, nil
	}
	if err := uploadLibraryFiles(ctx, client, libraryID, files, result); err != nil {
		return result, err
	}
	if err := placeLibraryFiles(ctx, d, client, upload, result); err != nil {
		return result, err
	}
	placementIDs := slices.Clone(existing)
	for _, item := range result.Items {
		placementIDs = append(placementIDs, item.PlacementID)
	}
	if len(placementIDs) > 1 {
		result.OrderingRequestID, err = d.OrderLibraryPlacements(ctx, client, localizationResource, upload.LocalizationID, group, placementIDs)
		if err != nil {
			failure := fmt.Errorf("%d placed in %s, but they could not be put in order: %w. Inspect with %s, then use asc asset-library placements reorder", len(result.Items), group, err, placementInspection(result))
			return result, shared.WithJSONRecoveryHint(failure, "The assets were placed. Inspect their order with asc asset-library placements list --version-localization-id LOCALIZATION_ID --placement-group GROUP --paginate. Correct only the order with asc asset-library placements reorder --version-localization-id LOCALIZATION_ID --placement-group GROUP --placement-ids PLACEMENT_IDS.")
		}
	}
	result.Ordered, result.Complete = true, true
	return result, nil
}

func uploadLibraryFiles(ctx context.Context, client *asc.Client, libraryID string, files []libraryFile, result *asc.AssetLibraryLocalizationUploadResult) error {
	for i, file := range files {
		item := &result.Items[i]
		var err error
		item.AssetID, err = file.send(ctx, client, libraryID)
		if err != nil {
			item.State, item.Error = "upload-failed", err.Error()
			summary := fmt.Sprintf("%d of %d file(s) uploaded", i, len(files))
			if item.AssetID != "" && errors.Is(err, asc.ErrUploadDeadline) {
				summary = fmt.Sprintf("%d of %d file(s) finished processing", i, len(files))
			}
			failure := fmt.Errorf("upload %s: %w (%s, 0 placed; the localization is unchanged, and the receipt lists uploaded assets)", item.FileName, err, summary)
			var hint shared.JSONHint = "No placements were created. Inspect existing assets using the IDs in the receipt. Reuse verified assets and perform only missing uploads, then create the intended placements."
			if errors.Is(err, asc.ErrUploadDeadline) {
				hint += " For a slow upload, allow more time with ASC_UPLOAD_TIMEOUT=45m after verifying its current state."
			}
			return shared.WithJSONRecoveryHint(failure, hint)
		}
		item.State = "uploaded"
	}
	return nil
}

func placeLibraryFiles(ctx context.Context, d *shared.Deps, client *asc.Client, upload LocalizationUpload, result *asc.AssetLibraryLocalizationUploadResult) error {
	relationship := "image"
	if upload.PlacementType == "APP_PREVIEW" {
		relationship = "video"
	}
	for i := range result.Items {
		item := &result.Items[i]
		placementID, state, err := d.CreateLibraryPlacement(ctx, client, localizationResource, upload.LocalizationID, relationship, item.AssetID, upload.PlacementType, result.PlacementGroup)
		if err != nil {
			item.State, item.Error = "placement-failed", err.Error()
			var hint shared.JSONHint = "The assets were uploaded. Inspect the existing placements with asc asset-library placements list --version-localization-id LOCALIZATION_ID --placement-group GROUP --paginate. Using the receipt, create only missing placements with asc asset-library placements create --version-localization-id LOCALIZATION_ID --image-id IMAGE_ID --placement-type TYPE --placement-group GROUP. For a video use --video-id VIDEO_ID instead of --image-id."
			if errors.Is(err, asc.ErrConflict) {
				if line := lockedVersionLine(ctx, d, client, upload.LocalizationID); line != "" {
					err = fmt.Errorf("%w. %s", err, line)
					hint += " The version of this localization is not editable, so take LOCALIZATION_ID from an editable version."
				}
			}
			failure := fmt.Errorf("place %s: %w (%d of %d file(s) uploaded, %d placed; the receipt lists every asset. Inspect with %s before retrying, then place the rest with asc asset-library placements create)", item.FileName, err, len(result.Items), len(result.Items), i, placementInspection(result))
			return shared.WithJSONRecoveryHint(failure, hint)
		}
		item.PlacementID, item.PlacementState, item.State = placementID, state, "placed"
		if strings.EqualFold(strings.TrimSpace(state), "FAILED") {
			item.State, item.Error = "placement-failed", fmt.Sprintf("App Store Connect marked placement %s as %s", placementID, state)
			failure := fmt.Errorf("place %s: App Store Connect marked placement %s as %s (%d of %d file(s) uploaded, %d placed; the receipt lists every asset). See why with asc asset-library placements view --id %q --fields state,stateDetails --output json", item.FileName, placementID, state, len(result.Items), len(result.Items), i, placementID)
			failure = shared.WithDiagnostic(failure, shared.DiagnosticRequestFailed, "")
			return shared.WithJSONRecoveryHint(failure, "The assets were uploaded, but App Store Connect marked a placement as FAILED. Read why with asc asset-library placements view --id PLACEMENT_ID --fields state,stateDetails --output json. If it is still FAILED, delete it with asc asset-library placements delete --id PLACEMENT_ID --confirm. Then create only the missing placements with asc asset-library placements create, using the asset IDs in the receipt.")
		}
	}
	return nil
}

func placementInspection(result *asc.AssetLibraryLocalizationUploadResult) string {
	return fmt.Sprintf("asc asset-library placements list --version-localization-id %s --placement-group %s --sort placementGroupPosition", result.VersionLocalizationID, result.PlacementGroup)
}

func prepareLibraryFiles(ctx context.Context, d *shared.Deps, upload LocalizationUpload, group string, reference []byte) ([]libraryFile, error) {
	files := make([]libraryFile, 0, len(upload.Files))
	specs, err := groupSpecIDs(reference, upload.PlacementType, group)
	if err != nil {
		return nil, err
	}
	for _, path := range upload.Files {
		var (
			file libraryFile
			err  error
		)
		if upload.PlacementType == "APP_PREVIEW" {
			file, err = prepareLibraryVideo(ctx, d, upload.Command, path, group, reference, specs)
		} else {
			file, err = prepareLibraryImage(d, upload.Command, path, group, reference, specs)
		}
		if err != nil {
			return files, err
		}
		files = append(files, file)
	}
	return files, nil
}

func prepareLibraryImage(d *shared.Deps, command, path, group string, reference []byte, specs map[string]bool) (libraryFile, error) {
	file, size, err := openLibraryImage(d, command, "--path", path)
	if err != nil {
		return libraryFile{}, err
	}
	if err := matchLibraryImageSpec(file, group, reference, specs); err != nil {
		file.Close()
		return libraryFile{}, d.UsageErr(shared.WithDiagnostic(fmt.Errorf("%s: %s: %w", command, filepath.Base(path), err), shared.DiagnosticFileInvalidFormat, "--path"))
	}
	return libraryFile{path: path, close: func() { file.Close() }, send: func(ctx context.Context, client *asc.Client, libraryID string) (string, error) {
		uploadCtx, cancel := libraryImageUploadContext(ctx, d, size)
		defer cancel()
		result, err := client.UploadAssetLibraryImageWithCategory(uploadCtx, d.IO.ErrOut, libraryID, filepath.Base(path), file, size, nativeMediaCategory, "", d.Timeout)
		if err != nil {
			err = libraryImageDeadlineError(uploadCtx, result, err)
			if stages := result.Diagnostics; len(stages) > 0 {
				phase := asc.UploadPhase(stages[len(stages)-1].Stage)
				if phase == "upload" {
					phase = asc.UploadPhaseTransfer
				}
				err = asc.WithUploadPhase(phase, err)
			}
		}
		return result.ImageID, err
	}}, nil
}

func prepareLibraryVideo(ctx context.Context, d *shared.Deps, command, path, group string, reference []byte, specs map[string]bool) (libraryFile, error) {
	staged, err := stageLibraryVideo(ctx, d, command, "--path", path)
	if err != nil {
		return libraryFile{}, err
	}
	if err := matchLibraryVideoSpecIn(reference, nativeMediaCategory, group, specs, staged.properties, staged.size, filepath.Ext(path)); err != nil {
		staged.close()
		return libraryFile{}, d.UsageErr(shared.WithDiagnostic(fmt.Errorf("%s: %s: %w", command, filepath.Base(path), err), shared.DiagnosticFileInvalidFormat, "--path"))
	}
	return libraryFile{path: path, close: staged.close, send: func(ctx context.Context, client *asc.Client, libraryID string) (string, error) {
		uploadCtx, cancel := libraryVideoUploadContext(ctx, d)
		defer cancel()
		telemetry.RecordVideoUpload(uploadCtx, staged.size)
		result, err := client.UploadAssetLibraryVideoWithCategory(uploadCtx, d.IO.ErrOut, libraryID, filepath.Base(path), staged.file, staged.size, nativeMediaCategory, "", "", d.Timeout)
		if err != nil {
			err = libraryVideoDeadlineError(uploadCtx, result, err)
		}
		return result.VideoID, err
	}}, nil
}

// libraryVideoDeadlineError marks an upload deadline hit and, once the video
// was committed, says that Apple may still finish processing it.
func libraryVideoDeadlineError(uploadCtx context.Context, result asc.AssetLibraryVideoUploadResult, err error) error {
	if !errors.Is(uploadCtx.Err(), context.DeadlineExceeded) {
		return err
	}
	err = asc.MarkUploadDeadline(err)
	if !result.Uploaded || result.VideoID == "" {
		return err
	}
	return fmt.Errorf("%w; the video was uploaded and App Store Connect may still finish processing it; check it with `asc asset-library videos view --id %s`", err, result.VideoID)
}

// matchLibraryImageSpec leaves file rewound for upload.
func matchLibraryImageSpec(file *os.File, group string, reference []byte, specs map[string]bool) error {
	config, _, err := image.DecodeConfig(file)
	if err != nil {
		return fmt.Errorf("read image dimensions: %w", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	extension := strings.ToLower(strings.TrimPrefix(filepath.Ext(file.Name()), "."))
	actualRatio := big.NewRat(int64(config.Width), int64(config.Height))
	var envelope struct {
		Data []struct {
			Attributes struct {
				ImageSpecs []struct {
					SpecID     string `json:"specId"`
					Dimensions struct{ MinWidth, MaxWidth, MinHeight, MaxHeight int }
					Aspect     json.RawMessage `json:"aspectRatio"`
					Extensions []string        `json:"fileExtensions"`
					MaxSize    int64           `json:"maxFileSize"`
				} `json:"imageSpecs"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(reference, &envelope); err != nil {
		return fmt.Errorf("invalid asset reference data: %w", err)
	}
	for _, datum := range envelope.Data {
		for _, spec := range datum.Attributes.ImageSpecs {
			dims := spec.Dimensions
			if !specs[spec.SpecID] || config.Width < dims.MinWidth || config.Width > dims.MaxWidth || config.Height < dims.MinHeight || config.Height > dims.MaxHeight || info.Size() > spec.MaxSize {
				continue
			}
			// Fixed dimensions can be rounded to whole pixels.
			if dims.MinWidth != dims.MaxWidth || dims.MinHeight != dims.MaxHeight {
				ratio, err := normalizeLibraryVideoAspectRatio(spec.Aspect)
				if err != nil || ratio.Cmp(actualRatio) != 0 {
					continue
				}
			}
			if slices.ContainsFunc(spec.Extensions, func(allowed string) bool {
				return strings.EqualFold(strings.TrimPrefix(allowed, "."), extension)
			}) {
				return nil
			}
		}
	}
	return fmt.Errorf("%d x %d does not match a specification of %s", config.Width, config.Height, group)
}

// groupSpecIDs returns the specifications Apple accepts for a placement group.
func groupSpecIDs(reference []byte, placementType, group string) (map[string]bool, error) {
	var envelope struct {
		Data []struct {
			Attributes struct {
				PlacementTypes []struct {
					ID           string `json:"placementTypeId"`
					SpecMappings []struct {
						GroupID string   `json:"placementGroupId"`
						Specs   []string `json:"specs"`
					} `json:"specMappings"`
				} `json:"placementTypes"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(reference, &envelope); err != nil {
		return nil, fmt.Errorf("invalid asset reference data: %w", err)
	}
	specs := map[string]bool{}
	for _, datum := range envelope.Data {
		for _, kind := range datum.Attributes.PlacementTypes {
			if kind.ID != placementType {
				continue
			}
			for _, mapping := range kind.SpecMappings {
				if mapping.GroupID == group {
					for _, id := range mapping.Specs {
						specs[id] = true
					}
				}
			}
		}
	}
	if len(specs) == 0 {
		return nil, fmt.Errorf("asset reference data maps no specifications to %s for %s", group, placementType)
	}
	return specs, nil
}

// localizationLibraryID follows the localization to its own app, so the
// configured default app cannot select another app's library.
func localizationLibraryID(ctx context.Context, d *shared.Deps, client *asc.Client, localizationID string) (string, error) {
	versionID, err := relatedResourceID(ctx, d, client, "/v1/appStoreVersionLocalizations/"+url.PathEscape(localizationID)+"?include=appStoreVersion", "appStoreVersion")
	if err != nil {
		return "", fmt.Errorf("find version of localization %s: %w", localizationID, err)
	}
	raw, err := getLibraryResource(ctx, d, client, "/v1/appStoreVersions/"+url.PathEscape(versionID)+"?include=app")
	if err != nil {
		return "", fmt.Errorf("find app of version %s: %w", versionID, err)
	}
	appID, err := relatedID(raw, "app")
	if err != nil {
		return "", fmt.Errorf("find app of version %s: %w", versionID, err)
	}
	noteReleasedVersion(ctx, d, client, localizationID, raw)
	return libraryIDOfApp(ctx, d, client, appID)
}

// noteReleasedVersion warns before an upload to a version that is on the App
// Store or was replaced there. Apple's help says that screenshots and app
// previews then need a new version, but App Store Connect decides.
func noteReleasedVersion(ctx context.Context, d *shared.Deps, client *asc.Client, localizationID string, version []byte) {
	var response asc.AppStoreVersionResponse
	if json.Unmarshal(version, &response) != nil {
		return
	}
	switch shared.LocalizationVersionState(response.Data.Attributes) {
	case "READY_FOR_DISTRIBUTION", "READY_FOR_SALE", "REPLACED_WITH_NEW_VERSION":
		line := lockedVersionLine(ctx, d, client, localizationID)
		if line == "" {
			line = fmt.Sprintf("Localization %s belongs to version %s, which is %s.", localizationID, response.Data.Attributes.VersionString, shared.LocalizationVersionState(response.Data.Attributes))
		}
		fmt.Fprintln(d.IO.ErrOut, "Warning: App Store Connect may refuse to place these files, and they would then stay in the Asset Library. "+shared.SanitizeTerminal(line))
	}
}

// lockedVersionLine names the version that owns a localization and what to use
// instead, or returns "" when that version is editable or cannot be read.
func lockedVersionLine(ctx context.Context, d *shared.Deps, client *asc.Client, localizationID string) string {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	owner, ok := localizations.NotEditableVersionLocalizationOwner(requestCtx, client, localizationID)
	if !ok {
		return ""
	}
	next := owner.InFlight
	switch {
	case owner.EditableLocalizationID != "":
		next = fmt.Sprintf("Version %s (%s) is editable: use its localization %q.", owner.EditableVersionString, owner.EditableState, owner.EditableLocalizationID)
	case owner.EditableVersionID != "":
		next = fmt.Sprintf("Version %s (%s) is editable: find its localizations with asc localizations list --version %q.", owner.EditableVersionString, owner.EditableState, owner.EditableVersionID)
	case next == "":
		next = fmt.Sprintf("No %s version is editable: create the next one with asc versions create --app %q --version NEXT_VERSION --platform %s.", owner.Platform, owner.AppID, owner.Platform)
	}
	return fmt.Sprintf("Localization %s belongs to version %s, which is %s. %s", localizationID, owner.VersionString, owner.State, next)
}

func libraryIDOfApp(ctx context.Context, d *shared.Deps, client *asc.Client, appID string) (string, error) {
	raw, err := getLibraryResource(ctx, d, client, "/v1/apps/"+url.PathEscape(appID)+"/assetLibrary")
	if err != nil {
		return "", fmt.Errorf("find Asset Library of app %s: %w", appID, err)
	}
	var library struct {
		Data struct{ ID, Type string } `json:"data"`
	}
	if err := json.Unmarshal(raw, &library); err != nil {
		return "", fmt.Errorf("invalid Asset Library response: %w", err)
	}
	if !resourceIDPattern.MatchString(library.Data.ID) || library.Data.Type != "appAssetLibraries" {
		return "", errors.New("invalid Asset Library response")
	}
	return library.Data.ID, nil
}

func relatedResourceID(ctx context.Context, d *shared.Deps, client *asc.Client, path, relationship string) (string, error) {
	raw, err := getLibraryResource(ctx, d, client, path)
	if err != nil {
		return "", err
	}
	return relatedID(raw, relationship)
}

func relatedID(raw []byte, relationship string) (string, error) {
	var resource struct {
		Data struct {
			Relationships map[string]struct {
				Data struct{ ID string } `json:"data"`
			} `json:"relationships"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resource); err != nil {
		return "", fmt.Errorf("invalid response: %w", err)
	}
	id := resource.Data.Relationships[relationship].Data.ID
	if id == "" {
		return "", fmt.Errorf("response has no %s relationship", relationship)
	}
	return id, nil
}

func getLibraryResource(ctx context.Context, d *shared.Deps, client *asc.Client, path string) ([]byte, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	return client.RawRequest(requestCtx, "GET", path, nil)
}

func existingGroupPlacements(ctx context.Context, d *shared.Deps, client *asc.Client, localizationID, placementType, group string) ([]string, error) {
	query := url.Values{"filter[placementType]": {placementType}, "filter[placementGroup]": {group}, "sort": {"placementGroupPosition"}, "limit": {"200"}}
	raw, err := client.RawPaginatedGET(ctx, "/v1/"+localizationResource+"/"+url.PathEscape(localizationID)+"/placements?"+query.Encode(), d.Timeout)
	if err != nil {
		return nil, fmt.Errorf("list existing placements: %w", err)
	}
	var response struct {
		Data []struct{ ID string } `json:"data"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, fmt.Errorf("list existing placements: invalid response: %w", err)
	}
	ids := make([]string, len(response.Data))
	for i, item := range response.Data {
		ids[i] = item.ID
	}
	return ids, nil
}

// resolvePlacementGroup reads the group from Apple's reference data, because
// Apple publishes no naming rule for group IDs and adds families without an API
// version change. It returns the group and its placement limit.
func resolvePlacementGroup(d *shared.Deps, reference []byte, upload LocalizationUpload) (string, int, error) {
	var envelope struct {
		Data []struct {
			Attributes struct {
				Features []struct {
					FeatureID         string `json:"featureId"`
					PlacementPolicies []struct {
						PlacementType string `json:"placementType"`
						GroupLimits   []struct {
							GroupIDs []string `json:"groupIds"`
							MaxCount int      `json:"maxCount"`
						} `json:"groupLimits"`
					} `json:"placementPolicies"`
				} `json:"features"`
				Groups []struct {
					ID           string `json:"placementProfileGroupId"`
					Platform     string `json:"platform"`
					DisplayClass string `json:"displayClassId"`
				} `json:"placementProfileGroups"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(reference, &envelope); err != nil {
		return "", 0, fmt.Errorf("invalid asset reference data: %w", err)
	}
	limits := map[string]int{}
	profile, hasProfile := asc.AssetLibraryProfileForSlot(upload.Slot)
	matches := []string{}
	for _, datum := range envelope.Data {
		for _, feature := range datum.Attributes.Features {
			if feature.FeatureID != "APP_STORE_VERSIONS" {
				continue
			}
			for _, policy := range feature.PlacementPolicies {
				if policy.PlacementType != upload.PlacementType {
					continue
				}
				for _, limit := range policy.GroupLimits {
					for _, id := range limit.GroupIDs {
						limits[id] = limit.MaxCount
					}
				}
			}
		}
		for _, group := range datum.Attributes.Groups {
			if hasProfile && group.DisplayClass == profile.DisplayClass && group.Platform == profile.Platform {
				if _, offered := limits[group.ID]; offered {
					matches = append(matches, group.ID)
				}
			}
		}
	}
	offered := make([]string, 0, len(limits))
	for id := range limits {
		offered = append(offered, id)
	}
	slices.Sort(offered)
	if upload.PlacementGroup != "" {
		maxCount, ok := limits[upload.PlacementGroup]
		if !ok {
			return "", 0, d.InvalidUsageErrorf("placement group %q is not offered for %s on App Store versions; offered groups: %s", upload.PlacementGroup, upload.PlacementType, strings.Join(offered, ", "))
		}
		return upload.PlacementGroup, maxCount, nil
	}
	if len(matches) != 1 {
		return "", 0, d.InvalidUsageErrorf("%d placement groups match %s for %s; choose one with --placement-group from: %s", len(matches), upload.Slot, upload.PlacementType, strings.Join(offered, ", "))
	}
	return matches[0], limits[matches[0]], nil
}
