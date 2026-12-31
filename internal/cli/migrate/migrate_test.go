package migrate

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc/types"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

func migrateTestDeps() *shared.Deps {
	return &shared.Deps{
		IO:             &shared.IO{In: strings.NewReader(""), Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}},
		Now:            time.Now,
		Timeout:        shared.ContextWithTimeout,
		UploadTimeout:  shared.ContextWithUploadTimeout,
		ResolveTimeout: shared.ResolveTimeoutSetting,
		After:          time.After,
		Getwd:          os.Getwd,
	}
}

func TestMigrateCommandExamplesUseVersionIDFlag(t *testing.T) {
	help := NewMigrateCommand(migrateTestDeps()).LongHelp
	if strings.Contains(help, `migrate import --app "APP_ID" --version "VERSION_ID"`) {
		t.Fatalf("migrate help still documents unsupported --version for import:\n%s", help)
	}
	if strings.Contains(help, `migrate export --app "APP_ID" --version "VERSION_ID"`) {
		t.Fatalf("migrate help still documents unsupported --version for export:\n%s", help)
	}
	for _, want := range []string{
		`migrate import --app "APP_ID" --version-id "VERSION_ID"`,
		`migrate export --app "APP_ID" --version-id "VERSION_ID"`,
	} {
		if !strings.Contains(help, want) {
			t.Fatalf("migrate help = %q, want example containing %q", help, want)
		}
	}
}

func TestMigrateImportExposesExplicitPathTrustFlags(t *testing.T) {
	flags := newMigrateImportCommand(migrateTestDeps()).FlagSet
	for _, name := range []string{
		"allow-external-metadata",
		"allow-external-screenshots",
		"allow-symlinked-deliverfile",
	} {
		if flags.Lookup(name) == nil {
			t.Fatalf("migrate import flag --%s is missing", name)
		}
	}
	if newMigrateValidateCommand(migrateTestDeps()).FlagSet.Lookup("allow-external-metadata") == nil {
		t.Fatal("migrate validate flag --allow-external-metadata is missing")
	}
}

func TestReadMetadataFile_FileExists(t *testing.T) {
	// Create a temp file
	dir := t.TempDir()
	path := filepath.Join(dir, "test.txt")
	if err := os.WriteFile(path, []byte("hello world\n"), 0o644); err != nil {
		t.Fatalf("failed to create temp file: %v", err)
	}

	got, err := readMetadataFile(mustMigrateRoot(t, dir), "test.txt")
	if err != nil {
		t.Fatalf("readMetadataFile() error: %v", err)
	}
	if got != "hello world" {
		t.Errorf("expected 'hello world', got %q", got)
	}
}

func TestReadMetadataFile_FileDoesNotExist(t *testing.T) {
	got, err := readMetadataFile(mustMigrateRoot(t, t.TempDir()), "missing/file.txt")
	if err != nil {
		t.Fatalf("readMetadataFile() error: %v", err)
	}
	if got != "" {
		t.Errorf("expected empty string, got %q", got)
	}
}

func TestReadMetadataFile_TrimsWhitespace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.txt")
	if err := os.WriteFile(path, []byte("  trimmed  \n\n"), 0o644); err != nil {
		t.Fatalf("failed to create temp file: %v", err)
	}

	got, err := readMetadataFile(mustMigrateRoot(t, dir), "test.txt")
	if err != nil {
		t.Fatalf("readMetadataFile() error: %v", err)
	}
	if got != "trimmed" {
		t.Errorf("expected 'trimmed', got %q", got)
	}
}

func TestWriteAndCount_EmptyContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.txt")

	count, err := writeAndCount(mustMigrateRoot(t, dir), "test.txt", "")
	if err != nil {
		t.Fatalf("writeAndCount() error: %v", err)
	}
	if count != 0 {
		t.Errorf("expected 0, got %d", count)
	}

	// File should not exist
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("expected file to not exist")
	}
}

func TestWriteAndCount_EmptyContentRemovesExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.txt")
	if err := os.WriteFile(path, []byte("obsolete\n"), 0o644); err != nil {
		t.Fatalf("write stale file: %v", err)
	}

	count, err := writeAndCount(mustMigrateRoot(t, dir), "test.txt", "")
	if err != nil {
		t.Fatalf("writeAndCount() error: %v", err)
	}
	if count != 0 {
		t.Fatalf("writeAndCount() = %d, want 0", count)
	}
	if runtime.GOOS == "windows" {
		if got, err := os.ReadFile(path); err != nil {
			t.Fatalf("read stale file: %v", err)
		} else if string(got) != "obsolete\n" {
			t.Fatalf("stale file = %q, want unchanged", got)
		}
		return
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stale file still exists, stat error = %v", err)
	}
}

func TestWriteAndCount_WritesContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.txt")

	count, err := writeAndCount(mustMigrateRoot(t, dir), "test.txt", "content")
	if err != nil {
		t.Fatalf("writeAndCount() error: %v", err)
	}
	if count != 1 {
		t.Errorf("expected 1, got %d", count)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read file: %v", err)
	}

	if string(data) != "content\n" {
		t.Errorf("expected 'content\\n', got %q", string(data))
	}
}

func TestWriteAndCountPreservesExistingFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not reported faithfully on Windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "description.txt")
	if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
		t.Fatalf("failed to create file: %v", err)
	}

	count, err := writeAndCount(mustMigrateRoot(t, dir), "description.txt", "new")
	if err != nil {
		t.Fatalf("writeAndCount() error: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1, got %d", count)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("Lstat() error: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want preserved 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	if string(data) != "new\n" {
		t.Fatalf("content = %q, want %q", data, "new\n")
	}
}

func mustMigrateRoot(t *testing.T, dir string) rootfs.Root {
	t.Helper()
	root, err := rootfs.New(dir)
	if err != nil {
		t.Fatalf("rootfs.New(%q) error: %v", dir, err)
	}
	return root
}

func TestCountNonEmptyFields_AllEmpty(t *testing.T) {
	loc := FastlaneLocalization{Locale: "en-US"}
	count := countNonEmptyFields(loc)
	if count != 0 {
		t.Errorf("expected 0, got %d", count)
	}
}

func TestCountNonEmptyFields_AllFilled(t *testing.T) {
	loc := FastlaneLocalization{
		Locale:          "en-US",
		Description:     "desc",
		Keywords:        "key1, key2",
		WhatsNew:        "new stuff",
		PromotionalText: "promo",
		SupportURL:      "https://support.example.com",
		MarketingURL:    "https://marketing.example.com",
	}
	count := countNonEmptyFields(loc)
	if count != 6 {
		t.Errorf("expected 6, got %d", count)
	}
}

func TestCountNonEmptyFields_Partial(t *testing.T) {
	loc := FastlaneLocalization{
		Locale:      "en-US",
		Description: "desc",
		Keywords:    "key1, key2",
		WhatsNew:    "new stuff",
	}
	count := countNonEmptyFields(loc)
	if count != 3 {
		t.Errorf("expected 3, got %d", count)
	}
}

func TestReadFastlaneMetadata_ValidStructure(t *testing.T) {
	// Create a temp fastlane structure
	dir := t.TempDir()

	// Create en-US locale
	enDir := filepath.Join(dir, "en-US")
	if err := os.MkdirAll(enDir, 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(enDir, "description.txt"), []byte("English description"), 0o644); err != nil {
		t.Fatalf("failed to write description: %v", err)
	}
	if err := os.WriteFile(filepath.Join(enDir, "keywords.txt"), []byte("app, mobile, utility"), 0o644); err != nil {
		t.Fatalf("failed to write keywords: %v", err)
	}
	if err := os.WriteFile(filepath.Join(enDir, "release_notes.txt"), []byte("Bug fixes"), 0o644); err != nil {
		t.Fatalf("failed to write release notes: %v", err)
	}

	// Create de-DE locale
	deDir := filepath.Join(dir, "de-DE")
	if err := os.MkdirAll(deDir, 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(deDir, "description.txt"), []byte("German description"), 0o644); err != nil {
		t.Fatalf("failed to write localized description: %v", err)
	}

	locs, err := readFastlaneMetadata(migrateTestDeps(), dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(locs) != 2 {
		t.Errorf("expected 2 localizations, got %d", len(locs))
	}

	// Check content (order may vary)
	for _, loc := range locs {
		switch loc.Locale {
		case "en-US":
			if loc.Description != "English description" {
				t.Errorf("expected 'English description', got %q", loc.Description)
			}
			if loc.Keywords != "app, mobile, utility" {
				t.Errorf("expected 'app, mobile, utility', got %q", loc.Keywords)
			}
			if loc.WhatsNew != "Bug fixes" {
				t.Errorf("expected 'Bug fixes', got %q", loc.WhatsNew)
			}
		case "de-DE":
			if loc.Description != "German description" {
				t.Errorf("expected 'German description', got %q", loc.Description)
			}
		default:
			t.Errorf("unexpected locale: %s", loc.Locale)
		}
	}
}

func TestReadFastlaneMetadata_SkipsSpecialDirectories(t *testing.T) {
	dir := t.TempDir()

	// Create review_information directory (should be skipped)
	reviewDir := filepath.Join(dir, "review_information")
	if err := os.MkdirAll(reviewDir, 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(reviewDir, "description.txt"), []byte("Should be skipped"), 0o644); err != nil {
		t.Fatalf("failed to write review description: %v", err)
	}

	// The default directory is not a locale; its files fill fields a locale leaves empty.
	defaultDir := filepath.Join(dir, "default")
	if err := os.MkdirAll(defaultDir, 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	for name, content := range map[string]string{
		"description.txt": "Default description",
		"keywords.txt":    "default,keywords",
		"name.txt":        "Default Name",
	} {
		if err := os.WriteFile(filepath.Join(defaultDir, name), []byte(content), 0o644); err != nil {
			t.Fatalf("failed to write default %s: %v", name, err)
		}
	}

	// Create en-US locale (should be included)
	enDir := filepath.Join(dir, "en-US")
	if err := os.MkdirAll(enDir, 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(enDir, "description.txt"), []byte("English description"), 0o644); err != nil {
		t.Fatalf("failed to write locale description: %v", err)
	}

	// A locale holding only App Clip files must not gain store metadata from the default directory.
	if err := os.MkdirAll(filepath.Join(dir, "fr-FR", "app_clip"), 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}

	// A locale with App Clip files and its own store metadata still receives the defaults.
	if err := os.MkdirAll(filepath.Join(dir, "de-DE", "app_clip"), 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "de-DE", "name.txt"), []byte("German Name"), 0o644); err != nil {
		t.Fatalf("failed to write locale name: %v", err)
	}

	locs, err := readFastlaneMetadata(migrateTestDeps(), dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	sort.Slice(locs, func(i, j int) bool { return locs[i].Locale < locs[j].Locale })

	if len(locs) != 2 || locs[0].Locale != "de-DE" || locs[0].Description != "Default description" {
		t.Fatalf("expected de-DE with the default description and en-US, got %#v", locs)
	}
	locs = locs[1:]

	if locs[0].Locale != "en-US" {
		t.Errorf("expected locale 'en-US', got %q", locs[0].Locale)
	}
	if locs[0].Description != "English description" {
		t.Errorf("expected the locale's own description to win, got %q", locs[0].Description)
	}
	if locs[0].Keywords != "default,keywords" {
		t.Errorf("expected keywords from the default directory, got %q", locs[0].Keywords)
	}
	if got, want := versionLocalizationFiles(locs[0]), []string{"description.txt", "../default/keywords.txt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("versionLocalizationFiles() = %#v, want %#v", got, want)
	}

	appInfo, err := readFastlaneAppInfoMetadata(migrateTestDeps(), dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	sort.Slice(appInfo, func(i, j int) bool { return appInfo[i].Locale < appInfo[j].Locale })
	if len(appInfo) != 2 || appInfo[0].Name != "German Name" || appInfo[1].Locale != "en-US" || appInfo[1].Name != "Default Name" {
		t.Fatalf("expected de-DE with its own name and en-US with the default name, got %#v", appInfo)
	}
	if got, want := appInfoLocalizationFiles(appInfo[1]), []string{"../default/name.txt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("appInfoLocalizationFiles() = %#v, want %#v", got, want)
	}
}

func TestScanMetadataLocaleDirsReportsUnusedDefaultDirectory(t *testing.T) {
	dir := t.TempDir()
	defaultDir := filepath.Join(dir, "default")
	if err := os.MkdirAll(defaultDir, 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(defaultDir, "description.txt"), []byte("Default description"), 0o644); err != nil {
		t.Fatalf("failed to write default description: %v", err)
	}

	_, skipped, err := scanFastlaneMetadataLocaleDirs(migrateTestDeps(), dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []SkippedItem{{Path: defaultDir, Reason: "default metadata not applied: no locale directories to fill"}}
	if !reflect.DeepEqual(skipped, want) {
		t.Fatalf("skipped = %#v, want %#v", skipped, want)
	}
}

func TestReadFastlaneMetadata_SkipsFiles(t *testing.T) {
	dir := t.TempDir()

	// Create a file (should be skipped)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("This is a file"), 0o644); err != nil {
		t.Fatalf("failed to write README: %v", err)
	}

	// Create en-US locale
	enDir := filepath.Join(dir, "en-US")
	if err := os.MkdirAll(enDir, 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(enDir, "description.txt"), []byte("English description"), 0o644); err != nil {
		t.Fatalf("failed to write locale description: %v", err)
	}

	locs, err := readFastlaneMetadata(migrateTestDeps(), dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(locs) != 1 {
		t.Errorf("expected 1 localization (file skipped), got %d", len(locs))
	}
}

func TestPrintMigrateOutput_RejectsPrettyForTable(t *testing.T) {
	err := printMigrateOutput(migrateTestDeps(), &MigrateImportResult{}, "table", true)
	if err == nil || !strings.Contains(err.Error(), "--pretty is only valid with JSON output") {
		t.Fatalf("expected pretty validation error, got %v", err)
	}
}

func TestPrintMigrateOutput_UnsupportedFormat(t *testing.T) {
	err := printMigrateOutput(migrateTestDeps(), &MigrateImportResult{}, "yaml", false)
	if err == nil || !strings.Contains(err.Error(), `(got "yaml")`) {
		t.Fatalf("expected unsupported format error, got %v", err)
	}
}

func TestPrintMigrateOutput_UnknownTypeTableUnsupported(t *testing.T) {
	err := printMigrateOutput(migrateTestDeps(), struct{}{}, "table", false)
	if err == nil || !strings.Contains(err.Error(), "unsupported format: table") {
		t.Fatalf("expected unsupported format for table, got %v", err)
	}
}

func TestPrintMigrateOutput_UnknownTypeJSONFallsBack(t *testing.T) {
	if err := printMigrateOutput(migrateTestDeps(), struct {
		OK bool `json:"ok"`
	}{OK: true}, "json", false); err != nil {
		t.Fatalf("expected JSON fallback to succeed, got %v", err)
	}
}

func TestValidateAppInfoLocalization_UsesSharedLimits(t *testing.T) {
	loc := AppInfoFastlaneLocalization{
		Locale: "en-US",
		Name:   strings.Repeat("n", validation.LimitName+1),
	}

	issues := validateAppInfoLocalization(loc)
	if len(issues) == 0 {
		t.Fatalf("expected issues, got none")
	}

	found := false
	for _, issue := range issues {
		if issue.Field == "name" {
			found = true
			if issue.Limit != validation.LimitName {
				t.Fatalf("expected limit %d, got %d", validation.LimitName, issue.Limit)
			}
		}
	}
	if !found {
		t.Fatalf("expected name issue")
	}
}

func TestSelectBestAppInfoID_PrefersPrepareForSubmission(t *testing.T) {
	appInfos := &asc.AppInfosResponse{
		Data: []types.Resource[asc.AppInfoAttributes]{
			{
				ID: "ready",
				Attributes: asc.AppInfoAttributes{
					"state":         "READY_FOR_DISTRIBUTION",
					"appStoreState": "READY_FOR_SALE",
				},
			},
			{
				ID: "prep",
				Attributes: asc.AppInfoAttributes{
					"state":         "PREPARE_FOR_SUBMISSION",
					"appStoreState": "PREPARE_FOR_SUBMISSION",
				},
			},
		},
	}

	if got := shared.SelectBestAppInfoID(appInfos); got != "prep" {
		t.Fatalf("expected appInfoID %q, got %q", "prep", got)
	}
}

func TestSelectBestAppInfoID_FallsBackToNonReadyForSale(t *testing.T) {
	appInfos := &asc.AppInfosResponse{
		Data: []types.Resource[asc.AppInfoAttributes]{
			{
				ID: "ready",
				Attributes: asc.AppInfoAttributes{
					"appStoreState": "READY_FOR_SALE",
				},
			},
			{
				ID: "not-ready",
				Attributes: asc.AppInfoAttributes{
					"appStoreState": "DEVELOPER_REMOVED_FROM_SALE",
				},
			},
		},
	}

	if got := shared.SelectBestAppInfoID(appInfos); got != "not-ready" {
		t.Fatalf("expected appInfoID %q, got %q", "not-ready", got)
	}
}

// Catches an export or import that reads the text of an already replaced record.
func TestSelectBestAppInfoID_PrefersLiveOverReplaced(t *testing.T) {
	appInfos := &asc.AppInfosResponse{Data: []asc.Resource[asc.AppInfoAttributes]{
		{ID: "replaced", Attributes: asc.AppInfoAttributes{"state": "REPLACED_WITH_NEW_INFO"}},
		{ID: "live", Attributes: asc.AppInfoAttributes{"state": "READY_FOR_DISTRIBUTION"}},
	}}
	if got := shared.SelectBestAppInfoID(appInfos); got != "live" {
		t.Fatalf("expected the live app info, got %q", got)
	}
}

func TestSelectBestAppInfoID_EmptyInput(t *testing.T) {
	if got := shared.SelectBestAppInfoID(nil); got != "" {
		t.Fatalf("expected empty appInfoID for nil input, got %q", got)
	}

	if got := shared.SelectBestAppInfoID(&asc.AppInfosResponse{}); got != "" {
		t.Fatalf("expected empty appInfoID for empty input, got %q", got)
	}
}

func TestSelectBestAppInfoID_UsesStateWhenAppStoreStateMissing(t *testing.T) {
	appInfos := &asc.AppInfosResponse{
		Data: []types.Resource[asc.AppInfoAttributes]{
			{
				ID: "live",
				Attributes: asc.AppInfoAttributes{
					"state": "READY_FOR_DISTRIBUTION",
				},
			},
			{
				ID: "editable",
				Attributes: asc.AppInfoAttributes{
					"state": "IN_REVIEW",
				},
			},
		},
	}

	if got := shared.SelectBestAppInfoID(appInfos); got != "editable" {
		t.Fatalf("expected appInfoID %q, got %q", "editable", got)
	}
}

func TestReadFastlaneMetadata_EmptyDirectory(t *testing.T) {
	dir := t.TempDir()

	locs, err := readFastlaneMetadata(migrateTestDeps(), dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(locs) != 0 {
		t.Errorf("expected 0 localizations, got %d", len(locs))
	}
}

func TestValidateVersionLocalization_NoIssues(t *testing.T) {
	loc := FastlaneLocalization{
		Locale:          "en-US",
		Description:     "A valid description",
		Keywords:        "app, utility",
		WhatsNew:        "Bug fixes",
		PromotionalText: "Download now!",
	}

	issues := validateVersionLocalization(loc)
	// Should only have no errors (might have empty field warnings filtered)
	for _, issue := range issues {
		if issue.Severity == "error" {
			t.Errorf("unexpected error: %s - %s", issue.Field, issue.Message)
		}
	}
}

func TestValidateVersionLocalization_DescriptionTooLong(t *testing.T) {
	// Create a description that exceeds 4000 characters
	longDesc := make([]byte, 4001)
	for i := range longDesc {
		longDesc[i] = 'a'
	}

	loc := FastlaneLocalization{
		Locale:      "en-US",
		Description: string(longDesc),
	}

	issues := validateVersionLocalization(loc)
	foundError := false
	for _, issue := range issues {
		if issue.Field == "description" && issue.Severity == "error" {
			foundError = true
			if issue.Length != 4001 {
				t.Errorf("expected length 4001, got %d", issue.Length)
			}
			if issue.Limit != 4000 {
				t.Errorf("expected limit 4000, got %d", issue.Limit)
			}
		}
	}
	if !foundError {
		t.Error("expected error for description exceeding limit")
	}
}

func TestValidateVersionLocalization_KeywordsTooLong(t *testing.T) {
	loc := FastlaneLocalization{
		Locale:      "en-US",
		Description: "Valid description",
		Keywords:    strings.Repeat("語", 101),
	}

	issues := validateVersionLocalization(loc)
	foundError := false
	for _, issue := range issues {
		if issue.Field == "keywords" && issue.Severity == "error" {
			foundError = true
			if issue.Message != "exceeds 100-character limit" {
				t.Fatalf("expected character-limit message, got %q", issue.Message)
			}
			if issue.Length != 101 {
				t.Fatalf("expected keyword length 101, got %d", issue.Length)
			}
			if issue.Limit != validation.LimitKeywords {
				t.Fatalf("expected limit %d, got %d", validation.LimitKeywords, issue.Limit)
			}
		}
	}
	if !foundError {
		t.Error("expected error for keywords exceeding limit")
	}
}

func TestValidateVersionLocalization_PromotionalTextTooLong(t *testing.T) {
	// Create promotional text that exceeds 170 characters
	longPromo := make([]byte, 171)
	for i := range longPromo {
		longPromo[i] = 'p'
	}

	loc := FastlaneLocalization{
		Locale:          "en-US",
		Description:     "Valid description",
		PromotionalText: string(longPromo),
	}

	issues := validateVersionLocalization(loc)
	foundError := false
	for _, issue := range issues {
		if issue.Field == "promotionalText" && issue.Severity == "error" {
			foundError = true
		}
	}
	if !foundError {
		t.Error("expected error for promotional text exceeding limit")
	}
}

func TestValidateVersionLocalization_EmptyDescriptionWarning(t *testing.T) {
	loc := FastlaneLocalization{
		Locale:   "en-US",
		Keywords: "app, utility",
	}

	issues := validateVersionLocalization(loc)
	foundWarning := false
	for _, issue := range issues {
		if issue.Field == "description" && issue.Severity == "warning" {
			foundWarning = true
		}
	}
	if !foundWarning {
		t.Error("expected warning for empty description")
	}
}

func TestValidateAppInfoLocalization_NoIssues(t *testing.T) {
	loc := AppInfoFastlaneLocalization{
		Locale:   "en-US",
		Name:     "My App",
		Subtitle: "A great app",
	}

	issues := validateAppInfoLocalization(loc)
	if len(issues) != 0 {
		t.Errorf("expected no issues, got %d", len(issues))
	}
}

func TestValidateAppInfoLocalization_NameTooLong(t *testing.T) {
	loc := AppInfoFastlaneLocalization{
		Locale: "en-US",
		Name:   "This name is way too long for the App Store limit of 30 characters",
	}

	issues := validateAppInfoLocalization(loc)
	foundError := false
	for _, issue := range issues {
		if issue.Field == "name" && issue.Severity == "error" {
			foundError = true
			if issue.Limit != 30 {
				t.Errorf("expected limit 30, got %d", issue.Limit)
			}
		}
	}
	if !foundError {
		t.Error("expected error for name exceeding limit")
	}
}

func TestValidateAppInfoLocalization_SubtitleTooLong(t *testing.T) {
	loc := AppInfoFastlaneLocalization{
		Locale:   "en-US",
		Name:     "My App",
		Subtitle: "This subtitle is way too long for the App Store limit",
	}

	issues := validateAppInfoLocalization(loc)
	foundError := false
	for _, issue := range issues {
		if issue.Field == "subtitle" && issue.Severity == "error" {
			foundError = true
		}
	}
	if !foundError {
		t.Error("expected error for subtitle exceeding limit")
	}
}

func TestValidateVersionLocalization_UsesRuneCount(t *testing.T) {
	loc := FastlaneLocalization{
		Locale:      "en-US",
		Description: strings.Repeat("😀", 2000), // 2000 runes, exceeds byte limit but not rune limit
	}

	issues := validateVersionLocalization(loc)
	for _, issue := range issues {
		if issue.Field == "description" && issue.Severity == "error" {
			t.Fatalf("expected no description length error for 2000 runes, got %+v", issue)
		}
	}
}

func TestValidateAppInfoLocalization_UsesRuneCount(t *testing.T) {
	loc := AppInfoFastlaneLocalization{
		Locale:   "en-US",
		Name:     strings.Repeat("😀", 30),
		Subtitle: strings.Repeat("😀", 30),
	}

	issues := validateAppInfoLocalization(loc)
	for _, issue := range issues {
		if issue.Severity == "error" {
			t.Fatalf("expected no rune-count errors at exact limits, got %+v", issue)
		}
	}
}

func TestReadFastlaneMetadata_SkipsNonLocaleDirectories(t *testing.T) {
	dir := t.TempDir()

	// Create non-locale directories that should be skipped
	for _, name := range []string{"trade_representative_contact_information", "apple_tv_privacy_policy"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatalf("failed to create dir %s: %v", name, err)
		}
	}

	// Create a valid locale directory
	enDir := filepath.Join(dir, "en-US")
	if err := os.MkdirAll(enDir, 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(enDir, "description.txt"), []byte("English description"), 0o644); err != nil {
		t.Fatalf("failed to write file: %v", err)
	}

	locs, err := readFastlaneMetadata(migrateTestDeps(), dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(locs) != 1 {
		t.Errorf("expected 1 localization (non-locale dirs skipped), got %d", len(locs))
	}
	if locs[0].Locale != "en-US" {
		t.Errorf("expected locale 'en-US', got %q", locs[0].Locale)
	}
}

func TestReadFastlaneAppInfoMetadata_SkipsNonLocaleDirectories(t *testing.T) {
	dir := t.TempDir()

	// Create non-locale directories that should be skipped
	for _, name := range []string{"trade_representative_contact_information", "review_information"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatalf("failed to create dir %s: %v", name, err)
		}
	}

	// Create a valid locale directory with content
	enDir := filepath.Join(dir, "en-US")
	if err := os.MkdirAll(enDir, 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(enDir, "name.txt"), []byte("My App"), 0o644); err != nil {
		t.Fatalf("failed to write file: %v", err)
	}

	locs, err := readFastlaneAppInfoMetadata(migrateTestDeps(), dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(locs) != 1 {
		t.Errorf("expected 1 localization (non-locale dirs skipped), got %d", len(locs))
	}
	if locs[0].Locale != "en-US" {
		t.Errorf("expected locale 'en-US', got %q", locs[0].Locale)
	}
}

func readFastlaneMetadata(d *shared.Deps, metadataDir string) ([]FastlaneLocalization, error) {
	localeDirs, _, err := scanFastlaneMetadataLocaleDirs(d, metadataDir)
	if err != nil {
		return nil, err
	}
	return readFastlaneMetadataFromLocaleDirs(d, metadataDir, localeDirs)
}

func readFastlaneAppInfoMetadata(d *shared.Deps, metadataDir string) ([]AppInfoFastlaneLocalization, error) {
	localeDirs, _, err := scanFastlaneMetadataLocaleDirs(d, metadataDir)
	if err != nil {
		return nil, err
	}
	return readFastlaneAppInfoMetadataFromLocaleDirs(d, metadataDir, localeDirs)
}
