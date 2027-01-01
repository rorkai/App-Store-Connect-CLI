package shared

import (
	"errors"
	"flag"
	"io"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

const (
	indirectEnvPrefix    = "@env:"
	indirectFilePrefix   = "@file:"
	indirectEscapePrefix = "@@"

	// MaxIndirectFileValueSize bounds a flag value read through @file:PATH.
	// Flag values are release notes, JSON bodies, or secrets, never bulk
	// artifacts, so a bounded read keeps a mistaken path from loading a
	// large file into memory.
	MaxIndirectFileValueSize = 1 << 20
)

// HasFlagValueIndirection reports whether value carries one of the
// indirection prefixes, so callers that must not read the environment or the
// filesystem (help rendering) can recognize such a value without resolving it.
func HasFlagValueIndirection(value string) bool {
	return strings.HasPrefix(value, indirectEnvPrefix) ||
		strings.HasPrefix(value, indirectFilePrefix) ||
		strings.HasPrefix(value, indirectEscapePrefix)
}

// EscapeFlagValue returns the flag argument that resolves to the literal value:
// text the flag would read as indirect gets the `@@` escape.
func EscapeFlagValue(value string) string {
	if HasFlagValueIndirection(value) {
		return "@" + value
	}
	return value
}

// ShellQuoteFlagValue is ShellQuote for a literal value that a printed command
// passes to a flag, escaped as EscapeFlagValue does.
func ShellQuoteFlagValue(value string) (string, bool) {
	return ShellQuote(EscapeFlagValue(value))
}

// ShellQuoteFlagValueOr is ShellQuoteFlagValue with placeholder, such as
// EMAIL, for a value that no quoting makes safe in every shell. Use it only
// where running the command with the placeholder changes nothing.
func ShellQuoteFlagValueOr(value, placeholder string) string {
	if quoted, ok := ShellQuoteFlagValue(value); ok {
		return quoted
	}
	return placeholder
}

// ResolveFlagValueIndirection expands the value-indirection prefixes shared by
// every value-taking flag: `@env:NAME` resolves to that environment variable,
// read through d, `@file:PATH` resolves to that file's contents with one
// trailing line ending removed, and a leading `@@` escapes a literal `@`. Any
// other value, including values that merely start with `@`, is returned
// unchanged. flagName is the bare flag name used in diagnostics.
func (d *Deps) ResolveFlagValueIndirection(flagName, value string) (string, error) {
	switch {
	case strings.HasPrefix(value, indirectEscapePrefix):
		return value[1:], nil
	case strings.HasPrefix(value, indirectEnvPrefix):
		return resolveIndirectEnvValue(d.lookupEnv, flagName, value[len(indirectEnvPrefix):])
	case strings.HasPrefix(value, indirectFilePrefix):
		return resolveIndirectFileValue(flagName, value[len(indirectFilePrefix):])
	default:
		return value, nil
	}
}

// ResolveFlagValue resolves the text typed for a flag. It refuses a variable or
// file that itself holds only a reference, which would be sent as that text;
// `@@` passes such text on purpose.
func (d *Deps) ResolveFlagValue(flagName, typed string) (string, error) {
	value, err := d.ResolveFlagValueIndirection(flagName, typed)
	if err == nil && validation.IsValueReference(value) && !strings.HasPrefix(typed, indirectEscapePrefix) {
		return "", indirectValueUsageError(flagName, "resolves to the text of an @env: or @file: reference, not to the value it stands for; pass that reference to the flag directly")
	}
	return value, err
}

// RejectUnreadFlagReferences refuses a set flag that still holds a reference.
// Nothing after `--` is resolved, but a group still runs the subcommand there.
func (d *Deps) RejectUnreadFlagReferences(fs *flag.FlagSet) error {
	var refused error
	fs.Visit(func(f *flag.Flag) {
		if refused != nil || !validation.IsValueReference(f.Value.String()) || strings.HasPrefix(d.TypedFlagValue(f), indirectEscapePrefix) {
			return
		}
		parameter := "--" + f.Name
		refused = WithDiagnostic(d.InvalidUsageErrorf("%s holds an @env: or @file: reference that was not read; remove the \"--\" before the command", parameter), DiagnosticInvalidInput, parameter)
	})
	return refused
}

// RecordTypedFlagValue remembers the text typed for f when it is indirect.
func (d *Deps) RecordTypedFlagValue(f *flag.Flag, typed string) {
	if !HasFlagValueIndirection(typed) {
		delete(d.typedFlagValues, f)
		return
	}
	if d.typedFlagValues == nil {
		d.typedFlagValues = make(map[*flag.Flag]string)
	}
	d.typedFlagValues[f] = typed
}

// TypedFlagValue returns f's value as a printed command must repeat it: the
// indirect or escaped text the caller typed, or the value itself. Printing the
// resolved value would reveal it, or lose the escape of a literal one.
func (d *Deps) TypedFlagValue(f *flag.Flag) string {
	if typed, ok := d.typedFlagValues[f]; ok {
		return typed
	}
	return f.Value.String()
}

func resolveIndirectEnvValue(lookupEnv func(string) (string, bool), flagName, name string) (string, error) {
	if name == "" {
		return "", indirectValueUsageError(flagName, "@env: requires an environment variable name")
	}
	value, ok := lookupEnv(name)
	if !ok {
		return "", indirectValueUsageError(flagName, "environment variable "+SanitizeTerminal(name)+" is not set")
	}
	if value == "" {
		return "", indirectValueUsageError(flagName, "environment variable "+SanitizeTerminal(name)+" is empty")
	}
	return value, nil
}

// IndirectFileText is the value an @file: reference stands for. It removes a
// leading byte order mark, which some Windows editors save, and exactly one
// trailing line ending: the complete CRLF pair or a lone LF. A lone CR is data,
// not a line ending asc recognizes, so it survives in secrets and payload text
// that legitimately end in `\r`.
func IndirectFileText(data []byte) string {
	value := strings.TrimPrefix(string(data), "\ufeff")
	if strings.HasSuffix(value, "\r\n") {
		return value[:len(value)-2]
	}
	return strings.TrimSuffix(value, "\n")
}

func resolveIndirectFileValue(flagName, path string) (string, error) {
	if path == "" {
		return "", indirectValueUsageError(flagName, "@file: requires a file path")
	}
	label := SanitizeTerminal(path)
	// An operator-supplied path follows the --password-file precedent: open
	// without following a symlink at the final component, require a regular
	// file, and bound the read.
	file, err := OpenExistingNoFollow(path)
	if err != nil {
		return "", indirectValueUsageError(flagName, "cannot read file "+label+": "+indirectFileErrorReason(err))
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return "", indirectValueUsageError(flagName, "cannot read file "+label+": "+indirectFileErrorReason(err))
	}
	if !info.Mode().IsRegular() {
		return "", indirectValueUsageError(flagName, "cannot read file "+label+": not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxIndirectFileValueSize+1))
	if err != nil {
		return "", indirectValueUsageError(flagName, "cannot read file "+label+": "+indirectFileErrorReason(err))
	}
	if len(data) > MaxIndirectFileValueSize {
		return "", indirectValueUsageError(flagName, "file "+label+" exceeds the 1 MiB limit")
	}
	value := IndirectFileText(data)
	if value == "" {
		return "", indirectValueUsageError(flagName, "file "+label+" is empty")
	}
	return value, nil
}

func indirectFileErrorReason(err error) string {
	if errors.Is(err, os.ErrNotExist) {
		return "file does not exist"
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return SanitizeTerminal(pathErr.Err.Error())
	}
	return SanitizeTerminal(err.Error())
}

// indirectValueUsageError classifies an indirection failure as an invalid
// value on the named flag. The message is returned, not printed, so the root
// runner controls the stderr line and the exit code.
func indirectValueUsageError(flagName, message string) error {
	parameter := "--" + flagName
	return WithDiagnostic(
		classifiedUsageError{kind: UsageErrorInvalidValue, message: parameter + ": " + message},
		DiagnosticInvalidInput,
		parameter,
	)
}
