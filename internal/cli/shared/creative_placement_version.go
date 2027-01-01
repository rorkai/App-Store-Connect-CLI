package shared

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// placementListConcurrency bounds how many localizations are read at once.
const placementListConcurrency = 4

var placementVersionFlagNames = []string{"app", "version", "version-id", "platform", "locale"}

// placementVersion selects a whole App Store version for a placement list.
type placementVersion struct {
	app, version, versionID, platform, locale string
}

// placementLocale is a --locale flag that refuses a second value.
type placementLocale struct {
	target *string
	set    bool
}

func (l *placementLocale) String() string {
	if l.target == nil {
		return ""
	}
	return *l.target
}

func (l *placementLocale) Set(value string) error {
	if l.set {
		return errors.New("--locale accepts exactly one locale; omit it to list every localization of the version")
	}
	*l.target, l.set = value, true
	return nil
}

func bindPlacementVersion(fs *flag.FlagSet) *placementVersion {
	v := &placementVersion{}
	fs.StringVar(&v.app, "app", "", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID env), with --version or --version-id")
	fs.StringVar(&v.version, "version", "", "App Store version string or ID: list every localization of the version (strings require --app or ASC_APP_ID)")
	fs.Var(&resourceIDValue{target: &v.versionID, resourceType: "appStoreVersions"}, "version-id", "App Store version ID: list every localization of the version")
	fs.StringVar(&v.platform, "platform", "", "Platform of the version: IOS, MAC_OS, TV_OS, VISION_OS (defaults to IOS with version strings; with version IDs requires --app or ASC_APP_ID)")
	fs.Var(&placementLocale{target: &v.locale}, "locale", "List only this locale of the version")
	return v
}

// validate checks the flags before any request and normalizes their values.
func (v *placementVersion) validate(d *Deps, command string) error {
	v.version, v.versionID = strings.TrimSpace(v.version), strings.TrimSpace(v.versionID)
	if v.version != "" && v.versionID != "" {
		return WithDiagnostic(d.InvalidUsageErrorf("%s: --version and --version-id are mutually exclusive", command), DiagnosticConflictingInput, "--version-id")
	}
	if v.version != "" && !IsAppStoreVersionString(v.version) {
		id, err := ResourceIDFromValue(v.version, "appStoreVersions")
		if err != nil {
			return d.UsageErr(fmt.Errorf("%s: --version: %w", command, err))
		}
		v.version, v.versionID = "", id
	}
	hasApp := strings.TrimSpace(d.ResolveAppSelector(v.app).Value) != ""
	switch {
	case v.version == "" && v.versionID == "":
		return d.MissingUsageError(command + ": --version or --version-id is required with --app, --platform, or --locale")
	case v.version != "" && !hasApp:
		return WithDiagnostic(d.MissingUsageError(command+": --app is required with --version (or set ASC_APP_ID)"), DiagnosticRequiredInputMissing, "--app")
	case v.platform != "" && !hasApp:
		return WithDiagnostic(d.MissingUsageError(command+": --platform with a version ID requires --app or ASC_APP_ID"), DiagnosticRequiredInputMissing, "--app")
	case v.versionID != "" && !placementLocalizationID.MatchString(v.versionID):
		return d.InvalidUsageError(command + ": the version ID must be a resource ID")
	}
	var err error
	if v.platform != "" {
		if v.platform, err = NormalizeAppStoreVersionPlatform(v.platform); err != nil {
			return d.UsageErr(fmt.Errorf("%s: %w", command, err))
		}
	} else if v.version != "" {
		v.platform = "IOS"
	}
	if v.locale != "" {
		if v.locale, err = CanonicalizeAppStoreLocalizationLocale(v.locale); err != nil {
			return d.UsageErr(fmt.Errorf("%s: --locale: %w", command, err))
		}
	}
	return nil
}

// list reads every placement page of the selected localizations.
func (v *placementVersion) list(ctx context.Context, d *Deps, client *asc.Client, query url.Values) (*asc.VersionPlacementsResult, error) {
	ctx = asc.WithNoRedirectReads(ctx)
	if err := v.resolve(ctx, d, client); err != nil {
		return nil, err
	}
	localizations, err := fetchAllVersionLocalizations(ctx, client, v.versionID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch version localizations: %w", err)
	}
	slices.SortStableFunc(localizations, func(a, b asc.Resource[asc.AppStoreVersionLocalizationAttributes]) int {
		return strings.Compare(a.Attributes.Locale, b.Attributes.Locale)
	})
	result := &asc.VersionPlacementsResult{VersionID: v.versionID}
	var available []string
	for _, item := range localizations {
		available = append(available, item.Attributes.Locale)
		if v.locale == "" || strings.EqualFold(item.Attributes.Locale, v.locale) {
			result.Localizations = append(result.Localizations, asc.LocalizationPlacements{Locale: item.Attributes.Locale, VersionLocalizationID: item.ID})
		}
	}
	switch {
	case len(available) == 0:
		return nil, WithDiagnostic(NewValidationError(fmt.Errorf("version %s has no localizations", v.versionID)), DiagnosticResourceNotFound, "")
	case len(result.Localizations) == 0:
		return nil, WithDiagnostic(NewValidationError(fmt.Errorf("version %s has no %s localization; available locales: %s", v.versionID, v.locale, strings.Join(available, ", "))), DiagnosticResourceNotFound, "--locale")
	}

	errs := make([]error, len(result.Localizations))
	slots := make(chan struct{}, placementListConcurrency)
	var failed atomic.Bool
	var wg sync.WaitGroup
	for i := range result.Localizations {
		slots <- struct{}{}
		if failed.Load() {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if errs[i] = readLocalizationPlacements(ctx, d, client, &result.Localizations[i], query); errs[i] != nil {
				failed.Store(true)
				errs[i] = fmt.Errorf("locale %s: %w", result.Localizations[i].Locale, errs[i])
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// resolve sets versionID and checks that the version belongs to a given app.
func (v *placementVersion) resolve(ctx context.Context, d *Deps, client *asc.Client) error {
	if v.version == "" && v.platform == "" && strings.TrimSpace(v.app) == "" {
		return nil
	}
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	appSelector := d.ResolveAppSelector(v.app)
	if v.versionID != "" {
		_, _, err := ResolveAppStoreVersionForRead(requestCtx, client, appSelector, v.versionID, v.platform)
		return err
	}
	appID, err := ResolveScopedAppID(requestCtx, client, appSelector)
	if err != nil {
		return err
	}
	v.versionID, _, err = ResolveAppStoreVersionIDAndStateForReadWithFlag(requestCtx, client, appID, v.version, v.platform, "--version-id", VersionAndPlatformRetryCommand)
	return err
}

func readLocalizationPlacements(ctx context.Context, d *Deps, client *asc.Client, into *asc.LocalizationPlacements, query url.Values) error {
	raw, err := client.RawPaginatedGET(ctx, "/v1/appStoreVersionLocalizations/"+url.PathEscape(into.VersionLocalizationID)+"/placements?"+query.Encode(), d.Timeout)
	if err != nil {
		return err
	}
	if _, _, err := asc.CreativePlacementRows(raw); err != nil {
		return err
	}
	var response struct {
		Data     []json.RawMessage `json:"data"`
		Included []json.RawMessage `json:"included"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return fmt.Errorf("placements: invalid response: %w", err)
	}
	into.Placements, into.Included = response.Data, response.Included
	return nil
}
