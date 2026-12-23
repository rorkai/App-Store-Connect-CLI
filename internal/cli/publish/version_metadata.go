package publish

import (
	"context"
	"errors"
	"fmt"
	"os"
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

func loadPublishVersionMetadataValues(dir, version string) (map[string]map[string]string, error) {
	versionDir, err := publishVersionMetadataDir(dir, version)
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(versionDir)
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", versionDir, err)
	}

	valuesByLocale := make(map[string]map[string]string)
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
			return nil, err
		}
		locale = strings.TrimSuffix(filepath.Base(path), ".json")
		if locale == metadata.DefaultLocale {
			return nil, fmt.Errorf("%s is not a locale and is not applied here; add a file for each locale, or apply it with asc metadata push once the version exists", entry.Name())
		}
		if _, exists := valuesByLocale[locale]; exists {
			return nil, fmt.Errorf("more than one file in %s is for locale %s", versionDir, locale)
		}

		path = filepath.Join(versionDir, entry.Name())
		localization, err := metadata.ReadVersionLocalizationFile(path)
		if err != nil {
			return nil, fmt.Errorf("failed to read %s: %w", path, err)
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
			return nil, fmt.Errorf("locale file %q has no version metadata values", entry.Name())
		}
		valuesByLocale[locale] = values
	}

	if len(valuesByLocale) == 0 {
		return nil, fmt.Errorf("no version metadata JSON files found in %q", versionDir)
	}
	return valuesByLocale, nil
}

func publishVersionMetadataDir(dir, version string) (string, error) {
	probePath, err := metadata.VersionLocalizationFilePath(dir, version, "en-US")
	if err != nil {
		return "", err
	}
	return filepath.Dir(probePath), nil
}
