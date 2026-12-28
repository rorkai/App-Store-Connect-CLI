package web

import (
	"context"
	"errors"
	"os"
	"runtime"
	"testing"

	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// The neighbour without the space is a file that is invalid for every command,
// so using it instead of the named path stops the command before the session.
// A row without content names a directory to create.
func TestWebPathFlagsUseTheExactName(t *testing.T) {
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
		{"age ratings", `{"advertising":false}`, []string{"apps", "age-ratings", "edit", "--id", "declaration-1", "--confirm", "--input"}},
		{"medical device region", `{"declaration":false}`, []string{"apps", "medical-device", "region", "set", "--app", "app-1", "--region", "GBR", "--confirm", "--input"}},
		{"sandbox entitlements", `{"com.apple.security.network.client":"Downloads a film."}`, []string{"review", "sandbox-entitlements", "apply", "--version-id", "version-1", "--confirm", "--file"}},
		{"xcode cloud workflow", `{"name":"Release"}`, []string{"xcode-cloud", "workflows", "create", "--product-id", "product-1", "--file"}},
		{"xcode cloud workflow patch", `{"name":"Release"}`, []string{"xcode-cloud", "workflows", "edit", "--product-id", "product-1", "--workflow-id", "workflow-1", "--patch-file"}},
		{"team API key", "", []string{"api-keys", "create", "--name", "CI", "--output-dir"}},
		{"individual API key", "", []string{"api-keys", "create-individual", "--user-id", "user-1", "--confirm", "--output-dir"}},
		{"sign-in key", "", []string{"sign-in-keys", "download", "--key-id", "KEY1234567", "--confirm", "--output-dir"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for name, content := range map[string]string{"input.json ": test.content, "input.json": "not JSON"} {
				if content == "" {
					continue
				}
				if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			d, _, stderr := newWebTestDeps()
			err := NewWebCommand(d).ParseAndRun(context.Background(), append(test.args, "input.json ", "--output", "json"))
			if !errors.Is(err, errSessionReached) {
				t.Fatalf("error = %v, stderr = %q; want the named file read and the session reached", err, stderr)
			}
		})
	}
}
