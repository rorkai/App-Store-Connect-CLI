package metadata

import (
	"errors"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type settingsSchemaError struct {
	error
	filename  string
	scope     string
	parameter string
}

func (e settingsSchemaError) Unwrap() error { return e.error }

const reviewDetailsFileSchemaHint = `Use a flat JSON object in --file (example: {"contactFirstName":"Dev","contactPhone":"+1 408 555 0100","demoAccountRequired":false,"notes":"Use the guest flow."}). Run asc review details plan --help for supported fields and @env:NAME / @file:PATH password references.`

func (e settingsSchemaError) hint() string {
	if e.parameter == "--file" {
		return reviewDetailsFileSchemaHint
	}
	switch e.scope {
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
		return failure.hint()
	}
	return ""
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
