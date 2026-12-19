package shared

import (
	"context"
	"errors"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const (
	buildTestFlightStateConflictHint JSONHint = "Build BUILD_ID has internalBuildState STATE, so App Store Connect does not accept testers for it yet. Retrying fails the same way until it reaches READY_FOR_BETA_TESTING or IN_BETA_TESTING; check it with asc builds build-beta-detail view --build-id BUILD_ID."
	buildMissingExportComplianceHint JSONHint = "Build BUILD_ID has internalBuildState MISSING_EXPORT_COMPLIANCE, so App Store Connect does not accept testers until its export compliance is answered. Answer it with asc builds update --build-id BUILD_ID --uses-non-exempt-encryption=false (or =true with an encryption declaration), then retry."
	buildExpiredHint                 JSONHint = "Build BUILD_ID has internalBuildState EXPIRED and will not accept testers again. Pick a current build with asc builds list --app APP_ID, or upload a new one."
	buildProcessingExceptionHint     JSONHint = "Build BUILD_ID has internalBuildState PROCESSING_EXCEPTION: App Store Connect failed to process it, so it will never accept testers and retrying cannot succeed. Pick another build with asc builds list --app APP_ID, or upload a new one with asc builds upload."
)

// WithBuildTestFlightStateConflict explains an App Store Connect 409 from
// assigning testers to builds by reading each build's TestFlight state. It
// names the first build whose internalBuildState does not accept testers and
// returns err unchanged for any other error, state, or failed read.
func WithBuildTestFlightStateConflict(ctx context.Context, client *asc.Client, err error, parameter string, buildIDs []string) error {
	if !errors.Is(err, asc.ErrConflict) {
		return err
	}
	for _, buildID := range buildIDs {
		detail, getErr := client.GetBuildBuildBetaDetail(ctx, buildID)
		if getErr != nil || detail == nil {
			return err
		}
		state := strings.ToUpper(strings.TrimSpace(detail.Data.Attributes.InternalBuildState))
		switch state {
		case "", "READY_FOR_BETA_TESTING", "IN_BETA_TESTING":
			continue
		}
		hint := buildTestFlightStateConflictHint
		switch state {
		case "MISSING_EXPORT_COMPLIANCE":
			hint = buildMissingExportComplianceHint
		case "EXPIRED":
			hint = buildExpiredHint
		case "PROCESSING_EXCEPTION":
			hint = buildProcessingExceptionHint
		}
		return WithDiagnostic(WithRecoveryTemplate(err, hint, "BUILD_ID", buildID, "STATE", SanitizeTerminal(state)), DiagnosticStateNotReady, parameter)
	}
	return err
}
