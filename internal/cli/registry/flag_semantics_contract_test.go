package registry

import (
	"flag"
	"sort"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"
)

type leafCommand struct {
	path  string
	flags *flag.FlagSet
}

func registeredLeafCommands(t *testing.T) []leafCommand {
	t.Helper()

	var leaves []leafCommand
	var walk func(cmd *ffcli.Command, path string)
	walk = func(cmd *ffcli.Command, path string) {
		fullPath := strings.TrimSpace(path + " " + strings.TrimSpace(cmd.Name))
		if len(cmd.Subcommands) == 0 {
			fs := cmd.FlagSet
			if fs == nil {
				fs = flag.NewFlagSet(fullPath, flag.ContinueOnError)
			}
			leaves = append(leaves, leafCommand{path: fullPath, flags: fs})
		}
		for _, sub := range cmd.Subcommands {
			walk(sub, fullPath)
		}
	}
	for _, cmd := range NewCatalog("test").All() {
		walk(cmd, "asc")
	}
	if len(leaves) == 0 {
		t.Fatal("walked 0 leaf commands; contract test would pass vacuously")
	}
	return leaves
}

// exceptionList is an allowlist whose entries must keep matching a violation,
// so a fixed or removed command does not leave a silent hole behind.
type exceptionList struct {
	reasons map[string]string
	used    map[string]bool
}

func newExceptionList(reasons map[string]string) *exceptionList {
	return &exceptionList{reasons: reasons, used: map[string]bool{}}
}

func (e *exceptionList) excuses(key string) bool {
	if _, ok := e.reasons[key]; !ok {
		return false
	}
	e.used[key] = true
	return true
}

func (e *exceptionList) assertAllUsed(t *testing.T) {
	t.Helper()
	for key := range e.reasons {
		if !e.used[key] {
			t.Errorf("exception %q no longer matches a violation; remove it", key)
		}
	}
}

func isBoolFlag(f *flag.Flag) bool {
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

// TestSharedFlagNamesKeepOneParsingShape requires a flag name used across the
// tree to parse the same way everywhere. A --confirm, --dry-run or --paginate
// that takes a value swallows the next argument ("--confirm --app X" would set
// confirm to "--app"), and a --confirm that defaults to true runs a
// destructive command without the operator's approval.
func TestSharedFlagNamesKeepOneParsingShape(t *testing.T) {
	t.Parallel()

	falseByDefault := func(f *flag.Flag) bool {
		return isBoolFlag(f) && (f.DefValue == "false" || f.DefValue == "")
	}
	isInt := func(f *flag.Flag) bool {
		getter, ok := f.Value.(flag.Getter)
		if !ok {
			return false
		}
		_, ok = getter.Get().(int)
		return ok
	}
	isEmptyString := func(f *flag.Flag) bool {
		getter, ok := f.Value.(flag.Getter)
		if !ok {
			return false
		}
		_, ok = getter.Get().(string)
		return ok && f.DefValue == ""
	}

	rules := map[string]struct {
		want  string
		holds func(*flag.Flag) bool
	}{
		"confirm":  {want: "a boolean flag that defaults to false", holds: falseByDefault},
		"dry-run":  {want: "a boolean flag that defaults to false", holds: falseByDefault},
		"force":    {want: "a boolean flag that defaults to false", holds: falseByDefault},
		"paginate": {want: "a boolean flag that defaults to false", holds: falseByDefault},
		"pretty":   {want: "a boolean flag that defaults to false", holds: falseByDefault},
		"limit":    {want: "an integer flag", holds: isInt},
		"next":     {want: "a string flag with an empty default", holds: isEmptyString},
	}
	exceptions := newExceptionList(map[string]string{
		"asc distribute apply --confirm": "takes the exact planHash being authorized, so a stale plan cannot be applied",
	})

	checked := map[string]int{}
	var violations []string
	for _, leaf := range registeredLeafCommands(t) {
		leaf.flags.VisitAll(func(f *flag.Flag) {
			rule, ok := rules[f.Name]
			if !ok {
				return
			}
			checked[f.Name]++
			if rule.holds(f) || exceptions.excuses(leaf.path+" --"+f.Name) {
				return
			}
			kind := "value flag"
			if isBoolFlag(f) {
				kind = "boolean flag"
			}
			violations = append(violations, leaf.path+" --"+f.Name+": want "+rule.want+", got "+kind+` defaulting to "`+f.DefValue+`"`)
		})
	}

	for name := range rules {
		if checked[name] == 0 {
			t.Errorf("no leaf command exposes --%s; its rule no longer checks anything", name)
		}
	}
	exceptions.assertAllUsed(t)
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Errorf("flags whose parsing shape differs from the rest of the tree (%d):\n%s", len(violations), strings.Join(violations, "\n"))
	}
}

// TestDestructiveLeavesRequireConfirmFlag requires every command named for a
// destructive action to expose --confirm, so a new delete or revoke command
// cannot ship without the operator approval AGENTS.md requires.
func TestDestructiveLeavesRequireConfirmFlag(t *testing.T) {
	t.Parallel()

	destructiveVerbs := map[string]bool{
		"archive": true, "cancel": true, "clean": true, "clear": true, "deactivate": true,
		"delete": true, "disable": true, "discard": true, "expire": true, "logout": true,
		"prune": true, "purge": true, "remove": true, "reset": true, "revoke": true,
		"swap": true, "unassign": true, "uninstall": true, "withdraw": true,
	}
	exceptions := newExceptionList(map[string]string{
		"asc xcode archive":      "builds an .xcarchive locally; archive is a noun here",
		"asc telemetry disable":  "local opt-out of anonymous telemetry; enable reverses it",
		"asc telemetry reset-id": "rotates the local anonymous install ID; nothing remote is lost",
		"asc pre-orders disable": "shipped without --confirm; requiring it now needs a deprecation cycle",
	})

	matched := 0
	var missing []string
	for _, leaf := range registeredLeafCommands(t) {
		if !leafIsDestructive(leaf.path, destructiveVerbs) {
			continue
		}
		matched++
		if leaf.flags.Lookup("confirm") == nil && !exceptions.excuses(leaf.path) {
			missing = append(missing, leaf.path)
		}
	}
	if matched == 0 {
		t.Fatal("matched 0 destructive commands; contract test would pass vacuously")
	}
	exceptions.assertAllUsed(t)
	if len(missing) > 0 {
		t.Errorf("destructive commands without --confirm (%d):\n%s", len(missing), strings.Join(missing, "\n"))
	}
}

func leafIsDestructive(path string, verbs map[string]bool) bool {
	fields := strings.Fields(path)
	for _, part := range strings.Split(fields[len(fields)-1], "-") {
		if verbs[part] {
			return true
		}
	}
	return false
}

// TestPageCursorCommandsAlsoPaginate requires every command that accepts a
// --next page cursor to also offer --paginate, the documented way to fetch
// every page.
func TestPageCursorCommandsAlsoPaginate(t *testing.T) {
	t.Parallel()

	exceptions := newExceptionList(map[string]string{
		"asc builds metrics beta-usages":     "metrics endpoint; only --next is wired so far",
		"asc testflight testers metrics":     "metrics endpoint; only --next is wired so far",
		"asc testflight distribution view":   "paged collection; only --next is wired so far",
		"asc testflight recruitment options": "paged collection; only --next is wired so far",
		"asc testflight review view":         "paged collection; only --next is wired so far",
	})

	withNext := 0
	var missing []string
	for _, leaf := range registeredLeafCommands(t) {
		if leaf.flags.Lookup("next") == nil {
			continue
		}
		withNext++
		if leaf.flags.Lookup("paginate") == nil && !exceptions.excuses(leaf.path) {
			missing = append(missing, leaf.path)
		}
	}
	if withNext == 0 {
		t.Fatal("found 0 commands with --next; contract test would pass vacuously")
	}
	exceptions.assertAllUsed(t)
	if len(missing) > 0 {
		t.Errorf("commands with --next but no --paginate (%d):\n%s", len(missing), strings.Join(missing, "\n"))
	}
}
