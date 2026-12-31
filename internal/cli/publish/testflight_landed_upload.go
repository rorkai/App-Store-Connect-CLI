package publish

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// landedUploadError is App Store Connect refusing an upload because it already
// has one with the same version, build number and platform. That upload may
// come from a different file.
type landedUploadError struct {
	landed      *shared.LandedBuildUpload
	version     string
	buildNumber string
	platform    asc.Platform
	err         error
}

func (e *landedUploadError) Error() string {
	build := ""
	if e.landed.BuildID != "" {
		build = fmt.Sprintf(", build %q", e.landed.BuildID)
	}
	return fmt.Sprintf("version %s build %s for %s is already uploaded as build upload %q (state %s%s): %v", e.version, e.buildNumber, e.platform, e.landed.UploadID, e.landed.State, build, e.err)
}

func (e *landedUploadError) Unwrap() error { return e.err }

const (
	testFlightWaitTemplate       = "asc builds wait --app APP_ID --build-number BUILD_NUMBER --version VERSION --platform PLATFORM"
	testFlightInfoTemplate       = "asc builds info --app APP_ID --build-number BUILD_NUMBER --version VERSION --platform PLATFORM --include buildBetaDetail --output json"
	testFlightComplianceTemplate = "asc builds update --app APP_ID --build-number BUILD_NUMBER --version VERSION --platform PLATFORM --uses-non-exempt-encryption ANSWER"
	testFlightContinueTemplate   = "asc publish testflight --app APP_ID --build-number BUILD_NUMBER --version VERSION --platform PLATFORM --group GROUP_ID --wait"

	testNotesDirRetryHint                 = "This run added the build to no beta group. Fix the cause, then run the same command again; languages that are already saved are not written again."
	testNotesDirJSONHint  shared.JSONHint = "Not every language's What to Test notes are known to be saved, so this run added the build to no beta group. Fix the cause, then continue without uploading again: " + testFlightContinueTemplate + " --from-dir NOTES_DIR."

	committedUploadLead     = "The build is already uploaded, so do not run this command again. "
	uploadedBuildLead       = "The build is already uploaded, and running this command again uploads a second one. Only where this says to run the command again or retry, do this instead. "
	landedUploadLead        = "If that upload is a different build, upload this one with a higher build number. If it is this build, do not upload it again. "
	testFlightStepsJSONLead = "Wait for it with " + testFlightWaitTemplate + ". To add it to beta groups, run " + testFlightContinueTemplate
	testFlightStepsJSONTail = ". To answer export compliance, read the answer with " + testFlightInfoTemplate + ". Only if usesNonExemptEncryption has no value and externalBuildState is no longer PROCESSING, run " + testFlightComplianceTemplate + "."
)

// explainTestFlightUpload adds the commands that continue with a build App
// Store Connect already has to an upload failure, because running the same
// command again is refused or uploads a second build.
func explainTestFlightUpload(d *shared.Deps, err error, fs *flag.FlagSet, appID, platform string, uploadOnly bool) error {
	if committed, ok := errors.AsType[*committedUploadError](err); ok {
		if buildUploadRejected(err) {
			return err
		}
		err = fmt.Errorf("build upload %q for version %s build %s is committed, but its build was not found yet: %w", committed.uploadID, committed.version, committed.buildNumber, err)
		steps := testFlightNextSteps(d, fs, appID, committed.version, committed.buildNumber, platform, uploadOnly, false)
		return shared.WithRecoveryHints(err, committedUploadLead+steps, committedUploadLead+testFlightStepsHint(fs))
	}
	if refused, ok := errors.AsType[*landedUploadError](err); ok {
		steps := testFlightNextSteps(d, fs, appID, refused.version, refused.buildNumber, platform, uploadOnly, refused.landed.BuildID != "")
		return shared.WithRecoveryHints(err, landedUploadLead+steps, landedUploadLead+testFlightStepsHint(fs))
	}
	return err
}

// testNotesDirFlag follows testFlightContinueTemplate when the caller gave
// --from-dir: without it the build goes out without its notes.
const testNotesDirFlag = " --from-dir NOTES_DIR"

func testFlightContinueCommand(fs *flag.FlagSet) string {
	if shared.FlagProvided(fs, "from-dir") {
		return testFlightContinueTemplate + testNotesDirFlag
	}
	return testFlightContinueTemplate
}

func testFlightStepsHint(fs *flag.FlagSet) shared.JSONHint {
	if shared.FlagProvided(fs, "from-dir") {
		return testFlightStepsJSONLead + testNotesDirFlag + testFlightStepsJSONTail
	}
	return testFlightStepsJSONLead + testFlightStepsJSONTail
}

// buildUploadRejected reports whether App Store Connect rejected a committed
// upload, so that no build will appear.
func buildUploadRejected(err error) bool {
	diagnostic, ok := shared.DiagnosticFromError(err)
	return ok && diagnostic.Code == shared.DiagnosticStateNotReady
}

// testFlightNextSteps names the command that waits for an uploaded build,
// unless the build exists, and the publish command that distributes it with
// the caller's flags.
func testFlightNextSteps(d *shared.Deps, fs *flag.FlagSet, appID, version, buildNumber, platform string, uploadOnly, buildExists bool) string {
	selector := []string{"--app", appID, "--build-number", buildNumber, "--version", version, "--platform", platform}
	wait := renderPublishCommand(testFlightWaitTemplate, append([]string{"builds", "wait"}, selector...))
	set := collectSetFlags(fs)
	if uploadOnly {
		if set[publishEncryptionFlag] {
			info := renderPublishCommand(testFlightInfoTemplate, append(append([]string{"builds", "info"}, selector...), "--include", "buildBetaDetail", "--output", "json"))
			answer := renderPublishCommand(testFlightComplianceTemplate, append(append([]string{"builds", "update"}, selector...), "--"+publishEncryptionFlag, d.TypedFlagValue(fs.Lookup(publishEncryptionFlag))))
			return fmt.Sprintf("Wait for it with `%s`, then read its export compliance answer with `%s`. Only if usesNonExemptEncryption has no value and externalBuildState is no longer PROCESSING, answer with `%s`.", wait, info, answer)
		}
		return fmt.Sprintf("Wait for it with `%s`.", wait)
	}

	args := append([]string{"publish", "testflight"}, selector...)
	for _, name := range []string{"group", "test-notes", "locale", "from-dir", publishEncryptionFlag, "poll-interval", "timeout", "output"} {
		if set[name] {
			args = append(args, "--"+name, d.TypedFlagValue(fs.Lookup(name)))
		}
	}
	for _, name := range []string{"notify", "submit", "confirm", "pretty"} {
		if set[name] && fs.Lookup(name).Value.String() == "true" {
			args = append(args, "--"+name)
		}
	}
	next := renderPublishCommand(testFlightContinueCommand(fs), append(args, "--wait"))
	if buildExists {
		return fmt.Sprintf("Continue with `%s`.", next)
	}
	return fmt.Sprintf("Wait for it with `%s`, then continue with `%s`.", wait, next)
}

// renderPublishCommand renders args as a copyable command, or returns template
// when a value cannot be quoted.
func renderPublishCommand(template string, args []string) string {
	flags, ok := shared.RootFlagsForNextCommand()
	if !ok {
		return template
	}
	parts := append([]string{"asc"}, flags...)
	for _, arg := range args {
		quoted, ok := shared.ShellQuote(arg)
		if !ok {
			return template
		}
		parts = append(parts, quoted)
	}
	return strings.Join(parts, " ")
}
