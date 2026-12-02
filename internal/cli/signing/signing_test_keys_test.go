package signing

import (
	"crypto/rand"
	"crypto/rsa"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

var (
	signingTestKeyOnce [4]sync.Once
	signingTestKeys    [4]*rsa.PrivateKey
	signingTestKeyErrs [4]error

	signingTestGitConfigDir    string
	signingTestGitGlobalConfig string
	signingTestGitSystemConfig string
	signingTestTemplateRoot    string
)

// testSigningRSAKey returns a cached 2048-bit RSA key for the given slot
// (0..3). Using distinct slots preserves distinct-key assertions across roots,
// leaves, CMS signers, and multi-identity fixtures without repeating 2048-bit
// prime generation in every test.
func testSigningRSAKey(t *testing.T, slot int) *rsa.PrivateKey {
	t.Helper()
	if slot < 0 || slot >= len(signingTestKeys) {
		t.Fatalf("invalid test RSA key slot %d", slot)
	}
	signingTestKeyOnce[slot].Do(func() {
		signingTestKeys[slot], signingTestKeyErrs[slot] = rsa.GenerateKey(rand.Reader, 2048)
	})
	if signingTestKeyErrs[slot] != nil {
		t.Fatalf("generate test RSA key slot %d: %v", slot, signingTestKeyErrs[slot])
	}
	return signingTestKeys[slot]
}

func setupSigningTestEnvironment() func() {
	dir, err := os.MkdirTemp("", "asc-signing-test-env-*")
	if err != nil {
		panic(err)
	}
	globalConfig := filepath.Join(dir, "gitconfig-global")
	systemConfig := filepath.Join(dir, "gitconfig-system")
	if err := os.WriteFile(globalConfig, []byte("[user]\n\tname = Signing Sync Test\n\temail = signing-sync@example.invalid\n"), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		panic(err)
	}
	if err := os.WriteFile(systemConfig, nil, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		panic(err)
	}
	templateRoot := filepath.Join(dir, "templates")
	if err := os.MkdirAll(templateRoot, 0o755); err != nil {
		_ = os.RemoveAll(dir)
		panic(err)
	}
	signingTestGitConfigDir = dir
	signingTestGitGlobalConfig = globalConfig
	signingTestGitSystemConfig = systemConfig
	signingTestTemplateRoot = templateRoot

	_ = os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	_ = os.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
	_ = os.Setenv("GIT_CONFIG_SYSTEM", systemConfig)

	return func() {
		_ = os.RemoveAll(dir)
	}
}
