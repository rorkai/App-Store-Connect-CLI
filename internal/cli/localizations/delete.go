package localizations

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newLocalizationsDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("delete", flag.ExitOnError)

	localizationID := fs.String("id", "", "Localization resource ID (instead of a parent and --locale)")
	shared.BindFlagAlias(fs, "localization-id", "id")
	versionID := shared.BindResourceIDFlag(fs, "version", "appStoreVersions", "App Store version ID, or a version string with --app (for version localizations)")
	shared.BindFlagAlias(fs, "version-id", "version")
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	shared.BindFlagAlias(fs, "app-id", "app")
	var platform localizationPlatformFlag
	fs.Var(&platform, "platform", "Platform for version strings: IOS, MAC_OS, TV_OS, VISION_OS")
	appInfoID := shared.BindResourceIDFlag(fs, "app-info", "appInfos", "App Info ID (implies --type app-info)")
	shared.BindFlagAlias(fs, "app-info-id", "app-info")
	locType := fs.String("type", shared.LocalizationTypeVersion, "Localization type: version (default) or app-info")
	locale := fs.String("locale", "", "Locale to delete when resolving by parent (e.g., en-US, ja)")
	shared.RefuseRepeatedFlag(fs, "id", "one localization ID")
	shared.RefuseRepeatedFlag(fs, "locale", "one locale")
	shared.RefuseRepeatedFlag(fs, "version", "one version")
	shared.RefuseRepeatedFlag(fs, "app", "one app")
	shared.RefuseRepeatedFlag(fs, "app-info", "one app info ID")
	shared.RefuseRepeatedFlag(fs, "type", "one localization type")
	dryRun := fs.Bool("dry-run", false, "Show the localization that would be deleted, without deleting it")
	confirm := fs.Bool("confirm", false, "Confirm deletion")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc localizations delete [flags]",
		ShortHelp:  "Delete one language of an App Store version or app info.",
		LongHelp: `Delete one language of an App Store version or app info.

A version localization holds the description, keywords and screenshots of one
language; an app-info localization holds its name, subtitle and privacy URLs.
One run sends one deletion, for the localization it selects. It never deletes
the app's primary language. App Store Connect may refuse other deletions, for
example while the version is in review. A deletion can't be undone, so look at
the target with --dry-run first; it doesn't check whether App Store Connect
would accept the deletion.

Select the localization with --id, or with a parent and --locale. --version
accepts a version ID, or a version string such as 1.2.3 with --app (or
ASC_APP_ID). With --id or a version ID, the app selected by --app, ASC_APP_ID,
or the CLI config must own the record.

Examples:
  asc localizations delete --app "APP_ID" --version "1.2.3" --locale "ja" --dry-run
  asc localizations delete --app "APP_ID" --version "1.2.3" --locale "ja" --confirm
  asc localizations delete --id "LOCALIZATION_ID" --confirm
  asc localizations delete --app "APP_ID" --type app-info --locale "ja" --confirm
  asc localizations delete --type app-info --id "LOCALIZATION_ID" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			target := asc.LocalizationDeleteResult{ID: strings.TrimSpace(*localizationID), DryRun: *dryRun}
			if err := d.RejectBlankFlags(fs, "id", "version", "app-info", "locale", "platform"); err != nil {
				return err
			}
			if conflicting := idSelectorConflict(fs); conflicting != "" {
				return shared.WithDiagnostic(d.InvalidUsageErrorf("--id names one localization on its own; drop %s, or drop --id to select by parent and --locale", conflicting), shared.DiagnosticConflictingInput, conflicting)
			}
			normalizedType, err := shared.NormalizeLocalizationType(*locType)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("localizations delete: %w", err)), shared.DiagnosticInvalidInput, "--type")
			}
			if normalizedType, err = typeImpliedByAppInfo(d, fs, normalizedType, "delete"); err != nil {
				return err
			}
			if err := platform.checkConflict(d); err != nil {
				return err
			}
			if normalizedType == shared.LocalizationTypeAppInfo {
				if platform.provided {
					return shared.WithDiagnostic(shared.WithJSONRecoveryHint(d.UsageError("--platform requires --type version"), appInfoPlatformHint), shared.DiagnosticPlatformWithAppInfo, "--platform")
				}
				if shared.FlagProvided(fs, "version") {
					return shared.WithDiagnostic(d.UsageError("--version requires --type version"), shared.DiagnosticConflictingInput, "--version")
				}
			}
			target.Type = normalizedType

			normalizedPlatform := ""
			if target.ID == "" {
				if strings.TrimSpace(*locale) == "" {
					return d.RequiredFlag("--locale")
				}
				target.Locale, err = shared.CanonicalizeAppStoreLocalizationLocale(strings.TrimSpace(*locale))
				if err != nil {
					return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("--locale: %w", err)), shared.DiagnosticInvalidInput, "--locale")
				}
				if normalizedType == shared.LocalizationTypeAppInfo {
					if d.ResolveAppID(*appID) == "" {
						fmt.Fprintln(d.IO.ErrOut, "Error: --app is required for app-info localizations (or set ASC_APP_ID)")
						return shared.MissingRequiredUsageError("--app")
					}
				} else {
					if strings.TrimSpace(*versionID) == "" {
						return d.RequiredFlag("--version")
					}
					normalizedPlatform, err = normalizeLocalizationVersionSelector(d, strings.TrimSpace(*versionID), *appID, platform.value)
					if err != nil {
						return err
					}
				}
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("localizations delete: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			requestCtx = asc.WithNoRedirectReads(requestCtx)

			switch {
			case target.ID != "":
				err = resolveDeleteByID(requestCtx, d, client, *appID, &target)
			case normalizedType == shared.LocalizationTypeAppInfo:
				err = resolveAppInfoDelete(requestCtx, d, client, *appID, *appInfoID, &target)
			default:
				target.VersionID, err = ResolveVersionIDForMutation(requestCtx, d, client, *versionID, *appID, normalizedPlatform)
				if err == nil {
					err = resolveVersionDelete(requestCtx, client, &target)
				}
			}
			if err != nil {
				return fmt.Errorf("localizations delete: %w", err)
			}

			if !*dryRun {
				if normalizedType == shared.LocalizationTypeAppInfo {
					err = client.DeleteAppInfoLocalization(requestCtx, target.ID)
				} else {
					err = client.DeleteAppStoreVersionLocalization(requestCtx, target.ID)
				}
				if err != nil {
					return fmt.Errorf("localizations delete: failed to delete %s localization %s (%s): %w", normalizedType, target.ID, target.Locale, err)
				}
				target.Deleted = true
			}
			return d.PrintOutput(&target, *output.Output, *output.Pretty)
		},
	}
}

// resolveDeleteByID reads the locale and parent of the localization, so the
// receipt names the language, and checks that the selected app owns it.
func resolveDeleteByID(ctx context.Context, d *shared.Deps, client *asc.Client, appID string, target *asc.LocalizationDeleteResult) error {
	resourceType, parentName, parentType := asc.ResourceTypeAppStoreVersionLocalizations, "appStoreVersion", asc.ResourceTypeAppStoreVersions
	if target.Type == shared.LocalizationTypeAppInfo {
		resourceType, parentName, parentType = asc.ResourceTypeAppInfoLocalizations, "appInfo", asc.ResourceTypeAppInfos
	}
	ownerAppID := ""
	if appSelector := d.ResolveAppSelector(appID); appSelector.Value != "" {
		var err error
		if ownerAppID, err = shared.ResolveScopedAppID(ctx, client, appSelector); err != nil {
			return fmt.Errorf("resolve app: %w", err)
		}
	}
	response, err := readDeleteResource(ctx, client, resourceType, target.ID, url.Values{
		"include":                              {parentName},
		"fields[" + string(resourceType) + "]": {"locale," + parentName},
	})
	if err != nil {
		return shared.WithNotFoundRecovery(err, "--id", localizationViewNotFoundHint(target.Type))
	}
	if target.Locale = strings.TrimSpace(response.Data.Attributes.Locale); target.Locale == "" {
		return fmt.Errorf("the language of localization %q could not be read, so nothing was deleted", target.ID)
	}
	parentID, err := typedRelationshipID(response.Data.Relationships, parentName, parentType)
	if err != nil {
		return err
	}
	if target.Type == shared.LocalizationTypeAppInfo {
		target.AppInfoID = parentID
	} else {
		target.VersionID = parentID
	}
	return refusePrimaryLocaleDelete(ctx, client, ownerAppID, target)
}

func resolveVersionDelete(ctx context.Context, client *asc.Client, target *asc.LocalizationDeleteResult) error {
	existing, found, err := findExistingVersionLocalization(ctx, client, target.VersionID, target.Locale)
	if err != nil {
		return fmt.Errorf("failed to fetch localizations: %w", err)
	}
	if !found {
		return missingUpdateLocale(fmt.Errorf("version %s has no localization for locale %q", target.VersionID, target.Locale), "asc localizations list --version VERSION_ID")
	}
	target.ID, target.Locale = existing.Data.ID, existing.Data.Attributes.Locale
	return refusePrimaryLocaleDelete(ctx, client, "", target)
}

func resolveAppInfoDelete(ctx context.Context, d *shared.Deps, client *asc.Client, appID, appInfoID string, target *asc.LocalizationDeleteResult) error {
	ownerAppID, err := shared.ResolveScopedAppID(ctx, client, d.ResolveAppSelector(appID))
	if err != nil {
		return fmt.Errorf("resolve app: %w", err)
	}
	target.AppInfoID, err = d.ResolveOwnedAppInfoID(ctx, client, ownerAppID, strings.TrimSpace(appInfoID))
	if err != nil {
		return err
	}
	existing, err := client.GetAppInfoLocalizations(ctx, target.AppInfoID, asc.Limit[asc.AppInfoLocalizationsOption](200))
	if err != nil {
		return fmt.Errorf("failed to fetch localizations: %w", err)
	}
	for _, item := range existing.Data {
		if strings.EqualFold(strings.TrimSpace(item.Attributes.Locale), target.Locale) {
			target.ID, target.Locale = item.ID, item.Attributes.Locale
			return refusePrimaryLocaleDelete(ctx, client, ownerAppID, target)
		}
	}
	return missingUpdateLocale(fmt.Errorf("app info %s has no localization for locale %q", target.AppInfoID, target.Locale), "asc localizations list --app APP_ID --type app-info --app-info APP_INFO_ID")
}

// refusePrimaryLocaleDelete reads the app of the target's parent. It refuses a
// parent of another app than appID, when given, and the app's primary language,
// which the App Store shows wherever a language is missing.
func refusePrimaryLocaleDelete(ctx context.Context, client *asc.Client, appID string, target *asc.LocalizationDeleteResult) error {
	resourceType, parentID := asc.ResourceTypeAppStoreVersions, target.VersionID
	if target.Type == shared.LocalizationTypeAppInfo {
		resourceType, parentID = asc.ResourceTypeAppInfos, target.AppInfoID
	}
	response, err := readDeleteResource(ctx, client, resourceType, parentID, url.Values{
		"include":                              {"app"},
		"fields[" + string(resourceType) + "]": {"app"},
		"fields[apps]":                         {"primaryLocale"},
	})
	if err != nil {
		return fmt.Errorf("read the app of %s %q: %w", resourceType, parentID, err)
	}
	relatedAppID, err := typedRelationshipID(response.Data.Relationships, "app", asc.ResourceTypeApps)
	if err != nil {
		return err
	}
	if appID != "" && relatedAppID != appID {
		return &shared.AppScopeMismatchError{Err: fmt.Errorf("localization %q belongs to app %q, not %q", target.ID, relatedAppID, appID), OwnerAppID: relatedAppID, SelectedAppID: appID}
	}
	primaryLocale := ""
	for _, included := range response.Included {
		if included.Type == asc.ResourceTypeApps && included.ID == relatedAppID {
			primaryLocale = strings.TrimSpace(included.Attributes.PrimaryLocale)
		}
	}
	if primaryLocale == "" {
		return fmt.Errorf("the primary language of app %q could not be read, so nothing was deleted", relatedAppID)
	}
	if strings.EqualFold(primaryLocale, strings.TrimSpace(target.Locale)) {
		return shared.NewValidationError(fmt.Errorf("%s is the primary language of app %q, which the App Store shows where a language is missing; it was not deleted", primaryLocale, relatedAppID))
	}
	return nil
}

type deleteResourceResponse struct {
	Data struct {
		Type       asc.ResourceType `json:"type"`
		ID         string           `json:"id"`
		Attributes struct {
			Locale string `json:"locale"`
		} `json:"attributes"`
		Relationships json.RawMessage `json:"relationships"`
	} `json:"data"`
	Included []asc.Resource[asc.AppAttributes] `json:"included"`
}

func readDeleteResource(ctx context.Context, client *asc.Client, resourceType asc.ResourceType, id string, query url.Values) (*deleteResourceResponse, error) {
	body, err := client.RawRequestWithQuery(ctx, http.MethodGet, "/v1/"+string(resourceType)+"/"+url.PathEscape(id), query, nil)
	if err != nil {
		return nil, err
	}
	var response deleteResourceResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("decode %s %q: %w", resourceType, id, err)
	}
	if response.Data.Type != resourceType || response.Data.ID != id {
		return nil, fmt.Errorf("expected %s %q, got %s %q", resourceType, id, response.Data.Type, response.Data.ID)
	}
	return &response, nil
}
