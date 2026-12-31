package metadata

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestReviewInformationEmptyDemoPasswordReportsEmptyNotSecretRef(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "review-information.json")
	if err := os.WriteFile(path, []byte(`{"demoAccountPassword": ""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := readMetadataSettingFile(shared.DefaultDeps(), dir, reviewInformationSettingScope, "--file", "--file requires", metadataSecretsResolved)
	if err == nil {
		t.Fatal("expected error for empty demoAccountPassword")
	}
	if !strings.Contains(err.Error(), "demoAccountPassword cannot be empty; omit it to leave the value unchanged") {
		t.Fatalf("unexpected error: %v", err)
	}
}
