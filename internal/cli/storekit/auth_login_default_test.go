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
			t.Chdir(t.TempDir())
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

// Storing the only profile of a repo config in the keychain empties that config,
// so the default is saved in the global one, which had another default.
func TestAuthLoginNamesTheGlobalDefaultWhenItEmptiesARepoConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "")
	t.Chdir(t.TempDir())
	t.Cleanup(storekitapi.SetKeyringForTest(keyring.NewArrayKeyring(nil)))
	keyPath := filepath.Join(home, "key.p8")
	if err := os.WriteFile(keyPath, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	credentials := storekitapi.Credentials{KeyID: "KEY", IssuerID: "ISSUER", PrivateKeyPath: keyPath, BundleID: "com.example.app"}
	for name, find := range map[string]func() (string, error){"work": config.GlobalPath, "client": config.LocalPath} {
		path, err := find()
		if err != nil {
			t.Fatal(err)
		}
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
	if want := "Default profile set to 'client' (was 'work')\n"; !strings.HasSuffix(stdout.String(), want) {
		t.Errorf("login output = %q, want it to end with %q", stdout.String(), want)
	}
}
