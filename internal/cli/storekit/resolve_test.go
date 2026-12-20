package storekit

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

func TestResolveCredentialsWithExplicitProfileIgnoresIncompleteEnvironmentCredentials(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_STOREKIT_KEY_ID", "stray-key-id")
	stored := storekitapi.Credentials{
		KeyID:          "PROFILE_KEY",
		IssuerID:       "PROFILE_ISSUER",
		PrivateKeyPath: "/profiles/SubscriptionKey.p8",
		BundleID:       "com.example.profile",
	}
	if err := storekitapi.StoreCredentialsConfigAt("saved", stored, configPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt() error = %v", err)
	}
	profile := "saved"

	credentials, source, err := resolveCredentialsWithSource(commonFlags{Profile: &profile})
	if err != nil {
		t.Fatalf("resolveCredentialsWithSource() error = %v", err)
	}
	if source != "--storekit-profile" || credentials.KeyID != stored.KeyID || credentials.BundleID != stored.BundleID {
		t.Fatalf("credentials = %#v source=%q", credentials, source)
	}
}

func TestResolveCredentialsWithExplicitProfileStrictAuthRejectsIncompleteEnvironmentCredentials(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_STOREKIT_KEY_ID", "stray-key-id")
	t.Setenv("ASC_STOREKIT_STRICT_AUTH", "1")
	stored := storekitapi.Credentials{
		KeyID:          "PROFILE_KEY",
		IssuerID:       "PROFILE_ISSUER",
		PrivateKeyPath: "/profiles/SubscriptionKey.p8",
		BundleID:       "com.example.profile",
	}
	if err := storekitapi.StoreCredentialsConfigAt("saved", stored, configPath); err != nil {
		t.Fatalf("StoreCredentialsConfigAt() error = %v", err)
	}
	profile := "saved"

	_, _, err := resolveCredentialsWithSource(commonFlags{Profile: &profile})
	if err == nil || !strings.Contains(err.Error(), "mixed StoreKit authentication sources") {
		t.Fatalf("resolveCredentialsWithSource() error = %v", err)
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticConflictingInput || diagnostic.Parameter != "--storekit-profile" {
		t.Fatalf("DiagnosticFromError() = %#v, %v, want conflicting --storekit-profile", diagnostic, ok)
	}
}

func TestResolveCredentialsWithoutProfileRejectsIncompleteEnvironmentCredentials(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_STOREKIT_KEY_ID", "partial-key-id")

	_, _, err := resolveCredentialsWithSource(commonFlags{})
	if err == nil || !strings.Contains(err.Error(), "incomplete StoreKit environment credentials") {
		t.Fatalf("resolveCredentialsWithSource() error = %v", err)
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticRequiredInputMissing {
		t.Fatalf("DiagnosticFromError() = %#v, %v, want required input missing", diagnostic, ok)
	}
}

func TestCredentialsFromEnvironmentAcceptSecretStoreKeyShapes(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	for _, tc := range []struct {
		name, value string
	}{
		{"escaped newlines", strings.ReplaceAll(keyPEM, "\n", `\n`)},
		{"flattened onto one line", strings.ReplaceAll(keyPEM, "\n", " ")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_STOREKIT_PRIVATE_KEY_PATH", "")
			t.Setenv("ASC_STOREKIT_PRIVATE_KEY_B64", "")
			t.Setenv("ASC_STOREKIT_KEY_ID", "key-id")
			t.Setenv("ASC_STOREKIT_ISSUER_ID", "issuer-id")
			t.Setenv("ASC_STOREKIT_PRIVATE_KEY", tc.value)

			credentials, ok, err := credentialsFromEnvironment()
			if err != nil || !ok {
				t.Fatalf("credentialsFromEnvironment() ok=%v err=%v", ok, err)
			}
			if _, err := auth.LoadPrivateKeyFromPEM([]byte(credentials.PrivateKeyPEM)); err != nil {
				t.Fatalf("ASC_STOREKIT_PRIVATE_KEY does not parse: %v", err)
			}
		})
	}
}

func TestWrapKeychainReadErrorMapsStoreKitDiagnosticAndRecoveryHints(t *testing.T) {
	baseErr := fmt.Errorf("keychain failed: %w", auth.ErrKeychainReadFailed)

	defaultWrapped := wrapKeychainReadError(baseErr, false)
	if diag, ok := shared.DiagnosticFromError(defaultWrapped); !ok || diag.Code != shared.DiagnosticDependencyFailed {
		t.Fatalf("default DiagnosticFromError() = %#v, %v; want %q", diag, ok, shared.DiagnosticDependencyFailed)
	}
	if hinted, ok := errors.AsType[*shared.HintedError](defaultWrapped); !ok || !strings.Contains(hinted.Hint, "asc storekit auth status") || !strings.Contains(hinted.Hint, "ASC_STOREKIT_BYPASS_KEYCHAIN=1") {
		t.Fatalf("default hinted error = %#v, %v; want StoreKit status and bypass guidance", hinted, ok)
	}

	namedWrapped := wrapKeychainReadError(baseErr, true)
	if diag, ok := shared.DiagnosticFromError(namedWrapped); !ok || diag.Code != shared.DiagnosticDependencyFailed {
		t.Fatalf("named DiagnosticFromError() = %#v, %v; want %q", diag, ok, shared.DiagnosticDependencyFailed)
	}
	hinted, ok := errors.AsType[*shared.HintedError](namedWrapped)
	if !ok || !strings.Contains(hinted.Hint, "ASC_STOREKIT_BYPASS_KEYCHAIN=1") || !strings.Contains(hinted.Hint, "config file") || !strings.Contains(hinted.Hint, "unset --storekit-profile") {
		t.Fatalf("named profile hinted error = %#v, %v; want config-file and unset-profile guidance", hinted, ok)
	}
	if jsonHint := shared.JSONRecoveryHint(namedWrapped); jsonHint != hinted.Hint {
		t.Fatalf("JSONRecoveryHint() = %q, want %q", jsonHint, hinted.Hint)
	}

	switchWrapped := wrapKeychainSwitchError(baseErr)
	if hint := shared.JSONRecoveryHint(switchWrapped); strings.Contains(hint, "--storekit-profile") || strings.Contains(hint, "ASC_STOREKIT_*") {
		t.Fatalf("switch hint = %q, must not suggest --storekit-profile or env credentials", hint)
	}

	logoutWrapped := wrapKeychainLogoutError(baseErr)
	if hint := shared.JSONRecoveryHint(logoutWrapped); strings.Contains(hint, "ASC_STOREKIT_BYPASS_KEYCHAIN=1") {
		t.Fatalf("logout hint = %q, must not suggest bypassing keychain when removing keychain credentials", hint)
	}
}
