package shared

import (
	"errors"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const missingBetaAppDescriptionJSONHint = "External testing needs a beta app description. List the app's TestFlight localizations with asc testflight app-localizations list --app APP_ID, then set it with asc testflight app-localizations update --id LOCALIZATION_ID --description DESCRIPTION, or create one with asc testflight app-localizations create --app APP_ID --locale en-US --description DESCRIPTION. Then retry."

// IsMissingBetaAppDescription reports whether App Store Connect refused a
// beta-group assignment because the app has no beta app description, which
// external testing requires.
func IsMissingBetaAppDescription(err error) bool {
	var partialErr *asc.BuildBetaGroupsPartialError
	if errors.As(err, &partialErr) {
		return false
	}
	var apiErr *asc.APIError
	if !errors.As(err, &apiErr) || apiErr == nil {
		return false
	}
	for _, code := range append([]string{apiErr.Code}, apiErr.AllCodes...) {
		if strings.HasSuffix(strings.ToUpper(strings.TrimSpace(code)), ".MISSING_BETA_APP_DESCRIPTION") {
			return true
		}
	}
	return false
}

// DiagnoseMissingBetaAppDescription names the commands that add a beta app
// description when err is that refusal, and returns err unchanged otherwise.
func DiagnoseMissingBetaAppDescription(err error, appID string) error {
	if !IsMissingBetaAppDescription(err) {
		return err
	}
	hint := fmt.Sprintf(
		"External testing needs a beta app description. List the app's TestFlight localizations: asc testflight app-localizations list --app %q\n"+
			"Set the description on one: asc testflight app-localizations update --id \"LOCALIZATION_ID\" --description \"DESCRIPTION\"\n"+
			"Or create one: asc testflight app-localizations create --app %q --locale \"en-US\" --description \"DESCRIPTION\"",
		appID, appID,
	)
	return WithJSONRecoveryHint(WithDiagnostic(&HintedError{Err: err, Hint: hint}, DiagnosticStateNotReady, ""), missingBetaAppDescriptionJSONHint)
}
