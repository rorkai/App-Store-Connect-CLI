package storekit

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/99designs/keyring"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

func TestStoredCredentialNeverMarshalsPrivateKeyMaterial(t *testing.T) {
	stored := StoredCredential{
		Credentials: Credentials{PrivateKeyPEM: "TOP-SECRET-PEM", PrivateKeyPath: "/secret/key.p8"},
		Name:        "Primary",
		Source:      "keychain",
	}
	data, err := json.Marshal(stored)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if string(data) == "" || containsAny(string(data), "TOP-SECRET-PEM", "/secret/key.p8", "PrivateKeyPEM") {
		t.Fatalf("marshaled credential leaked private key material: %s", data)
	}
}

func TestConfigCredentialLifecycle(t *testing.T) {
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", path)
	credentials := testCredentials(t)
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(keyPath, []byte(credentials.PrivateKeyPEM), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	credentials.PrivateKeyPath = keyPath
	credentials.PrivateKeyPEM = ""

	if err := StoreCredentialsConfig("Primary", credentials); err != nil {
		t.Fatalf("StoreCredentialsConfig() error = %v", err)
	}
	stored, source, err := GetCredentialsWithSource("")
	if err != nil {
		t.Fatalf("GetCredentialsWithSource() error = %v", err)
	}
	if source != "config" || stored.KeyID != credentials.KeyID || stored.BundleID != credentials.BundleID {
		t.Fatalf("stored = %#v source=%q", stored, source)
	}
	if err := SetDefaultCredentials("Primary"); err != nil {
		t.Fatalf("SetDefaultCredentials() error = %v", err)
	}
	if err := RemoveCredentials("Primary"); err != nil {
		t.Fatalf("RemoveCredentials() error = %v", err)
	}
	if _, _, err := GetCredentialsWithSource(""); err == nil {
		t.Fatal("expected missing default credentials error")
	}
}

func TestGetCredentialsPrefersActiveConfigOverSameNamedKeychainProfile(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	configCredentials := testCredentials(t)
	configCredentials.KeyID = "CONFIG_KEY"
	configCredentials.PrivateKeyPath = "/config/key.p8"
	configCredentials.PrivateKeyPEM = ""
	if err := StoreCredentialsConfigAt("shared", configCredentials, configPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt() error = %v", err)
	}

	payload, err := json.Marshal(credentialPayload{
		KeyID: "KEYCHAIN_KEY", IssuerID: "KEYCHAIN_ISSUER", PrivateKeyPEM: "keychain-pem", BundleID: "com.keychain.app",
	})
	if err != nil {
		t.Fatal(err)
	}
	original := openStoreKitKeyring
	openStoreKitKeyring = func() (keyring.Keyring, error) {
		return keyring.NewArrayKeyring([]keyring.Item{{Key: storeKitKeyringItemPrefix + "shared", Data: payload}}), nil
	}
	t.Cleanup(func() { openStoreKitKeyring = original })

	credentials, source, err := GetCredentialsWithSource("shared")
	if err != nil {
		t.Fatalf("GetCredentialsWithSource() error = %v", err)
	}
	if source != "config" || credentials.KeyID != "CONFIG_KEY" {
		t.Fatalf("credentials = %#v source=%q", credentials, source)
	}
	listed, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error = %v", err)
	}
	if len(listed) != 1 || listed[0].Source != "config" || listed[0].KeyID != "CONFIG_KEY" {
		t.Fatalf("ListCredentials() = %#v", listed)
	}
}

func TestGetCredentialsFallsBackToGlobalWhenLocalConfigHasNoStoreKitKeys(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	credentials := testCredentials(t)
	credentials.PrivateKeyPath = "/global/SubscriptionKey.p8"
	credentials.PrivateKeyPEM = ""
	if err := StoreCredentialsConfigAt("global", credentials, globalPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt(global) error = %v", err)
	}

	projectDir := t.TempDir()
	localPath := filepath.Join(projectDir, ".asc", "config.json")
	if err := config.SaveAt(localPath, &config.Config{AppID: "local-app"}); err != nil {
		t.Fatalf("SaveAt(local) error = %v", err)
	}
	t.Chdir(projectDir)

	resolved, source, err := GetCredentialsWithSource("global")
	if err != nil {
		t.Fatalf("GetCredentialsWithSource(global) error = %v", err)
	}
	if source != "config" || resolved.KeyID != credentials.KeyID || resolved.Profile != "global" {
		t.Fatalf("credentials = %#v source=%q", resolved, source)
	}
}

func TestStoreCredentialsConfigInRepoWithoutStoreKitConfigWritesGlobalConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	projectDir := t.TempDir()
	localPath := filepath.Join(projectDir, ".asc", "config.json")
	if err := config.SaveAt(localPath, &config.Config{AppID: "local-app"}); err != nil {
		t.Fatalf("SaveAt(local) error = %v", err)
	}
	t.Chdir(projectDir)
	credentials := testCredentials(t)
	credentials.PrivateKeyPath = "/global/SubscriptionKey.p8"
	credentials.PrivateKeyPEM = ""

	if err := StoreCredentialsConfig("repo", credentials); err != nil {
		t.Fatalf("StoreCredentialsConfig() error = %v", err)
	}

	localCfg, err := config.LoadAt(localPath)
	if err != nil {
		t.Fatalf("LoadAt(local) error = %v", err)
	}
	if hasStoreKitConfig(localCfg) {
		t.Fatalf("expected repo config to stay free of StoreKit credentials, got %+v", localCfg.StoreKit)
	}
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	globalCfg, err := config.LoadAt(globalPath)
	if err != nil {
		t.Fatalf("LoadAt(global) error = %v", err)
	}
	if len(globalCfg.StoreKit.Keys) != 1 || globalCfg.StoreKit.Keys[0].Name != "repo" {
		t.Fatalf("expected StoreKit credential in global config, got %+v", globalCfg.StoreKit)
	}
}

func TestStoreCredentialsKeychainInRepoWithoutStoreKitConfigKeepsDefaultGlobal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "")
	original := openStoreKitKeyring
	kr := keyring.NewArrayKeyring(nil)
	openStoreKitKeyring = func() (keyring.Keyring, error) { return kr, nil }
	t.Cleanup(func() { openStoreKitKeyring = original })
	projectDir := t.TempDir()
	localPath := filepath.Join(projectDir, ".asc", "config.json")
	if err := config.SaveAt(localPath, &config.Config{AppID: "local-app"}); err != nil {
		t.Fatalf("SaveAt(local) error = %v", err)
	}
	t.Chdir(projectDir)

	if err := StoreCredentials("keychain", testCredentials(t)); err != nil {
		t.Fatalf("StoreCredentials() error = %v", err)
	}

	localCfg, err := config.LoadAt(localPath)
	if err != nil {
		t.Fatalf("LoadAt(local) error = %v", err)
	}
	if hasStoreKitConfig(localCfg) {
		t.Fatalf("expected repo config to stay free of StoreKit config, got %+v", localCfg.StoreKit)
	}
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	globalCfg, err := config.LoadAt(globalPath)
	if err != nil {
		t.Fatalf("LoadAt(global) error = %v", err)
	}
	if globalCfg.StoreKit.DefaultKeyName != "keychain" {
		t.Fatalf("expected global StoreKit default keychain, got %q", globalCfg.StoreKit.DefaultKeyName)
	}
}

func TestGetCredentialsPrefersGlobalConfigOverSameNamedKeychainProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "0")
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	configCredentials := testCredentials(t)
	configCredentials.KeyID = "GLOBAL_CONFIG_KEY"
	configCredentials.PrivateKeyPath = "/global/SubscriptionKey.p8"
	configCredentials.PrivateKeyPEM = ""
	if err := StoreCredentialsConfigAt("shared", configCredentials, globalPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt(global) error = %v", err)
	}

	payload, err := json.Marshal(credentialPayload{
		KeyID: "KEYCHAIN_KEY", IssuerID: "KEYCHAIN_ISSUER", PrivateKeyPEM: "keychain-pem", BundleID: "com.keychain.app",
	})
	if err != nil {
		t.Fatal(err)
	}
	original := openStoreKitKeyring
	openStoreKitKeyring = func() (keyring.Keyring, error) {
		return keyring.NewArrayKeyring([]keyring.Item{{Key: storeKitKeyringItemPrefix + "shared", Data: payload}}), nil
	}
	t.Cleanup(func() { openStoreKitKeyring = original })

	projectDir := t.TempDir()
	localPath := filepath.Join(projectDir, ".asc", "config.json")
	if err := config.SaveAt(localPath, &config.Config{AppID: "local-app"}); err != nil {
		t.Fatalf("SaveAt(local) error = %v", err)
	}
	t.Chdir(projectDir)

	resolved, source, err := GetCredentialsWithSource("shared")
	if err != nil {
		t.Fatalf("GetCredentialsWithSource(shared) error = %v", err)
	}
	if source != "config" || resolved.KeyID != "GLOBAL_CONFIG_KEY" {
		t.Fatalf("credentials = %#v source=%q", resolved, source)
	}
	defaultCredentials, defaultSource, err := GetCredentialsWithSource("")
	if err != nil {
		t.Fatalf("GetCredentialsWithSource(default) error = %v", err)
	}
	if defaultSource != "config" || defaultCredentials.KeyID != "GLOBAL_CONFIG_KEY" {
		t.Fatalf("default credentials = %#v source=%q", defaultCredentials, defaultSource)
	}
	listed, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error = %v", err)
	}
	if len(listed) != 1 || listed[0].Source != source || listed[0].KeyID != resolved.KeyID {
		t.Fatalf("ListCredentials() = %#v, resolved = %#v source=%q", listed, resolved, source)
	}
}

// The implicit default has to be the credential that auth status marks as the
// default, or a command writes to an app the user did not choose.
func TestGetCredentialsImplicitDefaultMatchesListedDefault(t *testing.T) {
	for _, test := range []struct {
		name, keychainProfile, wantKey string
	}{
		{"same name in both stores", "work", "CONFIG_KEY"},
		{"two profiles without a default", "other", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "0")
			t.Cleanup(SetKeyringForTest(keyring.NewArrayKeyring(nil)))
			credentials := testCredentials(t)
			for _, profile := range []string{test.keychainProfile, "removed"} {
				credentials.KeyID = "KEYCHAIN_KEY"
				if err := StoreCredentials(profile, credentials); err != nil {
					t.Fatal(err)
				}
			}
			credentials.KeyID = "CONFIG_KEY"
			credentials.PrivateKeyPath = "/config/SubscriptionKey.p8"
			if err := StoreCredentialsConfig("work", credentials); err != nil {
				t.Fatal(err)
			}
			if err := SetDefaultCredentials("removed"); err != nil {
				t.Fatal(err)
			}
			if err := RemoveCredentials("removed"); err != nil {
				t.Fatal(err)
			}

			listedKey := ""
			listed, err := ListCredentials()
			if err != nil {
				t.Fatal(err)
			}
			for _, credential := range listed {
				if credential.IsDefault {
					listedKey = credential.KeyID
				}
			}
			resolved, _, err := GetCredentialsWithSource("")
			if listedKey != test.wantKey || resolved.KeyID != test.wantKey || (test.wantKey == "") != errors.Is(err, ErrCredentialsNotFound) {
				t.Fatalf("resolved key %q (%v), listed default %q, want %q", resolved.KeyID, err, listedKey, test.wantKey)
			}
		})
	}
}

func TestGetCredentialsPreservesInvalidFallbackConfigError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "0")
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(globalPath), 0o700); err != nil {
		t.Fatalf("MkdirAll(global) error = %v", err)
	}
	if err := os.WriteFile(globalPath, []byte("{invalid-json"), 0o600); err != nil {
		t.Fatalf("WriteFile(global) error = %v", err)
	}

	payload, err := json.Marshal(credentialPayload{
		KeyID: "OTHER_KEY", IssuerID: "OTHER_ISSUER", PrivateKeyPEM: "keychain-pem", BundleID: "com.keychain.app",
	})
	if err != nil {
		t.Fatal(err)
	}
	original := openStoreKitKeyring
	openStoreKitKeyring = func() (keyring.Keyring, error) {
		return keyring.NewArrayKeyring([]keyring.Item{{Key: storeKitKeyringItemPrefix + "other", Data: payload}}), nil
	}
	t.Cleanup(func() { openStoreKitKeyring = original })

	projectDir := t.TempDir()
	localPath := filepath.Join(projectDir, ".asc", "config.json")
	if err := config.SaveAt(localPath, &config.Config{AppID: "local-app"}); err != nil {
		t.Fatalf("SaveAt(local) error = %v", err)
	}
	t.Chdir(projectDir)

	_, _, err = GetCredentialsWithSource("wanted")
	if err == nil || !strings.Contains(err.Error(), "failed to parse config") {
		t.Fatalf("GetCredentialsWithSource(wanted) error = %v", err)
	}
	if strings.Contains(err.Error(), "credentials not found") {
		t.Fatalf("GetCredentialsWithSource(wanted) dropped config error: %v", err)
	}
}

func TestSetDefaultCredentialsUpdatesGlobalCredentialSource(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	credentials := testCredentials(t)
	credentials.PrivateKeyPath = "/global/SubscriptionKey.p8"
	credentials.PrivateKeyPEM = ""
	if err := StoreCredentialsConfigAt("first", credentials, globalPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt(first) error = %v", err)
	}
	if err := StoreCredentialsConfigAt("second", credentials, globalPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt(second) error = %v", err)
	}

	projectDir := t.TempDir()
	localPath := filepath.Join(projectDir, ".asc", "config.json")
	if err := config.SaveAt(localPath, &config.Config{AppID: "local-app"}); err != nil {
		t.Fatalf("SaveAt(local) error = %v", err)
	}
	t.Chdir(projectDir)

	if err := SetDefaultCredentials("first"); err != nil {
		t.Fatalf("SetDefaultCredentials(first) error = %v", err)
	}
	localConfig, err := config.LoadAt(localPath)
	if err != nil {
		t.Fatalf("LoadAt(local) error = %v", err)
	}
	if localConfig.StoreKit.DefaultKeyName != "" {
		t.Fatalf("local default = %q, want empty", localConfig.StoreKit.DefaultKeyName)
	}
	globalConfig, err := config.LoadAt(globalPath)
	if err != nil {
		t.Fatalf("LoadAt(global) error = %v", err)
	}
	if globalConfig.StoreKit.DefaultKeyName != "first" {
		t.Fatalf("global default = %q, want first", globalConfig.StoreKit.DefaultKeyName)
	}
}

func TestRemoveCredentialsRemovesGlobalFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	credentials := testCredentials(t)
	credentials.PrivateKeyPath = "/global/SubscriptionKey.p8"
	credentials.PrivateKeyPEM = ""
	if err := StoreCredentialsConfigAt("global", credentials, globalPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt(global) error = %v", err)
	}

	projectDir := t.TempDir()
	localPath := filepath.Join(projectDir, ".asc", "config.json")
	if err := config.SaveAt(localPath, &config.Config{AppID: "local-app"}); err != nil {
		t.Fatalf("SaveAt(local) error = %v", err)
	}
	t.Chdir(projectDir)

	if err := RemoveCredentials("global"); err != nil {
		t.Fatalf("RemoveCredentials(global) error = %v", err)
	}
	globalConfig, err := config.LoadAt(globalPath)
	if err != nil {
		t.Fatalf("LoadAt(global) error = %v", err)
	}
	if len(globalConfig.StoreKit.Keys) != 0 || globalConfig.StoreKit.DefaultKeyName != "" {
		t.Fatalf("global StoreKit config was not cleared: %#v", globalConfig.StoreKit)
	}
}

func TestRemoveAllCredentialsClearsLocalAndGlobalConfigs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	credentials := testCredentials(t)
	credentials.PrivateKeyPath = "/global/SubscriptionKey.p8"
	credentials.PrivateKeyPEM = ""
	if err := StoreCredentialsConfigAt("global", credentials, globalPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt(global) error = %v", err)
	}

	projectDir := t.TempDir()
	localPath := filepath.Join(projectDir, ".asc", "config.json")
	if err := config.SaveAt(localPath, &config.Config{AppID: "local-app"}); err != nil {
		t.Fatalf("SaveAt(local) error = %v", err)
	}
	t.Chdir(projectDir)
	original := openStoreKitKeyring
	openStoreKitKeyring = func() (keyring.Keyring, error) {
		t.Fatal("RemoveAllCredentials opened the keychain despite ASC_STOREKIT_BYPASS_KEYCHAIN")
		return nil, nil
	}
	t.Cleanup(func() { openStoreKitKeyring = original })

	if err := RemoveAllCredentials(context.Background()); err != nil {
		t.Fatalf("RemoveAllCredentials() error = %v", err)
	}
	globalConfig, err := config.LoadAt(globalPath)
	if err != nil {
		t.Fatalf("LoadAt(global) error = %v", err)
	}
	if len(globalConfig.StoreKit.Keys) != 0 || globalConfig.StoreKit.DefaultKeyName != "" {
		t.Fatalf("global StoreKit config was not cleared: %#v", globalConfig.StoreKit)
	}
	localConfig, err := config.LoadAt(localPath)
	if err != nil {
		t.Fatalf("LoadAt(local) error = %v", err)
	}
	if localConfig.AppID != "local-app" || len(localConfig.StoreKit.Keys) != 0 || localConfig.StoreKit.DefaultKeyName != "" {
		t.Fatalf("local non-StoreKit config changed or StoreKit config remains: %#v", localConfig)
	}
}

func TestRemoveAllCredentialsKeepsBothConfigsWhenInterruptedAtTheGlobalLock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	projectDir := t.TempDir()
	localPath := filepath.Join(projectDir, ".asc", "config.json")
	credentials := testCredentials(t)
	credentials.PrivateKeyPath, credentials.PrivateKeyPEM = "/keys/SubscriptionKey.p8", ""
	for _, path := range []string{localPath, globalPath} {
		if err := StoreCredentialsConfigAt("key", credentials, path); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(projectDir)

	// The fake clock ends the wait for the lock that the outer update holds.
	synctest.Test(t, func(t *testing.T) {
		calls, errStop := 0, errors.New("keep the global config")
		err := config.UpdateAt(context.Background(), globalPath, func(cfg *config.Config, _ bool) error {
			if calls++; calls == 1 {
				cfg.AppID = "takes the lock"
				return nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := RemoveAllCredentials(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("RemoveAllCredentials() error = %v, want context.DeadlineExceeded", err)
			}
			return errStop
		})
		if !errors.Is(err, errStop) {
			t.Fatalf("UpdateAt() error = %v", err)
		}
	})

	for _, path := range []string{localPath, globalPath} {
		cfg, err := config.LoadAt(path)
		if err != nil || len(cfg.StoreKit.Keys) != 1 {
			t.Fatalf("%s lost its credentials: %+v, %v", path, cfg, err)
		}
	}
}

func containsAny(value string, candidates ...string) bool {
	for _, candidate := range candidates {
		if strings.Contains(value, candidate) {
			return true
		}
	}
	return false
}

type failingStoreKitKeyring struct {
	keys    []string
	keysErr error
	getErr  error
}

func (f failingStoreKitKeyring) Get(string) (keyring.Item, error) {
	return keyring.Item{}, f.getErr
}

func (f failingStoreKitKeyring) GetMetadata(string) (keyring.Metadata, error) {
	return keyring.Metadata{}, nil
}
func (f failingStoreKitKeyring) Set(keyring.Item) error { return nil }
func (f failingStoreKitKeyring) Remove(string) error    { return nil }
func (f failingStoreKitKeyring) Keys() ([]string, error) {
	if f.keysErr != nil {
		return nil, f.keysErr
	}
	return f.keys, nil
}

func TestGetCredentialsMarksUnreadableKeychain(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "")
	readFailure := errors.New("keychain query failed")

	tests := map[string]func() (keyring.Keyring, error){
		"open": func() (keyring.Keyring, error) { return nil, readFailure },
		"keys": func() (keyring.Keyring, error) { return failingStoreKitKeyring{keysErr: readFailure}, nil },
		"get": func() (keyring.Keyring, error) {
			return failingStoreKitKeyring{
				keys:   []string{storeKitKeyringItemPrefix + "stored"},
				getErr: readFailure,
			}, nil
		},
	}
	for name, open := range tests {
		t.Run(name, func(t *testing.T) {
			original := openStoreKitKeyring
			openStoreKitKeyring = open
			t.Cleanup(func() { openStoreKitKeyring = original })

			_, _, err := GetCredentialsWithSource("")
			if !errors.Is(err, auth.ErrKeychainReadFailed) || !errors.Is(err, readFailure) || !strings.Contains(err.Error(), "ASC_STOREKIT_BYPASS_KEYCHAIN=1") {
				t.Fatalf("GetCredentialsWithSource() error = %v, want ErrKeychainReadFailed naming ASC_STOREKIT_BYPASS_KEYCHAIN=1", err)
			}
		})
	}
}

func TestRemoveCredentialsKeychainFailureOmitsBypassAdvice(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "")
	removeFailure := errors.New("keychain locked")

	original := openStoreKitKeyring
	openStoreKitKeyring = func() (keyring.Keyring, error) {
		return failingStoreKitKeyring{keysErr: removeFailure}, nil
	}
	t.Cleanup(func() { openStoreKitKeyring = original })

	err := RemoveAllCredentials(context.Background())
	if !errors.Is(err, auth.ErrKeychainReadFailed) || !errors.Is(err, removeFailure) {
		t.Fatalf("RemoveAllCredentials() error = %v, want ErrKeychainReadFailed wrapping %v", err, removeFailure)
	}
	if strings.Contains(err.Error(), "ASC_STOREKIT_BYPASS_KEYCHAIN") {
		t.Fatalf("RemoveAllCredentials() error = %q, must not suggest bypassing keychain during removal", err.Error())
	}

	interactionErr := errors.New("Failed to query keychain: User interaction is not allowed. (-25308)")
	openStoreKitKeyring = func() (keyring.Keyring, error) {
		return failingStoreKitKeyring{keysErr: interactionErr}, nil
	}
	err = RemoveAllCredentials(context.Background())
	if !errors.Is(err, auth.ErrKeychainReadFailed) {
		t.Fatalf("RemoveAllCredentials(-25308) error = %v, want auth.ErrKeychainReadFailed", err)
	}
	if errors.Is(err, auth.ErrKeychainInteractionNotAllowed) {
		t.Fatalf("RemoveAllCredentials(-25308) error = %v, must not wrap ErrKeychainInteractionNotAllowed (preserves exit code 1)", err)
	}
}

func TestStoreCredentialsConfigAtStoresAbsoluteKeyPath(t *testing.T) {
	t.Chdir(t.TempDir())
	configPath := filepath.Join(t.TempDir(), "config.json")
	credentials := testCredentials(t)
	credentials.PrivateKeyPath = "./keys/key.p8"
	credentials.PrivateKeyPEM = ""
	want, err := filepath.Abs(credentials.PrivateKeyPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := StoreCredentialsConfigAt("relative", credentials, configPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt() error = %v", err)
	}
	cfg, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("LoadAt() error = %v", err)
	}
	if len(cfg.StoreKit.Keys) != 1 || cfg.StoreKit.Keys[0].PrivateKeyPath != want {
		t.Fatalf("stored keys = %+v, want private key path %q", cfg.StoreKit.Keys, want)
	}
}

// A repo config hides the global entry here, but other folders still use it.
func TestStoreCredentialsReportsOldGlobalEntryThatStays(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory mode that stops this user from writing")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "0")
	t.Cleanup(SetKeyringForTest(keyring.NewArrayKeyring(nil)))
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	credentials := testCredentials(t)
	credentials.PrivateKeyPath = "/old/SubscriptionKey.p8"
	for path, name := range map[string]string{globalPath: "Work", filepath.Join(repo, ".asc", "config.json"): "Other"} {
		if err := StoreCredentialsConfigAt(name, credentials, path); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(repo)
	globalDir := filepath.Dir(globalPath)
	if err := os.Remove(globalPath + ".lock"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(globalDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(globalDir, 0o700) })

	err = StoreCredentials("Work", credentials)
	if stored, ok := errors.AsType[*auth.DefaultProfileSaveError](err); !ok || !stored.ConfigEntryKept || !strings.Contains(err.Error(), globalPath) {
		t.Fatalf("StoreCredentials() error = %v, want the entry kept in %s", err, globalPath)
	}
}

func TestStoreCredentialsReportsStoredKeyWhenDefaultCannotBeSaved(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory mode that stops this user from writing")
	}
	for name, older := range map[string][]string{
		"no config entry": nil, "older config entry": {"Work", "Other"}, "older default entry": {"Other", "Work"},
	} {
		olderEntry := len(older) > 0
		t.Run(name, func(t *testing.T) {
			t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "0")
			configDir := filepath.Join(t.TempDir(), "config")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(configDir, "config.json"))
			original := openStoreKitKeyring
			kr := keyring.NewArrayKeyring(nil)
			openStoreKitKeyring = func() (keyring.Keyring, error) { return kr, nil }
			t.Cleanup(func() { openStoreKitKeyring = original })
			credentials := testCredentials(t)
			credentials.PrivateKeyPath = filepath.Join(t.TempDir(), "AuthKey.p8")
			if err := os.WriteFile(credentials.PrivateKeyPath, []byte(credentials.PrivateKeyPEM), 0o600); err != nil {
				t.Fatal(err)
			}
			credentials.KeyID = "OLDKEY"
			if olderEntry {
				for _, profile := range older {
					if err := StoreCredentialsConfig(profile, credentials); err != nil {
						t.Fatal(err)
					}
				}
				// Leave no lock file, so that the update below has to create it.
				if err := os.Remove(filepath.Join(configDir, "config.json.lock")); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(configDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(configDir, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(configDir, 0o700) })

			credentials.KeyID = "NEWKEY"
			err := StoreCredentials("Work", credentials)
			stored, ok := errors.AsType[*auth.DefaultProfileSaveError](err)
			if !ok || stored.Name != "Work" || stored.ConfigEntryKept != olderEntry || !errors.Is(err, os.ErrPermission) {
				t.Fatalf("StoreCredentials() error = %#v (%v), want the stored profile, config entry kept = %t", err, err, olderEntry)
			}
			if strings.Contains(err.Error(), "NEWKEY") || strings.Contains(err.Error(), "OLDKEY") {
				t.Fatalf("error names a key ID: %v", err)
			}
			// The advice depends on which key the profile selects now.
			want := "NEWKEY"
			if olderEntry {
				want = "OLDKEY"
			}
			if got, _, err := GetCredentialsWithSource("Work"); err != nil || got.KeyID != want {
				t.Fatalf("profile selects key %q, %v; want %q", got.KeyID, err, want)
			}
		})
	}
}
