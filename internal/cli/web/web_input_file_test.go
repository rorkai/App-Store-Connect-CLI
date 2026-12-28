package web

import (
	"context"
	"errors"
	"os"
	"runtime"
	"testing"

	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// The neighbour without the space is invalid for every command, so reading it
// instead of the named file stops the command before the session.
func TestWebInputFileFlagsReadTheExactFileName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("trailing spaces are not portable in Windows file names")
	}
	original := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = original })
	errSessionReached := errors.New("session reached")
	resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
		return nil, "", errSessionReached
	}
	for _, test := range []struct {
		name, content string
		args          []string
	}{
		{"age ratings", `{"advertising":false}`, []string{"apps", "age-ratings", "edit", "--id", "declaration-1", "--input"}},
		{"medical device region", `{"declaration":false}`, []string{"apps", "medical-device", "region", "set", "--app", "app-1", "--region", "GBR", "--input"}},
		{"sandbox entitlements", `{"com.apple.security.network.client":"Downloads a film."}`, []string{"review", "sandbox-entitlements", "apply", "--version-id", "version-1", "--file"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for name, content := range map[string]string{"input.json ": test.content, "input.json": "{}"} {
				if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			d, _, stderr := newWebTestDeps()
			err := NewWebCommand(d).ParseAndRun(context.Background(), append(test.args, "input.json ", "--confirm", "--output", "json"))
			if !errors.Is(err, errSessionReached) {
				t.Fatalf("error = %v, stderr = %q; want the named file read and the session reached", err, stderr)
			}
		})
	}
}
