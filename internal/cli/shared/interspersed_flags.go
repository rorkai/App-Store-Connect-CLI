package shared

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
)

// ParseInterspersedFlags applies flags that appear after positional arguments
// to fs and returns the remaining positional arguments in order. The standard
// flag package stops at the first positional token, so commands with a
// positional payload call this from Exec to accept `asc cmd VALUE --flag`.
//
// A leading `--` makes the whole list positional. The root hands it over as
// FlagTerminatorSentinel because flag parsing consumes it; without the root, a
// first argument that still starts with a dash was escaped the same way. A
// later `--` ends flag parsing. A flag of fs after `--` and a positional argument
// is reported as a FlagAfterTerminatorError.
func ParseInterspersedFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	if fs == nil || len(args) == 0 {
		return args, nil
	}
	if args[0] == FlagTerminatorSentinel {
		return positionalAfterTerminator(fs, nil, args[1:])
	}
	if strings.HasPrefix(args[0], "-") {
		return args, nil
	}

	setter := NewInterspersedFlagSetter(fs)

	positional := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return positionalAfterTerminator(fs, positional, args[i+1:])
		}

		name, value, hasValue, isFlag := SplitInterspersedFlagArg(arg)
		if !isFlag {
			positional = append(positional, arg)
			continue
		}

		f := fs.Lookup(name)
		if f == nil {
			if name == RootProfileFlagName {
				return nil, NewFlagSyntaxError(fmt.Errorf("`--profile` must appear before positional arguments"))
			}
			return nil, NewFlagSyntaxError(fmt.Errorf("flag provided but not defined: --%s", name))
		}

		if IsBoolFlagValue(f) && !hasValue {
			value, hasValue = "true", true
		}
		if !hasValue {
			if i+1 >= len(args) {
				return nil, NewFlagSyntaxError(fmt.Errorf("flag needs an argument: --%s", name))
			}
			i++
			value = args[i]
		}

		if err := setter.Set(f, name, value); err != nil {
			return nil, err
		}
	}

	return positional, nil
}

// FlagAfterTerminatorError is the ParseInterspersedFlags error for a flag that
// follows `--` and a positional argument, where it does nothing. The positional
// arguments are returned with it, for a command that can use such a literal.
type FlagAfterTerminatorError struct{ name string }

func (e FlagAfterTerminatorError) Error() string {
	return fmt.Sprintf("`--%s` comes after `--`, so it is read as an argument; put flags before `--`", e.name)
}

// positionalAfterTerminator appends the arguments after `--` to positional. A
// flag of fs before any positional argument is an escaped literal.
func positionalAfterTerminator(fs *flag.FlagSet, positional, args []string) ([]string, error) {
	var misplaced error
	for _, arg := range args {
		if name, _, _, isFlag := SplitInterspersedFlagArg(arg); isFlag && misplaced == nil && len(positional) > 0 && fs.Lookup(name) != nil {
			misplaced = NewFlagSyntaxError(FlagAfterTerminatorError{name: name})
		}
		positional = append(positional, arg)
	}
	return positional, misplaced
}

func SplitInterspersedFlagArg(arg string) (name, value string, hasValue, isFlag bool) {
	if arg == "" || arg == "-" || !strings.HasPrefix(arg, "-") {
		return "", "", false, false
	}

	trimmed := strings.TrimPrefix(arg, "--")
	if trimmed == arg {
		trimmed = strings.TrimPrefix(arg, "-")
	}
	if trimmed == "" {
		return "", "", false, false
	}

	name, value, hasValue = strings.Cut(trimmed, "=")
	if name == "" {
		return "", "", false, false
	}
	return name, value, hasValue, true
}

func IsBoolFlagValue(f *flag.Flag) bool {
	if f == nil {
		return false
	}
	if boolFlag, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && boolFlag.IsBoolFlag() {
		return true
	}
	getter, ok := f.Value.(flag.Getter)
	if !ok {
		return false
	}
	_, ok = getter.Get().(bool)
	return ok
}

// InterspersedFlagSetter sets flags that appear after positional arguments,
// keeping an alias the same flag as its canonical spelling, as
// resolveFlagAliases makes it before parsing. A second spelling with another
// value is an error instead of a silent last-one-wins, and so is a value that
// differs from the one given before the positional arguments. The root
// rewrites an alias there to its canonical spelling, so `--data A POST PATH
// --body B` reaches the setter as --body twice. A repeatable flag adds every
// value under any spelling, so it has no conflict.
type InterspersedFlagSetter struct {
	fs    *flag.FlagSet
	given map[string]givenFlagValue
}

type givenFlagValue struct {
	spelling, value  string
	beforePositional bool
}

// NewInterspersedFlagSetter records the flags fs parsed before the first
// positional argument.
func NewInterspersedFlagSetter(fs *flag.FlagSet) *InterspersedFlagSetter {
	setter := &InterspersedFlagSetter{fs: fs, given: map[string]givenFlagValue{}}
	fs.Visit(func(f *flag.Flag) {
		setter.given[f.Name] = givenFlagValue{spelling: f.Name, value: flagValueString(f), beforePositional: true}
	})
	return setter
}

// Set applies value for f, given as --spelling after a positional argument.
func (s *InterspersedFlagSetter) Set(f *flag.Flag, spelling, value string) error {
	canonical := spelling
	if target, implied, ok := FlagAliasImpliedValue(f); ok {
		if enabled, err := strconv.ParseBool(value); err == nil && enabled {
			canonical, value = target, implied
		}
	} else if target, ok := FlagAliasTarget(f, value); ok {
		canonical = target
	}
	target := s.fs.Lookup(canonical)
	if err := s.fs.Set(canonical, value); err != nil {
		return fmt.Errorf("invalid value %q for --%s: %w", value, spelling, err)
	}
	if blankFlagValue(target) && !takesBlankValue(target) {
		return fmt.Errorf("--%s must not be empty", canonical)
	}
	// Compare the values as the flag reads them, so `--limit 5` and
	// `--limit 05` are one value.
	value = flagValueString(target)
	if previous, ok := s.given[canonical]; ok && !IsRepeatableFlag(target) && previous.value != value {
		if previous.spelling != spelling {
			return fmt.Errorf("`--%s` and `--%s` are the same flag; pass one value", previous.spelling, spelling)
		}
		if previous.beforePositional {
			return fmt.Errorf("`--%s` is given before and after the positional arguments with different values%s; pass one value", canonical, s.aliasNote(canonical))
		}
	}
	s.given[canonical] = givenFlagValue{spelling: spelling, value: value}
	return nil
}

// flagValueString is f's value as the command reads it: an output format in
// any case is the same format.
func flagValueString(f *flag.Flag) string {
	if f == nil {
		return ""
	}
	if output, ok := f.Value.(*validatedOutputValue); ok && output.value != nil {
		return NormalizeOutputFormat(*output.value)
	}
	return f.Value.String()
}

// aliasNote names the aliases of canonical, which the root has already
// rewritten to canonical when they came before the positional arguments.
func (s *InterspersedFlagSetter) aliasNote(canonical string) string {
	var notes []string
	s.fs.VisitAll(func(f *flag.Flag) {
		if !IsFlagAlias(f) {
			return
		}
		if target, implied, ok := FlagAliasImpliedValue(f); ok {
			if target == canonical {
				notes = append(notes, fmt.Sprintf("`--%s` means `--%s %s`", f.Name, target, implied))
			}
			return
		}
		for _, target := range f.Value.(*flagAlias).targets {
			if target.flag.Name == canonical {
				notes = append(notes, fmt.Sprintf("`--%s` is the same flag", f.Name))
				return
			}
		}
	})
	if len(notes) == 0 {
		return ""
	}
	return " (" + strings.Join(notes, "; ") + ")"
}

// IsRepeatableFlag reports whether each value given for f adds to the
// earlier ones instead of replacing them.
func IsRepeatableFlag(f *flag.Flag) bool {
	if f == nil {
		return false
	}
	switch f.Value.(type) {
	case *MultiStringFlag, *repeatableResourceIDValue:
		return true
	default:
		return false
	}
}

// FlagSyntaxError reports command-line syntax a parser could not apply: an
// unknown or misplaced flag, or a flag missing its argument. As a usage error
// its kind is other, not a rejected flag value.
type FlagSyntaxError struct{ err error }

// NewFlagSyntaxError marks err as a flag syntax error.
func NewFlagSyntaxError(err error) error { return FlagSyntaxError{err: err} }

func (e FlagSyntaxError) Error() string { return e.err.Error() }

func (e FlagSyntaxError) Unwrap() error { return e.err }
