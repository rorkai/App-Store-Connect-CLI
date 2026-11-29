package cmdtest

import (
	"context"
	"testing"

	webcmd "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestWebAppsMotionValidatesBeforeSession(t *testing.T) {
	setCmdtestHome(t)
	t.Cleanup(webcmd.SetResolveWebSession(func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
		t.Fatal("unexpected session resolution")
		return nil, "", nil
	}))
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"view"}, "--version-id is required"},
		{[]string{"set", "--high-motion", "true", "--confirm"}, "--version-id is required"},
		{[]string{"set", "--version-id", "version-1", "--confirm"}, "--high-motion is required"},
		{[]string{"set", "--version-id", "version-1", "--high-motion", "sometimes", "--confirm"}, "must be true or false"},
		{[]string{"set", "--version-id", "version-1", "--high-motion", "false"}, "--confirm is required"},
		{[]string{"set", "--version-id", "version-1", "--high-motion", "true", "--confirm", "--output", "yaml"}, `(got "yaml")`},
	} {
		assertUsageExitWithDeps(t, nil, append([]string{"web", "apps", "motion"}, tc.args...), tc.message)
	}
}
