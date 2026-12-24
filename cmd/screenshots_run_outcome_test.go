package cmd

import (
	"path/filepath"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shots"
)

func TestRunScreenshotsPreflightFailuresAreClassified(t *testing.T) {
	dir := t.TempDir()
	plan := writeLocalInputFixture(t, filepath.Join(dir, "plan.json"), `{"version":1,"app":{"bundle_id":"com.example.app"},"steps":[{"action":"tap","label":"Ready"}]}`)
	malformed := writeLocalInputFixture(t, filepath.Join(dir, "malformed.json"), "{")
	invalid := writeLocalInputFixture(t, filepath.Join(dir, "invalid.json"), `{"app":{"bundle_id":"com.example.app"},"steps":[]}`)
	launch := writeLocalInputFixture(t, filepath.Join(dir, "launch.json"), `{"app":{"bundle_id":"com.example.app"},"steps":[{"action":"launch"}]}`)
	for _, test := range []struct {
		name, path, override, goos, message string
		code                                shared.DiagnosticCode
		parameter                           string
	}{
		{"missing plan", filepath.Join(dir, "missing.json"), "", "darwin", "read plan:", shared.DiagnosticFileNotFound, "--plan"},
		{"malformed plan", malformed, "", "darwin", "parse plan JSON:", shared.DiagnosticFileInvalidFormat, "--plan"},
		{"invalid plan", invalid, "", "darwin", "at least one step is required", shared.DiagnosticInvalidInput, "--plan"},
		{"invalid override", plan, "invalid/id", "darwin", `app.bundle_id "invalid/id" contains invalid characters`, shared.DiagnosticInvalidInput, "--bundle-id"},
		{"missing AXe", plan, "", "darwin", "AXe is required by step 1 (tap)", shared.DiagnosticDependencyFailed, ""},
		{"missing xcrun", launch, "", "darwin", "find booted simulator: simulator inventory could not be read", shared.DiagnosticDependencyFailed, ""},
		{"no simulators on this platform", plan, "", "linux", "iOS simulators run only on macOS; current platform is linux\nHint: Run this command on a Mac with Xcode and AXe installed.\n", shared.DiagnosticDependencyFailed, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Cleanup(shots.SetHostGOOS(test.goos))
			args := []string{"screenshots", "run", "--plan", test.path}
			if test.override != "" {
				args = append(args, "--bundle-id", test.override)
			}
			runLocalInputOutcomeCase(t, localInputOutcomeCase{
				args:             args,
				env:              map[string]string{"PATH": dir},
				wantStderrPrefix: "Error: screenshots run: " + test.message,
				wantDiagnosis:    test.code,
				wantParameter:    test.parameter,
			})
		})
	}
}
