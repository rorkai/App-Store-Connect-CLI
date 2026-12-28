package ads

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/99designs/keyring"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleads"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestAuthLoginNamesTheDefaultProfileItReplaces(t *testing.T) {
	for _, store := range []struct {
		name  string
		flags []string
	}{
		{name: "keychain"},
		{name: "config file", flags: []string{"--bypass-keychain"}},
		{name: "local config file", flags: []string{"--bypass-keychain", "--local"}},
	} {
		t.Run(store.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("ASC_CONFIG_PATH", "")
			t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "")
			chdirTempRepo(t)
			t.Cleanup(appleads.SetKeyringForTest(keyring.NewArrayKeyring(nil)))
			keyPath := filepath.Join(home, "key.pem")
			if err := os.WriteFile(keyPath, []byte("key"), 0o600); err != nil {
				t.Fatal(err)
			}

			for _, login := range []struct{ profile, want string }{
				{"work", "Default profile set to 'work'\n"},
				{"client", "Default profile set to 'client' (was 'work')\n"},
				{"client", ""},
			} {
				var stdout bytes.Buffer
				cmd := newAuthLoginCommand(&shared.Deps{IO: &shared.IO{Out: &stdout, ErrOut: &bytes.Buffer{}}})
				args := append([]string{"--name", login.profile, "--client-id", "CLIENT", "--team-id", "TEAM", "--key-id", "KEY", "--private-key", keyPath, "--skip-validation"}, store.flags...)
				if err := cmd.FlagSet.Parse(args); err != nil {
					t.Fatal(err)
				}
				if err := cmd.Exec(context.Background(), nil); err != nil {
					t.Fatalf("login as %q: %v", login.profile, err)
				}
				if _, got, _ := strings.Cut(stdout.String(), "\n"); got != login.want {
					t.Errorf("login as %q printed %q after the success line, want %q", login.profile, got, login.want)
				}
			}
		})
	}
}

// chdirTempRepo changes to a temporary repo. Without .git, the search for a
// repo config goes on above the temporary folder.
func chdirTempRepo(t *testing.T) {
	t.Helper()
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
}
