package cmd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	xcodecli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/xcode"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

// installFailingXcodebuild routes trusted xcrun lookups to an xcodebuild that
// reports its version but fails every action like a broken project would, and
// to the given agvtool script when one is provided.
func installFailingXcodebuild(t *testing.T, agvtool string) {
	t.Helper()
	developerDir := t.TempDir()
	binDir := filepath.Join(developerDir, "usr", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error: %v", err)
	}
	xcodebuild := `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "-version" ]; then
    printf 'Xcode 26.0\nBuild version 17A324\n'
    exit 0
  fi
done
printf '/tmp/App/ContentView.swift:3:5: error: cannot find value in scope\n' >&2
printf '** ARCHIVE FAILED **\n' >&2
exit 65
`
	if err := os.WriteFile(filepath.Join(binDir, "xcodebuild"), []byte(xcodebuild), 0o755); err != nil {
		t.Fatalf("WriteFile() xcodebuild error: %v", err)
	}
	if agvtool != "" {
		if err := os.WriteFile(filepath.Join(binDir, "agvtool"), []byte(agvtool), 0o755); err != nil {
			t.Fatalf("WriteFile() agvtool error: %v", err)
		}
	}
	fakeXcrun := filepath.Join(t.TempDir(), "xcrun")
	xcrun := `#!/bin/sh
if [ "$1" = "--find" ]; then
  printf '%s\n' "$DEVELOPER_DIR/usr/bin/$2"
  exit 0
fi
exit 1
`
	if err := os.WriteFile(fakeXcrun, []byte(xcrun), 0o700); err != nil {
		t.Fatalf("WriteFile() xcrun error: %v", err)
	}
	t.Cleanup(localxcode.OverrideTrustedXcrunPathForTesting(fakeXcrun))
	t.Setenv("DEVELOPER_DIR", developerDir)
}

func TestRunXcodeLocalFailuresAreClassified(t *testing.T) {
	workDir := t.TempDir()
	projectPath := filepath.Join(workDir, "App.xcodeproj")
	if err := os.Mkdir(projectPath, 0o755); err != nil {
		t.Fatalf("Mkdir() project error: %v", err)
	}
	archivePath := filepath.Join(workDir, "Existing.xcarchive")
	if err := os.Mkdir(archivePath, 0o755); err != nil {
		t.Fatalf("Mkdir() archive error: %v", err)
	}
	exportOptions := filepath.Join(workDir, "ExportOptions.plist")
	if err := os.WriteFile(exportOptions, []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>method</key><string>app-store-connect</string></dict></plist>`), 0o600); err != nil {
		t.Fatalf("WriteFile() export options error: %v", err)
	}
	libraryArchive := filepath.Join(workDir, "Library.xcarchive")
	if err := os.Mkdir(libraryArchive, 0o755); err != nil {
		t.Fatalf("Mkdir() library archive error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(libraryArchive, "Info.plist"), []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>Name</key><string>Library</string></dict></plist>`), 0o600); err != nil {
		t.Fatalf("WriteFile() library archive error: %v", err)
	}
	unsignedArchive := filepath.Join(workDir, "Unsigned.xcarchive")
	unsignedApp := filepath.Join(unsignedArchive, "Products", "Applications", "App.app")
	if err := os.MkdirAll(unsignedApp, 0o755); err != nil {
		t.Fatalf("MkdirAll() unsigned archive error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(unsignedArchive, "Info.plist"), []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>ApplicationProperties</key><dict><key>ApplicationPath</key><string>Applications/App.app</string><key>CFBundleIdentifier</key><string>com.example.app</string></dict></dict></plist>`), 0o600); err != nil {
		t.Fatalf("WriteFile() unsigned archive error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(unsignedApp, "Info.plist"), []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.example.app</string><key>DTPlatformName</key><string>iphoneos</string></dict></plist>`), 0o600); err != nil {
		t.Fatalf("WriteFile() unsigned app error: %v", err)
	}
	unreadableIPA := filepath.Join(workDir, "Unreadable.ipa")
	if err := os.WriteFile(unreadableIPA, []byte("not a zip archive"), 0o600); err != nil {
		t.Fatalf("WriteFile() IPA error: %v", err)
	}
	emptyDir := t.TempDir()
	multiDir := t.TempDir()
	for _, name := range []string{"One.xcodeproj", "Two.xcodeproj"} {
		if err := os.Mkdir(filepath.Join(multiDir, name), 0o755); err != nil {
			t.Fatalf("Mkdir() error: %v", err)
		}
	}

	versionedDir := t.TempDir()
	versionedProject := filepath.Join(versionedDir, "Demo.xcodeproj")
	if err := os.Mkdir(versionedProject, 0o755); err != nil {
		t.Fatalf("Mkdir() error: %v", err)
	}
	pbxproj := `// !$*UTF8*$!
{ archiveVersion = 1; classes = {}; objectVersion = 77; objects = {
 111111111111111111111111 = {isa = PBXProject; attributes = {}; buildConfigurationList = 222222222222222222222222; targets = (333333333333333333333333,); };
 333333333333333333333333 = {isa = PBXNativeTarget; buildConfigurationList = 555555555555555555555555; buildPhases = (); dependencies = (); name = App; productName = App; productType = "com.apple.product-type.application"; };
 999999999999999999999991 = {isa = XCBuildConfiguration; buildSettings = {}; name = Release; };
 999999999999999999999993 = {isa = XCBuildConfiguration; buildSettings = { MARKETING_VERSION = 1.2.3; CURRENT_PROJECT_VERSION = 42; }; name = Release; };
 222222222222222222222222 = {isa = XCConfigurationList; buildConfigurations = (999999999999999999999991); defaultConfigurationName = Release; };
 555555555555555555555555 = {isa = XCConfigurationList; buildConfigurations = (999999999999999999999993); defaultConfigurationName = Release; };
}; rootObject = 111111111111111111111111; }
`
	if err := os.WriteFile(filepath.Join(versionedProject, "project.pbxproj"), []byte(pbxproj), 0o600); err != nil {
		t.Fatalf("WriteFile() project error: %v", err)
	}

	writeProject := func(name, contents string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), name)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatalf("Mkdir() error: %v", err)
		}
		if contents != "" {
			if err := os.WriteFile(filepath.Join(path, "project.pbxproj"), []byte(contents), 0o600); err != nil {
				t.Fatalf("WriteFile() project error: %v", err)
			}
		}
		return path
	}
	incompleteProject := writeProject("Stale.xcodeproj", "")
	conflictedProject := writeProject("Conflicted.xcodeproj", strings.Replace(pbxproj, " objects = {\n", " objects = {\n<<<<<<< HEAD\n", 1))
	legacyProject := writeProject("Legacy.xcodeproj", strings.Replace(pbxproj, "MARKETING_VERSION = 1.2.3; CURRENT_PROJECT_VERSION = 42; ", "", 1))
	mixedProject := writeProject("Mixed.xcodeproj", strings.NewReplacer(
		"targets = (333333333333333333333333,);", "targets = (333333333333333333333333, 444444444444444444444444,);",
		" 999999999999999999999991 =", ` 444444444444444444444444 = {isa = PBXNativeTarget; buildConfigurationList = 666666666666666666666666; buildPhases = (); dependencies = (); name = Tool; productName = Tool; productType = "com.apple.product-type.tool"; };
 999999999999999999999994 = {isa = XCBuildConfiguration; buildSettings = {}; name = Release; };
 666666666666666666666666 = {isa = XCConfigurationList; buildConfigurations = (999999999999999999999994); defaultConfigurationName = Release; };
 999999999999999999999991 =`,
	).Replace(pbxproj))
	debugOnlyProject := writeProject("DebugOnly.xcodeproj", strings.NewReplacer(
		"buildConfigurations = (999999999999999999999993);", "buildConfigurations = (999999999999999999999993, 999999999999999999999995);",
		"CURRENT_PROJECT_VERSION = 42; }; name = Release; };", `CURRENT_PROJECT_VERSION = 42; }; name = Debug; };
 999999999999999999999995 = {isa = XCBuildConfiguration; buildSettings = {}; name = Release; };`,
	).Replace(pbxproj))
	splitProject := writeProject("Split.xcodeproj", strings.NewReplacer(
		"targets = (333333333333333333333333,);", "targets = (333333333333333333333333, 444444444444444444444444,);",
		"buildConfigurations = (999999999999999999999993);", "buildConfigurations = (999999999999999999999993, 999999999999999999999995);",
		" 999999999999999999999991 =", ` 444444444444444444444444 = {isa = PBXNativeTarget; buildConfigurationList = 666666666666666666666666; buildPhases = (); dependencies = (); name = Tool; productName = Tool; productType = "com.apple.product-type.tool"; };
 999999999999999999999994 = {isa = XCBuildConfiguration; buildSettings = { MARKETING_VERSION = 1.2.3; CURRENT_PROJECT_VERSION = 42; }; name = Debug; };
 999999999999999999999995 = {isa = XCBuildConfiguration; buildSettings = {}; name = Debug; };
 999999999999999999999996 = {isa = XCBuildConfiguration; buildSettings = {}; name = Release; };
 666666666666666666666666 = {isa = XCConfigurationList; buildConfigurations = (999999999999999999999994, 999999999999999999999996); defaultConfigurationName = Release; };
 999999999999999999999991 =`,
	).Replace(pbxproj))
	agvtoolByTarget := "#!/bin/sh\nprintf 'Extension=1.0\\nWidget=1.0\\n'\n"
	agvtoolWithoutBuildNumber := "#!/bin/sh\nif [ \"$1\" = what-version ]; then exit 6; fi\nprintf '1.0\\n'\n"

	tests := []struct {
		name          string
		args          []string
		fakeXcode     bool
		noXcodebuild  bool
		agvtool       string
		wantStdout    bool
		wantStderr    string
		wantDiagnosis shared.DiagnosticCode
		wantParameter string
	}{
		{
			name:          "archive xcodebuild failure",
			args:          []string{"xcode", "archive", "--project", projectPath, "--scheme", "App", "--archive-path", filepath.Join(workDir, "out.xcarchive")},
			fakeXcode:     true,
			wantStderr:    "cannot find value in scope",
			wantDiagnosis: shared.DiagnosticDependencyFailed,
		},
		{
			name:          "export xcodebuild failure",
			args:          []string{"xcode", "export", "--archive-path", archivePath, "--export-options", exportOptions, "--ipa-path", filepath.Join(workDir, "out.ipa")},
			fakeXcode:     true,
			wantStderr:    "cannot find value in scope",
			wantDiagnosis: shared.DiagnosticDependencyFailed,
		},
		{
			name:          "archive when xcrun cannot find xcodebuild",
			args:          []string{"xcode", "archive", "--project", projectPath, "--scheme", "App", "--archive-path", filepath.Join(workDir, "out.xcarchive")},
			noXcodebuild:  true,
			wantStderr:    "xcodebuild not usable",
			wantDiagnosis: shared.DiagnosticDependencyFailed,
		},
		{
			name:          "export preflight when xcrun cannot find xcodebuild",
			args:          []string{"xcode", "export", "--archive-path", archivePath, "--ipa-path", filepath.Join(workDir, "out.ipa")},
			noXcodebuild:  true,
			wantStderr:    "xcodebuild not usable",
			wantDiagnosis: shared.DiagnosticDependencyFailed,
		},
		{
			name:          "archive into an existing result bundle",
			args:          []string{"xcode", "archive", "--project", projectPath, "--scheme", "App", "--archive-path", filepath.Join(workDir, "out.xcarchive"), "--result-bundle-path", archivePath},
			fakeXcode:     true,
			wantStderr:    "--result-bundle-path already exists",
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--result-bundle-path",
		},
		{
			name:          "archive source provenance outside a Git checkout",
			args:          []string{"xcode", "archive", "--project", projectPath, "--scheme", "App", "--archive-path", filepath.Join(workDir, "out.xcarchive"), "--source-provenance"},
			fakeXcode:     true,
			wantStderr:    "--source-provenance could not read the project checkout",
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--source-provenance",
		},
		{
			name:          "export-options generate over an existing file",
			args:          []string{"xcode", "export-options", "generate", "--archive-path", archivePath, "--output-path", exportOptions},
			wantStderr:    "export options path already exists; pass --overwrite to replace it",
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--output-path",
		},
		{
			name:          "export-options generate from an archive without an app",
			args:          []string{"xcode", "export-options", "generate", "--archive-path", libraryArchive, "--output-path", filepath.Join(workDir, "Generated.plist")},
			wantStderr:    "archive Info.plist missing ApplicationProperties",
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--archive-path",
		},
		{
			name:          "manual export-options generate from an archive without a provisioning profile",
			args:          []string{"xcode", "export-options", "generate", "--archive-path", unsignedArchive, "--signing-style", "manual", "--output-path", filepath.Join(workDir, "Manual.plist")},
			fakeXcode:     true,
			wantStderr:    "read iOS archive",
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--archive-path",
		},
		{
			name:          "validate an unreadable IPA",
			args:          []string{"xcode", "validate", "--ipa", unreadableIPA, "--api-key", "KEY", "--api-issuer", "ISSUER"},
			fakeXcode:     true,
			wantStderr:    "inspect IPA metadata before validation",
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--ipa",
		},
		{
			name:          "install an unreadable IPA",
			args:          []string{"xcode", "install", "--ipa", unreadableIPA, "--device-id", "DEVICE", "--output", "json"},
			fakeXcode:     true,
			wantStdout:    true,
			wantStderr:    "xcode install failed at profile-preflight (ipa_preflight_failed)",
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--ipa",
		},
		{
			name:          "version view without a project",
			args:          []string{"xcode", "version", "view", "--project-dir", emptyDir},
			wantStderr:    "Error: xcode version view: no .xcodeproj found in " + emptyDir,
			wantDiagnosis: shared.DiagnosticFileNotFound,
			wantParameter: "--project-dir",
		},
		{
			name:          "version view with a missing project",
			args:          []string{"xcode", "version", "view", "--project", filepath.Join(workDir, "Missing.xcodeproj")},
			wantStderr:    "Error: xcode version view: failed to read Xcode project " + filepath.Join(workDir, "Missing.xcodeproj"),
			wantDiagnosis: shared.DiagnosticFileNotFound,
			wantParameter: "--project",
		},
		{
			name:          "version edit with several projects",
			args:          []string{"xcode", "version", "edit", "--project-dir", multiDir, "--version", "1.2.3"},
			wantStderr:    "Error: xcode version edit: multiple .xcodeproj found in " + multiDir,
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--project",
		},
		{
			name:          "version view with an unknown target",
			args:          []string{"xcode", "version", "view", "--project", versionedProject, "--target", "Nope"},
			wantStderr:    `Error: xcode version view: target "Nope" not found`,
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--target",
		},
		{
			name:          "version edit with an unknown configuration",
			args:          []string{"xcode", "version", "edit", "--project", versionedProject, "--configuration", "Nope", "--build-number", "43"},
			wantStderr:    `configuration "Nope" not found`,
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--configuration",
		},
		{
			name:          "version edit with a build-setting reference",
			args:          []string{"xcode", "version", "edit", "--project", versionedProject, "--version", "$(MARKETING_VERSION)"},
			wantStderr:    "--version must be a static value without build-setting references",
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--version",
		},
		{
			name:          "version view with a project missing project.pbxproj",
			args:          []string{"xcode", "version", "view", "--project", incompleteProject},
			wantStderr:    "Stale.xcodeproj has no project.pbxproj; pass --project with a complete .xcodeproj",
			wantDiagnosis: shared.DiagnosticFileNotFound,
			wantParameter: "--project",
		},
		{
			name:          "version view through --project-dir with a project missing project.pbxproj",
			args:          []string{"xcode", "version", "view", "--project-dir", filepath.Dir(incompleteProject)},
			wantStderr:    "Stale.xcodeproj has no project.pbxproj; pass --project-dir with a directory containing a complete .xcodeproj",
			wantDiagnosis: shared.DiagnosticFileNotFound,
			wantParameter: "--project-dir",
		},
		{
			name:          "version view with an unparsable project.pbxproj",
			args:          []string{"xcode", "version", "view", "--project", conflictedProject},
			wantStderr:    "Error: xcode version view: parse " + filepath.Join(conflictedProject, "project.pbxproj"),
			wantDiagnosis: shared.DiagnosticFileInvalidFormat,
			wantParameter: "--project",
		},
		{
			name:          "version edit with a target that does not define version settings",
			args:          []string{"xcode", "version", "edit", "--project", mixedProject, "--version", "2.0.0"},
			wantStderr:    "not defined in targets Tool; use --target",
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--target",
		},
		{
			name:          "version edit with a configuration that does not define version settings",
			args:          []string{"xcode", "version", "edit", "--project", debugOnlyProject, "--version", "2.0.0"},
			wantStderr:    "not defined in configurations Release; use --configuration",
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--configuration",
		},
		{
			name:          "version edit with targets missing settings in different configurations",
			args:          []string{"xcode", "version", "edit", "--project", splitProject, "--version", "2.0.0"},
			wantStderr:    "no configuration defines them in every selected target; combine --target and --configuration",
			wantDiagnosis: shared.DiagnosticInvalidInput,
		},
		{
			name:          "scoped version bump without structured settings",
			args:          []string{"xcode", "version", "bump", "--project", legacyProject, "--target", "App", "--type", "build"},
			wantStderr:    "scoped bumps require structured Xcode build settings",
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--target",
		},
		{
			name:          "legacy version view with an unknown target",
			args:          []string{"xcode", "version", "view", "--project", legacyProject, "--target", "App"},
			fakeXcode:     true,
			agvtool:       agvtoolByTarget,
			wantStderr:    `target "App" not found in agvtool output (found Extension, Widget)`,
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--target",
		},
		{
			name:          "legacy version view without a build number",
			args:          []string{"xcode", "version", "view", "--project", legacyProject},
			fakeXcode:     true,
			agvtool:       agvtoolWithoutBuildNumber,
			wantStderr:    "CURRENT_PROJECT_VERSION is not set in this project; add it to the target build settings in Xcode",
			wantDiagnosis: shared.DiagnosticInvalidInput,
		},
		{
			name:          "legacy version edit without a build number setting",
			args:          []string{"xcode", "version", "edit", "--project", legacyProject, "--build-number", "5"},
			fakeXcode:     true,
			agvtool:       agvtoolWithoutBuildNumber,
			wantStderr:    "CURRENT_PROJECT_VERSION is not set in this project; add it to the target build settings in Xcode",
			wantDiagnosis: shared.DiagnosticInvalidInput,
		},
		{
			name:          "legacy remote build-number edit without a build number setting",
			args:          []string{"xcode", "version", "edit", "--project", legacyProject, "--version", "2.0.0", "--next-build-number", "--app", "123456789"},
			fakeXcode:     true,
			agvtool:       agvtoolWithoutBuildNumber,
			wantStderr:    "validate local mutation: failed to read build number: exit status 6: CURRENT_PROJECT_VERSION is not set in this project",
			wantDiagnosis: shared.DiagnosticInvalidInput,
		},
	}
	ascRequests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ascRequests++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	client := newHTTPStatusTestClient(t, server.URL)
	t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			ascRequests = 0
			if test.fakeXcode {
				// asc refuses Xcode tool commands off macOS before running them.
				if runtime.GOOS != "darwin" {
					t.Skip("xcodebuild failures require macOS")
				}
				installFailingXcodebuild(t, test.agvtool)
			}
			if test.noXcodebuild {
				if runtime.GOOS != "darwin" {
					t.Skip("xcodebuild lookups require macOS")
				}
				fakeXcrun := filepath.Join(t.TempDir(), "xcrun")
				if err := os.WriteFile(fakeXcrun, []byte("#!/bin/sh\nprintf 'xcrun: error: unable to find utility \"xcodebuild\"\\n' >&2\nexit 72\n"), 0o700); err != nil {
					t.Fatalf("WriteFile() xcrun error: %v", err)
				}
				t.Cleanup(localxcode.OverrideTrustedXcrunPathForTesting(fakeXcrun))
				t.Setenv("DEVELOPER_DIR", t.TempDir())
			}

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				gotExitCode = exitCode
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "4.0.0"); code != ExitError {
					t.Errorf("Run() exit code = %d, want %d", code, ExitError)
				}
			})

			if ascRequests != 0 {
				t.Fatalf("App Store Connect requests = %d, want none before the local failure", ascRequests)
			}
			if !test.wantStdout && stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if gotExitCode != ExitError ||
				gotContext.OutcomeKind != telemetry.OutcomeExpectedNegative ||
				gotContext.DiagnosticCode != string(test.wantDiagnosis) ||
				gotContext.FailureParameter != test.wantParameter {
				t.Fatalf("telemetry exit=%d context=%+v, want expected_negative %s on %q", gotExitCode, gotContext, test.wantDiagnosis, test.wantParameter)
			}
		})
	}
}

func TestRunXcodeRefusesNonMacOSHostsBeforeRunningTools(t *testing.T) {
	t.Cleanup(xcodecli.SetCommandGOOSForTesting("linux"))
	emptyDir := t.TempDir()

	tests := []struct {
		args          []string
		wantStderr    string
		wantDiagnosis shared.DiagnosticCode
	}{
		{args: []string{"xcode", "build"}, wantStderr: "asc xcode build runs only on macOS with Xcode installed", wantDiagnosis: shared.DiagnosticDependencyFailed},
		{args: []string{"xcode", "test"}, wantStderr: "asc xcode test runs only on macOS with Xcode installed", wantDiagnosis: shared.DiagnosticDependencyFailed},
		{args: []string{"xcode", "test", "junit"}, wantStderr: "asc xcode test junit runs only on macOS with Xcode installed", wantDiagnosis: shared.DiagnosticDependencyFailed},
		{args: []string{"xcode", "test-destinations"}, wantStderr: "asc xcode test-destinations runs only on macOS with Xcode installed", wantDiagnosis: shared.DiagnosticDependencyFailed},
		{args: []string{"xcode", "archive"}, wantStderr: "asc xcode archive runs only on macOS with Xcode installed", wantDiagnosis: shared.DiagnosticDependencyFailed},
		{args: []string{"xcode", "export"}, wantStderr: "asc xcode export runs only on macOS with Xcode installed", wantDiagnosis: shared.DiagnosticDependencyFailed},
		{args: []string{"xcode", "devices"}, wantStderr: "asc xcode devices runs only on macOS with Xcode installed", wantDiagnosis: shared.DiagnosticDependencyFailed},
		{args: []string{"xcode", "install"}, wantStderr: "asc xcode install runs only on macOS with Xcode installed", wantDiagnosis: shared.DiagnosticDependencyFailed},
		{args: []string{"xcode", "install-simulator"}, wantStderr: "asc xcode install-simulator runs only on macOS with Xcode installed", wantDiagnosis: shared.DiagnosticDependencyFailed},
		{args: []string{"xcode", "doctor"}, wantStderr: "asc xcode doctor runs only on macOS with Xcode installed", wantDiagnosis: shared.DiagnosticDependencyFailed},
		{args: []string{"xcode", "validate"}, wantStderr: "asc xcode validate runs only on macOS with Xcode installed", wantDiagnosis: shared.DiagnosticDependencyFailed},
		{args: []string{"xcode", "version", "view", "--project-dir", emptyDir}, wantStderr: "no .xcodeproj found", wantDiagnosis: shared.DiagnosticFileNotFound},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			_, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "4.0.0"); code != ExitError {
					t.Errorf("Run() exit code = %d, want %d", code, ExitError)
				}
			})

			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if gotContext.OutcomeKind != telemetry.OutcomeExpectedNegative || gotContext.DiagnosticCode != string(test.wantDiagnosis) {
				t.Fatalf("telemetry context = %+v, want expected_negative %s", gotContext, test.wantDiagnosis)
			}
		})
	}
}
