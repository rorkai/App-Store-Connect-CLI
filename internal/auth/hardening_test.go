package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/99designs/keyring"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/keychainprompt"
)

func writeHardeningTestKey(t *testing.T, mode os.FileMode) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error: %v", err)
	}
	pemData := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	path := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(path, pemData, mode); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("Chmod() error: %v", err)
	}
	return path, string(pemData)
}

func TestKeyFileFallbackRejectsInsecurePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not enforce POSIX file permissions")
	}
	keyPath, pemText := writeHardeningTestKey(t, 0o644)
	fingerprint, err := publicKeySHA256(pemText)
	if err != nil {
		t.Fatalf("publicKeySHA256() error: %v", err)
	}
	if keyFileHolds(keyPath, fingerprint) {
		t.Fatal("keyFileHolds() = true for 0644 key file, want false")
	}

	kr, _ := withSeparateKeyrings(t)
	storeCredentialInKeyring(t, kr, "demo", "KEY123", "ISS456", keyPath)
	if err := config.SaveAt(os.Getenv("ASC_CONFIG_PATH"), &config.Config{
		KeychainMetadata: []config.KeychainMetadata{{
			Name:            "demo",
			KeyID:           "KEY123",
			IssuerID:        "ISS456",
			PrivateKeyPath:  keyPath,
			PublicKeySHA256: fingerprint,
		}},
	}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}
	if _, ok := credentialsFromRecordedKeyFile("demo"); ok {
		t.Fatal("credentialsFromRecordedKeyFile() = true for 0644 key file, want false")
	}
}

func TestRemoveCredentialFromConfigRemovesLegacyUnnamedDefault(t *testing.T) {
	cfg := &config.Config{
		KeyID:          "KEY123",
		IssuerID:       "ISS456",
		PrivateKeyPath: "/tmp/AuthKey.p8",
	}
	if !removeCredentialFromConfig(cfg, "default") {
		t.Fatal("removeCredentialFromConfig(default) = false, want true for legacy unnamed top-level credentials")
	}
	if cfg.KeyID != "" || cfg.IssuerID != "" || cfg.PrivateKeyPath != "" || cfg.KeyType != "" {
		t.Fatalf("expected legacy top-level fields to be cleared, got %+v", cfg)
	}

	empty := &config.Config{}
	if removeCredentialFromConfig(empty, "default") {
		t.Fatal("removeCredentialFromConfig(default) = true for empty config, want false")
	}
}

type accessDeniedKeyring struct {
	keyring.Keyring
	getErr   error
	keys     []string
	getCalls *int
}

func (k accessDeniedKeyring) Keys() ([]string, error) {
	return k.keys, nil
}

func (k accessDeniedKeyring) Get(string) (keyring.Item, error) {
	if k.getCalls != nil {
		*k.getCalls++
	}
	return keyring.Item{}, k.getErr
}

func TestRemoveCredentialsWrapsKeychainAccessError(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	prevOpener, prevLegacy := keyringOpener, legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) {
		return accessDeniedKeyring{
			keys:   []string{keyringKey("demo")},
			getErr: keychainprompt.ErrAccessDenied,
		}, nil
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		return keyring.NewArrayKeyring(nil), nil
	}
	t.Cleanup(func() {
		keyringOpener = prevOpener
		legacyKeyringOpener = prevLegacy
	})

	err := RemoveCredentialsWithOptions("demo", RemoveOptions{})
	if !errors.Is(err, ErrKeychainAccessDenied) {
		t.Fatalf("RemoveCredentialsWithOptions() error = %v, want ErrKeychainAccessDenied", err)
	}
	if !strings.Contains(err.Error(), keychainApprovalCommand) {
		t.Fatalf("RemoveCredentialsWithOptions() error = %v, want approval command %q", err, keychainApprovalCommand)
	}
}

type preflightCountingKeyring struct {
	keyring.Keyring
	keysCalls int
	getCalls  int
	setCalls  int
}

func (c *preflightCountingKeyring) Keys() ([]string, error) {
	c.keysCalls++
	return c.Keyring.Keys()
}

func (c *preflightCountingKeyring) Get(key string) (keyring.Item, error) {
	c.getCalls++
	return c.Keyring.Get(key)
}

func (c *preflightCountingKeyring) Set(item keyring.Item) error {
	c.setCalls++
	return c.Keyring.Set(item)
}

func TestStoreCredentialPayloadDeduplicatesPreflightOpensAndReads(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	keyPath, pemText := writeHardeningTestKey(t, 0o600)
	existingData, err := json.Marshal(credentialPayload{
		KeyID:          "KEY123",
		IssuerID:       "ISS456",
		PrivateKeyPath: keyPath,
		PrivateKeyPEM:  pemText,
	})
	if err != nil {
		t.Fatalf("Marshal() error: %v", err)
	}

	currentKR := &preflightCountingKeyring{Keyring: keyring.NewArrayKeyring([]keyring.Item{
		{Key: keyringKey("demo"), Data: existingData},
		{Key: keyringKey(" demo "), Data: existingData},
	})}
	legacyKR := &preflightCountingKeyring{Keyring: keyring.NewArrayKeyring(nil)}

	currentOpens, legacyOpens := 0, 0
	prevCurrent, prevLegacy := keyringOpener, legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) {
		currentOpens++
		return currentKR, nil
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) {
		legacyOpens++
		return legacyKR, nil
	}
	t.Cleanup(func() {
		keyringOpener = prevCurrent
		legacyKeyringOpener = prevLegacy
	})

	if err := StoreCredentialsWithKeyType("demo", "KEY123", "ISS456", keyPath, config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentialsWithKeyType() error: %v", err)
	}
	if currentOpens != 1 || legacyOpens != 1 {
		t.Fatalf("opener calls = (current=%d, legacy=%d), want (1, 1)", currentOpens, legacyOpens)
	}
	if currentKR.keysCalls != 1 || currentKR.getCalls != 2 || currentKR.setCalls != 1 {
		t.Fatalf("current keyring calls = (keys=%d, get=%d, set=%d), want (1, 2, 1)", currentKR.keysCalls, currentKR.getCalls, currentKR.setCalls)
	}
}

func TestMigrateKeychainToConfigClassifiesExpectedNegatives(t *testing.T) {
	t.Run("no credentials", func(t *testing.T) {
		withSeparateKeyrings(t)

		_, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
			ConfigPath: filepath.Join(t.TempDir(), "config.json"),
		})
		if kind, ok := MigrationErrorKindOf(err); !ok || kind != MigrationNoCredentials {
			t.Fatalf("MigrationErrorKindOf(%v) = (%q, %v), want (%q, true)", err, kind, ok, MigrationNoCredentials)
		}
	})

	t.Run("keychain access denied wrapped", func(t *testing.T) {
		prevOpener, prevLegacy := keyringOpener, legacyKeyringOpener
		keyringOpener = func() (keyring.Keyring, error) {
			return accessDeniedKeyring{
				keys:   []string{keyringKey("demo")},
				getErr: keychainprompt.ErrAccessDenied,
			}, nil
		}
		legacyKeyringOpener = func() (keyring.Keyring, error) {
			return keyring.NewArrayKeyring(nil), nil
		}
		t.Cleanup(func() {
			keyringOpener = prevOpener
			legacyKeyringOpener = prevLegacy
		})

		_, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{
			ConfigPath: filepath.Join(t.TempDir(), "config.json"),
		})
		if !errors.Is(err, ErrKeychainAccessDenied) {
			t.Fatalf("MigrateKeychainToConfig() error = %v, want ErrKeychainAccessDenied", err)
		}
	})
}

func TestStoreCredentialPayloadSkipsShadowedLegacyCanonicalRead(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	keyPath, pemText := writeHardeningTestKey(t, 0o600)
	existingData, err := json.Marshal(credentialPayload{
		KeyID:          "KEY123",
		IssuerID:       "ISS456",
		PrivateKeyPath: keyPath,
		PrivateKeyPEM:  pemText,
	})
	if err != nil {
		t.Fatalf("Marshal() error: %v", err)
	}

	currentKR := keyring.NewArrayKeyring([]keyring.Item{{Key: keyringKey("demo"), Data: existingData}})
	legacyGetCalls := 0
	legacyKR := accessDeniedKeyring{
		keys:     []string{keyringKey("demo")},
		getErr:   keychainprompt.ErrAccessDenied,
		getCalls: &legacyGetCalls,
	}

	prevCurrent, prevLegacy := keyringOpener, legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) { return currentKR, nil }
	legacyKeyringOpener = func() (keyring.Keyring, error) { return legacyKR, nil }
	t.Cleanup(func() {
		keyringOpener = prevCurrent
		legacyKeyringOpener = prevLegacy
	})

	if err := StoreCredentialsWithKeyType("demo", "KEYNEW", "ISS456", keyPath, config.CredentialKeyTypeTeam); err != nil {
		t.Fatalf("StoreCredentialsWithKeyType() error = %v, want nil when legacy canonical entry is shadowed", err)
	}
	if legacyGetCalls != 0 {
		t.Fatalf("legacy Get() called %d times, want 0", legacyGetCalls)
	}
	item, err := currentKR.Get(keyringKey("demo"))
	if err != nil {
		t.Fatalf("currentKR.Get(demo) error: %v", err)
	}
	var updated credentialPayload
	if err := json.Unmarshal(item.Data, &updated); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if updated.KeyID != "KEYNEW" {
		t.Fatalf("updated KeyID = %q, want KEYNEW", updated.KeyID)
	}
}

type omittedCanonicalRollbackKeyring struct {
	keyring.Keyring
	omittedKey string
	removeErr  error
}

func (k omittedCanonicalRollbackKeyring) Keys() ([]string, error) {
	keys, err := k.Keyring.Keys()
	if err != nil {
		return nil, err
	}
	filtered := make([]string, 0, len(keys))
	for _, key := range keys {
		if key == k.omittedKey {
			continue
		}
		filtered = append(filtered, key)
	}
	return filtered, nil
}

func (k omittedCanonicalRollbackKeyring) Remove(key string) error {
	if k.removeErr != nil {
		return k.removeErr
	}
	return k.Keyring.Remove(key)
}

func TestStoreCredentialPayloadRestoresCanonicalMissingFromKeysOnCleanupFailure(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	keyPath, pemText := writeHardeningTestKey(t, 0o600)
	originalData, err := json.Marshal(credentialPayload{
		KeyID:          "ORIGINAL",
		IssuerID:       "ISS456",
		PrivateKeyPath: keyPath,
		PrivateKeyPEM:  pemText,
	})
	if err != nil {
		t.Fatalf("Marshal() error: %v", err)
	}

	baseKR := keyring.NewArrayKeyring([]keyring.Item{
		{Key: keyringKey("demo"), Data: originalData},
		{Key: keyringKey(" demo "), Data: originalData},
	})
	removeErr := errors.New("remove failed")
	currentKR := omittedCanonicalRollbackKeyring{
		Keyring:    baseKR,
		omittedKey: keyringKey("demo"),
		removeErr:  removeErr,
	}

	prevCurrent, prevLegacy := keyringOpener, legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) { return currentKR, nil }
	legacyKeyringOpener = func() (keyring.Keyring, error) { return keyring.NewArrayKeyring(nil), nil }
	t.Cleanup(func() {
		keyringOpener = prevCurrent
		legacyKeyringOpener = prevLegacy
	})

	err = StoreCredentialsWithKeyType("demo", "NEWKEY", "ISS456", keyPath, config.CredentialKeyTypeTeam)
	if !errors.Is(err, removeErr) {
		t.Fatalf("StoreCredentialsWithKeyType() error = %v, want %v", err, removeErr)
	}
	item, err := baseKR.Get(keyringKey("demo"))
	if err != nil {
		t.Fatalf("baseKR.Get(demo) error after rollback: %v", err)
	}
	var restored credentialPayload
	if err := json.Unmarshal(item.Data, &restored); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if restored.KeyID != "ORIGINAL" {
		t.Fatalf("restored KeyID = %q, want ORIGINAL", restored.KeyID)
	}
}

func TestDoctorInspectStorageReusesKeychainCheck(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", cfgPath)
	keyPath, _ := writeHardeningTestKey(t, 0o600)
	if err := config.SaveAt(cfgPath, &config.Config{
		KeyID:          "KEY123",
		IssuerID:       "12345678-abcd-1234-abcd-123456789012",
		PrivateKeyPath: keyPath,
	}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	opens := 0
	prevOpener := keyringOpener
	keyringOpener = func() (keyring.Keyring, error) {
		opens++
		return keyring.NewArrayKeyring(nil), nil
	}
	t.Cleanup(func() { keyringOpener = prevOpener })

	section := inspectStorage(DoctorOptions{})
	if opens != 1 {
		t.Fatalf("keyringOpener called %d times, want 1", opens)
	}
	if !sectionHasStatus(section, DoctorWarn, "Config file contains credentials while keychain is available") {
		t.Fatalf("expected config-with-keychain warning, got %#v", section.Checks)
	}
}

func TestKeychainErrSecNotAvailableTreatedAsUnavailableNotDenied(t *testing.T) {
	notAvailErr := errors.New("Failed to query keychain: No keychain is available. (-25291)")
	if isKeyringUnavailable(notAvailErr) {
		t.Fatalf("isKeyringUnavailable(-25291) = true, want false (backend exists, session unavailable)")
	}
	if !isKeychainSessionUnavailableError(notAvailErr) {
		t.Fatalf("isKeychainSessionUnavailableError(-25291) = false, want true")
	}
	if isKeychainAccessDeniedError(notAvailErr) {
		t.Fatalf("isKeychainAccessDeniedError(-25291) = true, want false")
	}
	if wrapped := WrapKeychainAccessError(notAvailErr, keychainApprovalCommand, bypassKeychainEnv); errors.Is(wrapped, ErrKeychainAccessDenied) {
		t.Fatalf("WrapKeychainAccessError(-25291) = %v, must not wrap ErrKeychainAccessDenied", wrapped)
	}

	deniedErr := errors.New("Failed to query keychain: (-25293)")
	if isKeychainSessionUnavailableError(deniedErr) {
		t.Fatalf("isKeychainSessionUnavailableError(-25293) = true, want false")
	}
	if !isKeychainAccessDeniedError(deniedErr) {
		t.Fatalf("isKeychainAccessDeniedError(-25293) = false, want true")
	}
	if wrapped := WrapKeychainAccessError(deniedErr, keychainApprovalCommand, bypassKeychainEnv); !errors.Is(wrapped, ErrKeychainAccessDenied) {
		t.Fatalf("WrapKeychainAccessError(-25293) = %v, want ErrKeychainAccessDenied", wrapped)
	}

	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", cfgPath)
	prevOpener, prevLegacy := keyringOpener, legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) {
		return accessDeniedKeyring{
			keys:   []string{keyringKey("demo")},
			getErr: notAvailErr,
		}, nil
	}
	legacyKeyringOpener = func() (keyring.Keyring, error) { return nil, keyring.ErrNoAvailImpl }
	t.Cleanup(func() {
		keyringOpener = prevOpener
		legacyKeyringOpener = prevLegacy
	})

	_, err := MigrateKeychainToConfig(MigrateKeychainToConfigOptions{ConfigPath: cfgPath})
	var migErr *MigrationError
	if !errors.As(err, &migErr) || migErr.Kind != MigrationKeychainUnavailable {
		t.Fatalf("MigrateKeychainToConfig(-25291) error = %v, want MigrationKeychainUnavailable", err)
	}
	if errors.Is(err, ErrKeychainAccessDenied) {
		t.Fatalf("MigrateKeychainToConfig(-25291) must not wrap ErrKeychainAccessDenied: %v", err)
	}
}

func TestStoreCredentialsReportsStoredKeyWhenDefaultCannotBeSaved(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory mode that stops this user from writing")
	}
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	configDir := filepath.Join(t.TempDir(), "config")
	if err := os.Mkdir(configDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(configDir, "config.json"))

	current := keyring.NewArrayKeyring([]keyring.Item{{Key: keyringKey("demo"), Data: []byte(`{"key_id":"OLDKEY","issuer_id":"ISS456","private_key_path":"/old.p8"}`)}})
	prevOpener, prevLegacy := keyringOpener, legacyKeyringOpener
	keyringOpener = func() (keyring.Keyring, error) { return current, nil }
	legacyKeyringOpener = func() (keyring.Keyring, error) { return keyring.NewArrayKeyring(nil), nil }
	t.Cleanup(func() { keyringOpener, legacyKeyringOpener = prevOpener, prevLegacy })

	keyPath, _ := writeHardeningTestKey(t, 0o600)
	err := StoreCredentialsWithKeyType(" demo ", "NEWKEY", "ISS456", keyPath, config.CredentialKeyTypeTeam)
	if err == nil || !strings.Contains(err.Error(), `credentials are stored in the system keychain as profile "demo"`) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("StoreCredentialsWithKeyType() error = %v, want the stored profile and the config failure", err)
	}
	for _, private := range []string{"NEWKEY", "OLDKEY", "ISS456"} {
		if strings.Contains(err.Error(), private) {
			t.Fatalf("error names a credential value %q: %v", private, err)
		}
	}
	cfg, err := GetCredentials("demo")
	if err != nil || cfg.KeyID != "NEWKEY" {
		t.Fatalf("GetCredentials(demo) = %+v, %v; want the stored key to work by name", cfg, err)
	}
}
