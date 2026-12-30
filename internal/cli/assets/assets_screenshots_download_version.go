package assets

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const screenshotDownloadAppHint shared.JSONHint = "Pass --app with the app ID, bundle ID, or exact app name, or set ASC_APP_ID, together with --version. A version ID needs no app."

// screenshotDownloadPlacement is an Asset Library placement on a downloaded
// localization whose image is in none of the localization's screenshot sets.
type screenshotDownloadPlacement struct {
	Locale         string `json:"locale"`
	PlacementID    string `json:"placementId"`
	PlacementType  string `json:"placementType,omitempty"`
	PlacementGroup string `json:"placementGroup,omitempty"`
	State          string `json:"state,omitempty"`
	ImageID        string `json:"imageId"`
}

type screenshotVersionDownloadOptions struct {
	App, Version, VersionID, Platform, Locales, DeviceTypes string
}

func (o screenshotVersionDownloadOptions) requested() bool {
	return cmp.Or(strings.TrimSpace(o.App), strings.TrimSpace(o.Version), strings.TrimSpace(o.VersionID),
		strings.TrimSpace(o.Platform), strings.TrimSpace(o.Locales), strings.TrimSpace(o.DeviceTypes)) != ""
}

type screenshotVersionDownload struct {
	appSelector                  shared.AppSelector
	version, versionID, platform string
	locales, displayTypes        []string
	rawVersion                   string
}

// parse checks the flags before anything is read or written.
func (o screenshotVersionDownloadOptions) parse(d *shared.Deps) (screenshotVersionDownload, error) {
	request := screenshotVersionDownload{appSelector: d.ResolveAppSelector(o.App), rawVersion: o.Version}
	var err error
	request.version, request.versionID, err = selectMediaVersion(d, strings.TrimSpace(request.appSelector.Value), strings.TrimSpace(o.Version), strings.TrimSpace(o.VersionID), false, screenshotDownloadAppHint)
	if err != nil {
		return request, err
	}
	if request.platform, err = resolveAppScopedScreenshotPlatform(request.version, o.Platform); err != nil {
		return request, d.UsageErr(err)
	}
	if request.locales, err = screenshotValidateLocales(d, o.Locales); err != nil {
		return request, err
	}
	if types := shared.SplitUniqueCSV(o.DeviceTypes); len(types) > 0 {
		if request.displayTypes, err = NormalizeScreenshotPlanDeviceTypes(types); err != nil {
			return request, screenshotUsageError(d, err.Error(), shared.DiagnosticInvalidInput, "--device-type")
		}
	}
	return request, nil
}

type screenshotDownloadLocale struct {
	locale, localizationID string
	sets                   []asc.AppScreenshotSetWithScreenshots
	placements             []screenshotDownloadPlacement
	placementsErr          error
}

// collectVersionScreenshots lists the screenshots of every selected
// localization into result, laid out as DEVICE_TYPE/LOCALE/NN_name, so each
// device folder is a --path that asc screenshots upload --app reads back.
func collectVersionScreenshots(ctx context.Context, d *shared.Deps, client *asc.Client, request screenshotVersionDownload, outputDir string, result *screenshotDownloadResult) (error, error) {
	ctx = asc.WithNoRedirectReads(ctx)
	requestCtx, cancel := d.Timeout(ctx)
	target, err := resolveMediaVersion(requestCtx, client, request.appSelector, "", request.version, request.versionID, request.platform, shared.VersionAndPlatformRetryCommand)
	cancel()
	if err != nil {
		return nil, screenshotVersionSelectorError(err, request.rawVersion)
	}
	result.AppID, result.VersionID, result.Version, result.Platform = target.AppID, target.ID, target.Version, target.Platform

	localizations, err := fetchAllScreenshotVersionLocalizations(ctx, client, target.ID, d.Timeout)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch version localizations: %w", err)
	}
	if len(localizations) == 0 {
		return nil, shared.WithDiagnostic(shared.NewValidationError(screenshotVersionWithoutLocalizationsError(target.ID)), shared.DiagnosticResourceNotFound, "")
	}
	var locales []screenshotDownloadLocale
	for _, wanted := range request.locales {
		if !slices.ContainsFunc(localizations, func(item asc.Resource[asc.AppStoreVersionLocalizationAttributes]) bool {
			return strings.EqualFold(strings.TrimSpace(item.Attributes.Locale), wanted)
		}) {
			return nil, shared.WithDiagnostic(shared.NewValidationError(screenshotVersionLocalizationLocaleError(target.ID, wanted, localizations)), shared.DiagnosticResourceNotFound, "--locale")
		}
	}
	for _, item := range localizations {
		locale := strings.TrimSpace(item.Attributes.Locale)
		if len(request.locales) == 0 || slices.ContainsFunc(request.locales, func(wanted string) bool { return strings.EqualFold(wanted, locale) }) {
			locales = append(locales, screenshotDownloadLocale{locale: locale, localizationID: strings.TrimSpace(item.ID)})
		}
	}
	slices.SortStableFunc(locales, func(a, b screenshotDownloadLocale) int { return strings.Compare(a.locale, b.locale) })

	if err := readScreenshotDownloadLocales(ctx, d, client, locales); err != nil {
		return nil, err
	}

	var failureCause error
	positions := map[string]int{}
	for _, locale := range locales {
		for _, set := range locale.sets {
			displayType := strings.TrimSpace(set.Set.Attributes.ScreenshotDisplayType)
			if len(request.displayTypes) > 0 && !slices.Contains(request.displayTypes, displayType) {
				continue
			}
			dir := filepath.Join(
				cmp.Or(shared.SanitizePathSegment(displayType), "unknown"),
				cmp.Or(shared.SanitizePathSegment(locale.locale), shared.SanitizePathSegment(locale.localizationID), "unknown"),
			)
			for _, shot := range set.Screenshots {
				positions[dir]++
				item := screenshotDownloadItem{
					Locale:      locale.locale,
					ID:          strings.TrimSpace(shot.ID),
					DisplayType: displayType,
					FileName:    strings.TrimSpace(shot.Attributes.FileName),
				}
				shot.Attributes.FileName = versionScreenshotFileName(positions[dir], shot.Attributes.FileName)
				item.relPath = filepath.Join(dir, shot.Attributes.FileName)
				item.OutputPath = filepath.Join(outputDir, item.relPath)
				if err := result.addScreenshot(ctx, d, client, shot, item); err != nil {
					failureCause = cmp.Or(failureCause, err)
				}
			}
		}
		result.SkippedPlacements = append(result.SkippedPlacements, locale.placements...)
		if locale.placementsErr != nil {
			result.PlacementsNotChecked = append(result.PlacementsNotChecked, locale.locale)
			fmt.Fprintf(d.IO.ErrOut, "Warning: screenshots download: could not check %s for Asset Library placements outside its screenshot sets: %s\n", shared.SanitizeTerminal(locale.locale), shared.SanitizeTerminal(locale.placementsErr.Error()))
		}
	}
	if count := len(result.SkippedPlacements); count > 0 {
		fmt.Fprintf(d.IO.ErrOut, "Warning: screenshots download: skipped %d Asset Library placement(s) whose image is in no screenshot set; they are listed in the result\n", count)
	}
	if len(result.Items) == 0 {
		fmt.Fprintln(d.IO.ErrOut, "Note: the selected localizations have no matching screenshots.")
	}
	return failureCause, nil
}

// readScreenshotDownloadLocales reads the sets, with their screenshots, and the
// Asset Library placements of each localization, a few localizations at a time.
func readScreenshotDownloadLocales(ctx context.Context, d *shared.Deps, client *asc.Client, locales []screenshotDownloadLocale) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	slots := make(chan struct{}, screenshotDownloadConcurrency)
	var wg sync.WaitGroup
	for i := range locales {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			locale := &locales[i]
			list, err := fetchScreenshotList(ctx, client, locale.localizationID, d.Timeout)
			if err != nil {
				cancel(fmt.Errorf("locale %s: %w", locale.locale, err))
				return
			}
			locale.sets = list.Sets
			slices.SortStableFunc(locale.sets, func(a, b asc.AppScreenshotSetWithScreenshots) int {
				return cmp.Or(strings.Compare(a.Set.Attributes.ScreenshotDisplayType, b.Set.Attributes.ScreenshotDisplayType), strings.Compare(a.Set.ID, b.Set.ID))
			})
			locale.placements, locale.placementsErr = placementsOutsideScreenshotSets(ctx, d, client, *locale)
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

// placementsOutsideScreenshotSets lists the screenshot placements whose image
// has no screenshot with the same ID in the localization's sets.
func placementsOutsideScreenshotSets(ctx context.Context, d *shared.Deps, client *asc.Client, locale screenshotDownloadLocale) ([]screenshotDownloadPlacement, error) {
	query := url.Values{
		"filter[placementType]":         {"APP_SCREENSHOT,IMESSAGE_APP_SCREENSHOT"},
		"include":                       {"image"},
		"fields[appAssetLibraryImages]": {"state"},
		"limit":                         {"200"},
	}
	raw, err := client.RawPaginatedGET(ctx, "/v1/appStoreVersionLocalizations/"+url.PathEscape(locale.localizationID)+"/placements?"+query.Encode(), d.Timeout)
	if err != nil {
		return nil, err
	}
	var response asc.Response[struct {
		PlacementType  string `json:"placementType"`
		PlacementGroup string `json:"placementGroup"`
		State          string `json:"state"`
	}]
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, fmt.Errorf("parse placements: %w", err)
	}
	inSets := map[string]bool{}
	for _, set := range locale.sets {
		for _, shot := range set.Screenshots {
			inSets[shot.ID] = true
		}
	}
	var outside []screenshotDownloadPlacement
	for _, placement := range response.Data {
		var relationships struct {
			Image struct {
				Data asc.ResourceData `json:"data"`
			} `json:"image"`
		}
		if json.Unmarshal(placement.Relationships, &relationships) != nil || relationships.Image.Data.ID == "" {
			return nil, errors.New("App Store Connect did not say which image a placement uses")
		}
		if inSets[relationships.Image.Data.ID] {
			continue
		}
		outside = append(outside, screenshotDownloadPlacement{
			Locale: locale.locale, PlacementID: placement.ID, ImageID: relationships.Image.Data.ID,
			PlacementType: placement.Attributes.PlacementType, PlacementGroup: placement.Attributes.PlacementGroup, State: placement.Attributes.State,
		})
	}
	return outside, nil
}

// versionScreenshotFileName puts the screenshot's position first, so uploads
// keep the order and equal names stay apart. A name that already starts with
// its position keeps it, so repeated round trips do not grow the name.
func versionScreenshotFileName(position int, fileName string) string {
	prefix := fmt.Sprintf("%02d_", position)
	name := prefix + strings.TrimPrefix(cmp.Or(sanitizeBaseFileName(fileName), "screenshot"), prefix)
	if !isSupportedScreenshotUploadFile(name) {
		name += ".png"
	}
	return name
}
