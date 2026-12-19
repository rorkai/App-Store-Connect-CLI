package ads

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleads"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

func TestNamedAdsProfileDoesNotInheritRootOrg(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	setAdsResolverTestEnv(t)
	if err := config.SaveAt(configPath, &config.Config{Ads: config.AdsConfig{
		DefaultKeyName: "profile-a",
		OrgID:          "ORG_A",
		Keys: []config.AdsCredential{
			{Name: "profile-a", ClientID: "A", TeamID: "T", KeyID: "K", PrivateKeyPath: "a.pem", OrgID: "ORG_A"},
			{Name: "profile-b", ClientID: "B", TeamID: "T", KeyID: "K", PrivateKeyPath: "b.pem"},
		},
	}}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	profile := "profile-b"
	credentials, err := resolveCredentials(commonFlags{AdsProfile: &profile})
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	got, source, err := resolveOrgIDWithSource(commonFlags{}, credentials)
	if err != nil || got != "" || source != "" {
		t.Fatalf("profile-b org = %q source=%q error=%v, want no inherited root org", got, source, err)
	}
}

func TestNamedCredentialsDoNotUseRootOrgFallback(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	setAdsResolverTestEnv(t)
	if err := config.SaveAt(configPath, &config.Config{Ads: config.AdsConfig{OrgID: "ROOT_ORG"}}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	got, source, err := resolveOrgIDWithSource(commonFlags{}, appleads.Credentials{Profile: "named-profile"})
	if err != nil || got != "" || source != "" {
		t.Fatalf("named profile org = %q source=%q error=%v, want no inherited root org", got, source, err)
	}
}

func TestProfilelessCredentialsCanUseRootOrgContext(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	setAdsResolverTestEnv(t)
	if err := config.SaveAt(configPath, &config.Config{Ads: config.AdsConfig{OrgID: "ROOT_ORG"}}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	got, source, err := resolveOrgIDWithSource(commonFlags{}, appleads.Credentials{AccessToken: "ACCESS"})
	if err != nil || got != "ROOT_ORG" || source != "ads.org_id" {
		t.Fatalf("profileless org = %q source=%q error=%v, want root context", got, source, err)
	}
}

func TestResolveAdAccountIDRejectsUnsafeValuesFromEverySource(t *testing.T) {
	tests := []struct {
		name        string
		adAccount   string
		credentials appleads.Credentials
		configure   func(*testing.T)
	}{
		{
			name:      "flag",
			adAccount: "123;orgId=999",
		},
		{
			name: "environment",
			configure: func(t *testing.T) {
				t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "123\n456")
			},
		},
		{
			name:        "profile",
			credentials: appleads.Credentials{Profile: "named", AdAccountID: "123\t456"},
		},
		{
			name: "config",
			configure: func(t *testing.T) {
				configPath := filepath.Join(t.TempDir(), "config.json")
				t.Setenv("ASC_CONFIG_PATH", configPath)
				if err := config.SaveAt(configPath, &config.Config{Ads: config.AdsConfig{AdAccountID: "123\r456"}}); err != nil {
					t.Fatalf("SaveAt() error: %v", err)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setAdsResolverTestEnv(t)
			if tt.configure != nil {
				tt.configure(t)
			}
			flags := commonFlags{}
			if tt.adAccount != "" {
				flags.AdAccount = &tt.adAccount
			}
			_, _, err := resolveAdAccountIDWithSource(flags, tt.credentials)
			if err == nil || !strings.Contains(err.Error(), "invalid ad account ID") {
				t.Fatalf("resolveAdAccountIDWithSource() error = %v, want invalid ad account ID", err)
			}
		})
	}
}

func TestResolveOrgIDRejectsUnsafeValuesFromEverySource(t *testing.T) {
	tests := []struct {
		name        string
		org         string
		credentials appleads.Credentials
		configure   func(*testing.T)
	}{
		{
			name: "flag",
			org:  "123;adAccountId=999",
		},
		{
			name: "environment",
			configure: func(t *testing.T) {
				t.Setenv("ASC_ADS_ORG_ID", "123\n456")
			},
		},
		{
			name:        "profile",
			credentials: appleads.Credentials{Profile: "named", OrgID: "123\t456"},
		},
		{
			name: "config",
			configure: func(t *testing.T) {
				configPath := filepath.Join(t.TempDir(), "config.json")
				t.Setenv("ASC_CONFIG_PATH", configPath)
				if err := config.SaveAt(configPath, &config.Config{Ads: config.AdsConfig{OrgID: "123\r456"}}); err != nil {
					t.Fatalf("SaveAt() error: %v", err)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setAdsResolverTestEnv(t)
			if tt.configure != nil {
				tt.configure(t)
			}
			flags := commonFlags{}
			if tt.org != "" {
				flags.Org = &tt.org
			}
			_, _, err := resolveOrgIDWithSource(flags, tt.credentials)
			if err == nil || !strings.Contains(err.Error(), "invalid organization ID") {
				t.Fatalf("resolveOrgIDWithSource() error = %v, want invalid organization ID", err)
			}
		})
	}
}

func TestResolveCredentialsMissingDefaultExplainsRemediation(t *testing.T) {
	tests := []struct {
		name       string
		saveConfig bool
		wantBase   string
		wantNoCred bool
	}{
		{name: "missing config file", saveConfig: false, wantBase: "configuration not found"},
		{name: "config without ads credentials", saveConfig: true, wantBase: "default credentials not found", wantNoCred: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			asc.ResetConfigCacheForTest()
			t.Cleanup(asc.ResetConfigCacheForTest)
			configPath := filepath.Join(t.TempDir(), "config.json")
			t.Setenv("ASC_CONFIG_PATH", configPath)
			setAdsResolverTestEnv(t)
			if tt.saveConfig {
				if err := config.SaveAt(configPath, &config.Config{}); err != nil {
					t.Fatalf("SaveAt() error: %v", err)
				}
			}

			_, err := resolveCredentials(commonFlags{})
			if err == nil {
				t.Fatal("resolveCredentials() error = nil, want missing-credentials error")
			}
			if !strings.Contains(err.Error(), tt.wantBase) {
				t.Fatalf("resolveCredentials() error = %v, want %q", err, tt.wantBase)
			}
			for _, want := range []string{"asc ads auth login", "ASC_ADS_", "--ads-profile"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("resolveCredentials() error = %q, want remediation mentioning %q", err.Error(), want)
				}
			}
			if got := isNoAdsCredentialError(err); got != tt.wantNoCred {
				t.Fatalf("isNoAdsCredentialError(%v) = %v, want %v", err, got, tt.wantNoCred)
			}
		})
	}
}

func TestResolveCredentialsCorruptConfigIsInvalidFormat(t *testing.T) {
	profile := "work"
	tests := []struct {
		name  string
		flags commonFlags
		env   map[string]string
	}{
		{name: "default profile"},
		{name: "named profile", flags: commonFlags{AdsProfile: &profile}},
		{name: "env credentials ad account fallback", env: map[string]string{"ASC_ADS_ACCESS_TOKEN": "token"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			asc.ResetConfigCacheForTest()
			t.Cleanup(asc.ResetConfigCacheForTest)
			configPath := filepath.Join(t.TempDir(), "config.json")
			t.Setenv("ASC_CONFIG_PATH", configPath)
			setAdsResolverTestEnv(t)
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			if err := os.WriteFile(configPath, []byte("{not json"), 0o600); err != nil {
				t.Fatalf("WriteFile() error: %v", err)
			}

			_, _, err := resolvePlatformClient(newAdsTestDeps(), tt.flags, appleads.ContextAdAccountOptional)
			if !errors.Is(err, config.ErrParse) || !errors.Is(err, appleads.ErrMissingCredentials) {
				t.Fatalf("resolvePlatformClient() error = %v, want config parse error classified as missing Apple Ads credentials", err)
			}
			if !strings.Contains(err.Error(), configPath) {
				t.Fatalf("resolvePlatformClient() error = %q, want config path %q", err.Error(), configPath)
			}
			if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticFileInvalidFormat || diagnostic.Parameter != "" {
				t.Fatalf("DiagnosticFromError() = %+v, %v; want %s", diagnostic, ok, shared.DiagnosticFileInvalidFormat)
			}
		})
	}
}

func TestResolveCredentialsReportsUnreadableKeychainAsUnusableCredentials(t *testing.T) {
	setAdsResolverTestEnv(t)
	readFailure := fmt.Errorf("cannot read the keychain: %w", auth.ErrKeychainReadFailed)
	original := getAdsCredentialsWithSource
	getAdsCredentialsWithSource = func(string) (appleads.Credentials, string, error) {
		return appleads.Credentials{}, "", readFailure
	}
	t.Cleanup(func() { getAdsCredentialsWithSource = original })

	for _, profile := range []string{"", "stored"} {
		_, err := resolveCredentials(commonFlags{AdsProfile: &profile})
		diagnostic, ok := shared.DiagnosticFromError(err)
		if !errors.Is(err, appleads.ErrMissingCredentials) || !errors.Is(err, auth.ErrKeychainReadFailed) || !ok || diagnostic.Code != shared.DiagnosticDependencyFailed {
			t.Fatalf("resolveCredentials(%q) error = %v, diagnostic = %+v; want unusable credentials typed dependency_failed", profile, err, diagnostic)
		}
	}
}

func setAdsResolverTestEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"ASC_ADS_ACCESS_TOKEN",
		"ASC_ADS_CLIENT_ID",
		"ASC_ADS_TEAM_ID",
		"ASC_ADS_KEY_ID",
		"ASC_ADS_PRIVATE_KEY_PATH",
		"ASC_ADS_PRIVATE_KEY",
		"ASC_ADS_PRIVATE_KEY_B64",
		"ASC_ADS_ORG_ID",
		"ASC_ADS_AD_ACCOUNT_ID",
		"ASC_ADS_PROFILE",
		"ASC_ADS_STRICT_AUTH",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
}

func TestEnvCredentialsAcceptSecretStoreKeyShapes(t *testing.T) {
	keyPEM := testPrivateKeyPEM(t)
	for _, tc := range []struct {
		name, value string
	}{
		{"escaped newlines", strings.ReplaceAll(keyPEM, "\n", `\n`)},
		{"flattened onto one line", strings.ReplaceAll(keyPEM, "\n", " ")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, name := range []string{"ASC_ADS_ORG_ID", "ASC_ADS_AD_ACCOUNT_ID", "ASC_ADS_PRIVATE_KEY_PATH", "ASC_ADS_PRIVATE_KEY", "ASC_ADS_PRIVATE_KEY_B64"} {
				t.Setenv(name, "")
			}
			t.Setenv("ASC_ADS_CLIENT_ID", "SEARCHADS.client")
			t.Setenv("ASC_ADS_TEAM_ID", "SEARCHADS.team")
			t.Setenv("ASC_ADS_KEY_ID", "key-id")
			t.Setenv("ASC_ADS_PRIVATE_KEY", tc.value)

			credentials, ok, err := envCredentials()
			if err != nil || !ok {
				t.Fatalf("envCredentials() ok=%v err=%v", ok, err)
			}
			if _, err := auth.LoadPrivateKeyFromPEM([]byte(credentials.PrivateKeyPEM)); err != nil {
				t.Fatalf("ASC_ADS_PRIVATE_KEY does not parse: %v", err)
			}
		})
	}
}

func testPrivateKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}
