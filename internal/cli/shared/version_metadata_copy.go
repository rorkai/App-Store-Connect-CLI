package shared

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const versionMetadataCopyConcurrency = 4

// VersionMetadataCopyOptions defines a metadata carry-forward operation between App Store versions.
type VersionMetadataCopyOptions struct {
	AppID                string
	Platform             string
	SourceVersion        string
	DestinationVersionID string
	SelectedFields       []string
	DryRun               bool
}

// NormalizeVersionMetadataCopyFields validates a comma-separated field list against version localization keys.
func NormalizeVersionMetadataCopyFields(value, flagName string) ([]string, error) {
	if _, err := SplitSelectionCSV(value, InvalidFlagValueError{Flag: flagName, Allowed: VersionLocalizationKeys(), List: true}); err != nil {
		return nil, err
	}
	fields := SplitUniqueCSV(value)
	if len(fields) == 0 {
		return nil, nil
	}

	allowed := make(map[string]struct{}, len(VersionLocalizationKeys()))
	for _, field := range VersionLocalizationKeys() {
		allowed[field] = struct{}{}
	}
	for _, field := range fields {
		if _, ok := allowed[field]; !ok {
			return nil, &InvalidFlagValueError{Flag: flagName, Allowed: VersionLocalizationKeys(), List: true}
		}
	}

	return fields, nil
}

// ResolveVersionMetadataCopyFields applies explicit includes/excludes to the supported metadata field set.
func ResolveVersionMetadataCopyFields(copyFields, excludeFields []string) ([]string, error) {
	selected := make([]string, 0, len(VersionLocalizationKeys()))
	if len(copyFields) == 0 {
		selected = append(selected, VersionLocalizationKeys()...)
	} else {
		selected = append(selected, copyFields...)
	}

	if len(excludeFields) > 0 {
		excluded := make(map[string]struct{}, len(excludeFields))
		for _, field := range excludeFields {
			excluded[field] = struct{}{}
		}

		filtered := make([]string, 0, len(selected))
		for _, field := range selected {
			if _, skip := excluded[field]; skip {
				continue
			}
			filtered = append(filtered, field)
		}
		selected = filtered
	}

	if len(selected) == 0 {
		return nil, fmt.Errorf("no metadata fields selected after applying --copy-fields and --exclude-fields")
	}

	return selected, nil
}

// CopyVersionMetadataFromSource copies selected localization metadata from one version into another.
// When writing a locale fails, it returns the error with a summary of the
// locales it copied, failed to copy, and did not attempt.
func CopyVersionMetadataFromSource(
	ctx context.Context,
	client *asc.Client,
	opts VersionMetadataCopyOptions,
) (*asc.AppStoreVersionMetadataCopySummary, error) {
	sourceVersion, err := findSourceAppStoreVersion(
		ctx,
		client,
		strings.TrimSpace(opts.AppID),
		strings.TrimSpace(opts.Platform),
		strings.TrimSpace(opts.SourceVersion),
		strings.TrimSpace(opts.DestinationVersionID),
	)
	if err != nil {
		return nil, err
	}

	var (
		sourceLocalizations, destinationLocalizations []asc.Resource[asc.AppStoreVersionLocalizationAttributes]
		sourceErr, destinationErr                     error
		lists                                         sync.WaitGroup
	)
	lists.Go(func() {
		sourceLocalizations, sourceErr = listAllAppStoreVersionLocalizations(ctx, client, sourceVersion.ID)
	})
	lists.Go(func() {
		destinationLocalizations, destinationErr = listAllAppStoreVersionLocalizations(ctx, client, strings.TrimSpace(opts.DestinationVersionID))
	})
	lists.Wait()
	if sourceErr != nil {
		return nil, fmt.Errorf("failed to list source localizations: %w", sourceErr)
	}
	if destinationErr != nil {
		return nil, fmt.Errorf("failed to list destination localizations: %w", destinationErr)
	}

	destinationByLocale := make(map[string]string, len(destinationLocalizations))
	for _, item := range destinationLocalizations {
		locale := strings.TrimSpace(item.Attributes.Locale)
		if locale == "" {
			continue
		}
		destinationByLocale[locale] = item.ID
	}

	summary := &asc.AppStoreVersionMetadataCopySummary{
		SourceVersion:   strings.TrimSpace(opts.SourceVersion),
		SourceVersionID: sourceVersion.ID,
		SelectedFields:  append([]string(nil), opts.SelectedFields...),
	}

	type localeCopy struct {
		locale        string
		destinationID string
		attributes    asc.AppStoreVersionLocalizationAttributes
		fields        int
	}
	var copies []localeCopy
	for _, sourceLocalization := range sourceLocalizations {
		locale := strings.TrimSpace(sourceLocalization.Attributes.Locale)
		if locale == "" {
			continue
		}

		destinationLocalizationID, ok := destinationByLocale[locale]
		if !ok {
			summary.SkippedLocales = append(summary.SkippedLocales, locale)
			continue
		}

		attributes, copiedFields := buildMetadataCopyAttributes(sourceLocalization.Attributes, opts.SelectedFields)
		if copiedFields == 0 {
			continue
		}
		copies = append(copies, localeCopy{locale: locale, destinationID: destinationLocalizationID, attributes: attributes, fields: copiedFields})
		summary.CopiedLocales++
		summary.CopiedFieldUpdates += copiedFields
	}

	noteWhatsNew := func(item localeCopy) {
		if item.attributes.WhatsNew != "" {
			summary.WhatsNewLocales = append(summary.WhatsNewLocales, item.locale)
		}
	}
	if !opts.DryRun {
		started := make([]bool, len(copies))
		copied := make([]bool, len(copies))
		err := RunBoundedUntilError(len(copies), versionMetadataCopyConcurrency, func(index int) error {
			started[index] = true
			item := copies[index]
			if _, err := client.UpdateAppStoreVersionLocalization(ctx, item.destinationID, item.attributes.UpdateAttributes()); err != nil {
				return fmt.Errorf("failed to copy metadata for locale %q: %w", item.locale, err)
			}
			copied[index] = true
			return nil
		})
		if err != nil {
			summary.CopiedLocales, summary.CopiedFieldUpdates = 0, 0
			var notAttempted []string
			for index, item := range copies {
				switch {
				case copied[index]:
					summary.CopiedLocales++
					summary.CopiedFieldUpdates += item.fields
					summary.CopiedLocaleNames = append(summary.CopiedLocaleNames, item.locale)
					noteWhatsNew(item)
				case started[index]:
					summary.FailedLocales = append(summary.FailedLocales, item.locale)
				default:
					summary.NotAttemptedLocales = append(summary.NotAttemptedLocales, item.locale)
					notAttempted = append(notAttempted, strconv.Quote(item.locale))
				}
			}
			if len(notAttempted) > 0 {
				err = errors.Join(err, fmt.Errorf("did not attempt locales %s after the failure", strings.Join(notAttempted, ", ")))
			}
			return summary, err
		}
	}

	for _, item := range copies {
		noteWhatsNew(item)
	}
	return summary, nil
}

// PrintCopiedWhatsNewNote names the locales whose What's New a copy carried over
// from the source version, and the command that writes the text of version. when
// says when to run it; empty means at any time.
func PrintCopiedWhatsNewNote(stderr io.Writer, summary *asc.AppStoreVersionMetadataCopySummary, appID, version, versionID, when string) {
	if summary == nil || len(summary.WhatsNewLocales) == 0 {
		return
	}
	fmt.Fprintf(stderr, "Note: What's New was copied from %s (%s); to write the text for %s%s: %s localizations update --app %q --version %q --locale LOCALE --whats-new TEXT\n",
		summary.SourceVersion, strings.Join(summary.WhatsNewLocales, ", "), version, when, NextCommandPrefix(), appID, versionID)
}

// RequireVersionMetadataCopySource refuses a --copy-metadata-from version that
// does not exist, before the caller creates or changes the version to copy it
// to. destinationVersionID is that version, or empty when it does not exist.
func RequireVersionMetadataCopySource(ctx context.Context, client *asc.Client, appID, platform, sourceVersion, destinationVersionID string) error {
	_, err := findSourceAppStoreVersion(ctx, client, appID, platform, sourceVersion, destinationVersionID)
	return err
}

func findSourceAppStoreVersion(
	ctx context.Context,
	client *asc.Client,
	appID string,
	platform string,
	sourceVersionString string,
	excludeVersionID string,
) (*asc.Resource[asc.AppStoreVersionAttributes], error) {
	versionValue := strings.TrimSpace(sourceVersionString)
	platformValue := strings.TrimSpace(platform)

	resp, err := client.GetAppStoreVersions(
		ctx,
		appID,
		asc.WithAppStoreVersionsVersionStrings([]string{versionValue}),
		asc.WithAppStoreVersionsPlatforms([]string{platformValue}),
		asc.Limit[asc.AppStoreVersionsOption](200),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to lookup source version %q: %w", versionValue, err)
	}
	if resp == nil {
		return nil, fmt.Errorf("empty source version response")
	}

	matches := make([]asc.Resource[asc.AppStoreVersionAttributes], 0, len(resp.Data))
	for _, version := range resp.Data {
		if strings.TrimSpace(version.ID) == strings.TrimSpace(excludeVersionID) {
			continue
		}
		if strings.TrimSpace(version.Attributes.VersionString) != versionValue {
			continue
		}
		if strings.TrimSpace(string(version.Attributes.Platform)) != platformValue {
			continue
		}
		matches = append(matches, version)
	}

	pageHasNext := strings.TrimSpace(resp.Links.Next) != ""
	if len(matches) == 0 {
		if pageHasNext {
			return nil, MarkAmbiguousSelectionSample(&AmbiguousSelectionError{
				Kind:        "source app store version",
				Description: fmt.Sprintf("version %q on platform %s", versionValue, platformValue),
				Candidates:  AppStoreVersionCandidates(matches),
				Hint:        "App Store Connect returned an incomplete version sample; --copy-metadata-from cannot select safely.",
			})
		}
		if !IsAppStoreVersionString(versionValue) {
			fetched, idErr := ResolveOwnedAppStoreVersionByID(ctx, client, appID, versionValue, platformValue)
			if idErr == nil {
				if strings.TrimSpace(fetched.ID) == strings.TrimSpace(excludeVersionID) {
					return nil, WithDiagnostic(NewValidationError(fmt.Errorf("source version %q matches the destination version", versionValue)), DiagnosticInvalidInput, "--copy-metadata-from")
				}
				return &fetched, nil
			}
			if !asc.IsNotFound(idErr) {
				if diag, ok := DiagnosticFromError(idErr); ok && diag.Parameter == "--version-id" {
					return nil, WithDiagnostic(idErr, diag.Code, "--copy-metadata-from")
				}
				return nil, idErr
			}
		}
		return nil, WithDiagnostic(
			NewErrorWithCause(fmt.Errorf("source version %q not found for platform %s", versionValue, platformValue), asc.ErrNotFound),
			DiagnosticResourceNotFound,
			"--copy-metadata-from",
		)
	}
	if len(matches) > 1 || pageHasNext {
		ambiguous := &AmbiguousSelectionError{
			Kind:        "source app store version",
			Description: fmt.Sprintf("version %q on platform %s", versionValue, platformValue),
			Candidates:  AppStoreVersionCandidates(matches),
			Hint:        "App Store Connect returned duplicate versions for this string; --copy-metadata-from cannot select between them.",
		}
		if pageHasNext {
			return nil, MarkAmbiguousSelectionSample(ambiguous)
		}
		return nil, ambiguous
	}

	return &matches[0], nil
}

func listAllAppStoreVersionLocalizations(
	ctx context.Context,
	client *asc.Client,
	versionID string,
) ([]asc.Resource[asc.AppStoreVersionLocalizationAttributes], error) {
	firstPage, err := client.GetAppStoreVersionLocalizations(ctx, versionID, asc.Limit[asc.AppStoreVersionLocalizationsOption](200))
	if err != nil {
		return nil, err
	}
	allPages, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetAppStoreVersionLocalizations(ctx, versionID, asc.NextURL[asc.AppStoreVersionLocalizationsOption](nextURL))
	})
	if err != nil {
		return nil, err
	}

	allLocalizations, ok := allPages.(*asc.AppStoreVersionLocalizationsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected localizations response type: %T", allPages)
	}
	return allLocalizations.Data, nil
}

func buildMetadataCopyAttributes(
	source asc.AppStoreVersionLocalizationAttributes,
	selectedFields []string,
) (asc.AppStoreVersionLocalizationAttributes, int) {
	attrs := asc.AppStoreVersionLocalizationAttributes{}
	copiedFields := 0

	for _, field := range selectedFields {
		switch field {
		case "description":
			if strings.TrimSpace(source.Description) != "" {
				attrs.Description = source.Description
				copiedFields++
			}
		case "keywords":
			if strings.TrimSpace(source.Keywords) != "" {
				attrs.Keywords = source.Keywords
				copiedFields++
			}
		case "marketingUrl":
			if strings.TrimSpace(source.MarketingURL) != "" {
				attrs.MarketingURL = source.MarketingURL
				copiedFields++
			}
		case "promotionalText":
			if strings.TrimSpace(source.PromotionalText) != "" {
				attrs.PromotionalText = source.PromotionalText
				copiedFields++
			}
		case "supportUrl":
			if strings.TrimSpace(source.SupportURL) != "" {
				attrs.SupportURL = source.SupportURL
				copiedFields++
			}
		case "whatsNew":
			if strings.TrimSpace(source.WhatsNew) != "" {
				attrs.WhatsNew = source.WhatsNew
				copiedFields++
			}
		}
	}

	return attrs, copiedFields
}
