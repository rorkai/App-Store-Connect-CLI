package storekit

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/99designs/keyring"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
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
			t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "")
			chdirTempRepo(t)
			t.Cleanup(storekitapi.SetKeyringForTest(keyring.NewArrayKeyring(nil)))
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
				cmd := authLoginCommand(&shared.Deps{IO: &shared.IO{Out: &stdout, ErrOut: &bytes.Buffer{}}})
				args := append([]string{"--name", login.profile, "--issuer-id", "ISSUER", "--bundle-id", "com.example.app", "--key-id", "KEY", "--private-key", keyPath, "--skip-validation"}, store.flags...)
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

// Storing the only profile of a repo config in the keychain empties that config.
// The default still belongs there, and the global config that other folders use
// keeps its own, also when that is a profile with the same name.
func TestAuthLoginKeepsTheDefaultOfEachConfig(t *testing.T) {
	for _, globalDefault := range []string{"work", "client"} {
		t.Run("global default "+globalDefault, func(t *testing.T) {
			testAuthLoginKeepsTheDefaultOfEachConfig(t, globalDefault)
		})
	}
}

func testAuthLoginKeepsTheDefaultOfEachConfig(t *testing.T, globalDefault string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "")
	chdirTempRepo(t)
	t.Cleanup(storekitapi.SetKeyringForTest(keyring.NewArrayKeyring(nil)))
	keyPath := filepath.Join(home, "key.p8")
	if err := os.WriteFile(keyPath, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	credentials := storekitapi.Credentials{KeyID: "KEY", IssuerID: "ISSUER", PrivateKeyPath: keyPath, BundleID: "com.example.app"}
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	repoPath, err := config.LocalPath()
	if err != nil {
		t.Fatal(err)
	}
	defaults := map[string]string{globalPath: globalDefault, repoPath: "client"}
	for path, name := range defaults {
		if err := storekitapi.StoreCredentialsConfigAt(name, credentials, path); err != nil {
			t.Fatal(err)
		}
	}

	var stdout bytes.Buffer
	cmd := authLoginCommand(&shared.Deps{IO: &shared.IO{Out: &stdout, ErrOut: &bytes.Buffer{}}})
	if err := cmd.FlagSet.Parse([]string{"--name", "client", "--key-id", "KEY", "--issuer-id", "ISSUER", "--bundle-id", "com.example.app", "--private-key", keyPath, "--skip-validation"}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Exec(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout.String(), "Default profile") {
		t.Errorf("login reports a change although 'client' was already the default here: %q", stdout.String())
	}
	for path, name := range defaults {
		cfg, err := config.LoadAt(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.StoreKit.DefaultKeyName != name {
			t.Errorf("default in %s = %q, want %q", path, cfg.StoreKit.DefaultKeyName, name)
		}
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
