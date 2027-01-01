package localizations

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// LocalizationsUpdateCommand returns the update localizations subcommand.
func newLocalizationsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("update", flag.ExitOnError)

	localizationID := fs.String("id", "", "Localization resource ID (skips parent and locale lookup)")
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
	locale := fs.String("locale", "", "Locale to update when resolving by parent (reuse exact ASC locale like en-US, ar-SA, zh-Hans)")

	// App-info fields
	name := fs.String("name", "", "App name (app-info)")
	subtitle := fs.String("subtitle", "", "App subtitle (app-info)")
	clearSubtitle := fs.Bool("clear-subtitle", false, "Clear the app subtitle (app-info)")
	privacyPolicyURL := fs.String("privacy-policy-url", "", "Privacy policy URL (app-info)")
	clearPrivacyPolicyURL := fs.Bool("clear-privacy-policy-url", false, "Clear the privacy policy URL (app-info)")
	privacyChoicesURL := fs.String("privacy-choices-url", "", "Privacy choices URL (app-info)")
	privacyPolicyText := fs.String("privacy-policy-text", "", "Privacy policy text (app-info)")

	// Version fields
	description := fs.String("description", "", "App description (version)")
	keywords := fs.String("keywords", "", "Search keywords (version)")
	whatsNew := fs.String("whats-new", "", "What's new text (version)")
	promotionalText := fs.String("promotional-text", "", "Promotional text (version); use --clear-promotional-text to remove it")
	clearPromotionalText := fs.Bool("clear-promotional-text", false, "Clear the promotional text (version)")
	supportURL := fs.String("support-url", "", "Support URL (version)")
	marketingURL := fs.String("marketing-url", "", "Marketing URL (version)")
	confirm := fs.Bool("confirm", false, "Confirm clearing nullable localization fields")

	shared.AllowBlankFlags(fs, slices.Concat(appInfoFieldNames, versionFieldNames)...)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc localizations update [flags]",
		ShortHelp:  "Update localization fields directly.",
		LongHelp: `Update localization fields directly without file preparation.

Use --id to update a known localization resource directly. Otherwise, identify
the parent version or app and pass the exact locale already stored in App Store
Connect.

For version localizations, --version accepts a version ID, or a version string
such as 1.2.3 with --app (or ASC_APP_ID). Use --platform when the string exists
on multiple platforms. With a version ID or --id, the app selected by --app,
ASC_APP_ID, or the CLI config must own the record before updating; pass --app
to override ASC_APP_ID.

Pass the exact locale value already stored in App Store Connect. Common accepted
forms include en-US, de-DE, ja, ar-SA, zh-Hans, and zh-Hant.

Common failures:
  "ar" is usually stored as "ar-SA"
  "de" is usually stored as "de-DE"
  "zh-Hans-CN" and "zh-Hant-TW" are usually stored as "zh-Hans" and "zh-Hant"

If a version locale is rejected or not found, run:
  asc localizations supported-locales --version "VERSION_ID"
  asc localizations list --version "VERSION_ID"

For app-info localizations, inspect configured locales with:
  asc localizations list --app "APP_ID" --type app-info

For app-info localizations (name, subtitle, privacy URLs; these fields imply
--type app-info, and asc apps rename also adds a language that has no name yet):
  asc localizations update --type app-info --id "LOCALIZATION_ID" --subtitle "Arabic subtitle"
  asc localizations update --app "APP_ID" --type app-info --locale "ar-SA" --subtitle "Arabic subtitle"

For version localizations (description, keywords, whatsNew):
  asc localizations update --id "LOCALIZATION_ID" --description "Simplified Chinese description"
  asc localizations update --version "VERSION_ID" --locale "zh-Hans" --description "Simplified Chinese description"

To clear optional listing text that App Store Connect models as nullable:
  asc localizations update --type app-info --id "LOCALIZATION_ID" --clear-subtitle --confirm
  asc localizations update --app "APP_ID" --type app-info --locale "ar-SA" --clear-privacy-policy-url --confirm
  asc localizations update --version "VERSION_ID" --locale "zh-Hans" --clear-promotional-text --confirm

Each --clear-* flag rejects the matching set flag, and a clear flag alone is a
valid update with --confirm. An empty set flag never clears a field; use the --clear-* flag.

At least one field flag must be provided.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			localizationIDValue := strings.TrimSpace(*localizationID)
			if shared.FlagProvided(fs, "id") && localizationIDValue == "" {
				err := shared.WithJSONRecoveryHint(d.InvalidUsageError("--id must not be empty"),
					"Pass a localization ID or omit --id to select by parent and locale.")
				return shared.WithDiagnostic(err, shared.DiagnosticInvalidInput, "--id")
			}
			if conflicting := idSelectorConflict(fs); conflicting != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --id cannot be combined with --version, --app-info, --locale, or --platform")
				fmt.Fprintln(d.IO.ErrOut, "A localization ID names the record on its own. Either drop the other selectors:")
				fmt.Fprintln(d.IO.ErrOut, "  asc localizations update --type app-info --id APP_INFO_LOCALIZATION_ID --name TEXT")
				fmt.Fprintln(d.IO.ErrOut, "  asc localizations update --id VERSION_LOCALIZATION_ID --description TEXT")
				fmt.Fprintln(d.IO.ErrOut, "or drop --id and name the parent and locale:")
				fmt.Fprintln(d.IO.ErrOut, "  asc localizations update --app APP_ID --type app-info --locale LOCALE --name TEXT")
				fmt.Fprintln(d.IO.ErrOut, "  asc localizations update --version VERSION_ID --locale LOCALE --description TEXT")
				err := shared.WithJSONRecoveryHint(flag.ErrHelp,
					"Use --id without --version, --app-info, --locale or --platform, or omit --id to select by parent and locale.")
				if conflicting == "--platform" {
					return shared.WithDiagnostic(err, shared.DiagnosticPlatformWithLocalizationID, conflicting)
				}
				return shared.WithDiagnostic(err, shared.DiagnosticConflictingInput, conflicting)
			}
			normalizedType, err := shared.NormalizeLocalizationType(*locType)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("localizations update: %w", err)), shared.DiagnosticInvalidInput, "--type")
			}
			if err := platform.checkConflict(d); err != nil {
				return err
			}
			if platform.provided && platform.value == "" {
				return shared.WithDiagnostic(shared.WithJSONRecoveryHint(d.InvalidUsageError("--platform must not be empty"), platformValuesHint), shared.DiagnosticInvalidInput, "--platform")
			}
			versionFields, appInfoFields := activeProvidedFlags(fs, versionFieldNames...), activeProvidedFlags(fs, appInfoFieldNames...)
			if len(versionFields) > 0 && len(appInfoFields) > 0 {
				conflicting := appInfoFields[0]
				if normalizedType == shared.LocalizationTypeAppInfo {
					conflicting = versionFields[0]
				}
				return shared.WithDiagnostic(
					d.InvalidUsageErrorf(
						"localizations update: version fields (%s) and app-info fields (%s) cannot be combined in one command; update version fields with --type version and app-info fields with --type app-info in separate commands",
						strings.Join(versionFields, ", "),
						strings.Join(appInfoFields, ", "),
					),
					shared.DiagnosticConflictingInput,
					conflicting,
				)
			}

			if normalizedType == shared.LocalizationTypeVersion && len(versionFields) > 0 && shared.FlagProvided(fs, "app-info") {
				return appInfoRequiresAppInfoTypeError(d, fs, "update")
			}
			if normalizedType, err = typeImpliedByAppInfo(d, fs, normalizedType, "update"); err != nil {
				return err
			}
			if len(appInfoFields) > 0 && !shared.FlagProvided(fs, "type", "version", "platform") {
				normalizedType = shared.LocalizationTypeAppInfo
			}
			if normalizedType == shared.LocalizationTypeAppInfo && platform.provided {
				return shared.WithDiagnostic(shared.WithJSONRecoveryHint(d.UsageError("--platform requires --type version"), appInfoPlatformHint), shared.DiagnosticPlatformWithAppInfo, "--platform")
			}
			if normalizedType == shared.LocalizationTypeAppInfo && shared.FlagProvided(fs, "version") {
				return versionRequiresVersionTypeError(d, fs)
			}
			if shared.FlagProvided(fs, "app-info") && strings.TrimSpace(*appInfoID) == "" {
				err := shared.WithJSONRecoveryHint(d.InvalidUsageError("--app-info must not be empty"),
					"Pass an app info ID or omit --app-info to select it automatically.")
				return shared.WithDiagnostic(err, shared.DiagnosticInvalidInput, "--app-info")
			}
			if err := validateClearFlags(d, fs, normalizedType); err != nil {
				return err
			}
			if (*clearSubtitle || *clearPrivacyPolicyURL || *clearPromotionalText) && !*confirm {
				return shared.WithDiagnostic(d.MissingUsageError("--confirm is required to clear localization fields"), shared.DiagnosticRequiredInputMissing, "--confirm")
			}

			localeValue := ""
			if localizationIDValue == "" {
				localeValue = strings.TrimSpace(*locale)
				if localeValue == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --locale is required when --id is not provided")
					return shared.MissingRequiredUsageError("--locale")
				}
				localeValue, err = shared.CanonicalizeAppStoreLocalizationLocale(localeValue)
				if err != nil {
					return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("--locale: %w", err)), shared.DiagnosticInvalidInput, "--locale")
				}
			}

			switch normalizedType {
			case shared.LocalizationTypeAppInfo:
				params := updateAppInfoParams{
					localizationID:        localizationIDValue,
					appID:                 *appID,
					appInfoID:             *appInfoID,
					locale:                localeValue,
					name:                  *name,
					subtitle:              *subtitle,
					privacyPolicyURL:      strings.TrimSpace(*privacyPolicyURL),
					privacyChoicesURL:     strings.TrimSpace(*privacyChoicesURL),
					privacyPolicyText:     *privacyPolicyText,
					clearSubtitle:         *clearSubtitle,
					clearPrivacyPolicyURL: *clearPrivacyPolicyURL,
					output:                output,
				}
				if len(versionFields) > 0 {
					const hint = `Pass --type version (or omit --type) when updating version fields (--description, --keywords, --whats-new, --promotional-text, --support-url, --marketing-url, --clear-promotional-text), for example: asc localizations update --id LOCALIZATION_ID --description "Text".`
					return shared.WithDiagnostic(
						d.WithUsageHint(d.MissingUsageError("--type version is required for version update flags"), hint),
						shared.DiagnosticRequiredInputMissing,
						"--type",
					)
				}
				if !hasAnyAppInfoField(params) {
					if err := emptyClearableFlagError(d, fs, normalizedType); err != nil {
						return err
					}
					return d.UpdateFlagRequired(fs, name, subtitle, clearSubtitle, privacyPolicyURL, clearPrivacyPolicyURL, privacyChoicesURL, privacyPolicyText)
				}
				d.WarnEmptyUpdateFlags(fs, clearFlagAdvice(), appInfoFieldNames...)
				return updateAppInfoLocalization(ctx, d, params)
			case shared.LocalizationTypeVersion:
				params := updateVersionParams{
					localizationID:       localizationIDValue,
					versionID:            *versionID,
					appID:                *appID,
					platform:             platform.value,
					locale:               localeValue,
					description:          *description,
					keywords:             *keywords,
					whatsNew:             *whatsNew,
					promotionalText:      *promotionalText,
					supportURL:           *supportURL,
					marketingURL:         *marketingURL,
					clearPromotionalText: *clearPromotionalText,
					output:               output,
				}
				if len(appInfoFields) > 0 {
					const hint = `Pass --type app-info when updating app-info fields (--name, --subtitle, --privacy-policy-url, --privacy-choices-url, --privacy-policy-text, --clear-subtitle, --clear-privacy-policy-url), for example: asc localizations update --type app-info --id LOCALIZATION_ID --name "App Name".`
					return shared.WithDiagnostic(
						d.WithUsageHint(d.MissingUsageError("--type app-info is required for app-info update flags"), hint),
						shared.DiagnosticRequiredInputMissing,
						"--type",
					)
				}
				if !hasAnyVersionField(params) {
					if err := emptyClearableFlagError(d, fs, normalizedType); err != nil {
						return err
					}
					return d.UpdateFlagRequired(fs, description, keywords, whatsNew, promotionalText, clearPromotionalText, supportURL, marketingURL)
				}
				d.WarnEmptyUpdateFlags(fs, clearFlagAdvice(), versionFieldNames...)
				return updateVersionLocalization(ctx, d, params)
			default:
				return fmt.Errorf("localizations update: unsupported type %q", normalizedType)
			}
		},
	}
}

// clearFlagRules pairs each clear flag with the set flag it excludes, the
// field it clears, and the localization type that supports it.
var clearFlagRules = []struct {
	clearFlag          string
	setFlag            string
	fieldLabel         string
	supportedLocType   string
	supportedTypeLabel string
}{
	{clearFlag: "clear-subtitle", setFlag: "subtitle", fieldLabel: "subtitle", supportedLocType: shared.LocalizationTypeAppInfo, supportedTypeLabel: "app-info"},
	{clearFlag: "clear-privacy-policy-url", setFlag: "privacy-policy-url", fieldLabel: "privacy policy URL", supportedLocType: shared.LocalizationTypeAppInfo, supportedTypeLabel: "app-info"},
	{clearFlag: "clear-promotional-text", setFlag: "promotional-text", fieldLabel: "promotional text", supportedLocType: shared.LocalizationTypeVersion, supportedTypeLabel: "version"},
}

func clearFlagAdvice() map[string]string {
	advice := make(map[string]string, len(clearFlagRules))
	for _, rule := range clearFlagRules {
		advice[rule.setFlag] = fmt.Sprintf("to remove the %s, pass --%s --confirm", rule.fieldLabel, rule.clearFlag)
	}
	return advice
}

func validateClearFlags(d *shared.Deps, fs *flag.FlagSet, normalizedType string) error {
	for _, rule := range clearFlagRules {
		if !shared.FlagProvided(fs, rule.clearFlag) || fs.Lookup(rule.clearFlag).Value.String() != "true" {
			continue
		}
		if normalizedType != rule.supportedLocType {
			return shared.WithDiagnostic(d.MissingUsageErrorf(
				"localizations update: --%s requires --type %s",
				rule.clearFlag,
				rule.supportedTypeLabel,
			), shared.DiagnosticConflictingInput, "--"+rule.clearFlag)
		}
		if shared.FlagProvided(fs, rule.setFlag) {
			return shared.WithDiagnostic(d.InvalidUsageErrorf(
				"localizations update: --%s and --%s are mutually exclusive; pass --%s to set a value or --%s --confirm to clear it",
				rule.setFlag,
				rule.clearFlag,
				rule.setFlag,
				rule.clearFlag,
			), shared.DiagnosticConflictingInput, "--"+rule.clearFlag)
		}
	}
	return nil
}

// emptyClearableFlagError points an empty set flag to its clear flag when
// that empty value is the only update requested.
func emptyClearableFlagError(d *shared.Deps, fs *flag.FlagSet, normalizedType string) error {
	for _, rule := range clearFlagRules {
		if normalizedType != rule.supportedLocType || !shared.FlagProvided(fs, rule.setFlag) || strings.TrimSpace(fs.Lookup(rule.setFlag).Value.String()) != "" {
			continue
		}
		return shared.WithDiagnostic(d.UsageErrorf(
			"localizations update: --%s is empty; to remove the %s, pass --%s --confirm",
			rule.setFlag,
			rule.fieldLabel,
			rule.clearFlag,
		), shared.DiagnosticInvalidInput, "--"+rule.setFlag)
	}
	return nil
}

// idSelectorConflict returns the first parent selector passed with --id.
func idSelectorConflict(fs *flag.FlagSet) string {
	if !shared.FlagProvided(fs, "id") {
		return ""
	}
	for _, selector := range []string{"version", "app-info", "locale", "platform"} {
		if shared.FlagProvided(fs, selector) {
			return "--" + selector
		}
	}
	return ""
}

var appInfoFieldNames = []string{
	"name",
	"subtitle",
	"privacy-policy-url",
	"privacy-choices-url",
	"privacy-policy-text",
	"clear-subtitle",
	"clear-privacy-policy-url",
}

var versionFieldNames = []string{
	"description",
	"keywords",
	"whats-new",
	"promotional-text",
	"clear-promotional-text",
	"support-url",
	"marketing-url",
}

func activeProvidedFlags(fs *flag.FlagSet, names ...string) []string {
	var active []string
	for _, name := range names {
		if !shared.FlagProvided(fs, name) {
			continue
		}
		if strings.HasPrefix(name, "clear-") && fs.Lookup(name).Value.String() != "true" {
			continue
		}
		active = append(active, "--"+name)
	}
	return active
}

func missingUpdateLocale(err error, lookup shared.JSONHint) error {
	hint := "Check the stored locales with " + lookup + " and pass an existing value to --locale."
	return shared.WithDiagnostic(shared.WithRecoveryHints(shared.NewValidationError(err), string(hint), hint), shared.DiagnosticResourceNotFound, "--locale")
}

// withStaleLocalizationIDHint names the selection by app and locale after a 404
// on --id, which finds the current localization.
func withStaleLocalizationIDHint(err error, locType string) error {
	hint := shared.JSONHint("No version localization has this --id. App-info localizations have other IDs, and a new version may come with new ones. For the current one, replace --id with --app APP_ID --version VERSION --locale LOCALE.")
	if locType == shared.LocalizationTypeAppInfo {
		hint = "No app-info localization has this --id. A new version may come with a new app info and new localization IDs. For the current one, replace --id with --type app-info --app APP_ID --locale LOCALE."
	}
	return shared.WithNotFoundRecovery(err, "--id", hint)
}

type updateAppInfoParams struct {
	localizationID                                                         string
	appID, appInfoID, locale                                               string
	name, subtitle, privacyPolicyURL, privacyChoicesURL, privacyPolicyText string
	clearSubtitle, clearPrivacyPolicyURL                                   bool
	output                                                                 shared.OutputFlags
}

func updateAppInfoLocalization(ctx context.Context, d *shared.Deps, p updateAppInfoParams) error {
	localizationID := strings.TrimSpace(p.localizationID)
	appSelector := d.ResolveAppSelector(p.appID)
	resolvedAppID := appSelector.Value
	if localizationID == "" {
		if resolvedAppID == "" {
			fmt.Fprintln(d.IO.ErrOut, "Error: --app is required for app-info localizations (or set ASC_APP_ID)")
			return shared.MissingRequiredUsageError("--app")
		}
	}

	for _, issue := range validation.AppInfoLocalizationLengthIssues(validation.AppInfoLocalization{
		Name:     p.name,
		Subtitle: p.subtitle,
	}) {
		flagName := "--" + issue.Field
		return shared.WithMaxLengthDiagnostic(d.InvalidUsageError("--"+issue.Message()), flagName, issue.Limit)
	}
	for _, field := range []struct {
		flag  string
		attrs asc.AppInfoLocalizationAttributes
	}{
		{"--privacy-policy-url", asc.AppInfoLocalizationAttributes{PrivacyPolicyURL: p.privacyPolicyURL}},
		{"--privacy-choices-url", asc.AppInfoLocalizationAttributes{PrivacyChoicesURL: p.privacyChoicesURL}},
	} {
		if err := shared.ValidateAppInfoLocalizationAttributes(field.attrs); err != nil {
			return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("%s: %w", field.flag, err)), shared.DiagnosticInvalidInput, field.flag)
		}
	}

	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("localizations update: %w", err)
	}

	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	if resolvedAppID != "" {
		resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
		if err != nil {
			return fmt.Errorf("localizations update: resolve app: %w", err)
		}
		requestCtx = asc.WithNoRedirectReads(requestCtx)
		if localizationID != "" {
			if err := verifyAppInfoLocalizationOwnership(requestCtx, client, localizationID, resolvedAppID); err != nil {
				return fmt.Errorf("localizations update: %w", err)
			}
		}
	}

	appInfoID := strings.TrimSpace(p.appInfoID)
	if localizationID == "" {
		appInfoID, err = d.ResolveOwnedAppInfoID(requestCtx, client, resolvedAppID, appInfoID)
		if err != nil {
			return fmt.Errorf("localizations update: %w", err)
		}

		// Find existing localization ID for the locale
		existing, err := client.GetAppInfoLocalizations(requestCtx, appInfoID, asc.Limit[asc.AppInfoLocalizationsOption](200))
		if err != nil {
			return fmt.Errorf("localizations update: failed to fetch localizations: %w", err)
		}

		for _, item := range existing.Data {
			if strings.EqualFold(strings.TrimSpace(item.Attributes.Locale), p.locale) {
				localizationID = item.ID
				break
			}
		}
		if localizationID == "" {
			err := fmt.Errorf("localizations update: no existing localization found for locale %q; create it with asc apps rename --app %q --app-info %q --locale %q --name \"APP_NAME\", then retry this update", p.locale, resolvedAppID, appInfoID, p.locale)
			return missingUpdateLocale(err, "asc localizations list --app APP_ID --type app-info --app-info APP_INFO_ID")
		}
	}

	resp, err := patchAppInfoLocalization(requestCtx, client, localizationID, p)
	if err != nil {
		if p.localizationID != "" {
			err = withStaleLocalizationIDHint(err, shared.LocalizationTypeAppInfo)
		}
		selector := p.locale
		if selector == "" {
			selector = localizationID
		}
		updateErr := fmt.Errorf(
			"localizations update: update app-info localization %q via PATCH /v1/appInfoLocalizations/%s (fields: %s): %w",
			selector,
			localizationID,
			formatAttemptedFields(appInfoAttemptedFields(p)),
			err,
		)
		if p.name != "" && shared.IsAppNameTaken(err) {
			hint := fmt.Sprintf("Another developer's app already uses the name %q, so App Store Connect changed nothing in app-info localization %q. Retry with a different --name", shared.SanitizeTerminal(p.name), selector)
			if len(appInfoAttemptedFields(p)) > 1 {
				hint += ", or without --name to change only the other fields"
			}
			return &shared.HintedError{Err: updateErr, Hint: hint + "."}
		}
		return withAppInfoLocalizationConflictFacts(requestCtx, d, client, localizationID, appInfoID, resolvedAppID, p.locale, updateErr)
	}

	return d.PrintOutput(resp, *p.output.Output, *p.output.Pretty)
}

type appInfoLocalizationOwnershipResponse struct {
	Data struct {
		Type          asc.ResourceType
		ID            string
		Relationships struct {
			AppInfo asc.Relationship
		}
	}
}

func verifyAppInfoLocalizationOwnership(ctx context.Context, client *asc.Client, localizationID, appID string) error {
	localizationID = strings.TrimSpace(localizationID)
	if localizationID == "" {
		return fmt.Errorf("app info localization ID is %w", inputerror.ErrRequired)
	}
	body, err := client.RawRequestWithQuery(
		ctx,
		"GET",
		fmt.Sprintf("/v1/appInfoLocalizations/%s", url.PathEscape(localizationID)),
		url.Values{
			"include":                      {"appInfo"},
			"fields[appInfoLocalizations]": {"appInfo"},
		},
		nil,
	)
	if err != nil {
		return withStaleLocalizationIDHint(err, shared.LocalizationTypeAppInfo)
	}
	var response appInfoLocalizationOwnershipResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return fmt.Errorf("decode app info localization %q: %w", localizationID, err)
	}
	if response.Data.Type != asc.ResourceTypeAppInfoLocalizations {
		return fmt.Errorf("expected resource type %q, got %q when reading app info localization %q", asc.ResourceTypeAppInfoLocalizations, response.Data.Type, localizationID)
	}
	if response.Data.ID != localizationID {
		return fmt.Errorf("expected app info localization %q, got %q", localizationID, response.Data.ID)
	}
	if response.Data.Relationships.AppInfo.Data.Type != asc.ResourceTypeAppInfos || strings.TrimSpace(response.Data.Relationships.AppInfo.Data.ID) == "" {
		return fmt.Errorf("app info relationship missing or invalid for app info localization %q", localizationID)
	}
	appInfoID := strings.TrimSpace(response.Data.Relationships.AppInfo.Data.ID)
	appInfo, err := client.GetAppInfo(ctx, appInfoID, asc.WithAppInfoInclude([]string{"app"}))
	if err != nil {
		return fmt.Errorf("read app info %q for localization %q: %w", appInfoID, localizationID, err)
	}
	if appInfo.Data.Type != asc.ResourceTypeAppInfos {
		return fmt.Errorf("expected app info resource type %q, got %q for app info %q", asc.ResourceTypeAppInfos, appInfo.Data.Type, appInfoID)
	}
	if appInfo.Data.ID != appInfoID {
		return fmt.Errorf("expected app info %q, got %q when reading localization %q", appInfoID, appInfo.Data.ID, localizationID)
	}
	ownerAppID, err := asc.AppInfoAppID(appInfo)
	if err != nil {
		return fmt.Errorf("resolve owner for app info localization %q: %w", localizationID, err)
	}
	if !strings.EqualFold(strings.TrimSpace(ownerAppID), strings.TrimSpace(appID)) {
		return &shared.AppScopeMismatchError{Err: fmt.Errorf("app info localization %q belongs to app %q, not %q", localizationID, ownerAppID, appID), OwnerAppID: ownerAppID, SelectedAppID: appID}
	}
	return nil
}

// patchAppInfoLocalization sends nullable attributes when the caller clears a
// field so the request encodes JSON null, and otherwise keeps the omitempty
// attribute payload used by set-only updates.
func patchAppInfoLocalization(ctx context.Context, client *asc.Client, localizationID string, p updateAppInfoParams) (*asc.AppInfoLocalizationResponse, error) {
	if p.clearSubtitle || p.clearPrivacyPolicyURL {
		fields := setLocalizationFields(map[string]string{
			"name":              p.name,
			"subtitle":          p.subtitle,
			"privacyPolicyUrl":  p.privacyPolicyURL,
			"privacyChoicesUrl": p.privacyChoicesURL,
			"privacyPolicyText": p.privacyPolicyText,
		})
		if p.clearSubtitle {
			fields["subtitle"] = asc.NullableString{}
		}
		if p.clearPrivacyPolicyURL {
			fields["privacyPolicyUrl"] = asc.NullableString{}
		}
		return client.UpdateAppInfoLocalizationNullableFields(ctx, localizationID, fields)
	}

	return client.UpdateAppInfoLocalization(ctx, localizationID, asc.AppInfoLocalizationUpdateAttributes{
		Name:              p.name,
		Subtitle:          p.subtitle,
		PrivacyPolicyURL:  p.privacyPolicyURL,
		PrivacyChoicesURL: p.privacyChoicesURL,
		PrivacyPolicyText: p.privacyPolicyText,
	})
}

// setLocalizationFields keeps the omitempty semantics of the attribute structs:
// only non-empty values reach the request payload.
func setLocalizationFields(values map[string]string) map[string]asc.NullableString {
	fields := make(map[string]asc.NullableString, len(values))
	for field, value := range values {
		if value == "" {
			continue
		}
		fields[field] = asc.NullableString{Value: &value}
	}
	return fields
}

func hasAnyAppInfoField(p updateAppInfoParams) bool {
	return p.name != "" || p.subtitle != "" || p.privacyPolicyURL != "" || p.privacyChoicesURL != "" ||
		p.privacyPolicyText != "" || p.clearSubtitle || p.clearPrivacyPolicyURL
}

type updateVersionParams struct {
	localizationID                                                             string
	versionID, locale, appID, platform                                         string
	description, keywords, whatsNew, promotionalText, supportURL, marketingURL string
	clearPromotionalText                                                       bool
	output                                                                     shared.OutputFlags
}

func updateVersionLocalization(ctx context.Context, d *shared.Deps, p updateVersionParams) error {
	localizationID := strings.TrimSpace(p.localizationID)
	vid := strings.TrimSpace(p.versionID)
	if localizationID == "" && vid == "" {
		fmt.Fprintln(d.IO.ErrOut, "Error: --version is required for version localizations (pass a version ID, or a version string with --app; list them with asc versions list --app APP_ID)")
		return shared.WithJSONRecoveryHint(shared.MissingRequiredUsageError("--version"), "Pass --version VERSION_ID, or --app APP_ID --version VERSION_STRING; list versions with asc versions list --app APP_ID. Or pass --id LOCALIZATION_ID, or --type app-info for app-info fields.")
	}
	normalizedPlatform, err := normalizeLocalizationVersionSelector(d, vid, p.appID, p.platform)
	if localizationID == "" && err != nil {
		return err
	}

	attrs := asc.AppStoreVersionLocalizationAttributes{
		Description:     p.description,
		Keywords:        p.keywords,
		WhatsNew:        p.whatsNew,
		PromotionalText: p.promotionalText,
		SupportURL:      p.supportURL,
		MarketingURL:    p.marketingURL,
	}
	for _, field := range []struct {
		flag  string
		attrs asc.AppStoreVersionLocalizationAttributes
	}{
		{"--description", asc.AppStoreVersionLocalizationAttributes{Description: attrs.Description}},
		{"--keywords", asc.AppStoreVersionLocalizationAttributes{Keywords: attrs.Keywords}},
		{"--whats-new", asc.AppStoreVersionLocalizationAttributes{WhatsNew: attrs.WhatsNew}},
		{"--promotional-text", asc.AppStoreVersionLocalizationAttributes{PromotionalText: attrs.PromotionalText}},
		{"--support-url", asc.AppStoreVersionLocalizationAttributes{SupportURL: attrs.SupportURL}},
		{"--marketing-url", asc.AppStoreVersionLocalizationAttributes{MarketingURL: attrs.MarketingURL}},
	} {
		if err := shared.ValidateVersionLocalizationAttributes(field.attrs); err != nil {
			return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("%s: %w", field.flag, err)), shared.DiagnosticInvalidInput, field.flag)
		}
	}

	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("localizations update: %w", err)
	}

	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	if localizationID == "" {
		vid, err = ResolveVersionIDForMutation(requestCtx, d, client, vid, p.appID, normalizedPlatform)
		if err != nil {
			return fmt.Errorf("localizations update: %w", err)
		}
		// Find existing localization ID for the locale
		existing, err := client.GetAppStoreVersionLocalizations(asc.WithNoRedirectReads(requestCtx), vid, asc.Limit[asc.AppStoreVersionLocalizationsOption](200))
		if err != nil {
			return fmt.Errorf("localizations update: failed to fetch localizations: %w", err)
		}

		for _, item := range existing.Data {
			if strings.EqualFold(strings.TrimSpace(item.Attributes.Locale), p.locale) {
				localizationID = item.ID
				break
			}
		}
		if localizationID == "" {
			err := fmt.Errorf("localizations update: no existing localization found for locale %q", p.locale)
			return missingUpdateLocale(err, "asc localizations list --version VERSION_ID --app APP_ID")
		}
	} else if err := verifyVersionLocalizationOwner(requestCtx, d, client, p.appID, localizationID); err != nil {
		return fmt.Errorf("localizations update: %w", err)
	}

	resp, err := patchVersionLocalization(requestCtx, client, localizationID, p, attrs)
	if err != nil {
		if p.localizationID != "" {
			err = withStaleLocalizationIDHint(err, shared.LocalizationTypeVersion)
		}
		selector := p.locale
		if selector == "" {
			selector = localizationID
		}
		fields := versionAttemptedFields(p)
		return withVersionLocalizationConflictFacts(ctx, d, client, localizationID, vid, p.locale, fields, fmt.Errorf(
			"localizations update: update version localization %q via PATCH /v1/appStoreVersionLocalizations/%s (fields: %s): %w",
			selector,
			localizationID,
			formatAttemptedFields(fields),
			err,
		))
	}

	return d.PrintOutput(resp, *p.output.Output, *p.output.Pretty)
}

// patchVersionLocalization sends nullable attributes when the caller clears a
// field so the request encodes JSON null, and otherwise keeps the omitempty
// attribute payload used by set-only updates.
func patchVersionLocalization(
	ctx context.Context,
	client *asc.Client,
	localizationID string,
	p updateVersionParams,
	attrs asc.AppStoreVersionLocalizationAttributes,
) (*asc.AppStoreVersionLocalizationResponse, error) {
	if p.clearPromotionalText {
		fields := setLocalizationFields(map[string]string{
			"description":  p.description,
			"keywords":     p.keywords,
			"whatsNew":     p.whatsNew,
			"supportUrl":   p.supportURL,
			"marketingUrl": p.marketingURL,
		})
		fields["promotionalText"] = asc.NullableString{}
		return client.UpdateAppStoreVersionLocalizationNullableFields(ctx, localizationID, fields)
	}

	return client.UpdateAppStoreVersionLocalization(ctx, localizationID, attrs.UpdateAttributes())
}

func hasAnyVersionField(p updateVersionParams) bool {
	return p.description != "" || p.keywords != "" || p.whatsNew != "" || p.promotionalText != "" ||
		p.supportURL != "" || p.marketingURL != "" || p.clearPromotionalText
}

func appInfoAttemptedFields(p updateAppInfoParams) []string {
	fields := make([]string, 0, 5)
	if p.name != "" {
		fields = append(fields, "name")
	}
	if p.subtitle != "" || p.clearSubtitle {
		fields = append(fields, "subtitle")
	}
	if p.privacyPolicyURL != "" || p.clearPrivacyPolicyURL {
		fields = append(fields, "privacyPolicyUrl")
	}
	if p.privacyChoicesURL != "" {
		fields = append(fields, "privacyChoicesUrl")
	}
	if p.privacyPolicyText != "" {
		fields = append(fields, "privacyPolicyText")
	}
	return fields
}

func versionAttemptedFields(p updateVersionParams) []string {
	fields := make([]string, 0, 6)
	if p.description != "" {
		fields = append(fields, "description")
	}
	if p.keywords != "" {
		fields = append(fields, "keywords")
	}
	if p.marketingURL != "" {
		fields = append(fields, "marketingUrl")
	}
	if p.promotionalText != "" || p.clearPromotionalText {
		fields = append(fields, "promotionalText")
	}
	if p.supportURL != "" {
		fields = append(fields, "supportUrl")
	}
	if p.whatsNew != "" {
		fields = append(fields, "whatsNew")
	}
	return fields
}

func formatAttemptedFields(fields []string) string {
	if len(fields) == 0 {
		return "none"
	}
	values := append([]string(nil), fields...)
	sort.Strings(values)
	return strings.Join(values, ", ")
}
