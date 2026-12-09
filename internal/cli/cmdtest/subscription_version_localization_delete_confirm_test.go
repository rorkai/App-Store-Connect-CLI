package cmdtest

import (
	"errors"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestSubscriptionVersionLocalizationDeleteRequiresConfirmBeforeAuthOrHTTP(t *testing.T) {
	clearSubscriptionVersionAuth(t)

	clientFactoryCalled := false
	restore := shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) {
		clientFactoryCalled = true
		return nil, errors.New("client factory must not run before confirmation")
	})
	t.Cleanup(restore)

	stdout, stderr := captureOutput(t, func() {
		code := rootcmd.Run([]string{
			"subscriptions", "versions", "localizations", "delete",
			"--id", "loc-1",
		}, "1.2.3")
		if code != rootcmd.ExitUsage {
			t.Fatalf("exit code = %d, want %d", code, rootcmd.ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	const wantStderr = "Error: --confirm is required\n"
	if stderr != wantStderr {
		t.Fatalf("stderr = %q, want %q", stderr, wantStderr)
	}
	if clientFactoryCalled {
		t.Fatal("authenticated client factory ran before confirmation")
	}
}
