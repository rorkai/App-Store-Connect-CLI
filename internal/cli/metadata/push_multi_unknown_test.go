package metadata

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadLocalizationPatchReportsAllUnknownFieldsInOnePass(t *testing.T) {
	dir := t.TempDir()
	appInfoPath := filepath.Join(dir, "en-US.json")
	if err := os.WriteFile(appInfoPath, []byte(`{"name":"App","description":"Desc","supportUrl":"https://example.com","copyright":"2026"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := readAppInfoLocalizationPatchFromFile(appInfoPath)
	if err == nil {
		t.Fatal("expected unknown-field error")
	}
	for _, field := range []string{`"copyright"`, `"description"`, `"supportUrl"`} {
		if !strings.Contains(err.Error(), field) {
			t.Fatalf("expected error to mention %s, got: %v", field, err)
		}
	}

	raw, readErr := os.ReadFile(appInfoPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	_, _, _, validateErr := metadataFieldIntentIssues(raw, appInfoPlanFields, true)
	if validateErr == nil {
		t.Fatal("expected metadataFieldIntentIssues unknown-field error")
	}
	for _, field := range []string{`"copyright"`, `"description"`, `"supportUrl"`} {
		if !strings.Contains(validateErr.Error(), field) {
			t.Fatalf("expected validate error to mention %s, got: %v", field, validateErr)
		}
	}
}
