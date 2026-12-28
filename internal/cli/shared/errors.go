package shared

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/diagnosticoutput"
)

// ReportedError marks an error whose result the command already reported,
// usually as structured output on stdout. The root still prints one stderr
// error line unless the error is also marked as printed to stderr.
type ReportedError interface {
	error
	Reported() bool
}

// ReportedUsageError marks an already-printed usage failure without wrapping
// flag.ErrHelp. This lets commands provide concise corrective guidance while
// preserving usage exit and telemetry semantics without triggering full help.
type ReportedUsageError interface {
	ReportedError
	UsageErrorKind() UsageErrorKind
}

// ValidationFailure marks an error as a command/domain validation result rather
// than a generic runtime failure. It intentionally carries no command-specific
// value so telemetry can classify the stage without increasing cardinality.
type ValidationFailure interface {
	error
	ValidationFailure() bool
}

// processExitCoder is deliberately private so ordinary errors with an
// ExitCode method, including os/exec.ExitError, cannot opt into raw root-process
// exit propagation by structural accident.
type processExitCoder interface {
	error
	ascProcessExitCode() int
	isASCProcessExit()
}

type reportedError struct {
	err error
}

type reportedUsageError struct {
	kind    UsageErrorKind
	message string
}

type validationError struct {
	err error
}

type BatchWriteError struct {
	summary string
	cause   error
}

func NewBatchWriteError(summary string, cause error) error {
	return &BatchWriteError{summary: summary, cause: cause}
}

func (e *BatchWriteError) Error() string { return e.summary }
func (e *BatchWriteError) Unwrap() error { return e.cause }

type PartialFailureError struct {
	summary string
	cause   error
}

func NewPartialFailureError(summary string, cause error) error {
	return &PartialFailureError{summary: summary, cause: cause}
}

func (e *PartialFailureError) Error() string { return e.summary }
func (e *PartialFailureError) Unwrap() error { return e.cause }

type errorWithCause struct {
	err   error
	cause error
}

type UsageErrorKind string

const (
	UsageErrorMissingRequired UsageErrorKind = "missing_required"
	UsageErrorInvalidValue    UsageErrorKind = "invalid_value"
	UsageErrorOther           UsageErrorKind = "other"
)

type classifiedUsageError struct {
	kind    UsageErrorKind
	message string
}

type processExitError struct {
	code  int
	cause error
}

func (e processExitError) Error() string {
	return fmt.Sprintf("child command exited with status %d", e.code)
}
func (e processExitError) Unwrap() error           { return e.cause }
func (e processExitError) Reported() bool          { return true }
func (e processExitError) ascProcessExitCode() int { return e.code }
func (e processExitError) isASCProcessExit()       {}
func (e processExitError) isLocalProcessFailure()  {}
func (e processExitError) printedToStderr()        {}

// NewProcessExitError preserves a child process exit code without duplicating
// the child's stderr through the root error renderer.
func NewProcessExitError(code int) error {
	return NewProcessExitErrorWithCause(code, nil)
}

// NewProcessExitErrorWithCause preserves a local child exit status while
// retaining the typed child failure for errors.Is/errors.As and telemetry.
func NewProcessExitErrorWithCause(code int, cause error) error {
	if code <= 0 || code > 255 {
		code = 1
	}
	return processExitError{code: code, cause: cause}
}

// ProcessExitCode reports an exact child-process exit code only for errors
// created by NewProcessExitError. The private marker prevents collisions with
// ordinary command execution errors elsewhere in asc.
func ProcessExitCode(err error) (int, bool) {
	var exitErr processExitCoder
	if !errors.As(err, &exitErr) {
		return 0, false
	}
	return exitErr.ascProcessExitCode(), true
}

// IsLocalProcessFailure reports whether err contains a process-exit marker
// created by this package. The private marker prevents arbitrary errors from
// being mistaken for local child failures.
func IsLocalProcessFailure(err error) bool {
	var marker interface{ isLocalProcessFailure() }
	return errors.As(err, &marker)
}

func (e classifiedUsageError) Error() string {
	if e.message == "" {
		return flag.ErrHelp.Error()
	}
	return e.message
}
func (e classifiedUsageError) Unwrap() error { return flag.ErrHelp }
func (e classifiedUsageError) UsageErrorKind() UsageErrorKind {
	return e.kind
}

func (e reportedUsageError) Error() string    { return e.message }
func (e reportedUsageError) Reported() bool   { return true }
func (e reportedUsageError) printedToStderr() {}
func (e reportedUsageError) UsageErrorKind() UsageErrorKind {
	return e.kind
}

func (e reportedError) Error() string {
	return e.err.Error()
}

func (e reportedError) Unwrap() error {
	return e.err
}

func (e reportedError) Reported() bool {
	return true
}

type stderrReportedError struct {
	reportedError
}

func (e stderrReportedError) printedToStderr() {}

func (e validationError) Error() string {
	return e.err.Error()
}

func (e validationError) Unwrap() error {
	return e.err
}

func (e validationError) ValidationFailure() bool {
	return true
}

func (e errorWithCause) Error() string {
	return e.err.Error()
}

func (e errorWithCause) Unwrap() []error {
	return []error{e.err, e.cause}
}

// NewReportedError wraps an error whose result the command already printed
// to stdout. The root prints err once to stderr as an "Error:" line.
func NewReportedError(err error) error {
	if err == nil {
		return nil
	}
	return reportedError{err: err}
}

// NewStderrReportedError wraps an error the command already printed to
// stderr, so the root prints nothing more for it.
func NewStderrReportedError(err error) error {
	if err == nil {
		return nil
	}
	return stderrReportedError{reportedError{err: err}}
}

// IsPrintedToStderr reports whether err carries a marker for a failure that
// was already written to stderr by the command or a child process.
func IsPrintedToStderr(err error) bool {
	var printed interface{ printedToStderr() }
	return errors.As(err, &printed)
}

// NewReportedUsageError classifies an already-printed usage failure without
// wrapping flag.ErrHelp, which would cause ffcli to print the command's full
// usage page. The returned error maps to usage exit code 2.
func NewReportedUsageError(kind UsageErrorKind, message string) error {
	trimmed := strings.TrimSpace(message)
	if kind != UsageErrorMissingRequired && kind != UsageErrorInvalidValue {
		kind = UsageErrorOther
	}
	return reportedUsageError{kind: kind, message: trimmed}
}

// IsReportedUsageError reports whether err is an already-printed usage
// failure that must not trigger ffcli's full help renderer.
func IsReportedUsageError(err error) bool {
	var reportedUsage ReportedUsageError
	return errors.As(err, &reportedUsage)
}

// ErrPending marks a bounded wait that stopped before its target reached a
// terminal state, after the command reported the pending state itself. Commands
// return it only when the caller opted in to a pending outcome, and it maps to
// the dedicated pending exit code instead of a failure.
var ErrPending = errors.New("still pending")

type pendingError struct {
	message string
}

func (e pendingError) Error() string        { return e.message }
func (e pendingError) Is(target error) bool { return target == ErrPending }
func (e pendingError) Reported() bool       { return true }
func (e pendingError) printedToStderr()     {}
func (e pendingError) Diagnostic() Diagnostic {
	return Diagnostic{Code: DiagnosticStateNotReady}
}

// NewPendingError returns an already-reported ErrPending outcome. The root
// renderer prints nothing for it; the command must have written its pending
// result and any stderr notice before returning it.
func NewPendingError(message string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		message = ErrPending.Error()
	}
	return pendingError{message: message}
}

// NewValidationError wraps an error that represents local/domain validation.
func NewValidationError(err error) error {
	if err == nil {
		return nil
	}
	return validationError{err: err}
}

// NewValidationReportedError wraps an already printed validation result.
func NewValidationReportedError(err error) error {
	if err == nil {
		return nil
	}
	return NewReportedError(NewValidationError(err))
}

// NewNotConfiguredReportedError classifies an already-printed expected
// negative for a resource that has not been configured yet, such as an app
// without an availability record. It maps to the validation exit code and the
// state_not_ready diagnostic instead of a not-found API failure. jsonHint is
// the next step the command printed to stderr, rewritten with placeholders
// instead of invocation values, for the JSON error envelope.
func NewNotConfiguredReportedError(err error, jsonHint JSONHint) error {
	if err == nil {
		return nil
	}
	return WithJSONRecoveryHint(WithDiagnostic(NewStderrReportedError(NewValidationError(err)), DiagnosticStateNotReady, ""), jsonHint)
}

// NewErrorWithCause preserves err's rendered message and classification while
// retaining an additional cause for errors.Is/errors.As and telemetry.
func NewErrorWithCause(err, cause error) error {
	if err == nil {
		return cause
	}
	if cause == nil {
		return err
	}
	return errorWithCause{err: err, cause: cause}
}

// HintedError carries a next step that the root error renderer prints on its
// own line after the message.
type HintedError struct {
	Err  error
	Hint string
}

func (e *HintedError) Error() string { return e.Err.Error() }

func (e *HintedError) Unwrap() error { return e.Err }

// KeepReadOnlyRefusal returns kept, or err when kept is nil and err is a
// read-only refusal. Batch commands that summarize per-item failures pass the
// result to NewErrorWithCause so the summary keeps the read-only exit code.
func KeepReadOnlyRefusal(kept, err error) error {
	if kept == nil && errors.Is(err, readonly.ErrRefused) {
		return err
	}
	return kept
}

func IsValidationError(err error) bool {
	var validationErr ValidationFailure
	return errors.As(err, &validationErr) && validationErr.ValidationFailure()
}

// UsageError prints a CLI validation error and returns flag.ErrHelp so callers
// map the failure to usage exit code semantics. Its kind is UsageErrorOther:
// use InvalidUsageError for a value the command rejects and MissingUsageError
// for input the command needs, or UsageErr for an error value, whose type
// gives the kind.
func UsageError(message string) error {
	return usageErrorTo(diagnosticoutput.Writer(os.Stderr), message)
}

func usageErrorTo(stderr io.Writer, message string) error {
	return usageErrorKindTo(stderr, UsageErrorOther, message)
}

// InvalidUsageError is UsageError for a value the command rejects.
func InvalidUsageError(message string) error {
	return invalidUsageErrorTo(diagnosticoutput.Writer(os.Stderr), message)
}

// InvalidUsageErrorf is InvalidUsageError with a formatted message.
func InvalidUsageErrorf(format string, args ...any) error {
	return InvalidUsageError(fmt.Sprintf(format, args...))
}

func invalidUsageErrorTo(stderr io.Writer, message string) error {
	return usageErrorKindTo(stderr, UsageErrorInvalidValue, message)
}

func invalidUsageErrorfTo(stderr io.Writer, format string, args ...any) error {
	return invalidUsageErrorTo(stderr, fmt.Sprintf(format, args...))
}

// MissingUsageError is UsageError for input the command needs and did not
// get.
func MissingUsageError(message string) error {
	return missingUsageErrorTo(diagnosticoutput.Writer(os.Stderr), message)
}

// MissingUsageErrorf is MissingUsageError with a formatted message.
func MissingUsageErrorf(format string, args ...any) error {
	return MissingUsageError(fmt.Sprintf(format, args...))
}

func missingUsageErrorTo(stderr io.Writer, message string) error {
	return usageErrorKindTo(stderr, UsageErrorMissingRequired, message)
}

func missingUsageErrorfTo(stderr io.Writer, format string, args ...any) error {
	return missingUsageErrorTo(stderr, fmt.Sprintf(format, args...))
}

// usageErrorKindTo writes the "Error:" line and returns a usage error of kind.
func usageErrorKindTo(stderr io.Writer, kind UsageErrorKind, message string) error {
	trimmed := strings.TrimSpace(SanitizeTerminal(message))
	if trimmed != "" {
		fmt.Fprintf(stderr, "Error: %s\n", trimmed)
	}
	return classifiedUsageError{kind: kind, message: trimmed}
}

// InvalidFlagValueError reports a flag value outside the values the flag
// accepts. The normalizers that know a flag's allowed values return it so the
// usage error built from it can name the flag and those values for JSON
// callers without parsing the message.
type InvalidFlagValueError struct {
	Flag    string
	Allowed []string
	// List marks a comma-separated flag, so the hint asks for a list.
	List bool
	// Message replaces the default "<flag> must be one of: ..." text.
	Message string
	// Hint is source-defined guidance appended to the JSON hint.
	Hint JSONHint
}

func (e *InvalidFlagValueError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("%s must be one of: %s", e.Flag, strings.Join(e.Allowed, ", "))
}

func (e *InvalidFlagValueError) recoveryHint() JSONHint {
	if len(e.Allowed) == 0 {
		return JSONHint("Check the value of "+e.Flag+". ") + e.Hint
	}
	hint := JSONHint(fmt.Sprintf("%s must be one of: %s.", e.Flag, strings.Join(e.Allowed, ", ")))
	if e.List {
		hint = JSONHint(fmt.Sprintf("Pass a comma-separated %s list from: %s.", e.Flag, strings.Join(e.Allowed, ", ")))
	}
	if e.Hint != "" {
		hint += " " + e.Hint
	}
	return hint
}

// TerritoryFlagError names the flag whose value ascterritory rejected, for
// people in the message and for JSON callers in the diagnostic.
func TerritoryFlagError(flagName string, err error) error {
	if err == nil || errors.Is(err, inputerror.ErrRequired) {
		return err
	}
	return &InvalidFlagValueError{
		Flag:    flagName,
		Message: flagName + ": " + err.Error(),
		Hint:    "Use a three-letter territory ID such as USA, a two-letter code such as US, or the exact English country name. List territories with asc pricing territories list --paginate.",
	}
}

// MissingFlagError reports that a required flag was not given. Validators
// return it where they find the flag missing, so every layer that reports the
// error keeps the flag for JSON callers without parsing the message. Packages
// below the CLI that cannot import shared report the same thing with their own
// error type that has a MissingFlag method.
type MissingFlagError struct {
	Flag string
	// Message replaces the default "<flag> is required" text.
	Message string
}

func (e *MissingFlagError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return e.Flag + " is required"
}

// MissingFlag returns the flag that was not given.
func (e *MissingFlagError) MissingFlag() string { return e.Flag }

// UsageErr is UsageError for an error value. It prints err's text the same
// way, and when err carries an *InvalidFlagValueError it reports invalid_input
// on that flag with a JSON hint built from the flag's allowed values. Any
// other diagnostic err carries, such as a missing flag, is kept. A canceled
// command is not a usage error, so its error is returned as it is.
func UsageErr(err error) error {
	return usageErrTo(diagnosticoutput.Writer(os.Stderr), err.Error(), err)
}

func usageErrTo(stderr io.Writer, message string, err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	return withDiagnosticOf(usageErrorKindTo(stderr, usageKindOf(err), message), err)
}

// UsageErrorf formats and returns a usage-class validation error.
func UsageErrorf(format string, args ...any) error {
	return UsageError(fmt.Sprintf(format, args...))
}

func usageErrorfTo(stderr io.Writer, format string, args ...any) error {
	return usageErrorTo(stderr, fmt.Sprintf(format, args...))
}

// MissingRequiredUsageError classifies a required-input failure after the
// command has already written its diagnostic to stderr.
func MissingRequiredUsageError(parameters ...string) error {
	parameter := ""
	if len(parameters) > 0 {
		parameter = strings.TrimSpace(parameters[0])
	}
	return WithDiagnostic(
		classifiedUsageError{kind: UsageErrorMissingRequired, message: parameter},
		DiagnosticRequiredInputMissing,
		parameter,
	)
}

// RequiredFlag reports a missing required flag: it prints
// "Error: <name> is required" to stderr and returns
// MissingRequiredUsageError(name).
func RequiredFlag(name string) error {
	return requiredFlagTo(diagnosticoutput.Writer(os.Stderr), name)
}

func requiredFlagTo(stderr io.Writer, name string) error {
	fmt.Fprintln(stderr, "Error: "+name+" is required")
	return MissingRequiredUsageError(name)
}

// RequiredFlagError reports a missing required flag whose message adds a
// command prefix or a note, such as "--app is required (or set ASC_APP_ID)":
// it prints "Error: <message>" to stderr and returns a usage error typed as
// required_input_missing for name.
func RequiredFlagError(name, message string) error {
	return requiredFlagErrorTo(diagnosticoutput.Writer(os.Stderr), name, message)
}

func requiredFlagErrorTo(stderr io.Writer, name, message string) error {
	trimmed := strings.TrimSpace(SanitizeTerminal(message))
	fmt.Fprintf(stderr, "Error: %s\n", trimmed)
	return WithDiagnostic(
		classifiedUsageError{kind: UsageErrorMissingRequired, message: trimmed},
		DiagnosticRequiredInputMissing,
		name,
	)
}

// HelpErrorFor returns flag.ErrHelp carrying err's diagnostic, for a command
// that has already printed err and shows its usage page after it.
func HelpErrorFor(err error) error {
	return withDiagnosticOf(flag.ErrHelp, err)
}

// withDiagnosticOf returns target carrying source's diagnostic, if any. An
// *InvalidFlagValueError in source reports invalid_input on its flag with a
// JSON hint built from the flag's allowed values.
func withDiagnosticOf(target, source error) error {
	if invalid, ok := errors.AsType[*InvalidFlagValueError](source); ok {
		return WithDiagnostic(WithJSONRecoveryHint(target, invalid.recoveryHint()), DiagnosticInvalidInput, invalid.Flag)
	}
	if diagnostic, ok := DiagnosticFromError(source); ok {
		return WithDiagnostic(target, diagnostic.Code, diagnostic.Parameter)
	}
	return target
}

// InvalidValueUsageError classifies an invalid or conflicting input after the
// command has already written its diagnostic to stderr. It preserves the
// flag.ErrHelp contract so ffcli continues to render the command usage page.
func InvalidValueUsageError(parameters ...string) error {
	parameter := ""
	if len(parameters) > 0 {
		parameter = strings.TrimSpace(parameters[0])
	}
	return WithDiagnostic(
		classifiedUsageError{kind: UsageErrorInvalidValue},
		DiagnosticInvalidInput,
		parameter,
	)
}

// reportedUsageErrHelp preserves the flag.ErrHelp usage contract for a
// validation failure whose message has already been written to stderr, while
// forwarding any structured diagnostic the validator attached so telemetry
// keeps the failing parameter.
func reportedUsageErrHelp(err error) error {
	diagnostic, ok := DiagnosticFromError(err)
	if !ok {
		return flag.ErrHelp
	}
	return WithDiagnostic(flag.ErrHelp, diagnostic.Code, diagnostic.Parameter)
}

func ClassifyUsageError(err error) UsageErrorKind {
	var classified interface{ UsageErrorKind() UsageErrorKind }
	if errors.As(err, &classified) {
		return classified.UsageErrorKind()
	}
	return ""
}

// AppRequiredHint names where to find the app ID a command needs.
const AppRequiredHint = "Find the app's ID with `asc apps list` and pass it with --app."

// AppRequiredRecoveryHint returns AppRequiredHint for a usage error that
// reports a missing --app, and "" for any other error.
func AppRequiredRecoveryHint(err error) string {
	if diagnostic, ok := DiagnosticFromError(err); ok && diagnostic.Code == DiagnosticRequiredInputMissing && diagnostic.Parameter == "--app" {
		return AppRequiredHint
	}
	return ""
}

// usageKindOf returns the usage error kind for err, which a command rejected
// as input: missing when err's type says the input was not supplied (a
// missing flag, a required-input diagnostic, or inputerror.ErrRequired),
// other for flag syntax the parser could not apply, the kind of a usage error
// it wraps, and otherwise an invalid value.
func usageKindOf(err error) UsageErrorKind {
	if _, ok := errors.AsType[*InvalidFlagValueError](err); ok {
		return UsageErrorInvalidValue
	}
	if _, ok := errors.AsType[FlagSyntaxError](err); ok {
		return UsageErrorOther
	}
	if _, ok := errors.AsType[*MissingFlagError](err); ok {
		return UsageErrorMissingRequired
	}
	if kind := ClassifyUsageError(err); kind != "" {
		return kind
	}
	if diagnostic, ok := DiagnosticFromError(err); ok && diagnostic.Code.ErrorType() == DiagnosticRequiredInputMissing {
		return UsageErrorMissingRequired
	}
	if errors.Is(err, inputerror.ErrRequired) {
		return UsageErrorMissingRequired
	}
	return UsageErrorInvalidValue
}
