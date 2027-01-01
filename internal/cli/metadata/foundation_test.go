package metadata

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestDecodeAppInfoLocalizationRejectsUnknownKeys(t *testing.T) {
	_, err := DecodeAppInfoLocalization([]byte(`{"name":"App Name","unknown":"x"}`))
	if err == nil {
		t.Fatal("expected unknown-key error")
	}
	if !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("expected unknown field error, got %v", err)
	}
}

func TestDecodeVersionLocalizationRejectsTrailingJSON(t *testing.T) {
	_, err := DecodeVersionLocalization([]byte(`{"description":"Hello"}{"description":"Again"}`))
	if err == nil {
		t.Fatal("expected trailing data error")
	}
	if !strings.Contains(err.Error(), "trailing data") {
		t.Fatalf("expected trailing data error, got %v", err)
	}
}

func TestEncodeVersionLocalizationDeterministicJSON(t *testing.T) {
	got, err := EncodeVersionLocalization(VersionLocalization{
		Description: " Desc ",
		Keywords:    " one,two ",
	})
	if err != nil {
		t.Fatalf("EncodeVersionLocalization() error: %v", err)
	}
	want := `{"description":"Desc","keywords":"one,two"}`
	if string(got) != want {
		t.Fatalf("expected %q, got %q", want, string(got))
	}
}

func TestEncodeAppInfoLocalizationDoesNotEscapeHTML(t *testing.T) {
	got, err := EncodeAppInfoLocalization(AppInfoLocalization{
		Name:             "App",
		PrivacyPolicyURL: "https://example.com/privacy?a=1&b=2",
	})
	if err != nil {
		t.Fatalf("EncodeAppInfoLocalization() error: %v", err)
	}
	want := `{"name":"App","privacyPolicyUrl":"https://example.com/privacy?a=1&b=2"}`
	if string(got) != want {
		t.Fatalf("expected %q, got %q", want, string(got))
	}
}

func TestEncodeVersionLocalizationDoesNotEscapeHTML(t *testing.T) {
	got, err := EncodeVersionLocalization(VersionLocalization{
		Description: "A & B",
		SupportURL:  "https://example.com/support?a=1&b=2",
	})
	if err != nil {
		t.Fatalf("EncodeVersionLocalization() error: %v", err)
	}
	want := `{"description":"A & B","supportUrl":"https://example.com/support?a=1&b=2"}`
	if string(got) != want {
		t.Fatalf("expected %q, got %q", want, string(got))
	}
}

func TestBuildWritePlansSortsPathsDeterministically(t *testing.T) {
	plans, err := BuildWritePlans(
		"/tmp/metadata",
		map[string]AppInfoLocalization{
			"ja":    {Name: "App JP"},
			"en-US": {Name: "App EN"},
		},
		map[string]map[string]VersionLocalization{
			"2.0.0": {
				"ja":    {Description: "D2 ja"},
				"en-US": {Description: "D2 en"},
			},
			"1.0.0": {
				"en-US": {Description: "D1 en"},
			},
		},
	)
	if err != nil {
		t.Fatalf("BuildWritePlans() error: %v", err)
	}
	if len(plans) != 5 {
		t.Fatalf("expected 5 plans, got %d", len(plans))
	}
	paths := make([]string, 0, len(plans))
	for _, plan := range plans {
		paths = append(paths, plan.Path)
	}
	sorted := append([]string(nil), paths...)
	slices.Sort(sorted)
	if !slices.Equal(paths, sorted) {
		t.Fatalf("expected deterministic sorted paths, got %v", paths)
	}
}

func TestLocalizationFilePathRejectsTraversal(t *testing.T) {
	_, err := AppInfoLocalizationFilePath("/tmp/metadata", "../en-US")
	if err == nil {
		t.Fatal("expected traversal error for locale")
	}

	_, err = VersionLocalizationFilePath("/tmp/metadata", "../1.0.0", "en-US")
	if err == nil {
		t.Fatal("expected traversal error for version")
	}
}

func TestApplyWritePlansRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	if err := os.WriteFile(target, []byte(`{"description":"target"}`), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}

	link := filepath.Join(dir, "en-US.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	err := applyWritePlansInRoot(dir, []WritePlan{
		{
			Path:     link,
			Contents: []byte(`{"name":"app"}`),
		},
	})
	if err == nil {
		t.Fatal("expected symlink write rejection")
	}
}

func TestReadVersionLocalizationFileRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	if err := os.WriteFile(target, []byte(`{"description":"target"}`), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}

	link := filepath.Join(dir, "en-US.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	_, err := ReadVersionLocalizationFile(link)
	if err == nil {
		t.Fatal("expected symlink read rejection")
	}
}

func TestValidateAppInfoLocalizationRequireName(t *testing.T) {
	issues := ValidateAppInfoLocalization(AppInfoLocalization{Subtitle: "Only subtitle"}, ValidationOptions{
		RequireName: true,
	})
	if len(issues) != 1 {
		t.Fatalf("expected 1 issue, got %d", len(issues))
	}
	if issues[0].Field != "name" {
		t.Fatalf("expected name issue, got %q", issues[0].Field)
	}
}

func TestValidateVersionLocalizationRequiresAtLeastOneField(t *testing.T) {
	issues := ValidateVersionLocalization(VersionLocalization{})
	if len(issues) != 1 {
		t.Fatalf("expected one issue, got %d", len(issues))
	}
	if issues[0].Field != "metadata" {
		t.Fatalf("expected metadata issue, got %q", issues[0].Field)
	}
}

func TestValidateLocaleCanonicalizesKnownLocale(t *testing.T) {
	got, err := validateLocale("EN-us")
	if err != nil {
		t.Fatalf("validateLocale() error: %v", err)
	}
	if got != "en-US" {
		t.Fatalf("expected en-US, got %q", got)
	}
}

func TestValidateLocaleCanonicalizesCommonAliases(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{input: "en_US", want: "en-US"},
		{input: "de", want: "de-DE"},
		{input: "english-us", want: "en-US"},
		{input: "czech-cs", want: "cs"},
		{input: "bangla", want: "bn-BD"},
		{input: "Gujarati", want: "gu-IN"},
		{input: "slovenian", want: "sl-SI"},
		{input: "zh_TW", want: "zh-Hant"},
	}

	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			got, err := validateLocale(test.input)
			if err != nil {
				t.Fatalf("validateLocale() error: %v", err)
			}
			if got != test.want {
				t.Fatalf("expected %q, got %q", test.want, got)
			}
		})
	}
}

func TestValidateLocaleRejectsAmbiguousLanguageWithSuggestions(t *testing.T) {
	_, err := validateLocale("english")
	if err == nil {
		t.Fatal("expected ambiguous locale error")
	}
	for _, want := range []string{`ambiguous locale "english"`, "en-AU", "en-CA", "en-GB", "en-US"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("expected error to contain %q, got %v", want, err)
		}
	}
}

func TestValidateLocaleRejectsUnsupportedLocale(t *testing.T) {
	_, err := validateLocale("en-ZZ")
	if err == nil {
		t.Fatal("expected unsupported locale error")
	}
	for _, want := range []string{`unsupported locale "en-ZZ"`, "use one of", "en-AU", "en-US"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("expected error to contain %q, got %v", want, err)
		}
	}
}

func TestApplyWritePlansInRootRejectsSymlinkedSubdir(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	if err := os.Symlink(outsideDir, filepath.Join(rootDir, versionDirName)); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	err := applyWritePlansInRoot(rootDir, []WritePlan{
		{
			Path:     filepath.Join(rootDir, appInfoDirName, "en-US.json"),
			Contents: []byte(`{"name":"app"}`),
		},
		{
			Path:     filepath.Join(rootDir, versionDirName, "1.0", "en-US.json"),
			Contents: []byte(`{"description":"app"}`),
		},
	})
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink error for symlinked version subdir, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(outsideDir, "1.0", "en-US.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected no write outside rootDir, stat err = %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(rootDir, appInfoDirName, "en-US.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected no partial write before the refusal, stat err = %v", statErr)
	}
}

func TestApplyWritePlansInRootWritesThroughInternalSymlinkedVersionDir(t *testing.T) {
	rootDir := t.TempDir()
	sharedDir := filepath.Join(rootDir, versionDirName, "1.9.0")
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error: %v", err)
	}
	if err := os.Symlink("1.9.0", filepath.Join(rootDir, versionDirName, "2.0.0")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	err := applyWritePlansInRoot(rootDir, []WritePlan{
		{
			Path:     filepath.Join(rootDir, versionDirName, "2.0.0", "en-US.json"),
			Contents: []byte(`{"description":"shared"}`),
		},
	})
	if err != nil {
		t.Fatalf("applyWritePlansInRoot() error: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(sharedDir, "en-US.json"))
	if err != nil || string(data) != `{"description":"shared"}` {
		t.Fatalf("expected write through internal symlink, data=%q err=%v", data, err)
	}
}

// Pulled review information holds contact details, so a file that its owner
// made private must not become readable for other users.
func TestApplyWritePlansInRootKeepsPrivateFilePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not store these permissions")
	}
	rootDir := t.TempDir()
	path := filepath.Join(rootDir, "review-information.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	pull := func(contents string) {
		t.Helper()
		if err := applyWritePlansInRoot(rootDir, []WritePlan{{Path: path, Contents: []byte(contents)}}); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 || info.Size() != int64(len(contents)) {
			t.Fatalf("mode %v, size %d; want %s with mode 0600", info.Mode().Perm(), info.Size(), contents)
		}
	}
	pull(`{"contactPhone":"1"}`)

	// A hard-linked file could always be pulled over.
	if err := os.Link(path, filepath.Join(rootDir, "linked.json")); err != nil {
		t.Skipf("hard links are unavailable: %v", err)
	}
	pull(`{"contactPhone":"12"}`)
}

func TestWriteFileInRootWritesThroughInternalSymlinkedReportsDir(t *testing.T) {
	rootDir := t.TempDir()
	archiveDir := filepath.Join(rootDir, "archive", "reports")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error: %v", err)
	}
	if err := os.Symlink(filepath.Join("archive", "reports"), filepath.Join(rootDir, "reports")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	if err := writeFileInRoot(rootDir, filepath.Join("reports", "side-data.json"), []byte(`{}`)); err != nil {
		t.Fatalf("writeFileInRoot() error: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(archiveDir, "side-data.json")); err != nil || string(data) != `{}` {
		t.Fatalf("expected write through internal symlink, data=%q err=%v", data, err)
	}
}

func TestMetadataFailureArtifactsStayInTheWorkingDirectory(t *testing.T) {
	writers := map[string]func() (string, error){
		"push": func() (string, error) {
			return writeMetadataPushFailureArtifact(metadataTestDeps(), PushPlanResult{}, "push")
		},
		"keywords apply": func() (string, error) {
			return writeMetadataKeywordsApplyFailureArtifact(metadataTestDeps(), MetadataKeywordsPlanResult{}, "")
		},
	}
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			outside := t.TempDir()
			if err := os.Symlink(outside, ".asc"); err != nil {
				t.Skipf("symlink unsupported: %v", err)
			}
			path, err := write()
			entries, readErr := os.ReadDir(outside)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if err == nil || len(entries) != 0 {
				t.Fatalf("wrote %q with error %v and left %d entries behind a symlink that leaves the working directory", path, err, len(entries))
			}
		})
	}
}
