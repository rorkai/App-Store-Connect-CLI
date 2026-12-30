package auth

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/99designs/keyring"

	authsvc "github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

const (
	defaultNameTestKeyID    = "39MX87M9Y4"
	defaultNameTestIssuerID = "69a6de00-aaaa-bbbb-cccc-123456789abc"
)

// runLocalLogin runs `auth login --bypass-keychain --local` against the temp
// repo's ./.asc/config.json, so no host configuration or keychain is touched.
func runLocalLogin(t *testing.T, args ...string) (string, error) {
	d := newAuthTestDeps()
	t.Helper()

	cmd := newAuthLoginCommand(d)
	parsed := append([]string{
		"--bypass-keychain",
		"--local",
		"--key-id", defaultNameTestKeyID,
		"--issuer-id", defaultNameTestIssuerID,
		"--private-key", writeTempECDSAKeyFile(t),
	}, args...)
	if err := cmd.FlagSet.Parse(parsed); err != nil {
		t.Fatalf("Parse() error: %v", err)
	}

	var runErr error
	_, stderr := captureAuthOutput(t, d, func() {
		runErr = cmd.Exec(context.Background(), []string{})
	})
	return stderr, runErr
}

func localProfileNames(t *testing.T, repo string) []string {
	t.Helper()

	cfg, err := config.LoadAt(filepath.Join(repo, ".asc", "config.json"))
	if err != nil {
		t.Fatalf("LoadAt() error: %v", err)
	}
	names := make([]string, 0, len(cfg.Keys))
	for _, key := range cfg.Keys {
		names = append(names, key.Name)
	}
	return names
}

func isolateLoginEnv(t *testing.T, repo string) {
	t.Helper()
	clearResolvedAuthEnv(t)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(repo, "config.json"))
}

func TestAuthLoginWithoutNameUsesDefaultWhenNoProfilesExist(t *testing.T) {
	withTempRepo(t, func(repo string) {
		isolateLoginEnv(t, repo)

		if _, err := runLocalLogin(t); err != nil {
			t.Fatalf("Exec() error: %v", err)
		}

		if got := localProfileNames(t, repo); len(got) != 1 || got[0] != defaultLoginProfileName {
			t.Fatalf("expected a single %q profile, got %v", defaultLoginProfileName, got)
		}
	})
}

func TestAuthLoginWithoutNameUsesTheSelectedProfileName(t *testing.T) {
	withTempRepo(t, func(repo string) {
		isolateLoginEnv(t, repo)
		t.Setenv("ASC_PROFILE", "ci")

		if _, err := runLocalLogin(t); err != nil {
			t.Fatalf("Exec() error: %v", err)
		}

		if got := localProfileNames(t, repo); len(got) != 1 || got[0] != "ci" {
			t.Fatalf("profiles = %v, want the profile later commands select", got)
		}
	})
}

func TestAuthLoginWithoutNameRefusesToGuessWhenProfilesExist(t *testing.T) {
	withTempRepo(t, func(repo string) {
		isolateLoginEnv(t, repo)

		if _, err := runLocalLogin(t, "--name", "Work $1"); err != nil {
			t.Fatalf("seed login error: %v", err)
		}
		if _, err := runLocalLogin(t, "--name", "Client"); err != nil {
			t.Fatalf("seed login error: %v", err)
		}
		before, err := os.ReadFile(filepath.Join(repo, ".asc", "config.json"))
		if err != nil {
			t.Fatalf("ReadFile() error: %v", err)
		}

		stderr, err := runLocalLogin(t)
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("expected a usage error (exit 2), got %v", err)
		}
		assertAuthDiagnostic(t, err, shared.DiagnosticRequiredInputMissing, "--name")
		update := "one of those names"
		if quoted, ok := shared.ShellQuoteFlagValue("Work $1"); ok {
			update = quoted
		}
		for _, want := range []string{"Work", "Client", "re-run with --name " + update + " to update"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("expected stderr to contain %q, got %q", want, stderr)
			}
		}

		after, err := os.ReadFile(filepath.Join(repo, ".asc", "config.json"))
		if err != nil {
			t.Fatalf("ReadFile() error: %v", err)
		}
		if string(after) != string(before) {
			t.Fatalf("expected stored profiles to be unchanged")
		}
	})
}

func TestAuthLoginNameConflictHintNamesOnlyTheStoredProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	isolateLoginEnv(t, home)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	keyPath := writeTempECDSAKeyFile(t)
	const inWords = "Remove only the existing profile by passing its name to the --name flag of asc auth logout, then retry."
	expandable := inWords
	if quoted, ok := shared.ShellQuoteFlagValue("work$HOME"); ok {
		expandable = "Remove the existing profile with `asc auth logout --name " + quoted + " --confirm` and retry."
	}
	for name, want := range map[string]string{"work$HOME": expandable, "work\u202e": inWords} {
		// Two stored spellings of one name with different keys make the login
		// ambiguous.
		kr := keyring.NewArrayKeyring(nil)
		for item, keyID := range map[string]string{name: "STORED1234", " " + name: "LEGACY1234"} {
			data, err := json.Marshal(map[string]string{"key_id": keyID, "issuer_id": defaultNameTestIssuerID, "private_key_path": keyPath})
			if err != nil {
				t.Fatal(err)
			}
			if err := kr.Set(keyring.Item{Key: "asc:credential:" + item, Data: data}); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(authsvc.SetKeyringForTest(kr))
		cmd := newAuthLoginCommand(newAuthTestDeps())
		if err := cmd.FlagSet.Parse([]string{"--name", name, "--key-id", defaultNameTestKeyID, "--issuer-id", defaultNameTestIssuerID, "--private-key", keyPath, "--skip-validation"}); err != nil {
			t.Fatal(err)
		}
		err := cmd.Exec(context.Background(), nil)
		var hinted *shared.HintedError
		if !errors.As(err, &hinted) || hinted.Hint != want {
			t.Errorf("error for %q = %v, want hint %q", name, err, want)
		}
		if keys, err := kr.Keys(); err != nil || len(keys) != 2 {
			t.Errorf("keychain items = %q, %v, want both kept", keys, err)
		}
	}
}

func TestAuthLoginWithoutNameRefusesWhenOnlyALegacyCredentialExists(t *testing.T) {
	withTempRepo(t, func(repo string) {
		isolateLoginEnv(t, repo)

		path := filepath.Join(repo, ".asc", "config.json")
		if err := config.SaveAt(path, &config.Config{KeyID: "LEGACY1234", IssuerID: defaultNameTestIssuerID}); err != nil {
			t.Fatalf("SaveAt() error: %v", err)
		}

		stderr, err := runLocalLogin(t)
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("expected a usage error, got %v", err)
		}
		if !strings.Contains(stderr, "re-run with --name default to update that profile") {
			t.Fatalf("expected the legacy credential to be listed as default, got %q", stderr)
		}
	})
}

func TestAuthLoginWithoutNameListsKeychainProfiles(t *testing.T) {
	d := newAuthTestDeps()
	withTempRepo(t, func(repo string) {
		clearResolvedAuthEnv(t)
		t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(repo, "config.json"))
		restore := SetListCredentialSummaries(func() ([]authsvc.Credential, error) {
			return []authsvc.Credential{{Name: "Personal"}, {Name: "Client"}, {Name: "Personal"}}, nil
		})
		t.Cleanup(restore)

		cmd := newAuthLoginCommand(d)
		if err := cmd.FlagSet.Parse([]string{
			"--key-id", defaultNameTestKeyID,
			"--issuer-id", defaultNameTestIssuerID,
			"--private-key", writeTempECDSAKeyFile(t),
		}); err != nil {
			t.Fatalf("Parse() error: %v", err)
		}

		var runErr error
		_, stderr := captureAuthOutput(t, d, func() {
			runErr = cmd.Exec(context.Background(), []string{})
		})
		if !errors.Is(runErr, flag.ErrHelp) {
			t.Fatalf("expected a usage error, got %v", runErr)
		}
		if !strings.Contains(stderr, "(Personal, Client)") {
			t.Fatalf("expected each keychain profile listed once, got %q", stderr)
		}
	})
}

func TestAuthLoginNamesTheDefaultProfileItReplaces(t *testing.T) {
	keyPath := writeTempECDSAKeyFile(t)
	for store, bypassKeychain := range map[string]string{"keychain": "0", "config file": "1"} {
		t.Run(store, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			isolateLoginEnv(t, home)
			t.Setenv("ASC_BYPASS_KEYCHAIN", bypassKeychain)
			t.Cleanup(authsvc.SetKeyringForTest(keyring.NewArrayKeyring(nil)))
			login := func(name string) string {
				t.Helper()
				d := newAuthTestDeps()
				cmd := newAuthLoginCommand(d)
				if err := cmd.FlagSet.Parse([]string{"--name", name, "--key-id", defaultNameTestKeyID, "--issuer-id", defaultNameTestIssuerID, "--private-key", keyPath, "--skip-validation"}); err != nil {
					t.Fatal(err)
				}
				var err error
				stdout, _ := captureAuthOutput(t, d, func() { err = cmd.Exec(context.Background(), nil) })
				if err != nil {
					t.Fatalf("login as %q: %v", name, err)
				}
				return stdout
			}

			login("work")
			if got := login("client"); !strings.Contains(got, "Default profile set to 'client' (was 'work')") {
				t.Errorf("output of a login that replaced the default = %q, want it to name both profiles", got)
			}
			// Storing the default profile again, for example with a new key,
			// leaves the default as it is.
			if got := login("client"); strings.Contains(got, "Default profile") {
				t.Errorf("output of a login to the default profile = %q, want no default change", got)
			}
		})
	}
}

// Storing the only profile of a repo config in the keychain empties that config.
// The default still belongs there, and the global config that other folders use
// keeps its own, also when that is a profile with the same name.
func TestAuthLoginKeepsTheDefaultOfEachConfig(t *testing.T) {
	keyPath := writeTempECDSAKeyFile(t)
	for _, globalDefault := range []string{"work", "client"} {
		t.Run("global default "+globalDefault, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			isolateLoginEnv(t, home)
			t.Setenv("ASC_CONFIG_PATH", "")
			t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
			// Without .git, the search for a repo config goes on above this folder.
			repo := t.TempDir()
			if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Chdir(repo)
			t.Cleanup(authsvc.SetKeyringForTest(keyring.NewArrayKeyring(nil)))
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
				if err := authsvc.StoreCredentialsConfigAt(name, defaultNameTestKeyID, defaultNameTestIssuerID, keyPath, path); err != nil {
					t.Fatal(err)
				}
			}

			d := newAuthTestDeps()
			cmd := newAuthLoginCommand(d)
			if err := cmd.FlagSet.Parse([]string{"--name", "client", "--key-id", defaultNameTestKeyID, "--issuer-id", defaultNameTestIssuerID, "--private-key", keyPath, "--skip-validation"}); err != nil {
				t.Fatal(err)
			}
			stdout, _ := captureAuthOutput(t, d, func() { err = cmd.Exec(context.Background(), nil) })
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(stdout, "Default profile") {
				t.Errorf("login reports a change although 'client' was already the default here: %q", stdout)
			}
			for path, name := range defaults {
				cfg, err := config.LoadAt(path)
				if err != nil {
					t.Fatal(err)
				}
				if cfg.DefaultKeyName != name {
					t.Errorf("default in %s = %q, want %q", path, cfg.DefaultKeyName, name)
				}
			}
		})
	}
}

func TestAuthLoginWarnsWhenTheFolderUsesOtherCredentials(t *testing.T) {
	keyPath := writeTempECDSAKeyFile(t)
	for name, test := range map[string]struct {
		login        string
		folderConfig config.Config
		wantWarning  string
	}{
		"own credentials":         {"client", config.Config{KeyID: "OLDKEY", IssuerID: defaultNameTestIssuerID, PrivateKeyPath: keyPath}, "asc reads FOLDER instead of"},
		"same profile, old key":   {"client", config.Config{DefaultKeyName: "client", KeyID: "OLDKEY", IssuerID: defaultNameTestIssuerID, PrivateKeyPath: keyPath}, "asc reads FOLDER instead of"},
		"same profile, same key":  {"client", config.Config{DefaultKeyName: "client", KeyID: defaultNameTestKeyID, IssuerID: defaultNameTestIssuerID, PrivateKeyPath: keyPath}, ""},
		"only the same default":   {"client", config.Config{DefaultKeyName: "client"}, ""},
		"only another default":    {"client", config.Config{DefaultKeyName: "work"}, "from FOLDER, which names 'work'; to make 'client' the default here, run asc auth switch --name client in this folder. ASC_PROFILE, when set, still"},
		"name no shell can quote": {"client\u202e", config.Config{DefaultKeyName: "work"}, "to make 'client' the default here, pass its name to the --name flag of asc auth switch in this folder."},
		"other settings":          {"client", config.Config{AppID: "123"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			withTempRepo(t, func(string) {
				home := t.TempDir()
				t.Setenv("HOME", home)
				t.Setenv("USERPROFILE", home)
				isolateLoginEnv(t, home)
				t.Setenv("ASC_CONFIG_PATH", "")
				folderPath, err := config.LocalPath()
				if err != nil {
					t.Fatal(err)
				}
				if err := config.SaveAt(folderPath, &test.folderConfig); err != nil {
					t.Fatal(err)
				}

				d := newAuthTestDeps()
				cmd := newAuthLoginCommand(d)
				if err := cmd.FlagSet.Parse([]string{"--name", test.login, "--key-id", defaultNameTestKeyID, "--issuer-id", defaultNameTestIssuerID, "--private-key", keyPath, "--bypass-keychain", "--skip-validation"}); err != nil {
					t.Fatal(err)
				}
				_, stderr := captureAuthOutput(t, d, func() { err = cmd.Exec(context.Background(), nil) })
				if err != nil {
					t.Fatal(err)
				}
				want := strings.ReplaceAll(test.wantWarning, "FOLDER", folderPath)
				if !strings.Contains(stderr, want) || (want == "" && strings.Contains(stderr, "Warning: in this folder")) {
					t.Errorf("stderr = %q, want folder warning %q", stderr, want)
				}
			})
		})
	}
}
