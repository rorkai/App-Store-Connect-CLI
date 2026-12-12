package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestLocalizationsRejectConflictingPlatforms(t *testing.T) {
	for _, args := range [][]string{
		{"list", "--app", "100000001"},
		{"create", "--app", "100000001", "--version", "1.2", "--locale", "en-US", "--description", "Text", "--if-exists", "update"},
	} {
		t.Run(args[0], func(t *testing.T) {
			resetReportFlags(t)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) {
				t.Fatal("conflicting platforms reached the client")
				return nil, nil
			}))
			argv := append([]string{"--error-format", "json", "localizations"}, args...)
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(append(argv, "--platform", "IOS", "--platform", "MAC_OS"), "test"); code != ExitUsage {
					t.Errorf("exit %d, want usage", code)
				}
			})
			var result struct{ Error jsonError }
			if stdout != "" || json.Unmarshal([]byte(stderr), &result) != nil || !strings.Contains(result.Error.Hint, "single --platform") {
				t.Errorf("stdout %q stderr %q", stdout, stderr)
			}
		})
	}
}
