package publish

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/metadata"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

type publishVersionMetadataOptions struct {
	VersionID      string
	Version        string
	Dir            string
	ValuesByLocale map[string]map[string]string
}

func applyPublishVersionMetadata(ctx context.Context, d *shared.Deps, client *asc.Client, opts publishVersionMetadataOptions) ([]asc.LocalizationUploadLocaleResult, error) {
	versionID := strings.TrimSpace(opts.VersionID)
	if versionID == "" {
		return nil, fmt.Errorf("version ID is %w", inputerror.ErrRequired)
	}

	valuesByLocale := opts.ValuesByLocale
	if valuesByLocale == nil {
		var err error
		valuesByLocale, err = loadPublishVersionMetadataValues(d.OSPath(opts.Dir), opts.Version)
		if err != nil {
			return nil, err
		}
	}

	results, warnings, err := d.UploadVersionLocalizationsWithWarnings(ctx, client, versionID, valuesByLocale, false, shared.SubmitReadinessOptions{})
	if err != nil && len(results) == 0 {
		return nil, err
	}
	if len(warnings) > 0 {
		if warnErr := shared.PrintSubmitReadinessCreateWarnings(d.IO.ErrOut, warnings); warnErr != nil {
			return nil, warnErr
		}
	}
	if err != nil {
		result := asc.LocalizationUploadResult{
			Type:      shared.LocalizationTypeVersion,
			VersionID: versionID,
			InputPath: strings.TrimSpace(opts.Dir),
			Results:   results,
		}
		d.FinalizeLocalizationUploadResult(&result, "publish")
		recoveryErr := fmt.Errorf("publish version metadata: %d locale(s) failed", result.Failed)
		if result.FailureArtifactPath != "" {
			recoveryErr = fmt.Errorf("%w; retry artifact: %s", recoveryErr, result.FailureArtifactPath)
		}
		if result.FailureArtifactError != "" {
			recoveryErr = fmt.Errorf("%w; write retry artifact: %s", recoveryErr, result.FailureArtifactError)
		}
		return results, errors.Join(recoveryErr, err)
	}
	return results, nil
}

// exportedVersionMetadataError refuses to put the text of the requested version
// on the other version that Xcode exported.
func exportedVersionMetadataError(requested, exported string) error {
	return shared.WithDiagnostic(shared.WithRecoveryHints(
		shared.NewValidationError(fmt.Errorf("the exported app is version %s, but --version and the --metadata-dir text are for %s; nothing was uploaded", exported, requested)),
		fmt.Sprintf("To publish %s, run the command with --version %s and text for that version in --metadata-dir. To publish %s, make the app's CFBundleShortVersionString use MARKETING_VERSION, which --version sets.", exported, exported, requested),
		"Pass --version with the version of the exported app and text for it in --metadata-dir, or make the app's CFBundleShortVersionString use MARKETING_VERSION, which --version sets.",
	), shared.DiagnosticConflictingInput, "--version")
}

// requireAcceptedMetadataURLs refuses a URL that App Store Connect is certain to
// refuse, before the build is uploaded. Applying the metadata skips a locale
// that the version already has unchanged, and a new version starts with the text
// of an earlier one, so a match there passes. When a read fails or there are
// more than five earlier versions, only applying the metadata checks the URLs.
func requireAcceptedMetadataURLs(ctx context.Context, d *shared.Deps, client *asc.Client, appID, version, platform string, valuesByLocale map[string]map[string]string) error {
	urlErr := shared.ValidateVersionLocalizationURLs(valuesByLocale)
	if urlErr == nil {
		return nil
	}
	existing, found, err := findPublishAppStoreVersion(ctx, d, client, appID, version, platform)
	if shared.IsAmbiguousSelection(err) {
		return err
	}
	if err != nil {
		return nil
	}
	var versions []asc.Resource[asc.AppStoreVersionAttributes]
	if found {
		versions = append(versions, existing.Data)
	} else {
		requestCtx, cancel := d.Timeout(ctx)
		all, err := client.GetAppStoreVersions(requestCtx, appID, asc.WithAppStoreVersionsPlatforms([]string{platform}), asc.Limit[asc.AppStoreVersionsOption](5))
		cancel()
		if err != nil || strings.TrimSpace(all.Links.Next) != "" {
			return nil
		}
		versions = all.Data
	}
	for _, candidate := range versions {
		_, _, err := d.UploadVersionLocalizationsWithWarnings(ctx, client, candidate.ID, valuesByLocale, true, shared.SubmitReadinessOptions{})
		if !shared.IsLocalizationInputError(err) {
			return nil
		}
		urlErr = err
	}
	return urlErr
}

// warnPublishNullMetadata names each field that a metadata file sets to null.
// publish appstore never clears store text, so it says how to do that instead.
func warnPublishNullMetadata(d *shared.Deps, nulls []publishNullMetadataField, version, platform string) {
	for _, null := range nulls {
		fmt.Fprintf(d.IO.ErrOut, "Warning: --metadata-dir sets %s to null for locale %s; publish appstore does not clear fields, so the value in App Store Connect is left unchanged\n", null.field, null.locale)
		if null.field == "promotionalText" {
			fmt.Fprintf(d.IO.ErrOut, "To clear it after publishing, run: asc localizations update --app APP_ID --version %q --platform %s --locale %q --clear-promotional-text --confirm\n", version, platform, null.locale)
		}
	}
}

type publishNullMetadataField struct {
	locale string
	field  string
}

func loadPublishVersionMetadataValues(dir, version string) (map[string]map[string]string, error) {
	values, _, err := loadPublishVersionMetadata(dir, version)
	return values, err
}

func loadPublishVersionMetadata(dir, version string) (map[string]map[string]string, []publishNullMetadataField, error) {
	versionDir, err := publishVersionMetadataDir(dir, version)
	if err != nil {
		return nil, nil, err
	}

	entries, err := metadata.ReadMetadataDir(filepath.Dir(filepath.Dir(versionDir)), "version", filepath.Base(versionDir))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read %s: %w", versionDir, err)
	}

	valuesByLocale := make(map[string]map[string]string)
	var nulls []publishNullMetadataField
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}

		locale := strings.TrimSpace(strings.TrimSuffix(entry.Name(), ".json"))
		if locale == "" {
			continue
		}
		path, err := metadata.VersionLocalizationFilePath(dir, version, locale)
		if err != nil {
			return nil, nil, err
		}
		locale = strings.TrimSuffix(filepath.Base(path), ".json")
		if locale == metadata.DefaultLocale {
			return nil, nil, fmt.Errorf("%s is not a locale and is not applied here; add a file for each locale, or apply it with asc metadata push once the version exists", entry.Name())
		}
		if _, exists := valuesByLocale[locale]; exists {
			return nil, nil, fmt.Errorf("more than one file in %s is for locale %s", versionDir, locale)
		}

		path = filepath.Join(versionDir, entry.Name())
		localization, nullFields, err := metadata.ReadVersionLocalizationFileWithNulls(path)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read %s: %w", path, err)
		}
		values := shared.MapVersionLocalizationStrings(asc.AppStoreVersionLocalizationAttributes{
			Description:     localization.Description,
			Keywords:        localization.Keywords,
			MarketingURL:    localization.MarketingURL,
			PromotionalText: localization.PromotionalText,
			SupportURL:      localization.SupportURL,
			WhatsNew:        localization.WhatsNew,
		})
		if len(values) == 0 {
			return nil, nil, fmt.Errorf("locale file %q has no version metadata values", entry.Name())
		}
		valuesByLocale[locale] = values
		for _, field := range nullFields {
			nulls = append(nulls, publishNullMetadataField{locale: locale, field: field})
		}
	}

	if len(valuesByLocale) == 0 {
		return nil, nil, fmt.Errorf("no version metadata JSON files found in %q", versionDir)
	}
	return valuesByLocale, nulls, nil
}

func publishVersionMetadataDir(dir, version string) (string, error) {
	probePath, err := metadata.VersionLocalizationFilePath(dir, version, "en-US")
	if err != nil {
		return "", err
	}
	return filepath.Dir(probePath), nil
}
