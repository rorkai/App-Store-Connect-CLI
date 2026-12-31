package shared

import (
	"errors"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// DeliveryFailure reports a file that App Store Connect accepted but marked
// FAILED in its answer. It returns nil for any other state. The hint and its
// replacements work as in WithRecoveryTemplate.
func DeliveryFailure(kind, id string, delivery *asc.AppMediaAssetState, hint JSONHint, replacements ...string) error {
	if delivery == nil || delivery.State == nil || !strings.EqualFold(strings.TrimSpace(*delivery.State), "FAILED") {
		return nil
	}
	message := fmt.Sprintf("App Store Connect marked %s %s as FAILED", kind, id)
	if details := asc.FormatStateDetails(delivery.Errors); details != "" {
		message += ": " + details
	}
	err := WithDiagnostic(NewValidationError(errors.New(asc.SanitizeTerminalText(message))), DiagnosticFileInvalidFormat, "--file")
	return WithRecoveryTemplate(err, hint, replacements...)
}
