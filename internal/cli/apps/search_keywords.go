package apps

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newAppsSearchKeywordsCommand returns the search keywords command group.
func newAppsSearchKeywordsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "search-keywords",
		ShortUsage: "asc apps search-keywords <subcommand> [flags]",
		ShortHelp:  "Read app keywords and update version-localized keyword text.",
		LongHelp: `Read app keywords and update version-localized keyword text.

Apple exposes the app-level App Store Connect ` + "`searchKeywords`" + `
resource as read-only. The set command preserves its released spelling but
updates the supported App Store version-localization keywords attribute.

Examples:
  asc apps search-keywords list --app "APP_ID" --platform IOS --locale "en-US"
  asc apps search-keywords set --app "APP_ID" --version "1.2.3" --locale "en-US" --platform IOS --keywords "kw1,kw2" --confirm`,
	},
		newAppsSearchKeywordsListCommand(d),
		newAppsSearchKeywordsSetCommand(d),
	)
}

// newAppsSearchKeywordsSetCommand returns the search keywords set subcommand.
func newAppsSearchKeywordsSetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("apps search-keywords set", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	version := fs.String("version", "", "App Store version string (required)")
	locale := fs.String("locale", "", "Version localization locale (required; for example en-US)")
	platform := fs.String("platform", "", "App Store version platform: IOS, MAC_OS, TV_OS, VISION_OS (required only when ambiguous)")
	keywords := shared.BindOnceCSVFlag(fs, "keywords", "Version-localized keywords (comma-separated)")
	shared.ReplacingListFlags(fs, "keywords")
	confirm := fs.Bool("confirm", false, "Confirm replacing the localization's keywords")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "set",
		ShortUsage: "asc apps search-keywords set --app \"APP_ID\" --version \"1.2.3\" --locale \"en-US\" --keywords \"kw1,kw2\" --confirm",
		ShortHelp:  "Replace keyword text for an App Store version localization.",
		LongHelp: `Replace keyword text for an App Store version localization.

The app-level searchKeywords relationship is read-only. This command resolves
the requested App Store version and locale, then updates
appStoreVersionLocalizations.attributes.keywords.

Existing scripts must add --version and --locale. Use --platform when the same
version string exists on more than one platform.

Examples:
  asc apps search-keywords set --app "APP_ID" --version "1.2.3" --locale "en-US" --keywords "kw1,kw2" --confirm
  asc apps search-keywords set --app "APP_ID" --version "1.2.3" --locale "en-US" --platform IOS --keywords "kw1,kw2" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			versionValue := strings.TrimSpace(*version)
			if versionValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --version is required to select an App Store version; existing invocations must add --version and --locale")
				return shared.MissingRequiredUsageError("--version")
			}

			localeValue := strings.TrimSpace(*locale)
			if localeValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --locale is required to select a version localization; existing invocations must add --version and --locale")
				return shared.MissingRequiredUsageError("--locale")
			}
			canonicalLocale, err := shared.CanonicalizeAppStoreLocalizationLocale(localeValue)
			if err != nil {
				return d.UsageErr(err)
			}

			platformValue := strings.TrimSpace(*platform)
			if platformValue != "" {
				platformValue, err = shared.NormalizeAppStoreVersionPlatform(platformValue)
				if err != nil {
					return d.UsageErr(err)
				}
			}

			keywordValue := strings.TrimSpace(keywords.String())
			if keywordValue == "" {
				return d.RequiredFlag("--keywords")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			if err := shared.ValidateVersionLocalizationAttributes(asc.AppStoreVersionLocalizationAttributes{Keywords: keywordValue}); err != nil {
				return d.UsageErr(err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("apps search-keywords set: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			versionID, err := resolveSearchKeywordsVersionID(requestCtx, client, resolvedAppID, versionValue, platformValue)
			if err != nil {
				return fmt.Errorf("apps search-keywords set: %w", err)
			}

			localizationID, err := resolveSearchKeywordsLocalizationID(requestCtx, client, versionID, canonicalLocale)
			if err != nil {
				return fmt.Errorf("apps search-keywords set: %w", err)
			}

			resp, err := client.UpdateAppStoreVersionLocalizationFields(requestCtx, localizationID, map[string]string{
				"keywords": keywordValue,
			})
			if err != nil {
				return fmt.Errorf("apps search-keywords set: failed to update locale %q: %w", canonicalLocale, err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func resolveSearchKeywordsVersionID(ctx context.Context, client *asc.Client, appID, version, platform string) (string, error) {
	opts := []asc.AppStoreVersionsOption{
		asc.WithAppStoreVersionsVersionStrings([]string{version}),
		asc.Limit[asc.AppStoreVersionsOption](200),
	}
	if platform != "" {
		opts = append(opts, asc.WithAppStoreVersionsPlatforms([]string{platform}))
	}

	firstPage, err := client.GetAppStoreVersions(ctx, appID, opts...)
	if err != nil {
		return "", fmt.Errorf("failed to resolve App Store version: %w", err)
	}
	allPages, err := asc.PaginateAll(ctx, firstPage, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetAppStoreVersions(pageCtx, appID, asc.NextURL[asc.AppStoreVersionsOption](nextURL))
	})
	if err != nil {
		return "", fmt.Errorf("failed to resolve App Store version: %w", err)
	}
	versions, ok := allPages.(*asc.AppStoreVersionsResponse)
	if !ok {
		return "", fmt.Errorf("failed to resolve App Store version: unexpected response type %T", allPages)
	}

	candidates := make([]asc.Resource[asc.AppStoreVersionAttributes], 0, len(versions.Data))
	for _, item := range versions.Data {
		if !strings.EqualFold(strings.TrimSpace(item.Attributes.VersionString), version) {
			continue
		}
		if platform != "" && !strings.EqualFold(strings.TrimSpace(string(item.Attributes.Platform)), platform) {
			continue
		}
		candidates = append(candidates, item)
	}

	switch len(candidates) {
	case 0:
		notFound := fmt.Errorf("app store version not found for version %q", version)
		if platform != "" {
			notFound = fmt.Errorf("app store version not found for version %q and platform %q", version, platform)
		}
		notFound = shared.WithAppStoreVersionNotFoundDiagnostics(ctx, client, appID, version, platform, notFound)
		if id, _, _, ok := shared.ListedAppStoreVersion(notFound); ok {
			return id, nil
		}
		return "", notFound
	case 1:
		return candidates[0].ID, nil
	}

	return "", shared.AmbiguousAppStoreVersionError(version, platform, candidates, "--platform", "")
}

func resolveSearchKeywordsLocalizationID(ctx context.Context, client *asc.Client, versionID, locale string) (string, error) {
	firstPage, err := client.GetAppStoreVersionLocalizations(
		ctx,
		versionID,
		asc.WithAppStoreVersionLocalizationLocales([]string{locale}),
		asc.Limit[asc.AppStoreVersionLocalizationsOption](200),
	)
	if err != nil {
		return "", fmt.Errorf("failed to resolve version localization: %w", err)
	}
	allPages, err := asc.PaginateAll(ctx, firstPage, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetAppStoreVersionLocalizations(pageCtx, versionID, asc.NextURL[asc.AppStoreVersionLocalizationsOption](nextURL))
	})
	if err != nil {
		return "", fmt.Errorf("failed to resolve version localization: %w", err)
	}
	localizations, ok := allPages.(*asc.AppStoreVersionLocalizationsResponse)
	if !ok {
		return "", fmt.Errorf("failed to resolve version localization: unexpected response type %T", allPages)
	}

	candidates := make([]asc.Resource[asc.AppStoreVersionLocalizationAttributes], 0, len(localizations.Data))
	for _, item := range localizations.Data {
		if strings.EqualFold(strings.TrimSpace(item.Attributes.Locale), locale) {
			candidates = append(candidates, item)
		}
	}

	switch len(candidates) {
	case 0:
		return "", fmt.Errorf("no existing version localization found for locale %q", locale)
	case 1:
		return candidates[0].ID, nil
	default:
		return "", shared.AmbiguousLocalizationError("version localization", locale, shared.LocalizationCandidates(candidates, func(attributes asc.AppStoreVersionLocalizationAttributes) string { return attributes.Locale }))
	}
}

// newAppsSearchKeywordsListCommand returns the search keywords list subcommand.
func newAppsSearchKeywordsListCommand(d *shared.Deps) *ffcli.Command {
	var platforms, locales []string

	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "apps search-keywords list",
		Name:        "list",
		ShortUsage:  "asc apps search-keywords list --app \"APP_ID\" --platform IOS --locale \"en-US\"",
		ShortHelp:   "List search keywords for an app.",
		LongHelp: `List search keywords for an app on one platform in one locale.

Examples:
  asc apps search-keywords list --app "APP_ID" --platform IOS --locale "en-US"`,
		ParentFlag:           "app",
		ParentUsage:          "App Store Connect app ID (or ASC_APP_ID env)",
		ResolveApp:           true,
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		NextConflicts:        []string{"platform", "locale"},
		Flags: func(fs *flag.FlagSet) func() error {
			next := fs.Lookup("next").Value
			platform := fs.String("platform", "", "Platform: IOS, MAC_OS, TV_OS, VISION_OS (required unless --next is set)")
			locale := fs.String("locale", "", "Locale, for example en-US (required unless --next is set)")
			return func() (err error) {
				if platforms, err = shared.NormalizeAppStoreVersionPlatforms(*platform); err != nil {
					return d.UsageErr(fmt.Errorf("apps search-keywords list: %w", err))
				}
				locales = shared.SplitCSV(*locale)
				for i := range locales {
					if locales[i], err = shared.CanonicalizeAppStoreLocalizationLocale(locales[i]); err != nil {
						return d.UsageErr(fmt.Errorf("apps search-keywords list: %w", err))
					}
				}
				if strings.TrimSpace(next.String()) != "" {
					return nil
				}
				for _, filter := range []struct {
					flag   string
					values []string
				}{{"--platform", platforms}, {"--locale", locales}} {
					switch {
					case len(filter.values) == 0:
						return d.RequiredFlag(filter.flag)
					case len(filter.values) > 1:
						return shared.WithDiagnostic(d.InvalidUsageErrorf("apps search-keywords list: %s takes one value", filter.flag), shared.DiagnosticInvalidInput, filter.flag)
					}
				}
				return nil
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, appID string, limit int, next string) (asc.PaginatedResponse, error) {
			opts := []asc.AppSearchKeywordsOption{
				asc.Limit[asc.AppSearchKeywordsOption](limit),
				asc.NextURL[asc.AppSearchKeywordsOption](next),
			}
			if len(platforms) > 0 {
				opts = append(opts, asc.WithAppSearchKeywordsPlatforms(platforms))
			}
			if len(locales) > 0 {
				opts = append(opts, asc.WithAppSearchKeywordsLocales(locales))
			}
			return client.GetAppSearchKeywords(ctx, appID, opts...)
		},
	})
}
