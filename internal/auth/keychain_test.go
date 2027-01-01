package auth

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/99designs/keyring"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()

	oldStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create stderr pipe: %v", err)
	}

	os.Stderr = w
	defer func() {
		os.Stderr = oldStderr
	}()

	outputC := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		_ = r.Close()
		outputC <- buf.String()
	}()

	fn()

	_ = w.Close()
	return <-outputC
}

func TestShouldBypassKeychainEnvSemantics(t *testing.T) {
	originalValue, originalPresent := os.LookupEnv("ASC_BYPASS_KEYCHAIN")
	t.Cleanup(func() {
		if originalPresent {
			_ = os.Setenv("ASC_BYPASS_KEYCHAIN", originalValue)
			return
		}
		_ = os.Unsetenv("ASC_BYPASS_KEYCHAIN")
	})

	tests := []struct {
		name   string
		value  *string
		expect bool
	}{
		{name: "unset", value: nil, expect: false},
		{name: "empty string", value: ptrTo(""), expect: false},
		{name: "whitespace only", value: ptrTo("   "), expect: false},
		{name: "truthy one", value: ptrTo("1"), expect: true},
		{name: "truthy true", value: ptrTo("true"), expect: true},
		{name: "truthy yes", value: ptrTo("yes"), expect: true},
		{name: "truthy on", value: ptrTo("on"), expect: true},
		{name: "truthy mixed case and spaces", value: ptrTo("  TrUe  "), expect: true},
		{name: "falsey zero", value: ptrTo("0"), expect: false},
		{name: "falsey false", value: ptrTo("false"), expect: false},
		{name: "falsey no", value: ptrTo("no"), expect: false},
		{name: "falsey off", value: ptrTo("off"), expect: false},
		{name: "invalid value", value: ptrTo("banana"), expect: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.value == nil {
				_ = os.Unsetenv("ASC_BYPASS_KEYCHAIN")
			} else {
				_ = os.Setenv("ASC_BYPASS_KEYCHAIN", *tt.value)
			}
			if got := shouldBypassKeychain(); got != tt.expect {
				t.Fatalf("shouldBypassKeychain() = %v, want %v (value=%v)", got, tt.expect, tt.value)
			}
		})
	}
}

func TestShouldBypassKeychain_InvalidValueWarnsAndDisables(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "banana")
	resetInvalidBypassKeychainWarnings()
	t.Cleanup(resetInvalidBypassKeychainWarnings)

	stderr := captureStderr(t, func() {
		if shouldBypassKeychain() {
			t.Fatal("expected invalid value to keep keychain bypass disabled")
		}
		if shouldBypassKeychain() {
			t.Fatal("expected invalid value to continue keeping keychain bypass disabled")
		}
	})

	if count := strings.Count(stderr, `Warning: invalid ASC_BYPASS_KEYCHAIN value "banana"`); count != 1 {
		t.Fatalf("expected one invalid value warning, got %d in %q", count, stderr)
	}
	if !strings.Contains(stderr, "keychain bypass disabled") {
		t.Fatalf("expected warning to explain conservative behavior, got %q", stderr)
	}
}

func ptrTo(value string) *string {
	return &value
}

func TestConfigProfileSelection(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	cfg := &config.Config{
		DefaultKeyName: "personal",
		Keys: []config.Credential{
			{
				Name:           "personal",
				KeyID:          "KEY1",
				IssuerID:       "ISSUER1",
				PrivateKeyPath: "/tmp/AuthKey1.p8",
			},
			{
				Name:           "client",
				KeyID:          "KEY2",
				IssuerID:       "ISSUER2",
				PrivateKeyPath: "/tmp/AuthKey2.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	defaultCreds, err := GetCredentials("")
	if err != nil {
		t.Fatalf("GetCredentials(default) error: %v", err)
	}
	if defaultCreds.KeyID != "KEY1" {
		t.Fatalf("expected default KeyID KEY1, got %q", defaultCreds.KeyID)
	}

	clientCreds, err := GetCredentials("client")
	if err != nil {
		t.Fatalf("GetCredentials(client) error: %v", err)
	}
	if clientCreds.KeyID != "KEY2" {
		t.Fatalf("expected client KeyID KEY2, got %q", clientCreds.KeyID)
	}
}

func TestKeychainAvailableBypassSkipsKeyring(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	previous := keyringOpener
	keyringOpener = func() (keyring.Keyring, error) {
		t.Fatal("expected keyring opener to be skipped when bypassing keychain")
		return nil, nil
	}
	t.Cleanup(func() {
		keyringOpener = previous
	})

	available, err := KeychainAvailable()
	if err != nil {
		t.Fatalf("KeychainAvailable() error: %v", err)
	}
	if available {
		t.Fatal("expected keychain unavailable when bypassed")
	}
}

func TestKeychainAvailableInvalidBypassStillChecksKeyring(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "banana")
	resetInvalidBypassKeychainWarnings()
	t.Cleanup(resetInvalidBypassKeychainWarnings)

	previous := keyringOpener
	called := false
	keyringOpener = func() (keyring.Keyring, error) {
		called = true
		return nil, keyring.ErrNoAvailImpl
	}
	t.Cleanup(func() {
		keyringOpener = previous
	})

	stderr := captureStderr(t, func() {
		available, err := KeychainAvailable()
		if err != nil {
			t.Fatalf("KeychainAvailable() error: %v", err)
		}
		if available {
			t.Fatal("expected keychain to remain unavailable when opener reports no backend")
		}
	})

	if !called {
		t.Fatal("expected invalid bypass value to still consult the keyring opener")
	}
	if !strings.Contains(stderr, `Warning: invalid ASC_BYPASS_KEYCHAIN value "banana"`) {
		t.Fatalf("expected invalid bypass warning, got %q", stderr)
	}
	if !strings.Contains(stderr, "keychain bypass disabled") {
		t.Fatalf("expected warning to explain disabled bypass behavior, got %q", stderr)
	}
}

func TestConfigProfileListAndSwitch(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	cfg := &config.Config{
		DefaultKeyName: "personal",
		Keys: []config.Credential{
			{
				Name:           "personal",
				KeyID:          "KEY1",
				IssuerID:       "ISSUER1",
				PrivateKeyPath: "/tmp/AuthKey1.p8",
			},
			{
				Name:           "client",
				KeyID:          "KEY2",
				IssuerID:       "ISSUER2",
				PrivateKeyPath: "/tmp/AuthKey2.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	credentials, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	if len(credentials) != 2 {
		t.Fatalf("expected 2 credentials, got %d", len(credentials))
	}

	defaultFound := false
	for _, cred := range credentials {
		if cred.Name == "personal" && cred.IsDefault {
			defaultFound = true
		}
	}
	if !defaultFound {
		t.Fatal("expected personal credential to be default")
	}

	if err := SetDefaultCredentials("client"); err != nil {
		t.Fatalf("SetDefaultCredentials() error: %v", err)
	}
	updated, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("LoadAt() error: %v", err)
	}
	if updated.DefaultKeyName != "client" {
		t.Fatalf("expected DefaultKeyName to be client, got %q", updated.DefaultKeyName)
	}
}

func TestNewDefaultProfileKeepsUnnamedCredential(t *testing.T) {
	tests := map[string]func(t *testing.T, configPath string) error{
		"login": func(_ *testing.T, configPath string) error {
			return StoreCredentialsConfigAt("work", "KEY2", "ISSUER2", "/tmp/work.p8", configPath)
		},
		"export to config": func(t *testing.T, configPath string) error {
			withSeparateKeyrings(t)
			keyPath := filepath.Join(t.TempDir(), "work.p8")
			writeECDSAPEM(t, keyPath, 0o600, true)
			if err := StoreCredentialsWithKeyType("work", "KEY2", "ISSUER2", keyPath, config.CredentialKeyTypeTeam); err != nil {
				return err
			}
			_, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{ConfigPath: configPath})
			return err
		},
	}
	for name, addProfile := range tests {
		t.Run(name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.json")
			if err := config.SaveAt(configPath, &config.Config{KeyID: "KEY1", IssuerID: "ISSUER1", PrivateKeyPath: "/tmp/old.p8"}); err != nil {
				t.Fatalf("SaveAt() error: %v", err)
			}

			if err := addProfile(t, configPath); err != nil {
				t.Fatalf("add profile: %v", err)
			}

			cfg, err := config.LoadAt(configPath)
			if err != nil {
				t.Fatalf("LoadAt() error: %v", err)
			}
			old, err := selectConfigCredential(cfg, "default")
			if err != nil || old.KeyID != "KEY1" || old.PrivateKeyPath != "/tmp/old.p8" {
				t.Fatalf("default profile = %+v, %v; want the credential that was stored first", old, err)
			}
			if cfg.DefaultKeyName != "work" || cfg.KeyID != "KEY2" {
				t.Fatalf("default = %q (%s), want work (KEY2)", cfg.DefaultKeyName, cfg.KeyID)
			}
		})
	}
}

func TestExportToConfigKeepsUnnamedCredentialBesideKeychainDefault(t *testing.T) {
	withSeparateKeyrings(t)
	keyPath := filepath.Join(t.TempDir(), "default.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	if err := StoreCredentialsWithKeyType("default", "KEY2", "ISSUER2", keyPath, config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("store credential: %v", err)
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := config.SaveAt(configPath, &config.Config{
		KeyID: "KEY1", IssuerID: "ISSUER1", PrivateKeyPath: "/tmp/old.p8",
		Keys: []config.Credential{
			{Name: "KEY1", KeyID: "KEY3", IssuerID: "ISSUER3", PrivateKeyPath: "/tmp/other.p8"},
			{Name: "default", KeyID: "KEY1", IssuerID: "ISSUER1", PrivateKeyPath: "/tmp/old.p8"},
		},
	}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	result, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{ConfigPath: configPath})
	if err != nil {
		t.Fatalf("MigrateKeychainToConfig() error: %v", err)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], `profile "KEY1-2"`) {
		t.Errorf("warnings = %q, want one that names profile KEY1-2", result.Warnings)
	}
	cfg, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("LoadAt() error: %v", err)
	}
	for profile, want := range map[string]string{"KEY1-2": "/tmp/old.p8", "KEY1": "/tmp/other.p8", "default": keyPath} {
		if got, err := selectConfigCredential(cfg, profile); err != nil || got.PrivateKeyPath != want {
			t.Errorf("profile %s = %+v, %v; want key file %s", profile, got, err, want)
		}
	}
}

func TestStoringTheUnnamedCredentialUnderAName(t *testing.T) {
	tests := []struct {
		name         string
		defaultName  string
		keys         []config.Credential
		storedKeyID  string
		wantProfiles []string
	}{
		{name: "unnamed", storedKeyID: "KEY1", wantProfiles: []string{"work"}},
		{name: "already named", defaultName: "personal", storedKeyID: "KEY1", wantProfiles: []string{"personal", "work"}},
		{name: "other key beside an incomplete copy", keys: []config.Credential{{Name: "old", KeyID: "KEY1"}}, storedKeyID: "KEY2", wantProfiles: []string{"default", "work"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.json")
			keyPath := filepath.Join(t.TempDir(), "key.p8")
			for i := range test.keys {
				test.keys[i].PrivateKeyPath = keyPath
			}
			if err := config.SaveAt(configPath, &config.Config{DefaultKeyName: test.defaultName, KeyID: "KEY1", IssuerID: "ISSUER1", PrivateKeyPath: keyPath, Keys: test.keys}); err != nil {
				t.Fatalf("SaveAt() error: %v", err)
			}
			if err := StoreCredentialsConfigAt("work", test.storedKeyID, "ISSUER1", keyPath, configPath); err != nil {
				t.Fatalf("StoreCredentialsConfigAt() error: %v", err)
			}
			cfg, err := config.LoadAt(configPath)
			if err != nil {
				t.Fatalf("LoadAt() error: %v", err)
			}
			var profiles []string
			for _, cred := range configCredentialList(cfg) {
				profiles = append(profiles, cred.Name)
			}
			if !slices.Equal(profiles, test.wantProfiles) {
				t.Fatalf("profiles = %q, want %q", profiles, test.wantProfiles)
			}
		})
	}
}

func TestSaveDefaultNameAlignsLegacyFields(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	cfg := &config.Config{
		DefaultKeyName: "personal",
		KeyID:          "OLDKEY",
		IssuerID:       "OLDISSUER",
		PrivateKeyPath: "/tmp/old.p8",
		Keys: []config.Credential{
			{
				Name:           "personal",
				KeyID:          "KEY1",
				IssuerID:       "ISSUER1",
				PrivateKeyPath: "/tmp/personal.p8",
			},
			{
				Name:           "client",
				KeyID:          "KEY2",
				IssuerID:       "ISSUER2",
				PrivateKeyPath: "/tmp/client.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	if err := saveDefaultName("client"); err != nil {
		t.Fatalf("saveDefaultName() error: %v", err)
	}

	updated, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("LoadAt() error: %v", err)
	}
	if updated.DefaultKeyName != "client" {
		t.Fatalf("expected DefaultKeyName to be client, got %q", updated.DefaultKeyName)
	}
	if updated.KeyID != "KEY2" {
		t.Fatalf("expected legacy KeyID KEY2, got %q", updated.KeyID)
	}
	if updated.IssuerID != "ISSUER2" {
		t.Fatalf("expected legacy IssuerID ISSUER2, got %q", updated.IssuerID)
	}
	if updated.PrivateKeyPath != "/tmp/client.p8" {
		t.Fatalf("expected legacy PrivateKeyPath /tmp/client.p8, got %q", updated.PrivateKeyPath)
	}
}

func TestSaveDefaultNamePreservesLegacyFieldsOnMismatch(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	cfg := &config.Config{
		DefaultKeyName: "personal",
		KeyID:          "KEY1",
		IssuerID:       "ISSUER1",
		PrivateKeyPath: "/tmp/personal.p8",
		Keys: []config.Credential{
			{
				Name:           "personal",
				KeyID:          "KEY1",
				IssuerID:       "ISSUER1",
				PrivateKeyPath: "/tmp/personal.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	if err := saveDefaultName("other"); err != nil {
		t.Fatalf("saveDefaultName() error: %v", err)
	}

	updated, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("LoadAt() error: %v", err)
	}
	if updated.DefaultKeyName != "other" {
		t.Fatalf("expected DefaultKeyName to be other, got %q", updated.DefaultKeyName)
	}
	if updated.KeyID != "" || updated.IssuerID != "" || updated.PrivateKeyPath != "" {
		t.Fatalf("expected top-level fields cleared for keychain default, got %+v", updated)
	}
	if len(updated.Keys) != 1 || updated.Keys[0].Name != "personal" || updated.Keys[0].KeyID != "KEY1" {
		t.Fatalf("expected personal credential preserved in keys, got %+v", updated.Keys)
	}
}

func withRepoConfigWithoutCredentials(t *testing.T) (string, string) {
	t.Helper()
	withArrayKeyring(t)
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("HOME", t.TempDir())
	outside := t.TempDir()
	repo := t.TempDir()
	if err := config.SaveAt(filepath.Join(repo, ".asc", "config.json"), &config.Config{AppID: "123"}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}
	t.Chdir(outside)
	return outside, repo
}

func TestStoreCredentials_InRepoWritesDefaultToGlobalConfig(t *testing.T) {
	outside, repo := withRepoConfigWithoutCredentials(t)
	if err := StoreCredentialsWithKeyType("old", "OLDKEY", "ISS", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials(old) error: %v", err)
	}

	t.Chdir(repo)
	if err := StoreCredentialsWithKeyType("new", "NEWKEY", "ISS", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials(new) error: %v", err)
	}

	t.Chdir(outside)
	cfg, err := GetCredentials("")
	if err != nil {
		t.Fatalf("GetCredentials() error: %v", err)
	}
	if cfg.KeyID != "NEWKEY" {
		t.Fatalf("expected new default NEWKEY outside the repo, got %q", cfg.KeyID)
	}
}

func TestStoreCredentials_KeychainUnavailableInRepoWritesGlobalConfig(t *testing.T) {
	_, repo := withRepoConfigWithoutCredentials(t)
	previous := keyringOpener
	keyringOpener = func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	}
	t.Cleanup(func() { keyringOpener = previous })

	t.Chdir(repo)
	if err := StoreCredentialsWithKeyType("fallback", "KEY123", "ISS", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}

	repoCfg, err := config.LoadAt(filepath.Join(repo, ".asc", "config.json"))
	if err != nil {
		t.Fatalf("LoadAt(repo) error: %v", err)
	}
	if hasAnyCredentials(repoCfg) || repoCfg.DefaultKeyName != "" {
		t.Fatalf("expected repo config to stay credential-free, got %+v", repoCfg)
	}
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	globalCfg, err := config.LoadAt(globalPath)
	if err != nil {
		t.Fatalf("LoadAt(global) error: %v", err)
	}
	if globalCfg.DefaultKeyName != "fallback" || globalCfg.KeyID != "KEY123" {
		t.Fatalf("expected credentials in global config, got %+v", globalCfg)
	}
}

func TestGetCredentials_RepoConfigWithoutCredentialsUsesGlobalDefault(t *testing.T) {
	_, repo := withRepoConfigWithoutCredentials(t)
	if err := StoreCredentialsWithKeyType("a", "AKEY", "ISS", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials(a) error: %v", err)
	}
	if err := StoreCredentialsWithKeyType("b", "BKEY", "ISS", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials(b) error: %v", err)
	}

	t.Chdir(repo)
	cfg, err := GetCredentials("")
	if err != nil {
		t.Fatalf("GetCredentials() error: %v", err)
	}
	if cfg.KeyID != "BKEY" {
		t.Fatalf("expected global default BKEY inside the repo, got %q", cfg.KeyID)
	}
}

func TestGetCredentials_RepoDefaultSelectsGlobalProfileWithoutKeychain(t *testing.T) {
	_, repo := withRepoConfigWithoutCredentials(t)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	for _, name := range []string{"client-a", "client-b"} {
		if err := StoreCredentialsConfigWithKeyType(name, name+"-key", "ISS", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
			t.Fatalf("StoreCredentialsConfig(%s) error: %v", name, err)
		}
	}
	repoConfig := filepath.Join(repo, ".asc", "config.json")
	if err := config.SaveAt(repoConfig, &config.Config{DefaultKeyName: "client-a"}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	t.Chdir(repo)
	cfg, err := GetCredentials("")
	if err != nil {
		t.Fatalf("GetCredentials() error: %v", err)
	}
	if cfg.KeyID != "client-a-key" {
		t.Fatalf("KeyID = %q, want the repo's default profile client-a", cfg.KeyID)
	}

	if err := config.SaveAt(repoConfig, &config.Config{DefaultKeyName: "missing"}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}
	if cfg, err := GetCredentials(""); !errors.Is(err, ErrDefaultCredentialsNotFound) {
		t.Fatalf("GetCredentials() = %+v, %v; want ErrDefaultCredentialsNotFound", cfg, err)
	}
}

func TestStoreCredentials_KeychainDefaultDoesNotInheritConfigProfileKey(t *testing.T) {
	withArrayKeyring(t)
	if err := StoreCredentialsConfigWithKeyType("old", "OLDKEY", "ISS", "/tmp/old.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentialsConfig(old) error: %v", err)
	}
	if err := StoreCredentialsWithKeyType("new", "NEWKEY", "ISS", "/tmp/new.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials(new) error: %v", err)
	}

	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	if cfg, _, err := GetCredentialsWithSource(""); err == nil {
		t.Fatalf("expected keychain default to be unavailable from config, got KeyID %q for %q", cfg.KeyID, cfg.DefaultKeyName)
	}
	cfg, err := GetCredentials("old")
	if err != nil {
		t.Fatalf("GetCredentials(old) error: %v", err)
	}
	if cfg.KeyID != "OLDKEY" {
		t.Fatalf("expected profile old to keep OLDKEY, got %q", cfg.KeyID)
	}
}

func TestGetCredentials_PrefersKeychainOverConfig(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	storeCredentialInKeyring(t, newKr, "shared", "KEYCHAIN", "ISSUER-KEYCHAIN", "/tmp/keychain.p8")

	cfg := &config.Config{
		DefaultKeyName: "shared",
		Keys: []config.Credential{
			{
				Name:           "shared",
				KeyID:          "CONFIG",
				IssuerID:       "ISSUER-CONFIG",
				PrivateKeyPath: "/tmp/config.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	creds, err := GetCredentials("shared")
	if err != nil {
		t.Fatalf("GetCredentials(shared) error: %v", err)
	}
	if creds.KeyID != "KEYCHAIN" {
		t.Fatalf("expected keychain KeyID, got %q", creds.KeyID)
	}
	if creds.PrivateKeyPath != "/tmp/keychain.p8" {
		t.Fatalf("expected keychain path, got %q", creds.PrivateKeyPath)
	}
}

func TestGetCredentials_DefaultNameMissingReturnsError(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	cfg := &config.Config{
		DefaultKeyName: "missing",
		Keys: []config.Credential{
			{
				Name:           "personal",
				KeyID:          "KEY1",
				IssuerID:       "ISSUER1",
				PrivateKeyPath: "/tmp/personal.p8",
			},
			{
				Name:           "client",
				KeyID:          "KEY2",
				IssuerID:       "ISSUER2",
				PrivateKeyPath: "/tmp/client.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	if _, err := GetCredentials(""); err == nil {
		t.Fatal("expected error, got nil")
	}

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	for _, cred := range creds {
		if cred.IsDefault {
			t.Fatalf("expected no default credential, got %q", cred.Name)
		}
	}
}

func TestListCredentials_DedupesKeychainAndConfig(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	storeCredentialInKeyring(t, newKr, "shared", "KEYCHAIN", "ISSUER-KEYCHAIN", "/tmp/keychain.p8")

	cfg := &config.Config{
		DefaultKeyName: "shared",
		Keys: []config.Credential{
			{
				Name:           "shared",
				KeyID:          "CONFIG",
				IssuerID:       "ISSUER-CONFIG",
				PrivateKeyPath: "/tmp/config.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	if len(creds) != 1 {
		t.Fatalf("expected 1 credential, got %d", len(creds))
	}
	if creds[0].KeyID != "KEYCHAIN" {
		t.Fatalf("expected keychain KeyID, got %q", creds[0].KeyID)
	}
}

func TestListCredentials_MergesKeychainAndConfig(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	// Store one credential in keychain
	storeCredentialInKeyring(t, newKr, "keychain-only", "KC-KEY", "KC-ISSUER", "/tmp/kc.p8")

	// Store a different credential in config
	cfg := &config.Config{
		DefaultKeyName: "config-only",
		Keys: []config.Credential{
			{
				Name:           "config-only",
				KeyID:          "CFG-KEY",
				IssuerID:       "CFG-ISSUER",
				PrivateKeyPath: "/tmp/cfg.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	if len(creds) != 2 {
		t.Fatalf("expected 2 credentials, got %d", len(creds))
	}

	// Verify both credentials are present
	foundKeychain := false
	foundConfig := false
	for _, cred := range creds {
		if cred.Name == "keychain-only" && cred.KeyID == "KC-KEY" && cred.Source == "keychain" {
			foundKeychain = true
		}
		if cred.Name == "config-only" && cred.KeyID == "CFG-KEY" && cred.Source == "config" {
			foundConfig = true
		}
	}
	if !foundKeychain {
		t.Fatal("expected keychain credential to be present")
	}
	if !foundConfig {
		t.Fatal("expected config credential to be present")
	}
}

func TestListCredentials_NoDefaultWhenMergedSourcesAndNoDefaultName(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	storeCredentialInKeyring(t, newKr, "keychain-only", "KC-KEY", "KC-ISSUER", "/tmp/kc.p8")

	cfg := &config.Config{
		Keys: []config.Credential{
			{
				Name:           "config-only",
				KeyID:          "CFG-KEY",
				IssuerID:       "CFG-ISSUER",
				PrivateKeyPath: "/tmp/cfg.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	if len(creds) != 2 {
		t.Fatalf("expected 2 credentials, got %d", len(creds))
	}
	for _, cred := range creds {
		if cred.IsDefault {
			t.Fatalf("expected no default credential, got %q", cred.Name)
		}
	}
}

func TestListCredentials_ConfigErrorWhenKeychainAvailable(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	storeCredentialInKeyring(t, newKr, "keychain-only", "KC-KEY", "KC-ISSUER", "/tmp/kc.p8")

	if err := os.WriteFile(configPath, []byte("{invalid"), 0o600); err != nil {
		t.Fatalf("write invalid config error: %v", err)
	}

	creds, err := ListCredentials()
	if err == nil {
		t.Fatal("expected ListCredentials() error")
	}
	if len(creds) != 1 {
		t.Fatalf("expected 1 credential, got %d", len(creds))
	}
	if creds[0].Name != "keychain-only" {
		t.Fatalf("expected keychain-only credential, got %q", creds[0].Name)
	}
}

func TestGetCredentials_DefaultFallsBackToConfigWhenKeychainHasCreds(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	storeCredentialInKeyring(t, newKr, "keychain-only", "KC-KEY", "KC-ISSUER", "/tmp/kc.p8")

	cfg := &config.Config{
		DefaultKeyName: "config-default",
		Keys: []config.Credential{
			{
				Name:           "config-default",
				KeyID:          "CFG-KEY",
				IssuerID:       "CFG-ISSUER",
				PrivateKeyPath: "/tmp/cfg.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	creds, source, err := GetCredentialsWithSource("")
	if err != nil {
		t.Fatalf("GetCredentialsWithSource(default) error: %v", err)
	}
	if source != "config" {
		t.Fatalf("expected config source, got %q", source)
	}
	if creds.KeyID != "CFG-KEY" {
		t.Fatalf("expected KeyID CFG-KEY, got %q", creds.KeyID)
	}
}

func TestGetCredentials_PrefersKeysOverLegacy(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	cfg := &config.Config{
		DefaultKeyName: "personal",
		KeyID:          "LEGACY",
		IssuerID:       "LEGACYISS",
		PrivateKeyPath: "/tmp/legacy.p8",
		Keys: []config.Credential{
			{
				Name:           "personal",
				KeyID:          "KEY1",
				IssuerID:       "ISSUER1",
				PrivateKeyPath: "/tmp/personal.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	creds, err := GetCredentials("")
	if err != nil {
		t.Fatalf("GetCredentials(default) error: %v", err)
	}
	if creds.KeyID != "KEY1" {
		t.Fatalf("expected KeyID KEY1, got %q", creds.KeyID)
	}
}

func TestListCredentials_NoDefaultWhenMultipleAndNoDefaultName(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)

	storeCredentialInKeyring(t, newKr, "alpha", "KEYA", "ISSA", "/tmp/a.p8")
	storeCredentialInKeyring(t, newKr, "beta", "KEYB", "ISSB", "/tmp/b.p8")

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	if len(creds) != 2 {
		t.Fatalf("expected 2 credentials, got %d", len(creds))
	}
	for _, cred := range creds {
		if cred.IsDefault {
			t.Fatalf("expected no default credential, got %q", cred.Name)
		}
	}
}

func TestGetCredentials_TrimsAndIsCaseSensitive(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	cfg := &config.Config{
		DefaultKeyName: "personal",
		Keys: []config.Credential{
			{
				Name:           "personal",
				KeyID:          "KEY1",
				IssuerID:       "ISSUER1",
				PrivateKeyPath: "/tmp/personal.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	trimmed, err := GetCredentials("  personal  ")
	if err != nil {
		t.Fatalf("GetCredentials(trimmed) error: %v", err)
	}
	if trimmed.KeyID != "KEY1" {
		t.Fatalf("expected KeyID KEY1, got %q", trimmed.KeyID)
	}

	_, err = GetCredentials("Personal")
	if err == nil {
		t.Fatal("expected error for case mismatch, got nil")
	}
}

func TestGetCredentials_IncompleteConfigWhenKeychainUnavailable(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")

	cfg := &config.Config{
		KeyID: "ONLYKEY",
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	previous := keyringOpener
	previousLegacy := legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	}
	t.Cleanup(func() {
		keyringOpener = previous
		legacyKeyringOpener = previousLegacy
	})

	if _, err := GetCredentials(""); err == nil {
		t.Fatal("expected error for incomplete config, got nil")
	}
}

func TestValidateKeyFilePermissions(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")

	writeECDSAPEM(t, keyPath, 0o644, true)

	if err := ValidateKeyFile(keyPath); err == nil {
		t.Fatalf("expected permission error for insecure key file")
	}
}

func TestValidateKeyFileSuccess(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")

	writeECDSAPEM(t, keyPath, 0o600, true)

	if err := ValidateKeyFile(keyPath); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateKeyFileRejectsNonP256Curve(t *testing.T) {
	for _, pkcs8 := range []bool{true, false} {
		name := "sec1"
		if pkcs8 {
			name = "pkcs8"
		}
		t.Run(name, func(t *testing.T) {
			keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
			writeECDSAPEMWithCurve(t, keyPath, 0o600, pkcs8, elliptic.P384())

			err := ValidateKeyFile(keyPath)
			if err == nil || !strings.Contains(err.Error(), "P-256") {
				t.Fatalf("ValidateKeyFile() error = %v, want P-256 requirement", err)
			}
		})
	}
}

func TestValidateKeyFileDirectory(t *testing.T) {
	tempDir := t.TempDir()

	if err := ValidateKeyFile(tempDir); err == nil {
		t.Fatalf("expected error for directory path")
	}
}

func TestLoadPrivateKeyPKCS8(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")

	writeECDSAPEM(t, keyPath, 0o600, true)

	key, err := LoadPrivateKey(keyPath)
	if err != nil {
		t.Fatalf("LoadPrivateKey() error: %v", err)
	}
	if key == nil {
		t.Fatal("expected non-nil key")
	}
}

func TestLoadPrivateKeySEC1(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey-EC.p8")

	writeECDSAPEM(t, keyPath, 0o600, false)

	key, err := LoadPrivateKey(keyPath)
	if err != nil {
		t.Fatalf("LoadPrivateKey() error: %v", err)
	}
	if key == nil {
		t.Fatal("expected non-nil key")
	}
}

func TestStoreAndListCredentials(t *testing.T) {
	withArrayKeyring(t)

	if err := StoreCredentialsWithKeyType("my-key", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	if len(creds) != 1 {
		t.Fatalf("expected 1 credential, got %d", len(creds))
	}
	if creds[0].Name != "my-key" {
		t.Fatalf("expected credential name %q, got %q", "my-key", creds[0].Name)
	}
	if !creds[0].IsDefault {
		t.Fatalf("expected credential to be default")
	}
}

func TestStoreCredentials_PersistsPrivateKeyPEMInKeychain(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)

	if err := StoreCredentialsWithKeyType("my-key", "KEY123", "ISS456", keyPath, config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}

	item, err := newKr.Get(keyringKey("my-key"))
	if err != nil {
		t.Fatalf("Get(keyring item) error: %v", err)
	}

	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		t.Fatalf("json.Unmarshal() error: %v", err)
	}
	if payload.PrivateKeyPath != keyPath {
		t.Fatalf("expected PrivateKeyPath %q, got %q", keyPath, payload.PrivateKeyPath)
	}
	if strings.TrimSpace(payload.PrivateKeyPEM) == "" {
		t.Fatal("expected private key PEM to be persisted in keychain payload")
	}
}

func TestGetCredentialsWithSource_KeychainEntrySurvivesOriginalKeyDeletion(t *testing.T) {
	withArrayKeyring(t)

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)

	if err := StoreCredentialsWithKeyType("my-key", "KEY123", "ISS456", keyPath, config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}
	if err := os.Remove(keyPath); err != nil {
		t.Fatalf("os.Remove(%q) error: %v", keyPath, err)
	}

	creds, source, err := GetCredentialsWithSource("my-key")
	if err != nil {
		t.Fatalf("GetCredentialsWithSource() error: %v", err)
	}
	if source != "keychain" {
		t.Fatalf("expected source keychain, got %q", source)
	}
	if creds.PrivateKeyPath != keyPath {
		t.Fatalf("expected original private key path %q, got %q", keyPath, creds.PrivateKeyPath)
	}
	if strings.TrimSpace(creds.PrivateKeyPEM) == "" {
		t.Fatal("expected private key PEM from keychain entry")
	}
}

func TestGetCredentialsWithSource_BackfillsLegacyKeychainPayload(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, "legacy", "KEY123", "ISS456", keyPath)

	first, source, err := GetCredentialsWithSource("legacy")
	if err != nil {
		t.Fatalf("GetCredentialsWithSource(first) error: %v", err)
	}
	if source != "keychain" {
		t.Fatalf("expected source keychain, got %q", source)
	}
	if first.PrivateKeyPath != keyPath {
		t.Fatalf("expected original private key path %q, got %q", keyPath, first.PrivateKeyPath)
	}
	if strings.TrimSpace(first.PrivateKeyPEM) == "" {
		t.Fatal("expected first resolution to include private key PEM")
	}

	item, err := newKr.Get(keyringKey("legacy"))
	if err != nil {
		t.Fatalf("Get(keyring item) error: %v", err)
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		t.Fatalf("json.Unmarshal() error: %v", err)
	}
	if strings.TrimSpace(payload.PrivateKeyPEM) == "" {
		t.Fatal("expected legacy payload to be backfilled with private key PEM")
	}
	if item.Description != testCredentialMetadataDescription {
		t.Fatalf("expected metadata description %q, got %q", testCredentialMetadataDescription, item.Description)
	}

	if err := os.Remove(keyPath); err != nil {
		t.Fatalf("os.Remove(%q) error: %v", keyPath, err)
	}
	second, source, err := GetCredentialsWithSource("legacy")
	if err != nil {
		t.Fatalf("GetCredentialsWithSource(second) error: %v", err)
	}
	if source != "keychain" {
		t.Fatalf("expected source keychain, got %q", source)
	}
	if second.PrivateKeyPath != keyPath {
		t.Fatalf("expected original private key path %q, got %q", keyPath, second.PrivateKeyPath)
	}
	if strings.TrimSpace(second.PrivateKeyPEM) == "" {
		t.Fatal("expected private key PEM after deleting original file")
	}
}

func TestGetCredentialsWithSource_BackfillsMetadataForExistingPEM(t *testing.T) {
	modifiedAt := time.Date(2026, 3, 15, 4, 30, 0, 0, time.UTC)
	kr := &metadataKeyring{
		metadata: map[string]keyring.Metadata{
			keyringKey("legacy"): {
				Item: &keyring.Item{
					Key:   keyringKey("legacy"),
					Label: "ASC API Key (legacy)",
				},
				ModificationTime: modifiedAt,
			},
		},
		items: map[string]keyring.Item{},
	}
	withMetadataKeyring(t, kr)

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)

	privateKeyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("os.ReadFile(%q) error: %v", keyPath, err)
	}
	payload := credentialPayload{
		KeyID:          "KEY123",
		IssuerID:       "ISS456",
		PrivateKeyPath: keyPath,
		PrivateKeyPEM:  string(privateKeyPEM),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal() error: %v", err)
	}
	kr.items[keyringKey("legacy")] = keyring.Item{
		Key:   keyringKey("legacy"),
		Data:  data,
		Label: "ASC API Key (legacy)",
	}

	creds, source, err := GetCredentialsWithSource("legacy")
	if err != nil {
		t.Fatalf("GetCredentialsWithSource() error: %v", err)
	}
	if source != "keychain" {
		t.Fatalf("expected source keychain, got %q", source)
	}
	if strings.TrimSpace(creds.PrivateKeyPEM) == "" {
		t.Fatal("expected private key PEM from existing keychain payload")
	}

	summaries, err := ListCredentialSummaries()
	if err != nil {
		t.Fatalf("ListCredentialSummaries() error: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("expected one summary, got %d", len(summaries))
	}
	if summaries[0].KeyID != "KEY123" || summaries[0].IssuerID != "ISS456" {
		t.Fatalf("expected summary metadata from config fallback, got %#v", summaries[0])
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load() error: %v", err)
	}
	if len(cfg.KeychainMetadata) != 1 {
		t.Fatalf("expected one keychain metadata record, got %#v", cfg.KeychainMetadata)
	}
	if cfg.KeychainMetadata[0].Name != "legacy" || cfg.KeychainMetadata[0].KeyID != "KEY123" || cfg.KeychainMetadata[0].IssuerID != "ISS456" || cfg.KeychainMetadata[0].ModifiedAt != metadataModifiedAtString(modifiedAt) {
		t.Fatalf("unexpected keychain metadata record: %#v", cfg.KeychainMetadata[0])
	}

	item, err := kr.Get(keyringKey("legacy"))
	if err != nil {
		t.Fatalf("Get(keyring item) error: %v", err)
	}
	if item.Description != "" {
		t.Fatalf("expected keychain description to remain unchanged, got %q", item.Description)
	}
}

func TestGetCredentialsWithSource_BackfillsLegacyPEMOnlyOnce(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	previousKeyringOpener := keyringOpener
	previousLegacyKeyringOpener := legacyKeyringOpener
	kr := &countingKeyring{inner: keyring.NewArrayKeyring(nil)}
	keyringOpener = func() (keyring.Keyring, error) {
		return kr, nil
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	}
	t.Cleanup(func() {
		keyringOpener = previousKeyringOpener
		legacyKeyringOpener = previousLegacyKeyringOpener
	})

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	storeCredentialInKeyring(t, kr.inner, "legacy", "KEY123", "ISS456", keyPath)

	kr.setCalls = 0
	_, source, err := GetCredentialsWithSource("legacy")
	if err != nil {
		t.Fatalf("GetCredentialsWithSource() error: %v", err)
	}
	if source != "keychain" {
		t.Fatalf("expected source keychain, got %q", source)
	}
	if kr.setCalls != 1 {
		t.Fatalf("expected a single keychain rewrite for PEM backfill, got %d", kr.setCalls)
	}
}

func TestMigrateKeychainToConfigExportsMissingPrivateKeyPEM(t *testing.T) {
	for _, tt := range []struct {
		name           string
		missingKeyPath func(t *testing.T, exportPath string) string
	}{
		{
			name: "missing path elsewhere",
			missingKeyPath: func(t *testing.T, _ string) string {
				return filepath.Join(t.TempDir(), "missing", "AuthKey.p8")
			},
		},
		{
			name: "missing path is the export destination",
			missingKeyPath: func(_ *testing.T, exportPath string) string {
				return exportPath
			},
		},
		{
			name: "path now holds another key",
			missingKeyPath: func(t *testing.T, _ string) string {
				path := filepath.Join(t.TempDir(), "AuthKey.p8")
				writeECDSAPEM(t, path, 0o600, true)
				return path
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			newKr, _ := withSeparateKeyrings(t)
			configPath := os.Getenv("ASC_CONFIG_PATH")
			if configPath == "" {
				t.Fatal("expected ASC_CONFIG_PATH to be set")
			}

			sourceKeyPath := filepath.Join(t.TempDir(), "AuthKey-source.p8")
			writeECDSAPEM(t, sourceKeyPath, 0o600, true)
			privateKeyPEM, err := os.ReadFile(sourceKeyPath)
			if err != nil {
				t.Fatalf("os.ReadFile(%q) error: %v", sourceKeyPath, err)
			}

			exportPath := filepath.Join(filepath.Dir(configPath), "keys", "AuthKey_demo_profile_KEY123.p8")
			payload := credentialPayload{
				KeyID:          "KEY123",
				IssuerID:       "ISS456",
				PrivateKeyPath: tt.missingKeyPath(t, exportPath),
				PrivateKeyPEM:  string(privateKeyPEM),
			}
			item, err := keyringItemForCredential("demo profile", payload)
			if err != nil {
				t.Fatalf("keyringItemForCredential() error: %v", err)
			}
			if err := newKr.Set(item); err != nil {
				t.Fatalf("keyring Set() error: %v", err)
			}

			result, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
				ConfigPath: configPath,
			})
			if err != nil {
				t.Fatalf("MigrateKeychainToConfig() error: %v", err)
			}
			if result.ConfigPath != configPath {
				t.Fatalf("ConfigPath = %q, want %q", result.ConfigPath, configPath)
			}
			if len(result.Migrated) != 1 {
				t.Fatalf("expected one migrated credential, got %#v", result.Migrated)
			}
			if !result.Migrated[0].ExportedPrivateKey {
				t.Fatalf("expected exported private key flag, got %#v", result.Migrated[0])
			}

			cfg, err := config.LoadAt(configPath)
			if err != nil {
				t.Fatalf("config.LoadAt() error: %v", err)
			}
			if cfg.DefaultKeyName != "demo profile" {
				t.Fatalf("DefaultKeyName = %q, want demo profile", cfg.DefaultKeyName)
			}
			if len(cfg.Keys) != 1 {
				t.Fatalf("expected one config credential, got %#v", cfg.Keys)
			}
			if got := cfg.Keys[0].PrivateKeyPath; got != exportPath {
				t.Fatalf("expected migrated config to point at exported key %q, got %q", exportPath, got)
			}
			exportedPEM, err := os.ReadFile(exportPath)
			if err != nil {
				t.Fatalf("os.ReadFile(exported key) error: %v", err)
			}
			if string(exportedPEM) != string(privateKeyPEM) {
				t.Fatal("exported private key PEM did not match keychain PEM")
			}
			info, err := os.Stat(exportPath)
			if err != nil {
				t.Fatalf("os.Stat(exported key) error: %v", err)
			}
			if got := info.Mode().Perm(); got != 0o600 {
				t.Fatalf("expected exported key permissions 0600, got %#o", got)
			}
		})
	}
}

func TestMigrateKeychainToConfigKeepsExportedKeyWhenConfigUpdateFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permission bits are not enforced on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permission bits")
	}
	newKr, _ := withSeparateKeyrings(t)

	sourceKeyPath := filepath.Join(t.TempDir(), "AuthKey-source.p8")
	writeECDSAPEM(t, sourceKeyPath, 0o600, true)
	privateKeyPEM, err := os.ReadFile(sourceKeyPath)
	if err != nil {
		t.Fatalf("os.ReadFile(%q) error: %v", sourceKeyPath, err)
	}
	item, err := keyringItemForCredential("demo", credentialPayload{
		KeyID:          "KEY123",
		IssuerID:       "ISS456",
		PrivateKeyPath: filepath.Join(t.TempDir(), "missing", "AuthKey.p8"),
		PrivateKeyPEM:  string(privateKeyPEM),
	})
	if err != nil {
		t.Fatalf("keyringItemForCredential() error: %v", err)
	}
	if err := newKr.Set(item); err != nil {
		t.Fatalf("keyring Set() error: %v", err)
	}

	readOnlyDir := t.TempDir()
	if err := os.Chmod(readOnlyDir, 0o500); err != nil {
		t.Fatalf("os.Chmod() error: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(readOnlyDir, 0o700) })
	keyDir := filepath.Join(t.TempDir(), "keys")
	keyPath := filepath.Join(keyDir, migrationPrivateKeyFilename("demo", "KEY123"))

	_, err = MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
		ConfigPath:    filepath.Join(readOnlyDir, "config.json"),
		PrivateKeyDir: keyDir,
	})
	if err == nil || !strings.Contains(err.Error(), "failed to lock config") {
		t.Fatalf("MigrateKeychainToConfig() error = %v, want config lock failure", err)
	}
	if !strings.Contains(err.Error(), keyPath) {
		t.Fatalf("MigrateKeychainToConfig() error = %v, want exported key path %s", err, keyPath)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("exported key file was removed after failed config update: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("exported key file mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestMigrateKeychainToConfigExportsNoKeyWhenDestinationConfigIsInvalid(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)

	sourceKeyPath := filepath.Join(t.TempDir(), "AuthKey-source.p8")
	writeECDSAPEM(t, sourceKeyPath, 0o600, true)
	privateKeyPEM, err := os.ReadFile(sourceKeyPath)
	if err != nil {
		t.Fatalf("os.ReadFile(%q) error: %v", sourceKeyPath, err)
	}
	item, err := keyringItemForCredential("demo", credentialPayload{
		KeyID:          "KEY123",
		IssuerID:       "ISS456",
		PrivateKeyPath: filepath.Join(t.TempDir(), "missing", "AuthKey.p8"),
		PrivateKeyPEM:  string(privateKeyPEM),
	})
	if err != nil {
		t.Fatalf("keyringItemForCredential() error: %v", err)
	}
	if err := newKr.Set(item); err != nil {
		t.Fatalf("keyring Set() error: %v", err)
	}

	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(configPath, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("os.WriteFile() error: %v", err)
	}
	keyDir := filepath.Join(t.TempDir(), "keys")

	_, err = MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
		ConfigPath:    configPath,
		PrivateKeyDir: keyDir,
	})
	if !errors.Is(err, config.ErrParse) {
		t.Fatalf("MigrateKeychainToConfig() error = %v, want config.ErrParse", err)
	}
	if _, statErr := os.Stat(keyDir); !os.IsNotExist(statErr) {
		t.Fatalf("private key directory exists after rejected destination config: %v", statErr)
	}
}

func TestMigrateKeychainToConfigDefaultsToActiveConfigPath(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, "demo", "KEY123", "ISS456", keyPath)

	result, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{})
	if err != nil {
		t.Fatalf("MigrateKeychainToConfig() error: %v", err)
	}
	if result.ConfigPath != configPath {
		t.Fatalf("ConfigPath = %q, want active config path %q", result.ConfigPath, configPath)
	}
	cfg, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("config.LoadAt(active) error: %v", err)
	}
	if len(cfg.Keys) != 1 || cfg.Keys[0].Name != "demo" {
		t.Fatalf("expected migrated credential in active config, got %#v", cfg.Keys)
	}
}

func TestMigrateKeychainToConfigExportsCollidingProfileNames(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	sourceKeyPath := filepath.Join(t.TempDir(), "AuthKey-source.p8")
	writeECDSAPEM(t, sourceKeyPath, 0o600, true)
	privateKeyPEM, err := os.ReadFile(sourceKeyPath)
	if err != nil {
		t.Fatalf("os.ReadFile(%q) error: %v", sourceKeyPath, err)
	}

	for _, profile := range []struct {
		name  string
		keyID string
	}{
		{name: "prod", keyID: "KEY123"},
		{name: "prod.", keyID: "KEY456"},
	} {
		item, err := keyringItemForCredential(profile.name, credentialPayload{
			KeyID:          profile.keyID,
			IssuerID:       "ISS456",
			PrivateKeyPath: filepath.Join(t.TempDir(), profile.name, "missing.p8"),
			PrivateKeyPEM:  string(privateKeyPEM),
		})
		if err != nil {
			t.Fatalf("keyringItemForCredential(%q) error: %v", profile.name, err)
		}
		if err := newKr.Set(item); err != nil {
			t.Fatalf("keyring Set(%q) error: %v", profile.name, err)
		}
	}

	result, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
		ConfigPath: configPath,
	})
	if err != nil {
		t.Fatalf("MigrateKeychainToConfig() error: %v", err)
	}
	if len(result.Migrated) != 2 {
		t.Fatalf("expected two migrated credentials, got %#v", result.Migrated)
	}

	cfg, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("config.LoadAt() error: %v", err)
	}
	if len(cfg.Keys) != 2 {
		t.Fatalf("expected two config credentials, got %#v", cfg.Keys)
	}
	seen := map[string]struct{}{}
	for _, cred := range cfg.Keys {
		if cred.PrivateKeyPath == "" {
			t.Fatalf("expected exported key path for %#v", cred)
		}
		if _, ok := seen[cred.PrivateKeyPath]; ok {
			t.Fatalf("expected unique exported key path, got duplicate %q", cred.PrivateKeyPath)
		}
		seen[cred.PrivateKeyPath] = struct{}{}
		if _, err := os.Stat(cred.PrivateKeyPath); err != nil {
			t.Fatalf("expected exported key %q to exist: %v", cred.PrivateKeyPath, err)
		}
	}
}

func TestMigrateKeychainToConfigFailsWhenKeyMaterialIsMissing(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	missingKeyPath := filepath.Join(t.TempDir(), "missing", "AuthKey.p8")
	storeCredentialInKeyring(t, newKr, "demo", "KEY123", "ISS456", missingKeyPath)

	_, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
		ConfigPath: configPath,
	})
	if err == nil {
		t.Fatal("expected missing key material error")
	}
	if !strings.Contains(err.Error(), "private key file is missing") {
		t.Fatalf("expected missing private key error, got %v", err)
	}
}

func TestMigrateKeychainToConfigCanRemoveMigratedKeychainEntries(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, "demo", "KEY123", "ISS456", keyPath)

	result, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
		ConfigPath:     configPath,
		RemoveKeychain: true,
	})
	if err != nil {
		t.Fatalf("MigrateKeychainToConfig() error: %v", err)
	}
	if !result.RemovedFromKeychain {
		t.Fatalf("expected result to report keychain removal, got %#v", result)
	}
	if _, err := newKr.Get(keyringKey("demo")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("expected migrated keychain entry to be removed, got %v", err)
	}

	cfg, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("config.LoadAt() error: %v", err)
	}
	if len(cfg.Keys) != 1 || cfg.Keys[0].Name != "demo" {
		t.Fatalf("expected migrated config credential, got %#v", cfg.Keys)
	}
}

func TestMigrateKeychainToConfigRemovesOriginalSpacedKeychainName(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, " demo ", "KEY123", "ISS456", keyPath)

	result, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
		ConfigPath:     configPath,
		RemoveKeychain: true,
	})
	if err != nil {
		t.Fatalf("MigrateKeychainToConfig() error: %v", err)
	}
	if !result.RemovedFromKeychain {
		t.Fatalf("expected result to report keychain removal, got %#v", result)
	}
	if len(result.Migrated) != 1 || result.Migrated[0].Name != "demo" {
		t.Fatalf("expected trimmed config profile name, got %#v", result.Migrated)
	}
	if _, err := newKr.Get(keyringKey(" demo ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("expected original spaced keychain entry to be removed, got %v", err)
	}

	cfg, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("config.LoadAt() error: %v", err)
	}
	if len(cfg.Keys) != 1 || cfg.Keys[0].Name != "demo" {
		t.Fatalf("expected trimmed migrated config credential, got %#v", cfg.Keys)
	}
}

func TestMigrateKeychainToConfigRejectsTrimmedNameCollisions(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if configPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, "demo", "KEY123", "ISS456", keyPath)
	storeCredentialInKeyring(t, newKr, " demo ", "KEY456", "ISS789", keyPath)

	_, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
		ConfigPath:     configPath,
		RemoveKeychain: true,
	})
	if err == nil {
		t.Fatal("expected trimmed name collision error")
	}
	if !strings.Contains(err.Error(), `normalize to config profile "demo"`) {
		t.Fatalf("expected trimmed name collision error, got %v", err)
	}
	if _, err := config.LoadAt(configPath); !errors.Is(err, config.ErrNotFound) {
		t.Fatalf("expected config to remain unwritten, got %v", err)
	}
	if _, err := newKr.Get(keyringKey("demo")); err != nil {
		t.Fatalf("expected original demo keychain entry to remain, got %v", err)
	}
	if _, err := newKr.Get(keyringKey(" demo ")); err != nil {
		t.Fatalf("expected original spaced keychain entry to remain, got %v", err)
	}
}

func TestMigrateKeychainToConfigPreservesDestinationDefault(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	activeConfigPath := os.Getenv("ASC_CONFIG_PATH")
	if activeConfigPath == "" {
		t.Fatal("expected ASC_CONFIG_PATH to be set")
	}
	if err := config.SaveAt(activeConfigPath, &config.Config{DefaultKeyName: "alpha"}); err != nil {
		t.Fatalf("config.SaveAt(active) error: %v", err)
	}

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, "alpha", "KEY_ALPHA", "ISS_ALPHA", keyPath)
	storeCredentialInKeyring(t, newKr, "beta", "KEY_BETA", "ISS_BETA", keyPath)

	destinationPath := filepath.Join(t.TempDir(), "custom-config.json")
	if err := config.SaveAt(destinationPath, &config.Config{DefaultKeyName: "beta"}); err != nil {
		t.Fatalf("config.SaveAt(destination) error: %v", err)
	}

	result, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
		ConfigPath: destinationPath,
	})
	if err != nil {
		t.Fatalf("MigrateKeychainToConfig() error: %v", err)
	}
	if len(result.Migrated) != 2 {
		t.Fatalf("expected two migrated credentials, got %#v", result.Migrated)
	}

	cfg, err := config.LoadAt(destinationPath)
	if err != nil {
		t.Fatalf("config.LoadAt(destination) error: %v", err)
	}
	if cfg.DefaultKeyName != "beta" {
		t.Fatalf("DefaultKeyName = %q, want beta", cfg.DefaultKeyName)
	}
	if cfg.KeyID != "KEY_BETA" || cfg.IssuerID != "ISS_BETA" || cfg.PrivateKeyPath != keyPath {
		t.Fatalf("expected top-level fields to align with destination default beta, got %+v", cfg)
	}
}

func TestMigrateKeychainToConfigWarnsWhenKeychainRemovalFails(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	previousKeyringOpener := keyringOpener
	previousLegacyKeyringOpener := legacyKeyringOpener
	inner := keyring.NewArrayKeyring([]keyring.Item{})
	kr := &removeFailingKeyring{
		inner: inner,
		err:   errors.New("remove denied"),
	}
	keyringOpener = func() (keyring.Keyring, error) {
		return kr, nil
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	}
	t.Cleanup(func() {
		keyringOpener = previousKeyringOpener
		legacyKeyringOpener = previousLegacyKeyringOpener
	})

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	storeCredentialInKeyring(t, inner, "demo", "KEY123", "ISS456", keyPath)

	configPath := filepath.Join(t.TempDir(), "config.json")
	result, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
		ConfigPath:     configPath,
		RemoveKeychain: true,
	})
	if err != nil {
		t.Fatalf("MigrateKeychainToConfig() error: %v", err)
	}
	if result.RemovedFromKeychain {
		t.Fatalf("expected RemovedFromKeychain=false when removal fails, got %#v", result)
	}
	if len(result.Warnings) == 0 || !strings.Contains(result.Warnings[0], "remove denied") {
		t.Fatalf("expected removal warning, got %#v", result.Warnings)
	}
	if _, err := inner.Get(keyringKey("demo")); err != nil {
		t.Fatalf("expected keychain entry to remain after removal failure, got %v", err)
	}

	cfg, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("config.LoadAt() error: %v", err)
	}
	if len(cfg.Keys) != 1 || cfg.Keys[0].Name != "demo" {
		t.Fatalf("expected config migration to remain successful, got %#v", cfg.Keys)
	}
}

func TestRemoveAllCredentials(t *testing.T) {
	withArrayKeyring(t)

	if err := StoreCredentialsWithKeyType("my-key", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}

	if err := RemoveAllCredentialsWithOptions(RemoveOptions{}); err != nil {
		t.Fatalf("RemoveAllCredentials() error: %v", err)
	}

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	if len(creds) != 0 {
		t.Fatalf("expected no credentials after removal, got %d", len(creds))
	}
}

func TestRemoveCredentialsKeepsKeychainWhenInterrupted(t *testing.T) {
	withArrayKeyring(t)

	if err := StoreCredentialsWithKeyType("my-key", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatal(err)
	}
	// Without a config to change, nothing waits for the config lock.
	path, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := RemoveAllCredentialsWithOptions(RemoveOptions{Context: ctx}); !errors.Is(err, context.Canceled) {
		t.Fatalf("RemoveAllCredentialsWithOptions() error = %v, want context.Canceled", err)
	}
	if err := RemoveCredentialsWithOptions("my-key", RemoveOptions{Context: ctx}); !errors.Is(err, context.Canceled) {
		t.Fatalf("RemoveCredentialsWithOptions() error = %v, want context.Canceled", err)
	}
	creds, err := ListCredentials()
	if err != nil || len(creds) != 1 {
		t.Fatalf("credentials after an interrupted removal = %+v, %v, want the stored one", creds, err)
	}
}

func TestRemoveAllCredentialsPreservesConfigSettings(t *testing.T) {
	withArrayKeyring(t)

	configPath, err := config.Path()
	if err != nil {
		t.Fatalf("config.Path() error: %v", err)
	}
	timeout, err := config.ParseDurationValue("60s")
	if err != nil {
		t.Fatalf("ParseDurationValue() error: %v", err)
	}
	if err := config.SaveAt(configPath, &config.Config{
		KeyID:          "KEY123",
		IssuerID:       "ISS456",
		PrivateKeyPath: "/tmp/AuthKey.p8",
		DefaultKeyName: "demo",
		AppID:          "12345",
		VendorNumber:   "67890",
		Timeout:        timeout,
	}); err != nil {
		t.Fatalf("config.SaveAt() error: %v", err)
	}

	if err := RemoveAllCredentialsWithOptions(RemoveOptions{}); err != nil {
		t.Fatalf("RemoveAllCredentials() error: %v", err)
	}

	cfg, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("config.LoadAt() error: %v", err)
	}
	if cfg.KeyID != "" || cfg.IssuerID != "" || cfg.PrivateKeyPath != "" || cfg.DefaultKeyName != "" {
		t.Fatalf("expected credentials cleared, got %+v", cfg)
	}
	if cfg.AppID != "12345" || cfg.VendorNumber != "67890" || cfg.Timeout.String() != "60s" {
		t.Fatalf("expected settings preserved, got %+v", cfg)
	}
}

func TestRemoveAllCredentials_ClearsStoredKeychainMetadata(t *testing.T) {
	withArrayKeyring(t)

	path, err := config.Path()
	if err != nil {
		t.Fatalf("config.Path() error: %v", err)
	}
	if err := config.SaveAt(path, &config.Config{
		KeychainMetadata: []config.KeychainMetadata{{
			Name:     "legacy",
			KeyID:    "KEY123",
			IssuerID: "ISS456",
		}},
	}); err != nil {
		t.Fatalf("config.SaveAt() error: %v", err)
	}

	if err := RemoveAllCredentialsWithOptions(RemoveOptions{}); err != nil {
		t.Fatalf("RemoveAllCredentials() error: %v", err)
	}

	cfg, err := config.LoadAt(path)
	if err != nil {
		t.Fatalf("config.LoadAt() error: %v", err)
	}
	if len(cfg.KeychainMetadata) != 0 {
		t.Fatalf("expected keychain metadata to be cleared, got %#v", cfg.KeychainMetadata)
	}
}

func TestRemoveAllCredentialsWithOptions_ReportsKeychainRemovalErrors(t *testing.T) {
	locked := func() (keyring.Keyring, error) {
		return failingKeyring{err: errors.New("user interaction is not allowed (-25308)")}, nil
	}
	unavailable := func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	}
	tests := []struct {
		name       string
		current    func() (keyring.Keyring, error)
		legacy     func() (keyring.Keyring, error)
		wantLocked bool
	}{
		{name: "locked keychain", current: locked, wantLocked: true},
		{name: "locked legacy keychain", legacy: locked, wantLocked: true},
		{name: "unavailable keychain", current: unavailable, legacy: unavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withSeparateKeyrings(t)
			if tt.current != nil {
				keyringOpener = tt.current
			}
			if tt.legacy != nil {
				legacyKeyringOpener = tt.legacy
			}

			err := RemoveAllCredentialsWithOptions(RemoveOptions{})
			if !tt.wantLocked {
				if err != nil {
					t.Fatalf("RemoveAllCredentialsWithOptions() error: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrKeychainInteractionNotAllowed) {
				t.Fatalf("expected ErrKeychainInteractionNotAllowed, got %v", err)
			}
			// Bypassing the keychain leaves its entries in place, so it is no way out for logout.
			if strings.Contains(err.Error(), "ASC_BYPASS_KEYCHAIN") {
				t.Fatalf("expected no keychain bypass hint, got %v", err)
			}
		})
	}
}

func TestStoreCredentialsFallbackToConfig(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("HOME", tempDir)

	previous := keyringOpener
	keyringOpener = func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	}
	t.Cleanup(func() {
		keyringOpener = previous
	})

	if err := StoreCredentialsWithKeyType("test-fallback", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	if len(creds) != 1 {
		t.Fatalf("expected 1 credential, got %d", len(creds))
	}
	if creds[0].KeyID != "KEY123" {
		t.Fatalf("expected KeyID KEY123, got %q", creds[0].KeyID)
	}
}

func TestStoreCredentialsNamesApprovalCommandWhenPromptsAreOff(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	previousKeyringOpener := keyringOpener
	previousLegacyKeyringOpener := legacyKeyringOpener
	t.Cleanup(func() {
		keyringOpener = previousKeyringOpener
		legacyKeyringOpener = previousLegacyKeyringOpener
	})
	keyringOpener = func() (keyring.Keyring, error) {
		return failingKeyring{err: errors.New("Failed to query keychain: (-25308)")}, nil
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) { return nil, keyring.ErrNoAvailImpl }

	err := StoreCredentialsWithKeyType("agent", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam)
	if !errors.Is(err, ErrKeychainWriteFailed) || !errors.Is(err, ErrKeychainInteractionNotAllowed) || !strings.Contains(err.Error(), "run `asc auth status --validate` once in Terminal") {
		t.Fatalf("StoreCredentialsWithKeyType() error = %v, want the approval guidance", err)
	}
}

func TestGetCredentialsWithSourceUsesConfigWhenKeychainNeedsApprovalWithPromptsOff(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	cfg := &config.Config{
		DefaultKeyName: "agent",
		Keys:           []config.Credential{{Name: "agent", KeyID: "CFGKEY", IssuerID: "CFGISSUER", PrivateKeyPath: "/tmp/AuthKey.p8"}},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}
	previousKeyringOpener := keyringOpener
	previousLegacyKeyringOpener := legacyKeyringOpener
	t.Cleanup(func() {
		keyringOpener = previousKeyringOpener
		legacyKeyringOpener = previousLegacyKeyringOpener
	})
	keyringOpener = func() (keyring.Keyring, error) {
		return listedKeyring{failingKeyring: failingKeyring{err: fmt.Errorf("%w (-25308)", ErrKeychainInteractionNotAllowed)}, keys: []string{keyringKey("agent")}}, nil
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) { return nil, keyring.ErrNoAvailImpl }

	for _, profile := range []string{"", "agent"} {
		got, source, err := GetCredentialsWithSource(profile)
		if err != nil || source != "config" || got.KeyID != "CFGKEY" {
			t.Fatalf("GetCredentialsWithSource(%q) = %+v, %q, %v; want config credentials", profile, got, source, err)
		}
	}
}

func TestGetCredentialsWithSourceUsesRecordedKeyFileWhenKeychainNeedsApproval(t *testing.T) {
	login := func(t *testing.T, _ keyring.Keyring, keyPath string) {
		if err := StoreCredentialsWithKeyType("agent", "KEY", "ISS", keyPath, config.CredentialKeyTypeTeam); err != nil {
			t.Fatalf("StoreCredentialsWithKeyType() error: %v", err)
		}
	}
	earlierRead := func(t *testing.T, kr keyring.Keyring, keyPath string) {
		if err := config.SaveAt(os.Getenv("ASC_CONFIG_PATH"), &config.Config{}); err != nil {
			t.Fatalf("SaveAt() error: %v", err)
		}
		storeCredentialInKeyring(t, kr, "agent", "KEY", "ISS", keyPath)
		if _, err := GetCredentials("agent"); err != nil {
			t.Fatalf("GetCredentials() error: %v", err)
		}
	}
	tests := []struct {
		name       string
		profile    string
		record     func(*testing.T, keyring.Keyring, string)
		change     func(*testing.T, string)
		individual bool
		removed    bool
		wantErr    bool
	}{
		{name: "recorded at login", record: login},
		{name: "individual key recorded at login", individual: true, record: func(t *testing.T, _ keyring.Keyring, keyPath string) {
			if err := StoreCredentialsWithKeyType("agent", "KEY", "", keyPath, config.CredentialKeyTypeIndividual); err != nil {
				t.Fatalf("StoreCredentialsWithKeyType() error: %v", err)
			}
		}},
		{name: "recorded by an earlier read", profile: "agent", record: earlierRead},
		{name: "relative path read from another directory", record: func(t *testing.T, kr keyring.Keyring, keyPath string) {
			t.Chdir(filepath.Dir(keyPath))
			login(t, kr, filepath.Base(keyPath))
			t.Chdir(t.TempDir())
			if _, err := GetCredentials("agent"); err != nil {
				t.Fatalf("GetCredentials() error: %v", err)
			}
		}},
		{name: "file now holds another key", record: login, wantErr: true, change: func(t *testing.T, keyPath string) {
			writeECDSAPEM(t, keyPath, 0o600, true)
		}},
		{name: "profile removed, old keychain still has another", record: login, removed: true, wantErr: true},
		{name: "file removed", record: login, wantErr: true, change: func(t *testing.T, keyPath string) {
			if err := os.Remove(keyPath); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "profile stored again from PEM text", record: login, wantErr: true, change: func(t *testing.T, _ string) {
			otherPath := filepath.Join(t.TempDir(), "Other.p8")
			writeECDSAPEM(t, otherPath, 0o600, true)
			otherPEM, err := os.ReadFile(otherPath)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := StoreCredentialsPEMWithKeyType("agent", "KEY2", "ISS", string(otherPEM), config.CredentialKeyTypeTeam); err != nil {
				t.Fatalf("StoreCredentialsPEMWithKeyType() error: %v", err)
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			kr, _ := withSeparateKeyrings(t)
			keyPath := filepath.Join(t.TempDir(), "AuthKey_KEY.p8")
			writeECDSAPEM(t, keyPath, 0o600, true)
			keyPEM, err := os.ReadFile(keyPath)
			if err != nil {
				t.Fatal(err)
			}
			test.record(t, kr, keyPath)
			if test.change != nil {
				test.change(t, keyPath)
			}
			needsApproval := func(name string) func() (keyring.Keyring, error) {
				return func() (keyring.Keyring, error) {
					return listedKeyring{failingKeyring: failingKeyring{err: fmt.Errorf("%w (-25308)", ErrKeychainInteractionNotAllowed)}, keys: []string{keyringKey(name)}}, nil
				}
			}
			if test.removed {
				if err := kr.Remove(keyringKey("agent")); err != nil {
					t.Fatal(err)
				}
				legacyKeyringOpener = needsApproval("old")
			} else {
				keyringOpener = needsApproval("agent")
			}

			got, _, err := GetCredentialsWithSource(test.profile)
			if test.wantErr {
				if !errors.Is(err, ErrKeychainInteractionNotAllowed) {
					t.Fatalf("GetCredentialsWithSource() = %+v, %v; want the approval error", got, err)
				}
			} else if err != nil || got.KeyID != "KEY" || (got.IssuerID == "ISS") == test.individual || config.IsIndividualCredentialKeyType(got.KeyType) != test.individual || got.PrivateKeyPEM != string(keyPEM) {
				t.Fatalf("GetCredentialsWithSource() = %+v, %v; want the key from %s", got, err, keyPath)
			}
			data, err := os.ReadFile(os.Getenv("ASC_CONFIG_PATH"))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(data, []byte("PRIVATE KEY")) {
				t.Fatalf("config holds key material: %s", data)
			}
		})
	}
}

// approvalKeyring needs approval for every read. With prompts on it opens a
// dialog, which someone approves.
type approvalKeyring struct {
	keyring.Keyring
	promptsOff *bool
	dialogs    *int
}

func (k approvalKeyring) Get(key string) (keyring.Item, error) {
	if *k.promptsOff {
		return keyring.Item{}, fmt.Errorf("%w (-25308)", ErrKeychainInteractionNotAllowed)
	}
	*k.dialogs++
	return k.Keyring.Get(key)
}

func (k approvalKeyring) GetMetadata(key string) (keyring.Metadata, error) {
	item, err := k.Keyring.Get(key)
	item.Data = nil
	return keyring.Metadata{Item: &item}, err
}

func TestRunWithoutTerminalOpensApprovalDialogOnlyWithoutKeyFile(t *testing.T) {
	tests := []struct {
		name        string
		terminal    bool
		noDefault   bool
		oldKeychain bool
		removeFile  bool
		replaced    bool
		wantDialogs int
		wantSource  string
	}{
		{name: "key file still there", wantSource: "config"},
		{name: "only profile without a default", noDefault: true, wantSource: "config"},
		{name: "old keychain still has profiles", oldKeychain: true, wantSource: "config"},
		{name: "profile replaced with another config", replaced: true, wantDialogs: 1, wantSource: "keychain"},
		{name: "key file removed", removeFile: true, wantDialogs: 1, wantSource: "keychain"},
		{name: "run with a terminal", terminal: true, wantDialogs: 1, wantSource: "keychain"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			kr, oldKr := withSeparateKeyrings(t)
			keyPath := filepath.Join(t.TempDir(), "AuthKey_KEY.p8")
			writeECDSAPEM(t, keyPath, 0o600, true)
			keyPEM, err := os.ReadFile(keyPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := StoreCredentialsWithKeyType("agent", "KEY", "ISS", keyPath, config.CredentialKeyTypeTeam); err != nil {
				t.Fatalf("StoreCredentialsWithKeyType() error: %v", err)
			}
			if test.oldKeychain {
				storeCredentialInKeyring(t, oldKr, "old", "OLDKEY", "ISS", keyPath)
			}
			wantKeyID := "KEY"
			if test.noDefault {
				if err := saveDefaultName(""); err != nil {
					t.Fatal(err)
				}
			}
			if test.replaced {
				configPath := os.Getenv("ASC_CONFIG_PATH")
				t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "other.json"))
				wantKeyID = "NEWKEY"
				if err := StoreCredentialsWithKeyType("agent", wantKeyID, "ISS", keyPath, config.CredentialKeyTypeTeam); err != nil {
					t.Fatal(err)
				}
				t.Setenv("ASC_CONFIG_PATH", configPath)
			}
			if test.removeFile {
				if err := os.Remove(keyPath); err != nil {
					t.Fatal(err)
				}
			}
			promptsOff, dialogs := false, 0
			keyringOpener = func() (keyring.Keyring, error) {
				return approvalKeyring{Keyring: kr, promptsOff: &promptsOff, dialogs: &dialogs}, nil
			}
			previousWait, previousSuppress := keychainApprovalWait, suppressKeychainPrompts
			t.Cleanup(func() { keychainApprovalWait, suppressKeychainPrompts = previousWait, previousSuppress })
			keychainApprovalWait = func() time.Duration {
				if test.terminal {
					return 0
				}
				return 30 * time.Second
			}
			suppressKeychainPrompts = func() func() {
				promptsOff = true
				return func() { promptsOff = false }
			}

			var got *config.Config
			var source string
			stderr := captureStderr(t, func() { got, source, err = GetCredentialsWithSource("") })
			if err != nil || source != test.wantSource || got.KeyID != wantKeyID || got.PrivateKeyPEM != string(keyPEM) {
				t.Fatalf("GetCredentialsWithSource() = %+v, %q, %v; want %s from %s", got, source, err, wantKeyID, test.wantSource)
			}
			if dialogs != test.wantDialogs {
				t.Fatalf("approval dialogs = %d, want %d", dialogs, test.wantDialogs)
			}
			wantNotice := dialogs > 0 && !test.terminal
			announced := strings.Contains(stderr, `"Always Allow"`) && strings.Contains(stderr, "30 seconds")
			if announced != wantNotice || !wantNotice && stderr != "" {
				t.Fatalf("stderr = %q; want the dialog announced: %t", stderr, wantNotice)
			}
		})
	}
}

func TestRecordedKeyFileLeavesRepoConfigUntouched(t *testing.T) {
	kr, _ := withSeparateKeyrings(t)
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("HOME", t.TempDir())
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	if err := config.SaveAt(globalPath, &config.Config{}); err != nil {
		t.Fatalf("SaveAt(global) error: %v", err)
	}
	repo := t.TempDir()
	repoConfig := filepath.Join(repo, ".asc", "config.json")
	if err := config.SaveAt(repoConfig, &config.Config{AppID: "123"}); err != nil {
		t.Fatalf("SaveAt(repo) error: %v", err)
	}
	before, err := os.ReadFile(repoConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	keyPath := filepath.Join(t.TempDir(), "AuthKey_KEY.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	storeCredentialInKeyring(t, kr, "agent", "KEY", "ISS", keyPath)
	if _, err := GetCredentials("agent"); err != nil {
		t.Fatalf("GetCredentials() error: %v", err)
	}
	keyringOpener = func() (keyring.Keyring, error) {
		return listedKeyring{failingKeyring: failingKeyring{err: fmt.Errorf("%w (-25308)", ErrKeychainInteractionNotAllowed)}, keys: []string{keyringKey("agent")}}, nil
	}

	got, _, err := GetCredentialsWithSource("agent")
	if err != nil || got.KeyID != "KEY" {
		t.Fatalf("GetCredentialsWithSource() = %+v, %v; want the recorded key file", got, err)
	}
	after, err := os.ReadFile(repoConfig)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("repo config changed:\n%s", after)
	}
}

func TestKeychainReadDoesNotCreateConfigFile(t *testing.T) {
	kr, _ := withSeparateKeyrings(t)
	keyPath := filepath.Join(t.TempDir(), "AuthKey_KEY.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	storeCredentialInKeyring(t, kr, "agent", "KEY", "ISS", keyPath)
	configDir := filepath.Join(t.TempDir(), ".asc")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(configDir, "config.json"))

	if _, err := GetCredentials("agent"); err != nil {
		t.Fatalf("GetCredentials() error: %v", err)
	}
	if _, err := os.Stat(configDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(config dir) error = %v; want no config dir, config, or lock file after a keychain read", err)
	}
}

func TestGetCredentialsWithSourceKeepsPinnedDefaultWhenKeychainNeedsApproval(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("HOME", t.TempDir())
	repo := t.TempDir()
	if err := config.SaveAt(filepath.Join(repo, ".asc", "config.json"), &config.Config{DefaultKeyName: "pinned"}); err != nil {
		t.Fatalf("SaveAt(repo) error: %v", err)
	}
	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	global := &config.Config{Keys: []config.Credential{{Name: "other", KeyID: "OTHERKEY", IssuerID: "ISS", PrivateKeyPath: "/tmp/AuthKey.p8"}}}
	if err := config.SaveAt(globalPath, global); err != nil {
		t.Fatalf("SaveAt(global) error: %v", err)
	}
	t.Chdir(repo)
	previousKeyringOpener := keyringOpener
	previousLegacyKeyringOpener := legacyKeyringOpener
	t.Cleanup(func() {
		keyringOpener = previousKeyringOpener
		legacyKeyringOpener = previousLegacyKeyringOpener
	})
	keyringOpener = func() (keyring.Keyring, error) {
		return listedKeyring{failingKeyring: failingKeyring{err: fmt.Errorf("%w (-25308)", ErrKeychainInteractionNotAllowed)}, keys: []string{keyringKey("pinned")}}, nil
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) { return nil, keyring.ErrNoAvailImpl }

	got, source, err := GetCredentialsWithSource("")
	if !errors.Is(err, ErrKeychainInteractionNotAllowed) {
		t.Fatalf("GetCredentialsWithSource(\"\") = %+v, %q, %v; want the approval error, not another profile", got, source, err)
	}
}

func TestStoreCredentials_TrimsKeychainProfileNameBeforeSelectingDefault(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	storeCredentialInKeyring(t, newKr, "  spaced  ", "OLDKEY", "OLDISSUER", "/tmp/OldAuthKey.p8")

	if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}

	creds, err := GetCredentials("spaced")
	if err != nil {
		t.Fatalf("GetCredentials(trimmed profile) error: %v", err)
	}
	if creds.KeyID != "KEY123" || creds.IssuerID != "ISS456" {
		t.Fatalf("expected trimmed keychain profile credentials, got %+v", creds)
	}
	defaultCreds, err := GetCredentials("")
	if err != nil {
		t.Fatalf("GetCredentials(default) error: %v", err)
	}
	if defaultCreds.KeyID != "KEY123" || defaultCreds.IssuerID != "ISS456" {
		t.Fatalf("expected trimmed profile to remain default, got %+v", defaultCreds)
	}

	items, err := newKr.Keys()
	if err != nil {
		t.Fatalf("keychain Keys() error: %v", err)
	}
	for _, item := range items {
		if strings.Contains(item, "  spaced  ") {
			t.Fatalf("expected keychain profile key to use trimmed name, got %q", item)
		}
	}
}

func TestStoreCredentials_RemovesPreNormalizedProfileFromLegacyKeychain(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	storeCredentialInKeyring(t, legacyKr, "  spaced  ", "OLDKEY", "OLDISSUER", "/tmp/OldAuthKey.p8")

	if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}
	if _, err := legacyKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("legacy raw credential error = %v, want ErrKeyNotFound", err)
	}
	item, err := newKr.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("normalized credential error: %v", err)
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		t.Fatalf("decode normalized credential: %v", err)
	}
	if payload.KeyID != "KEY123" || payload.IssuerID != "ISS456" {
		t.Fatalf("normalized payload = %+v", payload)
	}
}

func TestStoreCredentials_RejectsDistinctNormalizedProfileCollisionBeforeMutation(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	keyDir := t.TempDir()
	canonicalPath := filepath.Join(keyDir, "Canonical.p8")
	writeECDSAPEM(t, canonicalPath, 0o600, true)
	rawPath := filepath.Join(keyDir, "Raw.p8")
	writeECDSAPEM(t, rawPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, "spaced", "CANONICAL", "ISSUER-CANONICAL", canonicalPath)
	storeCredentialInKeyring(t, legacyKr, "  spaced  ", "RAW", "ISSUER-RAW", rawPath)

	err := StoreCredentialsWithKeyType("  spaced  ", "NEW", "ISSUER-NEW", "/tmp/new.p8", config.CredentialKeyTypeTeam)
	wantErr := `credential profile name "  spaced  " conflicts with existing normalized profile "spaced"`
	if err == nil || err.Error() != wantErr {
		t.Fatalf("StoreCredentials() error = %v, want %q", err, wantErr)
	}

	canonical, err := newKr.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("canonical credential error: %v", err)
	}
	var canonicalPayload credentialPayload
	if err := json.Unmarshal(canonical.Data, &canonicalPayload); err != nil {
		t.Fatalf("decode canonical credential: %v", err)
	}
	if canonicalPayload.KeyID != "CANONICAL" {
		t.Fatalf("canonical credential was mutated: %+v", canonicalPayload)
	}
	if _, err := legacyKr.Get(keyringKey("  spaced  ")); err != nil {
		t.Fatalf("raw legacy credential was removed: %v", err)
	}
}

func TestStoreCredentials_RejectsDistinctThirdNormalizedSpellingBeforeMutation(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	keyDir := t.TempDir()
	canonicalPath := filepath.Join(keyDir, "Canonical.p8")
	writeECDSAPEM(t, canonicalPath, 0o600, true)
	thirdPath := filepath.Join(keyDir, "Third.p8")
	writeECDSAPEM(t, thirdPath, 0o600, true)
	incomingPath := filepath.Join(keyDir, "Incoming.p8")
	writeECDSAPEM(t, incomingPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, "spaced", "CANONICAL", "ISSUER-CANONICAL", canonicalPath)
	storeCredentialInKeyring(t, legacyKr, "\tspaced ", "THIRD", "ISSUER-THIRD", thirdPath)

	err := StoreCredentialsWithKeyType("  spaced  ", "INCOMING", "ISSUER-INCOMING", incomingPath, config.CredentialKeyTypeTeam)
	if err == nil || !strings.Contains(err.Error(), "conflicts with existing normalized profile") {
		t.Fatalf("StoreCredentials() error = %v, want normalized profile collision", err)
	}

	canonical, err := newKr.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("canonical credential error: %v", err)
	}
	var canonicalPayload credentialPayload
	if err := json.Unmarshal(canonical.Data, &canonicalPayload); err != nil {
		t.Fatalf("decode canonical credential: %v", err)
	}
	if canonicalPayload.KeyID != "CANONICAL" {
		t.Fatalf("canonical credential was mutated: %+v", canonicalPayload)
	}
	if _, err := legacyKr.Get(keyringKey("\tspaced ")); err != nil {
		t.Fatalf("third spelling was removed: %v", err)
	}
}

func TestStoreCredentials_CanonicalLoginRejectsDistinctNormalizedSpellingBeforeMutation(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	keyDir := t.TempDir()
	canonicalPath := filepath.Join(keyDir, "Canonical.p8")
	writeECDSAPEM(t, canonicalPath, 0o600, true)
	rawPath := filepath.Join(keyDir, "Raw.p8")
	writeECDSAPEM(t, rawPath, 0o600, true)
	incomingPath := filepath.Join(keyDir, "Incoming.p8")
	writeECDSAPEM(t, incomingPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, "spaced", "CANONICAL", "ISSUER-CANONICAL", canonicalPath)
	storeCredentialInKeyring(t, legacyKr, "  spaced  ", "RAW", "ISSUER-RAW", rawPath)

	err := StoreCredentialsWithKeyType("spaced", "INCOMING", "ISSUER-INCOMING", incomingPath, config.CredentialKeyTypeTeam)
	if err == nil || !strings.Contains(err.Error(), "conflicts with existing normalized profile") {
		t.Fatalf("StoreCredentials() error = %v, want normalized profile collision", err)
	}

	canonical, err := newKr.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("canonical credential error: %v", err)
	}
	var canonicalPayload credentialPayload
	if err := json.Unmarshal(canonical.Data, &canonicalPayload); err != nil {
		t.Fatalf("decode canonical credential: %v", err)
	}
	if canonicalPayload.KeyID != "CANONICAL" {
		t.Fatalf("canonical credential was mutated: %+v", canonicalPayload)
	}
	if _, err := legacyKr.Get(keyringKey("  spaced  ")); err != nil {
		t.Fatalf("raw credential was removed: %v", err)
	}
}

func TestStoreCredentials_UnusableCurrentSpellingDoesNotHideUsableLegacyCollision(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	keyDir := t.TempDir()
	canonicalPath := filepath.Join(keyDir, "Canonical.p8")
	writeECDSAPEM(t, canonicalPath, 0o600, true)
	legacyPath := filepath.Join(keyDir, "Legacy.p8")
	writeECDSAPEM(t, legacyPath, 0o600, true)
	incomingPath := filepath.Join(keyDir, "Incoming.p8")
	writeECDSAPEM(t, incomingPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, "spaced", "CANONICAL", "ISSUER-CANONICAL", canonicalPath)
	if err := newKr.Set(keyring.Item{Key: keyringKey("  spaced  "), Data: []byte("not-json")}); err != nil {
		t.Fatalf("seed unusable current credential: %v", err)
	}
	storeCredentialInKeyring(t, legacyKr, "  spaced  ", "LEGACY", "ISSUER-LEGACY", legacyPath)

	err := StoreCredentialsWithKeyType("spaced", "INCOMING", "ISSUER-INCOMING", incomingPath, config.CredentialKeyTypeTeam)
	if err == nil || !strings.Contains(err.Error(), "conflicts with existing normalized profile") {
		t.Fatalf("StoreCredentials() error = %v, want normalized profile collision", err)
	}
	if _, err := legacyKr.Get(keyringKey("  spaced  ")); err != nil {
		t.Fatalf("usable legacy credential was removed: %v", err)
	}
}

func TestStoreCredentials_IndividualCollisionIgnoresStaleIssuer(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	keyPath := filepath.Join(t.TempDir(), "Individual.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	privateKeyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("read private key: %v", err)
	}
	for kr, entry := range map[keyring.Keyring]struct {
		name     string
		issuerID string
	}{
		newKr:    {name: "spaced", issuerID: "STALE-ISSUER"},
		legacyKr: {name: "  spaced  ", issuerID: ""},
	} {
		item, err := keyringItemForCredential(entry.name, credentialPayload{
			KeyID:          "INDIVIDUAL-KEY",
			IssuerID:       entry.issuerID,
			PrivateKeyPath: keyPath,
			PrivateKeyPEM:  string(privateKeyPEM),
			KeyType:        config.CredentialKeyTypeIndividual,
		})
		if err != nil {
			t.Fatalf("credential item: %v", err)
		}
		if err := kr.Set(item); err != nil {
			t.Fatalf("seed credential %q: %v", entry.name, err)
		}
	}

	if err := StoreCredentialsWithKeyType(
		"  spaced  ",
		"INDIVIDUAL-KEY",
		"",
		keyPath,
		config.CredentialKeyTypeIndividual,
	); err != nil {
		t.Fatalf("StoreCredentialsWithKeyType() error: %v", err)
	}
	if _, err := legacyKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("equivalent individual credential error = %v, want ErrKeyNotFound", err)
	}
}

func TestStoreCredentials_RetryCompletesPartialLegacyCleanup(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	keyDir := t.TempDir()
	oldPath := filepath.Join(keyDir, "OldAuthKey.p8")
	writeECDSAPEM(t, oldPath, 0o600, true)
	newPath := filepath.Join(keyDir, "AuthKey.p8")
	writeECDSAPEM(t, newPath, 0o600, true)
	storeCredentialInKeyring(t, legacyKr, "  spaced  ", "OLDKEY", "OLDISSUER", oldPath)

	previousLegacy := legacyKeyringOpener
	transientLegacy := &transientRemoveFailingKeyring{
		inner:             legacyKr,
		remainingFailures: 1,
		err:               errors.New("legacy keyring locked"),
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		return transientLegacy, nil
	}
	t.Cleanup(func() { legacyKeyringOpener = previousLegacy })

	firstErr := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", newPath, config.CredentialKeyTypeTeam)
	if firstErr == nil || !strings.Contains(firstErr.Error(), "legacy keyring locked") {
		t.Fatalf("first StoreCredentials() error = %v, want legacy cleanup failure", firstErr)
	}
	if _, err := newKr.Get(keyringKey("spaced")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("canonical credential after rollback error = %v, want ErrKeyNotFound", err)
	}
	if _, err := legacyKr.Get(keyringKey("  spaced  ")); err != nil {
		t.Fatalf("legacy credential should remain after failed removal: %v", err)
	}

	if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", newPath, config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("retry StoreCredentials() error = %v", err)
	}
	if _, err := legacyKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("legacy credential after retry error = %v, want ErrKeyNotFound", err)
	}
	defaultCreds, err := GetCredentials("")
	if err != nil {
		t.Fatalf("GetCredentials(default) error = %v", err)
	}
	if defaultCreds.KeyID != "KEY123" || defaultCreds.IssuerID != "ISS456" {
		t.Fatalf("default credentials after retry = %+v", defaultCreds)
	}
}

func TestStoreCredentials_RestoresEarlierVariantsWhenLaterCleanupFails(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	keyDir := t.TempDir()
	oldPath := filepath.Join(keyDir, "OldAuthKey.p8")
	writeECDSAPEM(t, oldPath, 0o600, true)
	newPath := filepath.Join(keyDir, "AuthKey.p8")
	writeECDSAPEM(t, newPath, 0o600, true)
	storeCredentialInKeyring(t, legacyKr, "  spaced", "OLDKEY", "OLDISSUER", oldPath)
	storeCredentialInKeyring(t, legacyKr, " spaced ", "OLDKEY", "OLDISSUER", oldPath)

	previousLegacy := legacyKeyringOpener
	failingLegacy := &nthRemoveFailingKeyring{
		inner:      legacyKr,
		failOnCall: 2,
		err:        errors.New("legacy keyring locked"),
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		return failingLegacy, nil
	}
	t.Cleanup(func() { legacyKeyringOpener = previousLegacy })

	err := StoreCredentialsWithKeyType("spaced", "KEY123", "ISS456", newPath, config.CredentialKeyTypeTeam)
	if err == nil || !strings.Contains(err.Error(), "legacy keyring locked") {
		t.Fatalf("StoreCredentials() error = %v, want legacy cleanup failure", err)
	}
	if _, err := newKr.Get(keyringKey("spaced")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("canonical credential after rollback error = %v, want ErrKeyNotFound", err)
	}
	for _, name := range []string{"  spaced", " spaced "} {
		if _, err := legacyKr.Get(keyringKey(name)); err != nil {
			t.Fatalf("legacy credential %q should be restored after failed cleanup: %v", name, err)
		}
	}
}

func TestStoreCredentials_IgnoresPathOnlyCollisionWithInsecurePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not enforce Unix private-key permission bits")
	}
	newKr, legacyKr := withSeparateKeyrings(t)
	keyDir := t.TempDir()
	canonicalPath := filepath.Join(keyDir, "Canonical.p8")
	writeECDSAPEM(t, canonicalPath, 0o600, true)
	insecurePath := filepath.Join(keyDir, "Insecure.p8")
	writeECDSAPEM(t, insecurePath, 0o644, true)
	incomingPath := filepath.Join(keyDir, "Incoming.p8")
	writeECDSAPEM(t, incomingPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, "spaced", "CANONICAL", "ISSUER-CANONICAL", canonicalPath)
	storeCredentialInKeyring(t, legacyKr, "  spaced  ", "INSECURE", "ISSUER-INSECURE", insecurePath)

	if err := StoreCredentialsWithKeyType("  spaced  ", "INCOMING", "ISSUER-INCOMING", incomingPath, config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}
	if _, err := legacyKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("unusable legacy credential error = %v, want ErrKeyNotFound", err)
	}
}

func TestStoreCredentials_NormalizedCollisionUsesCurrentKeyringPrecedence(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	storeCredentialInKeyring(t, newKr, "spaced", "KEY123", "ISS456", "/tmp/AuthKey.p8")
	storeCredentialInKeyring(t, newKr, "  spaced  ", "KEY123", "ISS456", "/tmp/AuthKey.p8")
	storeCredentialInKeyring(t, legacyKr, "spaced", "STALE", "STALE-ISSUER", "/tmp/Stale.p8")

	if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error = %v", err)
	}
	if _, err := newKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("raw current credential error = %v, want ErrKeyNotFound", err)
	}
}

func TestStoreCredentials_NormalizedPreflightPreservesUnavailableKeyringFallback(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	previousCurrent := keyringOpener
	previousLegacy := legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) {
		return failingKeyring{err: keyring.ErrNoAvailImpl}, nil
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	}
	t.Cleanup(func() {
		keyringOpener = previousCurrent
		legacyKeyringOpener = previousLegacy
	})

	if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error = %v", err)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	if len(cfg.Keys) != 1 || cfg.Keys[0].Name != "spaced" || cfg.Keys[0].KeyID != "KEY123" {
		t.Fatalf("fallback credentials = %+v", cfg.Keys)
	}
}

func TestStoreCredentials_UnavailablePreflightDoesNotResumeKeychainMutation(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	keyDir := t.TempDir()
	existingPath := filepath.Join(keyDir, "Existing.p8")
	writeECDSAPEM(t, existingPath, 0o600, true)
	incomingPath := filepath.Join(keyDir, "Incoming.p8")
	writeECDSAPEM(t, incomingPath, 0o600, true)

	inner := keyring.NewArrayKeyring([]keyring.Item{})
	storeCredentialInKeyring(t, inner, "spaced", "EXISTING", "EXISTING-ISSUER", existingPath)
	storeCredentialInKeyring(t, inner, "  spaced  ", "CONFLICT", "CONFLICT-ISSUER", existingPath)
	flaky := &transientKeysFailingKeyring{
		inner:             inner,
		remainingFailures: 1,
		err:               keyring.ErrNoAvailImpl,
	}
	previousCurrent := keyringOpener
	previousLegacy := legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) { return flaky, nil }
	legacyKeyringOpener = func() (keyring.Keyring, error) { return nil, keyring.ErrNoAvailImpl }
	t.Cleanup(func() {
		keyringOpener = previousCurrent
		legacyKeyringOpener = previousLegacy
	})

	if err := StoreCredentialsWithKeyType("  spaced  ", "INCOMING", "INCOMING-ISSUER", incomingPath, config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}
	for _, name := range []string{"spaced", "  spaced  "} {
		if _, err := inner.Get(keyringKey(name)); err != nil {
			t.Fatalf("keychain credential %q should remain after unavailable preflight: %v", name, err)
		}
	}
	item, err := inner.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("get canonical keychain credential: %v", err)
	}
	var stored credentialPayload
	if err := json.Unmarshal(item.Data, &stored); err != nil {
		t.Fatalf("decode canonical keychain credential: %v", err)
	}
	if stored.KeyID != "EXISTING" {
		t.Fatalf("canonical keychain KeyID = %q, want EXISTING", stored.KeyID)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load() error: %v", err)
	}
	if len(cfg.Keys) != 1 || cfg.Keys[0].Name != "spaced" || cfg.Keys[0].KeyID != "INCOMING" {
		t.Fatalf("fallback credentials = %+v", cfg.Keys)
	}
}

func TestStoreCredentials_LegacyUnavailableDoesNotBypassCurrentKeychain(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	keyDir := t.TempDir()
	existingPath := filepath.Join(keyDir, "Existing.p8")
	writeECDSAPEM(t, existingPath, 0o600, true)
	incomingPath := filepath.Join(keyDir, "Incoming.p8")
	writeECDSAPEM(t, incomingPath, 0o600, true)

	current := keyring.NewArrayKeyring([]keyring.Item{})
	storeCredentialInKeyring(t, current, "spaced", "EXISTING", "EXISTING-ISSUER", existingPath)
	previousCurrent := keyringOpener
	previousLegacy := legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) { return current, nil }
	legacyKeyringOpener = func() (keyring.Keyring, error) { return nil, keyring.ErrNoAvailImpl }
	t.Cleanup(func() {
		keyringOpener = previousCurrent
		legacyKeyringOpener = previousLegacy
	})

	if err := StoreCredentialsWithKeyType("spaced", "INCOMING", "INCOMING-ISSUER", incomingPath, config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}
	item, err := current.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("get current keychain credential: %v", err)
	}
	var stored credentialPayload
	if err := json.Unmarshal(item.Data, &stored); err != nil {
		t.Fatalf("decode current keychain credential: %v", err)
	}
	if stored.KeyID != "INCOMING" {
		t.Fatalf("current keychain KeyID = %q, want INCOMING", stored.KeyID)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load() error: %v", err)
	}
	if len(cfg.Keys) != 0 {
		t.Fatalf("config credentials = %+v, want none", cfg.Keys)
	}
}

func TestStoreCredentials_ReplacesMalformedPreNormalizedEntry(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	if err := newKr.Set(keyring.Item{Key: keyringKey("  spaced  "), Data: []byte("not-json")}); err != nil {
		t.Fatalf("seed malformed keyring entry: %v", err)
	}

	if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error = %v", err)
	}
	if _, err := newKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("malformed raw credential error = %v, want ErrKeyNotFound", err)
	}
	item, err := newKr.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("normalized credential error = %v", err)
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		t.Fatalf("decode normalized credential: %v", err)
	}
	if payload.KeyID != "KEY123" {
		t.Fatalf("normalized credential = %+v", payload)
	}
}

func TestStoreCredentials_ReplacesEmptyDecodedPreNormalizedEntry(t *testing.T) {
	for _, data := range []string{"null", "{}"} {
		t.Run(data, func(t *testing.T) {
			newKr, _ := withSeparateKeyrings(t)
			storeCredentialInKeyring(t, newKr, "spaced", "OLD", "OLD-ISSUER", "/tmp/Old.p8")
			if err := newKr.Set(keyring.Item{Key: keyringKey("  spaced  "), Data: []byte(data)}); err != nil {
				t.Fatalf("seed empty keyring entry: %v", err)
			}

			if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
				t.Fatalf("StoreCredentials() error = %v", err)
			}
			if _, err := newKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
				t.Fatalf("empty raw credential error = %v, want ErrKeyNotFound", err)
			}
			item, err := newKr.Get(keyringKey("spaced"))
			if err != nil {
				t.Fatalf("normalized credential error = %v", err)
			}
			var payload credentialPayload
			if err := json.Unmarshal(item.Data, &payload); err != nil {
				t.Fatalf("decode normalized credential: %v", err)
			}
			if payload.KeyID != "KEY123" {
				t.Fatalf("normalized credential = %+v", payload)
			}
		})
	}
}

func TestStoreCredentials_ReplacesIncompletePreNormalizedEntry(t *testing.T) {
	for _, data := range []string{
		`{"key_id":"BROKEN"}`,
		`{"key_id":"BROKEN","issuer_id":"ISSUER"}`,
		`{"key_id":"BROKEN","private_key_path":"/tmp/Broken.p8"}`,
		`{"key_id":"BROKEN","issuer_id":"ISSUER","private_key_path":"   "}`,
		`{"key_id":"BROKEN","issuer_id":"ISSUER","private_key_path":"/tmp/Broken.p8","key_type":"unsupported"}`,
	} {
		t.Run(data, func(t *testing.T) {
			newKr, _ := withSeparateKeyrings(t)
			storeCredentialInKeyring(t, newKr, "spaced", "OLD", "OLD-ISSUER", "/tmp/Old.p8")
			if err := newKr.Set(keyring.Item{Key: keyringKey("  spaced  "), Data: []byte(data)}); err != nil {
				t.Fatalf("seed incomplete keyring entry: %v", err)
			}

			if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
				t.Fatalf("StoreCredentials() error = %v", err)
			}
			if _, err := newKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
				t.Fatalf("incomplete raw credential error = %v, want ErrKeyNotFound", err)
			}
			item, err := newKr.Get(keyringKey("spaced"))
			if err != nil {
				t.Fatalf("normalized credential error = %v", err)
			}
			var payload credentialPayload
			if err := json.Unmarshal(item.Data, &payload); err != nil {
				t.Fatalf("decode normalized credential: %v", err)
			}
			if payload.KeyID != "KEY123" {
				t.Fatalf("normalized credential = %+v", payload)
			}
		})
	}
}

func TestStoreCredentials_ReplacesPreNormalizedEntryWithInvalidEmbeddedKey(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	storeCredentialInKeyring(t, newKr, "spaced", "OLD", "OLD-ISSUER", "/tmp/Old.p8")
	invalid := credentialPayload{
		KeyID:         "BROKEN",
		IssuerID:      "BROKEN-ISSUER",
		PrivateKeyPEM: "not-pem",
		KeyType:       config.CredentialKeyTypeTeam,
	}
	data, err := json.Marshal(invalid)
	if err != nil {
		t.Fatalf("encode invalid embedded-key credential: %v", err)
	}
	if err := newKr.Set(keyring.Item{Key: keyringKey("  spaced  "), Data: data}); err != nil {
		t.Fatalf("seed invalid embedded-key credential: %v", err)
	}

	if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}
	if _, err := newKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("invalid raw credential error = %v, want ErrKeyNotFound", err)
	}
	item, err := newKr.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("normalized credential error: %v", err)
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		t.Fatalf("decode normalized credential: %v", err)
	}
	if payload.KeyID != "KEY123" {
		t.Fatalf("normalized credential = %+v", payload)
	}
}

func TestStoreCredentials_ReplacesCanonicalEntryWithValidPathAndInvalidEmbeddedKey(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	canonicalPath := filepath.Join(t.TempDir(), "Canonical.p8")
	writeECDSAPEM(t, canonicalPath, 0o600, true)
	// Credential resolution prefers the embedded PEM over the key path, so
	// this canonical entry is unusable at auth time despite its valid path
	// and must not be collision-authoritative.
	broken := credentialPayload{
		KeyID:          "BROKEN",
		IssuerID:       "BROKEN-ISSUER",
		PrivateKeyPath: canonicalPath,
		PrivateKeyPEM:  "not-pem",
		KeyType:        config.CredentialKeyTypeTeam,
	}
	data, err := json.Marshal(broken)
	if err != nil {
		t.Fatalf("encode invalid embedded-key credential: %v", err)
	}
	if err := newKr.Set(keyring.Item{Key: keyringKey("spaced"), Data: data}); err != nil {
		t.Fatalf("seed invalid embedded-key credential: %v", err)
	}
	storeCredentialInKeyring(t, newKr, "  spaced  ", "RAW", "ISSUER-RAW", "/tmp/raw.p8")

	if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}
	if _, err := newKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("raw credential error = %v, want ErrKeyNotFound", err)
	}
	item, err := newKr.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("normalized credential error: %v", err)
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		t.Fatalf("decode normalized credential: %v", err)
	}
	if payload.KeyID != "KEY123" {
		t.Fatalf("normalized credential = %+v", payload)
	}
}

func TestStoreCredentials_ReplacesRawEntryWithUnloadableKeyPath(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	canonicalPath := filepath.Join(t.TempDir(), "Canonical.p8")
	writeECDSAPEM(t, canonicalPath, 0o600, true)
	storeCredentialInKeyring(t, newKr, "spaced", "CANONICAL", "ISSUER-CANONICAL", canonicalPath)
	// The raw entry has complete IDs but its key file was deleted, so
	// credential resolution cannot authenticate with it; it must not stay
	// collision-authoritative and block a padded-name login.
	storeCredentialInKeyring(t, legacyKr, "  spaced  ", "RAW", "ISSUER-RAW", filepath.Join(t.TempDir(), "Deleted.p8"))

	if err := StoreCredentialsWithKeyType("  spaced  ", "NEW", "ISSUER-NEW", "/tmp/new.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}
	if _, err := legacyKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("legacy raw credential error = %v, want ErrKeyNotFound", err)
	}
	item, err := newKr.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("normalized credential error: %v", err)
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		t.Fatalf("decode normalized credential: %v", err)
	}
	if payload.KeyID != "NEW" {
		t.Fatalf("normalized credential = %+v", payload)
	}
}

func TestStoreCredentials_CanonicalNameLoginCleansOrphanedPaddedEntries(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	storeCredentialInKeyring(t, newKr, "spaced", "CANONICAL", "ISSUER-CANONICAL", "/tmp/canonical.p8")
	storeCredentialInKeyring(t, newKr, "  spaced  ", "RAW", "ISSUER-RAW", "/tmp/raw.p8")
	storeCredentialInKeyring(t, legacyKr, "  spaced  ", "RAW", "ISSUER-RAW", "/tmp/raw.p8")
	storeCredentialInKeyring(t, legacyKr, "\tspaced ", "RAW-LEGACY", "ISSUER-RAW-LEGACY", "/tmp/raw-legacy.p8")

	// Logging in with the canonical name is the advertised collision
	// remediation, so it must also clear orphaned pre-normalized entries
	// that RemoveCredentials cannot target.
	if err := StoreCredentialsWithKeyType("spaced", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}
	if _, err := newKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("raw credential error = %v, want ErrKeyNotFound", err)
	}
	if _, err := legacyKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("legacy raw credential error = %v, want ErrKeyNotFound", err)
	}
	if _, err := legacyKr.Get(keyringKey("\tspaced ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("legacy tabbed credential error = %v, want ErrKeyNotFound", err)
	}
	item, err := newKr.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("normalized credential error: %v", err)
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		t.Fatalf("decode normalized credential: %v", err)
	}
	if payload.KeyID != "KEY123" {
		t.Fatalf("normalized credential = %+v", payload)
	}
}

func TestStoreCredentials_CleansRawEntryWhenCanonicalLacksPEMEnrichment(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(keyPath, []byte("PRIVATE KEY"), 0o600); err != nil {
		t.Fatalf("write private key: %v", err)
	}
	storeCredentialInKeyring(t, newKr, "spaced", "KEY123", "ISS456", keyPath)
	storeCredentialInKeyring(t, newKr, "  spaced  ", "OTHER", "OTHER-ISSUER", "/tmp/Other.p8")

	if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", keyPath, config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error = %v", err)
	}
	if _, err := newKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("raw credential error = %v, want ErrKeyNotFound", err)
	}
	item, err := newKr.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("normalized credential error = %v", err)
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		t.Fatalf("decode normalized credential: %v", err)
	}
	if payload.PrivateKeyPEM != "PRIVATE KEY" {
		t.Fatalf("normalized credential PEM = %q, want enrichment", payload.PrivateKeyPEM)
	}
}

func TestStoreCredentials_CleansRawEntryWhenCanonicalKeyWasRelocated(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	keyDir := t.TempDir()
	canonicalPath := filepath.Join(keyDir, "Original.p8")
	relocatedPath := filepath.Join(keyDir, "Relocated.p8")
	writeECDSAPEM(t, canonicalPath, 0o600, true)
	canonicalPEM, err := os.ReadFile(canonicalPath)
	if err != nil {
		t.Fatalf("read canonical private key: %v", err)
	}
	relocatedPEM := append(append([]byte(nil), canonicalPEM...), '\n')
	if err := os.WriteFile(relocatedPath, relocatedPEM, 0o600); err != nil {
		t.Fatalf("write relocated private key: %v", err)
	}
	storeCredentialInKeyring(t, newKr, "spaced", "KEY123", "ISS456", canonicalPath)
	storeCredentialInKeyring(t, newKr, "  spaced  ", "OTHER", "OTHER-ISSUER", "/tmp/Other.p8")

	if err := StoreCredentialsWithKeyType("  spaced  ", "KEY123", "ISS456", relocatedPath, config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error = %v", err)
	}
	if _, err := newKr.Get(keyringKey("  spaced  ")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("raw credential error = %v, want ErrKeyNotFound", err)
	}
	item, err := newKr.Get(keyringKey("spaced"))
	if err != nil {
		t.Fatalf("normalized credential error = %v", err)
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		t.Fatalf("decode normalized credential: %v", err)
	}
	if payload.PrivateKeyPath != relocatedPath || payload.PrivateKeyPEM != string(relocatedPEM) {
		t.Fatalf("normalized credential = %+v, want relocated key enrichment", payload)
	}
}

func TestStoreCredentials_RejectsWhitespaceOnlyProfileName(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)

	err := StoreCredentialsWithKeyType("   ", "KEY123", "ISS456", "/tmp/AuthKey.p8", config.CredentialKeyTypeTeam)
	if err == nil || err.Error() != "credential name is required" {
		t.Fatalf("StoreCredentials() error = %v, want credential name is required", err)
	}
	items, keysErr := newKr.Keys()
	if keysErr != nil {
		t.Fatalf("keychain Keys() error: %v", keysErr)
	}
	if len(items) != 0 {
		t.Fatalf("keychain items = %q, want none", items)
	}
}

func TestStoreCredentials_RemovesStaleGlobalCredentialWhenLocalConfigActive(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	// TestMain sets ASC_CONFIG_PATH; clear it so the local config is active.
	t.Setenv("ASC_CONFIG_PATH", "")

	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	workDir := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(filepath.Join(workDir, ".asc"), 0o755); err != nil {
		t.Fatalf("MkdirAll() error: %v", err)
	}

	localPath := filepath.Join(workDir, ".asc", "config.json")
	globalPath := filepath.Join(homeDir, ".asc", "config.json")

	localCfg := &config.Config{
		DefaultKeyName: "local-only",
		Keys: []config.Credential{
			{
				Name:           "local-only",
				KeyID:          "LOCAL_KEY",
				IssuerID:       "LOCAL_ISSUER",
				PrivateKeyPath: "/tmp/local.p8",
			},
		},
	}
	if err := config.SaveAt(localPath, localCfg); err != nil {
		t.Fatalf("SaveAt(local) error: %v", err)
	}

	globalCfg := &config.Config{
		DefaultKeyName: "stale",
		Keys: []config.Credential{
			{
				Name:           "stale",
				KeyID:          "STALE_KEY",
				IssuerID:       "STALE_ISSUER",
				PrivateKeyPath: "/tmp/stale.p8",
			},
			{
				Name:           "keep-global",
				KeyID:          "KEEP_KEY",
				IssuerID:       "KEEP_ISSUER",
				PrivateKeyPath: "/tmp/keep.p8",
			},
		},
	}
	if err := config.SaveAt(globalPath, globalCfg); err != nil {
		t.Fatalf("SaveAt(global) error: %v", err)
	}

	previousDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error: %v", err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatalf("Chdir() error: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(previousDir)
	})

	previousKeyringOpener := keyringOpener
	kr := keyring.NewArrayKeyring([]keyring.Item{})
	keyringOpener = func() (keyring.Keyring, error) {
		return kr, nil
	}
	t.Cleanup(func() {
		keyringOpener = previousKeyringOpener
	})

	if err := StoreCredentialsWithKeyType("stale", "NEW_KEY", "NEW_ISSUER", "/tmp/new.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}

	loadedLocal, err := config.LoadAt(localPath)
	if err != nil {
		t.Fatalf("LoadAt(local) error: %v", err)
	}
	if len(loadedLocal.Keys) != 1 || loadedLocal.Keys[0].Name != "local-only" {
		t.Fatalf("expected local config credential to remain unchanged, got %+v", loadedLocal.Keys)
	}

	loadedGlobal, err := config.LoadAt(globalPath)
	if err != nil {
		t.Fatalf("LoadAt(global) error: %v", err)
	}
	if len(loadedGlobal.Keys) != 1 {
		t.Fatalf("expected only one global credential after cleanup, got %d", len(loadedGlobal.Keys))
	}
	if loadedGlobal.Keys[0].Name != "keep-global" {
		t.Fatalf("expected non-target global credential to be preserved, got %q", loadedGlobal.Keys[0].Name)
	}
	if loadedGlobal.Keys[0].KeyID != "KEEP_KEY" || loadedGlobal.Keys[0].IssuerID != "KEEP_ISSUER" {
		t.Fatalf("expected preserved global credential integrity, got %+v", loadedGlobal.Keys[0])
	}
}

// Before 5.9.1 a keychain login also removed the replaced profile from
// ~/.asc/config.json while ASC_CONFIG_PATH selected another file (#530). The
// cleanup is now scoped to the active config file; `asc auth logout
// --include-global` keeps the cross-file cleanup available.
func TestStoreCredentials_RemovesStaleCredentialFromOverrideConfigOnly(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")

	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	overridePath := filepath.Join(t.TempDir(), "custom", "config.json")
	t.Setenv("ASC_CONFIG_PATH", overridePath)

	globalPath := filepath.Join(homeDir, ".asc", "config.json")

	overrideCfg := &config.Config{
		DefaultKeyName: "stale",
		Keys: []config.Credential{
			{
				Name:           "stale",
				KeyID:          "OVERRIDE_STALE",
				IssuerID:       "OVERRIDE_STALE_ISSUER",
				PrivateKeyPath: "/tmp/override-stale.p8",
			},
			{
				Name:           "keep-override",
				KeyID:          "OVERRIDE_KEEP",
				IssuerID:       "OVERRIDE_KEEP_ISSUER",
				PrivateKeyPath: "/tmp/override-keep.p8",
			},
		},
	}
	if err := config.SaveAt(overridePath, overrideCfg); err != nil {
		t.Fatalf("SaveAt(override) error: %v", err)
	}

	globalCfg := &config.Config{
		DefaultKeyName: "stale",
		Keys: []config.Credential{
			{
				Name:           "stale",
				KeyID:          "GLOBAL_STALE",
				IssuerID:       "GLOBAL_STALE_ISSUER",
				PrivateKeyPath: "/tmp/global-stale.p8",
			},
			{
				Name:           "keep-global",
				KeyID:          "GLOBAL_KEEP",
				IssuerID:       "GLOBAL_KEEP_ISSUER",
				PrivateKeyPath: "/tmp/global-keep.p8",
			},
		},
	}
	if err := config.SaveAt(globalPath, globalCfg); err != nil {
		t.Fatalf("SaveAt(global) error: %v", err)
	}
	globalBefore, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("ReadFile(global) error: %v", err)
	}

	previousKeyringOpener := keyringOpener
	kr := keyring.NewArrayKeyring([]keyring.Item{})
	keyringOpener = func() (keyring.Keyring, error) {
		return kr, nil
	}
	t.Cleanup(func() {
		keyringOpener = previousKeyringOpener
	})

	if err := StoreCredentialsWithKeyType("stale", "NEW_KEY", "NEW_ISSUER", "/tmp/new.p8", config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentials() error: %v", err)
	}

	loadedOverride, err := config.LoadAt(overridePath)
	if err != nil {
		t.Fatalf("LoadAt(override) error: %v", err)
	}
	if len(loadedOverride.Keys) != 1 || loadedOverride.Keys[0].Name != "keep-override" {
		t.Fatalf("expected override config to keep non-target credential, got %+v", loadedOverride.Keys)
	}

	globalAfter, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("ReadFile(global) error: %v", err)
	}
	if !bytes.Equal(globalAfter, globalBefore) {
		t.Fatalf("expected global config to stay untouched while ASC_CONFIG_PATH is set:\nbefore: %s\nafter: %s", globalBefore, globalAfter)
	}
}

func TestListCredentials_MigratesLegacyEntries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	newKr, legacyKr := withSeparateKeyrings(t)

	storeCredentialInKeyring(t, newKr, "new-key", "NEW123", "ISSNEW", "/tmp/new.p8")
	storeCredentialInKeyring(t, legacyKr, "legacy-key", "OLD123", "ISSOLD", "/tmp/old.p8")

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	if len(creds) != 2 {
		t.Fatalf("expected 2 credentials, got %d", len(creds))
	}

	if _, err := legacyKr.Get(keyringKey("legacy-key")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("expected legacy credential to be removed, got %v", err)
	}
	if _, err := newKr.Get(keyringKey("legacy-key")); err != nil {
		t.Fatalf("expected legacy credential to be migrated, got %v", err)
	}
}

func TestListCredentials_RemovesLegacyDuplicates(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	newKr, legacyKr := withSeparateKeyrings(t)

	storeCredentialInKeyring(t, newKr, "shared-key", "NEW123", "ISSNEW", "/tmp/new.p8")
	storeCredentialInKeyring(t, legacyKr, "shared-key", "OLD123", "ISSOLD", "/tmp/old.p8")

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	if len(creds) != 1 {
		t.Fatalf("expected 1 credential, got %d", len(creds))
	}

	if _, err := legacyKr.Get(keyringKey("shared-key")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("expected legacy duplicate to be removed, got %v", err)
	}
}

func TestRemoveCredentials_FallsBackToLegacy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, legacyKr := withSeparateKeyrings(t)

	storeCredentialInKeyring(t, legacyKr, "legacy-only", "OLD123", "ISSOLD", "/tmp/old.p8")

	if err := RemoveCredentialsWithOptions("legacy-only", RemoveOptions{}); err != nil {
		t.Fatalf("RemoveCredentials() error: %v", err)
	}
	if _, err := legacyKr.Get(keyringKey("legacy-only")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("expected legacy credential to be removed, got %v", err)
	}
}

func TestRemoveCredentials_TrimsName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	newKr, _ := withSeparateKeyrings(t)

	storeCredentialInKeyring(t, newKr, "trim-key", "KEY123", "ISS456", "/tmp/AuthKey.p8")

	if err := RemoveCredentialsWithOptions("  trim-key  ", RemoveOptions{}); err != nil {
		t.Fatalf("RemoveCredentials() error: %v", err)
	}
	if _, err := newKr.Get(keyringKey("trim-key")); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("expected credential to be removed, got %v", err)
	}
}

func TestRemoveCredentials_RemovesAllNormalizedSpellings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	newKr, legacyKr := withSeparateKeyrings(t)

	storeCredentialInKeyring(t, newKr, "trim-key", "KEY123", "ISS456", "/tmp/AuthKey.p8")
	storeCredentialInKeyring(t, newKr, "  trim-key  ", "OTHER", "OTHER-ISSUER", "/tmp/Other.p8")
	storeCredentialInKeyring(t, legacyKr, "\ttrim-key ", "LEGACY", "LEGACY-ISSUER", "/tmp/Legacy.p8")

	if err := RemoveCredentialsWithOptions("trim-key", RemoveOptions{}); err != nil {
		t.Fatalf("RemoveCredentials() error: %v", err)
	}
	for _, check := range []struct {
		kr   keyring.Keyring
		name string
	}{
		{kr: newKr, name: "trim-key"},
		{kr: newKr, name: "  trim-key  "},
		{kr: legacyKr, name: "\ttrim-key "},
	} {
		if _, err := check.kr.Get(keyringKey(check.name)); !errors.Is(err, keyring.ErrKeyNotFound) {
			t.Fatalf("credential %q error = %v, want ErrKeyNotFound", check.name, err)
		}
	}
}

func TestRemoveCredentials_PreservesCurrentWhenLegacyListingFails(t *testing.T) {
	newKr, _ := withSeparateKeyrings(t)
	storeCredentialInKeyring(t, newKr, "trim-key", "KEY123", "ISS456", "/tmp/AuthKey.p8")

	previousLegacy := legacyKeyringOpener
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		return failingKeyring{err: errors.New("legacy keyring locked")}, nil
	}
	t.Cleanup(func() { legacyKeyringOpener = previousLegacy })

	err := RemoveCredentialsWithOptions("trim-key", RemoveOptions{})
	if err == nil || !strings.Contains(err.Error(), "legacy keyring locked") {
		t.Fatalf("RemoveCredentials() error = %v, want legacy listing failure", err)
	}
	if _, err := newKr.Get(keyringKey("trim-key")); err != nil {
		t.Fatalf("current credential should remain after legacy listing failure: %v", err)
	}
}

func TestRemoveCredentials_UnavailableCurrentDoesNotMutateOtherStores(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	current := keyring.NewArrayKeyring([]keyring.Item{})
	legacy := keyring.NewArrayKeyring([]keyring.Item{})
	storeCredentialInKeyring(t, current, "trim-key", "CURRENT", "CURRENT-ISSUER", "/tmp/Current.p8")
	storeCredentialInKeyring(t, legacy, "trim-key", "LEGACY", "LEGACY-ISSUER", "/tmp/Legacy.p8")
	if err := config.SaveAt(configPath, &config.Config{
		DefaultKeyName: "trim-key",
		Keys: []config.Credential{{
			Name:           "trim-key",
			KeyID:          "CONFIG",
			IssuerID:       "CONFIG-ISSUER",
			PrivateKeyPath: "/tmp/Config.p8",
		}},
	}); err != nil {
		t.Fatalf("config.SaveAt() error: %v", err)
	}

	flakyCurrent := &transientKeysFailingKeyring{
		inner:             current,
		remainingFailures: 1,
		err:               keyring.ErrNoAvailImpl,
	}
	previousCurrent := keyringOpener
	previousLegacy := legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) { return flakyCurrent, nil }
	legacyKeyringOpener = func() (keyring.Keyring, error) { return legacy, nil }
	t.Cleanup(func() {
		keyringOpener = previousCurrent
		legacyKeyringOpener = previousLegacy
	})

	err := RemoveCredentialsWithOptions("trim-key", RemoveOptions{})
	if err == nil || !isKeyringUnavailable(err) {
		t.Fatalf("RemoveCredentials() error = %v, want keyring unavailable", err)
	}
	for source, kr := range map[string]keyring.Keyring{"current": current, "legacy": legacy} {
		if _, err := kr.Get(keyringKey("trim-key")); err != nil {
			t.Fatalf("%s credential should remain after unavailable preflight: %v", source, err)
		}
	}
	cfg, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("config.LoadAt() error: %v", err)
	}
	if len(cfg.Keys) != 1 || cfg.Keys[0].KeyID != "CONFIG" || cfg.DefaultKeyName != "trim-key" {
		t.Fatalf("config changed after unavailable preflight: %+v", cfg)
	}
}

func TestRemoveCredentials_RestoresEarlierConfigWhenLaterPathFails(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	overridePath := filepath.Join(t.TempDir(), "override", "config.json")
	t.Setenv("ASC_CONFIG_PATH", overridePath)
	if err := config.SaveAt(overridePath, &config.Config{
		DefaultKeyName: "trim-key",
		Keys: []config.Credential{{
			Name:           "trim-key",
			KeyID:          "CONFIG",
			IssuerID:       "CONFIG-ISSUER",
			PrivateKeyPath: "/tmp/Config.p8",
		}},
	}); err != nil {
		t.Fatalf("config.SaveAt(override) error: %v", err)
	}
	globalPath := filepath.Join(homeDir, ".asc", "config.json")
	if err := os.MkdirAll(globalPath, 0o755); err != nil {
		t.Fatalf("MkdirAll(global config path) error: %v", err)
	}

	err := RemoveCredentialsWithOptions("trim-key", RemoveOptions{IncludeGlobalConfig: true})
	if err == nil {
		t.Fatal("RemoveCredentialsWithOptions() error = nil, want later config path failure")
	}
	cfg, err := config.LoadAt(overridePath)
	if err != nil {
		t.Fatalf("config.LoadAt(override) error: %v", err)
	}
	if len(cfg.Keys) != 1 || cfg.Keys[0].KeyID != "CONFIG" || cfg.DefaultKeyName != "trim-key" {
		t.Fatalf("override config changed after later path failure: %+v", cfg)
	}
}

func TestRemoveCredentials_ClearsStoredKeychainMetadata(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	newKr, _ := withSeparateKeyrings(t)

	storeCredentialInKeyring(t, newKr, "trim-key", "KEY123", "ISS456", "/tmp/AuthKey.p8")

	path, err := config.Path()
	if err != nil {
		t.Fatalf("config.Path() error: %v", err)
	}
	if err := config.SaveAt(path, &config.Config{
		KeychainMetadata: []config.KeychainMetadata{
			{Name: "trim-key", KeyID: "KEY123", IssuerID: "ISS456"},
			{Name: "keep", KeyID: "KEY999", IssuerID: "ISS999"},
		},
	}); err != nil {
		t.Fatalf("config.SaveAt() error: %v", err)
	}

	if err := RemoveCredentialsWithOptions("trim-key", RemoveOptions{}); err != nil {
		t.Fatalf("RemoveCredentials() error: %v", err)
	}

	cfg, err := config.LoadAt(path)
	if err != nil {
		t.Fatalf("config.LoadAt() error: %v", err)
	}
	if len(cfg.KeychainMetadata) != 1 {
		t.Fatalf("expected one remaining keychain metadata record, got %#v", cfg.KeychainMetadata)
	}
	if cfg.KeychainMetadata[0].Name != "keep" {
		t.Fatalf("expected keep metadata to remain, got %#v", cfg.KeychainMetadata)
	}
}

func TestRemoveCredentials_MissingReturnsErr(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	previous := keyringOpener
	previousLegacy := legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	}
	t.Cleanup(func() {
		keyringOpener = previous
		legacyKeyringOpener = previousLegacy
	})

	cfg := &config.Config{
		DefaultKeyName: "existing",
		Keys: []config.Credential{
			{
				Name:           "existing",
				KeyID:          "KEY123",
				IssuerID:       "ISS456",
				PrivateKeyPath: "/tmp/AuthKey.p8",
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	err := RemoveCredentialsWithOptions("missing", RemoveOptions{})
	if !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("expected ErrKeyNotFound, got %v", err)
	}
}

func TestRemoveCredentialsWithoutKeychainRemovesConfigProfile(t *testing.T) {
	withSeparateKeyrings(t)
	unavailable := func() (keyring.Keyring, error) { return nil, keyring.ErrNoAvailImpl }
	keyringOpener = unavailable
	legacyKeyringOpener = unavailable
	configPath := os.Getenv("ASC_CONFIG_PATH")
	if err := StoreCredentialsConfigAt("demo", "KEY123", "ISS456", "/tmp/AuthKey.p8", configPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt() error: %v", err)
	}

	if err := RemoveCredentialsWithOptions("demo", RemoveOptions{}); err != nil {
		t.Fatalf("RemoveCredentialsWithOptions() error = %v, want the config profile removed", err)
	}
	cfg, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("LoadAt() error: %v", err)
	}
	if hasAnyCredentials(cfg) {
		t.Fatalf("config still holds credentials: %#v", cfg.Keys)
	}
}

func writeECDSAPEM(t *testing.T, path string, mode os.FileMode, pkcs8 bool) {
	writeECDSAPEMWithCurve(t, path, mode, pkcs8, elliptic.P256())
}

func writeECDSAPEMWithCurve(t *testing.T, path string, mode os.FileMode, pkcs8 bool, curve elliptic.Curve) {
	t.Helper()

	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	var der []byte
	if pkcs8 {
		der, err = x509.MarshalPKCS8PrivateKey(key)
	} else {
		der, err = x509.MarshalECPrivateKey(key)
	}
	if err != nil {
		t.Fatalf("marshal key error: %v", err)
	}

	var buf bytes.Buffer
	blockType := "PRIVATE KEY"
	if !pkcs8 {
		blockType = "EC PRIVATE KEY"
	}
	if err := pem.Encode(&buf, &pem.Block{Type: blockType, Bytes: der}); err != nil {
		t.Fatalf("pem encode error: %v", err)
	}

	if err := os.WriteFile(path, buf.Bytes(), mode); err != nil {
		t.Fatalf("write key file error: %v", err)
	}
}

func withArrayKeyring(t *testing.T) {
	t.Helper()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	previous := keyringOpener
	previousLegacy := legacyKeyringOpener
	kr := keyring.NewArrayKeyring([]keyring.Item{})
	keyringOpener = func() (keyring.Keyring, error) {
		return kr, nil
	}
	t.Cleanup(func() {
		keyringOpener = previous
		legacyKeyringOpener = previousLegacy
	})
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		return kr, nil
	}
}

func TestGetCredentials_SkipsLegacyProbeOnceLegacyKeychainIsEmpty(t *testing.T) {
	newKr, legacyKr := withSeparateKeyrings(t)
	marker := filepath.Join(t.TempDir(), "legacy-keychain-empty")
	previousMarker := legacyKeychainEmptyMarkerPath
	legacyKeychainEmptyMarkerPath = func() (string, error) { return marker, nil }
	t.Cleanup(func() { legacyKeychainEmptyMarkerPath = previousMarker })
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	storeCredentialInKeyring(t, legacyKr, "old", "OLDKEY", "OLDISSUER", keyPath)

	if creds, err := GetCredentials(""); err != nil || creds.KeyID != "OLDKEY" {
		t.Fatalf("GetCredentials() = %+v, %v; want migrated OLDKEY", creds, err)
	}
	if _, err := newKr.Get(keyringKey("old")); err != nil {
		t.Fatalf("legacy credential was not migrated: %v", err)
	}
	_, _ = GetCredentials("")
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("marker not written after empty legacy probe: %v", err)
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		t.Fatal("legacy keychain opened after it was marked empty")
		return nil, nil
	}
	if _, err := GetCredentials(""); err != nil {
		t.Fatalf("GetCredentials() with marker error = %v", err)
	}
}

func withSeparateKeyrings(t *testing.T) (keyring.Keyring, keyring.Keyring) {
	t.Helper()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	previous := keyringOpener
	previousLegacy := legacyKeyringOpener
	kr := keyring.NewArrayKeyring([]keyring.Item{})
	legacyKr := keyring.NewArrayKeyring([]keyring.Item{})
	keyringOpener = func() (keyring.Keyring, error) {
		return kr, nil
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		return legacyKr, nil
	}
	t.Cleanup(func() {
		keyringOpener = previous
		legacyKeyringOpener = previousLegacy
	})
	return kr, legacyKr
}

func storeCredentialInKeyring(t *testing.T, kr keyring.Keyring, name, keyID, issuerID, keyPath string) {
	t.Helper()
	payload := credentialPayload{
		KeyID:          keyID,
		IssuerID:       issuerID,
		PrivateKeyPath: keyPath,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload error: %v", err)
	}
	if err := kr.Set(keyring.Item{Key: keyringKey(name), Data: data}); err != nil {
		t.Fatalf("store keyring item error: %v", err)
	}
}

type failingKeyring struct {
	err error
}

func (k failingKeyring) Get(string) (keyring.Item, error) { return keyring.Item{}, k.err }
func (k failingKeyring) GetMetadata(string) (keyring.Metadata, error) {
	return keyring.Metadata{}, k.err
}
func (k failingKeyring) Set(keyring.Item) error  { return k.err }
func (k failingKeyring) Remove(string) error     { return k.err }
func (k failingKeyring) Keys() ([]string, error) { return nil, k.err }

// listedKeyring lists keys whose reads fail.
type listedKeyring struct {
	failingKeyring
	keys []string
}

func (k listedKeyring) Keys() ([]string, error) { return k.keys, nil }

type countingKeyring struct {
	inner           *keyring.ArrayKeyring
	setCalls        int
	getKeys         []string
	getMetadataKeys []string
}

func (k *countingKeyring) Get(key string) (keyring.Item, error) {
	k.getKeys = append(k.getKeys, key)
	return k.inner.Get(key)
}

func (k *countingKeyring) GetMetadata(key string) (keyring.Metadata, error) {
	k.getMetadataKeys = append(k.getMetadataKeys, key)
	return k.inner.GetMetadata(key)
}

func (k *countingKeyring) Set(item keyring.Item) error {
	k.setCalls++
	return k.inner.Set(item)
}
func (k *countingKeyring) Remove(key string) error { return k.inner.Remove(key) }
func (k *countingKeyring) Keys() ([]string, error) { return k.inner.Keys() }

type removeFailingKeyring struct {
	inner keyring.Keyring
	err   error
}

func (k *removeFailingKeyring) Get(key string) (keyring.Item, error) { return k.inner.Get(key) }
func (k *removeFailingKeyring) GetMetadata(key string) (keyring.Metadata, error) {
	return k.inner.GetMetadata(key)
}
func (k *removeFailingKeyring) Set(item keyring.Item) error { return k.inner.Set(item) }
func (k *removeFailingKeyring) Remove(string) error         { return k.err }
func (k *removeFailingKeyring) Keys() ([]string, error)     { return k.inner.Keys() }

type transientRemoveFailingKeyring struct {
	inner             keyring.Keyring
	remainingFailures int
	err               error
}

func (k *transientRemoveFailingKeyring) Get(key string) (keyring.Item, error) {
	return k.inner.Get(key)
}

func (k *transientRemoveFailingKeyring) GetMetadata(key string) (keyring.Metadata, error) {
	return k.inner.GetMetadata(key)
}
func (k *transientRemoveFailingKeyring) Set(item keyring.Item) error { return k.inner.Set(item) }
func (k *transientRemoveFailingKeyring) Remove(key string) error {
	if k.remainingFailures > 0 {
		k.remainingFailures--
		return k.err
	}
	return k.inner.Remove(key)
}
func (k *transientRemoveFailingKeyring) Keys() ([]string, error) { return k.inner.Keys() }

type nthRemoveFailingKeyring struct {
	inner       keyring.Keyring
	removeCalls int
	failOnCall  int
	err         error
}

func (k *nthRemoveFailingKeyring) Get(key string) (keyring.Item, error) {
	return k.inner.Get(key)
}

func (k *nthRemoveFailingKeyring) GetMetadata(key string) (keyring.Metadata, error) {
	return k.inner.GetMetadata(key)
}
func (k *nthRemoveFailingKeyring) Set(item keyring.Item) error { return k.inner.Set(item) }
func (k *nthRemoveFailingKeyring) Remove(key string) error {
	k.removeCalls++
	if k.removeCalls == k.failOnCall {
		return k.err
	}
	return k.inner.Remove(key)
}
func (k *nthRemoveFailingKeyring) Keys() ([]string, error) { return k.inner.Keys() }

type transientKeysFailingKeyring struct {
	inner             keyring.Keyring
	remainingFailures int
	err               error
}

func (k *transientKeysFailingKeyring) Get(key string) (keyring.Item, error) {
	return k.inner.Get(key)
}

func (k *transientKeysFailingKeyring) GetMetadata(key string) (keyring.Metadata, error) {
	return k.inner.GetMetadata(key)
}
func (k *transientKeysFailingKeyring) Set(item keyring.Item) error { return k.inner.Set(item) }
func (k *transientKeysFailingKeyring) Remove(key string) error     { return k.inner.Remove(key) }
func (k *transientKeysFailingKeyring) Keys() ([]string, error) {
	if k.remainingFailures > 0 {
		k.remainingFailures--
		return nil, k.err
	}
	return k.inner.Keys()
}

func TestGetCredentialsWithSource_KeychainFailureReturnsSentinel(t *testing.T) {
	// The messages mirror the stringified OSStatus errors go-keychain produces.
	const denied = "Failed to query keychain: The user name or passphrase you entered is not correct. (-25293)"
	const canceled = "Failed to query keychain: User canceled the operation. (-128)"
	const configCopy = `{"default_key_name":"agent","keys":[{"name":"agent","key_id":"CFGKEY","issuer_id":"CFGISSUER","private_key_path":"/tmp/AuthKey.p8"}]}`
	tests := []struct {
		name    string
		keyring keyring.Keyring
		legacy  keyring.Keyring
		config  string
		want    error
		notWant error
		message string
	}{
		{name: "denied", keyring: failingKeyring{err: errors.New(denied)}, want: ErrKeychainAccessDenied},
		{name: "needs approval with prompts off", keyring: failingKeyring{err: fmt.Errorf("%w (-25293)", ErrKeychainInteractionNotAllowed)}, want: ErrKeychainInteractionNotAllowed, notWant: ErrKeychainAccessDenied, message: "keychain interaction not allowed (-25293); run `asc auth status --validate` once in Terminal and choose \"Always Allow\""},
		{name: "legacy item needs approval with prompts off", keyring: keyring.NewArrayKeyring(nil), legacy: listedKeyring{failingKeyring: failingKeyring{err: fmt.Errorf("%w (-25308)", ErrKeychainInteractionNotAllowed)}, keys: []string{keyringKey("legacy")}}, want: ErrKeychainInteractionNotAllowed, notWant: ErrKeychainAccessDenied, message: "keychain interaction not allowed (-25308); run `asc auth status --validate` once in Terminal and choose \"Always Allow\""},
		{name: "other failure", keyring: failingKeyring{err: errors.New(canceled)}, want: ErrKeychainReadFailed, notWant: ErrKeychainAccessDenied, message: canceled},
		{name: "approval dialog denied skips the config copy", keyring: listedKeyring{failingKeyring: failingKeyring{err: fmt.Errorf("%w (-25293)", ErrKeychainAccessDenied)}, keys: []string{keyringKey("agent")}}, config: configCopy, want: ErrKeychainAccessDenied, notWant: ErrKeychainInteractionNotAllowed, message: "keychain access denied (-25293); run `asc auth status --validate` once in Terminal and choose \"Always Allow\""},
		{name: "approval dialog cancelled skips the config copy", keyring: listedKeyring{failingKeyring: failingKeyring{err: fmt.Errorf("%w (-128)", ErrKeychainAccessDenied)}, keys: []string{keyringKey("agent")}}, config: configCopy, want: ErrKeychainAccessDenied, notWant: ErrKeychainInteractionNotAllowed},
		{name: "unparsable config", keyring: keyring.NewArrayKeyring(nil), config: "{", want: config.ErrParse, notWant: ErrKeychainReadFailed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_BYPASS_KEYCHAIN", "")
			configPath := filepath.Join(t.TempDir(), "config.json")
			if test.config != "" {
				if err := os.WriteFile(configPath, []byte(test.config), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("ASC_CONFIG_PATH", configPath)

			previousKeyringOpener := keyringOpener
			previousLegacyKeyringOpener := legacyKeyringOpener
			t.Cleanup(func() {
				keyringOpener = previousKeyringOpener
				legacyKeyringOpener = previousLegacyKeyringOpener
			})
			keyringOpener = func() (keyring.Keyring, error) {
				return test.keyring, nil
			}
			legacyKeyringOpener = func() (keyring.Keyring, error) {
				if test.legacy != nil {
					return test.legacy, nil
				}
				return nil, keyring.ErrNoAvailImpl
			}

			_, _, err := GetCredentialsWithSource("")
			if !errors.Is(err, test.want) || test.notWant != nil && errors.Is(err, test.notWant) {
				t.Fatalf("GetCredentialsWithSource() error = %v, want %v and not %v", err, test.want, test.notWant)
			}
			if test.message != "" && err.Error() != test.message {
				t.Fatalf("GetCredentialsWithSource() error text = %q, want %q", err, test.message)
			}
		})
	}
}

func TestGetCredentialsWithSource_ExplicitProfilePropagatesConfigErrorsWhenKeychainAvailable(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, configPath string)
		want    error
		notWant error
	}{
		{
			name: "corrupt JSON",
			setup: func(t *testing.T, configPath string) {
				if err := os.WriteFile(configPath, []byte("{"), 0o600); err != nil {
					t.Fatalf("WriteFile(config) error: %v", err)
				}
			},
			want:    config.ErrParse,
			notWant: ErrProfileNotFound,
		},
		{
			name: "incomplete credentials",
			setup: func(t *testing.T, configPath string) {
				cfg := &config.Config{
					Keys: []config.Credential{
						{
							Name:     "client",
							KeyID:    "KEY123",
							IssuerID: "ISSUER123",
						},
					},
				}
				if err := config.SaveAt(configPath, cfg); err != nil {
					t.Fatalf("SaveAt() error: %v", err)
				}
			},
			want:    ErrIncompleteCredentials,
			notWant: ErrProfileNotFound,
		},
		{
			name:    "missing config file",
			setup:   func(t *testing.T, configPath string) {},
			want:    ErrProfileNotFound,
			notWant: config.ErrNotFound,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			kr, _ := withSeparateKeyrings(t)
			storeCredentialInKeyring(t, kr, "other", "OTHER-KEY", "OTHER-ISSUER", "/tmp/other.p8")
			configPath := os.Getenv("ASC_CONFIG_PATH")
			test.setup(t, configPath)

			_, _, err := GetCredentialsWithSource("client")
			if !errors.Is(err, test.want) || (test.notWant != nil && errors.Is(err, test.notWant)) {
				t.Fatalf("GetCredentialsWithSource(%q) error = %v, want %v and not %v", "client", err, test.want, test.notWant)
			}
		})
	}
}

// Listing stored credentials, as auth status does, must mark a keychain that
// cannot be read the same way credential resolution does, so the command can
// report it as an authentication failure instead of an unclassified one.
func TestListCredentials_KeychainFailureReturnsSentinel(t *testing.T) {
	const canceled = "Failed to query keychain: User canceled the operation. (-128)"
	failures := []struct {
		err     error
		want    error
		message string
	}{
		{err: errors.New(canceled), want: ErrKeychainReadFailed, message: canceled},
		{err: errors.New("Failed to query keychain: (-25308)"), want: ErrKeychainInteractionNotAllowed, message: "keychain interaction not allowed: Failed to query keychain: (-25308); run `asc auth status --validate` once in Terminal and choose \"Always Allow\", or set ASC_BYPASS_KEYCHAIN=1 to bypass the keychain"},
	}
	listings := map[string]func() ([]Credential, error){
		"ListCredentials":         ListCredentials,
		"ListCredentialSummaries": ListCredentialSummaries,
	}
	for name, list := range listings {
		for _, failure := range failures {
			t.Run(name+"/"+failure.message[:16], func(t *testing.T) {
				t.Setenv("ASC_BYPASS_KEYCHAIN", "")
				t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

				previousKeyringOpener := keyringOpener
				previousLegacyKeyringOpener := legacyKeyringOpener
				t.Cleanup(func() {
					keyringOpener = previousKeyringOpener
					legacyKeyringOpener = previousLegacyKeyringOpener
				})
				keyringOpener = func() (keyring.Keyring, error) {
					return failingKeyring{err: failure.err}, nil
				}
				legacyKeyringOpener = func() (keyring.Keyring, error) {
					return nil, keyring.ErrNoAvailImpl
				}

				_, err := list()
				if !errors.Is(err, ErrKeychainReadFailed) || !errors.Is(err, failure.want) {
					t.Fatalf("%s() error = %v, want ErrKeychainReadFailed and %v", name, err, failure.want)
				}
				if err.Error() != failure.message {
					t.Fatalf("%s() error text = %q, want %q", name, err, failure.message)
				}
			})
		}
	}
}

// A corrupt entry in a keychain the process can read is not a keychain the
// process cannot read: listing must report it as an invalid entry naming the
// profile, not as a keychain read failure.
func TestListCredentials_CorruptEntryIsNotAReadFailure(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	previousKeyringOpener := keyringOpener
	previousLegacyKeyringOpener := legacyKeyringOpener
	t.Cleanup(func() {
		keyringOpener = previousKeyringOpener
		legacyKeyringOpener = previousLegacyKeyringOpener
	})
	corrupt := keyring.NewArrayKeyring([]keyring.Item{{Key: keyringKey("broken"), Data: []byte("{")}})
	keyringOpener = func() (keyring.Keyring, error) { return corrupt, nil }
	legacyKeyringOpener = func() (keyring.Keyring, error) { return nil, keyring.ErrNoAvailImpl }

	_, err := ListCredentials()
	if errors.Is(err, ErrKeychainReadFailed) {
		t.Fatalf("ListCredentials() error = %v, want it not marked as a keychain read failure", err)
	}
	invalid, ok := errors.AsType[*InvalidKeychainEntryError](err)
	if !ok || invalid.Name != "broken" {
		t.Fatalf("ListCredentials() error = %v, want an invalid entry for profile broken", err)
	}
	if want := `invalid keychain entry "asc:credential:broken": unexpected end of JSON input`; err.Error() != want {
		t.Fatalf("ListCredentials() error text = %q, want %q", err, want)
	}
}

// A keychain login from key content must keep the PEM in the keychain item and
// write no key file beside the config.
func TestStoreCredentialsPEMWithKeyTypeKeepsKeyInKeychain(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("HOME", t.TempDir())
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	counting := withCountingKeyring(t)
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath, 0o600, true)
	pemData, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("read key: %v", err)
	}

	written, err := StoreCredentialsPEMWithKeyType("CI", "KEY123", "ISS456", string(pemData), config.CredentialKeyTypeTeam)
	if err != nil {
		t.Fatalf("StoreCredentialsPEMWithKeyType() error: %v", err)
	}
	if written != "" {
		t.Fatalf("written key path = %q, want none for keychain storage", written)
	}
	item, err := counting.inner.Get(keyringKey("CI"))
	if err != nil {
		t.Fatalf("keychain item: %v", err)
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		t.Fatalf("decode keychain item: %v", err)
	}
	if payload.KeyID != "KEY123" || payload.PrivateKeyPEM != string(pemData) || payload.PrivateKeyPath != "" {
		t.Fatalf("keychain payload key %q, path %q; want KEY123 with the PEM and no path", payload.KeyID, payload.PrivateKeyPath)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(configPath), "keys")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no keys directory, got stat error %v", err)
	}
}
