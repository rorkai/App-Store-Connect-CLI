package cloudkit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

func TestResolveTokenFindsGlobalTokenInRepoWithLocalConfig(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".asc"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".asc", "config.json"), []byte(`{"key_id":"K"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "")
	t.Chdir(repo)
	path, err := config.DefaultWritePath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := StoreToken(ManagementToken, "tok-123", path); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveToken(ManagementToken); err != nil {
		t.Fatalf("token saved by login cannot be resolved: %v", err)
	}
}
