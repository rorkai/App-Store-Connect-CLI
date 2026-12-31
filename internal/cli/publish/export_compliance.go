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

const (
	publishEncryptionFlag = "uses-non-exempt-encryption"

	// How each command goes on with a build that is already uploaded.
	testFlightContinueHint shared.JSONHint = "run asc publish testflight again with --build-id BUILD_ID instead of uploading it again."
	appStoreContinueHint   shared.JSONHint = "run the same command again. After a local build, use asc versions attach-build or asc review submit with --build-id BUILD_ID instead."
)

// appStoreContinueHintFor adds the release settings that attach-build and
// review submit do not set.
func appStoreContinueHintFor(release shared.VersionReleaseSettings) shared.JSONHint {
	hint := appStoreContinueHint
	if release.ReleaseType != "" {
		hint += " Before you submit that way, set the release type with asc versions update --version-id VERSION_ID --release-type RELEASE_TYPE; SCHEDULED also needs --earliest-release-date DATE."
	}
	if release.PhasedRelease {
		hint += " Before you submit that way, create the phased release with asc versions phased-release create --version-id VERSION_ID, unless asc versions phased-release view --version-id VERSION_ID shows one."
	}
	return hint
}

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
func answerPublishExportCompliance(ctx context.Context, d *shared.Deps, client *asc.Client, appID string, build *asc.BuildResponse, answer bool, pollInterval time.Duration, continueHint shared.JSONHint) (bool, error) {
	buildID := build.Data.ID
	if build.Data.Attributes.UsesNonExemptEncryption == nil {
		// The answer from the build's Info.plist can follow a moment after VALID.
		// A build without a TestFlight record has no such state to wait for.
		detail, err := shared.WaitForSettledExternalBuildState(ctx, d.IO.ErrOut, client, buildID, nil, pollInterval)
		if err != nil && !asc.IsNotFound(err) {
			return false, fmt.Errorf("read the TestFlight state of build %q: %w", buildID, err)
		}
		if detail != nil && strings.EqualFold(strings.TrimSpace(detail.Data.Attributes.ExternalBuildState), asc.BuildProcessingStateProcessing) {
			err := shared.NewValidationError(fmt.Errorf("TestFlight is still preparing build %q, so its export compliance answer is not known yet; nothing was changed", buildID))
			return false, shared.WithDiagnostic(shared.WithRecoveryTemplate(err, "Wait until asc builds build-beta-detail view --build-id BUILD_ID no longer shows externalBuildState PROCESSING, then "+continueHint, "BUILD_ID", buildID, "asc ", shared.NextCommandPrefix()+" "), shared.DiagnosticStateNotReady, "")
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
		hint := "Upload a build whose Info.plist sets ITSAppUsesNonExemptEncryption to the right value. To continue with the answer the build has, leave out --uses-non-exempt-encryption and " + continueHint
		return false, &oppositeComplianceAnswerError{shared.WithDiagnostic(shared.WithRecoveryTemplate(shared.NewValidationError(err), hint, "BUILD_ID", buildID, "asc ", shared.NextCommandPrefix()+" "), shared.DiagnosticConflictingInput, "--"+publishEncryptionFlag)}
	}
	updateCtx, cancel := d.Timeout(ctx)
	defer cancel()
	if _, err := shared.CheckBuildAppOwnership(updateCtx, client, appID, buildID); err != nil {
		return false, err
	}
	if _, err := client.UpdateBuild(updateCtx, buildID, asc.BuildUpdateAttributes{UsesNonExemptEncryption: &answer}); err != nil {
		return false, fmt.Errorf("answer export compliance for build %q: %w", buildID, err)
	}
	build.Data.Attributes.UsesNonExemptEncryption = &answer
	fmt.Fprintf(d.IO.ErrOut, "Answered export compliance for build %s: usesNonExemptEncryption=%t.\n", shared.SanitizeTerminal(buildID), answer)
	return true, nil
}
