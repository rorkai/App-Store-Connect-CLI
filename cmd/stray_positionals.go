package cmd

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// commandAcceptsOperandsPath lists the leaf commands whose positional operands
// are part of their published contract. It is deliberately a reviewed list
// rather than a guess: everything else in the tree takes flags only, so a bare
// operand there is a mistake that used to be ignored silently.
//
// A leaf command that starts taking operands must appear both here and in its
// own ShortUsage. TestLeafOperandContractMatchesDeclaredUsage walks the tree
// and fails when the two disagree.
func commandAcceptsOperandsPath(commandName string) bool {
	switch commandName {
	case "asc api",
		"asc docs show",
		"asc migrate metadata",
		"asc schema",
		"asc search",
		"asc signing run",
		"asc versions phased-release guard",
		"asc workflow run":
		return true
	default:
		return false
	}
}

// strayPositionalOperands returns the operands a flag-only leaf command was
// handed and cannot use. It returns nothing for command groups, which report
// their own unknown-child diagnostics, and nothing for the commands that accept
// operands. A `--` terminator is not an exemption: it stops flag parsing, but
// it does not turn an operand into something a flag-only command can use.
//
// The operands come from the leaf command's own FlagSet, so they are exactly
// what ffcli would have passed to Exec. A command the tree walk resolved but
// ffcli did not select has an unparsed FlagSet and therefore no operands, which
// keeps a disagreement between the two walks from inventing a diagnostic.
func strayPositionalOperands(analysis invocationAnalysis, commandName string) []string {
	command := analysis.command
	if command == nil || len(command.Subcommands) > 0 || command.FlagSet == nil {
		return nil
	}
	if commandAcceptsOperands(command, commandName) {
		return nil
	}
	operands := command.FlagSet.Args()
	if len(operands) == 0 {
		return nil
	}
	return operands
}

// flagThatTookAFlag returns the flag whose value is the spelling of another flag
// of the same command, and that spelling. An unquoted empty shell variable does
// this: in `--version-id $ID --output json`, --version-id takes --output and
// json is left over. A value joined with = or read from an indirection was
// meant, so the two spellings must follow each other in args.
func flagThatTookAFlag(flagSet *flag.FlagSet, args []string) (string, string) {
	name, taken := "", ""
	flagSet.Visit(func(item *flag.Flag) {
		value := item.Value.String()
		other, ok := strings.CutPrefix(value, "--")
		if !ok || name != "" || flagSet.Lookup(other) == nil {
			return
		}
		for i := 1; i < len(args); i++ {
			if args[i] == value && strings.HasPrefix(args[i-1], "-") && strings.TrimLeft(args[i-1], "-") == item.Name {
				name, taken = "--"+item.Name, value
				return
			}
		}
	})
	return name, taken
}

// commandAcceptsOperands reports whether a resolved leaf command takes
// positional operands, from the reviewed list or from its own declared usage.
// Consulting the usage string too means a command that documents an operand is
// never rejected for accepting one, even before the list catches up.
func commandAcceptsOperands(command *ffcli.Command, commandName string) bool {
	if command == nil {
		return true
	}
	if commandAcceptsOperandsPath(commandName) {
		return true
	}
	return shared.UsageDeclaresOperands(command.ShortUsage)
}

// reportedStrayOperands narrows the leftover tokens to the ones worth naming.
// Flag parsing stops at the first operand, so a flag spelling after it was
// never parsed and is a consequence of the stray token rather than a second
// mistake. Naming the whole tail would bury the one token the caller has to
// remove under the flags they got right.
func reportedStrayOperands(operands []string) []string {
	for index, operand := range operands {
		if !strings.HasPrefix(operand, "-") || operand == "-" {
			continue
		}
		if index == 0 {
			return operands[:1]
		}
		return operands[:index]
	}
	return operands
}

// strayPositionalError renders the diagnostic for operands a flag-only command
// cannot use. The rejected tokens are quoted so an empty or whitespace-only
// operand is still visible, and sanitized so a crafted value cannot rewrite the
// terminal around the message.
func strayPositionalError(operands []string) error {
	quoted := make([]string, 0, len(operands))
	for _, operand := range reportedStrayOperands(operands) {
		quoted = append(quoted, fmt.Sprintf("%q", shared.SanitizeTerminal(operand)))
	}
	if len(quoted) == 1 {
		return fmt.Errorf("unexpected argument %s", quoted[0])
	}
	return fmt.Errorf("unexpected arguments %s", strings.Join(quoted, ", "))
}

// strayPositionalHint renders the copyable correction for one operand, using
// the same rules as the command-path recovery suggestions: POSIX single-quoting
// everywhere, and no suggestion at all on Windows for an operand that cannot be
// rendered safely for both cmd.exe and PowerShell. Naming the token is the part
// that matters; a hint the caller cannot paste verbatim is worse than none.
func strayPositionalHint(commandName, flagName, operand, goos string) (string, bool) {
	if goos == "windows" && !isWindowsRecoverySafeArg(operand) {
		return "", false
	}
	rendered, ok := shared.ShellQuoteForOS(operand, goos)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%s --%s %s", commandName, flagName, rendered), true
}

// printStrayPositionalOperands writes the diagnostic, then the flag the caller
// most likely meant. The hint is offered only when the operand is the single
// leftover token and the command defines exactly one primary identifier flag
// that the caller has not already passed, so it always names a flag that
// command defines and a value the caller actually typed.
//
// The hint is meant to be copied into a shell, so the operand is quoted by
// strayPositionalHint rather than interpolated raw.
func printStrayPositionalOperands(stderr io.Writer, root *ffcli.Command, args []string, commandName string, operands []string, flagSet *flag.FlagSet) string {
	fmt.Fprintf(stderr, "Error: %s\n", strayPositionalError(operands))
	var safeHint string
	if hint, ok := commandsFamilyHint(commandName, operands, flagSet); ok {
		safeHint = "Pass the command path as one quoted value. Try asc commands --family 'PATH'."
		fmt.Fprintf(stderr, "Did you mean: %s\n", hint)
	} else if reported := reportedStrayOperands(operands); len(reported) == 1 && isRedundantLeafVerb(commandName, reported[0]) {
		safeHint = "Remove " + reported[0] + "; " + commandName + " already does that."
		if hint, ok := withoutStrayVerb(root, args, commandName, reported[0], flagSet); ok {
			fmt.Fprintf(stderr, "Did you mean: %s\n", hint)
		}
	} else if commandName == "asc version" {
		// version prints asc's own version; App Store versions are `asc versions`.
		hint := "asc versions --help"
		if reported[0] == "validate" {
			hint = "asc validate --app APP_ID --version-id VERSION_ID"
		}
		safeHint = "Try " + hint + "."
		fmt.Fprintf(stderr, "Did you mean: %s\n", hint)
	} else if len(reported) == 1 {
		if name, ok := strayOperandFlagName(commandName, reported[0], flagSet); ok {
			safeHint = "Pass the value by flag. Try " + commandName + " --" + name + " VALUE."
			if hint, rendered := strayPositionalHint(commandName, name, reported[0], runtime.GOOS); rendered {
				fmt.Fprintf(stderr, "Did you mean: %s\n", hint)
			}
		}
	}
	if safeHint == "" && commandName == "asc screenshots validate" {
		safeHint = "Pass one file or a directory of files with --path PATH, next to --device-type DEVICE_TYPE."
		fmt.Fprintln(stderr, safeHint)
	}
	fmt.Fprintln(stderr, "For help:")
	fmt.Fprintf(stderr, "  %s --help\n", commandName)
	return safeHint
}

// commandsFamilyHint renders the `asc commands` call for a command path the
// caller passed as words, after --family or in place of it, as one quoted
// --family value without a leading "asc".
func commandsFamilyHint(commandName string, operands []string, flagSet *flag.FlagSet) (string, bool) {
	if commandName != "asc commands" || flagSet == nil || flagSet.Lookup("family") == nil {
		return "", false
	}
	words := append(strings.Fields(flagSet.Lookup("family").Value.String()), reportedStrayOperands(operands)...)
	if len(words) > 1 && words[0] == "asc" {
		words = words[1:]
	}
	if slices.ContainsFunc(words, func(word string) bool { return strings.HasPrefix(word, "-") }) {
		return "", false
	}
	rendered, ok := shared.ShellQuote(strings.Join(words, " "))
	if !ok {
		return "", false
	}
	return "asc commands --family " + rendered, true
}

// strayOperandValueFlags names the flag a flag-only command's stray operand
// belongs to when that flag is not a primary identifier, such as the log path
// `asc snitch flush` reads.
var strayOperandValueFlags = map[string]string{
	"asc snitch flush":                   "file",
	"asc web capability-requests submit": "form",
	"asc web capability-requests view":   "form",
}

// strayOperandFlagName picks the flag to suggest for a single stray operand.
// A path-like operand goes to the command's one path flag or to none, since it
// is never an identifier. Otherwise it is the command's primary identifier
// flag, or else its reviewed value flag when the command defines it and the
// caller has not already passed it.
func strayOperandFlagName(commandName, operand string, flagSet *flag.FlagSet) (string, bool) {
	if isPathLikeOperand(operand) {
		return strayOperandPathFlagName(flagSet)
	}
	if isListOrViewVerb(operand) {
		return "", false
	}
	if name, ok := shared.PrimaryIDFlagName(flagSet); ok {
		return name, true
	}
	if name, ok := strayOperandValueFlags[commandName]; ok && flagSet != nil && flagSet.Lookup(name) != nil {
		provided := false
		flagSet.Visit(func(item *flag.Flag) {
			provided = provided || item.Name == name
		})
		return name, !provided
	}
	return buildSelectorStrayOperandFlagName(commandName, flagSet)
}

// isPathLikeOperand reports whether an operand reads as a filesystem path:
// it starts at the root, home, or current or parent directory, ends with a
// separator, or names an existing directory.
func isPathLikeOperand(operand string) bool {
	for _, prefix := range []string{"/", "./", "../", "~/", `.\`, `..\`} {
		if strings.HasPrefix(operand, prefix) {
			return true
		}
	}
	if operand == "." || operand == ".." || strings.HasSuffix(operand, "/") || filepath.IsAbs(operand) {
		return true
	}
	info, err := os.Stat(operand)
	return err == nil && info.IsDir()
}

// strayOperandPathFlagName returns the command's single path flag, --dir,
// --path, or --file, when the caller has not already passed it.
func strayOperandPathFlagName(flagSet *flag.FlagSet) (string, bool) {
	if flagSet == nil {
		return "", false
	}
	match := ""
	for _, name := range []string{"dir", "path", "file"} {
		if item := flagSet.Lookup(name); item == nil || shared.IsFlagAlias(item) {
			continue
		}
		if match != "" {
			return "", false
		}
		match = name
	}
	if match == "" {
		return "", false
	}
	provided := false
	flagSet.Visit(func(item *flag.Flag) {
		provided = provided || item.Name == match
	})
	return match, !provided
}

func buildSelectorStrayOperandFlagName(commandName string, flagSet *flag.FlagSet) (string, bool) {
	if !strings.HasPrefix(commandName, "asc builds ") || flagSet == nil {
		return "", false
	}
	if flagSet.Lookup("build-id") == nil || flagSet.Lookup("app") == nil || flagSet.Lookup("localization-id") != nil {
		return "", false
	}
	selectorSet := false
	flagSet.Visit(func(item *flag.Flag) {
		switch item.Name {
		case "build-id", "app", "latest", "build-number", "version", "platform", "processing-state", "exclude-expired", "not-expired", "all", "min-version", "after-uploaded-date":
			selectorSet = true
		}
	})
	if selectorSet {
		return "", false
	}
	return "build-id", true
}

// isRedundantLeafVerb reports whether a stray operand is a read verb the leaf
// command already performs, such as `view` after `asc builds info` or `list`
// after `asc builds list`.
func isRedundantLeafVerb(commandName, operand string) bool {
	fields := strings.Fields(commandName)
	if len(fields) == 0 {
		return false
	}
	leaf := fields[len(fields)-1]
	verb := strings.ToLower(operand)
	if commandName == "asc pricing availability territory-availabilities" && isListOrViewVerb(verb) {
		return true
	}
	if verb == leaf {
		_, isReadVerb := readVerbAliases[verb]
		return isReadVerb || verb == "list"
	}
	return slices.Contains(readVerbAliases[verb], leaf)
}

func isListOrViewVerb(operand string) bool {
	switch strings.ToLower(operand) {
	case "get", "list", "show", "view":
		return true
	}
	return false
}

// withoutStrayVerb renders the caller's invocation without the redundant verb.
// It gives up unless the verb appears exactly once after the command path,
// because otherwise it cannot tell the stray operand from a flag value.
func withoutStrayVerb(root *ffcli.Command, args []string, commandName, verb string, flagSet *flag.FlagSet) (string, bool) {
	start := leadingCommandArgIndex(root, args)
	after := start
	for _, name := range strings.Fields(commandName)[1:] {
		for after < len(args) && args[after] != name {
			after++
		}
		after++
	}
	index := -1
	for i := after; i < len(args); i++ {
		if args[i] != verb {
			continue
		}
		if index >= 0 {
			return "", false
		}
		index = i
	}
	if index < 0 {
		return "", false
	}
	suggested := recoverySuggestedRootArgs(root, args[:start])
	rest := append(slices.Clone(args[start:index]), args[index+1:]...)
	suggested = append(suggested, redactFlagValues(flagSet, rest, nil)...)
	return renderSuggestedCommandForOS(suggested, runtime.GOOS)
}
