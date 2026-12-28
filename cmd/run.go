package cmd

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleads"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/api"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/registry"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/schema"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/diagnosticoutput"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/keychainprompt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ratebudget"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

const unknownFlagErrorPrefix = "flag provided but not defined:"

// goFlagParseFlagName matches the standard flag package's messages about a
// defined flag up to the single dash it writes before the flag name. The value
// is quoted with %q, so text inside a value never matches.
var goFlagParseFlagName = &lazyregexp.Regexp{Expr: `^(?:invalid value "(?:[^"\\]|\\.)*" for flag |invalid boolean value "(?:[^"\\]|\\.)*" for |flag needs an argument: )-`}

// withDoubleDashFlagName names the flag in a flag-parse message as --name,
// the way every other CLI message does.
func withDoubleDashFlagName(message string) string {
	loc := goFlagParseFlagName.FindStringIndex(message)
	if loc == nil {
		return message
	}
	return message[:loc[1]] + "-" + message[loc[1]:]
}

var goFlagParseErrorValue = &lazyregexp.Regexp{Expr: `^invalid value ("(?:[^"\\]|\\.)*") for flag --([^\s:]+): parse error$`}

// withDurationFlagHint replaces the standard flag package's generic parse
// error for a duration flag with the form the flag accepts.
func withDurationFlagHint(message string, flagSet *flag.FlagSet) string {
	match := goFlagParseErrorValue.FindStringSubmatch(message)
	if match == nil || flagSet == nil {
		return message
	}
	f := flagSet.Lookup(match[2])
	if f == nil {
		return message
	}
	getter, ok := f.Value.(flag.Getter)
	if !ok {
		return message
	}
	if _, ok := getter.Get().(time.Duration); !ok {
		return message
	}
	example := "30s"
	if value, err := strconv.Unquote(match[1]); err == nil {
		if _, err := strconv.ParseUint(value, 10, 64); err == nil {
			example = value + "s"
		}
	}
	return strings.TrimSuffix(message, "parse error") + "use a duration with a unit, such as " + example + " or 15m"
}

var goFlagParseBoolValue = &lazyregexp.Regexp{Expr: `^invalid boolean value "(?:[^"\\]|\\.)*" for (--[^\s:]+): parse error$`}

// boolFlagValueHint names the flag in a bool flag's parse error and the
// values it takes, without the value that failed to parse. A stdin flag's
// value may be the secret the flag keeps out of the command line.
func boolFlagValueHint(message string) (flagName, hint string) {
	match := goFlagParseBoolValue.FindStringSubmatch(message)
	if match == nil {
		return "", ""
	}
	if strings.HasSuffix(match[1], "-stdin") {
		return match[1], match[1] + " takes no value; pipe the input to stdin instead of passing it as an argument"
	}
	return match[1], match[1] + " takes true or false, or no value"
}

// withBoolFlagValueHint replaces the standard flag package's generic parse
// error for a bool flag with the values the flag takes.
func withBoolFlagValueHint(message string) string {
	flagName, hint := boolFlagValueHint(message)
	switch {
	case hint == "":
		return message
	case strings.HasSuffix(flagName, "-stdin"):
		return hint
	}
	return strings.TrimSuffix(message, "parse error") + hint
}

var (
	emitTelemetry                  = telemetry.EmitWithContext
	suppressKeychainInteractionFn  = keychainprompt.Suppress
	serializeKeychainInteractionFn = keychainprompt.Serialize
	clearUnansweredKeychainFn      = keychainprompt.ClearUnanswered
	keychainPromptVisibleFn        = keychainprompt.CanPrompt
)

// keychainApprovalWait bounds how long a run without a terminal waits for
// someone at this Mac to answer a keychain approval dialog. A run started by
// a coding agent waits less, so an unanswered dialog fails it fast.
const (
	keychainApprovalWait      = 2 * time.Minute
	agentKeychainApprovalWait = 30 * time.Second
)

// limitKeychainPrompts leaves keychain prompts as they are for a run with a
// terminal. Without one, a CI, SSH, or other session that cannot show a
// dialog has nobody to answer it, so prompts are turned off; a run in the
// user's desktop session keeps them but waits for other runs' dialogs, so
// runs started together show one.
func limitKeychainPrompts(d *shared.Deps) (restore func()) {
	dir := ""
	if path, err := config.GlobalPath(); err == nil {
		dir = filepath.Dir(path)
	}
	if d != nil && d.IO != nil && (d.IO.StdinTTY || d.IO.StderrTTY) {
		clearUnansweredKeychainFn(dir)
		return func() {}
	}
	if shared.IsCIEnvironment() || isSSHSession() || !keychainPromptVisibleFn() {
		return suppressKeychainInteractionFn()
	}
	wait := keychainApprovalWait
	if telemetry.DetectInvocationSource() != telemetry.SourceTerminal {
		wait = agentKeychainApprovalWait
	}
	return serializeKeychainInteractionFn(dir, wait)
}

func isSSHSession() bool {
	for _, key := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

// Run executes the CLI using the provided args (not including argv[0]) and version string.
// It returns the intended process exit code.
func Run(args []string, versionInfo string) int {
	return RunWithDeps(args, versionInfo, shared.DefaultDeps())
}

// RunWithDeps is Run with the commands that take dependencies built on d, and
// the root's own output written to d's streams.
// Calls must be serialized because root flags and other invocation state are process-wide.
func RunWithDeps(args []string, versionInfo string, d *shared.Deps) (exitCode int) {
	defer shared.CleanupTempPrivateKeys()
	defer func() { _ = ratebudget.Flush() }()
	// --read-only is per invocation: clear it on return so an embedded or
	// test caller's next Run starts from the environment alone.
	defer readonly.SetFlagEnabled(false)
	// --no-telemetry is decided from argv before anything can emit, because
	// usage failures report before the root flag set is parsed.
	telemetry.SetProcessOptOut(noTelemetryRequested(args))
	defer telemetry.SetProcessOptOut(false)
	// A command may register a structured report for the root runner. Clear
	// any report left by a direct command test or an interrupted prior run.
	shared.ConsumeJUnitReport()

	errorFormat := requestedErrorFormat(d, args)
	var diagnosticErr error
	var diagnosticHint string
	var failureType string
	var commandName string
	if errorFormat == "json" {
		originalStderr := d.IO.ErrOut
		d = withQuietErrorStream(d)
		restoreDiagnostics := diagnosticoutput.Suppress()
		defer func() {
			restoreDiagnostics()
			if exitCode != ExitSuccess {
				writeJSONError(originalStderr, exitCode, failureType, commandName, diagnosticErr, diagnosticHint)
			}
		}()
	}
	d, output := withOutputErrorRecord(d)
	// Help and version text prints without a command run to report its failed
	// write, so a run that is about to succeed checks the record here.
	defer func() {
		if err := output.helpError(); exitCode == ExitSuccess && err != nil {
			diagnosticErr = err
			fmt.Fprint(d.IO.ErrOut, errfmt.FormatCommandStderr(commandName, err))
			exitCode = ExitCodeFromError(err)
		}
	}()

	// Fast path for the most common version check invocation. This avoids
	// building/parsing the entire command tree just to print the version.
	if isVersionOnlyInvocation(args) {
		fmt.Fprintln(d.IO.Out, versionInfo)
		return ExitSuccess
	}

	root := rootCommandForArgs(versionInfo, d, args)
	// Relocate a misplaced root profile selector before parsing.
	args = hoistRootProfileFlag(root, args)
	args = normalizeSpacedBooleanFlags(root, args)
	// A guessed command (`get` for `view`, `app-infos` for `apps info`)
	// resolves before any analysis, so help, diagnostics and telemetry all
	// name the command that runs. The root holds only the top-level command
	// the caller named, so an alias that lands on another one rebuilds it.
	for helpToken := false; ; {
		aliased, help := resolveCommandAliases(root, args, helpToken)
		helpToken = help
		rebuild := topLevelCommand(root, aliased) != topLevelCommand(root, args)
		if rebuild {
			root = rootCommandForArgs(versionInfo, d, aliased)
		}
		// The first hoist and normalization stopped at the guessed token, so
		// flags after the resolved command still need theirs.
		if !slices.Equal(aliased, args) {
			args = normalizeSpacedBooleanFlags(root, hoistRootProfileFlag(root, aliased))
		}
		if rebuild {
			continue
		}
		if helpToken {
			args = insertHelpFlag(root, args)
		}
		break
	}
	analysis := analyzeInvocation(root, args)
	runCtx, stopSignals := shared.NotifyTerminationContext(context.Background())
	defer stopSignals()
	d.IO.CancelStdinWith(runCtx)

	// Resolve @env:/@file: flag values before parsing so every value-taking
	// flag, including typed and repeat-safe values, validates the resolved
	// text. Structural analyses keep using the original args: the rewrite is
	// token-for-token, so structural diagnostics and telemetry keep the
	// original tokens. Typed flag validation may quote an invalid value.
	// Flag aliases are rewritten to their target first, so the target flag's
	// indirection rules apply; an alias whose target depends on its value
	// resolves an indirect value only to choose that target.
	//
	// An explicit help request wins unconditionally: help output depends only
	// on which command the args select, so the indirect flag tokens are
	// dropped instead of resolved. `--help` then reads no environment
	// variable and opens no file, help prints whether or not the value would
	// have resolved, and no resolved value can reach help output or a parse
	// diagnostic.
	helpArgs, helpRequested := requestedHelpArgs(root, args)
	if !helpRequested && errorFormat != "text" && errorFormat != "json" {
		fmt.Fprintln(d.IO.ErrOut, "Error: --error-format requires text or json. Place it before the subcommand.")
		return ExitUsage
	}
	var parseArgs []string
	if helpRequested {
		parseArgs = dropIndirectFlagValues(root, helpArgs)
	} else {
		resolvedArgs, err := resolveFlagAliases(root, args, d.ResolveFlagValueIndirection)
		if err == nil {
			resolvedArgs, err = resolveFlagValueIndirection(d, root, resolvedArgs)
		}
		if err != nil {
			diagnosticErr = err
			recoverCIReportFlags(root, args)
			fmt.Fprint(d.IO.ErrOut, errfmt.FormatStderr(err))
			commandName := getCommandName(root, args)
			if reportErr := writeUsageJUnitReport(commandName, err); reportErr != nil {
				diagnosticErr = reportErr
				printUsageJUnitReportFailure(d.IO.ErrOut, commandName, versionInfo, analysis, reportErr)
				return ExitError
			}
			emitImmediateTelemetry(args, root, versionInfo, validationFailureContext(analysis, err))
			return ExitUsage
		}
		parseArgs = resolvedArgs
	}
	parseArgs = markLeadingFlagTerminator(root, parseArgs)

	parseOutput := &parseOutputBuffer{}
	restoreFlagOutputs := prepareFlagParsing(root, parseArgs, parseOutput)
	parseErr := root.Parse(parseArgs)
	restoreFlagOutputs()
	if parseErr != nil {
		diagnosticErr = parseErr
		if errors.Is(parseErr, flag.ErrHelp) {
			// Explicitly requested help is the command's result, not a
			// diagnostic: agents pipe and redirect it, so it belongs on stdout
			// with a success exit code. Help raised by any other parse path is
			// a usage failure and stays on stderr.
			if helpRequested {
				fmt.Fprint(d.IO.Out, parseOutput.String())
				return ExitSuccess
			}
			fmt.Fprint(d.IO.ErrOut, parseOutput.String())
			return ExitUsage
		}
		recoverCIReportFlags(root, args)
		if err := shared.ValidateReportFlags(); err != nil {
			diagnosticErr = err
			fmt.Fprint(d.IO.ErrOut, errfmt.FormatStderr(err))
			emitImmediateTelemetry(args, root, versionInfo, validationFailureContext(analysis, err))
			return ExitUsage
		}
		badFlagSyntax := parseErr.Error()
		boolFlagName := ""
		failureType = "invalid_flag"
		if firstLine, _, _ := strings.Cut(parseOutput.String(), "\n"); strings.HasPrefix(firstLine, "bad flag syntax:") {
			badFlagSyntax = firstLine
		}
		if analysis.unknownFlag && isUnknownFlagParseFailure(parseErr, parseOutput.String()) {
			commandName := getCommandName(root, args)
			flagName, _ := flagLookupName(unknownFlagName(analysis))
			const versionLocalizationLookup = "asc localizations list --app APP_ID --version VERSION --locale LOCALE --output json"
			switch {
			case commandName == "asc api" && flagName == "input":
				diagnosticErr = api.ErrUnsupportedInputFlag
				fmt.Fprintln(d.IO.ErrOut, "Error: "+diagnosticErr.Error())
			case commandName == "asc api" && flagName == "fields":
				diagnosticHint = api.SparseFieldsFlagHint
				fmt.Fprintln(d.IO.ErrOut, "Error: "+diagnosticHint)
			case commandName == "asc metadata init" && flagName == "app":
				diagnosticHint = "Omit --app to scaffold local metadata. To fetch metadata for an existing app, run asc metadata pull --app APP_ID --dir DIR."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc web privacy catalog" && flagName == "app":
				diagnosticHint = "Omit --app to list privacy declaration tokens. To read an app's current declarations, run asc web privacy pull --app APP_ID."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc review details-get" && flagName == "version":
				diagnosticHint = "Use --version-id with an App Store version ID. To find the ID, run asc versions list --app APP_ID --version VERSION."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc video-previews list" && flagName == "app":
				diagnosticHint = "App IDs are not version localization IDs. Find data[].id with " + versionLocalizationLookup + ", then run asc video-previews list --version-localization VERSION_LOCALIZATION_ID."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc localizations update" && flagName == "version-localization":
				diagnosticHint = "Find the localization with " + versionLocalizationLookup + ". For an app-scoped update, use --app APP_ID --version VERSION --locale LOCALE. For direct selection, use --id with the localization's data[].id."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc versions view" && flagName == "fields":
				diagnosticHint = `Omit --fields to view the full version. To request sparse fields by exact version ID, use asc api GET /v1/appStoreVersions/VERSION_ID --query "fields[appStoreVersions]=versionString,platform".`
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc builds list" && flagName == "version-id":
				diagnosticHint = "Run asc versions view --version-id VERSION_ID --output json. Use the returned versionString and platform in asc builds list --app APP_ID --version VERSION --platform PLATFORM."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case flagName == "iap-id" &&
				(commandName == "asc iap pricing schedules automatic-prices" ||
					commandName == "asc iap pricing schedules manual-prices" ||
					commandName == "asc iap pricing schedules base-territory"):
				diagnosticHint = "Run asc iap pricing schedules view --iap-id IAP_ID --output json. Use its data.id in " + commandName + " --schedule-id SCHEDULE_ID."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc testflight pre-release builds list" && flagName == "app":
				diagnosticHint = "For builds in an app, run asc builds list --app APP_ID. To list by pre-release version ID, find it with asc testflight pre-release list --app APP_ID, then pass it to this command as --id."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc versions list" && flagName == "fields":
				diagnosticHint = `Omit --fields to list full versions. To request sparse fields, use asc api GET /v1/apps/APP_ID/appStoreVersions --query "fields[appStoreVersions]=versionString,appStoreState".`
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc metadata validate" && flagName == "include":
				diagnosticHint = "asc metadata validate checks localization files and has no --include. To check categories, age-rating, or review-information files, run asc metadata plan --app APP_ID --version VERSION --dir DIR --include SCOPES."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc metadata push" && flagName == "check-urls":
				diagnosticHint = "URL checks run before the push: asc metadata validate --dir DIR --check-urls."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc screenshots validate" && isScreenshotsValidateIDFlag(flagName):
				diagnosticHint = "Omit --" + flagName + ": asc screenshots validate checks local files only, using --path and --device-type (asc screenshots validate --path PATH --device-type DEVICE_TYPE). To see what a version already has, run asc screenshots list --app APP_ID --version VERSION or --version-localization VERSION_LOCALIZATION_ID."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc screenshots list" && flagName == "device-type":
				diagnosticHint = "Omit --device-type: asc screenshots list returns every screenshot set of the localization, each with its screenshotDisplayType."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc subscriptions review screenshots delete" && flagName == "app":
				diagnosticHint = "Omit --app: the screenshot ID selects it, asc subscriptions review screenshots delete --screenshot-id SCREENSHOT_ID --confirm."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case flagName == "app" && (commandName == "asc testflight groups add-testers" || commandName == "asc testflight groups remove-testers"):
				diagnosticHint = "Select the group with --group GROUP_ID. To find it, run asc testflight groups list --app APP_ID."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case flagName == "copyright" && (commandName == "asc apps info edit" || commandName == "asc apps update"):
				diagnosticHint = "Copyright belongs to the App Store version: asc versions update --version-id VERSION_ID --copyright TEXT."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc versions update" && flagName == "content-rights":
				diagnosticHint = "Content rights belong to the app: asc apps update --id APP_ID --content-rights DOES_NOT_USE_THIRD_PARTY_CONTENT."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc app-setup info set" && flagName == "support-url":
				diagnosticHint = "The support URL belongs to the version localization: asc apps info edit --app APP_ID --version VERSION --platform IOS --locale LOCALE --support-url URL."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case flagName == "file" && (commandName == "asc review details-update" || commandName == "asc review details-create"):
				diagnosticHint = "Pass inline flags such as --notes on " + commandName + ", or apply a JSON file with asc review details set --version-id VERSION_ID --file PATH (preview with asc review details plan)."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc localizations update" && flagName == "set":
				diagnosticHint = "Pass field flags directly on asc localizations update, such as --description, --keywords, --whats-new (with --type version) or --name, --subtitle (with --type app-info)."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc localizations update" && flagName == "app-info-localization":
				diagnosticHint = "Find the localization with asc localizations list --app APP_ID --type app-info --output json. For direct selection, use --id with the localization's data[].id, or pass --type app-info --app APP_ID --locale LOCALE."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc localizations list" && (flagName == "version-localization-id" || flagName == "localization-id" || flagName == "id"):
				diagnosticHint = localizationsListUnknownIDHint(root, parseArgs, flagName)
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc subscriptions pricing availability edit" && (flagName == "availability-id" || flagName == "id"):
				diagnosticHint = "App Store Connect sets subscription availability by subscription ID, not availability ID. Pass --subscription-id SUB_ID (find subscriptions with asc subscriptions list --app APP_ID)."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case flagName == "id" && (commandName == "asc subscriptions pricing availability view" || commandName == "asc subscriptions pricing availability available-territories"):
				diagnosticHint = "Pass --availability-id AVAILABILITY_ID or --subscription-id SUB_ID (find subscriptions with asc subscriptions list --app APP_ID)."
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			case commandName == "asc" && (flagName == "app" || flagName == "app-id"):
				diagnosticHint = targetedUnknownFlagHint(commandName, flagName)
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), rootAppFlagHint(func(args []string) *ffcli.Command { return rootCommandForArgs(versionInfo, d, args) }, parseArgs, diagnosticHint), commandName)
			case targetedUnknownFlagHint(commandName, flagName) != "":
				diagnosticHint = targetedUnknownFlagHint(commandName, flagName)
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s\nFor help:\n  %s --help\n", unknownFlagError(analysis, commandName), diagnosticHint, commandName)
			default:
				diagnosticHint = printConciseUnknownFlag(d.IO.ErrOut, root, analysis, commandName, args)
			}
		} else if strings.HasPrefix(badFlagSyntax, "bad flag syntax:") {
			fmt.Fprintf(d.IO.ErrOut, "Error: %s\nFor help:\n  asc --help\n", shared.SanitizeTerminal(badFlagSyntax))
		} else {
			firstLine, _, _ := strings.Cut(strings.TrimSpace(parseOutput.String()), "\n")
			boolFlagName, diagnosticHint = boolFlagValueHint(withDoubleDashFlagName(firstLine))
			printParseFailure(d.IO.ErrOut, parseErr, parseOutput.String(), parseOutput.flagSet, analysis, parseFailureHelpCommand(root, args, parseOutput.owner))
		}
		// Every non-help error returned by command-tree parsing is invalid usage,
		// including NoExecError cases that do not write flag output.
		if analysis.unknownFlag && isUnknownFlagParseFailure(parseErr, parseOutput.String()) {
			commandName := getCommandName(root, args)
			if err := writeUsageJUnitReport(commandName, unknownFlagError(analysis, commandName)); err != nil {
				diagnosticErr = err
				printUsageJUnitReportFailure(d.IO.ErrOut, commandName, versionInfo, analysis, err)
				return ExitError
			}
		}
		failureContext := parseFailureContext(analysis)
		if boolFlagName != "" {
			failureContext.FailureParameter = boolFlagName
		}
		emitImmediateTelemetry(args, root, versionInfo, failureContext)
		return ExitUsage
	}

	// Validate CI report flags after parsing
	if err := shared.ValidateReportFlags(); err != nil {
		diagnosticErr = err
		fmt.Fprint(d.IO.ErrOut, errfmt.FormatStderr(err))
		emitImmediateTelemetry(args, root, versionInfo, validationFailureContext(analysis, err))
		return ExitUsage
	}

	if versionRequested {
		// A root informational flag must never dispatch a trailing subcommand.
		// Printing directly also keeps `asc --version true ...` as harmless as
		// the conventional `asc --version` form.
		fmt.Fprintln(d.IO.Out, versionInfo)
		return ExitSuccess
	}

	// Match gh-style root invocation: plain `asc` (or only root flags)
	// prints root help and exits successfully.
	if !hasPositionalArgs(root.FlagSet, args) {
		fmt.Fprint(d.IO.Out, root.UsageFunc(root))
		return ExitSuccess
	}

	commandName = getCommandName(root, args)
	if invalid, suggested, canonical, ok := commonCommandPathRecovery(root, analysis, args); ok {
		diagnosticHint = "Use " + canonical + ". Run " + canonical + " --help for supported flags."
		failureType = "unknown_command"
		diagnosticErr = commonCommandPathRecoveryError(invalid)
		fmt.Fprintf(d.IO.ErrOut, "Error: unknown command `%s`\nTry:\n  %s\nFor help:\n  %s --help\n", invalid, suggested, commandName)
		if err := writeUsageJUnitReport(commandName, diagnosticErr); err != nil {
			diagnosticErr = err
			printUsageJUnitReportFailure(d.IO.ErrOut, commandName, versionInfo, analysis, err)
			return ExitError
		}
		emitImmediateTelemetry(args, root, versionInfo, validationFailureContext(analysis, flag.ErrHelp))
		return ExitUsage
	}
	if shouldRenderConciseUnknownChild(root, analysis, commandName) {
		failureType = "unknown_command"
		suggestFrom := analysis
		suggestions := unknownChildSuggestions(analysis.command, commandName, analysis.unknownToken)
		if len(suggestions) == 0 {
			// The root holds only top-level names, so naming a nested command
			// (`asc diagnostics`) or an enclosing group's (`asc signing
			// certificates`) needs every command built.
			catalogRoot := &ffcli.Command{Name: root.Name, Subcommands: registry.NewCatalogWithDeps(versionInfo, d).All()}
			if analysis.command == root {
				suggestFrom.command = catalogRoot
				suggestions = unknownChildSuggestions(catalogRoot, commandName, analysis.unknownToken)
			} else {
				suggestions = enclosingGroupSuggestions(catalogRoot, commandName, analysis.unknownToken)
			}
		}
		diagnosticHint = printConciseUnknownCommand(d.IO.ErrOut, suggestFrom, commandName, suggestions)
		diagnosticErr = unknownCommandError(analysis, commandName)
		if err := writeUsageJUnitReport(commandName, diagnosticErr); err != nil {
			diagnosticErr = err
			printUsageJUnitReportFailure(d.IO.ErrOut, commandName, versionInfo, analysis, err)
			return ExitError
		}
		emitImmediateTelemetry(args, root, versionInfo, validationFailureContext(analysis, flag.ErrHelp))
		return ExitUsage
	}
	// A flag-only leaf command cannot use a bare operand. Reject it here, before
	// the command runs, so `asc apps view 123` names the stray token and the
	// flag it belongs to instead of dropping it silently or reporting only the
	// missing flag.
	if operands := strayPositionalOperands(analysis, commandName); len(operands) > 0 {
		diagnosticHint = printStrayPositionalOperands(d.IO.ErrOut, root, args, commandName, operands, analysis.command.FlagSet)
		strayErr := shared.WithDiagnostic(strayPositionalError(operands), shared.DiagnosticInvalidInput, "")
		diagnosticErr = strayErr
		if err := writeUsageJUnitReport(commandName, strayErr); err != nil {
			diagnosticErr = err
			printUsageJUnitReportFailure(d.IO.ErrOut, commandName, versionInfo, analysis, err)
			return ExitError
		}
		emitImmediateTelemetry(args, root, versionInfo, validationFailureContext(analysis, strayErr))
		return ExitUsage
	}

	if hint, err := groupFlagsBeforeSubcommandError(root); err != nil {
		diagnosticErr = err
		diagnosticHint = hint
		fmt.Fprint(d.IO.ErrOut, errfmt.FormatStderr(err))
		if reportErr := writeUsageJUnitReport(commandName, err); reportErr != nil {
			diagnosticErr = reportErr
			printUsageJUnitReportFailure(d.IO.ErrOut, commandName, versionInfo, analysis, reportErr)
			return ExitError
		}
		emitImmediateTelemetry(args, root, versionInfo, validationFailureContext(analysis, err))
		return ExitUsage
	}

	runUsageOutput := &bytes.Buffer{}
	restoreRunUsageOutput := redirectCommandFlagOutput(analysis.command, runUsageOutput)
	defer limitKeychainPrompts(d)()
	start := d.Now()
	commandCtx, apiOperation := shared.WithAPIOperationRecord(runCtx)
	commandCtx, uploads := telemetry.WithMediaUploadRecord(commandCtx, commandName)
	runErr := root.Run(commandCtx)
	if runErr == nil {
		runErr = output.firstError()
	}
	elapsed := d.Now().Sub(start)
	if uploads != nil {
		uploads.FailedPhase = string(asc.UploadPhaseOf(runErr))
	}
	restoreRunUsageOutput()

	emit := func(code int, event telemetry.EventContext) {
		event.MediaUpload = uploads
		emitTelemetry(commandName, versionInfo, elapsed, code, withAPIOperation(event, apiOperation))
	}

	if shouldCancelRunContextAfterError(runErr) {
		stopSignals()
	}
	renderGroupHelp := shouldRenderGroupHelp(analysis, runErr)
	if renderGroupHelp {
		fmt.Fprint(d.IO.Out, runUsageOutput.String())
	} else if runUsageOutput.Len() > 0 && shared.ClassifyUsageError(runErr) == "" {
		fmt.Fprint(d.IO.ErrOut, runUsageOutput.String())
	}

	// Write JUnit report if requested
	commandJUnitReport := shared.ConsumeJUnitReport()
	if shared.ReportFormat() == shared.ReportFormatJUnit && shared.ReportFile() != "" {
		reportRunErr := runErr
		if renderGroupHelp {
			reportRunErr = output.helpError()
		}
		var reportErr error
		if commandJUnitReport != nil {
			reportErr = commandJUnitReport.Write(shared.ReportFile())
		} else {
			reportErr = writeJUnitReport(commandName, reportRunErr, elapsed)
		}
		if reportErr != nil {
			// Report write failure is a hard error - CI depends on it
			fmt.Fprintf(d.IO.ErrOut, "Error: failed to write JUnit report: %v\n", reportErr)
			if reportRunErr == nil {
				diagnosticErr = reportErr
				emit(ExitError, telemetry.EventContext{
					InvocationShape: analysis.shape,
					ErrorKind:       telemetry.ErrorKindOther,
					FailureStage:    telemetry.FailureStageExecution,
				})
				return ExitError
			}
		}
	}

	if renderGroupHelp {
		return ExitSuccess
	}

	if runErr != nil {
		runErr = explainAppScopeMismatch(runErr, analysis.command, d)
		runErr = shared.ExplainWebBrokerRefusal(runErr)
		runErr = tagMissingApp(runErr, analysis.command)
		diagnosticErr = runErr
		if commandName == "asc screenshots list" && diagnosticCodeFromError(runErr) == string(shared.DiagnosticConflictingInput) {
			if hinted, ok := errors.AsType[*shared.HintedError](runErr); ok {
				diagnosticHint = hinted.Hint
				diagnosticErr = flag.ErrHelp
			}
		}
		if analysis.shape == telemetry.InvocationShapeUnknownChild {
			failureType = "unknown_command"
		}
		if _, ok := errors.AsType[shared.ReportedError](runErr); ok {
			if !shared.IsPrintedToStderr(runErr) {
				fmt.Fprint(d.IO.ErrOut, errfmt.FormatCommandStderr(commandName, runErr))
			}
			exitCode := ExitCodeFromError(runErr)
			emit(exitCode, enrichRuntimeFailureContext(runtimeFailureContext(analysis, runErr, exitCode), runErr))
			return exitCode
		}
		if errors.Is(runErr, flag.ErrHelp) {
			if hint := shared.AppRequiredRecoveryHint(runErr); hint != "" {
				fmt.Fprintf(d.IO.ErrOut, "Hint: %s\n", hint)
			}
			printUnknownSubcommandSuggestion(d.IO.ErrOut, analysis, commandName)
			emit(ExitUsage, validationFailureContext(analysis, runErr))
			return ExitUsage
		}
		printUnknownSubcommandSuggestion(d.IO.ErrOut, analysis, commandName)
		fmt.Fprint(d.IO.ErrOut, errfmt.FormatCommandStderr(commandName, runErr))
		exitCode := ExitCodeFromError(runErr)
		emit(exitCode, enrichRuntimeFailureContext(runtimeFailureContext(analysis, runErr, exitCode), runErr))
		return exitCode
	}

	emit(ExitSuccess, telemetry.EventContext{
		InvocationShape: analysis.shape,
	})
	return ExitSuccess
}

func enrichRuntimeFailureContext(event telemetry.EventContext, err error) telemetry.EventContext {
	if err == nil || event.OutcomeKind != telemetry.OutcomeInternalError || shared.IsLocalProcessFailure(err) {
		return event
	}
	if event.HTTPStatus == 0 {
		if _, ok := errors.AsType[*asc.RetryableError](err); ok {
			event.FailureStage = telemetry.FailureStageRequest
			event.OutcomeKind = telemetry.OutcomeTransportError
			return event
		}
		if _, isErrno := errors.AsType[syscall.Errno](err); !isErrno {
			var netErr net.Error
			if errors.As(err, &netErr) {
				event.FailureStage = telemetry.FailureStageRequest
				event.OutcomeKind = telemetry.OutcomeTransportError
				return event
			}
		} else if _, isOpErr := errors.AsType[*net.OpError](err); isOpErr {
			event.FailureStage = telemetry.FailureStageRequest
			event.OutcomeKind = telemetry.OutcomeTransportError
			return event
		}
		if apiErr, ok := errors.AsType[*asc.APIError](err); ok {
			if status := apiErr.HTTPStatusCode(); status >= 300 && status < 400 {
				event.FailureStage = telemetry.FailureStageRequest
				event.OutcomeKind = telemetry.OutcomeTransportError
				if event.DiagnosticCode == "" {
					event.DiagnosticCode = string(shared.DiagnosticRequestFailed)
				}
				return event
			}
		}
		if isMalformedUpstreamResponse(err) {
			event.FailureStage = telemetry.FailureStageRequest
			event.OutcomeKind = telemetry.OutcomeTransportError
			if event.DiagnosticCode == "" {
				event.DiagnosticCode = string(shared.DiagnosticRequestFailed)
			}
			return event
		}
	}
	if isClosedPipe(err) {
		event.OutcomeKind = telemetry.OutcomeCancelled
		return event
	}
	if errors.Is(err, exec.ErrNotFound) {
		event.FailureStage = telemetry.FailureStageValidation
		event.OutcomeKind = telemetry.OutcomeExpectedNegative
		if event.DiagnosticCode == "" {
			event.DiagnosticCode = string(shared.DiagnosticDependencyFailed)
		}
		return event
	}
	localCode, localOK := shared.LocalFileDiagnostic(err, "")
	if !localOK && shared.IsInvalidConfigFile(err) {
		localCode, localOK = shared.DiagnosticFileInvalidFormat, true
	}
	if localOK {
		event.FailureStage = telemetry.FailureStageValidation
		event.OutcomeKind = telemetry.OutcomeExpectedNegative
		if event.DiagnosticCode == "" {
			event.DiagnosticCode = string(localCode)
		}
		return event
	}
	if errors.Is(err, syscall.EISDIR) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ENAMETOOLONG) {
		event.FailureStage = telemetry.FailureStageValidation
		event.OutcomeKind = telemetry.OutcomeExpectedNegative
		if event.DiagnosticCode == "" {
			event.DiagnosticCode = string(shared.DiagnosticInvalidInput)
		}
		return event
	}
	return event
}

// isMalformedUpstreamResponse reports whether a server answered with a body
// that could not be read or decoded.
func isMalformedUpstreamResponse(err error) bool {
	var malformed interface{ MalformedUpstreamResponse() bool }
	return errors.As(err, &malformed) && malformed.MalformedUpstreamResponse()
}

// tagMissingApp classifies App Store Connect's 404 for the app itself, which
// an unknown app ID, or one from another team, causes. On a command scoped by
// --app it names --app only when the user passed it; otherwise the ID came
// from ASC_APP_ID or the config. A command without --app took the ID from
// another flag, so its hint does not point at the app defaults.
func tagMissingApp(err error, command *ffcli.Command) error {
	if command == nil || command.FlagSet == nil {
		return err
	}
	if _, ok := shared.DiagnosticFromError(err); ok || !asc.IsMissingResourceOfType(err, "apps") {
		return err
	}
	if command.FlagSet.Lookup("app") == nil {
		hint := errfmt.AppIDNotFoundHint(err)
		if _, hinted := errors.AsType[*shared.HintedError](err); hinted || hint == "" {
			return err
		}
		return shared.WithNotFoundRecovery(err, "", shared.JSONHint(hint))
	}
	parameter := ""
	command.FlagSet.Visit(func(f *flag.Flag) {
		if f.Name == "app" {
			parameter = "--app"
		}
	})
	return shared.WithDiagnostic(err, shared.DiagnosticResourceNotFound, parameter)
}

// explainAppScopeMismatch keeps the refusal of a resource outside the
// selected app, types it, and names the fix: the text hint names the apps,
// the JSON hint only placeholders.
func explainAppScopeMismatch(err error, command *ffcli.Command, d *shared.Deps) error {
	if command == nil || command.FlagSet == nil {
		return err
	}
	appFlag := command.FlagSet.Lookup("app") != nil
	explicit := false
	command.FlagSet.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "app" })
	if appID, ok := shared.SelectorNotFoundAppID(err); ok {
		hinted, ok := errors.AsType[*shared.HintedError](err)
		if configured := d.ConfiguredAppSelectorHint(appID); ok && appFlag && !explicit && configured != "" {
			return &shared.HintedError{Err: err, Hint: configured + " " + hinted.Hint}
		}
		return err
	}
	mismatch, ok := errors.AsType[*shared.AppScopeMismatchError](err)
	if !ok {
		return err
	}
	if _, hinted := errors.AsType[*shared.HintedError](err); hinted {
		return err
	}
	hint, parameter := mismatch.OwnerAppHint(), "--app"
	var jsonHint shared.JSONHint = appScopeMismatchJSONHint
	configured := d.ConfiguredAppScopeHint(mismatch, appFlag)
	switch {
	case !appFlag && configured == "":
		return err
	case !appFlag:
		hint, jsonHint, parameter = configured, configuredAppScopeMismatchWithoutAppFlagJSONHint, ""
	case !explicit && configured != "":
		hint, jsonHint = configured, configuredAppScopeMismatchJSONHint
	}
	err = shared.WithRecoveryHints(err, hint, jsonHint)
	if _, typed := shared.DiagnosticFromError(err); typed {
		return err
	}
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, parameter)
}

const (
	appScopeMismatchJSONHint           = "The resource belongs to a different app than the selected one. Pass --app OWNER_APP_ID for the app that owns it (the text error names it), or pass a resource ID from the selected app."
	configuredAppScopeMismatchJSONHint = "The resource belongs to a different app than ASC_APP_ID or the default app in your asc config selects. Pass --app OWNER_APP_ID for the app that owns it (the text error names it)."
	// configuredAppScopeMismatchWithoutAppFlagJSONHint is for commands that
	// take their app only from ASC_APP_ID or the config default app.
	configuredAppScopeMismatchWithoutAppFlagJSONHint = "The resource belongs to a different app than ASC_APP_ID or the default app in your asc config selects. Set ASC_APP_ID=OWNER_APP_ID for the app that owns it (the text error names it), or set ASC_APP_ID= (empty) to use the ID alone."
)

// withAPIOperation adds what `asc api` recorded while it ran to the
// invocation's telemetry facts.
func withAPIOperation(eventContext telemetry.EventContext, operation *shared.APIOperation) telemetry.EventContext {
	if operation.Method == "" {
		return eventContext
	}
	eventContext.APIMethod = operation.Method
	eventContext.APIPath = operation.Path
	eventContext.APIQueryNames = operation.QueryNames
	return eventContext
}

func recoverCIReportFlags(root *ffcli.Command, args []string) {
	if root == nil {
		return
	}
	for index := 0; index < len(args); {
		token := args[index]
		if token == "" {
			index++
			continue
		}
		if token == "--" || findDirectSubcommand(root, token) != nil || !strings.HasPrefix(token, "-") || token == "-" {
			return
		}

		trimmed := ""
		switch {
		case strings.HasPrefix(token, "--") && !strings.HasPrefix(token, "---"):
			trimmed = token[2:]
		case strings.HasPrefix(token, "-") && !strings.HasPrefix(token, "--"):
			trimmed = token[1:]
		default:
			index++
			continue
		}
		name, value, hasInlineValue := strings.Cut(trimmed, "=")
		if name == "report" || name == "report-file" {
			if !hasInlineValue {
				if index+1 >= len(args) {
					return
				}
				index++
				value = args[index]
			}
			if name == "report" {
				shared.SetReportFormat(value)
			} else {
				shared.SetReportFile(value)
			}
			index++
			continue
		}

		if next, consumed := consumeFlagToken(root.FlagSet, token, args, index); consumed {
			if !hasInlineValue {
				if item := root.FlagSet.Lookup(name); item != nil && isBoolFlag(item) && next < len(args) {
					if _, err := strconv.ParseBool(strings.TrimSpace(args[next])); err == nil {
						next++
					}
				}
			}
			index = next
			continue
		}
		index++
		if index < len(args) {
			next := args[index]
			if next != "" && !strings.HasPrefix(next, "-") && findDirectSubcommand(root, next) == nil {
				index++
			}
		}
	}
}

// normalizeSpacedBooleanFlags preserves the CLI's liberal support for both
// `--flag=false` and `--flag false`. The standard flag package stops parsing at
// the value after a bare bool flag, which can otherwise leave later safety
// flags unparsed and make an explicit false behave as true.
//
// Commands with positional payloads retain the standard flag ambiguity for
// compatibility: in `asc snitch --dry-run false`, for example, v3.2.0 treated
// `--dry-run` as true and `false` as the report description. Callers of those
// commands can use `--dry-run=false` when they intend an explicit bool value.
func normalizeSpacedBooleanFlags(root *ffcli.Command, args []string) []string {
	command := root
	commandPath := make([]string, 0, 4)
	if root != nil && root.Name != "" {
		commandPath = append(commandPath, root.Name)
	}
	normalized := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		token := args[index]
		if token == "--" {
			normalized = append(normalized, args[index:]...)
			break
		}
		if !strings.HasPrefix(token, "-") || token == "-" {
			if subcommand := findDirectSubcommand(command, token); subcommand != nil {
				command = subcommand
				commandPath = append(commandPath, subcommand.Name)
				normalized = append(normalized, token)
				continue
			}
			normalized = append(normalized, args[index:]...)
			break
		}

		name := strings.TrimLeft(strings.SplitN(token, "=", 2)[0], "-")
		if command == nil || command.FlagSet == nil || name == "" {
			normalized = append(normalized, token)
			continue
		}
		item := command.FlagSet.Lookup(name)
		if item == nil {
			// Parsing will report the unknown flag. Do not reinterpret anything
			// after the token that stops standard flag parsing.
			normalized = append(normalized, args[index:]...)
			break
		}
		if strings.ContainsRune(token, '=') {
			normalized = append(normalized, token)
			continue
		}

		boolFlag, isBool := item.Value.(interface{ IsBoolFlag() bool })
		if isBool && boolFlag.IsBoolFlag() {
			if commandAcceptsPositionalPayload(commandPath) {
				normalized = append(normalized, token)
				continue
			}
			if index+1 < len(args) {
				next := strings.TrimSpace(args[index+1])
				if value, err := strconv.ParseBool(next); err == nil {
					normalized = append(normalized, token+"="+strconv.FormatBool(value))
					index++
					continue
				}
				if len(command.Subcommands) == 0 && !strings.HasPrefix(next, "-") {
					normalized = append(normalized, token+"="+next)
					index++
					continue
				}
			}
			normalized = append(normalized, token)
			continue
		}

		// A non-bool flag consumes its following value even when that value
		// looks like another flag. Never normalize inside the value.
		normalized = append(normalized, token)
		if index+1 < len(args) {
			index++
			normalized = append(normalized, args[index])
		}
	}
	return normalized
}

// commandAcceptsPositionalPayload lists the commands whose positional strings
// are part of their public contract. A positional value can legitimately be the
// word "true" or "false", so consuming it as a spaced boolean would break the
// standard flag behavior these commands exposed before spaced bool recovery.
func commandAcceptsPositionalPayload(commandPath []string) bool {
	name := strings.Join(commandPath, " ")
	return commandAcceptsOperandsPath(name) || name == "asc snitch"
}

// requestedHelpArgs reports whether the invocation explicitly asked for help with
// any -h or -help spelling accepted by the standard flag package. That package
// raises flag.ErrHelp for an undefined help token, so the token itself is the
// only reliable signal that the operator asked for the help page instead of
// tripping over a usage failure.
func requestedHelpArgs(root *ffcli.Command, args []string) ([]string, bool) {
	command := root
	commandPath := []string{root.Name}
	firstPositional := -1
	var flags, positionals []string
	for i := 0; i < len(args); {
		token := args[i]
		if token == "" {
			i++
			continue
		}
		// Everything after the terminator is positional and never parsed as a
		// help request.
		if token == "--" {
			return args, false
		}
		if firstPositional < 0 {
			if subcommand := findDirectSubcommand(command, token); subcommand != nil {
				command = subcommand
				commandPath = append(commandPath, command.Name)
				i++
				continue
			}
		}
		if isHelpToken(token) {
			if firstPositional < 0 {
				return args, true
			}
			// Standard flag parsing stops at the first positional. Keep literal
			// flag validation before help, and place the payload after it.
			normalized := append([]string(nil), args[:firstPositional]...)
			normalized = append(normalized, flags...)
			normalized = append(normalized, token)
			normalized = append(normalized, positionals...)
			normalized = append(normalized, args[i+1:]...)
			return normalized, true
		}
		next, consumed := consumeFlagToken(command.FlagSet, token, args, i)
		if consumed {
			if firstPositional >= 0 {
				flags = append(flags, args[i:next]...)
			}
			i = next
			continue
		}
		if strings.HasPrefix(token, "-") && token != "-" || !commandAcceptsPositionalPayload(commandPath) {
			return args, false
		}
		if firstPositional < 0 {
			firstPositional = i
		}
		positionals = append(positionals, token)
		i++
	}
	return args, false
}

// markLeadingFlagTerminator preserves a terminator that the flag set would
// otherwise remove before Exec, for the root commands that read flags after
// their positional arguments. A terminator after the first positional is
// already retained because flag parsing stops at that positional.
func markLeadingFlagTerminator(root *ffcli.Command, args []string) []string {
	interspersed := []*ffcli.Command{
		findDirectSubcommand(root, "api"),
		findDirectSubcommand(root, "schema"),
		findDirectSubcommand(root, "search"),
	}
	command := root
	for i := 0; command != nil && i < len(args); {
		token := args[i]
		if token == "--" {
			if i+1 < len(args) {
				if subcommand := findDirectSubcommand(command, args[i+1]); subcommand != nil {
					command = subcommand
					i += 2
					continue
				}
			}
			if !slices.Contains(interspersed, command) {
				return args
			}
			marked := append([]string(nil), args...)
			marked[i] = shared.FlagTerminatorSentinel
			return marked
		}
		if token == "" {
			return args
		}
		if subcommand := findDirectSubcommand(command, token); subcommand != nil {
			command = subcommand
			i++
			continue
		}
		next, consumed := consumeFlagToken(command.FlagSet, token, args, i)
		if !consumed {
			return args
		}
		i = next
	}
	return args
}

func printParseFailure(stderr io.Writer, parseErr error, parseOutput string, flagSet *flag.FlagSet, analysis invocationAnalysis, commandName string) {
	if !analysis.unknownFlag || !isUnknownFlagParseFailure(parseErr, parseOutput) {
		if parseOutput != "" {
			firstLine, _, _ := strings.Cut(strings.TrimSpace(parseOutput), "\n")
			if firstLine != "" {
				fmt.Fprintf(
					stderr,
					"Error: %s\nFor help:\n  %s --help\n",
					shared.SanitizeTerminal(withBoolFlagValueHint(withDurationFlagHint(withDoubleDashFlagName(firstLine), flagSet))),
					commandName,
				)
			}
			return
		}
		fmt.Fprint(stderr, errfmt.FormatStderr(parseErr))
		return
	}

	flagName := strings.SplitN(analysis.unknownToken, "=", 2)[0]
	fmt.Fprintf(stderr, "Unknown flag: %s\n", shared.SanitizeTerminal(flagName))
	firstLine, usage, found := strings.Cut(parseOutput, "\n")
	if found && strings.HasPrefix(firstLine, unknownFlagErrorPrefix) {
		fmt.Fprint(stderr, usage)
		return
	}
	if parseOutput != "" {
		fmt.Fprint(stderr, parseOutput)
	}
}

// parseFailureHelpCommand names the command whose help a parse failure should
// point to. The scoped parse writers record which command's flag set produced
// diagnostics during Parse; when nothing was written there is no diagnostic to
// attribute, so the help target falls back to the deepest command named by the
// invocation.
func parseFailureHelpCommand(root *ffcli.Command, args []string, parseOwner string) string {
	if parseOwner != "" {
		return parseOwner
	}
	return getCommandName(root, args)
}

func isUnknownFlagParseFailure(parseErr error, parseOutput string) bool {
	return strings.HasPrefix(parseErr.Error(), unknownFlagErrorPrefix) || strings.HasPrefix(parseOutput, unknownFlagErrorPrefix)
}

func redirectCommandFlagOutput(command *ffcli.Command, output io.Writer) func() {
	if command == nil || command.FlagSet == nil {
		return func() {}
	}
	original := command.FlagSet.Output()
	command.FlagSet.SetOutput(output)
	return func() { command.FlagSet.SetOutput(original) }
}

func emitImmediateTelemetry(
	args []string,
	root *ffcli.Command,
	versionInfo string,
	eventContext telemetry.EventContext,
) {
	emitTelemetry(getCommandName(root, args), versionInfo, 0, ExitUsage, eventContext)
}

type parseOutputBuffer struct {
	bytes.Buffer
	owner   string
	flagSet *flag.FlagSet
}

type scopedParseWriter struct {
	output  *parseOutputBuffer
	owner   string
	flagSet *flag.FlagSet
}

func (w scopedParseWriter) Write(data []byte) (int, error) {
	if len(data) > 0 {
		w.output.owner = w.owner
		w.output.flagSet = w.flagSet
	}
	return w.output.Write(data)
}

func prepareFlagParsing(command *ffcli.Command, args []string, output *parseOutputBuffer) func() {
	type preparedFlagSet struct {
		flagSet *flag.FlagSet
		output  io.Writer
	}
	prepared := []preparedFlagSet{}
	path := []string{command.Name}

	for command != nil {
		if command.FlagSet == nil {
			command.FlagSet = flag.NewFlagSet(command.Name, flag.ContinueOnError)
		}
		prepared = append(prepared, preparedFlagSet{
			flagSet: command.FlagSet,
			output:  command.FlagSet.Output(),
		})
		command.FlagSet.Init(command.FlagSet.Name(), flag.ContinueOnError)
		command.FlagSet.SetOutput(scopedParseWriter{output: output, owner: strings.Join(path, " "), flagSet: command.FlagSet})

		var next *ffcli.Command
		var remaining []string
		for i := 0; i < len(args); {
			token := args[i]
			if token == "" {
				i++
				continue
			}
			if sub := findDirectSubcommand(command, token); sub != nil {
				next = sub
				path = append(path, sub.Name)
				remaining = args[i+1:]
				break
			}
			nextIndex, consumed := consumeFlagToken(command.FlagSet, token, args, i)
			if consumed {
				i = nextIndex
				continue
			}
			break
		}
		command = next
		args = remaining
	}
	return func() {
		for _, item := range prepared {
			item.flagSet.SetOutput(item.output)
		}
	}
}

func shouldCancelRunContextAfterError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func isVersionOnlyInvocation(args []string) bool {
	if len(args) != 1 {
		return false
	}
	switch strings.TrimSpace(args[0]) {
	case "--version", "--version=true":
		return true
	default:
		return false
	}
}

// getCommandName extracts the full subcommand path from the parsed args.
// args is os.Args[1:] (without program name).
// It finds the first token matching a known subcommand name, then walks the tree.
func getCommandName(root *ffcli.Command, args []string) string {
	current := root
	path := []string{current.Name}

	for i := 0; i < len(args); {
		token := args[i]
		if token == "" {
			i++
			continue
		}

		if sub := findDirectSubcommand(current, token); sub != nil {
			path = append(path, sub.Name)
			current = sub
			i++
			continue
		}

		nextIdx, consumed := consumeFlagToken(current.FlagSet, token, args, i)
		if consumed {
			i = nextIdx
			continue
		}

		// First positional arg that isn't a subcommand ends traversal.
		break
	}

	return strings.Join(path, " ")
}

func findDirectSubcommand(current *ffcli.Command, token string) *ffcli.Command {
	for _, sub := range current.Subcommands {
		if strings.EqualFold(sub.Name, token) {
			return sub
		}
	}
	return nil
}

func consumeFlagToken(fs *flag.FlagSet, token string, args []string, idx int) (int, bool) {
	if fs == nil || token == "" || token == "-" || !strings.HasPrefix(token, "-") {
		return idx, false
	}

	if token == "--" {
		return idx + 1, true
	}

	trimmed := strings.TrimLeft(token, "-")
	if trimmed == "" {
		return idx, false
	}

	name, hasInlineValue := splitFlagToken(trimmed)
	f := fs.Lookup(name)
	if f == nil {
		return idx, false
	}

	if hasInlineValue || isBoolFlag(f) {
		return idx + 1, true
	}
	if idx+1 < len(args) {
		return idx + 2, true
	}
	return idx + 1, true
}

func hasPositionalArgs(fs *flag.FlagSet, args []string) bool {
	for i := 0; i < len(args); {
		token := args[i]
		if token == "" {
			i++
			continue
		}
		if token == "--" {
			return i+1 < len(args)
		}

		nextIdx, consumed := consumeFlagToken(fs, token, args, i)
		if consumed {
			i = nextIdx
			continue
		}

		return true
	}
	return false
}

func splitFlagToken(token string) (name string, hasInlineValue bool) {
	if before, _, ok := strings.Cut(token, "="); ok {
		return before, true
	}
	return token, false
}

func isBoolFlag(f *flag.Flag) bool {
	type boolFlag interface {
		IsBoolFlag() bool
	}
	v, ok := f.Value.(boolFlag)
	return ok && v.IsBoolFlag()
}

func writeUsageJUnitReport(commandName string, usageErr error) error {
	if shared.ReportFormat() != shared.ReportFormatJUnit || shared.ReportFile() == "" {
		return nil
	}
	return writeJUnitReport(commandName, usageErr, 0)
}

func printUsageJUnitReportFailure(stderr io.Writer, commandName, versionInfo string, analysis invocationAnalysis, err error) {
	fmt.Fprintf(stderr, "Error: failed to write JUnit report: %v\n", err)
	emitTelemetry(commandName, versionInfo, 0, ExitError, telemetry.EventContext{
		InvocationShape: analysis.shape,
		ErrorKind:       telemetry.ErrorKindOther,
		FailureStage:    telemetry.FailureStageExecution,
		OutcomeKind:     telemetry.OutcomeInternalError,
		AttemptedChild:  attemptedChildToken(analysis),
	})
}

// writeJUnitReport writes a JUnit XML report if --report junit --report-file is configured.
func writeJUnitReport(commandName string, runErr error, elapsed time.Duration) error {
	reportFile := shared.ReportFile()
	if reportFile == "" {
		return nil
	}

	testCase := shared.JUnitTestCase{
		Name:      commandName,
		Classname: commandName,
		Time:      elapsed,
	}

	if runErr != nil {
		testCase.Failure = "ERROR"
		testCase.Message = runErr.Error()
	}

	report := shared.JUnitReport{
		Tests:     []shared.JUnitTestCase{testCase},
		Timestamp: time.Now(),
		Name:      "asc",
	}

	return report.Write(reportFile)
}

func isScreenshotsValidateIDFlag(flagName string) bool {
	switch flagName {
	case "app", "app-id",
		"version", "version-id", "app-store-version-id",
		"version-localization", "version-localization-id",
		"localization", "localization-id", "app-store-version-localization-id",
		"set-id", "id":
		return true
	default:
		return false
	}
}

func localizationsListUnknownIDHint(root *ffcli.Command, args []string, flagName string) string {
	if flagName == "localization-id" || flagName == "id" {
		locType := localizationsListRequestedType(root, args)
		if normalized, err := shared.NormalizeLocalizationType(locType); err == nil && normalized == shared.LocalizationTypeAppInfo {
			return "Read one app-info localization with asc localizations view --type app-info --id LOCALIZATION_ID. To list app-info localizations, use asc localizations list --type app-info --app APP_ID (optionally with --app-info APP_INFO_ID)."
		}
		if shared.HasFlagValueIndirection(locType) {
			return "Read one localization with asc localizations view --id LOCALIZATION_ID (add --type app-info for app-info localizations). To list localizations, use asc localizations list --app APP_ID (with --version VERSION_ID --paginate for version localizations, or --type app-info for app-info localizations)."
		}
	}
	return "Read one localization with asc localizations view --id LOCALIZATION_ID. To list localizations, use asc localizations list --version VERSION_ID --paginate or asc localizations list --app APP_ID."
}

func localizationsListRequestedType(root *ffcli.Command, args []string) string {
	current := root
	locType := ""
	for i := 0; current != nil && i < len(args); {
		token := args[i]
		if token == "" {
			i++
			continue
		}
		if token == "--" {
			break
		}
		if sub := findDirectSubcommand(current, token); sub != nil {
			current = sub
			i++
			continue
		}
		if isHelpToken(token) {
			i++
			continue
		}
		if hasValidFlagPrefix(token) {
			if next, consumed := consumeFlagToken(current.FlagSet, token, args, i); consumed {
				trimmed := strings.TrimLeft(token, "-")
				name, inlineValue, hasInline := strings.Cut(trimmed, "=")
				if current != root && name == "type" {
					if hasInline {
						locType = inlineValue
					} else if next == i+2 {
						locType = args[i+1]
					}
				}
				i = next
				continue
			}
			trimmed := strings.TrimLeft(token, "-")
			if _, _, hasInline := strings.Cut(trimmed, "="); !hasInline && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i += 2
			} else {
				i++
			}
			continue
		}
		i++
	}
	return strings.TrimSpace(locType)
}

type unknownFlagHintKey struct {
	command string
	flag    string
}

const (
	pricingScheduleManualPrices       = "asc pricing schedule manual-prices"
	pricingScheduleAutomaticPrices    = "asc pricing schedule automatic-prices"
	iapPricingScheduleManualPrices    = "asc iap pricing schedules manual-prices"
	iapPricingScheduleAutomaticPrices = "asc iap pricing schedules automatic-prices"

	appsListLookupHint         = "Look up an app by its numeric ID with asc apps view --id APP_ID. To filter by bundle identifier, use asc apps list --bundle-id BUNDLE_ID."
	offerCodeIDHint            = "Pass --offer-code-id OFFER_CODE_ID. Find offer code IDs for a subscription with asc subscriptions offers offer-codes list --subscription-id SUBSCRIPTION_ID."
	metadataVersionIDHint      = "Pass --version VERSION (the marketing version string matching version/<VERSION> under --dir, for example 1.2.3), not a version ID. Look up versionString with asc versions view --version-id VERSION_ID --output json."
	localizationsUpdateFiles   = "asc localizations update sets fields via flags directly. To upload localization files, use asc localizations upload --version VERSION_ID --path FILE_OR_DIR, or sync canonical metadata files with asc metadata push --app APP_ID --version VERSION --dir ./metadata."
	phasedReleaseVersionIDHint = "Find the App Store version ID with asc versions list --app APP_ID, then run asc versions phased-release view --version-id VERSION_ID."
	xcodeCloudWorkflowsProduct = "List workflows for a product with asc xcode-cloud products workflows --id PRODUCT_ID."
	xcodeCloudBuildRunsProduct = "List runs for a product with asc xcode-cloud products build-runs --id PRODUCT_ID."
	xcodeCloudBuildRunsApp     = "Find a workflow with asc xcode-cloud workflows list --app APP_ID, then run asc xcode-cloud build-runs list --workflow-id WORKFLOW_ID."
	adsFindCampaignHint        = `Filter by campaign in the JSON query passed to --file: {"filters":[{"field":"campaignId","operator":"EQUALS","value":CAMPAIGN_ID}]}.`
	buildsListGroupHint        = "List builds in a beta group with asc testflight groups builds list --group-id GROUP_ID, or view beta groups for a build with asc builds groups list --build-id BUILD_ID."
	rootAppFlagFallbackHint    = "--app is not a global flag. Pass --app APP_ID after the subcommand (for example asc versions list --app APP_ID), or set ASC_APP_ID."

	profilesBundleHint            = "Use asc bundle-ids profiles list --id BUNDLE_ID with the bundle resource ID. Find it with asc bundle-ids list --identifier com.example.app. The --id flag on profiles list takes profile IDs."
	testFlightReviewBuildHint     = "Inspect beta app review submissions for a build with asc testflight review submissions list --build-id BUILD_ID, or run asc builds info --build-id BUILD_ID --include betaAppReviewSubmission."
	reviewAttachmentsVersionHint  = "Pass --review-detail REVIEW_DETAIL_ID. To find it for an App Store version, run asc review details-get --version-id VERSION_ID."
	videoPreviewsVersionHint      = "Pass --version-localization VERSION_LOCALIZATION_ID. Find it with asc localizations list --version VERSION_ID."
	iapPriceScheduleTerritoryHint = "Omit --territory: the price lists have no territory filter. Pass --resolved for the current price per territory."
)

// unknownFlagHints maps a command path and an unknown flag name to the next
// step for that exact misuse.
var unknownFlagHints = map[unknownFlagHintKey]string{
	{"asc api", "X"}:                                                                api.MethodFlagHint,
	{"asc apps view", "version"}:                                                    "To inspect an App Store version, run asc versions view --app APP_ID --version VERSION or asc versions view --version-id VERSION_ID.",
	{"asc video-previews upload", "app"}:                                            "asc video-previews upload targets one version localization. Pass --version-localization VERSION_LOCALIZATION_ID; find it with asc localizations list --app APP_ID --version VERSION.",
	{"asc review submissions-submit", "app"}:                                        "Pass the review submission with --id SUBMISSION_ID. Find it with asc review submissions-list --app APP_ID.",
	{"asc apps app-encryption-declarations list", "app"}:                            "Pass the app with --id APP_ID, or set ASC_APP_ID.",
	{"asc apps list", "app"}:                                                        appsListLookupHint,
	{"asc apps list", "id"}:                                                         appsListLookupHint,
	{"asc apps list", "app-id"}:                                                     appsListLookupHint,
	{"asc builds upload", "timeout"}:                                                "asc builds upload has no --timeout. ASC_UPLOAD_TIMEOUT bounds the file transfer; --wait and --test-notes wait up to 30m, or ASC_TIMEOUT when it is longer. --verify-timeout only watches briefly for post-commit failures. To wait longer for processing, run asc builds wait --app APP_ID --build-number NUMBER --platform PLATFORM --timeout DURATION.",
	{"asc builds wait", "include"}:                                                  "asc builds wait polls for a build to process and has no --include. Inspect related resources afterwards with asc builds info --build-id BUILD_ID --include buildBetaDetail,betaAppReviewSubmission,betaGroups.",
	{"asc review details-for-version", "app"}:                                       "Use asc review details-get --app APP_ID. Add --version-id VERSION_ID for a specific version or --platform PLATFORM to select among multiple platforms.",
	{"asc reviews response view", "review-id"}:                                      "Use asc reviews response for-review --review-id REVIEW_ID to look up a review's response. If you have the response ID, run asc reviews response view --id RESPONSE_ID.",
	{"asc reviews ratings", "territory"}:                                            "Select a storefront with a two-letter country code, for example --country us.",
	{"asc reviews list", "country"}:                                                 "Filter reviews by App Store territory, for example --territory USA.",
	{"asc review submit", "submission"}:                                             "asc review submit creates and submits a version review in one step (--app, --version, --build-id). To submit an existing review submission by ID, run asc review submissions-submit --id SUBMISSION_ID --confirm.",
	{"asc subscriptions versions list", "subscription-group-id"}:                    "Pass --subscription-id SUBSCRIPTION_ID for subscription versions, or run asc subscriptions groups versions list --group-id GROUP_ID for subscription group localizations.",
	{"asc subscriptions review screenshots create", "iap-id"}:                       "Pass --subscription-id SUBSCRIPTION_ID for an auto-renewable subscription screenshot. For an in-app purchase review screenshot, run asc iap review-screenshots create --iap-id IAP_ID --file FILE_PATH.",
	{"asc subscriptions groups versions localizations create", "if-exists"}:         "Omit --if-exists: check existing localizations with asc subscriptions groups versions localizations list --version-id VERSION_ID, and update one with asc subscriptions groups versions localizations update --id LOCALIZATION_ID.",
	{"asc testflight testers view", "include"}:                                      "asc testflight testers view has no --include. Request related resources on asc testflight testers list --app APP_ID --include apps,betaGroups,builds.",
	{"asc testflight groups view", "include"}:                                       "asc testflight groups view has no --include. List related resources with asc testflight groups builds list --group-id GROUP_ID, asc testflight groups testers list --group-id GROUP_ID, or asc testflight groups list --app APP_ID --include app,builds,betaTesters,betaRecruitmentCriteria.",
	{"asc testflight testers builds list", "app"}:                                   "Find a tester ID with asc testflight testers list --app APP_ID, then pass --tester-id TESTER_ID. To list builds for an app, run asc builds list --app APP_ID.",
	{"asc pricing availability create", "availability"}:                             "Pass --available true|false with --territory ID... (or use --all-territories), or update an app's availability with asc pricing availability edit --app APP_ID --territory TERRITORY --available true.",
	{pricingScheduleManualPrices, "app"}:                                            "Run asc pricing schedule view --app APP_ID --output json. Use its data.id in " + pricingScheduleManualPrices + " --schedule SCHEDULE_ID.",
	{pricingScheduleAutomaticPrices, "app"}:                                         "Run asc pricing schedule view --app APP_ID --output json. Use its data.id in " + pricingScheduleAutomaticPrices + " --schedule SCHEDULE_ID.",
	{"asc subscriptions offers offer-codes custom-codes list", "subscription-id"}:   offerCodeIDHint,
	{"asc subscriptions offers offer-codes one-time-codes list", "subscription-id"}: offerCodeIDHint,
	{"asc subscriptions offers offer-codes generate", "subscription-id"}:            offerCodeIDHint,
	{"asc testflight review edit", "feedback-email"}:                                "Beta app feedback email lives on TestFlight app localizations: run asc testflight app-localizations list --app APP_ID, then asc testflight app-localizations update --id LOCALIZATION_ID --feedback-email EMAIL (or asc testflight app-localizations create --app APP_ID --locale en-US --feedback-email EMAIL). Use --contact-email here for the beta review contact.",
	{"asc testflight app-localizations update", "app"}:                              "Find the localization ID with asc testflight app-localizations list --app APP_ID --output json, then pass --id LOCALIZATION_ID (or create one with asc testflight app-localizations create --app APP_ID --locale LOCALE).",
	{"asc categories list", "app"}:                                                  "To list the whole catalog, omit --app. For an app's categories, use asc apps info relationships view --app APP_ID. If multiple records match, select one with --info-id APP_INFO_ID.",
	{"asc categories list", "platform"}:                                             "For a platform-specific catalog, use asc api GET /v1/appCategories --query 'filter[platforms]=IOS' with the desired platform. For the whole catalog, omit --platform.",
	{"asc categories view", "app"}:                                                  "asc categories view inspects a category taxonomy entry by --category-id CATEGORY_ID (from asc categories list). To view or set an app's categories, use asc apps info relationships view --app APP_ID or asc categories set --app APP_ID --primary CATEGORY_ID.",
	{"asc builds groups list", "app"}:                                               "List the app's groups with asc testflight groups list --app APP_ID. For one build, use asc builds groups list --build-id BUILD_ID. Find build IDs with asc builds list --app APP_ID.",
	{"asc builds info", "version-id"}:                                               "Run asc builds info --build-id BUILD_ID (from asc versions view --version-id VERSION_ID --include-build --output json, or asc builds list --app APP_ID --version VERSION --platform PLATFORM).",
	{"asc metadata push", "version-id"}:                                             metadataVersionIDHint,
	{"asc metadata apply", "version-id"}:                                            metadataVersionIDHint,
	{"asc metadata validate", "version-id"}:                                         metadataVersionIDHint,
	{"asc testflight notifications send", "confirm"}:                                "asc testflight notifications send does not accept --confirm; pass --build-id BUILD_ID directly.",
	{"asc localizations update", "file"}:                                            localizationsUpdateFiles,
	{"asc localizations update", "path"}:                                            localizationsUpdateFiles,
	{"asc localizations update", "dir"}:                                             localizationsUpdateFiles,
	{"asc localizations update", "title"}:                                           "Pass --name for app-info localization titles (with --type app-info), or --whats-new / --description for version updates.",
	{"asc localizations update", "release-notes"}:                                   "Pass --whats-new for release notes on version localizations (or --promotional-text for promotional copy).",
	{"asc pricing territories list", "app"}:                                         "Territories are global in App Store Connect; omit --app for asc pricing territories list. For an app's available territories or prices, run asc pricing availability territory-availabilities --app APP_ID, asc pricing current --app APP_ID, or asc pricing price-points --app APP_ID.",
	{"asc pricing availability territory-availabilities", "territory"}:              "Omit --territory: asc pricing availability territory-availabilities lists every territory availability of the app (pass --paginate for all territories).",
	{"asc pricing availability territory-availabilities", "cursor"}:                 "Pass the full links.next URL from the previous page with --next URL, or pass --paginate to fetch all pages automatically.",
	{"asc pricing price-points", "price"}:                                           "Omit --price: asc pricing price-points lists price points by --territory. To view customer prices and tiers, run asc pricing tiers --app APP_ID --territory TERRITORY --output table.",
	{"asc metadata plan", "dry-run"}:                                                "Omit --dry-run: asc metadata plan never writes changes to App Store Connect.",
	{"asc schema", "output"}:                                                        schema.OutputFlagHint,
	{"asc screenshots upload", "set-id"}:                                            "Select the target by localization instead of --set-id: pass --version-localization LOCALIZATION_ID --device-type DEVICE_TYPE, or --app APP_ID --version VERSION --locale LOCALE --device-type DEVICE_TYPE.",
	{"asc versions phased-release", "app"}:                                          phasedReleaseVersionIDHint,
	{"asc versions phased-release view", "app"}:                                     phasedReleaseVersionIDHint,
	{"asc versions phased-release view", "id"}:                                      phasedReleaseVersionIDHint,
	{"asc versions update", "platform"}:                                             "asc versions update selects the target with --version-id VERSION_ID, not --platform (--version sets the new version string). Find VERSION_ID with asc versions list --app APP_ID --platform PLATFORM --output json, then omit --platform.",
	{"asc apps info edit", "privacy-policy-url"}:                                    "Privacy policy URLs belong to app-info localizations, not version localizations. Update them with asc localizations update --type app-info --id LOCALIZATION_ID --privacy-policy-url URL (find IDs with asc localizations list --app APP_ID --type app-info) or asc metadata push.",
	{"asc xcode-cloud workflows", "product-id"}:                                     xcodeCloudWorkflowsProduct,
	{"asc xcode-cloud workflows", "product"}:                                        xcodeCloudWorkflowsProduct,
	{"asc xcode-cloud workflows list", "product-id"}:                                xcodeCloudWorkflowsProduct,
	{"asc xcode-cloud workflows list", "product"}:                                   xcodeCloudWorkflowsProduct,
	{"asc xcode-cloud build-runs", "product-id"}:                                    xcodeCloudBuildRunsProduct,
	{"asc xcode-cloud build-runs", "product"}:                                       xcodeCloudBuildRunsProduct,
	{"asc xcode-cloud build-runs list", "product-id"}:                               xcodeCloudBuildRunsProduct,
	{"asc xcode-cloud build-runs list", "product"}:                                  xcodeCloudBuildRunsProduct,
	{"asc xcode-cloud build-runs", "app"}:                                           xcodeCloudBuildRunsApp,
	{"asc xcode-cloud build-runs list", "app"}:                                      xcodeCloudBuildRunsApp,
	{"asc xcode-cloud workflows view", "include"}:                                   "asc xcode-cloud workflows view has no --include. Inspect the repository with asc xcode-cloud workflows repository --id WORKFLOW_ID, or list runs with asc xcode-cloud build-runs list --workflow-id WORKFLOW_ID.",
	{"asc ads ad-groups find", "campaign"}:                                          adsFindCampaignHint,
	{"asc ads ad-groups find", "campaign-id"}:                                       adsFindCampaignHint,
	{"asc ads targeting-keywords find", "campaign"}:                                 adsFindCampaignHint,
	{"asc ads targeting-keywords find", "campaign-id"}:                              adsFindCampaignHint,
	{"asc ads auth status", "ads-profile"}:                                          "Omit --ads-profile: asc ads auth status lists every stored Apple Ads profile (add --validate to check each one). To check one profile's access, run asc ads auth discover --ads-profile NAME.",
	{"asc versions list", "version-fields"}:                                         `Omit --version-fields to list full versions. To request sparse version fields, use asc api GET /v1/apps/APP_ID/appStoreVersions --query "fields[appStoreVersions]=versionString,appStoreState".`,
	{"asc subscriptions pricing plan-availability show", "plan-type"}:               "Omit --plan-type: show prints every billing plan availability of the subscription. --plan-type selects the plan for asc subscriptions pricing plan-availability set.",
	{"asc screenshots download", "app"}:                                             "App IDs are not version localization IDs. Find data[].id with asc localizations list --app APP_ID --version VERSION --locale LOCALE --output json, then run asc screenshots download --version-localization VERSION_LOCALIZATION_ID --output-dir DIR.",
	{"asc builds list", "group"}:                                                    buildsListGroupHint,
	{"asc builds list", "group-id"}:                                                 buildsListGroupHint,
	{"asc builds groups list", "paginate"}:                                          "asc builds groups list already fetches all required pages; omit --paginate.",
	{"asc pricing availability view", "include"}:                                    "asc pricing availability view has no --include. List territory availabilities with asc pricing availability territory-availabilities --app APP_ID (or --availability AVAILABILITY_ID).",
	{"asc pricing schedule view", "include"}:                                        "asc pricing schedule view has no --include. List prices with asc pricing schedule manual-prices --schedule SCHEDULE_ID or asc pricing schedule automatic-prices --schedule SCHEDULE_ID, using data.id from asc pricing schedule view --app APP_ID --output json. To get included data in one response, use asc api GET /v1/apps/APP_ID/appPriceSchedule --query 'include=baseTerritory,manualPrices,automaticPrices'.",
	{"asc subscriptions pricing availability edit", "all-territories"}:              "asc subscriptions pricing availability edit has no --all-territories. List every territory with asc pricing territories list --paginate --output json, then pass each data[].id, comma-separated: asc subscriptions pricing availability edit --subscription-id SUB_ID --territories TERRITORY_IDS. Add --available-in-new-territories to include territories Apple adds later.",
	{iapPricingScheduleManualPrices, "include"}:                                     priceScheduleIncludeHint(iapPricingScheduleManualPrices),
	{iapPricingScheduleAutomaticPrices, "include"}:                                  priceScheduleIncludeHint(iapPricingScheduleAutomaticPrices),
	{pricingScheduleManualPrices, "include"}:                                        priceScheduleIncludeHint(pricingScheduleManualPrices),
	{pricingScheduleAutomaticPrices, "include"}:                                     priceScheduleIncludeHint(pricingScheduleAutomaticPrices),
	{"asc", "app"}:                                        rootAppFlagFallbackHint,
	{"asc", "app-id"}:                                     rootAppFlagFallbackHint,
	{"asc", "team-id"}:                                    "--team-id is not a global flag. Pass --team-id after a supporting subcommand (such as asc publish appstore, asc xcode export, asc cloudkit containers list --team-id TEAM_ID, or asc ads auth login), or select an API key profile with --profile=NAME.",
	{"asc apps list", "fields"}:                           `Omit --fields to list full apps. To request sparse app fields, use asc api GET /v1/apps --query "fields[apps]=name,bundleId".`,
	{"asc apps info list", "paginate"}:                    "asc apps info list makes a single request and has no --paginate; omit --paginate for the first page, or fetch all pages with asc api GET /v1/apps/APP_ID/appInfos --paginate.",
	{"asc localizations create", "type"}:                  "asc localizations create creates App Store version localizations (--version VERSION_ID, or --app APP_ID --version VERSION). Create a new app-info locale with asc apps rename --app APP_ID --locale LOCALE --name TITLE (or sync files with asc metadata push), or update an existing app-info locale with asc localizations update --type app-info --app APP_ID --locale LOCALE --subtitle SUBTITLE.",
	{"asc localizations screenshot-sets view", "include"}: "asc localizations screenshot-sets view has no --include. Request included screenshots with asc localizations screenshot-sets list --localization-id LOCALIZATION_ID --include appScreenshots, or fetch one set with asc api GET /v1/appScreenshotSets/SCREENSHOT_SET_ID --query \"include=appScreenshots\".",

	{"asc subscriptions grace-periods view", "app"}:                        "Use asc apps subscription-grace-period view --app APP_ID. asc subscriptions grace-periods view reads one grace period by its own ID.",
	{"asc iap versions list", "app"}:                                       "Pass --iap-id IAP_ID. Find in-app purchase IDs with asc iap list --app APP_ID.",
	{"asc iap versions localizations create", "iap-id"}:                    "Pass --version-id IAP_VERSION_ID. Find the versions of an in-app purchase with asc iap versions list --iap-id IAP_ID.",
	{"asc subscriptions versions localizations create", "subscription-id"}: "Pass --version-id SUBSCRIPTION_VERSION_ID. Find the versions of a subscription with asc subscriptions versions list --subscription-id SUBSCRIPTION_ID.",
	{"asc localizations view", "app"}:                                      "Pass --id LOCALIZATION_ID. Find localization IDs with asc localizations list --app APP_ID --version VERSION, or for app info localizations with asc localizations list --app APP_ID --type app-info; view those with --type app-info --id LOCALIZATION_ID.",
	{"asc localizations screenshot-sets list", "app"}:                      "Pass --localization-id LOCALIZATION_ID. Find localization IDs with asc localizations list --app APP_ID --version VERSION.",
	{"asc video-previews list", "version"}:                                 videoPreviewsVersionHint,
	{"asc video-previews list", "version-id"}:                              videoPreviewsVersionHint,
	{"asc screenshots download", "device-type"}:                            "Omit --device-type: with --version-localization, asc screenshots download saves the screenshots of every device type. To download one screenshot, pass --id SCREENSHOT_ID --output PATH.",
	{"asc game-center details view", "app"}:                                "Use asc game-center details list --app APP_ID. asc game-center details view reads one detail by --id DETAIL_ID.",
	{"asc game-center achievements list", "v2"}:                            "Use asc game-center achievements v2 list --app APP_ID.",
	{"asc game-center leaderboards list", "v2"}:                            "Use asc game-center leaderboards v2 list --app APP_ID.",
	{"asc testflight groups testers list", "app"}:                          "Pass --group-id GROUP_ID. Find group IDs with asc testflight groups list --app APP_ID. To list all testers of an app, run asc testflight testers list --app APP_ID --paginate.",
	{"asc testflight review view", "build"}:                                testFlightReviewBuildHint,
	{"asc testflight review view", "build-id"}:                             testFlightReviewBuildHint,
	{"asc testflight feedback list", "build-number"}:                       "Pass --build-id BUILD_ID. Find the build ID with asc builds info --app APP_ID --build-number NUMBER --platform PLATFORM.",
	{"asc review submissions-get", "app"}:                                  "Pass --id SUBMISSION_ID. Find review submissions with asc review submissions-list --app APP_ID.",
	{"asc review attachments-list", "version-id"}:                          reviewAttachmentsVersionHint,
	{"asc review attachments-upload", "version-id"}:                        reviewAttachmentsVersionHint,
	{"asc review items add", "confirm"}:                                    "Omit --confirm: adding an item does not submit it. To submit, run asc review submissions-submit --id SUBMISSION_ID --confirm.",
	{"asc profiles list", "bundle"}:                                        profilesBundleHint,
	{"asc profiles list", "bundle-id"}:                                     profilesBundleHint,
	{"asc analytics instances view", "report-id"}:                          "Pass --instance-id INSTANCE_ID. Find the instances of a report with asc analytics instances list --report-id REPORT_ID.",
	{"asc web business dsa status", "app"}:                                 "Omit --app: the Digital Services Act status belongs to the account, not to one app.",
	{"asc web analytics product-pages experiments results", "app"}:         "Pass --experiment EXPERIMENT_ID. Find experiments with asc web analytics product-pages experiments list --app APP_ID.",
	{"asc ads apps eligibility find", "app"}:                               `Filter by app in the JSON query passed to --file: {"filters":[{"field":"adamId","operator":"EQUALS","value":APP_ID}]}.`,
	{"asc asset-library placements list", "app"}:                           "Placements belong to a localization or an asset, not to an app. Find localization IDs with asc localizations list --app APP_ID --version VERSION, then pass --version-localization-id LOCALIZATION_ID.",
	{"asc asset-library placements list", "localization-id"}:               "Name the kind of localization: --version-localization-id, --custom-page-localization-id, --event-localization-id, or --treatment-localization-id.",
	{iapPricingScheduleManualPrices, "territory"}:                          iapPriceScheduleTerritoryHint,
	{iapPricingScheduleAutomaticPrices, "territory"}:                       iapPriceScheduleTerritoryHint,
	{"asc api", "method"}:                                                  "Pass the method as the first argument, for example asc api GET /v1/apps.",
}

func targetedUnknownFlagHint(commandName, flagName string) string {
	if path, ok := strings.CutPrefix(commandName, "asc ads "); ok {
		if flagName == "id" && strings.HasSuffix(path, " view") {
			if spec, found := appleads.PlatformEndpointByCommandPath(strings.Fields(path)...); found && len(spec.PathParams) == 1 {
				return "Pass the resource ID with --" + spec.PathParams[0].Flag + "."
			}
		}
		if strings.HasPrefix(path, "reports apps ") {
			switch flagName {
			case "campaign", "campaign-id":
				return "Put campaignId in the filters array of the JSON report passed to --file. See " + commandName + " --help."
			case "start", "start-date", "end", "end-date":
				return "Set timeRange.start and timeRange.end in the JSON report passed to --file. See " + commandName + " --help."
			}
		}
	}
	if hint, ok := unknownFlagHints[unknownFlagHintKey{commandName, flagName}]; ok {
		return hint
	}
	if flagName == "app-id" {
		return unknownFlagHints[unknownFlagHintKey{commandName, "app"}]
	}
	if (flagName == "key-id" || flagName == "issuer-id" || flagName == "private-key") && !hasOwnCredentialFlags(commandName) {
		return "App Store Connect API key credentials are not command flags. Store the key once with " + auth.LoginCommandExample + ", or set ASC_KEY_ID, ASC_ISSUER_ID and ASC_PRIVATE_KEY_PATH for one run."
	}
	return ""
}

// rootAppFlagHint names the command form for an --app passed before the
// subcommand when that subcommand takes --app, and returns fallback otherwise.
// The command path comes from the command tree, so the text may name it; the
// JSON hint keeps fallback's placeholder example.
func rootAppFlagHint(rootFor func([]string) *ffcli.Command, args []string, fallback string) string {
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		name, _, inline := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		if hasValidFlagPrefix(args[i]) && (name == "app" || name == "app-id") {
			if !inline {
				i++
			}
			continue
		}
		rest = append(rest, args[i])
	}
	// The parsed root holds the command the --app value looked like, so
	// build one for the remaining arguments.
	root := rootFor(rest)
	commandName := getCommandName(root, rest)
	command := resolveCommandPath(root, strings.Fields(commandName)[1:])
	if command == nil || command.Exec == nil || command.FlagSet == nil || command.FlagSet.Lookup("app") == nil {
		return fallback
	}
	return "--app is not a global flag. Pass it after the subcommand: " + commandName + " --app APP_ID, or set ASC_APP_ID."
}

// hasOwnCredentialFlags reports whether a command family takes credentials of
// another service as flags, so a misplaced credential flag there is not an
// App Store Connect API key.
func hasOwnCredentialFlags(commandName string) bool {
	for _, family := range []string{"asc ads", "asc storekit", "asc cloudkit", "asc web", "asc signing", "asc certificates", "asc alternative-distribution"} {
		if commandName == family || strings.HasPrefix(commandName, family+" ") {
			return true
		}
	}
	return false
}

func priceScheduleIncludeHint(commandName string) string {
	resource := "appPriceSchedules"
	includeValues := "appPricePoint,territory"
	if strings.HasPrefix(commandName, "asc iap ") {
		resource = "inAppPurchasePriceSchedules"
		includeValues = "inAppPurchasePricePoint,territory"
	}
	endpoint := "manualPrices"
	if strings.HasSuffix(commandName, "automatic-prices") {
		endpoint = "automaticPrices"
	}
	return fmt.Sprintf("%s has no --include. Pass --resolved for effective territory prices, or use asc api GET /v1/%s/SCHEDULE_ID/%s --query 'include=%s'.", commandName, resource, endpoint, includeValues)
}
