package metadata

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type settingsSchemaError struct {
	error
	filename     string
	scope        string
	parameter    string
	hintOverride string
	// detail names what to fix without echoing file contents, for the JSON
	// error envelope, which omits the error message.
	detail string
}

func (e settingsSchemaError) Unwrap() error { return e.error }

const reviewDetailsFileSchemaHint = `Use a flat JSON object in --file (example: {"contactFirstName":"Dev","contactPhone":"+1 408 555 0100","demoAccountRequired":false,"notes":"Use the guest flow."}). Run asc review details plan --help for supported fields and @env:NAME / @file:PATH password references.`

type localizationAttributeError struct {
	error
}

func (e localizationAttributeError) Unwrap() error { return e.error }

const (
	metadataValidateVersionHint    = "Pass a version matching a directory under version/ in --dir, or omit --version to validate all metadata under --dir."
	metadataLocaleFilenameHint     = "Name localization files using valid BCP-47 locale codes (for example en-US.json or default.json)."
	metadataRootDirHint            = "Store localization JSON files under app-info/<locale>.json and version/<version>/<locale>.json under %[1]s (for example %[1]s ./metadata), or pull existing files with asc metadata pull --app APP_ID --version VERSION --dir ./metadata."
	metadataDefaultClearHint       = "Null values cannot be used in default.json. Move explicit null clears to a locale file such as app-info/en-US.json or version/<version>/en-US.json."
	metadataVersionClearOnlyHint   = "A localization file that only clears fields requires an existing localization for that locale on App Store Connect. Remove the clear-only file or add fields to set."
	metadataCreateNameHint         = `Add a non-empty "name" field to each new app-info/<locale>.json file before pushing a new localization.`
	metadataLocalizationAttrHint   = "Shorten over-limit fields or fix invalid URIs, then run asc metadata validate --dir DIR to verify before pushing."
	metadataUnreadableFileHint     = "Make each localization file under --dir a readable regular file; metadata files are read without following symlinks."
	metadataValidateReportJSONHint = "Fix the validation errors reported on stdout, then rerun asc metadata validate --dir DIR."
)

func (e settingsSchemaError) hint() string {
	if e.parameter == "--file" {
		return reviewDetailsFileSchemaHint
	}
	if e.hintOverride != "" {
		return e.hintOverride
	}
	switch e.scope {
	case appInfoDirName:
		return `Use a flat JSON object of strings in app-info/<locale>.json (fields: name, subtitle, privacyPolicyUrl, privacyChoicesUrl, privacyPolicyText; example: {"name":"My App","subtitle":"Short tagline"}), or pull existing files into a new directory with asc metadata pull --app APP_ID --version VERSION --dir ./metadata-current.`
	case versionDirName:
		return `Use a flat JSON object of strings in version/<version>/<locale>.json (fields: description, keywords, marketingUrl, promotionalText, supportUrl, whatsNew; comma-separated keywords string, not a JSON array), or pull existing files into a new directory with asc metadata pull --app APP_ID --version VERSION --dir ./metadata-current.`
	case "categories":
		return `Use a flat JSON object in categories.json under --dir for --include categories (example: {"primaryCategory":"UTILITIES"}), or pull current values into a new directory with asc metadata pull --app APP_ID --version VERSION --dir ./metadata-current --include categories. Run asc metadata --help for the supported fields.`
	case "age-rating":
		return `Use a flat JSON object with camelCase booleans and enums in age-rating.json under --dir for --include age-rating (example: {"gambling":false,"contests":"NONE"}), or pull current values into a new directory with asc metadata pull --app APP_ID --version VERSION --dir ./metadata-current --include age-rating. Run asc metadata --help for the supported fields.`
	case "review-information":
		return `Use a flat JSON object in review-information.json under --dir for --include review-information with @env:NAME or @file:PATH for demoAccountPassword (example: {"contactFirstName":"Dev","contactPhone":"+1 408 555 0100","demoAccountRequired":false,"notes":"Use the guest flow."}), or pull current values into a new directory with asc metadata pull --app APP_ID --version VERSION --dir ./metadata-current --include review-information. Run asc metadata --help for the supported fields.`
	default:
		return fmt.Sprintf("Fix %s under --dir for --include %s. Run asc metadata --help for the supported fields.", e.filename, e.scope)
	}
}

// SettingsSchemaHint returns recovery guidance for a metadata or review settings file.
func SettingsSchemaHint(err error) string {
	if failure, ok := errors.AsType[settingsSchemaError](err); ok {
		if failure.parameter == "--file" && failure.detail != "" {
			return failure.detail + " " + failure.hint()
		}
		return failure.hint()
	}
	return ""
}

func localizationSchemaUsageError(d *shared.Deps, scope, filePath string, cause error) error {
	if _, unreadable := errors.AsType[*fs.PathError](cause); unreadable {
		code := shared.DiagnosticInvalidInput
		if fileCode, ok := shared.LocalFileDiagnostic(cause, ""); ok {
			code = fileCode
		}
		err := d.UsageErrorf("cannot read metadata file %s: %v", filePath, cause)
		writeMetadataHint(d, metadataUnreadableFileHint)
		return shared.WithDiagnostic(shared.WithJSONRecoveryHint(err, metadataUnreadableFileHint), code, "--dir")
	}
	usageErr := d.UsageErrorf("invalid metadata schema in %s: %v", filePath, cause)
	schemaErr := settingsSchemaError{error: usageErr, scope: scope}
	writeMetadataHint(d, schemaErr.hint())
	return shared.WithDiagnostic(schemaErr, shared.DiagnosticFileInvalidFormat, "")
}

func metadataUsageHintError(d *shared.Deps, parameter, message, hint string) error {
	err := d.UsageError(message)
	writeMetadataHint(d, hint)
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(err, hint),
		shared.DiagnosticInvalidInput,
		parameter,
	)
}

// metadataLocaleFileError reports a localization file under --dir whose name
// is not a supported locale.
func metadataLocaleFileError(d *shared.Deps, scope, fileName string, cause error) error {
	message := fmt.Sprintf("invalid %s localization file %q: %v", scope, fileName, cause)
	err := d.UsageError(message)
	writeMetadataHint(d, metadataLocaleFilenameHint)
	jsonHint := metadataLocaleFilenameHint
	var localeErr *metadataLocaleError
	if errors.As(cause, &localeErr) && len(localeErr.candidates) > 0 {
		jsonHint = "Rename the file to one of these locales: " + strings.Join(localeErr.candidates, ", ") + ". " + jsonHint
	}
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(err, jsonHint),
		shared.DiagnosticInvalidInput,
		"--dir",
	)
}

// metadataInvalidFlagValueError reports an unsupported value for parameter as
// invalid input on that flag. The JSON hint is built from allowed, never from
// the error text, so it cannot echo the rejected value.
func metadataInvalidFlagValueError(d *shared.Deps, parameter string, err error, allowed []string) error {
	hint := fmt.Sprintf("Pass %s with values from: %s.", parameter, strings.Join(allowed, ", "))
	if parameter == "--include" {
		hint += " Transfer screenshots with asc screenshots upload or asc screenshots download."
	}
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(d.UsageError(err.Error()), hint),
		shared.DiagnosticInvalidInput,
		parameter,
	)
}

func metadataRequiredInputError(d *shared.Deps, parameter, message string) error {
	trimmed := strings.TrimSpace(message)
	fmt.Fprintf(d.IO.ErrOut, "Error: %s\n", trimmed)
	return shared.WithDiagnostic(
		shared.NewReportedUsageError(shared.UsageErrorMissingRequired, trimmed),
		shared.DiagnosticRequiredInputMissing,
		parameter,
	)
}
