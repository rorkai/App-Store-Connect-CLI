package cloudkit

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuthStoreBypassKeychainIsolationAndPrecedence(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", cfgPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CLOUDKIT_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "")
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "")
	t.Setenv("ASC_CLOUDKIT_USER_TOKEN", "")
	t.Setenv("CLOUDKIT_USER_TOKEN", "")
	t.Setenv("ASC_CLOUDKIT_KEY_ID", "")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY", "")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_PATH", "")

	if err := StoreToken(CredentialTypeManagement, "management", "stored-mgmt-secret", true, false); err != nil {
		t.Fatalf("StoreToken(management) error: %v", err)
	}
	if err := StoreToken(CredentialTypeUser, "user", "stored-user-secret", true, false); err != nil {
		t.Fatalf("StoreToken(user) error: %v", err)
	}

	_, keyPEM := generateTestP256PEM(t, false)
	keyPath := filepath.Join(t.TempDir(), "ck.pem")
	if err := os.WriteFile(keyPath, []byte(keyPEM), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	if err := StoreServerKey("staging", ServerKeyCredentials{KeyID: "key-staging", PrivateKeyPath: keyPath}, true, false); err != nil {
		t.Fatalf("StoreServerKey(staging) error: %v", err)
	}
	if err := StoreServerKey("prod", ServerKeyCredentials{KeyID: "key-prod", PrivateKeyPath: keyPath}, true, false); err != nil {
		t.Fatalf("StoreServerKey(prod) error: %v", err)
	}

	tok, src, err := GetManagementToken("")
	if err != nil || tok != "stored-mgmt-secret" || src != "config" {
		t.Fatalf("GetManagementToken() = (%q, %q, %v)", tok, src, err)
	}

	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "cktool-env-secret")
	tok, src, err = GetManagementToken("")
	if err != nil || tok != "cktool-env-secret" || src != "CLOUDKIT_MANAGEMENT_TOKEN" {
		t.Fatalf("GetManagementToken(CLOUDKIT_MANAGEMENT_TOKEN) = (%q, %q, %v)", tok, src, err)
	}
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "asc-env-secret")
	tok, src, err = GetManagementToken("")
	if err != nil || tok != "asc-env-secret" || src != "ASC_CLOUDKIT_MANAGEMENT_TOKEN" {
		t.Fatalf("GetManagementToken(ASC_CLOUDKIT_MANAGEMENT_TOKEN) = (%q, %q, %v)", tok, src, err)
	}

	tok, src, err = GetManagementToken("management")
	if err != nil || tok != "stored-mgmt-secret" || src != "config" {
		t.Fatalf("GetManagementToken(profile) = (%q, %q, %v)", tok, src, err)
	}

	if err := SetDefaultServerKey("staging"); err != nil {
		t.Fatalf("SetDefaultServerKey() error: %v", err)
	}
	creds, _, err := GetServerKeyCredentials("")
	if err != nil || creds.KeyID != "key-staging" {
		t.Fatalf("GetServerKeyCredentials() = (%+v, %v), want key-staging", creds, err)
	}

	list, err := ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() error: %v", err)
	}
	if len(list) != 4 {
		t.Fatalf("ListCredentials() len = %d, want 4", len(list))
	}
	statusEntries := append(list, ActiveEnvStatusEntries()...)
	statusJSON, err := json.Marshal(statusEntries)
	if err != nil {
		t.Fatalf("json.Marshal(statusEntries) error: %v", err)
	}
	for _, secret := range []string{"stored-mgmt-secret", "stored-user-secret", "asc-env-secret", keyPEM} {
		if strings.Contains(string(statusJSON), secret) {
			t.Fatalf("credential status JSON leaked secret %q", secret)
		}
	}

	if err := RemoveCredential(CredentialTypeManagement, "management"); err != nil {
		t.Fatalf("RemoveCredential() error: %v", err)
	}
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "")
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "")
	if _, _, err := GetManagementToken(""); !errors.Is(err, ErrMissingCredentials) {
		t.Fatalf("expected ErrMissingCredentials after logout, got %v", err)
	}

	if err := RemoveAllCredentials(); err != nil {
		t.Fatalf("RemoveAllCredentials() error: %v", err)
	}
	list, err = ListCredentials()
	if err != nil {
		t.Fatalf("ListCredentials() after clear error: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("expected 0 credentials after RemoveAllCredentials, got %d", len(list))
	}
}
