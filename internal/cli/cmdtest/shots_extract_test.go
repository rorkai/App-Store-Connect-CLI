package cmdtest

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shots"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

// extractManifestFixture is trimmed from the manifest.json that
// `xcresulttool export attachments` wrote on Xcode 27.3 for a UI test plan with
// an English and a Turkish configuration. The entries after testHome() reuse
// its shape for a retried test, a clashing name, and a hostile name.
const extractManifestFixture = `[
  {"testIdentifier": "ShotTests/testHome()", "attachments": [
    {"configurationName": "English", "deviceId": "7F91AD01", "deviceName": "iPhone 17 Pro", "exportedFileName": "5F7612EA.png", "isAssociatedWithFailure": false, "suggestedHumanReadableName": "01-home_0_FB434DE7-CFBA-4882-A2CB-61C35250E354.png", "timestamp": 1798640535.021},
    {"configurationName": "English", "deviceId": "7F91AD01", "deviceName": "iPhone 17 Pro", "exportedFileName": "DB17D622.jpeg", "isAssociatedWithFailure": false, "suggestedHumanReadableName": "Screenshot 2026-12-30 at 07.52.12 PM.jpeg", "timestamp": 1798640532.265},
    {"configurationName": "Turkish", "deviceId": "7F91AD01", "deviceName": "iPhone 17 Pro", "exportedFileName": "2100451E.png", "isAssociatedWithFailure": false, "suggestedHumanReadableName": "01-home_0_3F6413A9-3C7C-4B21-9434-3BCE83EE9101.png", "timestamp": 1798640661.536},
    {"configurationName": "Turkish", "deviceId": "7F91AD01", "deviceName": "iPhone 17 Pro", "exportedFileName": "E94520BE.jpeg", "isAssociatedWithFailure": true, "suggestedHumanReadableName": "Screenshot 2026-12-30 at 07.54.21 PM.jpeg", "timestamp": 1798640661.538}
  ]},
  {"testIdentifier": "ShotTests/testRetried()", "attachments": [
    {"configurationName": "Turkish", "deviceId": "7F91AD01", "deviceName": "iPhone 17 Pro", "repetitionNumber": 1, "exportedFileName": "first.png", "isAssociatedWithFailure": false, "suggestedHumanReadableName": "02-list_0_3F6413A9-3C7C-4B21-9434-3BCE83EE9102.png"},
    {"configurationName": "Turkish", "deviceId": "7F91AD01", "deviceName": "iPhone 17 Pro", "repetitionNumber": 2, "exportedFileName": "second.png", "isAssociatedWithFailure": false, "suggestedHumanReadableName": "02-list_0_3F6413A9-3C7C-4B21-9434-3BCE83EE9103.png"},
    {"configurationName": "Turkish", "deviceId": "7F91AD01", "deviceName": "iPhone 17 Pro", "repetitionNumber": 2, "exportedFileName": "clash.png", "isAssociatedWithFailure": false, "suggestedHumanReadableName": "01-Home_0_3F6413A9-3C7C-4B21-9434-3BCE83EE9104.png"},
    {"configurationName": "Turkish", "deviceId": "7F91AD01", "deviceName": "iPhone 17 Pro", "repetitionNumber": 2, "exportedFileName": "hostile.png", "isAssociatedWithFailure": false, "suggestedHumanReadableName": "../../../escape_0_3F6413A9-3C7C-4B21-9434-3BCE83EE9105.png"}
  ]}
]`

// installFakeAttachmentExport stands in for xcrun: it writes manifest and one
// file per exported attachment, whose content is its exported name.
func installFakeAttachmentExport(t *testing.T, manifest string) (argsFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script in place of xcrun")
	}
	source := t.TempDir()
	var tests []struct {
		Attachments []struct {
			ExportedFileName string `json:"exportedFileName"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(manifest), &tests); err != nil {
		t.Fatal(err)
	}
	for _, test := range tests {
		for _, attachment := range test.Attachments {
			if name := attachment.ExportedFileName; filepath.Base(name) == name {
				writeExtractFile(t, filepath.Join(source, name), name)
			}
		}
	}
	writeExtractFile(t, filepath.Join(source, "manifest.json"), manifest)
	bin := t.TempDir()
	argsFile = filepath.Join(bin, "args")
	fake := filepath.Join(bin, "xcrun")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\nwhile [ \"$1\" != --output-path ]; do shift; done\ncp '" + source + "'/* \"$2\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(localxcode.OverrideTrustedXcrunPathForTesting(fake))
	t.Cleanup(shots.SetHostGOOS("darwin"))
	return argsFile
}

func writeExtractFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestScreenshotsExtractWritesUploadLayoutPerLocale(t *testing.T) {
	argsFile := installFakeAttachmentExport(t, extractManifestFixture)
	bundle, parent := t.TempDir(), t.TempDir()
	outputDir := filepath.Join(parent, "shots")
	args := []string{
		"screenshots", "extract", "--xcresult", bundle, "--output-dir", outputDir,
		"--test-id", "ShotTests", "--locale-map", "Turkish=tr", "--output", "json",
	}

	stdout, stderr, err := runRootWithDeps(t, nil, args...)
	if err != nil {
		t.Fatalf("run error = %v (stderr %q)", err, stderr)
	}
	var result asc.ScreenshotsExtractResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	want := []struct{ path, content, locale string }{
		{"English/iPhone 17 Pro/01-home.png", "5F7612EA.png", ""},
		{"tr/iPhone 17 Pro/01-Home.png", "clash.png", "tr"},
		{"tr/iPhone 17 Pro/01-home-2.png", "2100451E.png", "tr"},
		{"tr/iPhone 17 Pro/02-list.png", "second.png", "tr"},
		{"tr/iPhone 17 Pro/_____escape.png", "hostile.png", "tr"},
	}
	if len(result.Screenshots) != len(want) {
		t.Fatalf("screenshots = %+v, want %d", result.Screenshots, len(want))
	}
	for i, shot := range result.Screenshots {
		wantPath := filepath.Join(outputDir, filepath.FromSlash(want[i].path))
		if shot.Path != wantPath || shot.Locale != want[i].locale {
			t.Errorf("screenshot %d = %+v, want path %q and locale %q", i, shot, wantPath, want[i].locale)
			continue
		}
		if content, err := os.ReadFile(shot.Path); err != nil || string(content) != want[i].content {
			t.Errorf("%s = %q, %v; want %q", shot.Path, content, err, want[i].content)
		}
	}
	if want := (asc.ScreenshotsExtractSkipped{Automatic: 1, Failure: 1, EarlierAttempts: 1}); result.Skipped != want {
		t.Errorf("skipped = %+v, want %+v", result.Skipped, want)
	}
	if passed, err := os.ReadFile(argsFile); err != nil || !slices.Contains(strings.Split(string(passed), "\n"), "--test-id=ShotTests") {
		t.Errorf("xcrun arguments = %q, %v; want --test-id=ShotTests", passed, err)
	}

	existing := filepath.Join(outputDir, "tr", "iPhone 17 Pro", "02-list.png")
	if err := os.RemoveAll(filepath.Join(outputDir, "English")); err != nil {
		t.Fatal(err)
	}
	writeExtractFile(t, existing, "mine")
	_, _, err = runRootWithDeps(t, nil, args...)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second run error = %v, want already exists", err)
	}
	if content, _ := os.ReadFile(existing); string(content) != "mine" {
		t.Errorf("existing file was overwritten with %q", content)
	}
	if _, err := os.Stat(filepath.Join(outputDir, "English")); !os.IsNotExist(err) {
		t.Errorf("refused run wrote files: %v", err)
	}
}

func TestScreenshotsExtractSelectsAttemptsAndNames(t *testing.T) {
	const suffix = "_0_3F6413A9-3C7C-4B21-9434-3BCE83EE9101.png"
	attachment := func(name, file string, repetition int) string {
		return fmt.Sprintf(`{"configurationName": "English", "deviceId": "A", "deviceName": "iPhone", "repetitionNumber": %d, "exportedFileName": %q, "suggestedHumanReadableName": %q, "isAssociatedWithFailure": false}`, repetition, file, name+suffix)
	}
	test := func(target string, attachments ...string) string {
		return `{"testIdentifier": "ShotTests/testHome()", "testIdentifierURL": "test://com.apple.xcode/Demo/` + target + `/ShotTests/testHome", "attachments": [` + strings.Join(attachments, ",") + `]}`
	}
	tests := []struct {
		name     string
		manifest string
		args     []string
		want     map[string]string
	}{
		{
			"name filter does not bring back an earlier attempt",
			"[" + test("UITests", attachment("01-home", "stale.png", 1), attachment("02-list", "list.png", 2)) + "," +
				test("OtherTests", attachment("01-other", "other.png", 1)) + "]",
			[]string{"--name-pattern", "01-*.png"},
			map[string]string{"01-other.png": "other.png"},
		},
		{
			"a retry in one target keeps the same test of another target",
			"[" + test("UITests", attachment("home", "first.png", 1), attachment("home", "retry.png", 2)) + "," +
				test("OtherTests", attachment("other", "other.png", 1)) + "]",
			nil,
			map[string]string{"home.png": "retry.png", "other.png": "other.png"},
		},
		{
			"composed and decomposed names are one file on macOS",
			"[" + test("UITests", attachment("caf\u00e9", "composed.png", 0), attachment("cafe\u0301", "decomposed.png", 0)) + "]",
			nil,
			map[string]string{"cafe\u0301.png": "decomposed.png", "caf\u00e9-2.png": "composed.png"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			installFakeAttachmentExport(t, test.manifest)
			args := append([]string{"screenshots", "extract", "--xcresult", t.TempDir(), "--output-dir", filepath.Join(t.TempDir(), "shots"), "--output", "json"}, test.args...)
			stdout, _, err := runRootWithDeps(t, nil, args...)
			if err != nil {
				t.Fatal(err)
			}
			var result asc.ScreenshotsExtractResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, shot := range result.Screenshots {
				content, err := os.ReadFile(shot.Path)
				if err != nil {
					t.Fatal(err)
				}
				got[filepath.Base(shot.Path)] = string(content)
			}
			if !maps.Equal(got, test.want) {
				t.Errorf("screenshots = %+q, want %+q", got, test.want)
			}
		})
	}
}

func TestScreenshotsExtractRefusesUnusableInput(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		args     []string
		wantErr  string
	}{
		{"configuration not in the bundle", extractManifestFixture, []string{"--locale-map", "French=fr-FR"}, `without a matching screenshot: ["French"]; configurations with one: ["English" "Turkish"]`},
		{"mapped configuration with only other attachments", strings.Replace(extractManifestFixture, `"English", "deviceId": "7F91AD01", "deviceName": "iPhone 17 Pro", "exportedFileName": "5F7612EA.png", "isAssociatedWithFailure": false`, `"English", "deviceId": "7F91AD01", "deviceName": "iPhone 17 Pro", "exportedFileName": "5F7612EA.png", "isAssociatedWithFailure": true`, 1), []string{"--locale-map", "English=en-US", "--locale-map", "Turkish=tr"}, `without a matching screenshot: ["English"]`},
		{"nothing selected", extractManifestFixture, []string{"--name-pattern", "99-*.png"}, "no matching screenshots"},
		{"export is missing a listed file", strings.Replace(extractManifestFixture, `"second.png"`, `"sub/missing.png"`, 1), nil, "read exported attachment"},
		{"exported name leaves the export directory", strings.Replace(extractManifestFixture, `"5F7612EA.png"`, `"../../secret.png"`, 1), nil, "read exported attachment"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			installFakeAttachmentExport(t, test.manifest)
			outputDir := filepath.Join(t.TempDir(), "shots")
			args := append([]string{"screenshots", "extract", "--xcresult", t.TempDir(), "--output-dir", outputDir}, test.args...)
			stdout, _, err := runRootWithDeps(t, nil, args...)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) || stdout != "" {
				t.Fatalf("stdout = %q, error = %v, want %q", stdout, err, test.wantErr)
			}
			if _, err := os.Stat(outputDir); !os.IsNotExist(err) {
				t.Errorf("refused run wrote to the output directory: %v", err)
			}
			if diagnostic, _ := shared.DiagnosticFromError(err); diagnostic.Parameter == "--output-dir" {
				t.Errorf("diagnostic = %+v, but --output-dir is fine", diagnostic)
			}
		})
	}
}

func TestScreenshotsExtractUsageErrors(t *testing.T) {
	t.Cleanup(shots.SetHostGOOS("darwin"))
	base := []string{"screenshots", "extract", "--xcresult", "Test.xcresult", "--output-dir", "shots"}
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"missing bundle", []string{"screenshots", "extract", "--output-dir", "shots"}, "--xcresult is required"},
		{"missing output", base[:4], "--output-dir is required"},
		{"map without locale", append(slices.Clone(base), "--locale-map", "Turkish"), "--locale-map must be CONFIGURATION=LOCALE"},
		{"unknown locale", append(slices.Clone(base), "--locale-map", "Turkish=xx"), `unsupported locale "xx"`},
		{"shared locale", append(slices.Clone(base), "--locale-map", "Light=tr", "--locale-map", "Dark=tr"), "the same locale tr"},
		{"blank test", append(slices.Clone(base), "--test-id", " "), "--test-id must not be empty"},
		{"blank pattern", append(slices.Clone(base), "--name-pattern", ""), "--name-pattern must not be empty"},
		{"bad glob", append(slices.Clone(base), "--name-pattern", "["), "is not a valid glob"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExit(t, test.args, test.wantErr)
		})
	}
}

func TestScreenshotsExtractRefusesOtherPlatforms(t *testing.T) {
	t.Cleanup(shots.SetHostGOOS("linux"))
	_, _, err := runRootWithDeps(t, nil, "screenshots", "extract", "--xcresult", "Test.xcresult", "--output-dir", "shots")
	if err == nil || err.Error() != "asc screenshots extract runs only on macOS with Xcode installed" {
		t.Fatalf("error = %v", err)
	}
}
