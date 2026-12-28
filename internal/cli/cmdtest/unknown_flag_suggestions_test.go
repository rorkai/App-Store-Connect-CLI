package cmdtest

import (
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// TestUnknownFlagSuggestsTheIntendedFlag covers the unknown flag spellings
// telemetry reports most often. Each case asserts the complete stderr, so a
// suggestion cannot regress into a usage dump or a wrong flag, and the
// invocation still fails as a usage error before any HTTP request.
func TestUnknownFlagSuggestsTheIntendedFlag(t *testing.T) {
	setupUsageExitCodeEnv(t)
	asctest.NewRegistry(t).Install()

	tests := []struct {
		name string
		args []string
		want string
		deps bool
	}{
		{
			name: "review submissions-get --app",
			args: []string{"review", "submissions-get", "--app", "PRIVATE_VALUE"},
			want: "Error: unknown flag `--app` for `asc review submissions-get`\n" +
				"Pass --id SUBMISSION_ID. Find review submissions with asc review submissions-list --app APP_ID.\n" +
				"For help:\n  asc review submissions-get --help\n",
		},
		{
			name: "builds groups list --app",
			args: []string{"builds", "groups", "list", "--app", "PRIVATE_VALUE"},
			want: "Error: unknown flag `--app` for `asc builds groups list`\n" +
				"List the app's groups with asc testflight groups list --app APP_ID. For one build, use asc builds groups list --build-id BUILD_ID. Find build IDs with asc builds list --app APP_ID.\n" +
				"For help:\n  asc builds groups list --help\n",
			deps: true,
		},
		{
			name: "bundle-ids capabilities list --bundles",
			args: []string{"bundle-ids", "capabilities", "list", "--bundles", "PRIVATE_VALUE"},
			want: "Error: unknown flag `--bundles` for `asc bundle-ids capabilities list`\n" +
				"Try:\n  --bundle\n" +
				"For help:\n  asc bundle-ids capabilities list --help\n",
		},
		{
			name: "builds upload --file",
			args: []string{"builds", "upload", "--app", "app-1", "--file", "PRIVATE_VALUE"},
			want: "Error: unknown flag `--file` for `asc builds upload`\n" +
				"Try:\n  --ipa\n  --pkg\n" +
				"For help:\n  asc builds upload --help\n",
			deps: true,
		},
		{
			name: "profiles list --profile-id",
			args: []string{"profiles", "list", "--profile-id", "PRIVATE_VALUE"},
			want: "Error: unknown flag `--profile-id` for `asc profiles list`\n" +
				"Try:\n  --id\n" +
				"For help:\n  asc profiles list --help\n",
		},
		{
			name: "single-dash spelling",
			args: []string{"review", "submissions-get", "-app", "PRIVATE_VALUE"},
			want: "Error: unknown flag `-app` for `asc review submissions-get`\n" +
				"Pass --id SUBMISSION_ID. Find review submissions with asc review submissions-list --app APP_ID.\n" +
				"For help:\n  asc review submissions-get --help\n",
		},
		{
			name: "inline value is never echoed",
			args: []string{"review", "submissions-get", "--app=PRIVATE_VALUE"},
			want: "Error: unknown flag `--app` for `asc review submissions-get`\n" +
				"Pass --id SUBMISSION_ID. Find review submissions with asc review submissions-list --app APP_ID.\n" +
				"For help:\n  asc review submissions-get --help\n",
		},
		{
			name: "a path-valued --output answers --path",
			args: []string{"testflight", "testers", "export", "--app", "app-1", "--path", "PRIVATE_VALUE"},
			deps: true,
			want: "Error: unknown flag `--path` for `asc testflight testers export`\n" +
				"Try:\n  --output\n" +
				"For help:\n  asc testflight testers export --help\n",
		},
		{
			name: "signing resign --path names both path flags",
			args: []string{"signing", "resign", "--ipa", "in.ipa", "--path", "PRIVATE_VALUE"},
			want: "Error: unknown flag `--path` for `asc signing resign`\n" +
				"Try:\n  --ipa\n  --output\n" +
				"For help:\n  asc signing resign --help\n",
			deps: true,
		},
		{
			name: "pkg-info --pkg",
			args: []string{"pkg-info", "--pkg", "PRIVATE_VALUE"},
			want: "Error: unknown flag `--pkg` for `asc pkg-info`\n" +
				"Try:\n  --path\n" +
				"For help:\n  asc pkg-info --help\n",
		},
		{
			name: "a format-only --output does not answer --path",
			args: []string{"apps", "list", "--path", "PRIVATE_VALUE"},
			want: "Error: unknown flag `--path` for `asc apps list`\n" +
				"For help:\n  asc apps list --help\n",
			deps: true,
		},
		{
			name: "no comparable flag leaves the Try block out",
			args: []string{"categories", "list", "--unrelated", "PRIVATE_VALUE"},
			want: "Error: unknown flag `--unrelated` for `asc categories list`\n" +
				"For help:\n  asc categories list --help\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var code int
			var stdout, stderr string
			if test.deps {
				stdout, stderr, code = runWithDeps(t, nil, test.args...)
			} else {
				stdout, stderr = captureOutput(t, func() {
					code = rootcmd.Run(test.args, "5.6.0")
				})
			}
			if code != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, rootcmd.ExitUsage, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if stderr != test.want {
				t.Fatalf("stderr = %q, want %q", stderr, test.want)
			}
			if strings.Contains(stderr, "PRIVATE_VALUE") {
				t.Fatalf("stderr leaked the flag value: %q", stderr)
			}
		})
	}
}

// TestUnknownFlagSuggestionsLeaveHelpUnchanged keeps the suggestion block on
// the failure path only: explicit help still renders the command's own flags on
// stdout with a success exit code and no recovery block.
func TestUnknownFlagSuggestionsLeaveHelpUnchanged(t *testing.T) {
	setupUsageExitCodeEnv(t)

	for _, command := range [][]string{
		{"submit", "status"},
		{"builds", "groups", "list"},
		{"categories", "list"},
	} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			args := append(append([]string{}, command...), "--help")
			var code int
			stdout, stderr := captureOutput(t, func() {
				code = rootcmd.Run(args, "5.6.0")
			})
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr)
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			}
			if !strings.Contains(stdout, "--output") {
				t.Fatalf("stdout = %q, want the command's flag list", stdout)
			}
			if strings.Contains(stdout, "Try:") || strings.Contains(stdout, "unknown flag") {
				t.Fatalf("help output gained a recovery block: %q", stdout)
			}
		})
	}
}
