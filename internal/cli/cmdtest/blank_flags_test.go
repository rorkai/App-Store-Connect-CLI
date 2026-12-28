package cmdtest

import (
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// An unset shell variable must not widen what a write changes.
func TestBlankFlagsThatNarrowAWriteAreRefused(t *testing.T) {
	for _, test := range []struct {
		flag string
		args []string
	}{
		{"--review-dir", []string{"metadata", "apply", "--app", "123456789", "--version", "1.0", "--dir", "metadata", "--review-dir", "", "--confirm"}},
		{"--locale", []string{"localizations", "upload", "--version", "ver-1", "--path", "localizations", "--locale", ","}},
		{"--locale", []string{"app-setup", "localizations", "upload", "--version", "ver-1", "--path", "localizations", "--locale", ""}},
		{"--platform", []string{"apps", "info", "edit", "--app", "123456789", "--platform", " ", "--locale", "en-US", "--description", "New"}},
		{"--version-id", []string{"apps", "info", "edit", "--app", "123456789", "--version-id", "", "--locale", "en-US", "--description", "New"}},
		{"--response-state", []string{"reviews", "respond-batch", "--app", "123456789", "--file", "replies.json", "--response-state", "", "--confirm"}},
	} {
		t.Run(strings.Join(test.args[:3], " ")+" "+test.flag, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), test.args...)
			if code != cmd.ExitUsage || stdout != "" || !strings.Contains(stderr, test.flag+" must not be empty") {
				t.Fatalf("code=%d stdout=%q stderr=%q, want a refusal naming %s", code, stdout, stderr, test.flag)
			}
		})
	}
}
