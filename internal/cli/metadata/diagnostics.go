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

// SettingsSchemaHint returns recovery guidance for a metadata or review settings file.
func SettingsSchemaHint(err error) string {
	if failure, ok := errors.AsType[settingsSchemaError](err); ok {
		if failure.parameter == "--file" {
			return "Use a flat JSON object in --file. Run asc review details plan --help for supported fields, an example, and @env:/@file: password references."
		}
		return fmt.Sprintf("Fix %s under --dir for --include %s. Run asc metadata --help for the supported fields.", failure.filename, failure.scope)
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
