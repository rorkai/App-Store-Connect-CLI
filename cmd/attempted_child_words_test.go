package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

// attemptedChildWordsPath is the telemetry allowlist of command words.
// Regenerate it with ASC_UPDATE_ATTEMPTED_CHILD_WORDS=1 after adding a command.
const attemptedChildWordsPath = "../internal/telemetry/attempted_child_words.txt"

func TestFirstAndSecondLevelCommandNamesAreAttemptedChildWords(t *testing.T) {
	names := map[string]struct{}{}
	for _, group := range RootCommand("1.0.0").Subcommands {
		names[group.Name] = struct{}{}
		for _, child := range group.Subcommands {
			names[child.Name] = struct{}{}
		}
	}

	var missing []string
	for name := range names {
		if telemetry.ClassifyAttemptedChild(name) != name {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	if len(missing) == 0 {
		return
	}
	if os.Getenv("ASC_UPDATE_ATTEMPTED_CHILD_WORDS") != "1" {
		t.Fatalf("command names recorded as attempted_child other; run with ASC_UPDATE_ATTEMPTED_CHILD_WORDS=1:\n%s", strings.Join(missing, "\n"))
	}
	path := filepath.FromSlash(attemptedChildWordsPath)
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	words := append(strings.Fields(string(data)), missing...)
	slices.Sort(words)
	words = slices.Compact(words)
	if err := os.WriteFile(path, []byte(strings.Join(words, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
