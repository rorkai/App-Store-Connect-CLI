package cmdtest

import (
	"flag"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// Comma-separated list flags bound with shared.BindOnceCSVFlag must reject a
// repeated occurrence instead of silently keeping only the last one. These
// tests pin that contract end to end through the real command tree so the
// behavior cannot regress into silent data loss on a mutating command.

func TestRepeatedCSVFlagRejectedEndToEnd(t *testing.T) {
	isolateRepeatedCSVFlagEnv(t)

	stdout, stderr := captureOutput(t, func() {
		code := rootcmd.Run([]string{
			"profiles", "create",
			"--name", "Contract",
			"--profile-type", "IOS_APP_DEVELOPMENT",
			"--bundle", "BUNDLE_ID",
			"--certificate", "CERT_A",
			"--certificate", "CERT_B",
		}, "1.2.3")
		if code != rootcmd.ExitUsage {
			t.Fatalf("exit code = %d, want %d", code, rootcmd.ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}

	wantMessage := repeatedCSVFlagMessage("certificate", "CERT_A", "CERT_B")
	if !strings.Contains(stderr, wantMessage) {
		t.Fatalf("stderr = %q, want it to contain %q", stderr, wantMessage)
	}

	// The rejection is a flag parse failure, not a help request: `--help` exits
	// 0 and starts with the usage banner, so the first stderr line has to be the
	// concise flag error itself.
	firstLine, _, _ := strings.Cut(stderr, "\n")
	wantFirstLine := fmt.Sprintf("Error: invalid value %q for flag --certificate: %s", "CERT_B", wantMessage)
	if firstLine != wantFirstLine {
		t.Fatalf("first stderr line = %q, want %q", firstLine, wantFirstLine)
	}
}

// commandsThatOnlyRead are the last words of commands that take a
// comma-separated flag and change nothing at Apple. A command that lists is
// recognized by its shape.
var commandsThatOnlyRead = []string{
	"view", "info", "overview", "summarizations", "history", "items-list", "submissions-list", "submissions-get", "status", "coverage",
	"capabilities", "specs", "search", "logs", "query", "metrics", "cohorts", "days", "months", "current", "prices", "price-points",
	"equalizations", "adjusted-equalizations", "additional-price-tiers", "equalize", "assigned", "image", "placements",
	"queue-sizes", "queue-requests", "queue-sessions", "experiment-queue-sizes", "experiment-queue-requests",
	"rule-boolean-results", "rule-number-results", "rule-errors", "classic-matchmaking", "rule-based-matchmaking",
	"pull", "download", "export", "audit",
}

// A list flag given twice on a command that writes must not drop the first
// list. A new list flag is covered without being named here.
func TestListFlagsOnWritesRejectRepeatedUse(t *testing.T) {
	d, _, _ := newTestDeps(t, stubClient(t, asctest.NewRegistry(t)))
	checked := 0
	var walk func(path string, command *ffcli.Command)
	walk = func(path string, command *ffcli.Command) {
		lists := command.Name == "list" || command.Name == "count" || slices.Contains(commandsThatOnlyRead, command.Name)
		for _, sub := range command.Subcommands {
			lists = lists || sub.Name == "list"
			walk(path+" "+sub.Name, sub)
		}
		if lists || command.FlagSet == nil {
			return
		}
		command.FlagSet.VisitAll(func(f *flag.Flag) {
			usage := strings.ToLower(f.Usage)
			if shared.IsFlagAlias(f) || shared.IsRepeatableFlag(f) || strings.Contains(usage, " file") ||
				!strings.Contains(usage, "comma-separated") && f.Name != "prices" && f.Name != "scope" ||
				path == "asc apps info edit" && f.Name == "keywords" { // a text sent as written
				return
			}
			checked++
			if err := f.Value.Set("ONE"); err != nil {
				t.Errorf("%s --%s: %v", path, f.Name, err)
			}
			if err := f.Value.Set("TWO"); err == nil || err.Error() != repeatedCSVFlagMessage(f.Name, "ONE", "TWO") {
				t.Errorf("%s --%s given twice: err = %v, want a refusal", path, f.Name, err)
			}
		})
	}
	walk("asc", rootcmd.RootCommandWithDeps("test", d))
	if checked == 0 {
		t.Fatal("no list flags found")
	}
}

// An explicitly empty value stays a single occurrence, so the existing
// per-command validation still owns the outcome. This documents current
// behavior; the once-only binding does not change it.
func TestExplicitEmptyCSVFlagKeepsExistingValidation(t *testing.T) {
	t.Run("required flag reports missing input", func(t *testing.T) {
		isolateRepeatedCSVFlagEnv(t)

		assertUsageExit(t, []string{
			"profiles", "create",
			"--name", "Contract",
			"--profile-type", "IOS_APP_DEVELOPMENT",
			"--bundle", "BUNDLE_ID",
			"--certificate", "",
		}, "Error: --certificate is required")
	})

	t.Run("empty update flag stays a visited flag", func(t *testing.T) {
		isolateRepeatedCSVFlagEnv(t)

		assertUsageExitWithDeps(t, stubClient(t, asctest.NewRegistry(t)), []string{
			"nominations", "update",
			"--id", "NOMINATION_ID",
			"--submitted=false",
			"--locales", "",
		}, "Error: nominations update: --locales is required")
	})
}

func repeatedCSVFlagMessage(name, first, second string) string {
	return fmt.Sprintf(
		"--%s specified multiple times; pass one comma-separated list, for example --%s %q",
		name, name, first+","+second,
	)
}

func isolateRepeatedCSVFlagEnv(t *testing.T) {
	t.Helper()

	setCmdtestHome(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
}
