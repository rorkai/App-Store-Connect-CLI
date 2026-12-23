package assets

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func screenshotValidateLocales(d *shared.Deps, value string) ([]string, error) {
	var locales []string
	for _, item := range shared.SplitUniqueCSV(value) {
		locale, err := shared.CanonicalizeAppStoreLocalizationLocale(item)
		if err != nil {
			return nil, d.UsageErr(err)
		}
		locales = append(locales, locale)
	}
	return locales, nil
}

// validateScreenshotListing checks the locale directories a fan-out upload of
// rawPath would read. Problems inside the listing become issues, so one run
// reports all of them.
func validateScreenshotListing(d *shared.Deps, rawPath, displayType string, expectedLocales []string, expectedCount int) (*asc.ScreenshotValidateListingResult, error) {
	root := d.OSPath(rawPath)
	info, err := os.Lstat(root)
	if err != nil {
		return nil, markMediaInput(err, shared.DiagnosticFileNotFound)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("refusing to read symlink %q", rawPath)), shared.DiagnosticInvalidInput, "--path")
	}
	if !info.IsDir() {
		return nil, screenshotListingLayoutError(fmt.Errorf("--fan-out needs --path %q to be a directory with one folder per locale, such as en-US", rawPath))
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, markMediaInput(err, shared.DiagnosticFileNotFound)
	}

	listing := &asc.ScreenshotValidateListingResult{Path: rawPath, DisplayType: displayType}
	apiDisplayType := asc.CanonicalScreenshotDisplayTypeForAPI(displayType)
	if apiDisplayType != displayType {
		listing.APIDisplayType = apiDisplayType
	}
	expected := make(map[string]bool, len(expectedLocales))
	for _, locale := range expectedLocales {
		expected[normalizeFanoutLocaleKey(locale)] = true
	}
	seen := make(map[string]string, len(entries))
	add := func(locale, path string) *screenshotValidateResult {
		listing.Localizations = append(listing.Localizations, asc.ScreenshotValidateLocaleResult{
			Locale: locale,
			ScreenshotValidateResult: asc.ScreenshotValidateResult{
				Path: path, DisplayType: displayType, APIDisplayType: listing.APIDisplayType,
			},
		})
		return &listing.Localizations[len(listing.Localizations)-1].ScreenshotValidateResult
	}

	for _, entry := range entries {
		if shouldIgnoreFanoutEntryName(entry.Name()) {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 {
			appendScreenshotValidateError(add(entry.Name(), path), "read_failure", fmt.Errorf("refusing to read symlink %q", path), "Replace the symlink with a real locale directory.")
			continue
		}
		if !entry.IsDir() {
			continue
		}
		locale, skip, nameErr, err := screenshotFanoutDirectoryLocale(path, displayType)
		if err != nil {
			appendScreenshotValidateError(add(entry.Name(), path), "read_failure", err, "Make the folder readable, or move it out of --path.")
			continue
		}
		if skip {
			continue
		}
		// Upload accepts an unknown locale only if the version has it, which a
		// local check can't see, so --locale has to name it.
		if nameErr == nil && !isKnownAppStoreLocalizationLocale(locale) && !expected[normalizeFanoutLocaleKey(locale)] {
			nameErr = fmt.Errorf("unsupported locale %q", locale)
		}
		if nameErr != nil {
			appendScreenshotValidateError(add(entry.Name(), path), "invalid_locale", nameErr, "Name the folder after an App Store locale such as en-US, or move it out of --path.")
			continue
		}
		result := add(locale, path)
		if err := registerUniqueCanonicalFanoutLocale(locale, entry.Name(), "fan-out path", "dirs", seen); err != nil {
			appendScreenshotValidateError(result, "duplicate_locale", err, "Keep one folder per locale.")
			continue
		}
		if len(expected) > 0 && !expected[normalizeFanoutLocaleKey(locale)] {
			appendScreenshotValidateError(result, "unexpected_locale", fmt.Errorf("locale %s is not listed in --locale", locale), "Remove this folder or add its locale to --locale.")
		}
		validateScreenshotLocaleDirectory(result, displayType, apiDisplayType, expectedCount)
	}

	for _, locale := range expectedLocales {
		key := normalizeFanoutLocaleKey(locale)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = locale
		path := filepath.Join(root, locale)
		appendScreenshotValidateError(add(locale, path), "missing_locale", fmt.Errorf("no screenshot folder for locale %s", locale), "Add the folder with its screenshots, or remove the locale from --locale.")
	}
	if len(listing.Localizations) == 0 {
		return nil, screenshotListingLayoutError(fmt.Errorf("no locale directories found in %q; --fan-out needs one folder per locale, such as en-US", rawPath))
	}

	sort.SliceStable(listing.Localizations, func(i, j int) bool {
		return strings.ToLower(listing.Localizations[i].Locale) < strings.ToLower(listing.Localizations[j].Locale)
	})
	for _, item := range listing.Localizations {
		listing.TotalFiles += item.TotalFiles
		listing.ReadyFiles += item.ReadyFiles
		listing.ErrorCount += item.ErrorCount
		listing.WarningCount += item.WarningCount
	}
	return listing, nil
}

func screenshotListingLayoutError(err error) error {
	const hint = "To check one folder of screenshots, remove --fan-out. For several locales, use a directory with one folder per locale, such as en-US."
	return shared.WithJSONRecoveryHint(shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--path"), hint)
}

func validateScreenshotLocaleDirectory(result *screenshotValidateResult, displayType, apiDisplayType string, expectedCount int) {
	candidates, err := collectSupportedScreenshotCandidateFiles(result.Path)
	if err != nil {
		appendScreenshotValidateError(result, "read_failure", err, "Keep only regular, readable files and folders in the locale directory.")
		return
	}
	files := make([]string, 0, len(candidates))
	for _, path := range candidates {
		// An unreadable image stays in files, so the file checks explain it.
		if matches, err := screenshotMatchesDisplayType(path, displayType); err == nil && !matches {
			appendScreenshotValidateIssue(result, screenshotValidateIssue{
				Code:        "skipped_file",
				Severity:    screenshotValidateSeverityWarning,
				FilePath:    path,
				FileName:    filepath.Base(path),
				Message:     fmt.Sprintf("skipped %q: its size does not match %s", path, displayType),
				Remediation: "Fan-out upload skips this file. Nothing to do if it belongs to another device type; otherwise replace it with a screenshot of the right size.",
			})
			continue
		}
		files = append(files, path)
	}
	if len(files) == 0 {
		appendScreenshotValidateError(result, "no_files", noMatchingScreenshotFilesError(result.Path, displayType, len(candidates) > 0), "Add screenshots for this device type to the locale directory.")
		return
	}
	if err := validateUniqueScreenshotUploadFileNames(files); err != nil {
		appendScreenshotValidateError(result, "duplicate_file_name", err, "Give every screenshot in the locale a different file name.")
	}
	checkScreenshotFiles(result, files, apiDisplayType)
	checkScreenshotSetLimit(result)
	checkExpectedScreenshotCount(result, expectedCount)
}

func appendScreenshotValidateError(result *screenshotValidateResult, code string, err error, remediation string) {
	appendScreenshotValidateIssue(result, screenshotValidateIssue{
		Code: code, Severity: screenshotValidateSeverityError, Message: err.Error(), Remediation: remediation,
	})
}
