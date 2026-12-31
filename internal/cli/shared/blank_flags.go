package shared

import (
	"flag"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
)

// Every command refuses a flag given without a value, such as one fed by an
// unset shell variable, before it runs. The exceptions are the flags marked
// with AllowBlankFlags where they are declared, output formats, and the names
// below.
var (
	// blankListShapeFlags only page, order or shape what a list or view
	// command prints; so does any --*-fields flag there.
	blankListShapeFlags = []string{"next", "sort", "include", "fields"}

	// blankListFilterFlags narrow a list by an attribute; a blank value
	// filters nothing. A flag that selects an app, account, credential,
	// environment or other resource does not belong here.
	blankListFilterFlags = []string{
		"access-type", "action", "app-platform", "app-store-state", "archived", "beta-review-state", "category",
		"certificate-type", "cf-bundle-short-version", "cf-bundle-version", "device-family", "device-model",
		"device-platform", "device-type", "diagnostic-type", "display-name", "email", "event-state",
		"external-beta-state", "first-name", "granularity", "internal-beta-state", "invite-type", "last-name",
		"locale", "max-price", "metric-type", "min-price", "name", "os-version", "place-status", "placement-type",
		"plan-type", "platform", "price", "processing-date", "processing-state", "product-type", "profile-state",
		"profile-type", "public-link", "public-link-enabled", "public-link-limit-enabled", "query", "reference-name",
		"response-state", "review-submission-state", "role", "stars", "state", "status", "type", "version-state",
		"versions-locale", "versions-platform", "visible", "visible-in-app-store",
	}
)

// blankMarkedValue is the value of a flag marked with AllowBlankFlags or
// RefuseBlankFlags.
type blankMarkedValue struct {
	flag.Value
	allowed bool
}

func (v blankMarkedValue) storage() any { return v.Value }

func (v blankMarkedValue) Get() any {
	if getter, ok := v.Value.(flag.Getter); ok {
		return getter.Get()
	}
	return nil
}

// AllowBlankFlags marks flags on fs for which an empty value means something
// other than leaving the flag out, such as clearing a text. The command reads
// the empty value itself.
func AllowBlankFlags(fs *flag.FlagSet, names ...string) {
	for _, name := range names {
		f := fs.Lookup(name)
		if list, ok := f.Value.(*OnceCSVValue); ok {
			list.allowBlank = true
		} else if !IsBoolFlagValue(f) {
			f.Value = blankMarkedValue{f.Value, true}
		}
	}
}

// RefuseBlankFlags marks flags on fs that carry the name of a list filter but
// select what is listed, such as the --platform that picks a version.
func RefuseBlankFlags(fs *flag.FlagSet, names ...string) {
	for _, name := range names {
		f := fs.Lookup(name)
		f.Value = blankMarkedValue{f.Value, false}
	}
}

// ReplacingListFlags marks comma-separated list flags on fs whose entries
// replace what is there or are left out of a change. An empty entry, as in
// "A,$UNSET,C", is refused there instead of dropped.
func ReplacingListFlags(fs *flag.FlagSet, names ...string) {
	for _, name := range names {
		fs.Lookup(name).Value.(*OnceCSVValue).replaces = true
	}
}

// BlankFlagAllowed reports whether command runs with an empty value for f.
func BlankFlagAllowed(command *ffcli.Command, f *flag.Flag) bool {
	if marked, ok := f.Value.(blankMarkedValue); ok {
		return marked.allowed
	}
	if takesBlankValue(f) {
		return true
	}
	lists := listsResources(command)
	if (lists || command.Name == "view") && (slices.Contains(blankListShapeFlags, f.Name) || strings.HasSuffix(f.Name, "-fields")) {
		return true
	}
	return lists && slices.Contains(blankListFilterFlags, f.Name)
}

// takesBlankValue reports whether f takes an empty value on every command.
func takesBlankValue(f *flag.Flag) bool {
	switch value := f.Value.(type) {
	case *validatedOutputValue:
		return true
	case blankMarkedValue:
		return value.allowed
	case *OnceCSVValue:
		return value.allowBlank
	default:
		return f.Name == "next"
	}
}

// listsResources reports whether command lists: "list", "items-list", "count",
// or a group that lists when it is run without a subcommand.
func listsResources(command *ffcli.Command) bool {
	return command.Name == "list" || strings.HasSuffix(command.Name, "-list") || command.Name == "count" ||
		slices.ContainsFunc(command.Subcommands, func(sub *ffcli.Command) bool { return sub.Name == "list" })
}

// rejectGivenBlankFlags fails when a flag was set on the command line, on the
// command or on anything above it, to a value that is empty after trimming, or
// to a list marked with ReplacingListFlags that has an empty entry.
func rejectGivenBlankFlags(d *Deps, path []*ffcli.Command) error {
	for _, command := range path {
		if command.FlagSet == nil {
			continue
		}
		blank, partial := "", ""
		command.FlagSet.Visit(func(f *flag.Flag) {
			if alias, ok := f.Value.(*flagAlias); ok {
				f = alias.given
			}
			switch {
			case blankFlagValue(f):
				if blank == "" && !BlankFlagAllowed(command, f) {
					blank = f.Name
				}
			case partial == "" && hasEmptyListEntry(f):
				partial = f.Name
			}
		})
		if blank != "" {
			return d.UsageErr(blankFlagError(blank))
		}
		if partial != "" {
			err := WithJSONRecoveryHint(d.InvalidUsageErrorf("--%s has an empty entry", partial), "Give every entry in the comma-separated list a value, or remove the extra comma.")
			return WithDiagnostic(err, DiagnosticInvalidInput, "--"+partial)
		}
	}
	return nil
}

func blankFlagValue(f *flag.Flag) bool {
	value := f.Value.String()
	if _, ok := f.Value.(*OnceCSVValue); ok {
		return len(SplitCSV(value)) == 0
	}
	return strings.TrimSpace(value) == ""
}

func hasEmptyListEntry(f *flag.Flag) bool {
	list, ok := f.Value.(*OnceCSVValue)
	return ok && list.replaces && slices.ContainsFunc(strings.Split(list.value, ","), func(entry string) bool { return strings.TrimSpace(entry) == "" })
}

func blankFlagError(name string) error {
	return &InvalidFlagValueError{
		Flag:    "--" + name,
		Message: "--" + name + " must not be empty",
		Hint:    "Give it a value, or leave the flag out if you do not need it.",
	}
}
