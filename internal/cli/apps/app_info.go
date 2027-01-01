package apps

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// newAppsInfoCommand returns the apps info command with subcommands.
func newAppsInfoCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "apps info",
		Name:        "info",
		ShortUsage:  "asc apps info <subcommand> [flags]",
		ShortHelp:   "Manage App Store version metadata.",
		LongHelp: `Manage App Store version metadata like description, keywords, and what's new.

Examples:
  asc apps info list --app "APP_ID"
  asc apps info view --app "APP_ID"
  asc apps info view --app "APP_ID" --version "1.2.3" --platform IOS
  asc apps info edit --app "APP_ID" --locale "en-US" --whats-new "Bug fixes"`,
	},
		newAppsInfoListCommand(d),
		newAppsInfoViewCommand(d),
		newAppsInfoEditCommand(d),
		newAppsInfoRelationshipsCommand(d),
		newAppsInfoTerritoryAgeRatingsCommand(d),
	)
}

// newAppsInfoViewCommand returns the view subcommand.
func newAppsInfoViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("apps info view", flag.ExitOnError)

	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID (or ASC_APP_ID env)")
	shared.BindFlagAlias(fs, "app-id", "app")
	infoID := shared.BindResourceIDFlag(fs, "info-id", "appInfos", "App Info ID (optional override)")
	shared.BindFlagAlias(fs, "app-info", "info-id")
	shared.BindFlagAlias(fs, "app-info-id", "info-id")
	shared.BindFlagAlias(fs, "id", "info-id")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (optional override)")
	version := fs.String("version", "", "App Store version string (optional)")
	platform := fs.String("platform", "", "Platform: IOS, MAC_OS, TV_OS, VISION_OS (required with --version)")
	state := fs.String("state", "", "Filter by app store state(s), comma-separated")
	locale := fs.String("locale", "", "Filter by locale(s), comma-separated")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	include := fs.String("include", "", "Include related resources: "+strings.Join(appInfoIncludeList(), ", "))
	includedFields := shared.BindIncludedFieldFlags(fs, map[string]string{
		"app":                     "apps",
		"appInfoLocalizations":    "appInfoLocalizations",
		"primaryCategory":         "appCategories",
		"primarySubcategoryOne":   "appCategories",
		"primarySubcategoryTwo":   "appCategories",
		"secondaryCategory":       "appCategories",
		"secondarySubcategoryOne": "appCategories",
		"secondarySubcategoryTwo": "appCategories",
	})
	fields := fs.String("fields", "", "Sparse app info fields: "+strings.Join(shared.AppInfoSparseFields, ", ")+" (kidsAgeBand is deprecated; removed from API 4.5; prefer asc age-rating view)")
	ageRatingFields := fs.String("age-rating-fields", "", "Sparse fields for included age rating declaration: "+strings.Join(shared.AgeRatingDeclarationSparseFields, ", "))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc apps info view [flags]",
		ShortHelp:  "View app store version localization metadata.",
		LongHelp: `Get App Store version localization metadata.

If multiple versions exist and no --version-id/--version is provided, the most
recently created version is used. With --info-id, it shows that app info
instead.

Examples:
  asc apps info view --app "APP_ID"
  asc apps info view --app "APP_ID" --version "1.2.3" --platform IOS
  asc apps info view --version-id "VERSION_ID"
  asc apps info view --info-id "APP_INFO_ID"
  asc apps info view --info-id "APP_INFO_ID" --fields state,primaryCategory
  asc apps info view --info-id "APP_INFO_ID" --age-rating-fields socialMedia,socialMediaAgeRestricted
  asc apps info view --info-id "APP_INFO_ID" --include "ageRatingDeclaration"
  asc apps info view --app "APP_ID" --include "appInfoLocalizations,primaryCategory"
  asc apps info view --app "APP_ID" --locale "en-US" --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "apps info view", 200, "fields", "age-rating-fields", "locale"); err != nil {
				return err
			}
			infoIDValue := strings.TrimSpace(*infoID)
			if strings.TrimSpace(*version) != "" && strings.TrimSpace(*versionID) != "" {
				return d.InvalidUsageError("--version and --version-id are mutually exclusive")
			}

			appSelector := d.ResolveAppSelector(*appID).ForRead(infoIDValue, *versionID)
			resolvedAppID := appSelector.Value
			if strings.TrimSpace(*versionID) == "" && resolvedAppID == "" && infoIDValue == "" && strings.TrimSpace(*next) == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app or --info-id is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("")
			}

			includeValues, err := normalizeAppInfoInclude(*include)
			if err != nil {
				return d.UsageErr(err)
			}
			included, err := includedFields.ResolveWith(d, "apps info view", *next, includeValues)
			if err != nil {
				return err
			}
			fieldValues, err := normalizeSparseField(fs, *fields, shared.AppInfoSparseFields, "--fields")
			if err != nil {
				return d.UsageErr(err)
			}
			ageRatingFieldValues, err := normalizeSparseField(fs, *ageRatingFields, shared.AgeRatingDeclarationSparseFields, "--age-rating-fields")
			if err != nil {
				return d.UsageErr(err)
			}
			if len(ageRatingFieldValues) > 0 {
				includeValues = addInclude(includeValues, "ageRatingDeclaration")
			}
			appInfoMode := len(includeValues) > 0 || len(fieldValues) > 0 || infoIDValue != ""

			platforms, err := shared.NormalizeAppStoreVersionPlatforms(*platform)
			if err != nil {
				return d.UsageErr(err)
			}
			states, err := shared.NormalizeAppStoreVersionStates(*state)
			if err != nil {
				return d.UsageErr(err)
			}
			if err := shared.ValidateAppStoreVersionStateFilterCombination(states); err != nil {
				return d.UsageErr(err)
			}
			if err := validateAppInfoVersionPlatform(d, *version, platforms); err != nil {
				return err
			}
			if strings.TrimSpace(*next) != "" && resolvedAppID == "" && strings.TrimSpace(*versionID) == "" {
				for _, name := range []string{"version", "platform", "state"} {
					if strings.TrimSpace(fs.Lookup(name).Value.String()) != "" {
						return shared.WithDiagnostic(d.InvalidUsageErrorf("apps info view: --%s cannot be checked against --next without --app; add --app, or leave --%s out", name, name), shared.DiagnosticConflictingInput, "--"+name)
					}
				}
			}

			if appInfoMode {
				if strings.TrimSpace(*versionID) != "" ||
					strings.TrimSpace(*version) != "" ||
					strings.TrimSpace(*platform) != "" ||
					strings.TrimSpace(*state) != "" ||
					strings.TrimSpace(*locale) != "" ||
					*limit != 0 ||
					strings.TrimSpace(*next) != "" ||
					*paginate {
					flagName := "--include"
					if len(fieldValues) > 0 {
						flagName = "--fields"
					} else if len(ageRatingFieldValues) > 0 {
						flagName = "--age-rating-fields"
					} else if len(includeValues) == 0 {
						flagName = "--info-id"
					}
					return shared.WithDiagnostic(d.InvalidUsageErrorf("%s cannot be used with version localization flags", flagName), shared.DiagnosticConflictingInput, flagName)
				}
			}

			d.WarnDeprecatedAppInfoFields(fieldValues, "")

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("apps info view: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			readCtx := requestCtx
			// A default app does not limit the version, but a selected app keeps
			// redirects and foreign cursors refused.
			scopedRead := d.ResolveAppID(*appID) != ""
			if scopedRead {
				readCtx = asc.WithNoRedirectReads(requestCtx)
			}
			cursorOnly := strings.TrimSpace(*next) != "" && strings.TrimSpace(*versionID) == "" && strings.TrimSpace(*version) == ""

			if resolvedAppID != "" && !cursorOnly {
				resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
				if err != nil {
					return fmt.Errorf("apps info view: resolve app: %w", err)
				}
			}

			if appInfoMode {
				appInfoIDValue, err := d.ResolveAppInfoIDWithFlag(readCtx, client, resolvedAppID, infoIDValue, "--info-id")
				if err != nil {
					return fmt.Errorf("apps info view: %w", withInfoIDNotFoundHint(err, infoIDValue))
				}

				resp, err := client.GetAppInfo(
					readCtx, appInfoIDValue,
					asc.WithAppInfoFields(fieldValues),
					asc.WithAppInfoAgeRatingDeclarationFields(ageRatingFieldValues),
					asc.WithAppInfoInclude(includeValues),
					asc.WithIncludedFields[asc.AppInfoOption](included),
				)
				if err != nil {
					return fmt.Errorf("apps info view: %w", withInfoIDNotFoundHint(err, infoIDValue))
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			nextURLValue := strings.TrimSpace(*next)
			versionResourceID := ""
			if resolvedAppID != "" && cursorOnly {
				cursorVersionID, err := appStoreVersionLocalizationCursorID(nextURLValue)
				if err != nil {
					return d.UsageErr(fmt.Errorf("apps info view: %w", err))
				}
				expectedPath := fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionLocalizations", cursorVersionID)
				nextURLValue, err = client.ValidateNoRedirectReadContinuation(readCtx, nextURLValue, expectedPath)
				if err != nil {
					return d.UsageErr(fmt.Errorf("apps info view: %w", err))
				}
				_, versionResource, err := shared.ResolveAppStoreVersionForRead(readCtx, client, appSelector, cursorVersionID, "")
				if err != nil {
					return fmt.Errorf("apps info view: %w", err)
				}
				if len(platforms) > 0 && !slices.Contains(platforms, string(versionResource.Attributes.Platform)) {
					return d.InvalidUsageErrorf("apps info view: cursor version platform %q does not match --platform", versionResource.Attributes.Platform)
				}
				if !appInfoCursorMatchesStates(versionResource.Attributes, states) {
					return d.UsageError("apps info view: cursor version does not match --state")
				}
				versionResourceID = versionResource.ID
			} else if resolvedAppID != "" || strings.TrimSpace(*versionID) != "" {
				versionResource, err := resolveAppStoreVersionForAppInfo(
					readCtx,
					client,
					resolvedAppID,
					strings.TrimSpace(*versionID),
					strings.TrimSpace(*version),
					platforms,
					states,
					shared.VersionAndPlatformRetryCommand,
				)
				if err != nil {
					return fmt.Errorf("apps info view: %w", err)
				}
				versionResourceID = versionResource.ID
			}

			if scopedRead && nextURLValue != "" {
				expectedPath := fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionLocalizations", versionResourceID)
				canonicalURL, err := client.ValidateNoRedirectReadContinuation(readCtx, nextURLValue, expectedPath)
				if err != nil {
					return d.UsageErr(fmt.Errorf("apps info view: %w", err))
				}
				nextURLValue = canonicalURL
			}

			opts := []asc.AppStoreVersionLocalizationsOption{
				asc.Limit[asc.AppStoreVersionLocalizationsOption](*limit),
				asc.NextURL[asc.AppStoreVersionLocalizationsOption](nextURLValue),
			}
			locales := shared.SplitCSV(*locale)
			if len(locales) > 0 {
				opts = append(opts, asc.WithAppStoreVersionLocalizationLocales(locales))
			}

			if *paginate {
				paginateOpts := append(opts, asc.Limit[asc.AppStoreVersionLocalizationsOption](200))
				firstPage, err := client.GetAppStoreVersionLocalizations(readCtx, versionResourceID, paginateOpts...)
				if err != nil {
					return fmt.Errorf("apps info view: failed to fetch: %w", err)
				}

				resp, err := asc.PaginateAll(readCtx, firstPage, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					expectedPath := fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionLocalizations", versionResourceID)
					canonicalURL, err := client.ValidateNoRedirectReadContinuation(pageCtx, nextURL, expectedPath)
					if err != nil {
						return nil, err
					}
					return client.GetAppStoreVersionLocalizations(pageCtx, versionResourceID, asc.NextURL[asc.AppStoreVersionLocalizationsOption](canonicalURL))
				})
				if err != nil {
					return fmt.Errorf("apps info view: %w", err)
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetAppStoreVersionLocalizations(readCtx, versionResourceID, opts...)
			if err != nil {
				return fmt.Errorf("apps info view: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func validateAppInfoVersionPlatform(d *shared.Deps, version string, platforms []string) error {
	if strings.TrimSpace(version) == "" || len(platforms) == 1 {
		return nil
	}
	fmt.Fprintln(d.IO.ErrOut, "Error: --platform is required with --version")
	return shared.WithJSONRecoveryHint(
		shared.MissingRequiredUsageError("--platform"),
		"Pass exactly one --platform with --version, for example --platform IOS.",
	)
}

func appStoreVersionLocalizationCursorID(nextValue string) (string, error) {
	parsed, err := url.Parse(nextValue)
	if err != nil || (parsed.Scheme == "" && !strings.HasPrefix(parsed.Path, "/")) {
		return "", fmt.Errorf("--next must be an App Store Connect URL")
	}
	parts := strings.Split(parsed.Path, "/")
	if len(parts) != 5 || parts[0] != "" || parts[1] != "v1" || parts[2] != "appStoreVersions" || parts[4] != "appStoreVersionLocalizations" {
		return "", fmt.Errorf("--next must target /v1/appStoreVersions/{id}/appStoreVersionLocalizations")
	}
	versionID := parts[3]
	if versionID == "" || versionID == "." || versionID == ".." || strings.Contains(versionID, "%") {
		return "", fmt.Errorf("--next must contain an app store version ID")
	}
	return versionID, nil
}

const clearPromotionalTextAdvice = "to remove the promotional text, run: asc localizations update --version VERSION_ID --locale LOCALE --clear-promotional-text --confirm"

// newAppsInfoEditCommand returns the edit subcommand.
func newAppsInfoEditCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("apps info edit", flag.ExitOnError)

	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID (or ASC_APP_ID env)")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (optional override)")
	version := fs.String("version", "", "App Store version string (optional)")
	platform := fs.String("platform", "", "Platform: IOS, MAC_OS, TV_OS, VISION_OS (required with --version)")
	state := shared.OnceCSVFlag(fs, "state", "", "Filter by app store state(s), comma-separated")
	locale := fs.String("locale", "", "Locale (e.g., en-US)")
	copyFromLocale := fs.String("copy-from-locale", "", "Copy submit-required fields (description, keywords, support-url) from this locale when missing")
	locales := shared.OnceCSVFlag(fs, "locales", "", "Locales (comma-separated, e.g., en-US,de-DE)")
	fromDir := fs.String("from-dir", "", "Directory with per-locale JSON files (<locale>.json)")
	dryRun := fs.Bool("dry-run", false, "Show planned per-locale actions without writing changes")
	description := fs.String("description", "", "App description")
	keywords := fs.String("keywords", "", "Keywords (comma-separated)")
	supportURL := fs.String("support-url", "", "Support URL")
	marketingURL := fs.String("marketing-url", "", "Marketing URL")
	promotionalText := fs.String("promotional-text", "", "Promotional text")
	whatsNew := fs.String("whats-new", "", "What's New text")
	shared.AllowBlankFlags(fs, "description", "keywords", "support-url", "marketing-url", "promotional-text", "whats-new")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "edit",
		ShortUsage: "asc apps info edit [flags]",
		ShortHelp:  "Create or update app store version metadata.",
		LongHelp: `Create or update App Store version metadata.

Name, subtitle, and privacy policy URL are app information. Edit them with
asc localizations update --app APP_ID --type app-info --locale LOCALE.

Examples:
  asc apps info edit --app "APP_ID" --locale "en-US" --whats-new "Bug fixes"
  asc apps info edit --app "APP_ID" --locale "fr-FR" --copy-from-locale "en-US" --whats-new "Corrections"
  asc apps info edit --app "APP_ID" --version "1.2.3" --platform IOS --locale "en-US" --description "New release"
  asc apps info edit --app "APP_ID" --version "1.2.3" --platform IOS --locales "en-US,de-DE" --whats-new "Bug fixes"
  asc apps info edit --app "APP_ID" --version "1.2.3" --platform IOS --from-dir "./metadata/version/1.2.3"
  asc apps info edit --app "APP_ID" --locales "en-US,de-DE" --whats-new "Bug fixes" --dry-run`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*version) != "" && strings.TrimSpace(*versionID) != "" {
				return d.InvalidUsageError("--version and --version-id are mutually exclusive")
			}

			appSelector := d.ResolveAppSelector(*appID)
			resolvedAppID := appSelector.Value
			if strings.TrimSpace(*versionID) == "" && resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("")
			}

			platforms, err := shared.NormalizeAppStoreVersionPlatforms(*platform)
			if err != nil {
				return d.UsageErr(err)
			}
			states, err := shared.NormalizeAppStoreVersionStates(*state)
			if err != nil {
				return d.UsageErr(err)
			}
			if err := shared.ValidateAppStoreVersionStateFilterCombination(states); err != nil {
				return d.UsageErr(err)
			}
			if err := d.RejectBlankFlags(fs, "version", "version-id", "platform", "state"); err != nil {
				return err
			}
			if err := validateAppInfoVersionPlatform(d, *version, platforms); err != nil {
				return err
			}

			localeValue := strings.TrimSpace(*locale)
			localesValue := shared.SplitUniqueCSV(*locales)
			fromDirValue := strings.TrimSpace(*fromDir)
			if localeValue != "" && len(localesValue) > 0 {
				return d.InvalidUsageError("--locale and --locales are mutually exclusive")
			}
			for i, value := range localesValue {
				if shared.ContainsFoldTrimmed(localesValue[:i], value) {
					return shared.WithDiagnostic(d.InvalidUsageErrorf("--locales names %s more than once", value), shared.DiagnosticInvalidInput, "--locales")
				}
			}
			if fromDirValue != "" {
				if localeValue != "" || len(localesValue) > 0 {
					return d.InvalidUsageError("--from-dir cannot be used with --locale or --locales")
				}
			}
			if fromDirValue == "" && localeValue == "" && len(localesValue) == 0 {
				return d.RequiredFlag("--locale")
			}
			if localeValue != "" {
				if err := shared.ValidateBuildLocalizationLocale(localeValue); err != nil {
					return d.UsageErr(err)
				}
			}
			for _, localeItem := range localesValue {
				if err := shared.ValidateBuildLocalizationLocale(localeItem); err != nil {
					return d.UsageErr(err)
				}
			}
			copyFromLocaleValue := strings.TrimSpace(*copyFromLocale)
			if copyFromLocaleValue != "" {
				if err := shared.ValidateBuildLocalizationLocale(copyFromLocaleValue); err != nil {
					return d.UsageErr(err)
				}
				if localeValue == "" || len(localesValue) > 0 || fromDirValue != "" || *dryRun {
					return d.UsageError("--copy-from-locale can only be used with --locale in single-locale mode")
				}
				if strings.EqualFold(copyFromLocaleValue, localeValue) {
					return d.InvalidUsageError("--copy-from-locale must be different from --locale")
				}
			}

			// Trim the flags themselves, so a blank value is reported as empty below.
			for _, value := range []*string{description, keywords, supportURL, marketingURL, promotionalText, whatsNew} {
				*value = strings.TrimSpace(*value)
			}
			inlineAttrs := asc.AppStoreVersionLocalizationAttributes{
				Description:     *description,
				Keywords:        *keywords,
				SupportURL:      *supportURL,
				MarketingURL:    *marketingURL,
				PromotionalText: *promotionalText,
				WhatsNew:        *whatsNew,
			}
			hasInlineUpdates := appInfoSetHasAnyUpdates(inlineAttrs)
			if fromDirValue != "" && hasInlineUpdates {
				return d.InvalidUsageError("--from-dir cannot be used with inline update flags")
			}
			if fromDirValue == "" && !hasInlineUpdates && copyFromLocaleValue == "" {
				if shared.FlagProvided(fs, "promotional-text") && *promotionalText == "" {
					return shared.WithDiagnostic(d.UsageError("--promotional-text is empty; "+clearPromotionalTextAdvice), shared.DiagnosticInvalidInput, "--promotional-text")
				}
				return d.UpdateFlagRequired(fs, copyFromLocale, fromDir, description, keywords, supportURL, marketingURL, promotionalText, whatsNew)
			}
			if err := shared.ValidateVersionLocalizationAttributes(inlineAttrs); err != nil {
				return d.UsageErr(err)
			}
			d.WarnEmptyUpdateFlags(fs, map[string]string{"promotional-text": clearPromotionalTextAdvice},
				"description", "keywords", "support-url", "marketing-url", "promotional-text", "whats-new")

			var valuesByLocale map[string]asc.AppStoreVersionLocalizationAttributes
			if fromDirValue != "" {
				valuesByLocale, err = readAppInfoSetLocalesFromDir(fromDirValue)
				if err != nil {
					return d.UsageErr(err)
				}
				if err := shared.ValidateVersionLocalizationAttributesByLocale(valuesByLocale); err != nil {
					return d.UsageErr(err)
				}
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("apps info edit: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			readCtx := requestCtx
			if resolvedAppID != "" {
				readCtx = asc.WithNoRedirectReads(requestCtx)
			}

			if resolvedAppID != "" {
				resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
				if err != nil {
					return fmt.Errorf("apps info edit: resolve app: %w", err)
				}
			}

			versionResource, err := resolveAppStoreVersionForAppInfo(
				readCtx,
				client,
				resolvedAppID,
				strings.TrimSpace(*versionID),
				strings.TrimSpace(*version),
				platforms,
				states,
				nil,
			)
			if err != nil {
				return fmt.Errorf("apps info edit: %w", err)
			}
			submitOpts := shared.SubmitReadinessOptions{}

			// Keep existing single-locale output compatibility unless batch planning is explicitly requested.
			if fromDirValue == "" && len(localesValue) == 0 && localeValue != "" && !*dryRun {
				if appInfoSetValuesNeedUpdateContext(inlineAttrs) {
					submitOpts = shared.ResolveSubmitReadinessOptionsForVersionBestEffort(
						readCtx,
						client,
						versionResource.ID,
						resolvedAppID,
						string(versionResource.Attributes.Platform),
					)
				}
				err := runAppInfoSetSingleLocale(d,
					readCtx,
					client,
					versionResource.ID,
					localeValue,
					copyFromLocaleValue,
					inlineAttrs,
					submitOpts,
					output,
				)
				if line, hint := appInfoEditRecovery(readCtx, client, resolvedAppID, versionResource, err); line != "" {
					err = shared.WithRecoveryHints(err, line, hint)
				}
				return err
			}

			if fromDirValue == "" {
				targetLocales := make([]string, 0, len(localesValue)+1)
				if localeValue != "" {
					targetLocales = append(targetLocales, localeValue)
				}
				targetLocales = append(targetLocales, localesValue...)
				valuesByLocale = make(map[string]asc.AppStoreVersionLocalizationAttributes, len(targetLocales))
				for _, targetLocale := range targetLocales {
					valuesByLocale[targetLocale] = inlineAttrs
				}
			}
			if appInfoSetBatchNeedsUpdateContext(valuesByLocale) {
				submitOpts = shared.ResolveSubmitReadinessOptionsForVersionBestEffort(
					readCtx,
					client,
					versionResource.ID,
					resolvedAppID,
					string(versionResource.Attributes.Platform),
				)
			}

			batchResult, warnings, batchErr := runAppInfoSetBatch(
				readCtx,
				client,
				resolvedAppID,
				versionResource.ID,
				valuesByLocale,
				submitOpts,
				*dryRun,
			)
			if batchErr != nil && batchResult == nil {
				return fmt.Errorf("apps info edit: %w", batchErr)
			}
			if err := d.PrintOutput(batchResult, *output.Output, *output.Pretty); err != nil {
				return err
			}
			if err := shared.PrintSubmitReadinessCreateWarnings(d.IO.ErrOut, warnings); err != nil {
				return err
			}
			if batchResult.Failed > 0 {
				summaryErr := shared.NewBatchWriteError(fmt.Sprintf("apps info edit: %d locale(s) failed", batchResult.Failed), batchErr)
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n", summaryErr.Error())
				if line, hint := appInfoEditRecovery(readCtx, client, resolvedAppID, versionResource, batchErr); line != "" {
					d.PrintHint(line)
					summaryErr = shared.WithRecoveryHints(summaryErr, line, hint)
				}
				return shared.NewStderrReportedError(summaryErr)
			}
			return nil
		},
	}
}

func runAppInfoSetSingleLocale(
	d *shared.Deps,
	ctx context.Context,
	client *asc.Client,
	versionID string,
	locale string,
	copyFromLocale string,
	attrs asc.AppStoreVersionLocalizationAttributes,
	submitOpts shared.SubmitReadinessOptions,
	output shared.OutputFlags,
) error {
	localizationOpts := []asc.AppStoreVersionLocalizationsOption{
		asc.Limit[asc.AppStoreVersionLocalizationsOption](200),
		asc.WithAppStoreVersionLocalizationLocales(appInfoSetRequestedLocales(locale, copyFromLocale)),
	}
	localizations, err := client.GetAppStoreVersionLocalizations(ctx, versionID, localizationOpts...)
	if err != nil {
		return fmt.Errorf("apps info edit: failed to fetch localizations: %w", err)
	}

	targetLocalization, targetExists := findAppInfoSetLocalizationByLocale(localizations.Data, locale)

	descriptionValue := strings.TrimSpace(attrs.Description)
	keywordsValue := strings.TrimSpace(attrs.Keywords)
	supportURLValue := strings.TrimSpace(attrs.SupportURL)
	marketingURLValue := strings.TrimSpace(attrs.MarketingURL)
	promotionalTextValue := strings.TrimSpace(attrs.PromotionalText)
	whatsNewValue := strings.TrimSpace(attrs.WhatsNew)

	var sourceLocalization asc.Resource[asc.AppStoreVersionLocalizationAttributes]
	if copyFromLocale != "" {
		var found bool
		sourceLocalization, found = findAppInfoSetLocalizationByLocale(localizations.Data, copyFromLocale)
		if !found {
			return fmt.Errorf("apps info edit: --copy-from-locale %q was not found for this app version", copyFromLocale)
		}
		if shouldBackfillAppInfoSetField(descriptionValue, targetExists, targetLocalization.Attributes.Description) {
			descriptionValue = strings.TrimSpace(sourceLocalization.Attributes.Description)
		}
		if shouldBackfillAppInfoSetField(keywordsValue, targetExists, targetLocalization.Attributes.Keywords) {
			keywordsValue = strings.TrimSpace(sourceLocalization.Attributes.Keywords)
		}
		if shouldBackfillAppInfoSetField(supportURLValue, targetExists, targetLocalization.Attributes.SupportURL) {
			supportURLValue = strings.TrimSpace(sourceLocalization.Attributes.SupportURL)
		}
	}

	updateAttrs := applyAppInfoSetValues(
		asc.AppStoreVersionLocalizationAttributes{},
		descriptionValue,
		keywordsValue,
		supportURLValue,
		marketingURLValue,
		promotionalTextValue,
		whatsNewValue,
	)

	effectiveAttrs := asc.AppStoreVersionLocalizationAttributes{Locale: locale}
	if targetExists {
		effectiveAttrs = targetLocalization.Attributes
		effectiveAttrs.Locale = locale
	}
	effectiveAttrs = applyAppInfoSetValues(
		effectiveAttrs,
		descriptionValue,
		keywordsValue,
		supportURLValue,
		marketingURLValue,
		promotionalTextValue,
		whatsNewValue,
	)

	if !targetExists {
		if !submitOpts.RequireWhatsNew && strings.TrimSpace(effectiveAttrs.WhatsNew) == "" {
			submitOpts = shared.ResolveSubmitReadinessOptionsForVersionBestEffort(ctx, client, versionID, "", "")
		}
		updateAttrs.Locale = locale
		resp, createErr := client.CreateAppStoreVersionLocalization(ctx, versionID, updateAttrs.CreateAttributes())
		if createErr != nil {
			if !appInfoSetIsConflictError(createErr) {
				return fmt.Errorf("apps info edit: %w", createErr)
			}
			refetchedLocalization, found, fetchErr := fetchAppInfoSetLocalizationByLocale(ctx, client, versionID, locale)
			if fetchErr != nil {
				return fmt.Errorf("apps info edit: create conflicted and failed to refetch localization: %w", fetchErr)
			}
			if !found {
				return fmt.Errorf("apps info edit: %w", createErr)
			}
			targetLocalization = refetchedLocalization
			effectiveAttrs = targetLocalization.Attributes
			effectiveAttrs.Locale = locale
			if copyFromLocale != "" {
				descriptionValue = strings.TrimSpace(attrs.Description)
				keywordsValue = strings.TrimSpace(attrs.Keywords)
				supportURLValue = strings.TrimSpace(attrs.SupportURL)
				marketingURLValue = strings.TrimSpace(attrs.MarketingURL)
				promotionalTextValue = strings.TrimSpace(attrs.PromotionalText)
				whatsNewValue = strings.TrimSpace(attrs.WhatsNew)
				if shouldBackfillAppInfoSetField(descriptionValue, true, targetLocalization.Attributes.Description) {
					descriptionValue = strings.TrimSpace(sourceLocalization.Attributes.Description)
				}
				if shouldBackfillAppInfoSetField(keywordsValue, true, targetLocalization.Attributes.Keywords) {
					keywordsValue = strings.TrimSpace(sourceLocalization.Attributes.Keywords)
				}
				if shouldBackfillAppInfoSetField(supportURLValue, true, targetLocalization.Attributes.SupportURL) {
					supportURLValue = strings.TrimSpace(sourceLocalization.Attributes.SupportURL)
				}
			}
			updateAttrs = applyAppInfoSetValues(
				asc.AppStoreVersionLocalizationAttributes{},
				descriptionValue,
				keywordsValue,
				supportURLValue,
				marketingURLValue,
				promotionalTextValue,
				whatsNewValue,
			)
			effectiveAttrs = applyAppInfoSetValues(
				effectiveAttrs,
				descriptionValue,
				keywordsValue,
				supportURLValue,
				marketingURLValue,
				promotionalTextValue,
				whatsNewValue,
			)
		} else {
			if err := d.PrintOutput(resp, *output.Output, *output.Pretty); err != nil {
				return err
			}
			if warning, ok := shared.SubmitReadinessCreateWarningForLocaleWithOptions(locale, effectiveAttrs, shared.SubmitReadinessCreateModeApplied, submitOpts); ok {
				return shared.PrintSubmitReadinessCreateWarnings(d.IO.ErrOut, []shared.SubmitReadinessCreateWarning{warning})
			}
			return nil
		}
	}

	localizationID := strings.TrimSpace(targetLocalization.ID)
	if localizationID == "" {
		return fmt.Errorf("apps info edit: localization id is empty")
	}
	resp, updateErr := client.UpdateAppStoreVersionLocalization(ctx, localizationID, updateAttrs.UpdateAttributes())
	if updateErr != nil {
		return fmt.Errorf("apps info edit: %w", updateErr)
	}
	if err := d.PrintOutput(resp, *output.Output, *output.Pretty); err != nil {
		return err
	}
	if !targetExists {
		if warning, ok := shared.SubmitReadinessCreateWarningForLocaleWithOptions(locale, effectiveAttrs, shared.SubmitReadinessCreateModeApplied, submitOpts); ok {
			return shared.PrintSubmitReadinessCreateWarnings(d.IO.ErrOut, []shared.SubmitReadinessCreateWarning{warning})
		}
		return nil
	}
	warnAppInfoSetSubmitIncompleteLocale(d, locale, effectiveAttrs, submitOpts)
	return nil
}

func runAppInfoSetBatch(
	ctx context.Context,
	client *asc.Client,
	appID string,
	versionID string,
	valuesByLocale map[string]asc.AppStoreVersionLocalizationAttributes,
	submitOpts shared.SubmitReadinessOptions,
	dryRun bool,
) (*asc.AppInfoSetBatchResult, []shared.SubmitReadinessCreateWarning, error) {
	if len(valuesByLocale) == 0 {
		return nil, nil, fmt.Errorf("no locales to update")
	}

	localizations, err := client.GetAppStoreVersionLocalizations(
		ctx,
		versionID,
		asc.Limit[asc.AppStoreVersionLocalizationsOption](200),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch localizations: %w", err)
	}

	existingByLocale := make(map[string]string, len(localizations.Data))
	for _, localization := range localizations.Data {
		locale := strings.ToLower(strings.TrimSpace(localization.Attributes.Locale))
		if locale == "" {
			continue
		}
		existingByLocale[locale] = strings.TrimSpace(localization.ID)
	}

	locales := make([]string, 0, len(valuesByLocale))
	for locale := range valuesByLocale {
		locales = append(locales, locale)
	}
	sort.Strings(locales)

	results := make([]asc.AppInfoSetLocaleResult, len(locales))
	if dryRun {
		warnings := make([]shared.SubmitReadinessCreateWarning, 0, len(locales))
		for idx, locale := range locales {
			existingID := existingByLocale[strings.ToLower(locale)]
			action := "create"
			if existingID != "" {
				action = "update"
			}
			results[idx] = asc.AppInfoSetLocaleResult{
				Locale:         locale,
				Action:         action,
				Status:         "planned",
				LocalizationID: existingID,
			}
			if existingID == "" {
				if warning, ok := shared.SubmitReadinessCreateWarningForLocaleWithOptions(locale, valuesByLocale[locale], shared.SubmitReadinessCreateModePlanned, submitOpts); ok {
					warnings = append(warnings, warning)
				}
			}
		}
		return buildAppInfoSetBatchResult(appID, versionID, true, results), shared.NormalizeSubmitReadinessCreateWarnings(warnings), nil
	}

	workers := len(locales)
	if workers > 4 {
		workers = 4
	}
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	createWarningAttrs := make([]asc.AppStoreVersionLocalizationAttributes, len(locales))
	failures := make([]error, len(locales))
	for idx, locale := range locales {
		idx := idx
		locale := locale
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			attrs := valuesByLocale[locale]
			existingID := existingByLocale[strings.ToLower(locale)]
			action := "create"
			if existingID != "" {
				action = "update"
			}

			localeResult := asc.AppInfoSetLocaleResult{
				Locale: locale,
				Action: action,
				Status: "success",
			}
			effectiveCreateAttrs := attrs
			effectiveCreateAttrs.Locale = locale

			if existingID == "" {
				attrs.Locale = locale
				resp, createErr := client.CreateAppStoreVersionLocalization(ctx, versionID, attrs.CreateAttributes())
				if createErr != nil {
					if !appInfoSetIsConflictError(createErr) {
						failures[idx] = createErr
						localeResult.Status = "failed"
						localeResult.Error = createErr.Error()
						results[idx] = localeResult
						return
					}
					refetchedLocalization, found, fetchErr := fetchAppInfoSetLocalizationByLocale(ctx, client, versionID, locale)
					if fetchErr != nil {
						failures[idx] = fetchErr
						localeResult.Status = "failed"
						localeResult.Error = fetchErr.Error()
						results[idx] = localeResult
						return
					}
					if !found {
						failures[idx] = createErr
						localeResult.Status = "failed"
						localeResult.Error = createErr.Error()
						results[idx] = localeResult
						return
					}
					existingID = strings.TrimSpace(refetchedLocalization.ID)
					action = "update"
					localeResult.Action = action
					effectiveCreateAttrs = applyAppInfoSetValues(
						refetchedLocalization.Attributes,
						attrs.Description,
						attrs.Keywords,
						attrs.SupportURL,
						attrs.MarketingURL,
						attrs.PromotionalText,
						attrs.WhatsNew,
					)
					effectiveCreateAttrs.Locale = locale
				} else {
					localeResult.LocalizationID = strings.TrimSpace(resp.Data.ID)
					createWarningAttrs[idx] = effectiveCreateAttrs
					results[idx] = localeResult
					return
				}
			}

			resp, updateErr := client.UpdateAppStoreVersionLocalization(ctx, existingID, attrs.UpdateAttributes())
			if updateErr != nil {
				failures[idx] = updateErr
				localeResult.Status = "failed"
				localeResult.Error = updateErr.Error()
				localeResult.LocalizationID = existingID
				results[idx] = localeResult
				return
			}
			localizationID := strings.TrimSpace(resp.Data.ID)
			if localizationID == "" {
				localizationID = existingID
			}
			localeResult.LocalizationID = localizationID
			if existingByLocale[strings.ToLower(locale)] == "" {
				createWarningAttrs[idx] = effectiveCreateAttrs
			}
			results[idx] = localeResult
		}()
	}
	wg.Wait()

	warnings := make([]shared.SubmitReadinessCreateWarning, 0, len(locales))
	var refused, firstFailure error
	for idx, locale := range locales {
		refused = shared.KeepReadOnlyRefusal(refused, failures[idx])
		firstFailure = cmp.Or(firstFailure, failures[idx])
		if existingByLocale[strings.ToLower(locale)] != "" || results[idx].Status != "success" {
			continue
		}
		if warning, ok := shared.SubmitReadinessCreateWarningForLocaleWithOptions(locale, createWarningAttrs[idx], shared.SubmitReadinessCreateModeApplied, submitOpts); ok {
			warnings = append(warnings, warning)
		}
	}

	return buildAppInfoSetBatchResult(appID, versionID, false, results), shared.NormalizeSubmitReadinessCreateWarnings(warnings), cmp.Or(refused, firstFailure)
}

func fetchAppInfoSetLocalizationByLocale(ctx context.Context, client *asc.Client, versionID, locale string) (asc.Resource[asc.AppStoreVersionLocalizationAttributes], bool, error) {
	localizations, err := client.GetAppStoreVersionLocalizations(
		ctx,
		versionID,
		asc.Limit[asc.AppStoreVersionLocalizationsOption](200),
		asc.WithAppStoreVersionLocalizationLocales([]string{locale}),
	)
	if err != nil {
		return asc.Resource[asc.AppStoreVersionLocalizationAttributes]{}, false, err
	}
	localization, found := findAppInfoSetLocalizationByLocale(localizations.Data, locale)
	return localization, found, nil
}

func appInfoSetIsConflictError(err error) bool {
	var apiErr *asc.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict
}

func buildAppInfoSetBatchResult(appID string, versionID string, dryRun bool, results []asc.AppInfoSetLocaleResult) *asc.AppInfoSetBatchResult {
	result := &asc.AppInfoSetBatchResult{
		AppID:     strings.TrimSpace(appID),
		VersionID: strings.TrimSpace(versionID),
		DryRun:    dryRun,
		Total:     len(results),
		Results:   results,
	}
	for _, item := range results {
		switch item.Status {
		case "failed":
			result.Failed++
		case "planned":
			result.Planned++
		default:
			result.Succeeded++
		}
	}
	return result
}

func appInfoSetHasAnyUpdates(attrs asc.AppStoreVersionLocalizationAttributes) bool {
	return strings.TrimSpace(attrs.Description) != "" ||
		strings.TrimSpace(attrs.Keywords) != "" ||
		strings.TrimSpace(attrs.SupportURL) != "" ||
		strings.TrimSpace(attrs.MarketingURL) != "" ||
		strings.TrimSpace(attrs.PromotionalText) != "" ||
		strings.TrimSpace(attrs.WhatsNew) != ""
}

func appInfoSetValuesNeedUpdateContext(attrs asc.AppStoreVersionLocalizationAttributes) bool {
	return strings.TrimSpace(attrs.WhatsNew) == ""
}

func appInfoSetBatchNeedsUpdateContext(valuesByLocale map[string]asc.AppStoreVersionLocalizationAttributes) bool {
	for _, attrs := range valuesByLocale {
		if appInfoSetValuesNeedUpdateContext(attrs) {
			return true
		}
	}
	return false
}

func readAppInfoSetLocalesFromDir(dirPath string) (map[string]asc.AppStoreVersionLocalizationAttributes, error) {
	info, err := os.Stat(dirPath)
	if err != nil {
		return nil, fmt.Errorf("--from-dir path error: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("--from-dir must be a directory")
	}

	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return nil, err
	}

	valuesByLocale := make(map[string]asc.AppStoreVersionLocalizationAttributes)
	files := make(map[string]string)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}

		locale := strings.TrimSpace(strings.TrimSuffix(entry.Name(), ".json"))
		if locale == "" {
			continue
		}
		if err := shared.ValidateBuildLocalizationLocale(locale); err != nil {
			return nil, fmt.Errorf("invalid locale %q from --from-dir file %q: %w", locale, entry.Name(), err)
		}
		if other, exists := files[strings.ToLower(locale)]; exists {
			return nil, fmt.Errorf("duplicate locale %q in --from-dir (files %q and %q)", locale, other, entry.Name())
		}
		files[strings.ToLower(locale)] = entry.Name()

		path := filepath.Join(dirPath, entry.Name())
		file, err := shared.OpenExistingNoFollow(path)
		if err != nil {
			return nil, fmt.Errorf("open %q: %w", entry.Name(), err)
		}
		data, err := io.ReadAll(file)
		_ = file.Close()
		if err != nil {
			return nil, fmt.Errorf("read %q: %w", entry.Name(), err)
		}

		attrs, err := parseAppInfoSetLocaleJSON(data, entry.Name())
		if err != nil {
			return nil, err
		}
		valuesByLocale[locale] = attrs
	}

	if len(valuesByLocale) == 0 {
		return nil, fmt.Errorf("no locale JSON files found in %q", dirPath)
	}
	return valuesByLocale, nil
}

func parseAppInfoSetLocaleJSON(data []byte, fileName string) (asc.AppStoreVersionLocalizationAttributes, error) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return asc.AppStoreVersionLocalizationAttributes{}, fmt.Errorf("locale file %q is empty", fileName)
	}

	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		return asc.AppStoreVersionLocalizationAttributes{}, fmt.Errorf("invalid JSON in %q: %w", fileName, err)
	}
	if len(payload) == 0 {
		return asc.AppStoreVersionLocalizationAttributes{}, fmt.Errorf("locale file %q has no fields", fileName)
	}

	attrs := asc.AppStoreVersionLocalizationAttributes{}
	unknownKeys := make([]string, 0)
	spellings := make(map[string]string, len(payload))
	for _, key := range slices.Sorted(maps.Keys(payload)) {
		raw := payload[key]
		value, ok := raw.(string)
		if !ok {
			return asc.AppStoreVersionLocalizationAttributes{}, fmt.Errorf("field %q in %q must be a string", key, fileName)
		}
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}

		normalizedKey := strings.ToLower(strings.TrimSpace(key))
		normalizedKey = strings.ReplaceAll(normalizedKey, "-", "")
		normalizedKey = strings.ReplaceAll(normalizedKey, "_", "")
		if other, exists := spellings[normalizedKey]; exists {
			if strings.TrimSpace(payload[other].(string)) == value {
				continue
			}
			return asc.AppStoreVersionLocalizationAttributes{}, fmt.Errorf("%q and %q in %q set the same field; keep one", other, key, fileName)
		}
		spellings[normalizedKey] = key
		switch normalizedKey {
		case "description":
			attrs.Description = value
		case "keywords":
			attrs.Keywords = value
		case "supporturl":
			attrs.SupportURL = value
		case "marketingurl":
			attrs.MarketingURL = value
		case "promotionaltext":
			attrs.PromotionalText = value
		case "whatsnew":
			attrs.WhatsNew = value
		default:
			unknownKeys = append(unknownKeys, key)
		}
	}
	if len(unknownKeys) > 0 {
		return asc.AppStoreVersionLocalizationAttributes{}, fmt.Errorf("unsupported keys in %q: %s", fileName, strings.Join(unknownKeys, ", "))
	}
	if !appInfoSetHasAnyUpdates(attrs) {
		return asc.AppStoreVersionLocalizationAttributes{}, fmt.Errorf("locale file %q has no update values", fileName)
	}
	return attrs, nil
}

func appInfoSetRequestedLocales(locale, copyFromLocale string) []string {
	locales := []string{locale}
	if strings.TrimSpace(copyFromLocale) != "" {
		locales = append(locales, copyFromLocale)
	}
	return locales
}

func findAppInfoSetLocalizationByLocale(
	localizations []asc.Resource[asc.AppStoreVersionLocalizationAttributes],
	locale string,
) (asc.Resource[asc.AppStoreVersionLocalizationAttributes], bool) {
	for _, localization := range localizations {
		if strings.EqualFold(strings.TrimSpace(localization.Attributes.Locale), strings.TrimSpace(locale)) {
			return localization, true
		}
	}
	return asc.Resource[asc.AppStoreVersionLocalizationAttributes]{}, false
}

func applyAppInfoSetValues(
	attrs asc.AppStoreVersionLocalizationAttributes,
	description string,
	keywords string,
	supportURL string,
	marketingURL string,
	promotionalText string,
	whatsNew string,
) asc.AppStoreVersionLocalizationAttributes {
	if strings.TrimSpace(description) != "" {
		attrs.Description = strings.TrimSpace(description)
	}
	if strings.TrimSpace(keywords) != "" {
		attrs.Keywords = strings.TrimSpace(keywords)
	}
	if strings.TrimSpace(supportURL) != "" {
		attrs.SupportURL = strings.TrimSpace(supportURL)
	}
	if strings.TrimSpace(marketingURL) != "" {
		attrs.MarketingURL = strings.TrimSpace(marketingURL)
	}
	if strings.TrimSpace(promotionalText) != "" {
		attrs.PromotionalText = strings.TrimSpace(promotionalText)
	}
	if strings.TrimSpace(whatsNew) != "" {
		attrs.WhatsNew = strings.TrimSpace(whatsNew)
	}
	return attrs
}

func shouldBackfillAppInfoSetField(explicitValue string, targetExists bool, targetValue string) bool {
	if strings.TrimSpace(explicitValue) != "" {
		return false
	}
	if !targetExists {
		return true
	}
	return strings.TrimSpace(targetValue) == ""
}

func warnAppInfoSetSubmitIncompleteLocale(d *shared.Deps, locale string, attrs asc.AppStoreVersionLocalizationAttributes, submitOpts shared.SubmitReadinessOptions) {
	warning := shared.SubmitIncompleteLocaleWarningWithOptions(locale, attrs, submitOpts)
	if warning == "" {
		return
	}

	fmt.Fprint(d.IO.ErrOut, warning)
}

// resolveAppStoreVersionForAppInfo selects the version. Read commands pass
// readRetryCommand so a missing version gets read-only retry guidance; writes
// pass nil.
func resolveAppStoreVersionForAppInfo(
	ctx context.Context,
	client *asc.Client,
	appID string,
	versionID string,
	version string,
	platforms []string,
	states []string,
	readRetryCommand shared.AppStoreVersionRetryCommand,
) (asc.Resource[asc.AppStoreVersionAttributes], error) {
	readCtx := ctx
	if strings.TrimSpace(appID) != "" {
		readCtx = asc.WithNoRedirectReads(ctx)
	}
	if strings.TrimSpace(versionID) != "" {
		if strings.TrimSpace(appID) != "" {
			owned, err := shared.ResolveOwnedAppStoreVersionByID(readCtx, client, appID, versionID, "")
			if err != nil {
				return asc.Resource[asc.AppStoreVersionAttributes]{}, err
			}
			return owned, checkAppInfoVersionFilters(owned, platforms, states)
		}
		resp, err := client.GetAppStoreVersion(readCtx, versionID)
		if err != nil {
			return asc.Resource[asc.AppStoreVersionAttributes]{}, err
		}
		return resp.Data, checkAppInfoVersionFilters(resp.Data, platforms, states)
	}

	if strings.TrimSpace(appID) == "" {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, fmt.Errorf("app id is %w", inputerror.ErrRequired)
	}

	if strings.TrimSpace(version) != "" {
		if len(platforms) != 1 {
			return asc.Resource[asc.AppStoreVersionAttributes]{}, fmt.Errorf("--platform is %w with --version", inputerror.ErrRequired)
		}
		resolvedVersionID, _, err := shared.ResolveAppStoreVersionIDAndStateForReadWithFlag(readCtx, client, appID, strings.TrimSpace(version), platforms[0], "--version-id", readRetryCommand)
		if err != nil {
			return asc.Resource[asc.AppStoreVersionAttributes]{}, err
		}
		resp, err := client.GetAppStoreVersion(readCtx, resolvedVersionID)
		if err != nil {
			return asc.Resource[asc.AppStoreVersionAttributes]{}, err
		}
		return resp.Data, checkAppInfoVersionFilters(resp.Data, platforms, states)
	}

	opts := []asc.AppStoreVersionsOption{
		asc.Limit[asc.AppStoreVersionsOption](200),
		asc.WithAppStoreVersionsPlatforms(platforms),
		asc.WithAppStoreVersionsStates(states),
	}
	resp, err := client.GetAppStoreVersions(readCtx, appID, opts...)
	if err != nil {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, err
	}
	allPages, err := asc.PaginateAll(readCtx, resp, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		canonicalURL, err := client.ValidateNoRedirectReadContinuation(readCtx, nextURL, fmt.Sprintf("/v1/apps/%s/appStoreVersions", appID))
		if err != nil {
			return nil, err
		}
		return client.GetAppStoreVersions(pageCtx, appID, asc.NextURL[asc.AppStoreVersionsOption](canonicalURL))
	})
	if err != nil {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, err
	}
	versions, ok := allPages.(*asc.AppStoreVersionsResponse)
	if !ok {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, fmt.Errorf("unexpected app store versions response type %T", allPages)
	}
	if len(versions.Data) == 0 {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, fmt.Errorf("no app store versions found for app %q", appID)
	}

	return selectLatestAppStoreVersion(versions.Data), nil
}

func withInfoIDNotFoundHint(err error, infoID string) error {
	if infoID == "" {
		return err
	}
	return shared.WithNotFoundRecovery(err, "--info-id", "--info-id takes an app info ID, not an app ID or version ID. With an app ID, use --app APP_ID; list app infos with asc apps info list --app APP_ID.")
}

const appInfoWhatsNewHint = "App Store Connect takes no What's New on an app's first version; leave out --whats-new there. On a later version, check that it is still editable with `asc versions list --app APP_ID`."

// appInfoEditRecovery tells a version that can no longer be edited apart from a
// refused What's New: App Store Connect answers both with STATE_ERROR. It
// returns "" when neither explains err.
func appInfoEditRecovery(ctx context.Context, client *asc.Client, appID string, version asc.Resource[asc.AppStoreVersionAttributes], err error) (string, shared.JSONHint) {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if ok && shared.IsLocalizationStateConflict(err) && !strings.HasPrefix(apiErr.Code, "STATE_ERROR.DUPLICATE_NAME") {
		// The state may have changed since version was read.
		if resp, readErr := client.GetAppStoreVersion(ctx, version.ID, asc.WithAppStoreVersionInclude([]string{"app"})); readErr == nil {
			version = resp.Data
			if ownerAppID, ownerErr := asc.AppStoreVersionAppID(resp); ownerErr == nil {
				appID = ownerAppID
			}
		}
		current := shared.LocalizationVersion{
			ID:            version.ID,
			VersionString: version.Attributes.VersionString,
			Platform:      string(version.Attributes.Platform),
			State:         shared.LocalizationVersionState(version.Attributes),
		}
		if appID != "" && current.State != "" && !slices.Contains(shared.LocalizationEditableVersionStates, current.State) {
			if rows, readErr := shared.AppLocalizationVersions(ctx, client, appID, current.Platform); readErr == nil {
				line, hint, _ := shared.NotEditableVersionLocalizationFacts(appID, current, rows, func(editable shared.LocalizationVersion) (string, shared.JSONHint) {
					return fmt.Sprintf("Version %s (%s) is editable: retry with --version-id %q.", editable.VersionString, editable.State, editable.ID),
						"Choose the editable version and retry with --version-id VERSION_ID."
				})
				return line, hint
			}
		}
	}
	if shared.IsWhatsNewOnlyStateError(err) {
		return appInfoWhatsNewHint, appInfoWhatsNewHint
	}
	return "", ""
}

// checkAppInfoVersionFilters refuses a version the caller named that --platform
// or --state rules out.
func checkAppInfoVersionFilters(version asc.Resource[asc.AppStoreVersionAttributes], platforms, states []string) error {
	platform := string(version.Attributes.Platform)
	if len(platforms) > 0 && !slices.Contains(platforms, platform) {
		err := fmt.Errorf("version %q is on platform %q, not %s", version.ID, platform, strings.Join(platforms, " or "))
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticConflictingInput, "--platform")
	}
	state := shared.ResolveAppStoreVersionState(version.Attributes)
	if !asc.AppStoreVersionMatchesStateFilter(version.Attributes, states) && !slices.Contains(states, state) {
		err := fmt.Errorf("version %q is %s, not %s", version.ID, state, strings.Join(states, " or "))
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticConflictingInput, "--state")
	}
	return nil
}

// appInfoCursorMatchesStates also accepts the only state of a version that
// carries just one of the two state attributes.
func appInfoCursorMatchesStates(attrs asc.AppStoreVersionAttributes, states []string) bool {
	if asc.AppStoreVersionMatchesStateFilter(attrs, states) {
		return true
	}
	return (attrs.AppStoreState == "" || attrs.AppVersionState == "") && slices.Contains(states, shared.ResolveAppStoreVersionState(attrs))
}

func selectLatestAppStoreVersion(versions []asc.Resource[asc.AppStoreVersionAttributes]) asc.Resource[asc.AppStoreVersionAttributes] {
	sort.SliceStable(versions, func(i, j int) bool {
		return parseAppStoreVersionCreatedDate(versions[i]).After(parseAppStoreVersionCreatedDate(versions[j]))
	})
	return versions[0]
}

func parseAppStoreVersionCreatedDate(version asc.Resource[asc.AppStoreVersionAttributes]) time.Time {
	created := strings.TrimSpace(version.Attributes.CreatedDate)
	if created == "" {
		return time.Time{}
	}
	if parsed, err := time.Parse(time.RFC3339, created); err == nil {
		return parsed
	}
	if parsed, err := time.Parse(time.RFC3339Nano, created); err == nil {
		return parsed
	}
	return time.Time{}
}
