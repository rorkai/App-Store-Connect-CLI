package cloudkit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/99designs/keyring"
)

func TestStoreManagementTokenKeychainPath(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", cfgPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CLOUDKIT_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "")
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "")

	ring := keyring.NewArrayKeyring(nil)
	restore := SetKeyringOpenerForTesting(func() (keyring.Keyring, error) {
		return ring, nil
	})
	t.Cleanup(restore)

	res, err := StoreManagementToken("team-a", "mgmt-secret-1", false)
	if err != nil {
		t.Fatalf("StoreManagementToken() error = %v", err)
	}
	if res.Target != "keychain" || res.KeychainFallback {
		t.Fatalf("StoreResult = %+v, want Target=keychain KeychainFallback=false", res)
	}
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected config file not to be written when keychain succeeds, stat err = %v", err)
	}

	tok, src, err := GetManagementToken("team-a")
	if err != nil {
		t.Fatalf("GetManagementToken() error = %v", err)
	}
	if tok != "mgmt-secret-1" || src != "keychain" {
		t.Fatalf("GetManagementToken() = (%q, %q), want (mgmt-secret-1, keychain)", tok, src)
	}

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error = %v", err)
	}
	if len(creds) != 1 || creds[0].Name != "team-a" || creds[0].Source != "keychain" || !creds[0].HasToken {
		t.Fatalf("ListCredentials() = %+v", creds)
	}
}

func TestStoreManagementTokenKeychainUnavailableFallsBackToConfig(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", cfgPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CLOUDKIT_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "")
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "")

	restore := SetKeyringOpenerForTesting(func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	})
	t.Cleanup(restore)

	res, err := StoreManagementToken("", "mgmt-fallback-token", false)
	if err != nil {
		t.Fatalf("StoreManagementToken() error = %v", err)
	}
	if res.Target != "config" || !res.KeychainFallback || res.Path != cfgPath {
		t.Fatalf("StoreResult = %+v, want Target=config KeychainFallback=true Path=%q", res, cfgPath)
	}

	tok, src, err := GetManagementToken("")
	if err != nil {
		t.Fatalf("GetManagementToken() error = %v", err)
	}
	if tok != "mgmt-fallback-token" || src != "config" {
		t.Fatalf("GetManagementToken() = (%q, %q), want (mgmt-fallback-token, config)", tok, src)
	}
}

func TestManagementTokenEnvPrecedenceAndBypass(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", cfgPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "")
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "")

	res, err := StoreManagementToken("", "stored-token", true)
	if err != nil {
		t.Fatalf("StoreManagementToken() error = %v", err)
	}
	if res.Target != "config" || res.KeychainFallback {
		t.Fatalf("StoreResult = %+v, want Target=config KeychainFallback=false", res)
	}

	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "cktool-env-token")
	tok, src, err := GetManagementToken("")
	if err != nil || tok != "cktool-env-token" || src != "CLOUDKIT_MANAGEMENT_TOKEN" {
		t.Fatalf("GetManagementToken() = (%q, %q, %v), want cktool-env-token", tok, src, err)
	}

	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "asc-env-token")
	tok, src, err = GetManagementToken("")
	if err != nil || tok != "asc-env-token" || src != "ASC_CLOUDKIT_MANAGEMENT_TOKEN" {
		t.Fatalf("GetManagementToken() = (%q, %q, %v), want asc-env-token", tok, src, err)
	}

	entries := ActiveEnvStatusEntries()
	if len(entries) != 2 {
		t.Fatalf("ActiveEnvStatusEntries() = %+v, want 2 entries", entries)
	}
	for _, e := range entries {
		if strings.Contains(e.Source, "env-token") {
			t.Fatalf("ActiveEnvStatusEntries leaked secret in source: %+v", e)
		}
	}
}

func TestRemoveCredentialsByTypeRemovesAllNamedProfiles(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", cfgPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CLOUDKIT_BYPASS_KEYCHAIN", "")

	ring := keyring.NewArrayKeyring(nil)
	restore := SetKeyringOpenerForTesting(func() (keyring.Keyring, error) {
		return ring, nil
	})
	t.Cleanup(restore)

	if _, err := StoreManagementToken("team-a", "tok-a", false); err != nil {
		t.Fatalf("StoreManagementToken(team-a) error = %v", err)
	}
	if _, err := StoreManagementToken("team-b", "tok-b", true); err != nil {
		t.Fatalf("StoreManagementToken(team-b) error = %v", err)
	}

	removed, err := RemoveCredentialsByType(CredentialTypeManagement)
	if err != nil {
		t.Fatalf("RemoveCredentialsByType() error = %v", err)
	}
	if removed != 2 {
		t.Fatalf("RemoveCredentialsByType() removed = %d, want 2", removed)
	}

	creds, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error = %v", err)
	}
	if len(creds) != 0 {
		t.Fatalf("ListCredentials() after remove = %+v, want empty", creds)
	}

	if _, err := RemoveCredentialsByType(CredentialTypeManagement); !errors.Is(err, ErrCredentialsNotFound) {
		t.Fatalf("second RemoveCredentialsByType() error = %v, want ErrCredentialsNotFound", err)
	}
}
