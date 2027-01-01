package cmdtest

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/migrate"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestMigrateValidateReportsUnsupportedCreateLocale(t *testing.T) {
	root := t.TempDir()
	for locale, description := range map[string]string{
		"nl":    "Dutch description",
		"en-US": "English description",
	} {
		localeDir := filepath.Join(root, "metadata", locale)
		if err := os.MkdirAll(localeDir, 0o755); err != nil {
			t.Fatalf("mkdir metadata %s: %v", locale, err)
		}
		writeFile(t, filepath.Join(localeDir, "description.txt"), description)
	}

	result := runMigrateValidate(t, root)

	if result.Valid {
		t.Fatalf("valid = true, want false for a locale migrate import would reject")
	}
	if result.ErrorCount != 1 {
		t.Fatalf("errorCount = %d, want 1", result.ErrorCount)
	}
	found := false
	for _, issue := range result.Issues {
		if issue.Locale != "nl" || issue.Field != "locale" {
			continue
		}
		if issue.Severity != "error" {
			t.Fatalf("locale issue severity = %q, want error", issue.Severity)
		}
		if issue.Message != `unsupported locale "nl"; did you mean: nl-NL` {
			t.Fatalf("locale issue message = %q, want the import rejection message", issue.Message)
		}
		found = true
	}
	if !found {
		t.Fatalf("issues = %+v, want a locale issue for \"nl\"", result.Issues)
	}
}

func TestMigrateValidateAcceptsSupportedLocales(t *testing.T) {
	root := t.TempDir()
	localeDir := filepath.Join(root, "metadata", "nl-NL")
	if err := os.MkdirAll(localeDir, 0o755); err != nil {
		t.Fatalf("mkdir metadata: %v", err)
	}
	writeFile(t, filepath.Join(localeDir, "description.txt"), "Dutch description")

	result := runMigrateValidate(t, root)

	if !result.Valid || result.ErrorCount != 0 {
		t.Fatalf("result = %+v, want a clean validation", result)
	}
}

// Catches validate refusing a folder that import skips.
func TestMigrateValidateSkipsLocaleWithoutValues(t *testing.T) {
	root := writeMigrateImportMetadata(t, map[string]map[string]string{
		"en-US": {"description.txt": "English description"},
		"nl":    {"apple_tv_privacy_policy.txt": "Privacy policy"},
	})

	result := runMigrateValidate(t, root)

	if !result.Valid || len(result.Issues) != 0 || !slices.Equal(result.Locales, []string{"en-US"}) {
		t.Fatalf("result = %+v, want only en-US checked", result)
	}
}

func TestMigrateValidateChecksDefaultTemplateLikeImport(t *testing.T) {
	root := t.TempDir()
	for path, content := range map[string]string{
		"en-US/description.txt":     "English description",
		"en-US/name.txt":            "App",
		"default/keywords.txt":      strings.Repeat("k", 101),
		"en-US/keywords.txt":        "short",
		"default/name.txt":          strings.Repeat("n", 31),
		"default/release_notes.txt": "Fixes",
		"en-US/privacy_url.txt":     "https://example.com/{app}",
		"ja/description.txt":        "Japanese description",
		"ja/keywords.txt":           "short",
		"ja/name.txt":               "App",
		"ja/marketing_url.txt":      "https://example.com/app",
		"ja/privacy_url.txt":        "https://exämple.com/ü/100%",
		"en-US/support_url.txt":     "example.com",
		"en-US/marketing_url.txt":   "https://example.com/app",
		"default/marketing_url.txt": "https://example.com/{app}",
	} {
		file := filepath.Join(root, "metadata", filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, file, content)
	}

	result := runMigrateValidate(t, root)

	var fields []string
	for _, issue := range result.Issues {
		fields = append(fields, issue.Locale+" "+issue.Field)
	}
	slices.Sort(fields)
	if result.Valid || strings.Join(fields, ",") != "default keywords,default marketingUrl,default name,en-US privacyPolicyUrl,en-US supportUrl" {
		t.Fatalf("valid = %v, issues = %+v, want the same refusals as migrate import", result.Valid, result.Issues)
	}
	if !slices.Equal(result.Locales, []string{"en-US", "ja"}) {
		t.Fatalf("locales = %v, want en-US and ja", result.Locales)
	}
}

// TestMigrateValidateHonorsDeliverfileMetadataPath pins validate to the
// directory migrate import reads. Reading the conventional metadata directory
// here would green-light a tree whose import fails on the selected one.
func TestMigrateValidateHonorsDeliverfileMetadataPath(t *testing.T) {
	root := t.TempDir()
	fastlaneDir := filepath.Join(root, "fastlane")

	conventionalDir := filepath.Join(fastlaneDir, "metadata", "de-DE")
	if err := os.MkdirAll(conventionalDir, 0o755); err != nil {
		t.Fatalf("mkdir conventional metadata: %v", err)
	}
	writeFile(t, filepath.Join(conventionalDir, "description.txt"), "Kurze Beschreibung")

	selectedDir := filepath.Join(fastlaneDir, "localized", "en-US")
	if err := os.MkdirAll(selectedDir, 0o755); err != nil {
		t.Fatalf("mkdir selected metadata: %v", err)
	}
	writeFile(t, filepath.Join(selectedDir, "description.txt"), strings.Repeat("a", 4500))

	writeFile(t, filepath.Join(fastlaneDir, "Deliverfile"), "metadata_path \"./localized\"\n")

	result := runMigrateValidate(t, fastlaneDir)

	if result.Valid {
		t.Fatalf("valid = true, want false for the directory migrate import reads")
	}
	if result.ErrorCount != 1 {
		t.Fatalf("errorCount = %d, want 1 (issues = %+v)", result.ErrorCount, result.Issues)
	}
	found := false
	for _, issue := range result.Issues {
		if issue.Field != "description" || issue.Severity != "error" {
			continue
		}
		if issue.Locale != "en-US" {
			t.Fatalf("issue locale = %q, want en-US from the Deliverfile metadata_path", issue.Locale)
		}
		if issue.Length != 4500 || issue.Limit != 4000 {
			t.Fatalf("issue length/limit = %d/%d, want 4500/4000", issue.Length, issue.Limit)
		}
		found = true
	}
	if !found {
		t.Fatalf("issues = %+v, want the description limit error from the Deliverfile directory", result.Issues)
	}
	if len(result.Locales) != 1 || result.Locales[0] != "en-US" {
		t.Fatalf("locales = %v, want only en-US (fastlane/metadata must not be read)", result.Locales)
	}

	wantSkippedPath := filepath.Join(fastlaneDir, "metadata")
	wantSkippedReason := `unused because Deliverfile metadata_path "./localized" selects another directory`
	skippedFound := false
	for _, item := range result.Skipped {
		if item.Path == wantSkippedPath && item.Reason == wantSkippedReason {
			skippedFound = true
		}
	}
	if !skippedFound {
		t.Fatalf("skipped = %+v, want {%q, %q}", result.Skipped, wantSkippedPath, wantSkippedReason)
	}
}

func TestMigrateValidateRejectsSymlinkedCopyright(t *testing.T) {
	root := t.TempDir()
	localeDir := filepath.Join(root, "metadata", "en-US")
	if err := os.MkdirAll(localeDir, 0o755); err != nil {
		t.Fatalf("mkdir metadata: %v", err)
	}
	writeFile(t, filepath.Join(localeDir, "description.txt"), "English description")
	secretPath := filepath.Join(t.TempDir(), "secret.txt")
	writeFile(t, secretPath, "2026 Example Inc.")
	if err := os.Symlink(secretPath, filepath.Join(root, "metadata", "copyright.txt")); err != nil {
		t.Fatalf("symlink copyright.txt: %v", err)
	}

	rootCmd := RootCommand("1.2.3")
	rootCmd.FlagSet.SetOutput(io.Discard)
	var runErr error
	stdout, _ := captureOutput(t, func() {
		if err := rootCmd.Parse([]string{"migrate", "validate", "--fastlane-dir", root}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = rootCmd.Run(context.Background())
	})

	if runErr == nil || !strings.HasPrefix(runErr.Error(), "migrate validate: ") || !strings.Contains(runErr.Error(), "symlink") {
		t.Fatalf("run error = %v, want the symlink rejection migrate import reports", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
}

func runMigrateValidate(t *testing.T, fastlaneDir string) migrate.MigrateValidateResult {
	t.Helper()

	stdout, stderr, err := runRootWithDeps(t, nil, "migrate", "validate", "--fastlane-dir", fastlaneDir)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var result migrate.MigrateValidateResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	return result
}

func TestMigrateValidateRejectsMissingMetadataDir(t *testing.T) {
	root := t.TempDir()
	stdout, _, runErr := runRootWithDeps(t, nil, "migrate", "validate", "--fastlane-dir", root)

	want := "migrate validate: metadata directory not found: " + filepath.Join(root, "metadata")
	if runErr == nil || runErr.Error() != want {
		t.Fatalf("run error = %v, want %q", runErr, want)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
}

// Catches validate passing a locale that import refuses because only its
// screenshots need it.
func TestMigrateValidateChecksScreenshotLocalesLikeImport(t *testing.T) {
	for _, tc := range []struct {
		name, deliverfile string
		emptyFolder       bool
		wantLocales       []string
	}{
		{name: "empty metadata folder", emptyFolder: true, wantLocales: []string{"en-US", "nl"}},
		{name: "screenshots only", wantLocales: []string{"en-US", "nl"}},
		{name: "screenshots skipped", emptyFolder: true, deliverfile: "skip_screenshots(true)\n", wantLocales: []string{"en-US"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := map[string]map[string]string{"en-US": {"description.txt": "English description"}}
			if tc.emptyFolder {
				metadata["nl"] = map[string]string{"description.txt": ""}
			}
			root := writeMigrateImportMetadata(t, metadata)
			writeFile(t, filepath.Join(root, "Deliverfile"), tc.deliverfile)
			screenshots := filepath.Join(root, "screenshots", "nl")
			if err := os.MkdirAll(screenshots, 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(screenshots, "iphone6.7_01.png"), string(pngBytes(t, 1290, 2796)))

			result := runMigrateValidate(t, root)
			_, _, importErr := runRootWithDeps(t, nil, "migrate", "import", "--fastlane-dir", root, "--app", "123456789", "--version-id", "version-1", "--dry-run")

			if result.Valid != (importErr == nil) || !slices.Equal(result.Locales, tc.wantLocales) {
				t.Fatalf("validate = %+v, import error = %v, want the same verdict on %v", result, importErr, tc.wantLocales)
			}
		})
	}
}

// Catches validate passing a screenshots folder that import cannot read.
func TestMigrateValidateRefusesAnUnreadableScreenshotsFolder(t *testing.T) {
	for _, test := range []struct{ folder, deliverfile, want string }{
		{folder: "screenshots/old--shots", want: "old--shots"},
		{folder: "screenshots/en-US", deliverfile: "screenshots_path(\"./missing\")\n", want: "missing"},
		{folder: "screenshots/en-US", deliverfile: "screenshots_path(\"./Deliverfile/shots\")\n", want: "Deliverfile/shots"},
	} {
		t.Run(test.want, func(t *testing.T) {
			root := writeMigrateImportMetadata(t, map[string]map[string]string{"en-US": {"description.txt": "English description"}})
			writeFile(t, filepath.Join(root, "Deliverfile"), test.deliverfile)
			if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(test.folder)), 0o755); err != nil {
				t.Fatal(err)
			}
			args := []string{"migrate", "validate", "--fastlane-dir", root, "--output", "json"}
			if _, stderr, err := runRootWithDeps(t, nil, args...); err == nil || !strings.Contains(filepath.ToSlash(err.Error()), test.want) || !strings.Contains(shared.JSONRecoveryHint(err), "--skip-screenshots") {
				t.Fatalf("validate error = %v, stderr = %q, want the folder refused with a way out", err, stderr)
			}
			if _, _, err := runRootWithDeps(t, nil, append(args, "--skip-screenshots")...); err != nil {
				t.Fatalf("validate --skip-screenshots error = %v", err)
			}
		})
	}
}
