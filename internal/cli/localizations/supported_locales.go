package localizations

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type supportedLocaleEntry struct {
	Locale         string `json:"locale"`
	Name           string `json:"name,omitempty"`
	Configured     *bool  `json:"configured,omitempty"`
	LocalizationID string `json:"localizationId,omitempty"`
}

type supportedLocalesResult struct {
	VersionID          string                 `json:"versionId,omitempty"`
	CatalogLocaleCount int                    `json:"catalogLocaleCount"`
	ConfiguredCount    *int                   `json:"configuredCount,omitempty"`
	Locales            []supportedLocaleEntry `json:"locales"`
}

// LocalizationsSupportedLocalesCommand returns the supported-locales subcommand.
func newLocalizationsSupportedLocalesCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("supported-locales", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version", "appStoreVersions", "App Store version ID; also shows which locales it has configured")
	shared.BindFlagAlias(fs, "version-id", "version")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "supported-locales",
		ShortUsage: "asc localizations supported-locales [--version \"VERSION_ID\"] [flags]",
		ShortHelp:  "List supported App Store localization locales.",
		LongHelp: `List supported App Store localization locales from the catalog built into the CLI.

App Store Connect has no endpoint for this list, so without --version the
command works offline and needs no credentials. With --version it also shows
which locales that version has already configured.

Examples:
  asc localizations supported-locales
  asc localizations supported-locales --version "VERSION_ID"
  asc localizations supported-locales --version "VERSION_ID" --output json --pretty`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			vid := strings.TrimSpace(*versionID)
			if vid == "" {
				if shared.FlagProvided(fs, "version") {
					return d.RequiredFlag("--version")
				}
				return printSupportedLocales(d, supportedLocalesCatalogResult(), output)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("localizations supported-locales: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			firstPage, err := client.GetAppStoreVersionLocalizations(requestCtx, vid, asc.Limit[asc.AppStoreVersionLocalizationsOption](200))
			if err != nil {
				return fmt.Errorf("localizations supported-locales: failed to fetch configured localizations: %w", err)
			}

			paginated, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
				return client.GetAppStoreVersionLocalizations(ctx, vid, asc.NextURL[asc.AppStoreVersionLocalizationsOption](nextURL))
			})
			if err != nil {
				return fmt.Errorf("localizations supported-locales: paginate configured localizations: %w", err)
			}

			resp, ok := paginated.(*asc.AppStoreVersionLocalizationsResponse)
			if !ok {
				return fmt.Errorf("localizations supported-locales: unexpected localization response type %T", paginated)
			}

			return printSupportedLocales(d, buildSupportedLocalesResult(vid, resp), output)
		},
	}
}

func printSupportedLocales(d *shared.Deps, result *supportedLocalesResult, output shared.OutputFlags) error {
	return d.PrintOutputWithRenderers(
		result,
		*output.Output,
		*output.Pretty,
		func() error {
			renderSupportedLocales(d, result, false)
			return nil
		},
		func() error {
			renderSupportedLocales(d, result, true)
			return nil
		},
	)
}

func supportedLocalesCatalogResult() *supportedLocalesResult {
	catalog := shared.AppStoreLocalizationCatalog()
	result := &supportedLocalesResult{
		CatalogLocaleCount: len(catalog),
		Locales:            make([]supportedLocaleEntry, 0, len(catalog)),
	}
	for _, locale := range catalog {
		result.Locales = append(result.Locales, supportedLocaleEntry{Locale: locale.Code, Name: locale.Name})
	}
	return result
}

func buildSupportedLocalesResult(versionID string, resp *asc.AppStoreVersionLocalizationsResponse) *supportedLocalesResult {
	configured := make(map[string]string, len(resp.Data))
	for _, item := range resp.Data {
		locale := strings.TrimSpace(item.Attributes.Locale)
		if locale == "" {
			continue
		}
		normalized, err := shared.NormalizeAppStoreLocalizationLocale(locale)
		if err == nil {
			locale = normalized
		}
		configured[locale] = item.ID
	}

	configuredCount := len(configured)
	result := supportedLocalesCatalogResult()
	result.VersionID = versionID
	result.ConfiguredCount = &configuredCount

	for index := range result.Locales {
		entry := &result.Locales[index]
		localizationID, isConfigured := configured[entry.Locale]
		entry.Configured = &isConfigured
		entry.LocalizationID = localizationID
		delete(configured, entry.Locale)
	}

	if len(configured) > 0 {
		unknownLocales := make([]string, 0, len(configured))
		for locale := range configured {
			unknownLocales = append(unknownLocales, locale)
		}
		slices.Sort(unknownLocales)
		for _, locale := range unknownLocales {
			result.Locales = append(result.Locales, supportedLocaleEntry{
				Locale:         locale,
				Configured:     new(true),
				LocalizationID: configured[locale],
			})
		}
	}

	return result
}

func renderSupportedLocales(d *shared.Deps, result *supportedLocalesResult, markdown bool) {
	if result.ConfiguredCount == nil {
		rows := make([][]string, 0, len(result.Locales))
		for _, item := range result.Locales {
			rows = append(rows, []string{item.Locale, item.Name})
		}
		d.RenderSection("Supported Locales", []string{"Locale", "Language"}, rows, markdown)
		return
	}
	d.RenderSection(
		"Summary",
		[]string{"Version ID", "Catalog Locales", "Configured Locales"},
		[][]string{{
			result.VersionID,
			strconv.Itoa(result.CatalogLocaleCount),
			strconv.Itoa(*result.ConfiguredCount),
		}},
		markdown,
	)

	headers, rows := supportedLocalesRows(result)
	d.RenderSection("Supported Locales", headers, rows, markdown)
}

func supportedLocalesRows(result *supportedLocalesResult) ([]string, [][]string) {
	headers := []string{"Locale", "Language", "Configured", "Localization ID"}
	rows := make([][]string, 0, len(result.Locales))
	for _, item := range result.Locales {
		rows = append(rows, []string{
			item.Locale,
			shared.OrNA(item.Name),
			strconv.FormatBool(*item.Configured),
			shared.OrNA(item.LocalizationID),
		})
	}
	return headers, rows
}
