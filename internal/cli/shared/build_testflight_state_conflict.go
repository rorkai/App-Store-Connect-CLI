package shared

import (
	"context"
	"errors"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const buildTestFlightStateConflictHint JSONHint = "Build BUILD_ID has internalBuildState STATE, so App Store Connect does not accept testers for it yet. Retrying fails the same way until it reaches READY_FOR_BETA_TESTING or IN_BETA_TESTING; check it with asc builds build-beta-detail view --build-id BUILD_ID."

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
		return WithDiagnostic(WithRecoveryTemplate(err, buildTestFlightStateConflictHint, "BUILD_ID", buildID, "STATE", SanitizeTerminal(state)), DiagnosticStateNotReady, parameter)
	}
	return err
}
