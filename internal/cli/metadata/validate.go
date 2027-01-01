package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/metadataurl"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

const (
	issueSeverityError   = "error"
	issueSeverityWarning = "warning"
)

// ValidateIssue represents one metadata validation issue.
type ValidateIssue struct {
	Scope    string `json:"scope"`
	File     string `json:"file"`
	Locale   string `json:"locale,omitempty"`
	Version  string `json:"version,omitempty"`
	Field    string `json:"field"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Length   int    `json:"length,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	// ID and Remediation are set on content findings, as in asc validate.
	ID          string `json:"id,omitempty"`
	Remediation string `json:"remediation,omitempty"`
}

// ValidateResult is the structured result for metadata validate.
type ValidateResult struct {
	Dir          string          `json:"dir"`
	FilesScanned int             `json:"filesScanned"`
	Issues       []ValidateIssue `json:"issues"`
	ErrorCount   int             `json:"errorCount"`
	WarningCount int             `json:"warningCount"`
	Valid        bool            `json:"valid"`

	// versions lists the version directories validated, for the --app check.
	versions []string
}

// newMetadataValidateCommand returns the metadata validate subcommand.
func newMetadataValidateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("metadata validate", flag.ExitOnError)

	dir := fs.String("dir", "", "Metadata root directory (required)")
	checkURLs := fs.Bool("check-urls", false, "Fetch support and privacy policy URLs to detect redirects and root pages")
	subscriptionApp := fs.Bool("subscription-app", false, "Enable subscription-specific Terms of Use / EULA link checks")
	version := fs.String("version", "", "Validate only this version's directory, version/<VERSION>, with app-info")
	appID := fs.String("app", "", "Also check online that each validated version directory is an App Store version of this app (app ID, bundle ID, or exact name)")
	platform := fs.String("platform", "", "Platform for the --app check: IOS, MAC_OS, TV_OS, or VISION_OS")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "validate",
		ShortUsage: "asc metadata validate --dir \"./metadata\" [--version VERSION] [--app APP_ID [--platform PLATFORM]] [--check-urls] [--subscription-app]",
		ShortHelp:  "Validate canonical metadata files (offline by default).",
		LongHelp: `Validate canonical metadata files. Validation is offline by default;
--check-urls opts into bounded HTTP checks and --app into an App Store
version check.

Checks:
  - strict JSON schema decode (unknown keys rejected)
  - required fields
  - metadata character limits
  - URL syntax and length for marketing, support, privacy policy, and privacy choices URLs
  - optional redirect, final-host, status, and site-root checks for support and privacy policy URLs
  - implausibly short app name and description values
  - HTML markup in what's new (error) and description (warning)
  - fields and values of categories.json, age-rating.json, and review-information.json
    when present and --version is not set; a password reference is checked
    without reading the password
  - placeholder text, other mobile platforms, beta wording, and test wording
    in localized text (warnings)
  - optional subscription-app Terms of Use / EULA description link heuristic

--version limits the check to version/<VERSION> and app-info, the files
asc metadata push --version reads. --app also checks, online, that each
validated version directory names an App Store version of that app, on
--platform when given, so the push target exists before you push.

Examples:
  asc metadata validate --dir "./metadata"
  asc metadata validate --dir "./metadata" --version "1.2.3"
  asc metadata validate --dir "./metadata" --app "APP_ID" --version "1.2.3" --platform IOS
  asc metadata validate --dir "./metadata" --check-urls
  asc metadata validate --dir "./metadata" --subscription-app
  asc metadata validate --dir "./metadata" --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			dirValue := strings.TrimSpace(*dir)
			if dirValue == "" {
				return metadataRequiredInputError(d, "--dir", "--dir is required")
			}
			if err := requireMetadataDir(d, dirValue, "--dir", []string{includeLocalizations}); err != nil {
				return err
			}

			appValue := strings.TrimSpace(*appID)
			platformValue := strings.TrimSpace(*platform)
			if platformValue != "" {
				if appValue == "" {
					return shared.WithDiagnostic(metadataUsageHintError(
						d,
						"--platform",
						errors.New("--platform selects the App Store version --app checks; pass --app with it"),
						"Pass --app APP_ID with --platform, or omit --platform to validate all metadata under --dir.",
					), shared.DiagnosticConflictingInput, "--platform")
				}
				normalizedPlatform, err := shared.NormalizeAppStoreVersionPlatform(platformValue)
				if err != nil {
					return shared.WithDiagnostic(
						shared.WithJSONRecoveryHint(
							d.UsageErr(err),
							shared.JSONHint(err.Error()+"."),
						),
						shared.DiagnosticInvalidInput,
						"--platform",
					)
				}
				platformValue = normalizedPlatform
			}

			result, err := validateDirWithOptions(ctx, d, dirValue, validateDirOptions{
				checkURLs:       *checkURLs,
				subscriptionApp: *subscriptionApp,
				version:         strings.TrimSpace(*version),
			})
			if err != nil {
				return err
			}
			if appValue != "" {
				versions, versionsHint := result.versions, metadataValidateVersionDirNotFoundHint
				if versionValue := strings.TrimSpace(*version); len(versions) == 0 && versionValue != "" {
					versions, versionsHint = []string{versionValue}, ""
				}
				if err := checkMetadataVersionsExistOnApp(ctx, d, appValue, platformValue, versions, versionsHint); err != nil {
					return fmt.Errorf("metadata validate: %w", err)
				}
			}

			if err := d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return printValidateResultTable(d, result) },
				func() error { return printValidateResultMarkdown(d, result) },
			); err != nil {
				return err
			}

			if result.ErrorCount > 0 {
				var hint shared.JSONHint = metadataValidateReportJSONHint
				code, parameter := shared.DiagnosticStateNotReady, ""
				if result.FilesScanned == 0 {
					hint, code, parameter = shared.JSONHint(fmt.Sprintf(metadataRootDirHint, "--dir")), shared.DiagnosticInvalidInput, "--dir"
					d.PrintHint(string(hint))
				}
				return shared.WithDiagnostic(
					shared.WithJSONRecoveryHint(
						shared.NewValidationReportedError(fmt.Errorf("metadata validate: found %d error(s)", result.ErrorCount)),
						hint,
					),
					code,
					parameter,
				)
			}
			return nil
		},
	}
}

type validateDirOptions struct {
	checkURLs       bool
	subscriptionApp bool
	// version, when set, limits the version checks to version/<version>.
	version    string
	urlChecker metadataurl.Checker
}

// checkMetadataVersionsExistOnApp checks that app, read through the caller's
// key, has an App Store version for each version string, the way metadata push
// resolves one. With no version directories it checks that the app is readable.
func checkMetadataVersionsExistOnApp(ctx context.Context, d *shared.Deps, app, platform string, versions []string, notFoundHint shared.JSONHint) error {
	client, err := d.Client()
	if err != nil {
		return err
	}
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	appID, err := shared.ResolveAppIDWithLookup(requestCtx, client, app)
	if err != nil {
		return err
	}
	if len(versions) == 0 {
		if _, err := client.GetAppWithOptions(requestCtx, appID); err != nil {
			return err
		}
		return nil
	}
	for _, version := range versions {
		if _, _, _, err := resolveVersion(requestCtx, d, client, appID, version, platform); err != nil {
			if errors.Is(err, asc.ErrNotFound) && notFoundHint != "" {
				return shared.WithRecoveryTemplate(err, notFoundHint, "VERSION_DIR", version)
			}
			return err
		}
	}
	return nil
}

func validateDirWithOptions(ctx context.Context, d *shared.Deps, dir string, options validateDirOptions) (ValidateResult, error) {
	result := ValidateResult{
		Dir:    dir,
		Issues: make([]ValidateIssue, 0),
	}
	urlTargets := make([]metadataURLTarget, 0)

	appInfoDir := filepath.Join(dir, appInfoDirName)
	appInfoEntries, err := ReadMetadataDir(dir, appInfoDirName)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ValidateResult{}, fmt.Errorf("metadata validate: failed to read %s: %w", appInfoDir, err)
	}
	if err == nil {
		seenAppInfoLocales := make(map[string]string)
		for _, entry := range appInfoEntries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
				continue
			}
			locale := strings.TrimSuffix(entry.Name(), ".json")
			resolvedLocale, localeErr := validateLocale(locale)
			if localeErr != nil {
				return ValidateResult{}, metadataLocaleFileError(d, "app-info", entry.Name(), localeErr)
			}
			if err := recordCanonicalLocaleFile(seenAppInfoLocales, resolvedLocale, entry.Name()); err != nil {
				return ValidateResult{}, d.UsageErr(err)
			}
			filePath := filepath.Join(appInfoDir, entry.Name())

			data, readErr := readFileNoFollow(filePath)
			if readErr != nil {
				return ValidateResult{}, localizationSchemaUsageError(d, appInfoDirName, filePath, readErr)
			}
			fieldIntentIssues, hasClear, clearOnly, fieldIntentErr := metadataFieldIntentIssues(data, appInfoPlanFields, resolvedLocale != DefaultLocale)
			if fieldIntentErr != nil {
				return ValidateResult{}, localizationSchemaUsageError(d, appInfoDirName, filePath, fieldIntentErr)
			}
			loc, readErr := DecodeAppInfoLocalization(data)
			if readErr != nil {
				return ValidateResult{}, localizationSchemaUsageError(d, appInfoDirName, filePath, readErr)
			}
			result.FilesScanned++
			result.Issues = append(result.Issues, metadataIntentValidateIssues(appInfoDirName, filePath, resolvedLocale, "", fieldIntentIssues)...)

			issues := ValidateAppInfoLocalization(loc, ValidationOptions{
				RequireName: resolvedLocale != DefaultLocale && !hasClear,
				AllowEmpty:  clearOnly,
			})
			for _, issue := range issues {
				result.Issues = append(result.Issues, ValidateIssue{
					Scope:    appInfoDirName,
					File:     filePath,
					Locale:   resolvedLocale,
					Field:    issue.Field,
					Severity: issueSeverityError,
					Message:  issue.Message,
				})
			}
			result.Issues = append(result.Issues, appInfoLengthIssues(filePath, resolvedLocale, loc)...)
			result.Issues = append(result.Issues, appInfoURLIssues(filePath, resolvedLocale, loc)...)
			result.Issues = append(result.Issues, appInfoMinimumLengthIssues(filePath, resolvedLocale, loc)...)
			result.Issues = append(result.Issues, contentIssues(appInfoDirName, filePath, "", validation.LocalizationContentChecks(nil, []validation.AppInfoLocalization{{
				Locale:   resolvedLocale,
				Name:     loc.Name,
				Subtitle: loc.Subtitle,
			}}))...)
			if options.checkURLs {
				urlTargets = append(urlTargets, metadataURLTargets(appInfoDirName, filePath, resolvedLocale, "", []metadataURLField{
					{field: "privacyPolicyUrl", label: "privacy policy URL", value: loc.PrivacyPolicyURL},
				})...)
			}
		}
	}

	versionDir := filepath.Join(dir, versionDirName)
	versionEntries, err := ReadMetadataDir(dir, versionDirName)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ValidateResult{}, fmt.Errorf("metadata validate: failed to read %s: %w", versionDir, err)
	}
	if options.version != "" && err == nil {
		if err := requireVersionDir(d, versionDir, options.version, versionEntries, metadataValidateVersionHint); err != nil {
			return ValidateResult{}, err
		}
	}
	if options.version != "" && err != nil {
		if _, err := validatePathSegment("version", options.version); err != nil {
			return ValidateResult{}, d.UsageErr(err)
		}
		// Push accepts a --dir without version/, so validate does too.
		fmt.Fprintf(d.IO.ErrOut, "Note: %s has no %s directory, so no version texts were checked.\n", dir, versionDirName)
	}
	if err == nil {
		for _, versionEntry := range versionEntries {
			if !isVersionDirEntry(versionDir, versionEntry) {
				continue
			}
			version := versionEntry.Name()
			if options.version != "" && version != options.version {
				continue
			}
			result.versions = append(result.versions, version)
			versionPath := filepath.Join(versionDir, version)
			seenVersionLocales := make(map[string]string)

			localeEntries, localeErr := ReadMetadataDir(dir, versionDirName, version)
			if localeErr != nil {
				return ValidateResult{}, fmt.Errorf("metadata validate: failed to read %s: %w", versionPath, localeErr)
			}
			for _, localeEntry := range localeEntries {
				if localeEntry.IsDir() || filepath.Ext(localeEntry.Name()) != ".json" {
					continue
				}

				locale := strings.TrimSuffix(localeEntry.Name(), ".json")
				resolvedLocale, localeErr := validateLocale(locale)
				if localeErr != nil {
					return ValidateResult{}, metadataLocaleFileError(d, "version", localeEntry.Name(), localeErr)
				}
				if err := recordCanonicalLocaleFile(seenVersionLocales, resolvedLocale, localeEntry.Name()); err != nil {
					return ValidateResult{}, d.UsageErr(err)
				}
				filePath := filepath.Join(versionPath, localeEntry.Name())

				data, readErr := readFileNoFollow(filePath)
				if readErr != nil {
					return ValidateResult{}, localizationSchemaUsageError(d, versionDirName, filePath, readErr)
				}
				fieldIntentIssues, _, clearOnly, fieldIntentErr := metadataFieldIntentIssues(data, versionPlanFields, resolvedLocale != DefaultLocale)
				if fieldIntentErr != nil {
					return ValidateResult{}, localizationSchemaUsageError(d, versionDirName, filePath, fieldIntentErr)
				}
				loc, readErr := DecodeVersionLocalization(data)
				if readErr != nil {
					return ValidateResult{}, localizationSchemaUsageError(d, versionDirName, filePath, readErr)
				}
				result.FilesScanned++
				result.Issues = append(result.Issues, metadataIntentValidateIssues(versionDirName, filePath, resolvedLocale, version, fieldIntentIssues)...)

				var issues []ValidationIssue
				if !clearOnly {
					issues = ValidateVersionLocalization(loc)
				}
				for _, issue := range issues {
					result.Issues = append(result.Issues, ValidateIssue{
						Scope:    versionDirName,
						File:     filePath,
						Locale:   resolvedLocale,
						Version:  version,
						Field:    issue.Field,
						Severity: issueSeverityError,
						Message:  issue.Message,
					})
				}
				result.Issues = append(result.Issues, versionLengthIssues(filePath, version, resolvedLocale, loc)...)
				result.Issues = append(result.Issues, versionMarkupIssues(filePath, version, resolvedLocale, loc)...)
				result.Issues = append(result.Issues, versionURLIssues(filePath, version, resolvedLocale, loc)...)
				result.Issues = append(result.Issues, versionMinimumLengthIssues(filePath, version, resolvedLocale, loc)...)
				result.Issues = append(result.Issues, contentIssues(versionDirName, filePath, version, validation.LocalizationContentChecks([]validation.VersionLocalization{{
					Locale:          resolvedLocale,
					Description:     loc.Description,
					Keywords:        loc.Keywords,
					WhatsNew:        loc.WhatsNew,
					PromotionalText: loc.PromotionalText,
				}}, nil))...)
				if options.subscriptionApp {
					result.Issues = append(result.Issues, versionTermsIssues(filePath, version, resolvedLocale, loc)...)
				}
				if options.checkURLs {
					urlTargets = append(urlTargets, metadataURLTargets(versionDirName, filePath, resolvedLocale, version, []metadataURLField{
						{field: "supportUrl", label: "support URL", value: loc.SupportURL},
					})...)
				}
			}
		}
	}

	var uncheckedSettings []string
	for _, scope := range metadataSettingScopes() {
		filePath := filepath.Join(dir, scope.fileName)
		if _, err := os.Lstat(filePath); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if options.version != "" {
			// --version limits the check to the files push reads by default.
			uncheckedSettings = append(uncheckedSettings, scope.fileName)
			continue
		}
		values, err := readMetadataSettingFile(d, dir, scope, "--dir", "--dir requires", metadataSecretsUnread)
		if err != nil {
			return ValidateResult{}, fmt.Errorf("metadata validate: %w", err)
		}
		result.FilesScanned++
		if field, ok := replacedMetadataSetting(scope, values); ok {
			result.Issues = append(result.Issues, ValidateIssue{
				Scope:    scope.name,
				File:     filePath,
				Field:    field.name,
				Severity: issueSeverityWarning,
				Message:  fmt.Sprintf("%s cannot be combined with %s; push refuses to change %s while the file holds both, so keep only %s", field.name, field.replacedBy, field.name, field.replacedBy),
			})
		}
	}

	if len(uncheckedSettings) > 0 {
		fmt.Fprintf(d.IO.ErrOut, "Note: %s not checked; run validate without --version to check it.\n", strings.Join(uncheckedSettings, ", "))
	}

	if options.checkURLs && len(urlTargets) > 0 {
		checker := options.urlChecker
		if checker == nil {
			checker = newMetadataURLChecker(d.HTTPTransport())
		}
		urlIssues, urlErr := metadataURLCheckIssues(ctx, checker, urlTargets)
		if urlErr != nil {
			return ValidateResult{}, urlErr
		}
		result.Issues = append(result.Issues, urlIssues...)
	}

	if result.FilesScanned == 0 {
		result.Issues = append(result.Issues, ValidateIssue{
			Scope:    "metadata",
			File:     dir,
			Field:    "metadata",
			Severity: issueSeverityError,
			Message:  "no metadata .json files found",
		})
	}

	sort.Slice(result.Issues, func(i, j int) bool {
		if result.Issues[i].File == result.Issues[j].File {
			if result.Issues[i].Field == result.Issues[j].Field {
				return result.Issues[i].Message < result.Issues[j].Message
			}
			return result.Issues[i].Field < result.Issues[j].Field
		}
		return result.Issues[i].File < result.Issues[j].File
	})

	for _, issue := range result.Issues {
		if issue.Severity == issueSeverityError {
			result.ErrorCount++
			continue
		}
		result.WarningCount++
	}
	result.Valid = result.ErrorCount == 0

	return result, nil
}

// RequireVersionDir reports a usage error, with recovery guidance naming
// dirFlag, when dir has a version/ directory without a directory for version.
// A dir without version/ passes: push then leaves version metadata unmanaged.
func RequireVersionDir(d *shared.Deps, dir, dirFlag, version string) error {
	versionsRoot := filepath.Join(dir, versionDirName)
	entries, err := ReadMetadataDir(dir, versionDirName)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", versionsRoot, err)
	}
	return requireVersionDir(d, versionsRoot, version, entries, shared.JSONHint(fmt.Sprintf(metadataPushVersionHint, dirFlag)))
}

// requireVersionDir reports a usage error when entries, the listing of
// versionDir, has no directory named version.
func requireVersionDir(d *shared.Deps, versionDir, version string, entries []os.DirEntry, hint shared.JSONHint) error {
	found := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !isVersionDirEntry(versionDir, entry) {
			continue
		}
		if entry.Name() == version {
			return nil
		}
		found = append(found, entry.Name())
	}
	message := fmt.Sprintf("--version %q has no directory %s; version directories present: none", version, filepath.Join(versionDir, version))
	if len(found) > 0 {
		message = fmt.Sprintf("--version %q has no directory %s; version directories present: %s; rename the one that holds %s's files to version/%s, or pass --version with one of these", version, filepath.Join(versionDir, version), strings.Join(found, ", "), version, version)
	}
	return metadataUsageHintError(d, "--version", errors.New(message), hint)
}

// isVersionDirEntry reports whether entry, listed in versionDir, is a
// directory or a symlink to one, as os.ReadDir on its path reads both.
func isVersionDirEntry(versionDir string, entry os.DirEntry) bool {
	if entry.IsDir() {
		return true
	}
	if entry.Type()&fs.ModeSymlink == 0 {
		return false
	}
	info, err := os.Stat(filepath.Join(versionDir, entry.Name()))
	return err == nil && info.IsDir()
}

type metadataFieldIntentIssue struct {
	Field   string
	Message string
}

func metadataFieldIntentIssues(data []byte, allowed []string, allowClear bool) ([]metadataFieldIntentIssue, bool, bool, error) {
	var raw map[string]json.RawMessage
	if err := decodeStrictJSON(data, &raw); err != nil {
		return nil, false, false, err
	}

	hasSetContent := false
	hasClear := false
	hasExplicitIntent := false
	issues := make([]metadataFieldIntentIssue, 0)
	var unknownErrs []string
	for _, key := range sortedKeys(raw) {
		rawValue := raw[key]
		canonicalKey, err := canonicalStringFieldPatchKey(key, allowed)
		if err != nil {
			unknownErrs = append(unknownErrs, err.Error())
			continue
		}
		if len(unknownErrs) > 0 {
			continue
		}
		if isJSONNull(rawValue) {
			hasExplicitIntent = true
			if _, clearable := clearableMetadataFields[canonicalKey]; !clearable {
				issues = append(issues, metadataFieldIntentIssue{
					Field:   canonicalKey,
					Message: fmt.Sprintf("field %q cannot be null; omit the key to leave the remote value unchanged", canonicalKey),
				})
				continue
			}
			if !allowClear {
				issues = append(issues, metadataFieldIntentIssue{
					Field:   canonicalKey,
					Message: fmt.Sprintf("field %q cannot be cleared in default.json; move the null value to an explicit locale file", canonicalKey),
				})
				continue
			}
			hasClear = true
			continue
		}
		var value string
		if err := json.Unmarshal(rawValue, &value); err != nil {
			return nil, false, false, err
		}
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			hasExplicitIntent = true
		}
		if trimmed == "__ASC_DELETE__" {
			issues = append(issues, metadataFieldIntentIssue{
				Field:   canonicalKey,
				Message: fmt.Sprintf("field %q uses unsupported clear token __ASC_DELETE__; omit the key to keep the remote value", canonicalKey),
			})
			continue
		}
		if err := shared.RejectValueReference(canonicalKey, trimmed); err != nil {
			issues = append(issues, metadataFieldIntentIssue{Field: canonicalKey, Message: err.Error()})
		}
		if trimmed == "" {
			issues = append(issues, metadataFieldIntentIssue{
				Field:   canonicalKey,
				Message: fmt.Sprintf("field %q cannot be empty; omit the key to leave the remote value unchanged", canonicalKey),
			})
			continue
		}
		hasSetContent = true
	}
	if len(unknownErrs) > 0 {
		return nil, false, false, errors.New(strings.Join(unknownErrs, "; "))
	}
	if !hasExplicitIntent {
		return nil, false, false, nil
	}
	return issues, hasClear, hasClear && !hasSetContent, nil
}

func metadataIntentValidateIssues(scope, filePath, locale, version string, issues []metadataFieldIntentIssue) []ValidateIssue {
	result := make([]ValidateIssue, 0, len(issues))
	for _, issue := range issues {
		result = append(result, ValidateIssue{
			Scope:    scope,
			File:     filePath,
			Locale:   locale,
			Version:  version,
			Field:    issue.Field,
			Severity: issueSeverityError,
			Message:  issue.Message,
		})
	}
	return result
}

func versionLengthIssues(filePath, version, locale string, loc VersionLocalization) []ValidateIssue {
	issues := make([]ValidateIssue, 0, 6)
	for _, issue := range validation.VersionLocalizationLengthIssues(validation.VersionLocalization{
		Description:     loc.Description,
		Keywords:        loc.Keywords,
		WhatsNew:        loc.WhatsNew,
		PromotionalText: loc.PromotionalText,
		MarketingURL:    loc.MarketingURL,
		SupportURL:      loc.SupportURL,
	}) {
		issues = append(issues, metadataLengthValidateIssue(versionDirName, filePath, locale, version, issue))
	}
	return issues
}

func versionMarkupIssues(filePath, version, locale string, loc VersionLocalization) []ValidateIssue {
	markupIssues := validation.VersionLocalizationMarkupIssues(validation.VersionLocalization{
		Description: loc.Description,
		WhatsNew:    loc.WhatsNew,
	})
	issues := make([]ValidateIssue, 0, len(markupIssues))
	for _, issue := range markupIssues {
		severity := issueSeverityError
		if validation.MetadataMarkupSeverity(issue.Field) == validation.SeverityWarning {
			severity = issueSeverityWarning
		}
		issues = append(issues, ValidateIssue{
			Scope:    versionDirName,
			File:     filePath,
			Locale:   locale,
			Version:  version,
			Field:    issue.Field,
			Severity: severity,
			Message:  issue.Message(),
		})
	}
	return issues
}

// contentIssues reports content findings as warnings, so they never fail the
// command.
func contentIssues(scope, filePath, version string, checks []validation.CheckResult) []ValidateIssue {
	issues := make([]ValidateIssue, 0, len(checks))
	for _, check := range checks {
		issues = append(issues, ValidateIssue{
			Scope:       scope,
			File:        filePath,
			Locale:      check.Locale,
			Version:     version,
			Field:       check.Field,
			Severity:    issueSeverityWarning,
			Message:     check.Message,
			ID:          check.ID,
			Remediation: check.Remediation,
		})
	}
	return issues
}

func appInfoLengthIssues(filePath, locale string, loc AppInfoLocalization) []ValidateIssue {
	issues := make([]ValidateIssue, 0, 4)
	for _, issue := range validation.AppInfoLocalizationLengthIssues(validation.AppInfoLocalization{
		Name:              loc.Name,
		Subtitle:          loc.Subtitle,
		PrivacyPolicyURL:  loc.PrivacyPolicyURL,
		PrivacyChoicesURL: loc.PrivacyChoicesURL,
	}) {
		issues = append(issues, metadataLengthValidateIssue(appInfoDirName, filePath, locale, "", issue))
	}
	return issues
}

// versionMinimumLengthIssues reports version localization values that are too
// short to be real content, such as a placeholder description.
func versionMinimumLengthIssues(filePath, version, locale string, loc VersionLocalization) []ValidateIssue {
	issues := make([]ValidateIssue, 0, 1)
	for _, issue := range validation.VersionLocalizationMinimumLengthIssues(validation.VersionLocalization{
		Description: loc.Description,
	}) {
		issues = append(issues, metadataMinimumLengthValidateIssue(versionDirName, filePath, locale, version, issue))
	}
	return issues
}

// appInfoMinimumLengthIssues reports app-info localization values that are too
// short to be real content, such as a single-character app name.
func appInfoMinimumLengthIssues(filePath, locale string, loc AppInfoLocalization) []ValidateIssue {
	issues := make([]ValidateIssue, 0, 1)
	for _, issue := range validation.AppInfoLocalizationMinimumLengthIssues(validation.AppInfoLocalization{
		Name: loc.Name,
	}) {
		issues = append(issues, metadataMinimumLengthValidateIssue(appInfoDirName, filePath, locale, "", issue))
	}
	return issues
}

func metadataMinimumLengthValidateIssue(scope, filePath, locale, version string, issue validation.MetadataMinimumLengthIssue) ValidateIssue {
	return ValidateIssue{
		Scope:   scope,
		File:    filePath,
		Locale:  locale,
		Version: version,
		Field:   issue.Field,
		// Apple publishes no exact minimum, so short values are advisory.
		Severity: issueSeverityWarning,
		Message: fmt.Sprintf(
			"%s is shorter than %d characters",
			validation.MetadataFieldLabel(issue.Field),
			issue.Minimum,
		),
		Length: issue.Length,
	}
}

func metadataLengthValidateIssue(scope, filePath, locale, version string, issue validation.MetadataLengthIssue) ValidateIssue {
	labeled := issue
	labeled.Field = validation.MetadataFieldLabel(issue.Field)
	severity := issueSeverityError
	if validation.MetadataLengthSeverity(issue.Field) == validation.SeverityWarning {
		severity = issueSeverityWarning
	}

	return ValidateIssue{
		Scope:    scope,
		File:     filePath,
		Locale:   locale,
		Version:  version,
		Field:    issue.Field,
		Severity: severity,
		Message:  labeled.Message(),
		Length:   issue.Length,
		Limit:    issue.Limit,
	}
}

type metadataURLField struct {
	field string
	label string
	value string
}

// versionURLIssues reports version localization URL fields App Store Connect
// rejects at push time because they are not absolute HTTP/HTTPS URLs.
func versionURLIssues(filePath, version, locale string, loc VersionLocalization) []ValidateIssue {
	return metadataURLIssues(versionDirName, filePath, locale, version, []metadataURLField{
		{field: "marketingUrl", label: "marketing URL", value: loc.MarketingURL},
		{field: "supportUrl", label: "support URL", value: loc.SupportURL},
	})
}

// appInfoURLIssues reports app-info localization URL fields App Store Connect
// rejects at push time because they are not absolute HTTP/HTTPS URLs.
func appInfoURLIssues(filePath, locale string, loc AppInfoLocalization) []ValidateIssue {
	return metadataURLIssues(appInfoDirName, filePath, locale, "", []metadataURLField{
		{field: "privacyChoicesUrl", label: "privacy choices URL", value: loc.PrivacyChoicesURL},
		{field: "privacyPolicyUrl", label: "privacy policy URL", value: loc.PrivacyPolicyURL},
	})
}

func metadataURLIssues(scope, filePath, locale, version string, fields []metadataURLField) []ValidateIssue {
	issues := make([]ValidateIssue, 0, len(fields))
	for _, field := range fields {
		value := strings.TrimSpace(field.value)
		if value == "" {
			continue
		}
		message := field.label + " is not a valid HTTP/HTTPS URL"
		if validation.IsValidMetadataURL(field.field, value) {
			err := shared.ValidateLocalizationURI(field.field, value)
			if err == nil {
				continue
			}
			message = err.Error()
		}
		issues = append(issues, ValidateIssue{
			Scope:    scope,
			File:     filePath,
			Locale:   locale,
			Version:  version,
			Field:    field.field,
			Severity: issueSeverityWarning,
			Message:  message,
		})
	}
	return issues
}

func versionTermsIssues(filePath, version, locale string, loc VersionLocalization) []ValidateIssue {
	description := strings.TrimSpace(loc.Description)
	if description == "" || validation.HasTermsOfUseLink(description) {
		return nil
	}

	return []ValidateIssue{{
		Scope:    versionDirName,
		File:     filePath,
		Locale:   locale,
		Version:  version,
		Field:    "description",
		Severity: issueSeverityWarning,
		Message:  "description is missing a Terms of Use / EULA link for subscription apps",
	}}
}

func printValidateResultTable(d *shared.Deps, result ValidateResult) error {
	fmt.Fprintf(d.IO.Out, "Dir: %s\n", result.Dir)
	fmt.Fprintf(d.IO.Out, "Files Scanned: %d\n", result.FilesScanned)
	fmt.Fprintf(d.IO.Out, "Errors: %d  Warnings: %d\n\n", result.ErrorCount, result.WarningCount)

	rows := make([][]string, 0, len(result.Issues))
	for _, issue := range result.Issues {
		length := "-"
		limit := "-"
		if issue.Length > 0 {
			length = fmt.Sprintf("%d", issue.Length)
		}
		if issue.Limit > 0 {
			limit = fmt.Sprintf("%d", issue.Limit)
		}
		rows = append(rows, []string{
			issue.Scope,
			issue.File,
			issue.Locale,
			issue.Version,
			issue.Field,
			issue.Severity,
			issue.Message,
			length,
			limit,
		})
	}
	if len(rows) == 0 {
		rows = append(rows, []string{"metadata", result.Dir, "", "", "", "info", "no issues", "-", "-"})
	}
	asc.RenderTableTo(
		d.IO.Out,
		[]string{"scope", "file", "locale", "version", "field", "severity", "message", "length", "limit"},
		rows,
	)
	return nil
}

func printValidateResultMarkdown(d *shared.Deps, result ValidateResult) error {
	fmt.Fprintf(d.IO.Out, "**Dir:** %s\n\n", result.Dir)
	fmt.Fprintf(d.IO.Out, "**Files Scanned:** %d\n\n", result.FilesScanned)
	fmt.Fprintf(d.IO.Out, "**Errors:** %d\n\n", result.ErrorCount)
	fmt.Fprintf(d.IO.Out, "**Warnings:** %d\n\n", result.WarningCount)

	rows := make([][]string, 0, len(result.Issues))
	for _, issue := range result.Issues {
		length := "-"
		limit := "-"
		if issue.Length > 0 {
			length = fmt.Sprintf("%d", issue.Length)
		}
		if issue.Limit > 0 {
			limit = fmt.Sprintf("%d", issue.Limit)
		}
		rows = append(rows, []string{
			issue.Scope,
			issue.File,
			issue.Locale,
			issue.Version,
			issue.Field,
			issue.Severity,
			issue.Message,
			length,
			limit,
		})
	}
	if len(rows) == 0 {
		rows = append(rows, []string{"metadata", result.Dir, "", "", "", "info", "no issues", "-", "-"})
	}
	asc.RenderMarkdownTo(
		d.IO.Out,
		[]string{"scope", "file", "locale", "version", "field", "severity", "message", "length", "limit"},
		rows,
	)
	return nil
}
