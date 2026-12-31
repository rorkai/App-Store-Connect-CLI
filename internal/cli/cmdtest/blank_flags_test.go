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
		{"--locale", []string{"screenshots", "upload", "--app", "123456789", "--version", "1.0", "--path", "screenshots", "--device-type", "IPHONE_65", "--locale", "", "--replace", "--confirm"}},
		{"--version-localization", []string{"screenshots", "upload", "--app", "123456789", "--version", "1.0", "--path", "screenshots", "--device-type", "IPHONE_65", "--version-localization", " ", "--replace", "--confirm"}},
		{"--locale", []string{"screenshots", "review-approve", "--output-dir", "review", "--id", "home", "--locale", ""}},
		{"--device", []string{"screenshots", "review-approve", "--output-dir", "review", "--all-ready", "--device", ""}},
		{"--exclude-fields", []string{"versions", "create", "--app", "123456789", "--version", "2.0", "--copy-metadata-from", "1.0", "--exclude-fields", ""}},
		{"--copy-fields", []string{"release", "stage", "--app", "123456789", "--version", "2.0", "--build-id", "build-1", "--copy-metadata-from", "1.0", "--copy-fields", "", "--confirm"}},
		{"--group", []string{"testflight", "config", "export", "--app", "123456789", "--output", "testflight.yaml", "--group", ""}},
		{"--tester", []string{"testflight", "config", "export", "--app", "123456789", "--output", "testflight.yaml", "--include-testers", "--tester", ","}},
		{"--version", []string{"builds", "update", "--app", "123456789", "--latest", "--version", "", "--uses-non-exempt-encryption", "false"}},
		{"--version", []string{"builds", "expire", "--app", "123456789", "--latest", "--version", "", "--confirm"}},
		{"--version", []string{"builds", "expire", "--app", "123456789", "--build-number", "42", "--platform", "IOS", "--version", "", "--confirm"}},
		{"--platform", []string{"builds", "add-groups", "--app", "123456789", "--latest", "--platform", "", "--group", "group-1"}},
		{"--version", []string{"builds", "remove-groups", "--app", "123456789", "--latest", "--version", "", "--group", "group-1", "--confirm"}},
		{"--version", []string{"builds", "individual-testers", "add", "--app", "123456789", "--latest", "--version", "", "--tester", "tester-1"}},
		{"--version", []string{"builds", "individual-testers", "remove", "--app", "123456789", "--latest", "--version", "", "--tester", "tester-1", "--confirm"}},
		{"--version", []string{"builds", "test-notes", "create", "--app", "123456789", "--latest", "--version", "", "--locale", "en-US", "--whats-new", "Notes"}},
		{"--version", []string{"builds", "test-notes", "update", "--app", "123456789", "--latest", "--version", "", "--locale", "en-US", "--whats-new", "Notes"}},
		{"--platform", []string{"builds", "test-notes", "delete", "--app", "123456789", "--latest", "--platform", " ", "--locale", "en-US", "--confirm"}},
	} {
		t.Run(strings.Join(test.args[:3], " ")+" "+test.flag, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), test.args...)
			if code != cmd.ExitUsage || stdout != "" || !strings.Contains(stderr, test.flag+" must not be empty") {
				t.Fatalf("code=%d stdout=%q stderr=%q, want a refusal naming %s", code, stdout, stderr, test.flag)
			}
		})
	}
}
