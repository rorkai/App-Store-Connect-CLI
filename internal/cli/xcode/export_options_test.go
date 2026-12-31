package xcode

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
	"howett.net/plist"
)

func TestXcodeExportOptionsGenerateWritesRequestedAutomaticOptionsAndJSON(t *testing.T) {
	archivePath := writeXcodeExportOptionsTestArchive(t)
	outputPath := filepath.Join(t.TempDir(), "generated", "ExportOptions.plist")

	d := newXcodeTestDeps(nil)
	cmd := newXcodeExportOptionsCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", archivePath,
		"--output-path", outputPath,
		"--destination", "upload",
		"--signing-style", "automatic",
		"--team-id", "TEAM123456",
		"--output", "json",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	var runErr error
	stdout, stderr := captureCommandOutput(t, d, func() error {
		runErr = cmd.Exec(context.Background(), nil)
		return runErr
	})
	if runErr != nil {
		t.Fatalf("Exec() error: %v\nstderr=%s", runErr, stderr)
	}
	if strings.TrimSpace(stderr) != "" {
		t.Fatalf("expected no stderr output, got %q", stderr)
	}

	var result struct {
		Path         string `json:"path"`
		ArchivePath  string `json:"archive_path"`
		Method       string `json:"method"`
		Destination  string `json:"destination"`
		SigningStyle string `json:"signing_style"`
		TeamID       string `json:"team_id"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
	}
	if result.Path != outputPath || result.ArchivePath != archivePath {
		t.Fatalf("unexpected generated paths: %+v", result)
	}
	if result.Method != "app-store-connect" || result.Destination != "upload" || result.SigningStyle != "automatic" || result.TeamID != "TEAM123456" {
		t.Fatalf("unexpected generated result: %+v", result)
	}

	data, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("ReadFile() generated options error: %v", err)
	}
	var options map[string]any
	if _, err := plist.Unmarshal(data, &options); err != nil {
		t.Fatalf("plist.Unmarshal() error: %v", err)
	}
	if options["method"] != "app-store-connect" || options["destination"] != "upload" || options["signingStyle"] != "automatic" || options["teamID"] != "TEAM123456" {
		t.Fatalf("unexpected generated plist: %+v", options)
	}
	if _, found := options["provisioningProfiles"]; found {
		t.Fatalf("automatic signing must not write provisioning profile mappings: %+v", options)
	}
}

func TestXcodeExportOptionsGenerateWritesNonAppStoreOptionsAndJSON(t *testing.T) {
	for _, method := range []string{"release-testing", "debugging", "enterprise"} {
		t.Run(method, func(t *testing.T) {
			archivePath := writeXcodeExportOptionsTestArchive(t)
			outputPath := filepath.Join(t.TempDir(), "generated", "ExportOptions.plist")

			d := newXcodeTestDeps(nil)
			cmd := newXcodeExportOptionsCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse([]string{
				"--archive-path", archivePath,
				"--output-path", outputPath,
				"--method", method,
				"--output", "json",
			}); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			var runErr error
			stdout, stderr := captureCommandOutput(t, d, func() error {
				runErr = cmd.Exec(context.Background(), nil)
				return runErr
			})
			if runErr != nil {
				t.Fatalf("Exec() error: %v\nstderr=%s", runErr, stderr)
			}

			var result struct {
				Method string `json:"method"`
			}
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
			}
			if result.Method != method {
				t.Fatalf("result method = %q, want %s", result.Method, method)
			}

			data, err := os.ReadFile(outputPath)
			if err != nil {
				t.Fatalf("ReadFile() generated options error: %v", err)
			}
			var options map[string]any
			if _, err := plist.Unmarshal(data, &options); err != nil {
				t.Fatalf("plist.Unmarshal() error: %v", err)
			}
			want := map[string]any{"method": method, "destination": "export", "signingStyle": "automatic", "teamID": "ARCHIVETEAM"}
			if fmt.Sprint(options) != fmt.Sprint(want) {
				t.Fatalf("generated plist = %+v, want %+v", options, want)
			}
		})
	}
}

func TestXcodeExportOptionsGenerateUsesReleaseTestingDefaultPath(t *testing.T) {
	t.Chdir(t.TempDir())
	archivePath := writeXcodeExportOptionsTestArchive(t)

	d := newXcodeTestDeps(nil)
	cmd := newXcodeExportOptionsCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", archivePath,
		"--method", "release-testing",
		"--output", "json",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	stdout, stderr := captureCommandOutput(t, d, func() error {
		return cmd.Exec(context.Background(), nil)
	})
	if strings.TrimSpace(stderr) != "" {
		t.Fatalf("expected no stderr output, got %q", stderr)
	}
	var result struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
	}
	if result.Path != ".asc/export-options-release-testing.plist" {
		t.Fatalf("result path = %q, want .asc/export-options-release-testing.plist", result.Path)
	}
	if _, err := os.Stat(".asc/export-options-release-testing.plist"); err != nil {
		t.Fatalf("release-testing default output was not written: %v", err)
	}
}

func TestXcodeExportOptionsGenerateRejectsInvalidValues(t *testing.T) {
	testCases := []struct {
		name    string
		args    []string
		message string
	}{
		{
			name:    "destination",
			args:    []string{"--archive-path", "Demo.xcarchive", "--destination", "archive"},
			message: "Error: --destination must be one of: export, upload",
		},
		{
			name:    "signing style",
			args:    []string{"--archive-path", "Demo.xcarchive", "--signing-style", "heuristic"},
			message: "Error: --signing-style must be one of: automatic, manual",
		},
		{
			name:    "empty signing style",
			args:    []string{"--archive-path", "Demo.xcarchive", "--signing-style", ""},
			message: "Error: --signing-style must be one of: automatic, manual",
		},
		{
			name:    "method",
			args:    []string{"--archive-path", "Demo.xcarchive", "--method", "ad-hoc"},
			message: "Error: --method must be one of: app-store-connect, release-testing, debugging, enterprise; use release-testing instead of deprecated ad-hoc",
		},
		{
			name:    "deprecated development method",
			args:    []string{"--archive-path", "Demo.xcarchive", "--method", "development"},
			message: "Error: --method must be one of: app-store-connect, release-testing, debugging, enterprise; use debugging instead of deprecated development",
		},
		{
			name:    "empty method",
			args:    []string{"--archive-path", "Demo.xcarchive", "--method", ""},
			message: "Error: --method must be one of: app-store-connect, release-testing, debugging, enterprise",
		},
		{
			name:    "debugging upload",
			args:    []string{"--archive-path", "Demo.xcarchive", "--method", "debugging", "--destination", "upload"},
			message: "Error: debugging requires destination=export",
		},
		{
			name:    "manual debugging",
			args:    []string{"--archive-path", "Demo.xcarchive", "--method", "debugging", "--signing-style", "manual"},
			message: "Error: manual signing export options generation does not support method \"debugging\"; write an ExportOptions.plist and pass it to asc xcode export --export-options; for an iOS, tvOS, or visionOS app, this writes the file without changing the project: asc xcode signing plan --project APP.xcodeproj --configuration CONFIGURATION --profile APP.mobileprovision --export-method development --export-options-out ExportOptions.plist",
		},
		{
			name:    "manual enterprise",
			args:    []string{"--archive-path", "Demo.xcarchive", "--method", "enterprise", "--signing-style", "manual"},
			message: "Error: manual signing export options generation does not support method \"enterprise\"; write an ExportOptions.plist and pass it to asc xcode export --export-options; for an iOS, tvOS, or visionOS app, this writes the file without changing the project: asc xcode signing plan --project APP.xcodeproj --configuration CONFIGURATION --profile APP.mobileprovision --export-method enterprise --export-options-out ExportOptions.plist",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			d := newXcodeTestDeps(nil)
			cmd := newXcodeExportOptionsCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse(tc.args); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			var runErr error
			_, stderr := captureCommandOutput(t, d, func() error {
				runErr = cmd.Exec(context.Background(), nil)
				return runErr
			})
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected usage error, got %v", runErr)
			}
			if !strings.Contains(stderr, tc.message) {
				t.Fatalf("expected %q, got %q", tc.message, stderr)
			}
		})
	}
}

func TestXcodeExportGeneratesOptionsWhenPathIsOmitted(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	defer restore()

	archivePath := writeXcodeExportOptionsTestArchive(t)
	deterministicPath := strings.TrimSuffix(archivePath, filepath.Ext(archivePath)) + "-ExportOptions.plist"
	deterministicContents := []byte("pre-existing archive-adjacent options\n")
	if err := os.WriteFile(deterministicPath, deterministicContents, 0o600); err != nil {
		t.Fatalf("WriteFile() deterministic export options error: %v", err)
	}
	var got localxcode.ExportOptions
	runExport = func(_ context.Context, opts localxcode.ExportOptions) (*localxcode.ExportResult, error) {
		got = opts
		return &localxcode.ExportResult{ArchivePath: opts.ArchivePath, IPAPath: opts.IPAPath}, nil
	}

	d := newXcodeTestDeps(nil)
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", archivePath,
		"--ipa-path", filepath.Join(t.TempDir(), "Demo.ipa"),
		"--output", "json",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	var runErr error
	stdout, stderr := captureCommandOutput(t, d, func() error {
		runErr = cmd.Exec(context.Background(), nil)
		return runErr
	})
	if runErr != nil {
		t.Fatalf("Exec() error: %v\nstderr=%s", runErr, stderr)
	}
	if got.ArchivePath != archivePath || strings.TrimSpace(got.ExportOptions) == "" {
		t.Fatalf("expected generated export options for archive, got %+v", got)
	}
	if got.ExportOptions == deterministicPath {
		t.Fatalf("implicit generation must use a unique path, got deterministic path %q", got.ExportOptions)
	}
	if !strings.HasPrefix(got.ExportOptions, strings.TrimSuffix(deterministicPath, ".plist")+"-") || !strings.HasSuffix(got.ExportOptions, ".plist") {
		t.Fatalf("expected unique archive-adjacent export options path, got %q", got.ExportOptions)
	}
	data, err := os.ReadFile(got.ExportOptions)
	if err != nil {
		t.Fatalf("ReadFile() generated export options error: %v", err)
	}
	var options map[string]any
	if _, err := plist.Unmarshal(data, &options); err != nil {
		t.Fatalf("plist.Unmarshal() generated options error: %v", err)
	}
	if options["method"] != "app-store-connect" || options["destination"] != "export" || options["signingStyle"] != "automatic" {
		t.Fatalf("unexpected automatically generated export options: %+v", options)
	}
	if !strings.Contains(stdout, `"archive_path"`) {
		t.Fatalf("expected export JSON output, got %q", stdout)
	}
	preserved, err := os.ReadFile(deterministicPath)
	if err != nil {
		t.Fatalf("ReadFile() deterministic export options error: %v", err)
	}
	if string(preserved) != string(deterministicContents) {
		t.Fatalf("implicit generation overwrote deterministic export options: %q", preserved)
	}
}

func TestXcodeExportThreadsManualSigningOptionsToImplicitGeneration(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	defer restore()

	archivePath := writeXcodeExportOptionsTestArchive(t)
	wantErr := errors.New("stop after generation")
	var generatedOptions localxcode.ExportOptionsGenerateOptions
	runGenerateExportOptions = func(_ context.Context, opts localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
		generatedOptions = opts
		return &localxcode.ExportOptionsGenerateResult{Path: opts.OutputPath}, nil
	}
	runExport = func(_ context.Context, _ localxcode.ExportOptions) (*localxcode.ExportResult, error) {
		return nil, wantErr
	}

	d := newXcodeTestDeps(nil)
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", archivePath,
		"--ipa-path", filepath.Join(t.TempDir(), "Demo.ipa"),
		"--signing-style", "manual",
		"--team-id", "TEAM123456",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	runErr := cmd.Exec(context.Background(), nil)
	if !errors.Is(runErr, wantErr) {
		t.Fatalf("expected export sentinel, got %v", runErr)
	}
	if generatedOptions.SigningStyle != "manual" {
		t.Fatalf("expected manual signing style, got %q", generatedOptions.SigningStyle)
	}
	if generatedOptions.TeamID != "TEAM123456" {
		t.Fatalf("expected team ID passthrough, got %q", generatedOptions.TeamID)
	}
}

func TestXcodeExportWaitKeepsArchiveBuildNumber(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	defer restore()

	archivePath := writeXcodeExportOptionsTestArchive(t)
	runXcodeExportPreflight = func(context.Context) error { return nil }
	wantErr := errors.New("stop after generation")
	d := newXcodeTestDeps(func() (*asc.Client, error) { return nil, wantErr })
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--archive-path", archivePath, "--wait"}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Exec(context.Background(), nil); !errors.Is(err, wantErr) {
		t.Fatalf("Exec() error = %v, want %v", err, wantErr)
	}
	generated, err := filepath.Glob(filepath.Join(filepath.Dir(archivePath), "*-ExportOptions-*.plist"))
	if err != nil || len(generated) != 1 {
		t.Fatalf("generated options = %v, %v, want one", generated, err)
	}
	data, err := os.ReadFile(generated[0])
	if err != nil {
		t.Fatal(err)
	}
	var options map[string]any
	if _, err := plist.Unmarshal(data, &options); err != nil {
		t.Fatal(err)
	}
	if options["manageAppVersionAndBuildNumber"] != false {
		t.Fatalf("options = %v, want Xcode to keep the build number", options)
	}
}

func TestXcodeExportThreadsReleaseTestingToImplicitGeneration(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	defer restore()

	archivePath := writeXcodeExportOptionsTestArchive(t)
	wantErr := errors.New("stop after generation")
	var generatedOptions localxcode.ExportOptionsGenerateOptions
	runGenerateExportOptions = func(_ context.Context, opts localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
		generatedOptions = opts
		return &localxcode.ExportOptionsGenerateResult{Path: opts.OutputPath}, nil
	}
	runExport = func(_ context.Context, _ localxcode.ExportOptions) (*localxcode.ExportResult, error) {
		return nil, wantErr
	}

	d := newXcodeTestDeps(nil)
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", archivePath,
		"--ipa-path", filepath.Join(t.TempDir(), "Demo.ipa"),
		"--method", "release-testing",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	runErr := cmd.Exec(context.Background(), nil)
	if !errors.Is(runErr, wantErr) {
		t.Fatalf("expected export sentinel, got %v", runErr)
	}
	if generatedOptions.Method != "release-testing" {
		t.Fatalf("generated method = %q, want release-testing", generatedOptions.Method)
	}
}

func TestXcodeExportRejectsReleaseTestingWithWaitBeforeSideEffects(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	defer restore()

	runXcodeExportPreflight = func(context.Context) error {
		t.Fatal("preflight must not run for release-testing with --wait")
		return nil
	}
	runGenerateExportOptions = func(context.Context, localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
		t.Fatal("generator must not run for release-testing with --wait")
		return nil, nil
	}

	d := newXcodeTestDeps(nil)
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", "Demo.xcarchive",
		"--ipa-path", filepath.Join(t.TempDir(), "Demo.ipa"),
		"--method", "release-testing",
		"--wait",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	runErr := cmd.Exec(context.Background(), nil)
	if !errors.Is(runErr, flag.ErrHelp) || !strings.Contains(runErr.Error(), "--wait cannot be combined with --method release-testing") {
		t.Fatalf("expected release-testing wait usage error, got %v", runErr)
	}
}

func TestXcodeExportRejectsInvalidMethodBeforeSideEffects(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		message string
	}{
		{name: "deprecated ad-hoc", args: []string{"--method", "ad-hoc"}, message: "use release-testing instead of deprecated ad-hoc"},
		{name: "deprecated development", args: []string{"--method", "development"}, message: "use debugging instead of deprecated development"},
		{name: "debugging wait", args: []string{"--method", "debugging", "--wait"}, message: "--wait cannot be combined with --method debugging"},
		{name: "manual debugging", args: []string{"--method", "debugging", "--signing-style", "manual"}, message: `manual signing export options generation does not support method "debugging"; write an ExportOptions.plist and pass it to asc xcode export --export-options`},
		{name: "manual enterprise", args: []string{"--method", "enterprise", "--signing-style", "manual"}, message: `manual signing export options generation does not support method "enterprise"; write an ExportOptions.plist and pass it to asc xcode export --export-options`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := overrideXcodeCommandTestHooks(t)
			defer restore()

			runXcodeExportPreflight = func(context.Context) error {
				t.Fatal("preflight must not run for an invalid method")
				return nil
			}
			runGenerateExportOptions = func(context.Context, localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
				t.Fatal("generator must not run for an invalid method")
				return nil, nil
			}

			d := newXcodeTestDeps(nil)
			cmd := newXcodeExportCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse(append([]string{
				"--archive-path", "Demo.xcarchive",
				"--ipa-path", filepath.Join(t.TempDir(), "Demo.ipa"),
			}, tc.args...)); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			runErr := cmd.Exec(context.Background(), nil)
			if !errors.Is(runErr, flag.ErrHelp) || !strings.Contains(runErr.Error(), tc.message) {
				t.Fatalf("expected usage error %q, got %v", tc.message, runErr)
			}
		})
	}
}

func TestXcodeExportRejectsGenerationFlagsWithExplicitOptions(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "method", args: []string{"--method", "release-testing"}},
		{name: "signing style", args: []string{"--signing-style", "automatic"}},
		{name: "team ID", args: []string{"--team-id", "TEAM123456"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := overrideXcodeCommandTestHooks(t)
			defer restore()

			runXcodeExportPreflight = func(context.Context) error {
				t.Fatal("preflight must not run for conflicting generation flags")
				return nil
			}
			runGenerateExportOptions = func(context.Context, localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
				t.Fatal("generator must not run for conflicting generation flags")
				return nil, nil
			}
			runExport = func(context.Context, localxcode.ExportOptions) (*localxcode.ExportResult, error) {
				t.Fatal("export must not run for conflicting generation flags")
				return nil, nil
			}

			args := []string{
				"--archive-path", "Demo.xcarchive",
				"--ipa-path", filepath.Join(t.TempDir(), "Demo.ipa"),
				"--export-options", "ExportOptions.plist",
			}
			args = append(args, tc.args...)
			d := newXcodeTestDeps(nil)
			cmd := newXcodeExportCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse(args); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			runErr := cmd.Exec(context.Background(), nil)
			if !errors.Is(runErr, flag.ErrHelp) || !strings.Contains(runErr.Error(), "--export-options cannot be combined with --method, --signing-style, or --team-id") {
				t.Fatalf("expected explicit-options conflict usage error, got %v", runErr)
			}
		})
	}
}

func TestXcodeExportRejectsInvalidSigningStyleBeforeSideEffects(t *testing.T) {
	for _, signingStyle := range []string{"heuristic", ""} {
		t.Run(fmt.Sprintf("value=%q", signingStyle), func(t *testing.T) {
			restore := overrideXcodeCommandTestHooks(t)
			defer restore()

			runXcodeExportPreflight = func(context.Context) error {
				t.Fatal("preflight must not run for an invalid signing style")
				return nil
			}
			runGenerateExportOptions = func(context.Context, localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
				t.Fatal("generator must not run for an invalid signing style")
				return nil, nil
			}

			d := newXcodeTestDeps(nil)
			cmd := newXcodeExportCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse([]string{
				"--archive-path", "Demo.xcarchive",
				"--ipa-path", filepath.Join(t.TempDir(), "Demo.ipa"),
				"--signing-style", signingStyle,
			}); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			runErr := cmd.Exec(context.Background(), nil)
			if !errors.Is(runErr, flag.ErrHelp) || !strings.Contains(runErr.Error(), "--signing-style must be one of: automatic, manual") {
				t.Fatalf("expected invalid signing-style usage error, got %v", runErr)
			}
		})
	}
}

func TestXcodeExportRejectsManagedXcodebuildFlagsBeforeSideEffects(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	t.Cleanup(restore)

	runXcodeExportPreflight = func(context.Context) error {
		t.Fatal("preflight must not run for a managed xcodebuild argument")
		return nil
	}
	runGenerateExportOptions = func(context.Context, localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
		t.Fatal("export options generation must not run for a managed xcodebuild argument")
		return nil, nil
	}
	runExport = func(context.Context, localxcode.ExportOptions) (*localxcode.ExportResult, error) {
		t.Fatal("export must not run for a managed xcodebuild argument")
		return nil, nil
	}

	d := newXcodeTestDeps(nil)
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", "Demo.xcarchive",
		"--ipa-path", "Demo.ipa",
		"--xcodebuild-flag=-exportPath=/tmp/elsewhere",
	}); err != nil {
		t.Fatalf("FlagSet.Parse() error = %v", err)
	}

	var runErr error
	stdout, stderr := captureCommandOutput(t, d, func() error {
		runErr = cmd.Exec(context.Background(), nil)
		return runErr
	})
	if !errors.Is(runErr, flag.ErrHelp) {
		t.Fatalf("Exec() error = %v, want usage error", runErr)
	}
	wantError := `--xcodebuild-flag cannot override asc-managed argument "-exportPath"`
	if runErr.Error() != wantError {
		t.Fatalf("Exec() error = %q, want %q", runErr.Error(), wantError)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, wantError) {
		t.Fatalf("stderr = %q, want managed-argument error", stderr)
	}
}

func TestXcodeExportAcceptsActionNamedAuthenticationValues(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	t.Cleanup(restore)

	wantErr := errors.New("reached Xcode preflight")
	runXcodeExportPreflight = func(context.Context) error { return wantErr }
	runGenerateExportOptions = func(context.Context, localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
		t.Fatal("export options generation ran after failed preflight")
		return nil, nil
	}
	runExport = func(context.Context, localxcode.ExportOptions) (*localxcode.ExportResult, error) {
		t.Fatal("export ran after failed preflight")
		return nil, nil
	}

	d := newXcodeTestDeps(nil)
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", "Demo.xcarchive",
		"--ipa-path", "Demo.ipa",
		"--xcodebuild-flag=-authenticationKeyPath",
		"--xcodebuild-flag=archive",
		"--xcodebuild-flag=-authenticationKeyID",
		"--xcodebuild-flag=build",
		"--xcodebuild-flag=-authenticationKeyIssuerID",
		"--xcodebuild-flag=clean",
		"--xcodebuild-flag=-authenticationKeyPath",
		"--xcodebuild-flag=-exportPath=AuthKey.p8",
	}); err != nil {
		t.Fatalf("FlagSet.Parse() error = %v", err)
	}

	runErr := cmd.Exec(context.Background(), nil)
	if !errors.Is(runErr, wantErr) {
		t.Fatalf("Exec() error = %v, want preflight sentinel", runErr)
	}
}

func TestXcodeExportRejectsExplicitlyEmptyTeamIDBeforeSideEffects(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	defer restore()

	runXcodeExportPreflight = func(context.Context) error {
		t.Fatal("preflight must not run for an empty team ID")
		return nil
	}
	runGenerateExportOptions = func(context.Context, localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
		t.Fatal("generator must not run for an empty team ID")
		return nil, nil
	}

	d := newXcodeTestDeps(nil)
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", "Demo.xcarchive",
		"--ipa-path", filepath.Join(t.TempDir(), "Demo.ipa"),
		"--team-id", "",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	runErr := cmd.Exec(context.Background(), nil)
	if !errors.Is(runErr, flag.ErrHelp) || !strings.Contains(runErr.Error(), "--team-id must not be empty") {
		t.Fatalf("expected empty team-id usage error, got %v", runErr)
	}
}

func TestXcodeExportPreflightsBeforeImplicitOptionGeneration(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	defer restore()

	wantErr := errors.New("preflight sentinel")
	outputParent := filepath.Join(t.TempDir(), "nested", "output")
	runXcodeExportPreflight = func(context.Context) error { return wantErr }
	runGenerateExportOptions = func(context.Context, localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
		t.Fatal("export options must not be generated before Xcode preflight succeeds")
		return nil, nil
	}

	d := newXcodeTestDeps(nil)
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", filepath.Join(t.TempDir(), "Demo.xcarchive"),
		"--ipa-path", filepath.Join(outputParent, "Demo.ipa"),
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), nil); !errors.Is(err, wantErr) {
		t.Fatalf("expected preflight error, got %v", err)
	}
	if _, err := os.Stat(outputParent); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Xcode preflight failure created IPA output parent: %v", err)
	}
}

func TestXcodeExportValidatesIPADestinationBeforeImplicitOptionGeneration(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ipaPath   func(*testing.T) string
		errorHint string
	}{
		{
			name:      "invalid extension",
			ipaPath:   func(t *testing.T) string { return filepath.Join(t.TempDir(), "Demo.zip") },
			errorHint: "must end with .ipa",
		},
		{
			name: "existing output without overwrite",
			ipaPath: func(t *testing.T) string {
				path := filepath.Join(t.TempDir(), "Demo.ipa")
				if err := os.WriteFile(path, []byte("existing"), 0o644); err != nil {
					t.Fatal(err)
				}
				return path
			},
			errorHint: "already exists",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := overrideXcodeCommandTestHooks(t)
			defer restore()

			runGenerateExportOptions = func(context.Context, localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
				t.Fatal("export options must not be generated for an unusable IPA destination")
				return nil, nil
			}
			d := newXcodeTestDeps(nil)
			cmd := newXcodeExportCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse([]string{
				"--archive-path", filepath.Join(t.TempDir(), "Demo.xcarchive") + string(filepath.Separator),
				"--ipa-path", tc.ipaPath(t),
			}); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			if err := cmd.Exec(context.Background(), nil); err == nil || !errors.Is(err, flag.ErrHelp) || !strings.Contains(err.Error(), tc.errorHint) {
				t.Fatalf("expected %q error, got %v", tc.errorHint, err)
			}
		})
	}
}

func TestXcodeExportWaitIgnoresUnusedIPAParent(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	defer restore()

	parent := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(parent, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantErr := errors.New("stop after generation")
	runGenerateExportOptions = func(_ context.Context, opts localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
		return &localxcode.ExportOptionsGenerateResult{Path: opts.OutputPath}, nil
	}
	isDirectUploadExportOptionsFn = func(string) bool { return true }
	runExport = func(context.Context, localxcode.ExportOptions) (*localxcode.ExportResult, error) {
		return nil, wantErr
	}

	d := newXcodeTestDeps(func() (*asc.Client, error) { return &asc.Client{}, nil })
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", filepath.Join(t.TempDir(), "Demo.xcarchive"),
		"--ipa-path", filepath.Join(parent, "Demo.ipa"),
		"--wait",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected export sentinel without touching the unused IPA parent, got %v", err)
	}
}

func TestXcodeExportWaitGeneratesUploadOptionsWhenPathIsOmitted(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	defer restore()

	archivePath := writeXcodeExportOptionsTestArchive(t)
	wantErr := errors.New("stop after generation")
	var generatedOptions localxcode.ExportOptionsGenerateOptions
	runGenerateExportOptions = func(_ context.Context, opts localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
		generatedOptions = opts
		return &localxcode.ExportOptionsGenerateResult{Path: opts.OutputPath}, nil
	}
	isDirectUploadExportOptionsFn = func(path string) bool {
		return path == generatedOptions.OutputPath
	}
	runExport = func(_ context.Context, _ localxcode.ExportOptions) (*localxcode.ExportResult, error) {
		return nil, wantErr
	}

	d := newXcodeTestDeps(func() (*asc.Client, error) { return &asc.Client{}, nil })
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", archivePath,
		"--ipa-path", filepath.Join(t.TempDir(), "Demo.ipa"),
		"--wait",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	runErr := cmd.Exec(context.Background(), nil)
	if !errors.Is(runErr, wantErr) {
		t.Fatalf("expected export sentinel, got %v", runErr)
	}
	if generatedOptions.Destination != "upload" {
		t.Fatalf("expected --wait generation destination upload, got %q", generatedOptions.Destination)
	}
	if generatedOptions.Overwrite {
		t.Fatal("implicit generation must not enable overwrite")
	}
}

func TestXcodeExportRejectsEmptyGeneratedOptionsResult(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result *localxcode.ExportOptionsGenerateResult
	}{
		{name: "nil result", result: nil},
		{name: "empty path", result: &localxcode.ExportOptionsGenerateResult{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := overrideXcodeCommandTestHooks(t)
			defer restore()

			archivePath := writeXcodeExportOptionsTestArchive(t)
			runGenerateExportOptions = func(_ context.Context, _ localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
				return tc.result, nil
			}
			runExport = func(_ context.Context, _ localxcode.ExportOptions) (*localxcode.ExportResult, error) {
				t.Fatal("export must not run with an empty generated options result")
				return nil, nil
			}

			d := newXcodeTestDeps(nil)
			cmd := newXcodeExportCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse([]string{
				"--archive-path", archivePath,
				"--ipa-path", filepath.Join(t.TempDir(), "Demo.ipa"),
			}); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			runErr := cmd.Exec(context.Background(), nil)
			if runErr == nil || !strings.Contains(runErr.Error(), "generator returned an empty path") {
				t.Fatalf("expected empty generator path error, got %v", runErr)
			}
		})
	}
}

func TestXcodeExportPreservesExplicitExportOptionsPath(t *testing.T) {
	restore := overrideXcodeCommandTestHooks(t)
	defer restore()

	archivePath := writeXcodeExportOptionsTestArchive(t)
	explicitPath := filepath.Join(t.TempDir(), "CustomExportOptions.plist")
	explicitData := []byte("custom export options must remain authoritative\n")
	if err := os.WriteFile(explicitPath, explicitData, 0o600); err != nil {
		t.Fatalf("WriteFile() explicit export options error: %v", err)
	}
	var got localxcode.ExportOptions
	runExport = func(_ context.Context, opts localxcode.ExportOptions) (*localxcode.ExportResult, error) {
		got = opts
		return &localxcode.ExportResult{ArchivePath: opts.ArchivePath, IPAPath: opts.IPAPath}, nil
	}

	d := newXcodeTestDeps(nil)
	cmd := newXcodeExportCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--archive-path", archivePath,
		"--export-options", explicitPath,
		"--ipa-path", filepath.Join(t.TempDir(), "Demo.ipa"),
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	var runErr error
	_, stderr := captureCommandOutput(t, d, func() error {
		runErr = cmd.Exec(context.Background(), nil)
		return runErr
	})
	if runErr != nil {
		t.Fatalf("Exec() error: %v\nstderr=%s", runErr, stderr)
	}
	if got.ExportOptions != explicitPath {
		t.Fatalf("expected explicit export options path %q, got %q", explicitPath, got.ExportOptions)
	}
	data, err := os.ReadFile(explicitPath)
	if err != nil {
		t.Fatalf("ReadFile() explicit export options error: %v", err)
	}
	if string(data) != string(explicitData) {
		t.Fatalf("explicit export options were modified: %q", data)
	}
}

func writeXcodeExportOptionsTestArchive(t *testing.T) string {
	t.Helper()

	archivePath := filepath.Join(t.TempDir(), "Demo.xcarchive")
	appPath := filepath.Join(archivePath, "Products", "Applications", "Demo.app")
	if err := os.MkdirAll(appPath, 0o755); err != nil {
		t.Fatalf("MkdirAll() archive app error: %v", err)
	}
	archiveInfo := map[string]any{
		"ApplicationProperties": map[string]any{
			"ApplicationPath":    "Applications/Demo.app",
			"CFBundleIdentifier": "com.example.demo",
			"Team":               "ARCHIVETEAM",
		},
	}
	appInfo := map[string]any{
		"CFBundleIdentifier":         "com.example.demo",
		"CFBundleShortVersionString": "1.2.3",
		"CFBundleVersion":            "42",
		"DTPlatformName":             "iphoneos",
	}
	writePlist := func(path string, value any) {
		t.Helper()
		data, err := plist.Marshal(value, plist.XMLFormat)
		if err != nil {
			t.Fatalf("plist.Marshal() error: %v", err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatalf("WriteFile() plist error: %v", err)
		}
	}
	writePlist(filepath.Join(archivePath, "Info.plist"), archiveInfo)
	writePlist(filepath.Join(appPath, "Info.plist"), appInfo)
	return archivePath
}
