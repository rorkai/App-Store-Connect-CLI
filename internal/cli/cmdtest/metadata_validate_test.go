package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestMetadataValidateRequiresDir(t *testing.T) {
	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"metadata", "validate"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if errors.Is(runErr, flag.ErrHelp) || !shared.IsReportedUsageError(runErr) {
		t.Fatalf("expected reported usage error without ErrHelp, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "Error: --dir is required\n" {
		t.Fatalf("stderr = %q, want concise missing-dir error", stderr)
	}
	diagnostic, ok := shared.DiagnosticFromError(runErr)
	if !ok || diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != "--dir" {
		t.Fatalf("diagnostic = %+v, found=%t", diagnostic, ok)
	}
}

func TestMetadataValidateRejectsUnknownSchemaKeys(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		body     string
		wantLine string
	}{
		{
			name:     "version field in an app-info file",
			file:     "app-info/en-US.json",
			body:     `{"name":"App","description":"An app"}`,
			wantLine: `unknown field "description"; it is a version localization field: move it to version/<version>/<locale>.json`,
		},
		{
			name:     "app-info field in a version file",
			file:     "version/1.0/en-US.json",
			body:     `{"description":"An app","subtitle":"Short"}`,
			wantLine: `unknown field "subtitle"; it is an app-info localization field: move it to app-info/<locale>.json`,
		},
		{
			name:     "copyright in a version file",
			file:     "version/1.0/en-US.json",
			body:     `{"description":"An app","copyright":"2026 Example"}`,
			wantLine: "unknown field \"copyright\"; copyright is not a localization field: remove it and set it with `asc versions update --version-id VERSION_ID --copyright \"TEXT\"`",
		},
		{
			name:     "locale key",
			file:     "app-info/en-US.json",
			body:     `{"name":"App","locale":"en-US"}`,
			wantLine: `unknown field "locale"; the file name sets the locale: remove this key`,
		},
		{
			name:     "unrelated key",
			file:     "app-info/en-US.json",
			body:     `{"name":"App","unknown":"x"}`,
			wantLine: `unknown field "unknown"; app-info localization fields: name, subtitle, privacyPolicyUrl, privacyChoicesUrl, privacyPolicyText`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, filepath.FromSlash(test.file))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.WriteFile(path, []byte(test.body), 0o644); err != nil {
				t.Fatalf("write file: %v", err)
			}

			stdout, stderr, runErr := runRootWithDeps(t, nil, "metadata", "validate", "--dir", dir)

			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected ErrHelp, got %v", runErr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			firstLine, _, _ := strings.Cut(stderr, "\n")
			if want := "Error: invalid metadata schema in " + path + ": json: " + test.wantLine; firstLine != want {
				t.Fatalf("stderr first line = %q, want %q", firstLine, want)
			}
		})
	}
}

func TestMetadataValidateReportsMissingRequiredFields(t *testing.T) {
	dir := t.TempDir()
	appInfoDir := filepath.Join(dir, "app-info")
	if err := os.MkdirAll(appInfoDir, 0o755); err != nil {
		t.Fatalf("mkdir app-info: %v", err)
	}
	if err := os.WriteFile(filepath.Join(appInfoDir, "en-US.json"), []byte(`{"subtitle":"Only subtitle"}`), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"metadata", "validate", "--dir", dir}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected validation error")
	}
	if _, ok := errors.AsType[ReportedError](runErr); !ok {
		t.Fatalf("expected ReportedError, got %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload struct {
		Valid      bool `json:"valid"`
		ErrorCount int  `json:"errorCount"`
		Issues     []struct {
			Field string `json:"field"`
		} `json:"issues"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%q", err, stdout)
	}
	if payload.Valid {
		t.Fatalf("expected invalid report, got valid=%v", payload.Valid)
	}
	if payload.ErrorCount == 0 {
		t.Fatalf("expected errors in report, got %+v", payload)
	}
	foundNameIssue := false
	for _, issue := range payload.Issues {
		if issue.Field == "name" {
			foundNameIssue = true
			break
		}
	}
	if !foundNameIssue {
		t.Fatalf("expected name issue, got %+v", payload.Issues)
	}
}

func TestMetadataValidateRejectsEmptyTemplateKeys(t *testing.T) {
	dir := t.TempDir()
	appInfoDir := filepath.Join(dir, "app-info")
	versionDir := filepath.Join(dir, "version", "1.2.3")
	if err := os.MkdirAll(appInfoDir, 0o755); err != nil {
		t.Fatalf("mkdir app-info: %v", err)
	}
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("mkdir version dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(appInfoDir, "en-US.json"), []byte(`{"name":"App","subtitle":""}`), 0o644); err != nil {
		t.Fatalf("write app-info file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, "en-US.json"), []byte(`{"description":"Description","keywords":""}`), 0o644); err != nil {
		t.Fatalf("write version file: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"metadata", "validate", "--dir", dir}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected validation error")
	}
	if _, ok := errors.AsType[ReportedError](runErr); !ok {
		t.Fatalf("expected ReportedError, got %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload struct {
		Valid      bool `json:"valid"`
		ErrorCount int  `json:"errorCount"`
		Issues     []struct {
			Field   string `json:"field"`
			Message string `json:"message"`
		} `json:"issues"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%q", err, stdout)
	}
	if payload.Valid || payload.ErrorCount == 0 {
		t.Fatalf("expected invalid report, got %+v", payload)
	}
	foundSubtitleIssue := false
	foundKeywordsIssue := false
	for _, issue := range payload.Issues {
		if issue.Field == "subtitle" && strings.Contains(issue.Message, `field "subtitle" cannot be empty`) {
			foundSubtitleIssue = true
		}
		if issue.Field == "keywords" && strings.Contains(issue.Message, `field "keywords" cannot be empty`) {
			foundKeywordsIssue = true
		}
	}
	if !foundSubtitleIssue {
		t.Fatalf("expected empty subtitle issue, got %+v", payload.Issues)
	}
	if !foundKeywordsIssue {
		t.Fatalf("expected empty keywords issue, got %+v", payload.Issues)
	}
}

func TestMetadataValidateBlankOnlyTemplateKeysFallBackToMissingMetadata(t *testing.T) {
	dir := t.TempDir()
	appInfoDir := filepath.Join(dir, "app-info")
	versionDir := filepath.Join(dir, "version", "1.2.3")
	if err := os.MkdirAll(appInfoDir, 0o755); err != nil {
		t.Fatalf("mkdir app-info: %v", err)
	}
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("mkdir version dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(appInfoDir, "en-US.json"), []byte(`{"name":"","subtitle":""}`), 0o644); err != nil {
		t.Fatalf("write app-info file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, "en-US.json"), []byte(`{"description":"","keywords":""}`), 0o644); err != nil {
		t.Fatalf("write version file: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"metadata", "validate", "--dir", dir}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected validation error")
	}
	if _, ok := errors.AsType[ReportedError](runErr); !ok {
		t.Fatalf("expected ReportedError, got %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload struct {
		Issues []struct {
			Field   string `json:"field"`
			Message string `json:"message"`
		} `json:"issues"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%q", err, stdout)
	}

	foundAppInfoMissing := false
	foundVersionMissing := false
	for _, issue := range payload.Issues {
		if strings.Contains(issue.Message, "cannot be empty") {
			t.Fatalf("did not expect field-level empty issue for blank-only template: %+v", payload.Issues)
		}
		if issue.Field == "metadata" && issue.Message == "at least one app-info field is required" {
			foundAppInfoMissing = true
		}
		if issue.Field == "metadata" && issue.Message == "at least one version metadata field is required" {
			foundVersionMissing = true
		}
	}
	if !foundAppInfoMissing || !foundVersionMissing {
		t.Fatalf("expected missing metadata issues, got %+v", payload.Issues)
	}
}

func TestMetadataValidatePassesForValidFiles(t *testing.T) {
	dir := t.TempDir()
	appInfoDir := filepath.Join(dir, "app-info")
	versionDir := filepath.Join(dir, "version", "1.2.3")
	if err := os.MkdirAll(appInfoDir, 0o755); err != nil {
		t.Fatalf("mkdir app-info: %v", err)
	}
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("mkdir version dir: %v", err)
	}

	if err := os.WriteFile(filepath.Join(appInfoDir, "en-US.json"), []byte(`{"name":"App Name","subtitle":"Great app"}`), 0o644); err != nil {
		t.Fatalf("write app-info file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, "en-US.json"), []byte(`{"description":"English description","keywords":"one,two"}`), 0o644); err != nil {
		t.Fatalf("write version file: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"metadata", "validate", "--dir", dir}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload struct {
		Valid      bool `json:"valid"`
		ErrorCount int  `json:"errorCount"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%q", err, stdout)
	}
	if !payload.Valid {
		t.Fatalf("expected valid report, got %+v", payload)
	}
	if payload.ErrorCount != 0 {
		t.Fatalf("expected zero errors, got %+v", payload)
	}
}

func TestMetadataValidateWarningsKeepReportValid(t *testing.T) {
	tests := []struct {
		name         string
		appInfo      string
		version      string
		wantWarnings map[string]string
	}{
		{
			name:         "invalid URL syntax",
			appInfo:      `{"name":"App Name","privacyPolicyUrl":"example.com/privacy"}`,
			version:      `{"description":"English description","supportUrl":"example.com"}`,
			wantWarnings: map[string]string{"supportUrl": "not a valid HTTP/HTTPS URL", "privacyPolicyUrl": "not a valid HTTP/HTTPS URL"},
		},
		{
			name:         "URL with a character that must be escaped",
			appInfo:      `{"name":"App Name"}`,
			version:      `{"description":"English description","supportUrl":"https://example.com/ü"}`,
			wantWarnings: map[string]string{"supportUrl": "write 'ü' as %C3%BC"},
		},
		{
			name:         "percent sign that escapes nothing, which Apple refuses only in version URLs",
			appInfo:      `{"name":"App Name","privacyPolicyUrl":"https://example.com/100%","privacyChoicesUrl":"https://example.com/100%"}`,
			version:      `{"description":"English description","supportUrl":"https://example.com/100%"}`,
			wantWarnings: map[string]string{"supportUrl": "not a valid HTTP/HTTPS URL"},
		},
		{
			name:         "implausibly short metadata",
			appInfo:      `{"name":"X"}`,
			version:      `{"description":"Notes"}`,
			wantWarnings: map[string]string{"name": "shorter than", "description": "shorter than"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			appInfoDir := filepath.Join(dir, "app-info")
			versionDir := filepath.Join(dir, "version", "1.2.3")
			for path, body := range map[string]string{
				filepath.Join(appInfoDir, "en-US.json"): test.appInfo,
				filepath.Join(versionDir, "en-US.json"): test.version,
			} {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatalf("write fixture: %v", err)
				}
			}

			stdout, stderr, runErr := runRootCommand(t, []string{"metadata", "validate", "--dir", dir})
			if runErr != nil {
				t.Fatalf("expected warning-only validation, got %v", runErr)
			}
			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}

			var payload struct {
				Valid        bool `json:"valid"`
				ErrorCount   int  `json:"errorCount"`
				WarningCount int  `json:"warningCount"`
				Issues       []struct {
					Field    string `json:"field"`
					Severity string `json:"severity"`
					Message  string `json:"message"`
				} `json:"issues"`
			}
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("unmarshal output: %v\nstdout=%q", err, stdout)
			}
			if !payload.Valid || payload.ErrorCount != 0 || payload.WarningCount != len(test.wantWarnings) {
				t.Fatalf("expected a valid report with %d warnings, got %+v", len(test.wantWarnings), payload)
			}
			found := map[string]bool{}
			for _, issue := range payload.Issues {
				want, ok := test.wantWarnings[issue.Field]
				if !ok || issue.Severity != "warning" || !strings.Contains(issue.Message, want) {
					t.Fatalf("unexpected issue %+v, want warnings %v", issue, test.wantWarnings)
				}
				found[issue.Field] = true
			}
			if len(found) != len(test.wantWarnings) {
				t.Fatalf("warnings = %+v, want one per field in %v", payload.Issues, test.wantWarnings)
			}
		})
	}
}

func TestMetadataValidateWarnsForOverlongURLs(t *testing.T) {
	dir := t.TempDir()
	versionDir := filepath.Join(dir, "version", "1.2.3")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("mkdir version dir: %v", err)
	}
	supportURL := "https://example.com/" + strings.Repeat("a", 236)
	if len(supportURL) != 256 {
		t.Fatalf("expected 256-character support URL, got %d", len(supportURL))
	}
	body := `{"description":"English description","supportUrl":"` + supportURL + `"}`
	if err := os.WriteFile(filepath.Join(versionDir, "en-US.json"), []byte(body), 0o644); err != nil {
		t.Fatalf("write version file: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"metadata", "validate", "--dir", dir}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("expected warning-only validation, got %v", err)
		}
	})
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload struct {
		Valid        bool `json:"valid"`
		ErrorCount   int  `json:"errorCount"`
		WarningCount int  `json:"warningCount"`
		Issues       []struct {
			Field    string `json:"field"`
			Severity string `json:"severity"`
			Message  string `json:"message"`
			Length   int    `json:"length"`
			Limit    int    `json:"limit"`
		} `json:"issues"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%q", err, stdout)
	}
	if !payload.Valid || payload.ErrorCount != 0 {
		t.Fatalf("expected valid warning-only report, got %+v", payload)
	}
	if payload.WarningCount != 1 {
		t.Fatalf("expected exactly one URL length warning, got %+v", payload)
	}

	issue := payload.Issues[0]
	if issue.Field != "supportUrl" || issue.Severity != "warning" {
		t.Fatalf("expected supportUrl warning, got %+v", issue)
	}
	if issue.Length != 256 || issue.Limit != 255 {
		t.Fatalf("expected length 256 and limit 255, got %+v", issue)
	}
	if !strings.Contains(issue.Message, "support URL is 256 characters; App Store Connect allows at most 255. Remove at least 1 character.") {
		t.Fatalf("expected URL length message, got %+v", issue)
	}
}

func TestMetadataValidateAcceptsDefaultLocaleFiles(t *testing.T) {
	dir := t.TempDir()
	appInfoDir := filepath.Join(dir, "app-info")
	versionDir := filepath.Join(dir, "version", "1.2.3")
	if err := os.MkdirAll(appInfoDir, 0o755); err != nil {
		t.Fatalf("mkdir app-info: %v", err)
	}
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("mkdir version dir: %v", err)
	}

	if err := os.WriteFile(filepath.Join(appInfoDir, "default.json"), []byte(`{"name":"Default App Name"}`), 0o644); err != nil {
		t.Fatalf("write app-info file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, "default.json"), []byte(`{"description":"Default description"}`), 0o644); err != nil {
		t.Fatalf("write version file: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"metadata", "validate", "--dir", dir}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload struct {
		Valid      bool `json:"valid"`
		ErrorCount int  `json:"errorCount"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%q", err, stdout)
	}
	if !payload.Valid || payload.ErrorCount != 0 {
		t.Fatalf("expected valid report, got %+v", payload)
	}
}

func TestMetadataValidateRejectsDuplicateCanonicalLocaleFiles(t *testing.T) {
	dir := t.TempDir()
	versionDir := filepath.Join(dir, "version", "1.2.3")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("mkdir version dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, "en-US.json"), []byte(`{"description":"One"}`), 0o644); err != nil {
		t.Fatalf("write en-US file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, "en_US.json"), []byte(`{"description":"Two"}`), 0o644); err != nil {
		t.Fatalf("write en_US file: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"metadata", "validate", "--dir", dir}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})
	if !errors.Is(runErr, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	for _, want := range []string{`duplicate canonical locale "en-US"`, `"en-US.json"`, `"en_US.json"`} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("expected stderr to contain %q, got %q", want, stderr)
		}
	}
}

func TestMetadataValidateReportsErrorForEmptyDirectory(t *testing.T) {
	dir := t.TempDir()

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"metadata", "validate", "--dir", dir, "--output", "table"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected validation error for empty directory")
	}
	if _, ok := errors.AsType[ReportedError](runErr); !ok {
		t.Fatalf("expected ReportedError, got %v", runErr)
	}
	if diagnostic, ok := shared.DiagnosticFromError(runErr); !ok || diagnostic.Code != shared.DiagnosticInvalidInput || diagnostic.Parameter != "--dir" {
		t.Fatalf("diagnostic = %+v, found=%t, want invalid_input on --dir", diagnostic, ok)
	}
	if !strings.Contains(stderr, "Hint: ") || !strings.Contains(stderr, "asc metadata pull --app APP_ID --version VERSION --dir ./metadata") {
		t.Fatalf("expected a hint naming asc metadata pull on stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, "no metadata .json files found") {
		t.Fatalf("expected empty-directory issue in output, got %q", stdout)
	}
}

func TestMetadataValidateSupportsTableAndMarkdownOutput(t *testing.T) {
	tests := []struct {
		name       string
		outputFlag string
		wantText   string
	}{
		{name: "table", outputFlag: "table", wantText: "Files Scanned: 1"},
		{name: "markdown", outputFlag: "markdown", wantText: "**Files Scanned:** 1"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			appInfoDir := filepath.Join(dir, "app-info")
			if err := os.MkdirAll(appInfoDir, 0o755); err != nil {
				t.Fatalf("mkdir app-info: %v", err)
			}
			if err := os.WriteFile(filepath.Join(appInfoDir, "en-US.json"), []byte(`{"name":"App Name"}`), 0o644); err != nil {
				t.Fatalf("write app-info file: %v", err)
			}

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse([]string{"metadata", "validate", "--dir", dir, "--output", test.outputFlag}); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				if err := root.Run(context.Background()); err != nil {
					t.Fatalf("run error: %v", err)
				}
			})

			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
			if !strings.Contains(stdout, test.wantText) {
				t.Fatalf("expected %q in output, got %q", test.wantText, stdout)
			}
		})
	}
}

func writeMetadataValidateTermsFiles(t *testing.T, description string) string {
	t.Helper()

	dir := t.TempDir()
	appInfoDir := filepath.Join(dir, "app-info")
	versionDir := filepath.Join(dir, "version", "1.2.3")
	if err := os.MkdirAll(appInfoDir, 0o755); err != nil {
		t.Fatalf("mkdir app-info: %v", err)
	}
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("mkdir version dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(appInfoDir, "en-US.json"), []byte(`{"name":"App Name","subtitle":"Great app"}`), 0o644); err != nil {
		t.Fatalf("write app-info file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, "en-US.json"), []byte(`{"description":"`+description+`","keywords":"one,two"}`), 0o644); err != nil {
		t.Fatalf("write version file: %v", err)
	}

	return dir
}

func TestMetadataValidateSubscriptionTermsLink(t *testing.T) {
	tests := []struct {
		name            string
		description     string
		subscriptionApp bool
		wantWarning     bool
	}{
		{name: "missing terms link warns", description: "Subscription description without a legal link", subscriptionApp: true, wantWarning: true},
		{name: "skipped without subscription app flag", description: "Subscription description without a legal link"},
		{name: "apple standard EULA URL", description: "Terms of Use: https://www.apple.com/legal/internet-services/itunes/dev/stdeula/", subscriptionApp: true},
		{name: "terms keyword with URL", description: "Read our Terms of Use: https://example.com/subscription-agreement", subscriptionApp: true},
		{name: "unrelated URL warns", description: "Learn more at https://example.com/about", subscriptionApp: true, wantWarning: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := writeMetadataValidateTermsFiles(t, test.description)
			args := []string{"metadata", "validate", "--dir", dir}
			if test.subscriptionApp {
				args = append(args, "--subscription-app")
			}

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				if err := root.Run(context.Background()); err != nil {
					t.Fatalf("expected warning-only validation, got %v", err)
				}
			})
			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}

			var payload struct {
				Valid        bool `json:"valid"`
				ErrorCount   int  `json:"errorCount"`
				WarningCount int  `json:"warningCount"`
				Issues       []struct {
					Field    string `json:"field"`
					Severity string `json:"severity"`
				} `json:"issues"`
			}
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("unmarshal output: %v\nstdout=%q", err, stdout)
			}
			if !payload.Valid || payload.ErrorCount != 0 {
				t.Fatalf("expected valid report without errors, got %+v", payload)
			}
			if !test.wantWarning {
				if payload.WarningCount != 0 {
					t.Fatalf("expected zero warnings, got %+v", payload)
				}
				return
			}
			found := false
			for _, issue := range payload.Issues {
				if issue.Field == "description" && issue.Severity == "warning" {
					found = true
					break
				}
			}
			if payload.WarningCount == 0 || !found {
				t.Fatalf("expected description warning, got %+v", payload)
			}
		})
	}
}

// TestMetadataValidateChecksTheVersionPushReads covers --version, which limits
// validation to the directory metadata push --version reads, and --app, which
// checks online that the app has that App Store version.
func TestMetadataValidateChecksTheVersionPushReads(t *testing.T) {
	type stub struct {
		matcher asctest.Matcher
		body    string
	}
	versionsQuery := []string{"filter[versionString]=1.1", "filter[platform]=IOS", "limit=10"}
	tests := []struct {
		name      string
		dirSuffix string
		args      []string
		stubs     []stub
		wantErr   string
		wantHint  string
		wantFiles int
	}{
		{
			name:      "version skips the other version directories",
			args:      []string{"--version", "1.1"},
			wantFiles: 2,
		},
		{
			name:    "version without a directory",
			args:    []string{"--version", "2.0"},
			wantErr: `--version "2.0" has no directory`,
		},
		{
			name:    "version stored under another directory name",
			args:    []string{"--version", "1.1.0"},
			wantErr: `version directories present: 1.0, 1.1; rename the one that holds 1.1.0's files to version/1.1.0, or pass --version with one of these`,
		},
		{
			name:      "dir that does not exist",
			dirSuffix: "missing",
			args:      []string{"--version", "1.1"},
			wantErr:   "--dir does not exist: ",
		},
		{
			name: "app has the version",
			args: []string{"--app", "100000001", "--version", "1.1", "--platform", "IOS"},
			stubs: []stub{{
				matcher: asctest.GET("/v1/apps/100000001/appStoreVersions", versionsQuery...),
				body:    `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.1","platform":"IOS"}}]}`,
			}},
			wantFiles: 2,
		},
		{
			name: "app lacks the version",
			args: []string{"--app", "100000001", "--version", "1.1", "--platform", "IOS"},
			stubs: []stub{
				{matcher: asctest.GET("/v1/apps/100000001/appStoreVersions", versionsQuery...), body: `{"data":[]}`},
				{matcher: asctest.GET("/v1/apps/100000001/appStoreVersions", "filter[platform]=IOS", "limit=200"), body: `{"data":[]}`},
				{matcher: asctest.GET("/v1/apps/100000001/appStoreVersions", "limit=200"), body: `{"data":[]}`},
			},
			wantErr: `metadata validate: app store version not found for version "1.1" and platform "IOS"`,
		},
		{
			name: "app has the version under another version string",
			args: []string{"--app", "100000001", "--version", "1.1", "--platform", "IOS"},
			stubs: []stub{
				{matcher: asctest.GET("/v1/apps/100000001/appStoreVersions", versionsQuery...), body: `{"data":[]}`},
				{matcher: asctest.GET("/v1/apps/100000001/appStoreVersions", "filter[platform]=IOS", "limit=200"), body: `{"data":[{"type":"appStoreVersions","id":"version-2","attributes":{"versionString":"1.1.0","platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"}}]}`},
			},
			wantErr:  `metadata validate: app store version not found for version "1.1" and platform "IOS"`,
			wantHint: "If one of the listed App Store versions is the release version/1.1 under --dir holds, rename that directory to its version string and rerun with --version set to it.",
		},
		{
			name:    "platform without app",
			args:    []string{"--version", "1.1", "--platform", "IOS"},
			wantErr: "--platform selects the App Store version --app checks; pass --app with it",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range map[string]string{
				"app-info/en-US.json":    `{"name":"Example App"}`,
				"version/1.0/en-US.json": `{"description":"Example description","keywords":""}`,
				"version/1.1/en-US.json": `{"description":"Example description for this release"}`,
			} {
				path := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			reg := asctest.NewRegistry(t)
			for _, stub := range test.stubs {
				reg.Register(stub.matcher, asctest.JSON(http.StatusOK, stub.body))
			}

			args := append([]string{"metadata", "validate", "--dir", filepath.Join(dir, test.dirSuffix), "--output", "json"}, test.args...)
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), args...)

			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("err = %v, want %q", err, test.wantErr)
				}
				if test.wantHint != "" {
					if hinted, ok := errors.AsType[*shared.HintedError](err); !ok || !strings.Contains(hinted.Hint, test.wantHint) {
						t.Fatalf("hint = %+v, want %q", hinted, test.wantHint)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("run error: %v (stderr %q)", err, stderr)
			}
			var result struct {
				FilesScanned int  `json:"filesScanned"`
				Valid        bool `json:"valid"`
			}
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("unmarshal %q: %v", stdout, err)
			}
			if !result.Valid || result.FilesScanned != test.wantFiles {
				t.Fatalf("result = %+v, want valid with %d files", result, test.wantFiles)
			}
		})
	}
}

func TestMetadataValidateChecksSettingFiles(t *testing.T) {
	for _, test := range []struct {
		name, file, body, wantErr string
	}{
		{name: "password reference stays unread", file: "review-information.json", body: `{"notes":"Hi","demoAccountPassword":"@env:ASC_TEST_UNSET_DEMO_PASSWORD"}`},
		{name: "clear text password", file: "review-information.json", body: `{"demoAccountPassword":"plain-secret"}`, wantErr: "demoAccountPassword must reference the secret with @env:NAME or @file:PATH"},
		{name: "password file outside dir", file: "review-information.json", body: `{"demoAccountPassword":"@file:../outside.txt"}`, wantErr: "cannot read the referenced file below the JSON file's directory"},
		{name: "password file not present here", file: "review-information.json", body: `{"demoAccountPassword":"@file:demo.txt"}`},
		{name: "reference in a text field", file: "review-information.json", body: `{"notes":"@file:notes.txt"}`, wantErr: `notes holds only an @env: or @file: reference`},
		{name: "unknown field", file: "review-information.json", body: `{"note":"Hi"}`, wantErr: `unknown field "note"`},
		{name: "age rating value", file: "age-rating.json", body: `{"contests":"SOMETIMES"}`, wantErr: "contests must be one of NONE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			writeMetadataScopeFile(t, filepath.Join(dir, test.file), test.body)
			stdout, stderr, runErr := runRootCommand(t, []string{"metadata", "validate", "--dir", dir, "--output", "json"})
			if test.wantErr == "" {
				if runErr != nil || !strings.Contains(stdout, `"filesScanned":1`) || !strings.Contains(stdout, `"valid":true`) {
					t.Fatalf("err=%v stdout=%q stderr=%q", runErr, stdout, stderr)
				}
				return
			}
			if !errors.Is(runErr, flag.ErrHelp) || stdout != "" || !strings.Contains(stderr, test.wantErr) || strings.Contains(stderr, "plain-secret") {
				t.Fatalf("err=%v stdout=%q stderr=%q", runErr, stdout, stderr)
			}
		})
	}
}

// Every command that sends texts from files refuses a text that is only a
// reference, before any request. Such text inside a sentence stays allowed.
func TestTextFilesRefuseReferenceText(t *testing.T) {
	dir := t.TempDir()
	for file, body := range map[string]string{
		"json/version/1.0/en-US.json":                  `{"description":"@env:DESCRIPTION"}`,
		"strings/en-US.strings":                        `"description" = "@file:description.txt";`,
		"fastlane/metadata/en-US/description.txt":      "@file:description.txt\n",
		"sentence/version/1.0/en-US.json":              `{"description":"Write @env:NAME in a step.","keywords":"notes","supportUrl":"https://example.com"}`,
		"review/metadata/review_information/notes.txt": "@env:NOTES",
		"keywords/version/1.0/en-US.json":              `{"keywords":"@env:KEYWORDS"}`,
		"keywords.txt":                                 "@env:KEYWORDS",
		"create/version/1.0/ja.json":                   `{"keywords":"notes","description":"@env:DESCRIPTION"}`,
		"clip/metadata/en-US/app_clip/subtitle.txt":    "@env:SUBTITLE",
		"notes/en-US.txt":                              "@file:notes.txt",
		"iap.json":                                     `{"en-US":{"name":"@env:IAP_NAME"}}`,
		"products.json":                                `{"products":[{"type":"CONSUMABLE","referenceName":"Gems","productId":"com.example.gems","localizations":[{"locale":"en-US","name":"Gems","description":"@env:GEMS"}]}]}`,
	} {
		writeMetadataScopeFile(t, filepath.Join(dir, file), body)
	}
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"metadata push", []string{"metadata", "push", "--app", "100000001", "--version", "1.0", "--dir", filepath.Join(dir, "json"), "--dry-run"}, "description holds only an @env: or @file: reference"},
		{"metadata validate", []string{"metadata", "validate", "--dir", filepath.Join(dir, "json"), "--output", "json"}, "description holds only an @env: or @file: reference"},
		{"localizations upload", []string{"localizations", "upload", "--version", "version-1", "--path", filepath.Join(dir, "strings"), "--dry-run"}, "description holds only an @env: or @file: reference"},
		{"migrate import texts", []string{"migrate", "import", "--app", "100000001", "--version-id", "version-1", "--fastlane-dir", filepath.Join(dir, "fastlane"), "--dry-run"}, "description.txt holds only an @env: or @file: reference"},
		{"migrate import review information", []string{"migrate", "import", "--app", "100000001", "--version-id", "version-1", "--fastlane-dir", filepath.Join(dir, "review"), "--dry-run"}, "notes.txt holds only an @env: or @file: reference"},
		{"apps info edit folder", []string{"apps", "info", "edit", "--version-id", "version-1", "--from-dir", filepath.Join(dir, "json", "version", "1.0")}, "description holds only an @env: or @file: reference"},
		{"metadata keywords apply", []string{"metadata", "keywords", "apply", "--app", "100000001", "--version", "1.0", "--dir", filepath.Join(dir, "keywords"), "--confirm"}, "keywords holds only an @env: or @file: reference"},
		{"metadata keywords sync", []string{"metadata", "keywords", "sync", "--app", "100000001", "--version", "1.0", "--dir", filepath.Join(dir, "synced"), "--input", filepath.Join(dir, "keywords.txt"), "--locale", "en-US", "--confirm"}, "keywords holds only an @env: or @file: reference"},
		{"App Clip subtitle", []string{"migrate", "import", "--app", "100000001", "--version-id", "version-1", "--fastlane-dir", filepath.Join(dir, "clip"), "--dry-run"}, "subtitle.txt holds only an @env: or @file: reference"},
		{"test notes folder", []string{"builds", "test-notes", "create", "--build-id", "build-1", "--from-dir", filepath.Join(dir, "notes")}, "the file holds only an @env: or @file: reference"},
		{"version localizations import", []string{"iap", "versions", "localizations", "import", "--version-id", "version-1", "--file", filepath.Join(dir, "iap.json"), "--dry-run"}, "name holds only an @env: or @file: reference"},
		{"iap import", []string{"iap", "import", "--app", "100000001", "--file", filepath.Join(dir, "products.json"), "--dry-run"}, "description holds only an @env: or @file: reference"},
	} {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), test.args...)
			if code == 0 || !strings.Contains(stdout+stderr, test.want) {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want %q", code, stdout, stderr, test.want)
			}
		})
	}

	// The registry has no POST, so sending the new language would fail the test.
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/100000001/appStoreVersions", "filter[versionString]=1.0", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0","platform":"IOS"}}],"links":{}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
	_, stderr, code := runWithDeps(t, stubClient(t, reg), "metadata", "keywords", "apply", "--app", "100000001", "--version", "1.0", "--dir", filepath.Join(dir, "create"), "--confirm")
	if code == 0 || !strings.Contains(stderr, "description holds only an @env: or @file: reference") {
		t.Fatalf("new language: exit=%d stderr=%q", code, stderr)
	}

	stdout, _, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "metadata", "validate", "--dir", filepath.Join(dir, "sentence"), "--output", "json")
	if code != 0 || !strings.Contains(stdout, `"valid":true`) {
		t.Fatalf("reference inside a sentence: exit=%d stdout=%q", code, stdout)
	}
}

func TestMetadataValidateWarnsAboutUnfinishedContent(t *testing.T) {
	dir := t.TempDir()
	for file, body := range map[string]string{
		"app-info/en-US.json":    `{"name":"Trail Notes","subtitle":"Better than on Android"}`,
		"version/1.0/en-US.json": `{"description":"Lorem ipsum dolor sit amet","whatsNew":"Sharing is coming soon."}`,
		"version/1.0/es-ES.json": `{"description":"TODO: completar la descripción"}`,
		"version/1.0/fr-FR.json": `{"description":"Gardez vos notes et vos tâches au même endroit."}`,
	} {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{"metadata", "validate", "--dir", dir, "--output", "json"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("content warnings must not fail the command: %v", err)
		}
	})

	var payload struct {
		Issues []struct {
			ID, Locale, Version, Field, Severity, Message, Remediation string
		} `json:"issues"`
		Valid bool `json:"valid"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	want := map[string]string{
		"content.other_platforms//en-US/subtitle":        `subtitle mentions another mobile platform or app store ("Android")`,
		"content.placeholder_text/1.0/en-US/description": `description contains placeholder text ("Lorem ipsum dolor sit amet")`,
		"content.unfinished_features/1.0/en-US/whatsNew": `what's new describes unfinished or pre-release functionality ("coming soon")`,
		"content.placeholder_text/1.0/es-ES/description": `description contains placeholder text ("TODO")`,
	}
	if !payload.Valid || len(payload.Issues) != len(want) {
		t.Fatalf("payload = %+v, want a valid report with %d warnings", payload, len(want))
	}
	for _, issue := range payload.Issues {
		key := strings.Join([]string{issue.ID, issue.Version, issue.Locale, issue.Field}, "/")
		if want[key] != issue.Message || issue.Severity != "warning" || issue.Remediation == "" {
			t.Fatalf("issue %q = %+v, want warning %q", key, issue, want[key])
		}
	}
}
