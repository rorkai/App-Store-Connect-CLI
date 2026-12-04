package cmdtest

import (
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// The unknown-child suggester is exercised here through the public Run entry
// point for the command groups telemetry ranks highest, so a registry change
// that renames a suggested target fails at the CLI surface, not only in the
// table-walking unit test.
func TestUnknownChildSuggestionsAcrossCommandGroups(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	tests := []struct {
		name       string
		args       []string
		wantStderr string
		deps       bool // the command is built on shared.Deps: run it on test deps
	}{
		{
			name: "versions",
			args: []string{"versions", "current"},
			wantStderr: "Error: unknown command `asc versions current`\n" +
				"Try:\n" +
				"  asc versions list --app APP_ID --latest\n" +
				"  asc versions view --version-id VERSION_ID\n" +
				"For help:\n" +
				"  asc versions --help\n",
			deps: true,
		},
		{
			name: "builds",
			args: []string{"builds", "status"},
			wantStderr: "Error: unknown command `asc builds status`\n" +
				"Try:\n" +
				"  asc builds info --app APP_ID --latest\n" +
				"  asc builds wait --app APP_ID --latest\n" +
				"For help:\n" +
				"  asc builds --help\n",
			deps: true,
		},
		{
			name: "subscriptions",
			args: []string{"subscriptions", "add"},
			wantStderr: "Error: unknown command `asc subscriptions add`\n" +
				"Try:\n" +
				"  asc subscriptions create --group-id GROUP_ID --reference-name NAME --product-id PRODUCT_ID --subscription-period PERIOD\n" +
				"For help:\n" +
				"  asc subscriptions --help\n",
		},
		{
			name: "testflight groups",
			args: []string{"testflight", "groups", "create-group"},
			deps: true,
			wantStderr: "Error: unknown command `asc testflight groups create-group`\n" +
				"Try:\n" +
				"  asc testflight groups create --app APP_ID --name NAME\n" +
				"For help:\n" +
				"  asc testflight groups --help\n",
		},
		{
			name: "iap",
			args: []string{"iap", "localizations"},
			wantStderr: "Error: unknown command `asc iap localizations`\n" +
				"Try:\n" +
				"  asc iap versions list --iap-id IAP_ID\n" +
				"  asc iap versions localizations list --version-id VERSION_ID\n" +
				"  asc iap versions localizations create --version-id VERSION_ID --locale LOCALE --name NAME\n" +
				"For help:\n" +
				"  asc iap --help\n",
		},
		{
			name: "metadata",
			args: []string{"metadata", "get"},
			deps: true,
			wantStderr: "Error: unknown command `asc metadata get`\n" +
				"Try:\n" +
				"  asc metadata pull --app APP_ID --version VERSION --dir ./metadata\n" +
				"  asc apps info view --app APP_ID\n" +
				"For help:\n" +
				"  asc metadata --help\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr string
			if test.deps {
				var code int
				stdout, stderr, code = runWithDeps(t, nil, test.args...)
				if code != rootcmd.ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, rootcmd.ExitUsage)
				}
			} else {
				stdout, stderr = captureOutput(t, func() {
					if code := rootcmd.Run(test.args, "1.2.3"); code != rootcmd.ExitUsage {
						t.Fatalf("Run() exit code = %d, want %d", code, rootcmd.ExitUsage)
					}
				})
			}

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
		})
	}
}

func TestUnknownChildSuggesterLeavesGroupHelpUnchanged(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	for _, group := range [][]string{{"versions"}, {"apps"}, {"testflight", "groups"}} {
		t.Run(strings.Join(group, " "), func(t *testing.T) {
			args := append(append([]string{}, group...), "--help")
			stdout, stderr := captureOutput(t, func() {
				if code := rootcmd.Run(args, "1.2.3"); code != rootcmd.ExitSuccess {
					t.Fatalf("Run() exit code = %d, want %d", code, rootcmd.ExitSuccess)
				}
			})

			if stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			}
			if !strings.Contains(stdout, "SUBCOMMANDS") {
				t.Fatalf("stdout does not render the group help: %q", stdout)
			}
			for _, banned := range []string{"Try:", "Common tasks:", "For help:", "unknown command"} {
				if strings.Contains(stdout, banned) {
					t.Fatalf("group help leaks the recovery block %q: %q", banned, stdout)
				}
			}
		})
	}
}
