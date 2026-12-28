package cmdtest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/metadata"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/migrate"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestMetadataFilesSavedWithByteOrderMark(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"fastlane/Deliverfile":                        `metadata_path "./texts"`,
		"fastlane/texts/sk/description.txt":           "Popis",
		"fastlane/texts/sk/name.txt":                  "Meno",
		"fastlane/texts/review_information/notes.txt": "Notes",
		"json/app-info/sk.json":                       `{"name":"Meno"}`,
		"json/version/1.0/sk.json":                    `{"description":"Popis aplikácie"}`,
		"json/categories.json":                        `{"primaryCategory":"GAMES"}`,
		"strings/sk.strings":                          `"description" = "Popis";`,
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, "\ufeff"+content)
	}

	stdout, stderr := captureOutput(t, func() {
		if code := cmd.Run([]string{"migrate", "import", "--app", "100000001", "--version-id", "ver-1", "--fastlane-dir", filepath.Join(dir, "fastlane"), "--dry-run"}, "1.2.3"); code != cmd.ExitSuccess {
			t.Errorf("migrate import exit code = %d", code)
		}
	})
	var result migrate.MigrateImportResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode %q (stderr %q): %v", stdout, stderr, err)
	}
	if len(result.Localizations) != 1 || result.Localizations[0].Description != "Popis" ||
		len(result.AppInfoLocalizations) != 1 || result.AppInfoLocalizations[0].Name != "Meno" ||
		result.ReviewInformation == nil || result.ReviewInformation.Notes == nil || *result.ReviewInformation.Notes != "Notes" {
		t.Errorf("migrate import kept a byte order mark: %q", stdout)
	}

	stdout, stderr = captureOutput(t, func() {
		if code := cmd.Run([]string{"metadata", "validate", "--dir", filepath.Join(dir, "json")}, "1.2.3"); code != cmd.ExitSuccess {
			t.Errorf("metadata validate exit code = %d", code)
		}
	})
	if t.Failed() {
		t.Logf("stdout = %q, stderr = %q", stdout, stderr)
	}

	if _, nulls, err := metadata.ReadVersionLocalizationFileWithNulls(filepath.Join(dir, "json", "version", "1.0", "sk.json")); err != nil || len(nulls) != 0 {
		t.Errorf("publish metadata reader: nulls = %v, error = %v", nulls, err)
	}

	values, err := shared.ReadLocalizationStrings(filepath.Join(dir, "strings"), nil)
	if err != nil || values["sk"]["description"] != "Popis" {
		t.Errorf("strings values = %q, error = %v", values, err)
	}
}
