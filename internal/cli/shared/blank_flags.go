package shared

import (
	"flag"
	"slices"
	"strings"
	"sync"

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

var blankFlagRegistry struct {
	sync.RWMutex
	allowed map[*flag.Flag]struct{}
}

// AllowBlankFlags marks flags on fs for which an empty value means something
// other than leaving the flag out, such as clearing a text. The command reads
// the empty value itself.
func AllowBlankFlags(fs *flag.FlagSet, names ...string) {
	blankFlagRegistry.Lock()
	defer blankFlagRegistry.Unlock()
	if blankFlagRegistry.allowed == nil {
		blankFlagRegistry.allowed = map[*flag.Flag]struct{}{}
	}
	for _, name := range names {
		f := fs.Lookup(name)
		if f == nil {
			panic("shared: AllowBlankFlags names undefined flag --" + name)
		}
		blankFlagRegistry.allowed[f] = struct{}{}
	}
}

// BlankFlagAllowed reports whether command runs with an empty value for f.
func BlankFlagAllowed(command *ffcli.Command, f *flag.Flag) bool {
	if _, ok := f.Value.(*validatedOutputValue); ok || f.Name == "next" {
		return true
	}
	lists := listsResources(command)
	if (lists || command.Name == "view") && (slices.Contains(blankListShapeFlags, f.Name) || strings.HasSuffix(f.Name, "-fields")) {
		return true
	}
	if lists && slices.Contains(blankListFilterFlags, f.Name) {
		return true
	}
	blankFlagRegistry.RLock()
	defer blankFlagRegistry.RUnlock()
	_, ok := blankFlagRegistry.allowed[f]
	return ok
}

// listsResources reports whether command lists: "list", "items-list", "count",
// or a group that lists when it is run without a subcommand.
func listsResources(command *ffcli.Command) bool {
	return command.Name == "list" || strings.HasSuffix(command.Name, "-list") || command.Name == "count" ||
		slices.ContainsFunc(command.Subcommands, func(sub *ffcli.Command) bool { return sub.Name == "list" })
}

// rejectGivenBlankFlags fails when a flag was set on the command line, on the
// command or on anything above it, to a value that is empty after trimming, or
// to a list with an empty entry, as in "A,$UNSET,C", on a command that replaces
// what is there with the list.
func rejectGivenBlankFlags(d *Deps, path []*ffcli.Command) error {
	for _, command := range path {
		if command.FlagSet == nil {
			continue
		}
		blank, partial := "", ""
		command.FlagSet.Visit(func(f *flag.Flag) {
			if alias, ok := f.Value.(*flagAlias); ok {
				f = alias.target("")
			}
			switch {
			case blankFlagValue(f):
				if blank == "" && !BlankFlagAllowed(command, f) {
					blank = f.Name
				}
			case partial == "" && hasEmptyListEntry(f) && slices.Contains([]string{"set", "update", "edit"}, command.Name):
				partial = f.Name
			}
		})
		if blank != "" {
			return blankFlagError(d, blank)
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
	return ok && slices.ContainsFunc(strings.Split(list.value, ","), func(entry string) bool { return strings.TrimSpace(entry) == "" })
}

func blankFlagError(d *Deps, name string) error {
	err := WithJSONRecoveryHint(d.InvalidUsageErrorf("--%s must not be empty", name), JSONHint("Give --"+name+" a value, or leave it out if you do not need it."))
	return WithDiagnostic(err, DiagnosticInvalidInput, "--"+name)
}
