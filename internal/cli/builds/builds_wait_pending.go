package builds

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const (
	buildWaitPendingStatus     = "pending"
	buildWaitPhaseDiscovery    = "discovery"
	buildWaitPhaseProcessing   = "processing"
	buildWaitReportPendingHint = "add --report-pending to print this state on stdout and exit 7"
)

const buildWaitTimeoutJSONHint = "The build was not ready when --timeout expired. Rerun the same asc builds wait command to keep waiting, selecting a build that was already found with --build-id BUILD_ID, or add --report-pending to print the pending state and its resumeCommand on stdout with exit code 7. If no build was found, it may still be uploading or processing, or be ruled out by --platform, --version or --since if you passed one: check asc builds uploads list --app APP_ID, and asc builds list --app APP_ID --build-number BUILD_NUMBER --include preReleaseVersion --output json."

const buildWaitTokenEndJSONHint = "The build was not ready when the token in ASC_BEARER_TOKEN ended. Set ASC_BEARER_TOKEN_COMMAND to a command that prints a new token, or set a new ASC_BEARER_TOKEN, and rerun the same asc builds wait command to keep waiting. Add --report-pending to print the pending state and its resumeCommand on stdout with exit code 7."

const tokenEndJSONHint = "The token in ASC_BEARER_TOKEN ended before the wait did. Set ASC_BEARER_TOKEN_COMMAND to a command that prints a new token, or set a new ASC_BEARER_TOKEN, before you wait again."

const buildWaitNothingVisibleState = "no build or build upload matching the selector is visible yet"

// buildWaitNothingVisibleAdvice names what a wait that saw nothing cannot tell
// apart, a late upload or a filter that rules the build out, and how to check.
func buildWaitNothingVisibleAdvice(selector appBuildWaitSelector) string {
	var filters []string
	if selector.Platform != "" {
		filters = append(filters, "--platform")
	}
	if selector.Version != "" {
		filters = append(filters, "--version")
	}
	if selector.Since != nil {
		filters = append(filters, "--since")
	}
	prefix := shared.NextCommandPrefix()
	advice := "the build may still be uploading or processing"
	if len(filters) > 0 {
		advice += ", or be ruled out by " + strings.Join(filters, " or ")
	}
	advice += fmt.Sprintf(": see the received uploads with %s builds uploads list --app %q", prefix, selector.AppID)
	if number, ok := shared.ShellQuote(selector.BuildNumber); ok && selector.BuildNumber != "" {
		advice += fmt.Sprintf(", and the builds with this number with %s builds list --app %q --build-number %s --include preReleaseVersion --output json", prefix, selector.AppID, number)
	}
	return advice
}

// buildsWaitTimeout turns an expired builds wait --timeout into either the
// default failure, which now carries the last known state and a resume
// command, or, with --report-pending, a pending result on stdout that exits
// with the pending code.
type buildsWaitTimeout struct {
	d             *shared.Deps
	fs            *flag.FlagSet
	started       time.Time
	timeout       time.Duration
	reportPending bool
	output        shared.OutputFlags
	selector      appBuildWaitSelector
	sinceValue    string
	// typedAppID is the app of --app next to --build-id, or the --app of a
	// selector whose app was not resolved before the wait ended.
	typedAppID string
	observed   buildWaitObservation
	// tokenEnd is set when the token ended the wait before --timeout did.
	tokenEnd *shared.WaitTokenEndError
}

// stopped says that the wait on what ended, by its timeout or by its token.
func (t *buildsWaitTimeout) stopped(ctx context.Context, what string) string {
	if t.tokenEnd = shared.WaitTokenEnd(ctx); t.tokenEnd != nil {
		return fmt.Sprintf("builds wait: stopped %s: %v", what, t.tokenEnd)
	}
	return fmt.Sprintf("builds wait: timed out %s after %s", what, t.timeout.Round(time.Second))
}

// requireOwner refuses a build outside the app of --app next to --build-id.
func (t *buildsWaitTimeout) requireOwner(ctx context.Context, client *asc.Client, buildID string) error {
	err := requireBuildOfApp(ctx, client, t.typedAppID, buildID)
	if ctx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
		return t.processingTimeout(ctx, buildID)
	}
	if err != nil {
		return fmt.Errorf("builds wait: %w", err)
	}
	return nil
}

// discoveryTimeout reports a wait that never found a build for its selector.
func (t *buildsWaitTimeout) discoveryTimeout(ctx context.Context) error {
	prefix := t.stopped(ctx, "resolving build selector")

	upload := t.observed.upload
	// A failed upload never becomes a build, so the wait cannot be resumed.
	if failure := shared.BuildUploadFailureError(upload); failure != nil {
		return fmt.Errorf("%s; %w", prefix, failure)
	}

	result := t.newResult(buildWaitPhaseDiscovery)
	result.AppID = t.selector.AppID
	result.BuildNumber = t.selector.BuildNumber
	state := buildWaitNothingVisibleState + "; " + buildWaitNothingVisibleAdvice(t.selector)
	if other := shared.SanitizeTerminal(t.observed.otherVersion); other != "" {
		state = fmt.Sprintf("no build %s of version %s is visible yet, but build %s exists as version %s; if you mean that one, rerun with --version %q; otherwise %s",
			t.selector.BuildNumber, t.selector.Version, t.selector.BuildNumber, other, other, buildWaitNothingVisibleAdvice(t.selector))
	}
	if upload != nil {
		result.Upload = buildWaitPendingUpload(upload)
		state = describeBuildWaitPendingUpload(result.Upload)
	}

	app := t.selector.AppID
	if app == "" {
		// An app from ASC_APP_ID or the config stays out of the resume command:
		// --app looks up a bundle ID or a name by other rules.
		app = t.typedAppID
		state = "the app was not resolved yet, so no build was looked up"
	}
	selectorFlags := appendOptionalResumeFlag(nil, "app", app)
	if t.selector.Latest {
		selectorFlags = append(selectorFlags, buildsWaitResumeFlag{name: "latest", boolean: true})
	} else {
		selectorFlags = append(selectorFlags, buildsWaitResumeFlag{name: "build-number", value: t.selector.BuildNumber})
	}
	selectorFlags = appendOptionalResumeFlag(selectorFlags, "version", t.selector.Version)
	selectorFlags = appendOptionalResumeFlag(selectorFlags, "platform", t.selector.Platform)
	selectorFlags = appendOptionalResumeFlag(selectorFlags, "since", t.sinceValue)

	return t.finish(prefix, state, result, selectorFlags)
}

// uploadTimeout reports a wait on an ID that names no build, before a build
// of the upload it may name was visible.
func (t *buildsWaitTimeout) uploadTimeout(ctx context.Context, uploadID string) error {
	prefix := t.stopped(ctx, "waiting for the build of upload "+uploadID)
	upload := t.observed.upload
	if failure := shared.BuildUploadFailureError(upload); failure != nil {
		return fmt.Errorf("%s; %w", prefix, failure)
	}
	result := t.newResult(buildWaitPhaseDiscovery)
	state := fmt.Sprintf("no build has the ID %q, and App Store Connect did not answer in time whether it is a build upload", shared.SanitizeTerminal(uploadID))
	if upload != nil {
		result.Upload = buildWaitPendingUpload(upload)
		result.BuildNumber = result.Upload.BuildNumber
		state = describeBuildWaitPendingUpload(result.Upload)
	}
	return t.finish(prefix, state, result, appendOptionalResumeFlag([]buildsWaitResumeFlag{{name: "build-id", value: uploadID}}, "app", t.typedAppID))
}

// processingTimeout reports a wait whose build had not finished processing.
// The resume command selects the build by ID so a newer upload cannot replace
// it.
func (t *buildsWaitTimeout) processingTimeout(ctx context.Context, buildID string) error {
	prefix := t.stopped(ctx, "waiting for build "+buildID)

	result := t.newResult(buildWaitPhaseProcessing)
	result.AppID = t.selector.AppID
	result.BuildID = strings.TrimSpace(buildID)
	result.BuildNumber = t.selector.BuildNumber
	if build := t.observed.build; build != nil {
		if number := strings.TrimSpace(build.Data.Attributes.Version); number != "" {
			result.BuildNumber = number
		}
		result.ProcessingState = strings.ToUpper(strings.TrimSpace(build.Data.Attributes.ProcessingState))
	}

	state := fmt.Sprintf("build %q has not reported a processing state yet", shared.SanitizeTerminal(result.BuildID))
	if result.ProcessingState != "" {
		state = fmt.Sprintf(
			"build %q is %s; processing has not finished",
			shared.SanitizeTerminal(result.BuildID),
			shared.SanitizeTerminal(result.ProcessingState),
		)
	}

	return t.finish(prefix, state, result, appendOptionalResumeFlag([]buildsWaitResumeFlag{{name: "build-id", value: result.BuildID}}, "app", t.typedAppID))
}

func (t *buildsWaitTimeout) newResult(phase string) *asc.BuildWaitPendingResult {
	return &asc.BuildWaitPendingResult{
		Status:   buildWaitPendingStatus,
		Phase:    phase,
		Version:  t.selector.Version,
		Platform: t.selector.Platform,
		Elapsed:  t.d.Now().Sub(t.started).Round(time.Second).String(),
		Timeout:  t.timeout.String(),
	}
}

func (t *buildsWaitTimeout) finish(prefix, state string, result *asc.BuildWaitPendingResult, selectorFlags []buildsWaitResumeFlag) error {
	result.Summary = buildWaitPendingSentence(state)
	var jsonHint shared.JSONHint = buildWaitTimeoutJSONHint
	if t.tokenEnd != nil {
		result.Summary += " " + buildWaitPendingSentence(t.tokenEnd.Error())
		jsonHint = buildWaitTokenEndJSONHint
	}
	result.UploadWarnings = t.observed.uploadWarnings()
	shared.PrintUploadWarnings(t.d.IO.ErrOut, result.UploadWarnings)
	resume, resumable := t.resumeCommand(selectorFlags)
	if resumable {
		result.ResumeCommand = resume
	}

	if !t.reportPending {
		message := prefix + "; " + state
		if resumable {
			message += "; resume with: " + resume
		}
		return shared.WithDiagnostic(
			shared.WithJSONRecoveryHint(shared.NewValidationError(errors.New(message+"; "+buildWaitReportPendingHint)), jsonHint),
			shared.DiagnosticStateNotReady,
			"",
		)
	}

	format, err := shared.ValidateOutputFormat(*t.output.Output, *t.output.Pretty)
	if err != nil {
		return err
	}
	if err := t.d.PrintOutput(result, format, *t.output.Pretty); err != nil {
		return err
	}

	notice := "Build is still pending after " + result.Elapsed
	if resumable {
		notice += "; resume with: " + resume
	}
	if result.Phase == buildWaitPhaseDiscovery && result.Upload == nil {
		// Table and markdown output leave out the summary.
		fmt.Fprintln(t.d.IO.ErrOut, result.Summary)
	} else if t.tokenEnd != nil {
		fmt.Fprintf(t.d.IO.ErrOut, "The wait stopped early: %v.\n", t.tokenEnd)
	}
	fmt.Fprintln(t.d.IO.ErrOut, notice)
	pending := shared.NewPendingError("builds wait: " + notice)
	if t.tokenEnd != nil {
		return shared.WithJSONRecoveryHint(pending, tokenEndJSONHint)
	}
	return pending
}

// buildsWaitResumeFlag is one selector flag of a resume command.
type buildsWaitResumeFlag struct {
	name    string
	value   string
	boolean bool
}

func appendOptionalResumeFlag(flags []buildsWaitResumeFlag, name, value string) []buildsWaitResumeFlag {
	if strings.TrimSpace(value) == "" {
		return flags
	}
	return append(flags, buildsWaitResumeFlag{name: name, value: value})
}

// buildsWaitResumePassthroughFlags are the flags a resume command repeats when
// the caller set them explicitly. Selector flags are rebuilt from the resolved
// selector instead.
var buildsWaitResumePassthroughFlags = map[string]bool{
	"fail-on-invalid": true,
	"output":          true,
	"poll-interval":   true,
	"pretty":          true,
	"report-pending":  true,
	"timeout":         true,
}

// resumeCommand renders the invocation that continues this wait, keeping the
// explicitly set root flags and wait options. ok is false when a value cannot
// be rendered as one copyable shell argument, so no approximation is printed.
func (t *buildsWaitTimeout) resumeCommand(selectorFlags []buildsWaitResumeFlag) (string, bool) {
	rootFlags, ok := shared.RootFlagsForNextCommand()
	if !ok {
		return "", false
	}
	parts := []string{"asc"}
	parts = append(parts, rootFlags...)
	parts = append(parts, "builds", "wait")

	appendValue := func(name, value string) bool {
		quoted, quotable := shared.ShellQuote(value)
		if !quotable {
			return false
		}
		parts = append(parts, "--"+name, quoted)
		return true
	}

	for _, selectorFlag := range selectorFlags {
		if selectorFlag.boolean {
			parts = append(parts, "--"+selectorFlag.name)
			continue
		}
		if !appendValue(selectorFlag.name, selectorFlag.value) {
			return "", false
		}
	}

	if t.fs != nil {
		// flag.Visit walks only explicitly set flags, in lexical order, so the
		// rendered command is deterministic.
		t.fs.Visit(func(f *flag.Flag) {
			if !ok || !buildsWaitResumePassthroughFlags[f.Name] {
				return
			}
			if boolFlag, isBool := f.Value.(interface{ IsBoolFlag() bool }); isBool && boolFlag.IsBoolFlag() {
				if f.Value.String() == "true" {
					parts = append(parts, "--"+f.Name)
				}
				return
			}
			ok = appendValue(f.Name, f.Value.String())
		})
	}
	if !ok {
		return "", false
	}
	return strings.Join(parts, " "), true
}

func buildWaitPendingUpload(upload *asc.BuildUploadResponse) *asc.BuildWaitPendingUpload {
	attributes := upload.Data.Attributes
	result := &asc.BuildWaitPendingUpload{
		ID:          strings.TrimSpace(upload.Data.ID),
		Version:     strings.TrimSpace(attributes.CFBundleShortVersionString),
		BuildNumber: strings.TrimSpace(attributes.CFBundleVersion),
		Platform:    strings.TrimSpace(string(attributes.Platform)),
	}
	if attributes.State != nil && attributes.State.State != nil {
		result.State = strings.ToUpper(strings.TrimSpace(*attributes.State.State))
	}
	if attributes.UploadedDate != nil {
		result.UploadedDate = strings.TrimSpace(*attributes.UploadedDate)
	}
	return result
}

func describeBuildWaitPendingUpload(upload *asc.BuildWaitPendingUpload) string {
	details := make([]string, 0, 3)
	if upload.Version != "" {
		details = append(details, "version "+upload.Version)
	}
	if upload.BuildNumber != "" {
		details = append(details, "build "+upload.BuildNumber)
	}
	if upload.Platform != "" {
		details = append(details, upload.Platform)
	}
	identity := ""
	if len(details) > 0 {
		identity = " (" + shared.SanitizeTerminal(strings.Join(details, ", ")) + ")"
	}
	state := upload.State
	if state == "" {
		state = "UNKNOWN"
	}
	return fmt.Sprintf(
		"build upload %q%s is %s and not yet visible as a build",
		shared.SanitizeTerminal(upload.ID),
		identity,
		shared.SanitizeTerminal(state),
	)
}

// buildWaitPendingSentence turns a lower-case state clause into the summary
// sentence of the pending result.
func buildWaitPendingSentence(clause string) string {
	first, size := utf8.DecodeRuneInString(clause)
	if first == utf8.RuneError {
		return clause
	}
	return string(unicode.ToUpper(first)) + clause[size:] + "."
}
