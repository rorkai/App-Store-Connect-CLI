package apps

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	localizationscli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/localizations"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// NewAppSetupCommand returns the app-setup command group.
func NewAppSetupCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "app-setup",
		ShortUsage: "asc app-setup <subcommand> [flags]",
		ShortHelp:  "Post-create app setup automation.",
		LongHelp: `Post-create app setup automation using public App Store Connect APIs.

Examples:
  asc app-setup info set --app "APP_ID" --primary-locale "en-US" --bundle-id "com.example.app"
  asc app-setup categories set --app "APP_ID" --primary GAMES
  asc app-setup availability edit --app "APP_ID" --territory "USA,GBR" --available true
  asc app-setup availability edit --app "APP_ID" --all-territories --available true
  asc app-setup pricing set --app "APP_ID" --price-point "PRICE_POINT_ID" --base-territory "USA"
  asc app-setup pricing set --app "APP_ID" --free --start-date "YYYY-MM-DD"
  asc app-setup localizations upload --version "VERSION_ID" --path "./localizations"`,
	},
		newAppSetupInfoCommand(d),
		newAppSetupCategoriesCommand(d),
		newAppSetupAvailabilityCommand(d),
		newAppSetupPricingCommand(d),
		newAppSetupLocalizationsCommand(d),
	)
}

// newAppSetupInfoCommand returns the info subcommand group.
func newAppSetupInfoCommand(d *shared.Deps) *ffcli.Command {
	return &ffcli.Command{
		Name:       "info",
		ShortUsage: "asc app-setup info <subcommand> [flags]",
		ShortHelp:  "Update app info and app info localizations.",
		LongHelp: `Update app attributes and app info localizations.

Examples:
  asc app-setup info set --app "APP_ID" --primary-locale "en-US" --bundle-id "com.example.app"
  asc app-setup info set --app "APP_ID" --locale "en-US" --name "My App" --subtitle "Great app"
  asc app-setup info set --app "APP_ID" --locale "en-US" --privacy-policy-url "https://example.com/privacy"
  asc app-setup info set --app "APP_ID" --content-rights "DOES_NOT_USE_THIRD_PARTY_CONTENT"`,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newAppSetupInfoSetCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// newAppSetupInfoSetCommand returns the info set subcommand.
func newAppSetupInfoSetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("app-setup info set", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (required)")
	bundleID := fs.String("bundle-id", "", "Bundle ID to set")
	primaryLocale := fs.String("primary-locale", "", "Primary locale to set for the app (e.g., en-US)")
	locale := fs.String("locale", "", "Locale for app info localization (defaults to --primary-locale)")
	appInfoID := shared.BindResourceIDFlag(fs, "app-info", "appInfos", "App Info ID (optional override)")
	name := fs.String("name", "", "Localized app name")
	subtitle := fs.String("subtitle", "", "Localized app subtitle")
	privacyPolicyURL := fs.String("privacy-policy-url", "", "Localized privacy policy URL")
	privacyChoicesURL := fs.String("privacy-choices-url", "", "Localized privacy choices URL")
	privacyPolicyText := fs.String("privacy-policy-text", "", "Localized privacy policy text")
	contentRights := fs.String("content-rights", "", "Content rights declaration: DOES_NOT_USE_THIRD_PARTY_CONTENT or USES_THIRD_PARTY_CONTENT")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "set",
		ShortUsage: "asc app-setup info set [flags]",
		ShortHelp:  "Set app attributes and app info localizations.",
		LongHelp: `Set app attributes (bundle ID, primary locale) and app info localizations.

Examples:
  asc app-setup info set --app "APP_ID" --primary-locale "en-US" --bundle-id "com.example.app"
  asc app-setup info set --app "APP_ID" --locale "en-US" --name "My App" --subtitle "Great app"
  asc app-setup info set --app "APP_ID" --locale "en-US" --privacy-policy-url "https://example.com/privacy"
  asc app-setup info set --app "APP_ID" --content-rights "DOES_NOT_USE_THIRD_PARTY_CONTENT"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			appSelector := d.ResolveAppSelector(*appID)
			appIDValue, err := d.AppIDFlagValue(appSelector.Value)
			if err != nil {
				return err
			}
			if appIDValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			bundleIDValue := strings.TrimSpace(*bundleID)
			primaryLocaleValue := strings.TrimSpace(*primaryLocale)
			localeValue := strings.TrimSpace(*locale)

			nameValue := strings.TrimSpace(*name)
			subtitleValue := strings.TrimSpace(*subtitle)
			privacyPolicyURLValue := strings.TrimSpace(*privacyPolicyURL)
			privacyChoicesURLValue := strings.TrimSpace(*privacyChoicesURL)
			privacyPolicyTextValue := strings.TrimSpace(*privacyPolicyText)
			contentRightsValue := strings.TrimSpace(*contentRights)

			hasAppUpdate := bundleIDValue != "" || primaryLocaleValue != "" || contentRightsValue != ""
			hasLocalization := nameValue != "" ||
				subtitleValue != "" ||
				privacyPolicyURLValue != "" ||
				privacyChoicesURLValue != "" ||
				privacyPolicyTextValue != ""

			if !hasAppUpdate && !hasLocalization {
				return d.UpdateFlagRequired(fs, bundleID, primaryLocale, name, subtitle, privacyPolicyURL, privacyChoicesURL, privacyPolicyText, contentRights)
			}
			if primaryLocaleValue != "" {
				canonicalLocale, err := shared.ResolveSupportedAppStoreLocalizationLocale(primaryLocaleValue)
				if err != nil {
					return d.UsageErr(fmt.Errorf("app-setup info set: %w", err))
				}
				primaryLocaleValue = canonicalLocale
			}
			if localeValue == "" && primaryLocaleValue != "" {
				localeValue = primaryLocaleValue
			}
			if hasLocalization && localeValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --locale is required for app info localization updates")
				return shared.MissingRequiredUsageError("--locale")
			}
			if localeValue != "" {
				if err := shared.ValidateBuildLocalizationLocale(localeValue); err != nil {
					return d.UsageErr(fmt.Errorf("app-setup info set: %w", err))
				}
			}

			var normalizedContentRights *asc.ContentRightsDeclaration
			if contentRightsValue != "" {
				normalizedRights := asc.ContentRightsDeclaration(strings.ToUpper(contentRightsValue))
				switch normalizedRights {
				case asc.ContentRightsDeclarationDoesNotUseThirdPartyContent,
					asc.ContentRightsDeclarationUsesThirdPartyContent:
					normalizedContentRights = &normalizedRights
				default:
					fmt.Fprintf(d.IO.ErrOut, "Error: --content-rights must be %s or %s\n", asc.ContentRightsDeclarationDoesNotUseThirdPartyContent, asc.ContentRightsDeclarationUsesThirdPartyContent)
					return flag.ErrHelp
				}
			}

			for _, issue := range validation.AppInfoLocalizationLengthIssues(validation.AppInfoLocalization{
				Name:     nameValue,
				Subtitle: subtitleValue,
			}) {
				return d.InvalidUsageError("--" + issue.Message())
			}
			for _, field := range []struct {
				flag  string
				attrs asc.AppInfoLocalizationAttributes
			}{
				{"--privacy-policy-url", asc.AppInfoLocalizationAttributes{PrivacyPolicyURL: privacyPolicyURLValue}},
				{"--privacy-choices-url", asc.AppInfoLocalizationAttributes{PrivacyChoicesURL: privacyChoicesURLValue}},
			} {
				if err := shared.ValidateAppInfoLocalizationAttributes(field.attrs); err != nil {
					return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("%s: %w", field.flag, err)), shared.DiagnosticInvalidInput, field.flag)
				}
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-setup info set: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			appIDValue, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
			if err != nil {
				return fmt.Errorf("app-setup info set: resolve app: %w", err)
			}

			var localizationPlan *shared.AppInfoLocalizationUpsertPlan
			if hasLocalization {
				localizationValues := make(map[string]string, 5)
				if nameValue != "" {
					localizationValues["name"] = nameValue
				}
				if subtitleValue != "" {
					localizationValues["subtitle"] = subtitleValue
				}
				if privacyPolicyURLValue != "" {
					localizationValues["privacyPolicyUrl"] = privacyPolicyURLValue
				}
				if privacyChoicesURLValue != "" {
					localizationValues["privacyChoicesUrl"] = privacyChoicesURLValue
				}
				if privacyPolicyTextValue != "" {
					localizationValues["privacyPolicyText"] = privacyPolicyTextValue
				}
				localizationPlan, err = d.PlanAppInfoLocalizationUpsert(
					requestCtx,
					client,
					appIDValue,
					strings.TrimSpace(*appInfoID),
					localeValue,
					localizationValues,
				)
				if err != nil {
					return fmt.Errorf("app-setup info set: %w", err)
				}
			} else {
				if appInfoValue := strings.TrimSpace(*appInfoID); appInfoValue != "" {
					if _, err := d.ResolveOwnedAppInfoID(requestCtx, client, appIDValue, appInfoValue); err != nil {
						return fmt.Errorf("app-setup info set: %w", err)
					}
				}
				if strings.TrimSpace(*locale) != "" && !strings.EqualFold(localeValue, primaryLocaleValue) {
					fmt.Fprintf(d.IO.ErrOut, "Note: --locale %s has no effect here, because no localized text such as --name or --subtitle is set; the other values apply to the whole app.\n", localeValue)
				}
			}

			var appResp *asc.AppResponse
			if bundleIDValue != "" {
				// App Store Connect rejects a bundleId it no longer lets change
				// with 409, even when it equals the current value, and the
				// rejection drops every other attribute in the same request.
				appResp, err = client.GetApp(requestCtx, appIDValue)
				if err != nil {
					return fmt.Errorf("app-setup info set: read app: %w", err)
				}
				if appResp.Data.Attributes.BundleID == bundleIDValue {
					bundleIDValue = ""
					hasAppUpdate = primaryLocaleValue != "" || normalizedContentRights != nil
				}
			}
			if hasAppUpdate {
				attrs := asc.AppUpdateAttributes{}
				if bundleIDValue != "" {
					attrs.BundleID = &bundleIDValue
				}
				if primaryLocaleValue != "" {
					attrs.PrimaryLocale = &primaryLocaleValue
				}
				if normalizedContentRights != nil {
					attrs.ContentRightsDeclaration = normalizedContentRights
				}
				currentApp := appResp
				appResp, err = client.UpdateApp(requestCtx, appIDValue, attrs)
				if err != nil {
					if bundleIDValue != "" && rejectsAttribute(err, "bundleId") {
						return fmt.Errorf("app-setup info set: App Store Connect does not accept a bundle ID change for this app; its bundle ID is %q. Omit --bundle-id to set the other fields: %w", currentApp.Data.Attributes.BundleID, err)
					}
					return fmt.Errorf("app-setup info set: %w", err)
				}
			}

			var appInfoResp *asc.AppInfoLocalizationResponse
			if hasLocalization {
				appInfoResp, _, err = shared.ApplyAppInfoLocalizationUpsert(requestCtx, client, localizationPlan)
				if err != nil {
					return fmt.Errorf("app-setup info set: %w", err)
				}
			}

			result := &asc.AppSetupInfoResult{
				AppID:               appIDValue,
				App:                 appResp,
				AppInfoLocalization: appInfoResp,
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

// rejectsAttribute reports whether err is an App Store Connect 409 that names
// the attribute in one of its source pointers. For PATCH /v1/apps Apple sends
// the bare attribute name ("bundleId") instead of a JSON pointer.
func rejectsAttribute(err error, attribute string) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || !errors.Is(err, asc.ErrConflict) {
		return false
	}
	for _, entry := range apiErr.Entries {
		if strings.TrimPrefix(entry.Pointer, "/data/attributes/") == attribute {
			return true
		}
	}
	return false
}

// newAppSetupCategoriesCommand returns the categories subcommand group.
func newAppSetupCategoriesCommand(d *shared.Deps) *ffcli.Command {
	return &ffcli.Command{
		Name:       "categories",
		ShortUsage: "asc app-setup categories <subcommand> [flags]",
		ShortHelp:  "Set categories for an app.",
		LongHelp: `Set primary and secondary categories for an app.

Examples:
  asc app-setup categories set --app "APP_ID" --primary GAMES --secondary ENTERTAINMENT`,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newAppSetupCategoriesSetCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// newAppSetupCategoriesSetCommand returns the categories set subcommand.
func newAppSetupCategoriesSetCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewCategoriesSetCommand(shared.CategoriesSetCommandConfig{
		Deps:        d,
		FlagSetName: "app-setup categories set",
		ShortUsage:  "asc app-setup categories set --app APP_ID --primary CATEGORY_ID [--secondary CATEGORY_ID] [flags]",
		ShortHelp:   "Set primary and secondary categories for an app.",
		LongHelp: `Set the primary and secondary categories for an app.

Use 'asc categories list' to find valid category IDs.
Use 'asc categories subcategories --category-id GAMES' to find valid subcategory IDs.

Examples:
  asc app-setup categories set --app 123456789 --primary GAMES
  asc app-setup categories set --app 123456789 --primary GAMES --secondary ENTERTAINMENT
  asc app-setup categories set --app 123456789 --primary GAMES --primary-subcategory-one GAMES_ACTION --primary-subcategory-two GAMES_SIMULATION`,
		ErrorPrefix:    "app-setup categories set",
		IncludeAppInfo: true,
	})
}

// newAppSetupAvailabilityCommand returns the availability subcommand group.
func newAppSetupAvailabilityCommand(d *shared.Deps) *ffcli.Command {
	return &ffcli.Command{
		Name:       "availability",
		ShortUsage: "asc app-setup availability <subcommand> [flags]",
		ShortHelp:  "View and edit app availability.",
		LongHelp: `View and edit app availability for territories.

Examples:
  asc app-setup availability view --app "APP_ID"
  asc app-setup availability edit --app "APP_ID" --territory "USA,GBR" --available true
  asc app-setup availability edit --app "APP_ID" --all-territories --available true`,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			shared.NewAvailabilityViewCommand(d, "app-setup availability"),
			newAppSetupAvailabilitySetCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// newAppSetupAvailabilitySetCommand returns the availability edit subcommand.
func newAppSetupAvailabilitySetCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewAvailabilitySetCommand(shared.AvailabilitySetCommandConfig{
		Deps:        d,
		FlagSetName: "app-setup availability edit",
		CommandName: "edit",
		ShortUsage:  "asc app-setup availability edit [flags]",
		ShortHelp:   "Edit app availability for territories.",
		LongHelp: `Edit app availability for territories.

Examples:
  asc app-setup availability edit --app "123456789" --territory "USA,GBR" --available true
  asc app-setup availability edit --app "123456789" --all-territories --available true

Note:
  This command only updates an existing app availability. If the app has no availability record yet, initialize availability in App Store Connect first.
  An edit that would leave a live app unavailable in every territory is refused; use "asc pricing availability remove-from-sale" for that.
  If --available-in-new-territories is supplied, it verifies the existing policy; Apple does not expose an update operation for that setting.`,
		ErrorPrefix:                      "app-setup availability edit",
		IncludeAvailableInNewTerritories: true,
	})
}

// newAppSetupPricingCommand returns the pricing subcommand group.
func newAppSetupPricingCommand(d *shared.Deps) *ffcli.Command {
	return &ffcli.Command{
		Name:       "pricing",
		ShortUsage: "asc app-setup pricing <subcommand> [flags]",
		ShortHelp:  "Set app pricing.",
		LongHelp: `Set app pricing.

Examples:
  asc app-setup pricing set --app "APP_ID" --price-point "PRICE_POINT_ID"
  asc app-setup pricing set --app "APP_ID" --free --start-date "YYYY-MM-DD"`,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newAppSetupPricingSetCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// newAppSetupPricingSetCommand returns the pricing set subcommand.
func newAppSetupPricingSetCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewPricingSetCommand(shared.PricingSetCommandConfig{
		Deps:        d,
		FlagSetName: "app-setup pricing set",
		CommandName: "set",
		ShortUsage:  "asc app-setup pricing set [flags]",
		ShortHelp:   "Set app pricing.",
		LongHelp: `Set app pricing.

--start-date defaults to today's date in US Pacific time when omitted, because
App Store Connect uses that date as today; the chosen date is printed on
stderr. Apple requires the start date to be today or later.

Examples:
  asc app-setup pricing set --app "APP_ID" --price-point "PRICE_POINT_ID" --base-territory "USA"
  asc app-setup pricing set --app "APP_ID" --price-point "PRICE_POINT_ID" --base-territory "USA" --start-date "YYYY-MM-DD"
  asc app-setup pricing set --app "APP_ID" --free --start-date "YYYY-MM-DD"`,
		ErrorPrefix:           "app-setup pricing set",
		StartDateHelp:         "Start date (YYYY-MM-DD, default: today in US Pacific time; Apple requires today or later)",
		StartDateDefaultToday: true,
		ResolveBaseTerritory:  true,
	})
}

// newAppSetupLocalizationsCommand returns the localizations subcommand group.
func newAppSetupLocalizationsCommand(d *shared.Deps) *ffcli.Command {
	return &ffcli.Command{
		Name:       "localizations",
		ShortUsage: "asc app-setup localizations <subcommand> [flags]",
		ShortHelp:  "Upload app store localizations.",
		LongHelp: `Upload app store localizations (version or app-info).

Examples:
  asc app-setup localizations upload --version "VERSION_ID" --path "./localizations"
  asc app-setup localizations upload --app "APP_ID" --type app-info --path "./localizations"`,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newAppSetupLocalizationsUploadCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// newAppSetupLocalizationsUploadCommand returns the localizations upload subcommand.
func newAppSetupLocalizationsUploadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("app-setup localizations upload", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version", "appStoreVersions", "App Store version ID")
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	appInfoID := shared.BindResourceIDFlag(fs, "app-info", "appInfos", "App Info ID (implies --type app-info)")
	locType := fs.String("type", shared.LocalizationTypeVersion, "Localization type: version (default) or app-info")
	locale := shared.OnceCSVFlag(fs, "locale", "", "Filter by locale(s), comma-separated")
	path := fs.String("path", "", "Input path (directory or .strings file)")
	dryRun := fs.Bool("dry-run", false, "Validate file without uploading")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "upload",
		ShortUsage: "asc app-setup localizations upload [flags]",
		ShortHelp:  "Upload localizations from .strings files.",
		LongHelp: `Upload localizations from .strings files.

Examples:
  asc app-setup localizations upload --version "VERSION_ID" --path "./localizations"
  asc app-setup localizations upload --app "APP_ID" --type app-info --path "./localizations"
  asc app-setup localizations upload --version "VERSION_ID" --locale "en-US" --path "en-US.strings"
  asc app-setup localizations upload --version "VERSION_ID" --path "./localizations" --dry-run`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*path) == "" {
				return d.RequiredFlag("--path")
			}

			normalizedType, err := shared.NormalizeLocalizationType(*locType)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-setup localizations upload: %w", err))
			}

			if normalizedType, err = localizationscli.ResolveUploadType(d, fs, normalizedType); err != nil {
				return err
			}

			if err := d.RejectBlankFlags(fs, "locale"); err != nil {
				return err
			}
			locales := shared.SplitCSV(*locale)

			switch normalizedType {
			case shared.LocalizationTypeVersion:
				if strings.TrimSpace(*versionID) == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --version is required for version localizations")
					return shared.MissingRequiredUsageError("--version")
				}
				if err := localizationscli.ValidateVersionIDForUpload(d, *versionID); err != nil {
					return err
				}

				valuesByLocale, err := shared.ReadLocalizationStrings(*path, locales)
				if err != nil {
					if shared.IsLocalizationInputError(err) {
						return d.UsageErr(err)
					}
					return fmt.Errorf("app-setup localizations upload: %w", err)
				}
				if err := shared.ValidateVersionLocalizationValueSet(valuesByLocale); err != nil {
					return d.UsageErr(err)
				}

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("app-setup localizations upload: %w", err)
				}

				resolveCtx, resolveCancel := d.Timeout(ctx)
				resolvedVersionID, err := localizationscli.ResolveVersionIDForUpload(resolveCtx, d, client, strings.TrimSpace(*versionID), *appID)
				resolveCancel()
				if err != nil {
					return fmt.Errorf("app-setup localizations upload: %w", err)
				}

				results, err := d.UploadVersionLocalizations(ctx, client, resolvedVersionID, valuesByLocale, *dryRun)
				if err != nil && len(results) == 0 {
					if shared.IsLocalizationInputError(err) {
						return d.UsageErr(err)
					}
					return fmt.Errorf("app-setup localizations upload: %w", err)
				}
				uploadErr := err

				result := asc.LocalizationUploadResult{
					Type:      normalizedType,
					VersionID: resolvedVersionID,
					DryRun:    *dryRun,
					InputPath: strings.TrimSpace(*path),
					Results:   results,
				}
				shared.FinalizeLocalizationUploadResult(&result, "app-setup localizations upload")

				if err := d.PrintOutputWithRenderers(
					&result, *output.Output, *output.Pretty,
					func() error { return d.RenderLocalizationUploadResult(&result, false) },
					func() error { return d.RenderLocalizationUploadResult(&result, true) },
				); err != nil {
					return err
				}
				if uploadErr != nil || result.FailureArtifactError != "" {
					return appSetupLocalizationUploadReportedError(result.Failed, uploadErr, result.FailureArtifactError)
				}
				return nil
			case shared.LocalizationTypeAppInfo:
				appSelector := d.ResolveAppSelector(*appID)
				resolvedAppID := appSelector.Value
				if resolvedAppID == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --app is required for app-info localizations")
					return shared.MissingRequiredUsageError("--app")
				}
				valuesByLocale, err := shared.ReadLocalizationStrings(*path, locales)
				if err != nil {
					if shared.IsLocalizationInputError(err) {
						return d.UsageErr(err)
					}
					return fmt.Errorf("app-setup localizations upload: %w", err)
				}
				if err := shared.ValidateAppInfoLocalizationValueSet(valuesByLocale); err != nil {
					return d.UsageErr(err)
				}

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("app-setup localizations upload: %w", err)
				}

				requestCtx, cancel := d.Timeout(ctx)
				resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
				cancel()
				if err != nil {
					return fmt.Errorf("app-setup localizations upload: resolve app: %w", err)
				}

				appInfo, err := shared.RetryReadWithFreshTimeoutWith(ctx, d, func(resolveCtx context.Context) (string, error) {
					return d.ResolveAppInfoID(resolveCtx, client, resolvedAppID, strings.TrimSpace(*appInfoID))
				})
				if err != nil {
					return fmt.Errorf("app-setup localizations upload: %w", err)
				}

				results, err := shared.UploadAppInfoLocalizations(ctx, client, appInfo, valuesByLocale, *dryRun)
				if err != nil && len(results) == 0 {
					if shared.IsLocalizationInputError(err) {
						return d.UsageErr(err)
					}
					return fmt.Errorf("app-setup localizations upload: %w", err)
				}
				uploadErr := err

				result := asc.LocalizationUploadResult{
					Type:      normalizedType,
					AppID:     resolvedAppID,
					AppInfoID: appInfo,
					DryRun:    *dryRun,
					InputPath: strings.TrimSpace(*path),
					Results:   results,
				}
				shared.FinalizeLocalizationUploadResult(&result, "app-setup localizations upload")

				if err := d.PrintOutputWithRenderers(
					&result, *output.Output, *output.Pretty,
					func() error { return d.RenderLocalizationUploadResult(&result, false) },
					func() error { return d.RenderLocalizationUploadResult(&result, true) },
				); err != nil {
					return err
				}
				if uploadErr != nil || result.FailureArtifactError != "" {
					return appSetupLocalizationUploadReportedError(result.Failed, uploadErr, result.FailureArtifactError)
				}
				return nil
			default:
				return fmt.Errorf("app-setup localizations upload: unsupported type %q", normalizedType)
			}
		},
	}
}

func appSetupLocalizationUploadReportedError(failed int, uploadErr error, artifactError string) error {
	message := fmt.Sprintf("app-setup localizations upload: %d locale(s) failed", failed)
	if uploadErr != nil {
		message += ": " + uploadErr.Error()
	}
	if strings.TrimSpace(artifactError) != "" {
		message += "; write failure artifact: " + artifactError
	}
	return shared.NewReportedError(shared.NewErrorWithCause(errors.New(message), shared.KeepReadOnlyRefusal(nil, uploadErr)))
}
