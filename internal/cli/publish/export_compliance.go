package publish

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const publishEncryptionFlag = "uses-non-exempt-encryption"

func bindPublishEncryptionFlag(fs *flag.FlagSet) *string {
	return fs.String(publishEncryptionFlag, "", "Answer export compliance for a build that has no answer yet: true or false (waits for processing)")
}

// publishEncryptionAnswer returns the value of --uses-non-exempt-encryption,
// or nil when the flag was not passed.
func publishEncryptionAnswer(d *shared.Deps, fs *flag.FlagSet, value string) (*bool, error) {
	if !collectSetFlags(fs)[publishEncryptionFlag] {
		return nil, nil
	}
	answer := false
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true":
		answer = true
	case "false":
	default:
		return nil, d.InvalidUsageError("--uses-non-exempt-encryption must be 'true' or 'false'")
	}
	return &answer, nil
}

// oppositeComplianceAnswerError is a build that already has the other export
// compliance answer; running the same command again fails the same way.
type oppositeComplianceAnswerError struct{ error }

func (e *oppositeComplianceAnswerError) Unwrap() error { return e.error }

// answerPublishExportCompliance saves answer on a processed build that has no
// export compliance answer. It reports whether it changed the build, and
// refuses a build that carries the opposite answer or belongs to another app.
func answerPublishExportCompliance(ctx context.Context, d *shared.Deps, client *asc.Client, appID string, build *asc.BuildResponse, answer bool, pollInterval time.Duration) (bool, error) {
	buildID := build.Data.ID
	if build.Data.Attributes.UsesNonExemptEncryption == nil {
		// The answer from the build's Info.plist can follow a moment after VALID.
		if _, err := shared.WaitForSettledExternalBuildState(ctx, d.IO.ErrOut, client, buildID, nil, pollInterval); err != nil {
			return false, fmt.Errorf("read the TestFlight state of build %q: %w", buildID, err)
		}
		readCtx, cancel := d.Timeout(ctx)
		defer cancel()
		current, err := client.GetBuild(readCtx, buildID)
		if err != nil {
			return false, fmt.Errorf("read the export compliance answer of build %q: %w", buildID, err)
		}
		build.Data.Attributes.UsesNonExemptEncryption = current.Data.Attributes.UsesNonExemptEncryption
	}
	if current := build.Data.Attributes.UsesNonExemptEncryption; current != nil {
		if *current == answer {
			return false, nil
		}
		err := fmt.Errorf("build %q already has usesNonExemptEncryption=%t, not the requested %t; nothing was changed", buildID, *current, answer)
		const hint = "Upload a build whose Info.plist sets ITSAppUsesNonExemptEncryption to the right value, or leave out --uses-non-exempt-encryption to continue with the answer the build has."
		return false, &oppositeComplianceAnswerError{shared.WithDiagnostic(shared.WithRecoveryHints(shared.NewValidationError(err), hint, hint), shared.DiagnosticConflictingInput, "--"+publishEncryptionFlag)}
	}
	updateCtx, cancel := d.Timeout(ctx)
	defer cancel()
	if err := shared.CheckBuildAppOwnership(updateCtx, client, appID, buildID); err != nil {
		return false, err
	}
	if _, err := client.UpdateBuild(updateCtx, buildID, asc.BuildUpdateAttributes{UsesNonExemptEncryption: &answer}); err != nil {
		return false, fmt.Errorf("answer export compliance for build %q: %w", buildID, err)
	}
	build.Data.Attributes.UsesNonExemptEncryption = &answer
	fmt.Fprintf(d.IO.ErrOut, "Answered export compliance for build %s: usesNonExemptEncryption=%t.\n", shared.SanitizeTerminal(buildID), answer)
	return true, nil
}
