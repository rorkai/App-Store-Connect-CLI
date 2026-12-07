package cmdtest

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/registry"
)

type countingBlockedTransport struct{ requests *atomic.Int64 }

func (b countingBlockedTransport) RoundTrip(*http.Request) (*http.Response, error) {
	b.requests.Add(1)
	return nil, errors.New("network is blocked in this test")
}

// TestEveryLimitFlagRejectsANegativeValueAsUsage runs every command that
// exposes an integer --limit with --limit -1 and nothing else. Each must fail
// with exit code 2 before any credential lookup or request, so a new command
// cannot forward an unchecked --limit to a remote API and report Apple's 400
// as a runtime failure.
func TestEveryLimitFlagRejectsANegativeValueAsUsage(t *testing.T) {
	setupUsageExitCodeEnv(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")

	var requests atomic.Int64
	blocked := countingBlockedTransport{requests: &requests}
	originalTransport := http.DefaultTransport
	http.DefaultTransport = blocked
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	// These commands check a required flag first, so the bare invocation
	// reports that flag; it is still a usage error before any request.
	requiredFlagFirst := map[string]string{
		"ads change-history view":                   "--detail-id",
		"cloudkit logs":                             "--container",
		"cloudkit records changes":                  "--container",
		"cloudkit records query":                    "--container",
		"cloudkit zones changes":                    "--container",
		"optimize keywords discover":                "--app",
		"search":                                    "search query",
		"web xcode-cloud workflows options schemes": "--product-id",
	}

	var paths [][]string
	var walk func(cmd *ffcli.Command, path []string)
	walk = func(cmd *ffcli.Command, path []string) {
		path = append(append([]string{}, path...), cmd.Name)
		if len(cmd.Subcommands) == 0 {
			if cmd.FlagSet == nil {
				return
			}
			if f := cmd.FlagSet.Lookup("limit"); f != nil {
				if getter, ok := f.Value.(flag.Getter); ok {
					if _, isInt := getter.Get().(int); isInt {
						paths = append(paths, path)
					}
				}
			}
			return
		}
		for _, sub := range cmd.Subcommands {
			walk(sub, path)
		}
	}
	for _, cmd := range registry.NewCatalog("test").All() {
		walk(cmd, nil)
	}
	if len(paths) == 0 {
		t.Fatal("found 0 commands with --limit; contract test would pass vacuously")
	}

	matchedRequiredFirst := map[string]bool{}
	for _, path := range paths {
		name := strings.Join(path, " ")
		t.Run(name, func(t *testing.T) {
			requests.Store(0)
			args := append(append([]string{}, path...), "--limit", "-1")
			var depsStderr string
			var runErr error
			_, stderr := captureOutput(t, func() {
				defer func() {
					if r := recover(); r != nil {
						runErr = fmt.Errorf("command reached an App Store Connect client: %v", r)
					}
				}()
				_, depsStderr, runErr = runRootWithHTTPTransport(t, nil, blocked, args...)
			})
			if got := rootcmd.ExitCodeFromError(runErr); got != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitUsage, runErr)
			}
			if n := requests.Load(); n != 0 {
				t.Fatalf("sent %d HTTP requests before rejecting --limit -1", n)
			}
			var errorLine string
			for _, line := range strings.Split(stderr+depsStderr, "\n") {
				if strings.HasPrefix(line, "Error: ") {
					errorLine = line
					break
				}
			}
			want := "--limit"
			if required, ok := requiredFlagFirst[name]; ok && !strings.Contains(errorLine, want) {
				matchedRequiredFirst[name] = true
				want = required
			}
			if !strings.Contains(errorLine, want) {
				t.Fatalf("first Error line = %q, want it to name %s", errorLine, want)
			}
		})
	}
	for name := range requiredFlagFirst {
		if !matchedRequiredFirst[name] {
			t.Errorf("%q now reports --limit first; remove it from requiredFlagFirst", name)
		}
	}
}
