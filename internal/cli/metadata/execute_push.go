package metadata

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/storeassets"
)

// PushExecutionOptions controls metadata push planning and apply behavior.
type PushExecutionOptions struct {
	CommandName  string
	AppID        string
	AppInfoID    string
	Version      string
	Platform     string
	Dir          string
	Include      string
	DryRun       bool
	AllowDeletes bool
	Confirm      bool
	// CheckOnly stops a run that is not a dry run after its last check, before
	// it writes anything.
	CheckOnly bool
	ReviewDir string
	// IfExists selects what an apply does when App Store Connect rejects a
	// localization create because the locale already exists. An empty value
	// means fail, which is the historical behavior.
	IfExists string
	// DirFlag names the flag that supplied Dir in recovery guidance. An empty
	// value means --dir.
	DirFlag string
}

// ExecutePushWith computes and optionally applies a metadata push plan.
//
// This is the command-agnostic execution path used by metadata push and
// release orchestration.
func ExecutePushWith(ctx context.Context, d *shared.Deps, opts PushExecutionOptions) (PushPlanResult, error) {
	result, _, err := ExecutePushWithWarnings(ctx, d, opts)
	return result, err
}

// DeletePreviewAdvice leads to a list of every localization that
// --allow-deletes removes. The release stage preview shows only counts.
const DeletePreviewAdvice = "list every deletion with asc metadata push --app APP_ID --version VERSION --dir METADATA_DIR --allow-deletes --dry-run (add your --platform and --include), because --allow-deletes turns off the default.json fallback. Then rerun with --allow-deletes --confirm."

// ExecutePushWithWarnings computes a metadata push plan plus create-scope
// submission warnings for callers that need to emit them after output succeeds.
func ExecutePushWithWarnings(ctx context.Context, d *shared.Deps, opts PushExecutionOptions) (PushPlanResult, []shared.SubmitReadinessCreateWarning, error) {
	errorPrefix := metadataMutationErrorPrefix(opts.CommandName)
	appSelector := d.ResolveAppSelector(opts.AppID)
	resolvedAppID := appSelector.Value
	if resolvedAppID == "" {
		return PushPlanResult{}, nil, metadataRequiredInputError(d, "--app", "--app is required (or set ASC_APP_ID)")
	}

	versionValue := strings.TrimSpace(opts.Version)
	if versionValue == "" {
		message := "--version is required. Pass the App Store version string, for example --version 1.2.3. If you have version localizations, match the folder under version/ in --dir."
		if versions := localMetadataVersions(opts.Dir); versions != "" {
			message = "--version is required. The files in --dir are for " + versions + "; pass the App Store version to change with --version."
		}
		return PushPlanResult{}, nil, metadataRequiredInputError(d, "--version", message)
	}

	dirValue := strings.TrimSpace(opts.Dir)
	if dirValue == "" {
		return PushPlanResult{}, nil, metadataRequiredInputError(d, "--dir", "--dir is required")
	}
	dirFlag := cmp.Or(opts.DirFlag, "--dir")
	if strings.TrimSpace(opts.ReviewDir) != "" && !opts.DryRun && !opts.Confirm {
		return PushPlanResult{}, nil, d.MissingUsageError("--confirm is required when applying an approved metadata plan")
	}

	// Unset means fail: release orchestration builds these options without a
	// conflict policy. Command code validates the raw flag at its own boundary,
	// so an explicit --if-exists "" never reaches here as an empty value.
	ifExistsMode, err := d.ParseOptionalIfExistsMode(opts.IfExists, shared.IfExistsSkip, shared.IfExistsUpdate)
	if err != nil {
		return PushPlanResult{}, nil, err
	}

	platformValue := strings.TrimSpace(opts.Platform)
	if platformValue != "" {
		normalizedPlatform, err := shared.NormalizeAppStoreVersionPlatform(platformValue)
		if err != nil {
			return PushPlanResult{}, nil, d.UsageErr(err)
		}
		platformValue = normalizedPlatform
	}

	includeValue := strings.TrimSpace(opts.Include)
	if includeValue == "" {
		includeValue = includeLocalizations
	}
	includes, err := parseIncludes(includeValue)
	if err != nil {
		return PushPlanResult{}, nil, d.UsageErr(err)
	}

	if err := requireMetadataDir(d, dirValue, dirFlag, includes); err != nil {
		return PushPlanResult{}, nil, fmt.Errorf("%s: %w", errorPrefix, err)
	}
	clip, previews, cleanup, err := loadStoreAssetInputs(ctx, dirValue, includes)
	if err != nil {
		return PushPlanResult{}, nil, storeassets.LocalInputError(fmt.Errorf("%s: %w", errorPrefix, err), dirFlag)
	}
	defer cleanup()
	if err := requireConfirmedStoreAssets(d, opts, clip, previews); err != nil {
		return PushPlanResult{}, nil, err
	}
	settingScopes := selectedMetadataSettingScopes(includes)
	localSettings := make([]map[string]string, len(settingScopes))
	for i, scope := range settingScopes {
		localSettings[i], err = readMetadataSettingFile(d, dirValue, scope, "--include", "--include "+scope.name+" requires", metadataSecretsPulled)
		if err != nil {
			return PushPlanResult{}, nil, fmt.Errorf("%s: %w", errorPrefix, err)
		}
	}
	localBundle := localMetadataBundle{}
	if includesScope(includes, includeLocalizations) {
		localBundle, err = loadLocalMetadataWithAssets(d, dirValue, dirFlag, versionValue, clip != nil || len(previews) > 0 || len(settingScopes) > 0)
		if err != nil {
			return PushPlanResult{}, nil, fmt.Errorf("%s: %w", errorPrefix, err)
		}
	}

	if err := validateDefaultClearFields(localBundle, versionValue); err != nil {
		return PushPlanResult{}, nil, metadataUsageHintError(d, dirFlag, err, metadataDefaultClearHint)
	}

	localizationsSelected := localBundle.appInfoManaged || localBundle.versionManaged

	client, err := d.Client()
	if err != nil {
		return PushPlanResult{}, nil, fmt.Errorf("%s: %w", errorPrefix, err)
	}
	defer client.CloseUploadConnections()

	resolveCtx, resolveCancel := d.Timeout(ctx)
	resolvedAppID, err = shared.ResolveScopedAppID(resolveCtx, client, appSelector)
	resolveCancel()
	if err != nil {
		return PushPlanResult{}, nil, fmt.Errorf("%s: resolve app: %w", errorPrefix, err)
	}

	type versionResolution struct {
		id       string
		state    string
		platform string
	}
	resolvedVersion, err := shared.RetryReadWithFreshTimeoutWith(ctx, d, func(requestCtx context.Context) (versionResolution, error) {
		id, state, platform, resolveErr := resolveVersion(requestCtx, d, client, resolvedAppID, versionValue, platformValue)
		return versionResolution{id: id, state: state, platform: platform}, resolveErr
	})
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return PushPlanResult{}, nil, err
		}
		return PushPlanResult{}, nil, fmt.Errorf("%s: %w", errorPrefix, err)
	}
	versionIDValue := resolvedVersion.id
	versionStateValue := resolvedVersion.state
	// An absent app-info directory leaves the app-info scope unmanaged, so the
	// app info is not resolved: an ambiguous app-info selection must not block
	// a version-only push.
	appInfoIDValue := strings.TrimSpace(opts.AppInfoID)
	if localBundle.appInfoManaged || metadataSettingsNeedAppInfo(settingScopes) {
		appInfoIDValue, err = shared.RetryReadWithFreshTimeoutWith(ctx, d, func(requestCtx context.Context) (string, error) {
			return resolveMetadataPushAppInfoID(
				requestCtx,
				d,
				client,
				opts.CommandName,
				resolvedAppID,
				strings.TrimSpace(opts.AppInfoID),
				versionValue,
				platformValue,
				dirValue,
				versionStateValue,
			)
		})
		if err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return PushPlanResult{}, nil, err
			}
			return PushPlanResult{}, nil, fmt.Errorf("%s: %w", errorPrefix, err)
		}
	}

	// Only managed JSON scopes participate in localization changes. Preview
	// uploads also need version localization IDs, but must not plan their deletion.
	remoteAppInfoItems, remoteVersionItems, err := fetchMetadataLocalizations(
		ctx, d, client, appInfoIDValue, versionIDValue,
		localBundle.appInfoManaged, localBundle.versionManaged || len(previews) > 0,
	)
	if err != nil {
		return PushPlanResult{}, nil, fmt.Errorf("%s: %w", errorPrefix, err)
	}

	remoteAppInfo := make(map[string]AppInfoLocalization, len(remoteAppInfoItems))
	for _, item := range remoteAppInfoItems {
		locale := strings.TrimSpace(item.Attributes.Locale)
		if locale == "" {
			continue
		}
		remoteAppInfo[locale] = NormalizeAppInfoLocalization(AppInfoLocalization{
			Name:              item.Attributes.Name,
			Subtitle:          item.Attributes.Subtitle,
			PrivacyPolicyURL:  item.Attributes.PrivacyPolicyURL,
			PrivacyChoicesURL: item.Attributes.PrivacyChoicesURL,
			PrivacyPolicyText: item.Attributes.PrivacyPolicyText,
		})
	}

	// Preview uploads need localization IDs even when JSON version metadata is
	// unmanaged. Keep those IDs out of the localization mutation plan.
	managedVersionItems := remoteVersionItems
	if !localBundle.versionManaged {
		managedVersionItems = nil
	}
	remoteVersion := remoteVersionItemsToVersionMap(managedVersionItems)

	localAppInfo := applyDefaultAppInfoFallback(localBundle.appInfo, localBundle.defaultAppInfo, remoteAppInfo, opts.AllowDeletes)
	localVersion := applyDefaultVersionFallback(localBundle.version, localBundle.defaultVersion, remoteVersion, opts.AllowDeletes)
	if opts.AllowDeletes {
		for _, preview := range previews {
			_, remoteExists := remoteVersion[preview.Locale]
			_, localExists := localVersion[preview.Locale]
			if remoteExists && !localExists {
				return PushPlanResult{}, nil, d.MissingUsageErrorf("version localization %q is required by local previews but would be deleted; add version/%s/%s.json to retain it, or exclude previews before deleting it", preview.Locale, versionValue, preview.Locale)
			}
		}
	}
	if err := validateVersionClearOnlyLocales(localVersion, remoteVersion); err != nil {
		return PushPlanResult{}, nil, metadataUsageHintError(d, dirFlag, err, metadataVersionClearOnlyHint)
	}
	lateAppInfoIDs := map[string]string(nil)
	if err := validateMetadataCreatePrerequisites(localAppInfo, remoteAppInfo); err != nil {
		if opts.DryRun || ifExistsMode == shared.IfExistsFail {
			return PushPlanResult{}, nil, metadataUsageHintError(d, dirFlag, err, metadataCreateNameHint)
		}
		var missingLocale string
		lateAppInfoIDs, missingLocale, err = findLateExistingAppInfoLocalizations(ctx, d, client, appInfoIDValue, localAppInfo, remoteAppInfo)
		if err != nil {
			return PushPlanResult{}, nil, fmt.Errorf("%s: %w", errorPrefix, err)
		}
		if missingLocale != "" {
			return PushPlanResult{}, nil, metadataUsageHintError(d, dirFlag, fmt.Errorf("app-info localization %q requires name when creating a new locale", missingLocale), metadataCreateNameHint)
		}
	}
	warningMode := shared.SubmitReadinessCreateModePlanned
	if !opts.DryRun {
		warningMode = shared.SubmitReadinessCreateModeApplied
	}
	submitOpts := shared.SubmitReadinessOptions{}
	if versionCreateWarningsNeedUpdateContext(localVersion, remoteVersion) {
		readinessCtx, readinessCancel := d.Timeout(ctx)
		submitOpts = shared.ResolveSubmitReadinessOptionsForVersionBestEffort(readinessCtx, client, versionIDValue, resolvedAppID, platformValue)
		readinessCancel()
	}
	warnings := versionCreateWarningsForPatches(localVersion, remoteVersion, warningMode, submitOpts)

	adds, updates, deletes, appInfoCalls := buildScopePlan(
		appInfoDirName,
		"",
		appInfoPlanFields,
		appInfoToPlanFields(localAppInfo),
		appInfoToFieldMap(remoteAppInfo),
	)
	versionAdds, versionUpdates, versionDeletes, versionCalls := buildScopePlan(
		versionDirName,
		versionValue,
		versionPlanFields,
		versionToPlanFields(localVersion),
		versionToFieldMap(remoteVersion),
	)
	adds = append(adds, versionAdds...)
	updates = append(updates, versionUpdates...)
	deletes = append(deletes, versionDeletes...)
	if err := validatePlannedURLs(slices.Concat(adds, updates)); err != nil {
		return PushPlanResult{}, nil, metadataUsageHintError(d, dirFlag, err, metadataLocalizationAttrHint)
	}

	sortPlanItems(adds)
	sortPlanItems(updates)
	sortPlanItems(deletes)

	apiCalls := buildAPICallSummary(appInfoCalls, versionCalls)

	result := PushPlanResult{
		AppID:     resolvedAppID,
		AppInfoID: appInfoIDValue,
		Version:   versionValue,
		VersionID: versionIDValue,
		Dir:       dirValue,
		DryRun:    opts.DryRun,
		Includes:  includes,
		Adds:      adds,
		Updates:   updates,
		Deletes:   deletes,
		APICalls:  apiCalls,
	}
	if ifExistsMode == shared.IfExistsUpdate {
		result.ConditionalClears = plannedCreateClears(versionValue, localAppInfo, remoteAppInfo, localVersion, remoteVersion)
	}

	assetPlan, err := storeassets.PrepareImport(ctx, d, client, resolvedAppID, versionIDValue, clip, previews, remoteVersionItems)
	if err != nil {
		return PushPlanResult{}, warnings, fmt.Errorf("%s: %w", errorPrefix, err)
	}
	addStoreAssetChanges(&result, assetPlan)

	settingTarget := metadataSettingTarget{appInfoID: appInfoIDValue, versionID: versionIDValue}
	var settingPlans []metadataSettingPlan
	var settingCalls []PlanAPICall
	for i, scope := range settingScopes {
		remote, err := scope.fetch(ctx, d, client, settingTarget)
		if err != nil {
			return PushPlanResult{}, warnings, fmt.Errorf("%s: read %s: %w", errorPrefix, scope.name, err)
		}
		if err := keepUnresolvedMetadataSecrets(d, dirValue, scope, localSettings[i], remote); err != nil {
			return PushPlanResult{}, warnings, fmt.Errorf("%s: %w", errorPrefix, err)
		}
		plan, adds, updates := buildMetadataSettingPlan(scope, localSettings[i], remote)
		result.Adds = append(result.Adds, adds...)
		result.Updates = append(result.Updates, updates...)
		if len(plan.changed) > 0 {
			if plan.action == "create" {
				for _, field := range scope.requiredOnCreate {
					if strings.TrimSpace(localSettings[i][field]) == "" {
						return PushPlanResult{}, warnings, d.MissingUsageErrorf("%s: %s must set %s, because version %s has no %s yet and App Store Connect refuses to create it without %s", errorPrefix, scope.fileName, field, versionValue, scope.name, strings.Join(scope.requiredOnCreate, " and "))
					}
				}
			}
			plan, err = dropReplacedMetadataSetting(d, plan)
			if err != nil {
				return PushPlanResult{}, warnings, d.InvalidUsageErrorf("%s: invalid %s: %v", errorPrefix, scope.fileName, err)
			}
			if scope.validate != nil {
				desired := make(map[string]string, len(remote)+len(localSettings[i]))
				for field, value := range remote {
					desired[field] = value
				}
				for field, value := range localSettings[i] {
					desired[field] = value
				}
				if err := scope.validate(desired, true); err != nil {
					return PushPlanResult{}, warnings, d.InvalidUsageErrorf("%s: invalid %s settings: %v", errorPrefix, scope.name, err)
				}
			}
			settingPlans = append(settingPlans, plan)
			settingCalls = append(settingCalls, PlanAPICall{Operation: plan.action, Scope: scope.name, Count: 1})
		}
	}
	sortPlanItems(result.Adds)
	sortPlanItems(result.Updates)
	result.APICalls = append(result.APICalls, settingCalls...)

	if strings.TrimSpace(opts.ReviewDir) != "" {
		if err := VerifyApprovedMetadataPlan(d, opts, result, opts.ReviewDir); err != nil {
			return PushPlanResult{}, warnings, err
		}
	}

	if opts.DryRun {
		return result, warnings, nil
	}

	if len(result.Deletes) > 0 {
		if !opts.AllowDeletes {
			missing := localizationsMissingLocally(result.Deletes)
			if len(missing) == 0 {
				return PushPlanResult{}, nil, d.MissingUsageError("--allow-deletes is required to apply delete operations")
			}
			err := d.MissingUsageError("--allow-deletes is required to apply delete operations; these localizations exist in App Store Connect but have no file in " + dirFlag + ": " + strings.Join(missing, ", "))
			var appInfoNote shared.JSONHint
			if strings.TrimSpace(opts.AppInfoID) != "" {
				appInfoNote = " Pass your --app-info to each of these commands; another app info can have other languages."
			}
			if strings.TrimSpace(opts.ReviewDir) != "" {
				return PushPlanResult{}, nil, d.WithUsageHint(err, "To keep them, add a file for each listed localization to the metadata directory. To delete them, create the plan again with asc metadata plan --allow-deletes, which turns off the default.json fallback, review and approve it, then apply it with --allow-deletes --confirm."+appInfoNote)
			}
			return PushPlanResult{}, nil, d.WithUsageHint(err, "To keep them, add a file for each listed localization to the metadata directory (pull current values into a new directory with asc metadata pull --app APP_ID --version VERSION --dir NEW_DIR) or add a default.json fallback. To delete them, "+DeletePreviewAdvice+appInfoNote)
		}
		if !opts.Confirm {
			return PushPlanResult{}, nil, d.MissingUsageError("--confirm is required when applying delete operations")
		}
	}
	if !opts.Confirm {
		for _, update := range result.Updates {
			if update.Reason == "field cleared locally" {
				return PushPlanResult{}, nil, d.MissingUsageError("--confirm is required when applying field clear operations")
			}
		}
	}
	if len(result.ConditionalClears) > 0 && !opts.Confirm {
		first := result.ConditionalClears[0]
		return PushPlanResult{}, nil, d.MissingUsageError(fmt.Sprintf("--confirm is required when --if-exists update may apply field clear operations (%s localization %q is planned as a create and clears fields if it already exists)", first.Scope, first.Locale))
	}

	if opts.CheckOnly {
		return result, warnings, nil
	}

	var actions []ApplyAction
	var applyErr error
	if localizationsSelected {
		platformVersions := newPlatformVersionsRead(d, client, resolvedAppID, resolvedVersion.platform)
		actions, applyErr = applyMetadataPlan(
			ctx,
			d,
			client,
			appInfoIDValue,
			versionIDValue,
			versionValue,
			localAppInfo,
			localVersion,
			remoteAppInfoItems,
			managedVersionItems,
			opts.AllowDeletes,
			metadataIfExistsOptions{
				mode:           ifExistsMode,
				prefix:         errorPrefix,
				lateAppInfoIDs: lateAppInfoIDs,
				firstVersion:   newFirstVersionCheck(platformVersions, versionIDValue, resolvedVersion.platform),
				versionConflictFacts: newVersionConflictFacts(platformVersions, resolvedAppID, shared.LocalizationVersion{
					ID: versionIDValue, VersionString: versionValue, Platform: resolvedVersion.platform, State: versionStateValue,
				}),
				appInfoConflictFacts: newAppInfoConflictFacts(d, client, resolvedAppID, appInfoIDValue),
			},
		)
		if createdLocales := appInfoCreatedVersionLocales(actions, localVersion, managedVersionItems); len(createdLocales) > 0 {
			versionCalls.list++
			for _, action := range actions {
				if action.convertedFromCreate {
					versionCalls.create--
					versionCalls.update++
				}
			}
			result.APICalls = append(buildAPICallSummary(appInfoCalls, versionCalls), settingCalls...)
		}
	}

	result.Actions = actions
	if applyErr == nil {
		for _, plan := range settingPlans {
			action, err := applyMetadataSettingPlan(ctx, d, client, settingTarget, plan)
			result.Actions = append(result.Actions, action)
			applyErr = errors.Join(applyErr, err)
		}
	}
	if applyErr == nil {
		localeIDs := map[string]string{}
		for _, item := range remoteVersionItems {
			localeIDs[item.Attributes.Locale] = item.ID
		}
		for _, action := range actions {
			if action.Scope == versionDirName && (action.Status == metadataActionStatusSucceeded || action.Status == metadataActionStatusSkipped) && action.LocalizationID != "" {
				localeIDs[action.Locale] = action.LocalizationID
			}
		}
		assetErr := addAppInfoCreatedPreviewLocales(ctx, d, client, versionIDValue, actions, previews, localeIDs)
		var receipts []asc.StoreAssetResult
		if assetErr == nil {
			receipts, assetErr = assetPlan.Apply(ctx, client, localeIDs)
		}
		appendStoreAssetActions(&result, receipts)
		if assetErr != nil {
			applyErr = assetErr
			hasFailure := false
			for _, receipt := range receipts {
				if receipt.Status == "failed" {
					hasFailure = true
				}
			}
			if !hasFailure {
				result.Actions = append(result.Actions, ApplyAction{Scope: "store-assets", Action: "apply", Status: "failed", Error: shared.SanitizeTerminal(assetErr.Error())})
			}
		}
	}
	result.Total = len(result.Actions)
	for _, action := range result.Actions {
		switch action.Status {
		case metadataActionStatusFailed:
			result.Failed++
		case metadataActionStatusSkipped:
			result.Skipped++
		default:
			result.Succeeded++
		}
	}
	result.Applied = applyErr == nil && result.Failed == 0

	if result.Failed > 0 {
		artifactPath, artifactErr := writeMetadataPushFailureArtifact(d, result, opts.CommandName)
		if artifactErr != nil {
			result.FailureArtifactError = artifactErr.Error()
		} else {
			result.FailureArtifactPath = artifactPath
		}
	}
	if !opts.DryRun {
		warnings = successfulVersionCreateWarnings(warnings, actions, remoteVersion)
	}

	if applyErr != nil {
		return result, warnings, fmt.Errorf("%s: %w", errorPrefix, applyErr)
	}
	return result, warnings, nil
}

// localMetadataVersions names the version folders below dir, or "".
func localMetadataVersions(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	entries, _ := ReadMetadataDir(strings.TrimSpace(dir), versionDirName)
	var versions []string
	for _, entry := range entries {
		if _, err := ReadMetadataDir(strings.TrimSpace(dir), versionDirName, entry.Name()); err == nil {
			versions = append(versions, shared.SanitizeTerminal(entry.Name()))
		}
	}
	switch len(versions) {
	case 0:
		return ""
	case 1:
		return "version " + versions[0]
	}
	return "versions " + strings.Join(versions, ", ")
}

// validateVersionClearOnlyLocales prevents a promotional-text clear from
// being silently treated as a no-op when its version localization is missing.
// Set fields can still create a localization; a null field on that new resource
// is already empty and remains omitted from the create payload.
// plannedCreateClears lists the fields that locales planned as creates clear.
// A create cannot carry those clears, so the plan does not list them as
// updates, but --if-exists update applies them when the locale turns out to
// exist. They must be shown, approved, and confirmed like any other clear.
func plannedCreateClears(
	versionValue string,
	localAppInfo map[string]appInfoLocalPatch,
	remoteAppInfo map[string]AppInfoLocalization,
	localVersion map[string]versionLocalPatch,
	remoteVersion map[string]VersionLocalization,
) []PlanItem {
	var items []PlanItem
	add := func(scope, version, locale string, clearFields map[string]struct{}) {
		for _, field := range sortedKeys(clearFields) {
			items = append(items, PlanItem{
				Key:     buildPlanKey(scope, version, locale, field),
				Scope:   scope,
				Locale:  locale,
				Version: version,
				Field:   field,
				Reason:  "field cleared if the localization already exists",
			})
		}
	}
	for _, locale := range sortedKeys(localAppInfo) {
		if _, exists := remoteAppInfo[locale]; !exists {
			add(appInfoDirName, "", locale, localAppInfo[locale].clearFields)
		}
	}
	for _, locale := range sortedKeys(localVersion) {
		if _, exists := remoteVersion[locale]; !exists {
			add(versionDirName, versionValue, locale, localVersion[locale].clearFields)
		}
	}
	return items
}

func validateVersionClearOnlyLocales(
	localVersion map[string]versionLocalPatch,
	remoteVersion map[string]VersionLocalization,
) error {
	for _, locale := range sortedKeys(localVersion) {
		patch := localVersion[locale]
		if len(patch.setFields) > 0 || len(patch.clearFields) == 0 {
			continue
		}
		if _, exists := remoteVersion[locale]; !exists {
			return fmt.Errorf("version localization %q cannot be cleared because no existing localization was found", locale)
		}
	}
	return nil
}

// RequireLocalMetadata refuses a dir whose localization files ExecutePushWith
// would refuse for version, before the caller changes anything.
func RequireLocalMetadata(d *shared.Deps, dir, dirFlag, version string) error {
	if err := requireMetadataDir(d, dir, dirFlag, []string{includeLocalizations}); err != nil {
		return err
	}
	bundle, err := loadLocalMetadataWithAssets(d, dir, dirFlag, version, false)
	if err != nil {
		return err
	}
	if err := validateDefaultClearFields(bundle, version); err != nil {
		return metadataUsageHintError(d, dirFlag, err, metadataDefaultClearHint)
	}
	return nil
}

func validateDefaultClearFields(bundle localMetadataBundle, version string) error {
	if bundle.defaultAppInfo != nil && len(bundle.defaultAppInfo.clearFields) > 0 {
		return fmt.Errorf("clear fields in app-info/default.json are not supported; move null values to an explicit locale file")
	}
	if bundle.defaultVersion != nil && len(bundle.defaultVersion.clearFields) > 0 {
		return fmt.Errorf("clear fields in version/%s/default.json are not supported; move null values to an explicit locale file", version)
	}
	return nil
}

func metadataMutationErrorPrefix(commandName string) string {
	name := strings.TrimSpace(commandName)
	if name == "" {
		name = "push"
	}
	return "metadata " + name
}

// localizationsMissingLocally names, as paths below --dir, the localizations
// planned for deletion because App Store Connect has them and --dir does not.
func localizationsMissingLocally(deletes []PlanItem) []string {
	var paths []string
	for _, item := range deletes {
		if item.Reason != planReasonLocalizationMissingLocally {
			continue
		}
		path := item.Scope + "/" + item.Locale
		if item.Version != "" {
			path = item.Scope + "/" + item.Version + "/" + item.Locale
		}
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}
