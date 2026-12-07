package api_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/api"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/registry"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/schema"
)

var placeholderSegment = regexp.MustCompile(`\{[^/}]+\}`)

// TestFirstClassCommandsResolve keeps every operation `asc api` steers to a
// first-class command in the embedded schema index, where `asc api` sends it,
// and every named command a leaf of the real command tree that defines each
// flag it passes, so the hint cannot rot into an unknown command or flag.
func TestFirstClassCommandsResolve(t *testing.T) {
	root := &ffcli.Command{Subcommands: registry.NewCatalog("test").All()}
	for key, command := range api.FirstClassCommands {
		method, template, ok := strings.Cut(key, " ")
		if !ok {
			t.Fatalf("key %q is not METHOD PATH", key)
		}
		if _, indexed, err := schema.MatchOperation(method, placeholderSegment.ReplaceAllString(template, "ID")); err != nil || !indexed {
			t.Errorf("%s is not in the embedded schema index (err %v)", key, err)
		}

		words := strings.Fields(command)[1:]
		leaf := root
		for len(words) > 0 && !strings.HasPrefix(words[0], "-") {
			var next *ffcli.Command
			for _, sub := range leaf.Subcommands {
				if sub.Name == words[0] {
					next = sub
				}
			}
			if next == nil {
				t.Fatalf("%s: `%s` names an unknown command at %q", key, command, words[0])
			}
			leaf, words = next, words[1:]
		}
		if len(leaf.Subcommands) > 0 {
			t.Errorf("%s: `%s` names a command group, not a leaf", key, command)
		}
		for _, word := range words {
			if name, ok := strings.CutPrefix(word, "--"); ok && leaf.FlagSet.Lookup(name) == nil {
				t.Errorf("%s: `%s` passes --%s, which the command does not define", key, command, name)
			}
		}
	}
}
