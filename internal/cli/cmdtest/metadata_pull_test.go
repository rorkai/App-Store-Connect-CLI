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
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestMetadataPullValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	fileDir := filepath.Join(t.TempDir(), "metadata.json")
	if err := os.WriteFile(fileDir, []byte("{}"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	lockedParent := t.TempDir()

	tests := []struct {
		name          string
		args          []string
		wantErr       string
		wantStderr    string
		wantParameter string
		wantConcise   bool
		// wantInvalid names the flag an invalid_input diagnostic must carry.
		wantInvalid string
		setup       func(t *testing.T)
		// wantDiagnostic is the --dir local-file diagnostic of a non-usage failure.
		wantDiagnostic shared.DiagnosticCode
	}{
		{
			name:          "missing app",
			args:          []string{"metadata", "pull", "--version", "1.2.3", "--dir", "./metadata"},
			wantStderr:    "Error: --app is required (or set ASC_APP_ID)\n",
			wantParameter: "--app",
			wantConcise:   true,
		},
		{
			name:          "missing dir",
			args:          []string{"metadata", "pull", "--app", "123456789", "--version", "1.2.3"},
			wantStderr:    "Error: --dir is required. Pass the local directory to write the metadata files to, for example: asc metadata pull --app APP_ID --version VERSION --dir ./metadata\n",
			wantParameter: "--dir",
			wantConcise:   true,
		},
		{
			name:    "platform suffix in version",
			args:    []string{"metadata", "pull", "--app", "123456789", "--version", "1.0.0/IOS", "--dir", "./metadata"},
			wantErr: `Error: --version takes the version string alone; pass --version "1.0.0" --platform IOS`,
		},
		{
			name:        "invalid include",
			args:        []string{"metadata", "pull", "--app", "123456789", "--version", "1.2.3", "--dir", "./metadata", "--include", "screenshots"},
			wantErr:     "Error: --include supports localizations, app-clip, previews, categories, age-rating, review-information; transfer screenshots with asc screenshots upload or asc screenshots download",
			wantInvalid: "--include",
		},
		{
			name:        "include named after a metadata directory",
			args:        []string{"metadata", "pull", "--app", "123456789", "--version", "1.2.3", "--dir", "./metadata", "--include", "app-info"},
			wantErr:     "Error: --include supports localizations, app-clip, previews, categories, age-rating, review-information; localizations covers the app-info and version files",
			wantInvalid: "--include",
		},
		{
			name:        "invalid platform",
			args:        []string{"metadata", "pull", "--app", "123456789", "--version", "1.2.3", "--dir", "./metadata", "--platform", "iPhone"},
			wantErr:     "Error: --platform must be one of: IOS, MAC_OS, TV_OS, VISION_OS",
			wantInvalid: "--platform",
		},
		{
			name:    "dir is a file",
			args:    []string{"metadata", "pull", "--app", "123456789", "--version", "1.2.3", "--dir", fileDir},
			wantErr: "Error: --dir must be a directory",
		},
		{
			name:    "dir is a file with a trailing slash",
			args:    []string{"metadata", "pull", "--app", "123456789", "--version", "1.2.3", "--dir", fileDir + string(filepath.Separator)},
			wantErr: "Error: --dir must be a directory",
		},
		{
			name:    "dir is below a file",
			args:    []string{"metadata", "pull", "--app", "123456789", "--version", "1.2.3", "--dir", filepath.Join(fileDir, "metadata")},
			wantErr: "Error: --dir must be a directory",
		},
		{
			name: "dir is below an unsearchable directory",
			args: []string{"metadata", "pull", "--app", "123456789", "--version", "1.2.3", "--dir", filepath.Join(lockedParent, "child", "metadata")},
			setup: func(t *testing.T) {
				if runtime.GOOS == "windows" || os.Geteuid() == 0 {
					t.Skip("directory permissions are not enforced")
				}
				if err := os.Chmod(lockedParent, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(lockedParent, 0o700) })
			},
			wantErr:        "permission denied",
			wantDiagnostic: shared.DiagnosticFilePermissionDenied,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.setup != nil {
				test.setup(t)
			}
			stdout, stderr, runErr := runRootWithDeps(t, nil, test.args...)

			if test.wantConcise {
				if errors.Is(runErr, flag.ErrHelp) || !shared.IsReportedUsageError(runErr) {
					t.Fatalf("expected reported usage error without ErrHelp, got %v", runErr)
				}
				diagnostic, ok := shared.DiagnosticFromError(runErr)
				if !ok || diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != test.wantParameter {
					t.Fatalf("diagnostic = %+v, found=%t", diagnostic, ok)
				}
			} else if test.wantDiagnostic != "" {
				if diagnostic, ok := shared.DiagnosticFromError(runErr); !ok || diagnostic.Code != test.wantDiagnostic || diagnostic.Parameter != "--dir" {
					t.Fatalf("diagnostic = %+v, found=%t, want %s on --dir", diagnostic, ok, test.wantDiagnostic)
				}
				if message := runErr.Error(); !strings.Contains(message, test.wantErr) || strings.Contains(message, "must be a directory") {
					t.Fatalf("error = %q, want %q without a bad --dir report", message, test.wantErr)
				}
			} else if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected ErrHelp, got %v", runErr)
			}
			if test.wantInvalid != "" {
				if diagnostic, ok := shared.DiagnosticFromError(runErr); !ok || diagnostic.Code != shared.DiagnosticInvalidInput || diagnostic.Parameter != test.wantInvalid {
					t.Fatalf("diagnostic = %+v, found=%t, want invalid_input on %s", diagnostic, ok, test.wantInvalid)
				}
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if test.wantConcise && stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if !test.wantConcise && test.wantDiagnostic == "" && !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected %q in stderr, got %q", test.wantErr, stderr)
			}
		})
	}
}

func TestMetadataPullWritesCanonicalLayout(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	outputDir := filepath.Join(t.TempDir(), "metadata")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[versionString]=1.2.3", "limit=200"),
		asctest.JSON(http.StatusOK, `{
				"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],
				"links":{"next":""}
			}`))
	reg.Register(asctest.GET("/v1/apps/123456789/appInfos"),
		asctest.JSON(http.StatusOK, `{
				"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]
			}`))
	reg.Register(asctest.GET("/v1/appInfos/appinfo-1/appInfoLocalizations", "limit=200"),
		asctest.JSON(http.StatusOK, `{
				"data":[
					{"type":"appInfoLocalizations","id":"appinfo-loc-1","attributes":{"locale":"en-US","name":"App Name","subtitle":"Great app"}},
					{"type":"appInfoLocalizations","id":"appinfo-loc-2","attributes":{"locale":"bn-BD","name":"Bangla App"}},
					{"type":"appInfoLocalizations","id":"appinfo-loc-3","attributes":{"locale":"ja","name":"アプリ"}}
				],
				"links":{"next":""}
			}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"),
		asctest.JSON(http.StatusOK, `{
				"data":[
					{"type":"appStoreVersionLocalizations","id":"version-loc-1","attributes":{"locale":"en-US","description":"English description","keywords":"one,two","whatsNew":"Bug fixes"}},
					{"type":"appStoreVersionLocalizations","id":"version-loc-2","attributes":{"locale":"bn-BD","description":"Bangla description"}},
					{"type":"appStoreVersionLocalizations","id":"version-loc-3","attributes":{"locale":"ja","description":"日本語説明"}}
				],
				"links":{"next":""}
			}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"metadata", "pull",
			"--app", "123456789",
			"--version", "1.2.3",
			"--dir", outputDir,
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	paths := []string{
		filepath.Join(outputDir, "app-info", "bn-BD.json"),
		filepath.Join(outputDir, "app-info", "en-US.json"),
		filepath.Join(outputDir, "app-info", "ja.json"),
		filepath.Join(outputDir, "version", "1.2.3", "bn-BD.json"),
		filepath.Join(outputDir, "version", "1.2.3", "en-US.json"),
		filepath.Join(outputDir, "version", "1.2.3", "ja.json"),
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("expected file %q to exist: %v", path, err)
		}
		if !json.Valid(data) {
			t.Fatalf("expected valid JSON in %q, got %q", path, string(data))
		}
	}

	appInfoData, err := os.ReadFile(filepath.Join(outputDir, "app-info", "en-US.json"))
	if err != nil {
		t.Fatalf("read app-info file: %v", err)
	}
	if !strings.Contains(string(appInfoData), `"name":"App Name"`) {
		t.Fatalf("expected app-info content in file, got %q", string(appInfoData))
	}

	versionData, err := os.ReadFile(filepath.Join(outputDir, "version", "1.2.3", "en-US.json"))
	if err != nil {
		t.Fatalf("read version file: %v", err)
	}
	if !strings.Contains(string(versionData), `"description":"English description"`) {
		t.Fatalf("expected version description in file, got %q", string(versionData))
	}

	var payload struct {
		FileCount int      `json:"fileCount"`
		Files     []string `json:"files"`
		Includes  []string `json:"includes"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%q", err, stdout)
	}

	if payload.FileCount != 6 {
		t.Fatalf("expected fileCount 6, got %d", payload.FileCount)
	}
	if len(payload.Files) != 6 {
		t.Fatalf("expected 6 files in output, got %d", len(payload.Files))
	}
	sortedFiles := append([]string(nil), payload.Files...)
	slices.Sort(sortedFiles)
	if !slices.Equal(payload.Files, sortedFiles) {
		t.Fatalf("expected deterministic sorted file list, got %v", payload.Files)
	}
	if len(payload.Includes) != 1 || payload.Includes[0] != "localizations" {
		t.Fatalf("expected includes [localizations], got %v", payload.Includes)
	}
}

func TestMetadataPullExistingFiles(t *testing.T) {
	tests := []struct {
		name       string
		existing   string
		force      bool
		wantErr    bool
		wantStderr string
		wantFile   string
	}{
		{
			// A re-pull into the same --dir finds its own earlier output (or an
			// edit that was pushed since), so refreshing it loses nothing.
			name:     "same values in other formatting refresh without force",
			existing: "{\n  \"subtitle\": \"Great app\",\n  \"name\": \"App Name\"\n}\n",
			wantFile: `{"name":"App Name","subtitle":"Great app"}`,
		},
		{
			name:       "different values are kept",
			existing:   `{"name":"Local edit"}`,
			wantErr:    true,
			wantStderr: "Error: refusing to overwrite 1 file that differs from App Store Connect: APPINFO (name, subtitle)\nHint: Compare first with `asc metadata push --dry-run --version 1.2.3` and the same --app, --dir, and --include, or pull into a new --dir. Then push the local edits, or rerun with --force to replace them with the App Store Connect values.\n",
			wantFile:   `{"name":"Local edit"}`,
		},
		{
			name:     "force replaces different values",
			existing: `{"name":"Local edit"}`,
			force:    true,
			wantFile: `{"name":"App Name","subtitle":"Great app"}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")

			outputDir := filepath.Join(t.TempDir(), "metadata")
			if err := os.MkdirAll(filepath.Join(outputDir, "app-info"), 0o755); err != nil {
				t.Fatalf("mkdir app-info: %v", err)
			}
			existingPath := filepath.Join(outputDir, "app-info", "en-US.json")
			if err := os.WriteFile(existingPath, []byte(test.existing), 0o644); err != nil {
				t.Fatalf("write existing file: %v", err)
			}
			versionPath := filepath.Join(outputDir, "version", "1.2.3", "en-US.json")

			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[versionString]=1.2.3", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`))
			reg.Register(asctest.GET("/v1/apps/123456789/appInfos"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`))
			reg.Register(asctest.GET("/v1/appInfos/appinfo-1/appInfoLocalizations", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfoLocalizations","id":"appinfo-loc-1","attributes":{"locale":"en-US","name":"App Name","subtitle":"Great app"}}],"links":{"next":""}}`))
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"version-loc-1","attributes":{"locale":"en-US","description":"English description"}}],"links":{"next":""}}`))

			args := []string{"metadata", "pull", "--app", "123456789", "--version", "1.2.3", "--dir", outputDir}
			if test.force {
				args = append(args, "--force")
			}
			stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), args...)

			if test.wantErr {
				if runErr == nil || errors.Is(runErr, flag.ErrHelp) || !shared.IsValidationError(runErr) || shared.IsReportedUsageError(runErr) {
					t.Fatalf("expected validation error without ErrHelp or ReportedUsageError, got %v", runErr)
				}
				if diag, ok := shared.DiagnosticFromError(runErr); !ok || diag.Code != shared.DiagnosticStateNotReady {
					t.Fatalf("DiagnosticFromError() = (%+v, %v), want %q", diag, ok, shared.DiagnosticStateNotReady)
				}
				if stdout != "" || stderr != "" {
					t.Fatalf("expected empty stdout and direct stderr, got stdout=%q stderr=%q", stdout, stderr)
				}
				var hinted *shared.HintedError
				if !errors.As(runErr, &hinted) {
					t.Fatalf("expected HintedError, got %T (%v)", runErr, runErr)
				}
				if gotHint := shared.JSONRecoveryHint(runErr); !strings.HasPrefix(gotHint, "Compare first with asc metadata push --dry-run") || strings.Contains(gotHint, "1.2.3") {
					t.Fatalf("JSONRecoveryHint() = %q, want a dry run first and no entered values", gotHint)
				}
				got := "Error: " + runErr.Error() + "\nHint: " + hinted.Hint + "\n"
				if want := strings.ReplaceAll(test.wantStderr, "APPINFO", existingPath); got != want {
					t.Fatalf("formatted error = %q, want %q", got, want)
				}
				if _, err := os.Stat(versionPath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected no files written on refusal, stat %s: %v", versionPath, err)
				}
			} else {
				if runErr != nil {
					t.Fatalf("run error: %v (stderr %q)", runErr, stderr)
				}
				if _, err := os.Stat(versionPath); err != nil {
					t.Fatalf("expected version file written: %v", err)
				}
			}
			data, err := os.ReadFile(existingPath)
			if err != nil {
				t.Fatalf("read app-info file: %v", err)
			}
			if string(data) != test.wantFile {
				t.Fatalf("app-info file = %q, want %q", data, test.wantFile)
			}
		})
	}
}

func TestMetadataPullRejectsAmbiguousVersionWithoutPlatform(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	outputDir := filepath.Join(t.TempDir(), "metadata")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[versionString]=1.2.3", "limit=200"),
		asctest.JSON(http.StatusOK, `{
				"data":[
					{"type":"appStoreVersions","id":"version-ios","attributes":{"versionString":"1.2.3","platform":"IOS"}},
					{"type":"appStoreVersions","id":"version-mac","attributes":{"versionString":"1.2.3","platform":"MAC_OS"}}
				],
				"links":{"next":""}
			}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"metadata", "pull",
			"--app", "123456789",
			"--version", "1.2.3",
			"--dir", outputDir,
		}); err != nil {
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
	if !strings.Contains(stderr, `Error: 2 app store versions match version "1.2.3"; pass --platform with one of:`) {
		t.Fatalf("expected ambiguous-version error, got %q", stderr)
	}
	if !strings.Contains(stderr, "\n  IOS     version version-ios\n  MAC_OS  version version-mac\n") {
		t.Fatalf("expected platform candidates in stderr, got %q", stderr)
	}
}

func TestMetadataPullVersionNotFound(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	outputDir := filepath.Join(t.TempDir(), "metadata")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[versionString]=1.2.3", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":""}}`))
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":""}}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"metadata", "pull",
			"--app", "123456789",
			"--version", "1.2.3",
			"--dir", outputDir,
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected version-not-found error")
	}
	if !strings.Contains(runErr.Error(), `metadata pull: app store version not found for version "1.2.3"`) {
		t.Fatalf("expected wrapped version-not-found error, got %v", runErr)
	}
	if !strings.Contains(runErr.Error(), `No existing App Store versions match version "1.2.3"; no exact version and platform are available to retry.`) {
		t.Fatalf("expected read-only no-match guidance, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}

func TestMetadataPullVersionNotFoundSuggestsExactReadRetry(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	outputDir := filepath.Join(t.TempDir(), "metadata")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.0.0", "limit=10"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":""}}`))
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[platform]=IOS", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"fixture-version","attributes":{"versionString":"1.0","platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"}}],"links":{"next":""}}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg),
		"metadata", "pull", "--app", "123456789", "--version", "1.0.0", "--platform", "IOS", "--dir", outputDir)
	if runErr == nil || !errors.Is(runErr, asc.ErrNotFound) {
		t.Fatalf("expected classified version-not-found error, got %v", runErr)
	}
	if !strings.Contains(runErr.Error(), `No existing App Store version exactly matches "1.0.0" on IOS; retry with the exact existing version and platform: --version 1.0 --platform IOS (keep --dir and other flags unchanged)`) {
		t.Fatalf("expected exact metadata retry guidance, got %v", runErr)
	}
	if stdout != "" || stderr != "" {
		t.Fatalf("expected no output, got stdout=%q stderr=%q", stdout, stderr)
	}
	if _, err := os.Stat(outputDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no destination writes, stat %s: %v", outputDir, err)
	}
}

// TestMetadataPullAcceptsVersionID pulls by the App Store version ID that the
// version-not-found error lists, reading the version string and platform from
// the version itself instead of filtering by version string.
func TestMetadataPullAcceptsVersionID(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	for _, versionFlag := range []string{"version", "version-id"} {
		t.Run(versionFlag, func(t *testing.T) {
			const versionID = "11111111-2222-4333-8444-555555555555"
			outputDir := filepath.Join(t.TempDir(), "metadata")

			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/appStoreVersions/"+versionID, "include=app"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"`+versionID+`","attributes":{"versionString":"1.2.3","platform":"IOS","appVersionState":"WAITING_FOR_REVIEW"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}}`))
			reg.Register(asctest.GET("/v1/apps/123456789/appInfos"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"WAITING_FOR_REVIEW"}}]}`))
			reg.Register(asctest.GET("/v1/appInfos/appinfo-1/appInfoLocalizations", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfoLocalizations","id":"appinfo-loc-1","attributes":{"locale":"en-US","name":"App EN"}}],"links":{"next":""}}`))
			reg.Register(asctest.GET("/v1/appStoreVersions/"+versionID+"/appStoreVersionLocalizations", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"version-loc-1","attributes":{"locale":"en-US","description":"Desc EN"}}],"links":{"next":""}}`))

			stdout, stderr, exitCode := runWithDeps(t, stubClient(t, reg), "metadata", "pull", "--app", "123456789", "--"+versionFlag, versionID, "--dir", outputDir)
			if exitCode != 0 {
				t.Fatalf("exit code: %d; stderr=%q", exitCode, stderr)
			}
			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
			var payload struct {
				Version   string `json:"version"`
				VersionID string `json:"versionId"`
			}
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("unmarshal output: %v\nstdout=%q", err, stdout)
			}
			if payload.Version != "1.2.3" || payload.VersionID != versionID {
				t.Fatalf("version = %q, versionId = %q; want 1.2.3 and %s", payload.Version, payload.VersionID, versionID)
			}
			if _, err := os.Stat(filepath.Join(outputDir, "version", "1.2.3", "en-US.json")); err != nil {
				t.Fatalf("expected the version file under its version string: %v", err)
			}
		})
	}
}

func TestMetadataPullPaginatesLocalizations(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	outputDir := filepath.Join(t.TempDir(), "metadata")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[versionString]=1.2.3", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`))
	reg.Register(asctest.GET("/v1/apps/123456789/appInfos"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`))
	reg.Register(asctest.GET("/v1/appInfos/appinfo-1/appInfoLocalizations", "limit=200"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"appInfoLocalizations","id":"appinfo-loc-1","attributes":{"locale":"en-US","name":"App EN"}}],
			"links":{"next":"https://api.appstoreconnect.apple.com/v1/appInfos/appinfo-1/appInfoLocalizations?cursor=app-2"}
		}`))
	reg.Register(asctest.GET("/v1/appInfos/appinfo-1/appInfoLocalizations", "cursor=app-2"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"appInfoLocalizations","id":"appinfo-loc-2","attributes":{"locale":"ja","name":"App JA"}}],
			"links":{"next":""}
		}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"appStoreVersionLocalizations","id":"version-loc-1","attributes":{"locale":"en-US","description":"Desc EN"}}],
			"links":{"next":"https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-1/appStoreVersionLocalizations?cursor=ver-2"}
		}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "cursor=ver-2"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"appStoreVersionLocalizations","id":"version-loc-2","attributes":{"locale":"ja","description":"Desc JA"}}],
			"links":{"next":""}
		}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"metadata", "pull",
			"--app", "123456789",
			"--version", "1.2.3",
			"--dir", outputDir,
		}); err != nil {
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
		FileCount int      `json:"fileCount"`
		Locales   []string `json:"locales"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%q", err, stdout)
	}
	if payload.FileCount != 4 {
		t.Fatalf("expected 4 files after pagination, got %d", payload.FileCount)
	}
	if !slices.Equal(payload.Locales, []string{"en-US", "ja"}) {
		t.Fatalf("expected locales [en-US ja], got %v", payload.Locales)
	}
}

func TestMetadataPullSupportsTableAndMarkdownOutput(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name       string
		outputFlag string
		wantText   string
	}{
		{name: "table", outputFlag: "table", wantText: "File Count: 2"},
		{name: "markdown", outputFlag: "markdown", wantText: "**App ID:** 123456789"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			outputDir := filepath.Join(t.TempDir(), "metadata")

			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[versionString]=1.2.3", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`))
			reg.Register(asctest.GET("/v1/apps/123456789/appInfos"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`))
			reg.Register(asctest.GET("/v1/appInfos/appinfo-1/appInfoLocalizations", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfoLocalizations","id":"appinfo-loc-1","attributes":{"locale":"en-US","name":"App EN"}}],"links":{"next":""}}`))
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"version-loc-1","attributes":{"locale":"en-US","description":"Desc EN"}}],"links":{"next":""}}`))

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse([]string{
					"metadata", "pull",
					"--app", "123456789",
					"--version", "1.2.3",
					"--dir", outputDir,
					"--output", test.outputFlag,
				}); err != nil {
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
