package migrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/assets"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// migrateRequestContext bounds a single outbound request. It derives from the
// command context rather than the caller's context so a multi-locale operation is
// not capped by one shared request deadline.
func migrateRequestContext(ctx context.Context, d *shared.Deps) (context.Context, context.CancelFunc) {
	return d.Timeout(shared.ContextWithoutTimeout(ctx))
}

// migrateUploadContext gives one asset upload the asset upload budget, which a
// request deadline in the parent chain would otherwise truncate.
func migrateUploadContext(ctx context.Context, d *shared.Deps) (context.Context, context.CancelFunc) {
	return assets.ContextWithAssetUploadTimeoutWith(shared.ContextWithoutTimeout(ctx), d)
}

func resolveAppID(ctx context.Context, d *shared.Deps, client *asc.Client, appFlag string, config DeliverfileConfig) (string, error) {
	if strings.TrimSpace(appFlag) != "" {
		return strings.TrimSpace(appFlag), nil
	}
	if strings.TrimSpace(config.AppIdentifier) != "" {
		if shared.IsNumericAppID(config.AppIdentifier) {
			return config.AppIdentifier, nil
		}
		if client == nil {
			return "", fmt.Errorf("deliverfile app_identifier requires API access to resolve app ID")
		}
		appID, err := shared.ResolveAppIDByExactBundleID(ctx, client, config.AppIdentifier)
		if err != nil {
			return "", fmt.Errorf("failed to resolve app identifier %q: %w", config.AppIdentifier, err)
		}
		return appID, nil
	}
	if appID := d.ResolveAppID(""); appID != "" {
		return appID, nil
	}
	return "", &shared.MissingFlagError{Flag: "--app", Message: "--app is required (or set ASC_APP_ID or provide Deliverfile app_identifier)"}
}

func resolveVersionID(ctx context.Context, client *asc.Client, versionFlag string, appID string, config DeliverfileConfig) (string, error) {
	if strings.TrimSpace(versionFlag) != "" {
		return strings.TrimSpace(versionFlag), nil
	}
	if strings.TrimSpace(config.AppVersion) == "" || strings.TrimSpace(config.Platform) == "" {
		return "", &shared.MissingFlagError{Flag: "--version-id", Message: "--version-id is required (or set Deliverfile app_version and platform)"}
	}
	if client == nil {
		return "", fmt.Errorf("deliverfile app_version requires API access to resolve version ID")
	}
	normalizedPlatform, err := normalizeDeliverfilePlatform(config.Platform)
	if err != nil {
		return "", err
	}
	if err := shared.RequireSingleFilterValue("Deliverfile app_version", config.AppVersion); err != nil {
		return "", shared.UsageErr(err)
	}
	return shared.ResolveAppStoreVersionID(ctx, client, appID, config.AppVersion, normalizedPlatform)
}

// verifyExplicitVersionOwnership proves that an operator-supplied --version-id
// belongs to the selected app before any version is mutated. Deliverfile
// resolution already scopes its lookup to the app, so only the explicit flag
// needs the extra round trip.
func verifyExplicitVersionOwnership(ctx context.Context, client *asc.Client, versionFlag, appID, versionID string) error {
	if strings.TrimSpace(versionFlag) == "" {
		return nil
	}
	if client == nil {
		return fmt.Errorf("--version-id requires API access to verify that it belongs to app %s", appID)
	}
	if _, err := shared.ResolveOwnedAppStoreVersionByID(ctx, client, appID, versionID, ""); err != nil {
		return err
	}
	return nil
}

// normalizeDeliverfilePlatform maps a Deliverfile platform value onto the App
// Store Connect platform enum. fastlane deliver's own option values (ios, osx,
// appletvos, xros) are accepted alongside the App Store Connect spellings, so a
// Deliverfile copied verbatim from a fastlane project resolves without edits.
func normalizeDeliverfilePlatform(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "ios":
		return "IOS", nil
	case "osx", "macos", "mac", "mac_os":
		return "MAC_OS", nil
	case "appletvos", "tvos", "tv_os":
		return "TV_OS", nil
	case "xros", "visionos", "vision_os":
		return "VISION_OS", nil
	default:
		return "", fmt.Errorf("unsupported Deliverfile platform %q", value)
	}
}

func collectLocales(localizations []FastlaneLocalization, appInfos []AppInfoFastlaneLocalization, screenshots []ScreenshotPlan) []string {
	localeSet := make(map[string]struct{})
	for _, loc := range localizations {
		if loc.Locale != "" {
			localeSet[loc.Locale] = struct{}{}
		}
	}
	for _, loc := range appInfos {
		if loc.Locale != "" {
			localeSet[loc.Locale] = struct{}{}
		}
	}
	for _, shot := range screenshots {
		if shot.Locale != "" {
			localeSet[shot.Locale] = struct{}{}
		}
	}
	locales := make([]string, 0, len(localeSet))
	for locale := range localeSet {
		locales = append(locales, locale)
	}
	sort.Strings(locales)
	return locales
}

func buildMetadataFilePlans(localizations []FastlaneLocalization) []LocalizationFilePlan {
	plans := make([]LocalizationFilePlan, 0, len(localizations))
	for _, loc := range localizations {
		files := versionLocalizationFiles(loc)
		if len(files) == 0 {
			continue
		}
		plans = append(plans, LocalizationFilePlan{
			Locale: loc.Locale,
			Files:  files,
		})
	}
	sort.Slice(plans, func(i, j int) bool {
		return plans[i].Locale < plans[j].Locale
	})
	return plans
}

func buildAppInfoFilePlans(localizations []AppInfoFastlaneLocalization) []LocalizationFilePlan {
	plans := make([]LocalizationFilePlan, 0, len(localizations))
	for _, loc := range localizations {
		files := appInfoLocalizationFiles(loc)
		if len(files) == 0 {
			continue
		}
		plans = append(plans, LocalizationFilePlan{
			Locale: loc.Locale,
			Files:  files,
		})
	}
	sort.Slice(plans, func(i, j int) bool {
		return plans[i].Locale < plans[j].Locale
	})
	return plans
}

type preparedVersionLocalization struct {
	localization FastlaneLocalization
	attributes   asc.AppStoreVersionLocalizationAttributes
}

type preparedAppInfoLocalization struct {
	localization   AppInfoFastlaneLocalization
	attributes     asc.AppInfoLocalizationAttributes
	localizationID string
}

type appInfoLocalizationPlan struct {
	appInfoID     string
	localizations []preparedAppInfoLocalization
}

func prepareVersionLocalizations(localizations []FastlaneLocalization) ([]preparedVersionLocalization, error) {
	prepared := make([]preparedVersionLocalization, 0, len(localizations))
	for _, loc := range localizations {
		attrs := asc.AppStoreVersionLocalizationAttributes{
			Locale:          loc.Locale,
			Description:     loc.Description,
			Keywords:        loc.Keywords,
			WhatsNew:        loc.WhatsNew,
			PromotionalText: loc.PromotionalText,
			SupportURL:      loc.SupportURL,
			MarketingURL:    loc.MarketingURL,
		}
		if err := shared.ValidateVersionLocalizationAttributes(attrs); err != nil {
			return nil, fmt.Errorf("migrate import: locale %q: %w", loc.Locale, err)
		}
		prepared = append(prepared, preparedVersionLocalization{
			localization: loc,
			attributes:   attrs,
		})
	}
	return prepared, nil
}

func validateVersionLocalizationCreateLocales(localizations []preparedVersionLocalization, localeToID map[string]string) error {
	for _, prepared := range localizations {
		locale := prepared.localization.Locale
		if err := validateLocalizationCreateTarget(locale, localeToID[locale]); err != nil {
			return err
		}
	}
	return nil
}

func validateScreenshotLocalizationCreateLocales(screenshots []ScreenshotPlan, localeToID map[string]string) error {
	for _, screenshot := range screenshots {
		if err := validateLocalizationCreateTarget(screenshot.Locale, localeToID[screenshot.Locale]); err != nil {
			return err
		}
	}
	return nil
}

func validateLocalizationCreateTarget(locale, localizationID string) error {
	if localizationID != "" {
		return nil
	}
	if _, err := shared.CanonicalizeAppStoreLocalizationLocale(locale); err != nil {
		return fmt.Errorf("migrate import: locale %q: %w", locale, err)
	}
	return nil
}

// validateCreateTargetLocales applies the locale half of the apply-time create
// preflight to every discovered locale. It is what a dry run can check without
// the remote localization list, and it reports the same error --confirm would.
func validateCreateTargetLocales(localizations []preparedVersionLocalization, appInfos []preparedAppInfoLocalization, screenshots []ScreenshotPlan) error {
	locales := make([]string, 0, len(localizations)+len(appInfos)+len(screenshots))
	for _, prepared := range localizations {
		locales = append(locales, prepared.localization.Locale)
	}
	for _, prepared := range appInfos {
		locales = append(locales, prepared.localization.Locale)
	}
	for _, screenshot := range screenshots {
		locales = append(locales, screenshot.Locale)
	}
	seen := make(map[string]struct{}, len(locales))
	for _, locale := range locales {
		if _, ok := seen[locale]; ok {
			continue
		}
		seen[locale] = struct{}{}
		if err := validateLocalizationCreateTarget(locale, ""); err != nil {
			return err
		}
	}
	return nil
}

// localeCreateIssue reports the locale rejection migrate import performs when a
// localization has to be created, so validate and import agree.
func localeCreateIssue(locale string) *ValidationIssue {
	if _, err := shared.CanonicalizeAppStoreLocalizationLocale(locale); err != nil {
		return &ValidationIssue{
			Locale:   locale,
			Field:    "locale",
			Severity: "error",
			Message:  err.Error(),
		}
	}
	return nil
}

func prepareAppInfoLocalizationAttributes(localizations []AppInfoFastlaneLocalization) ([]preparedAppInfoLocalization, error) {
	prepared := make([]preparedAppInfoLocalization, 0, len(localizations))
	for _, loc := range localizations {
		attrs := asc.AppInfoLocalizationAttributes{
			Locale:           loc.Locale,
			Name:             loc.Name,
			Subtitle:         loc.Subtitle,
			PrivacyPolicyURL: loc.PrivacyURL,
		}
		if err := shared.ValidateAppInfoLocalizationAttributes(attrs); err != nil {
			return nil, fmt.Errorf("migrate import: locale %q: %w", loc.Locale, err)
		}
		prepared = append(prepared, preparedAppInfoLocalization{
			localization: loc,
			attributes:   attrs,
		})
	}
	return prepared, nil
}

func uploadVersionLocalizations(ctx context.Context, d *shared.Deps, client *asc.Client, versionID string, localizations []preparedVersionLocalization, localeToID map[string]string, submitOpts shared.SubmitReadinessOptions) ([]LocalizationUploadItem, []shared.SubmitReadinessCreateWarning, error) {
	results := make([]LocalizationUploadItem, 0, len(localizations))
	warnings := make([]shared.SubmitReadinessCreateWarning, 0, len(localizations))
	for _, prepared := range localizations {
		loc := prepared.localization
		attrs := prepared.attributes
		action := "create"
		localizationID := localeToID[loc.Locale]
		if localizationID != "" {
			action = "update"
			requestCtx, cancel := migrateRequestContext(ctx, d)
			_, err := client.UpdateAppStoreVersionLocalization(requestCtx, localizationID, attrs.UpdateAttributes())
			cancel()
			if err != nil {
				// Report what already landed in App Store Connect; the caller
				// prints it before failing.
				return results, shared.NormalizeSubmitReadinessCreateWarnings(warnings), fmt.Errorf("migrate import: failed to update %s: %w", loc.Locale, err)
			}
		} else {
			requestCtx, cancel := migrateRequestContext(ctx, d)
			resp, err := client.CreateAppStoreVersionLocalization(requestCtx, versionID, attrs.CreateAttributes())
			cancel()
			if err != nil {
				return results, shared.NormalizeSubmitReadinessCreateWarnings(warnings), fmt.Errorf("migrate import: failed to create %s: %w", loc.Locale, err)
			}
			localizationID = resp.Data.ID
			localeToID[loc.Locale] = localizationID
			if warning, ok := shared.SubmitReadinessCreateWarningForLocaleWithOptions(loc.Locale, attrs, shared.SubmitReadinessCreateModeApplied, submitOpts); ok {
				warnings = append(warnings, warning)
			}
		}

		results = append(results, LocalizationUploadItem{
			Locale:         loc.Locale,
			Fields:         countNonEmptyFields(loc),
			Action:         action,
			LocalizationID: localizationID,
		})
	}
	return results, shared.NormalizeSubmitReadinessCreateWarnings(warnings), nil
}

func prepareAppInfoLocalizations(ctx context.Context, d *shared.Deps, client *asc.Client, appID string, localizations []preparedAppInfoLocalization, defaults *ImportMetadataDefaults) (appInfoLocalizationPlan, error) {
	var template *preparedAppInfoLocalization
	if defaults != nil && defaults.AppInfo != nil {
		template = &defaults.appInfo
	}
	if len(localizations) == 0 && template == nil {
		return appInfoLocalizationPlan{}, nil
	}
	appInfos, err := client.GetAppInfos(ctx, appID)
	if err != nil {
		return appInfoLocalizationPlan{}, fmt.Errorf("migrate import: failed to get app info: %w", err)
	}
	if appInfos == nil {
		return appInfoLocalizationPlan{}, fmt.Errorf("migrate import: empty app info response")
	}
	pageHasNext := strings.TrimSpace(appInfos.Links.Next) != ""
	if pageHasNext {
		return appInfoLocalizationPlan{}, shared.MarkAmbiguousSelectionSample(shared.AmbiguousAppInfoError(appID, "", asc.AppInfoCandidates(appInfos.Data)))
	}
	if len(appInfos.Data) == 0 {
		return appInfoLocalizationPlan{}, fmt.Errorf("migrate import: no app info found for app")
	}
	appInfoID := shared.SelectBestAppInfoID(appInfos)
	if strings.TrimSpace(appInfoID) == "" {
		return appInfoLocalizationPlan{}, fmt.Errorf("migrate import: failed to select app info for app")
	}

	existingAppInfoLocs, err := fetchAppInfoLocalizationsForPlan(ctx, d, client, appInfoID)
	if err != nil {
		return appInfoLocalizationPlan{}, fmt.Errorf("migrate import: failed to fetch app info localizations: %w", err)
	}
	appInfoLocaleToID := make(map[string]string)
	for _, loc := range existingAppInfoLocs {
		appInfoLocaleToID[loc.Attributes.Locale] = loc.ID
	}

	if template != nil {
		for _, remote := range existingAppInfoLocs {
			locale := remote.Attributes.Locale
			if locale == "" || slices.ContainsFunc(localizations, func(item preparedAppInfoLocalization) bool { return item.localization.Locale == locale }) {
				continue
			}
			value := *template
			value.localization.Locale = locale
			value.localization.defaultFiles = appInfoLocalizationFiles(template.localization)
			value.attributes.Locale = locale
			localizations = append(localizations, value)
		}
	}

	plan := appInfoLocalizationPlan{
		appInfoID:     appInfoID,
		localizations: make([]preparedAppInfoLocalization, 0, len(localizations)),
	}
	for _, prepared := range localizations {
		loc := prepared.localization
		attrs := prepared.attributes
		localizationID := appInfoLocaleToID[loc.Locale]
		if err := validateLocalizationCreateTarget(loc.Locale, localizationID); err != nil {
			return appInfoLocalizationPlan{}, err
		}
		if localizationID == "" {
			if strings.TrimSpace(attrs.Name) == "" {
				return appInfoLocalizationPlan{}, fmt.Errorf("migrate import: locale %q: name is %w when creating app info localization", loc.Locale, inputerror.ErrRequired)
			}
		}
		prepared.localizationID = localizationID
		plan.localizations = append(plan.localizations, prepared)
	}
	return plan, nil
}

func fetchAppInfoLocalizationsForPlan(ctx context.Context, d *shared.Deps, client *asc.Client, appInfoID string) ([]asc.Resource[asc.AppInfoLocalizationAttributes], error) {
	requestCtx, cancel := migrateRequestContext(ctx, d)
	firstPage, err := client.GetAppInfoLocalizations(requestCtx, appInfoID, asc.Limit[asc.AppInfoLocalizationsOption](200))
	cancel()
	if err != nil {
		return nil, err
	}
	if firstPage == nil {
		return nil, fmt.Errorf("empty app info localizations response")
	}

	paginated, err := asc.PaginateAll(ctx, firstPage, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		requestCtx, cancel := migrateRequestContext(pageCtx, d)
		nextPage, err := client.GetAppInfoLocalizations(requestCtx, appInfoID, asc.NextURL[asc.AppInfoLocalizationsOption](nextURL))
		cancel()
		if err != nil {
			return nil, err
		}
		if nextPage == nil {
			return nil, fmt.Errorf("empty app info localizations response")
		}
		return nextPage, nil
	})
	if err != nil {
		return nil, err
	}
	allPages, ok := paginated.(*asc.AppInfoLocalizationsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected app info localization pagination response type")
	}
	return allPages.Data, nil
}

func fetchVersionLocalizationsForPlan(ctx context.Context, d *shared.Deps, client *asc.Client, versionID string) ([]asc.Resource[asc.AppStoreVersionLocalizationAttributes], error) {
	requestCtx, cancel := migrateRequestContext(ctx, d)
	firstPage, err := client.GetAppStoreVersionLocalizations(requestCtx, versionID, asc.Limit[asc.AppStoreVersionLocalizationsOption](200))
	cancel()
	if err != nil {
		return nil, err
	}
	if firstPage == nil {
		return nil, fmt.Errorf("empty version localizations response")
	}

	paginated, err := asc.PaginateAll(ctx, firstPage, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		requestCtx, cancel := migrateRequestContext(pageCtx, d)
		nextPage, err := client.GetAppStoreVersionLocalizations(requestCtx, versionID, asc.NextURL[asc.AppStoreVersionLocalizationsOption](nextURL))
		cancel()
		if err != nil {
			return nil, err
		}
		if nextPage == nil {
			return nil, fmt.Errorf("empty version localizations response")
		}
		return nextPage, nil
	})
	if err != nil {
		return nil, err
	}
	allPages, ok := paginated.(*asc.AppStoreVersionLocalizationsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected version localization pagination response type")
	}
	return allPages.Data, nil
}

// adoptAppInfoLocalizations fills in the app info localizations App Store
// Connect added by itself when this import created the version localization, so
// they are updated instead of created a second time.
func adoptAppInfoLocalizations(ctx context.Context, d *shared.Deps, client *asc.Client, plan appInfoLocalizationPlan, versionUploads []LocalizationUploadItem) error {
	addedByVersion := func(item preparedAppInfoLocalization) bool {
		return item.localizationID == "" && slices.ContainsFunc(versionUploads, func(upload LocalizationUploadItem) bool {
			return upload.Action == "create" && upload.Locale == item.localization.Locale
		})
	}
	if !slices.ContainsFunc(plan.localizations, addedByVersion) {
		return nil
	}
	remote, err := fetchAppInfoLocalizationsForPlan(ctx, d, client, plan.appInfoID)
	if err != nil {
		return fmt.Errorf("migrate import: failed to fetch app info localizations after creating version localizations: %w", err)
	}
	for i := range plan.localizations {
		item := &plan.localizations[i]
		if !addedByVersion(*item) {
			continue
		}
		for _, loc := range remote {
			if loc.Attributes.Locale == item.localization.Locale {
				item.localizationID = loc.ID
			}
		}
	}
	return nil
}

func uploadAppInfoLocalizations(ctx context.Context, d *shared.Deps, client *asc.Client, plan appInfoLocalizationPlan) ([]LocalizationUploadItem, error) {
	results := make([]LocalizationUploadItem, 0, len(plan.localizations))
	for _, prepared := range plan.localizations {
		loc := prepared.localization
		action := "create"
		localizationID := prepared.localizationID
		if localizationID != "" {
			action = "update"
			requestCtx, cancel := migrateRequestContext(ctx, d)
			_, err := client.UpdateAppInfoLocalization(requestCtx, localizationID, prepared.attributes.UpdateAttributes())
			cancel()
			if err != nil {
				return results, fmt.Errorf("migrate import: failed to update app info %s: %w", loc.Locale, err)
			}
		} else {
			requestCtx, cancel := migrateRequestContext(ctx, d)
			resp, err := client.CreateAppInfoLocalization(requestCtx, plan.appInfoID, prepared.attributes.CreateAttributes())
			cancel()
			if err != nil {
				return results, fmt.Errorf("migrate import: failed to create app info %s: %w", loc.Locale, err)
			}
			localizationID = resp.Data.ID
		}

		results = append(results, LocalizationUploadItem{
			Locale:         loc.Locale,
			Fields:         countAppInfoFields(loc),
			Action:         action,
			LocalizationID: localizationID,
		})
	}

	return results, nil
}

func uploadReviewInformation(ctx context.Context, d *shared.Deps, client *asc.Client, versionID string, info *ReviewInformation) (*ReviewInfoResult, error) {
	if info == nil {
		return nil, nil
	}

	fetchCtx, fetchCancel := migrateRequestContext(ctx, d)
	existing, err := client.GetAppStoreReviewDetailForVersion(fetchCtx, versionID)
	fetchCancel()
	if err != nil {
		if !isNotFoundReviewDetail(err) {
			return nil, fmt.Errorf("migrate import: failed to fetch review information: %w", err)
		}
		createCtx, createCancel := migrateRequestContext(ctx, d)
		created, err := client.CreateAppStoreReviewDetail(createCtx, versionID, buildReviewDetailCreateAttributes(info))
		createCancel()
		if err != nil {
			return nil, fmt.Errorf("migrate import: failed to create review information: %w", err)
		}
		return &ReviewInfoResult{Action: migrateReviewInfoActionCreate, DetailID: created.Data.ID}, nil
	}

	if existing == nil || existing.Data.ID == "" {
		return nil, fmt.Errorf("migrate import: review information response missing ID")
	}
	if reviewInformationMatches(existing.Data.Attributes, info) {
		return &ReviewInfoResult{Action: migrateReviewInfoActionSkip, DetailID: existing.Data.ID}, nil
	}
	updateCtx, updateCancel := migrateRequestContext(ctx, d)
	_, err = client.UpdateAppStoreReviewDetail(updateCtx, existing.Data.ID, buildReviewDetailUpdateAttributes(info))
	updateCancel()
	if err != nil {
		return nil, fmt.Errorf("migrate import: failed to update review information: %w", err)
	}
	return &ReviewInfoResult{Action: migrateReviewInfoActionUpdate, DetailID: existing.Data.ID}, nil
}

func uploadScreenshots(ctx context.Context, d *shared.Deps, client *asc.Client, versionID string, localeToID map[string]string, plans []ScreenshotPlan) (results []ScreenshotUploadResult, err error) {
	requestContext := func(ctx context.Context) (context.Context, context.CancelFunc) { return migrateRequestContext(ctx, d) }
	uploadContext := func(ctx context.Context) (context.Context, context.CancelFunc) { return migrateUploadContext(ctx, d) }
	if len(plans) == 0 {
		return nil, nil
	}

	plansByLocale := make(map[string][]ScreenshotPlan)
	for _, plan := range plans {
		plansByLocale[plan.Locale] = append(plansByLocale[plan.Locale], plan)
	}

	// A failure can leave a localization this stage created out of every result,
	// so name each unreported localization on stderr instead of leaving it
	// behind silently.
	var createdLocales []string
	defer func() {
		if err == nil {
			return
		}
		reportedLocales := make(map[string]struct{}, len(results))
		for _, result := range results {
			reportedLocales[result.Locale] = struct{}{}
		}
		unreportedLocales := make([]string, 0, len(createdLocales))
		for _, locale := range createdLocales {
			if _, reported := reportedLocales[locale]; !reported {
				unreportedLocales = append(unreportedLocales, locale)
			}
		}
		warnCreatedScreenshotLocalizations(d.IO.ErrOut, unreportedLocales)
	}()

	locales := make([]string, 0, len(plansByLocale))
	for locale := range plansByLocale {
		locales = append(locales, locale)
	}
	slices.Sort(locales)

	results = make([]ScreenshotUploadResult, 0, len(plans))
	for _, locale := range locales {
		localePlans := plansByLocale[locale]
		localizationID := localeToID[locale]
		if localizationID == "" {
			createCtx, createCancel := migrateRequestContext(ctx, d)
			resp, err := client.CreateAppStoreVersionLocalization(createCtx, versionID, asc.AppStoreVersionLocalizationCreateAttributes{Locale: locale})
			createCancel()
			if err != nil {
				return sortedScreenshotResults(results), fmt.Errorf("migrate import: failed to create localization for screenshots %s: %w", locale, err)
			}
			localizationID = resp.Data.ID
			localeToID[locale] = localizationID
			createdLocales = append(createdLocales, locale)
		}

		plannedTypes := make(map[string]struct{}, len(localePlans))
		for _, plan := range localePlans {
			plannedTypes[asc.CanonicalScreenshotDisplayTypeForAPI(plan.DisplayType)] = struct{}{}
		}

		existingSets, err := client.GetAllAppScreenshotSets(ctx, localizationID, asc.WithAppScreenshotSetsRequestContext(requestContext))
		if err != nil {
			return sortedScreenshotResults(results), fmt.Errorf("migrate import: failed to fetch screenshot sets for %s: %w", locale, err)
		}
		setByType := make(map[string]string)
		existingFiles := make(map[string]map[string]bool)
		existingIDsByName := make(map[string]map[string]string)
		existingOrderByType := make(map[string][]string)
		existingChecksums := make(map[string]string)
		unusableIDsByName := make(map[string]map[string]string)
		for _, set := range existingSets.Data {
			canonicalDisplayType := asc.CanonicalScreenshotDisplayTypeForAPI(set.Attributes.ScreenshotDisplayType)
			setByType[canonicalDisplayType] = set.ID
			if _, ok := plannedTypes[canonicalDisplayType]; !ok {
				continue
			}
			orderCtx, orderCancel := migrateRequestContext(ctx, d)
			orderedIDs, err := assets.GetOrderedAppScreenshotIDs(orderCtx, client, set.ID)
			orderCancel()
			if err != nil {
				return sortedScreenshotResults(results), fmt.Errorf("migrate import: failed to fetch screenshot relationship order for %s: %w", set.ID, err)
			}
			existingOrderByType[canonicalDisplayType] = orderedIDs
			screenshots, err := client.GetAllAppScreenshots(ctx, set.ID, asc.WithAppScreenshotsRequestContext(requestContext))
			if err != nil {
				return sortedScreenshotResults(results), fmt.Errorf("migrate import: failed to fetch screenshots for %s: %w", set.ID, err)
			}
			fileNames := make(map[string]bool)
			fileIDs := make(map[string]string)
			unusableIDs := make(map[string]string)
			unusableIDsByName[canonicalDisplayType] = unusableIDs
			for _, shot := range screenshots.Data {
				name := strings.TrimSpace(shot.Attributes.FileName)
				if delivery := shot.Attributes.AssetDeliveryState; name != "" && delivery != nil && (delivery.State == "FAILED" || delivery.State == "AWAITING_UPLOAD") {
					unusableIDs[name] = shot.ID
					continue
				}
				existingChecksums[shot.ID] = shot.Attributes.SourceFileChecksum
				if name != "" {
					fileNames[name] = true
					if fileIDs[name] == "" {
						fileIDs[name] = shot.ID
					}
				}
			}
			existingFiles[canonicalDisplayType] = fileNames
			existingIDsByName[canonicalDisplayType] = fileIDs
		}

		for _, plan := range localePlans {
			canonicalDisplayType := asc.CanonicalScreenshotDisplayTypeForAPI(plan.DisplayType)
			setID := setByType[canonicalDisplayType]
			createdSet := false
			if setID == "" {
				setCtx, setCancel := migrateRequestContext(ctx, d)
				set, err := client.CreateAppScreenshotSet(setCtx, localizationID, canonicalDisplayType)
				setCancel()
				if err != nil {
					return sortedScreenshotResults(results), fmt.Errorf("migrate import: failed to create screenshot set %s: %w", canonicalDisplayType, err)
				}
				setID = set.Data.ID
				createdSet = true
				setByType[canonicalDisplayType] = setID
				existingFiles[canonicalDisplayType] = make(map[string]bool)
				existingIDsByName[canonicalDisplayType] = make(map[string]string)
				existingOrderByType[canonicalDisplayType] = nil
			}

			fileNames := existingFiles[canonicalDisplayType]
			if fileNames == nil {
				fileNames = make(map[string]bool)
				existingFiles[canonicalDisplayType] = fileNames
			}
			fileIDs := existingIDsByName[canonicalDisplayType]
			if fileIDs == nil {
				fileIDs = make(map[string]string)
				existingIDsByName[canonicalDisplayType] = fileIDs
			}

			result := ScreenshotUploadResult{
				Locale:      plan.Locale,
				DisplayType: canonicalDisplayType,
				createdSet:  createdSet,
			}
			uploadedIDsByName := make(map[string]string)

			uploadFiles := make([]string, 0, len(plan.Files))
			uploadPlanIndexes := make([]int, 0, len(plan.Files))
			skippedPlanIndexes := make([]int, 0)
			queued := make(map[string]bool, len(plan.Files))
			for planIndex, filePath := range plan.Files {
				name := filepath.Base(filePath)
				if id := unusableIDsByName[canonicalDisplayType][name]; id != "" && !fileNames[name] {
					results = append(results, result)
					return sortedScreenshotResults(results), fmt.Errorf("migrate import: %w", shared.WithDiagnostic(fmt.Errorf("screenshot %q in %s %s was rejected or never fully uploaded; delete it with asc screenshots delete --id %q --confirm, then import again", name, locale, canonicalDisplayType, id), shared.DiagnosticStateNotReady, ""))
				}
				if fileNames[name] || queued[name] {
					reason := "already exists"
					if id := fileIDs[name]; existingChecksums[id] != "" && !queued[name] {
						checksum, err := plannedScreenshotChecksum(plan, filePath)
						if err != nil {
							results = append(results, result)
							return sortedScreenshotResults(results), fmt.Errorf("migrate import: read screenshot %s: %w", filePath, err)
						}
						if !strings.EqualFold(checksum, existingChecksums[id]) {
							reason = fmt.Sprintf("a different image with this name already exists and was kept; to replace it, run asc screenshots delete --id %q --confirm, then import again", id)
						}
					}
					result.Skipped = append(result.Skipped, SkippedItem{
						Path:   filePath,
						Reason: reason,
					})
					skippedPlanIndexes = append(skippedPlanIndexes, planIndex)
					continue
				}
				queued[name] = true
				uploadFiles = append(uploadFiles, filePath)
				uploadPlanIndexes = append(uploadPlanIndexes, planIndex)
			}
			// Each asset reserves, transfers, and commits under its own
			// upload budget; a shared request deadline would truncate the
			// transfer of the first large screenshot.
			uploaded, failedFile, pending, err := assets.UploadScreenshotAssetsConcurrently(ctx, d, client, setID, uploadFiles, uploadContext, func(filePath string) (*os.File, error) {
				opened, _, err := plan.openedFile(filePath)
				return opened, err
			})
			for _, item := range uploaded {
				name := filepath.Base(item.FilePath)
				fileNames[name] = true
				uploadedIDsByName[name] = item.AssetID
				result.Uploaded = append(result.Uploaded, item)
			}
			if err != nil {
				// Report only files the serial order would have reached before
				// the failure; later uploads were deleted.
				failedPlanIndex := uploadPlanIndexes[len(uploaded)]
				for i, planIndex := range skippedPlanIndexes {
					if planIndex > failedPlanIndex {
						result.Skipped = result.Skipped[:i]
						break
					}
				}
				// Keep the assets that already uploaded for this set, and those
				// that may be in it, so the caller can report them.
				result.Pending = pending
				results = append(results, result)
				return sortedScreenshotResults(results), fmt.Errorf("migrate import: failed to upload screenshot %s: %w", failedFile, err)
			}
			orderedIDs := buildPlannedScreenshotOrder(plan.Files, existingOrderByType[canonicalDisplayType], fileIDs, uploadedIDsByName)
			reorderCtx, reorderCancel := migrateRequestContext(ctx, d)
			err = assets.SetOrderedAppScreenshots(reorderCtx, client, setID, orderedIDs)
			reorderCancel()
			if err != nil {
				results = append(results, result)
				return sortedScreenshotResults(results), fmt.Errorf("migrate import: failed to reorder screenshots for %s: %w", setID, err)
			}
			result.Reordered = existingScreenshotsMoved(existingOrderByType[canonicalDisplayType], orderedIDs)
			existingOrderByType[canonicalDisplayType] = orderedIDs
			for name, id := range uploadedIDsByName {
				if strings.TrimSpace(id) != "" {
					fileIDs[name] = id
				}
			}

			results = append(results, result)
		}
	}

	return sortedScreenshotResults(results), nil
}

func plannedScreenshotChecksum(plan ScreenshotPlan, filePath string) (string, error) {
	file, ok, err := plan.openedFile(filePath)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("file was not found during discovery")
	}
	defer file.Close()
	checksum, err := asc.ComputeChecksumFromReader(file, asc.ChecksumAlgorithmMD5)
	if err != nil {
		return "", err
	}
	return checksum.Hash, nil
}

// warnCreatedScreenshotLocalizations names the localizations the screenshot
// stage created before a failure that left them without a result, so the
// operator can re-run the import or remove the empty localizations by hand.
func warnCreatedScreenshotLocalizations(w io.Writer, locales []string) {
	// Locales are collected in map order, so sort them for a stable report.
	ordered := append([]string(nil), locales...)
	sort.Strings(ordered)
	for _, locale := range ordered {
		fmt.Fprintf(w, "Warning: created localization %q before the failure; re-run import or remove it manually\n", locale)
	}
}

func sortedScreenshotResults(results []ScreenshotUploadResult) []ScreenshotUploadResult {
	sort.Slice(results, func(i, j int) bool {
		if results[i].Locale == results[j].Locale {
			return results[i].DisplayType < results[j].DisplayType
		}
		return results[i].Locale < results[j].Locale
	})
	return results
}

func buildPlannedScreenshotOrder(planFiles []string, existingOrder []string, existingIDsByName map[string]string, uploadedIDsByName map[string]string) []string {
	orderedIDs := make([]string, 0, len(planFiles)+len(existingOrder))
	seen := make(map[string]struct{}, len(planFiles)+len(existingOrder))
	appendUnique := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, exists := seen[id]; exists {
			return
		}
		seen[id] = struct{}{}
		orderedIDs = append(orderedIDs, id)
	}

	for _, filePath := range planFiles {
		name := filepath.Base(filePath)
		if id := uploadedIDsByName[name]; strings.TrimSpace(id) != "" {
			appendUnique(id)
			continue
		}
		appendUnique(existingIDsByName[name])
	}

	for _, id := range existingOrder {
		appendUnique(id)
	}

	return orderedIDs
}

func existingScreenshotsMoved(before, after []string) bool {
	kept := slices.DeleteFunc(slices.Clone(after), func(id string) bool { return !slices.Contains(before, id) })
	return !slices.Equal(before, kept)
}

func isNotFoundReviewDetail(err error) bool {
	if asc.IsNotFound(err) {
		return true
	}
	if apiErr, ok := errors.AsType[*asc.APIError](err); ok {
		if apiErr.StatusCode == http.StatusNotFound {
			return true
		}
		if strings.EqualFold(apiErr.Code, "NOT_FOUND") {
			return true
		}
	}
	return false
}
