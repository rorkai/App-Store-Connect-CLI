package cmdtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/screenshots"
)

func TestShotsRun_FailureReceipt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixtures require a Unix PATH")
	}
	binDir := t.TempDir()
	writeShotsMatrixExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
printf '%s\n' '{"devices":{"runtime":[{"udid":"fixture-udid","state":"Booted","isAvailable":true}]}}'
`)
	writeShotsMatrixExecutable(t, filepath.Join(binDir, "axe"), `#!/bin/sh
if [ "$1" = "list-simulators" ]; then exit 0; fi
printf '%s\n' "$1" >> "$AXE_CALL_LOG"
if [ "$1" = "type" ]; then
  echo 'fixture typing failure' >&2
  exit 7
fi
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	const failingSteps = `[{"action":"tap","label":"Ready"},{"action":"type","text":"hello"},{"action":"tap","label":"Done"}]`
	for _, test := range []struct {
		name          string
		steps         string
		wantReceipt   bool
		outputFailure bool
		wantError     string
	}{
		{"execution", failingSteps, true, false, "step 2 (type): axe: exit status 7"},
		{"output failure", failingSteps, true, true, "step 2 (type): axe: exit status 7"},
		{"validation", `[{"action":"tap","label":"Ready"},{"action":"type"}]`, false, false, "steps[2] type requires text"},
	} {
		t.Run(test.name, func(t *testing.T) {
			callLog := filepath.Join(t.TempDir(), "calls")
			t.Setenv("AXE_CALL_LOG", callLog)
			planPath := filepath.Join(t.TempDir(), "plan.json")
			writeFile(t, planPath, `{"version":1,"app":{"bundle_id":"com.example.app","udid":"fixture-udid"},"steps":`+test.steps+`}`)
			d, stdoutBuf, stderrBuf := newTestDeps(t, nil)
			if test.outputFailure {
				reader, writer := io.Pipe()
				_ = reader.Close()
				t.Cleanup(func() { _ = writer.Close() })
				d.IO.Out = writer
			}
			code := rootcmd.RunWithDeps([]string{
				"screenshots", "run", "--plan", planPath,
				"--output-dir", filepath.Join(t.TempDir(), "output"), "--output", "json",
			}, "1.2.3", d)
			stdout, stderr := stdoutBuf.String(), stderrBuf.String()
			if strings.Contains(stdout+stderr, "fixture typing failure") {
				t.Fatal("child output escaped into the receipt or error")
			}
			if code != rootcmd.ExitError || !strings.Contains(stderr, "Error: screenshots run: "+test.wantError) {
				t.Fatalf("exit = %d, stderr = %q; want failure with %q", code, stderr, test.wantError)
			}
			calls, err := os.ReadFile(callLog)
			if !test.wantReceipt {
				if stdout != "" || !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("validation stdout = %q, calls = %q, log error = %v; want no receipt or device calls", stdout, calls, err)
				}
				return
			}
			if err != nil || string(calls) != "tap\ntype\n" {
				t.Fatalf("calls = %q, error = %v; want execution to stop at the failed step", calls, err)
			}
			if test.outputFailure {
				if !strings.Contains(stderr, io.ErrClosedPipe.Error()) {
					t.Fatalf("stderr = %q, want both execution and output errors", stderr)
				}
				return
			}
			var result screenshots.RunResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("decode partial receipt: %v; stdout = %q", err, stdout)
			}
			if len(result.Steps) != 2 || result.Steps[0].Index != 1 || result.Steps[0].Action != "tap" || result.Steps[0].Status != "ok" ||
				result.Steps[1].Index != 2 || result.Steps[1].Action != "type" || result.Steps[1].Status != "error" ||
				result.Steps[1].Error != "axe: exit status 7" {
				t.Fatalf("partial receipt steps = %+v, want completed tap and failed type with original cause", result.Steps)
			}
		})
	}
}

func TestShotsRun_MissingPlanFile(t *testing.T) {
	root, _, rootStderr := shotsRootWithDeps(t)
	missing := filepath.Join(t.TempDir(), "does-not-exist.json")

	if err := root.Parse([]string{"screenshots", "run", "--plan", missing}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	err := root.Run(context.Background())
	if err == nil {
		t.Fatal("expected error for missing plan file")
	}
	if !errors.Is(err, screenshots.ErrPlanRead) {
		t.Fatalf("expected ErrPlanRead, got: %v", err)
	}
	stderr := rootStderr.String()

	if stderr != "" {
		t.Fatalf("expected empty stderr for runtime error, got %q", stderr)
	}
}

func TestShotsRun_InvalidPlanJSON(t *testing.T) {
	root, _, rootStderr := shotsRootWithDeps(t)
	path := filepath.Join(t.TempDir(), "invalid.json")
	writeFile(t, path, "{invalid")

	if err := root.Parse([]string{"screenshots", "run", "--plan", path}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	err := root.Run(context.Background())
	if err == nil {
		t.Fatal("expected error for invalid plan")
	}
	if !errors.Is(err, screenshots.ErrPlanParseJSON) {
		t.Fatalf("expected ErrPlanParseJSON, got: %v", err)
	}
	stderr := rootStderr.String()

	if stderr != "" {
		t.Fatalf("expected empty stderr for runtime error, got %q", stderr)
	}
}

func TestShotsRunPreservesWhitespacePlanPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows trims trailing spaces from path components")
	}
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	planPath := filepath.Join(t.TempDir(), "screenshots.json ")
	writeFile(t, planPath, `{
  "version": 1,
  "app": {"bundle_id": "com.example.app", "output_dir": "`+filepath.Join(t.TempDir(), "raw")+`"},
  "steps": [{"action": "wait", "duration_ms": 1}]
}`)

	root, rootStdout, rootStderr := shotsRootWithDeps(t)
	if err := root.Parse([]string{"screenshots", "run", "--plan", planPath, "--output", "json"}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if err := root.Run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	stdout, stderr := rootStdout.String(), rootStderr.String()
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"bundle_id":"com.example.app"`) {
		t.Fatalf("expected structured run output from literal plan path, got %q", stdout)
	}
}

func TestShotsRun_ValidWaitPlan_WithJSONCComments(t *testing.T) {
	root, rootStdout, rootStderr := shotsRootWithDeps(t)
	outDir := filepath.Join(t.TempDir(), "shots")
	planPath := filepath.Join(t.TempDir(), "screenshots.json")
	writeFile(t, planPath, `{
  // JSONC comments are allowed in screenshot plans.
  "version": 1,
  "app": {
    "bundle_id": "com.example.app",
    "output_dir": "`+outDir+`" // where PNGs go
  },
  "steps": [
    { "action": "wait", "duration_ms": 1 } // no external dependencies
  ]
}`)

	if err := root.Parse([]string{"screenshots", "run", "--plan", planPath, "--output", "json"}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	if err := root.Run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	stdout, stderr := rootStdout.String(), rootStderr.String()

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var result struct {
		BundleID string `json:"bundle_id"`
		UDID     string `json:"udid"`
		Steps    []struct {
			Action string `json:"action"`
			Status string `json:"status"`
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v\nstdout=%q", err, stdout)
	}
	if result.BundleID != "com.example.app" {
		t.Fatalf("unexpected bundle_id: %q", result.BundleID)
	}
	if result.UDID != "booted" {
		t.Fatalf("expected default udid booted, got %q", result.UDID)
	}
	if len(result.Steps) != 1 || result.Steps[0].Action != "wait" || result.Steps[0].Status != "ok" {
		t.Fatalf("unexpected step results: %+v", result.Steps)
	}
}

func TestShotsRun_ValidWaitPlan(t *testing.T) {
	root, rootStdout, rootStderr := shotsRootWithDeps(t)
	outDir := filepath.Join(t.TempDir(), "shots")
	planPath := filepath.Join(t.TempDir(), "screenshots.json")
	writeFile(t, planPath, `{
  "version": 1,
  "app": {
    "bundle_id": "com.example.app",
    "output_dir": "`+outDir+`"
  },
  "steps": [
    { "action": "wait", "duration_ms": 1 }
  ]
}`)

	if err := root.Parse([]string{"screenshots", "run", "--plan", planPath, "--output", "json"}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	if err := root.Run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	stdout, stderr := rootStdout.String(), rootStderr.String()

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var result struct {
		BundleID string `json:"bundle_id"`
		UDID     string `json:"udid"`
		Steps    []struct {
			Action string `json:"action"`
			Status string `json:"status"`
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v\nstdout=%q", err, stdout)
	}
	if result.BundleID != "com.example.app" {
		t.Fatalf("unexpected bundle_id: %q", result.BundleID)
	}
	if result.UDID != "booted" {
		t.Fatalf("expected default udid booted, got %q", result.UDID)
	}
	if len(result.Steps) != 1 || result.Steps[0].Action != "wait" || result.Steps[0].Status != "ok" {
		t.Fatalf("unexpected step results: %+v", result.Steps)
	}
}

func TestShotsRun_BundleIDOverrideAppliedForPlanMissingBundleID(t *testing.T) {
	root, rootStdout, rootStderr := shotsRootWithDeps(t)
	outDir := filepath.Join(t.TempDir(), "shots")
	planPath := filepath.Join(t.TempDir(), "screenshots.json")
	writeFile(t, planPath, `{
  "version": 1,
  "app": {
    "output_dir": "`+outDir+`"
  },
  "steps": [
    { "action": "wait", "duration_ms": 1 }
  ]
}`)

	if err := root.Parse([]string{"screenshots", "run", "--plan", planPath, "--bundle-id", "com.override.app", "--output", "json"}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	if err := root.Run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	stdout, stderr := rootStdout.String(), rootStderr.String()

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var result struct {
		BundleID string `json:"bundle_id"`
		Steps    []struct {
			Action string `json:"action"`
			Status string `json:"status"`
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("unmarshal stdout JSON: %v\nstdout=%q", err, stdout)
	}
	if result.BundleID != "com.override.app" {
		t.Fatalf("expected overridden bundle_id, got %q", result.BundleID)
	}
	if len(result.Steps) != 1 || result.Steps[0].Action != "wait" || result.Steps[0].Status != "ok" {
		t.Fatalf("unexpected step results: %+v", result.Steps)
	}
}

// shotsRootWithDeps returns a root command built on test deps without an App
// Store Connect client, and the deps' stdout and stderr buffers.
func shotsRootWithDeps(t *testing.T) (*ffcli.Command, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()

	d, stdout, stderr := newTestDeps(t, nil)
	return rootcmd.RootCommandWithDeps("1.2.3", d), stdout, stderr
}

type screenshotLocationReceipt struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
	Status    string   `json:"status"`
}

type screenshotLocationOutput struct {
	Location *screenshotLocationReceipt `json:"location"`
}

func TestShotsRunLocationSetup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixtures require a Unix PATH")
	}
	for _, test := range []struct {
		name        string
		location    string
		coordinate  string
		latitude    float64
		longitude   float64
		failSet     bool
		statusBar   bool
		wantReceipt bool
		wantError   string
	}{
		{name: "zero coordinates", location: `{"latitude":0,"longitude":0}`, coordinate: "0,0"},
		{name: "signed coordinates", location: `{"latitude":-33.8688,"longitude":151.2093}`, coordinate: "-33.8688,151.2093", latitude: -33.8688, longitude: 151.2093},
		{name: "latitude out of range", location: `{"latitude":91,"longitude":0}`, wantError: "defaults.location.latitude"},
		{name: "missing longitude", location: `{"latitude":0}`, wantError: "defaults.location.longitude"},
		{name: "setup rejected", location: `{"latitude":0,"longitude":0}`, coordinate: "0,0", failSet: true, wantError: "apply simulated location: xcrun: exit status 7 (output: location fixture rejected)"},
		{name: "later setup failure retains location", location: `{"latitude":0,"longitude":0}`, coordinate: "0,0", statusBar: true, wantReceipt: true, wantError: `apply status bar preset "screenshot": axe: exit status 8 (output: status bar fixture rejected)`},
		{name: "first setup failure has no receipt", location: `null`, statusBar: true, wantError: `apply status bar preset "screenshot": axe: exit status 8 (output: status bar fixture rejected)`},
	} {
		t.Run(test.name, func(t *testing.T) {
			binDir := t.TempDir()
			callLog := filepath.Join(t.TempDir(), "calls")
			writeFile(t, callLog, "")
			writeShotsMatrixExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
if [ "$1" = "simctl" ] && [ "$2" = "list" ]; then
  printf '%s\n' '{"devices":{"runtime":[{"udid":"SIM-UDID","state":"Booted","isAvailable":true}]}}'
  exit 0
fi
printf '%s\n' "$*" >> "$LOCATION_CALL_LOG"
if [ "$2" = "location" ] && [ "$LOCATION_FAIL_SET" = "1" ]; then
  echo 'location fixture rejected' >&2
  exit 7
fi
`)
			writeShotsMatrixExecutable(t, filepath.Join(binDir, "axe"), `#!/bin/sh
if [ "$1" = "list-simulators" ]; then exit 0; fi
if [ "$1" = "--version" ]; then printf '%s\n' '2.0.0'; exit 0; fi
printf 'axe %s\n' "$*" >> "$LOCATION_CALL_LOG"
echo 'status bar fixture rejected' >&2
exit 8
`)
			t.Setenv("PATH", binDir)
			t.Setenv("LOCATION_CALL_LOG", callLog)
			failSet := "0"
			if test.failSet {
				failSet = "1"
			}
			t.Setenv("LOCATION_FAIL_SET", failSet)
			planPath := filepath.Join(t.TempDir(), "plan.json")
			defaults := `"location":` + test.location
			if test.statusBar {
				defaults += `,"status_bar":"screenshot"`
			}
			writeFile(t, planPath, `{"version":1,"app":{"bundle_id":"com.example.app","udid":"SIM-UDID"},"defaults":{`+defaults+`},"steps":[{"action":"launch"}]}`)
			stdout, stderr, code := runWithDeps(t, nil, "screenshots", "run", "--plan", planPath,
				"--output-dir", filepath.Join(t.TempDir(), "output"), "--output", "json")
			wantCalls := ""
			if test.coordinate != "" {
				wantCalls = "simctl location SIM-UDID set " + test.coordinate + "\n"
			}
			if test.statusBar {
				wantCalls += "axe settings status-bar preset screenshot --udid SIM-UDID\n"
				wantCalls += "axe settings status-bar clear --udid SIM-UDID\n"
			}
			if test.wantError != "" {
				if code != rootcmd.ExitError || (!test.wantReceipt && stdout != "") || !strings.Contains(stderr, test.wantError) {
					t.Fatalf("exit = %d, stdout = %q, stderr = %q; want setup rejection with %q", code, stdout, stderr, test.wantError)
				}
			} else {
				if code != rootcmd.ExitSuccess || stderr != "" {
					t.Fatalf("exit = %d, stderr = %q; want successful setup", code, stderr)
				}
				wantCalls += "simctl launch SIM-UDID com.example.app\n"
			}
			if test.wantError == "" || test.wantReceipt {
				var output screenshotLocationOutput
				if err := json.Unmarshal([]byte(stdout), &output); err != nil {
					t.Fatalf("decode receipt: %v; stdout = %q", err, stdout)
				}
				location := output.Location
				if location == nil || location.Latitude == nil || location.Longitude == nil || location.Status != "applied" || *location.Latitude != test.latitude || *location.Longitude != test.longitude {
					t.Fatalf("location receipt = %+v; want acknowledged coordinates %s", location, test.coordinate)
				}
			}
			calls, err := os.ReadFile(callLog)
			if err != nil || string(calls) != wantCalls {
				t.Fatalf("calls = %q, error = %v; want %q with no implicit location clear", calls, err, wantCalls)
			}
		})
	}
}

func TestShotsRunFailureDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixtures require a Unix PATH")
	}
	const stepHint = "Step STEP_NUMBER (STEP_ACTION) did not complete. Check its error in the receipt on stdout and that the app shows what the step needs. Set defaults.failure_screenshot to true to capture the screen when a step fails."
	const setupHint = "Check that xcrun simctl and axe can control the selected simulator. defaults.status_bar needs AXe 2.0 or later and Xcode 27 or later."
	const outputHint = "Set --output-dir, or app.output_dir in the plan, to a directory path you can write."
	for _, test := range []struct {
		name, steps, defaults, outputDir string
		wantError, wantTextHint          string
		wantCode                         shared.DiagnosticCode
		wantParameter                    string
		wantJSONHint                     string
		wantSteps                        []string
		removeAXe, simctlFails           bool
	}{
		{
			name:         "element not found",
			steps:        `{"action":"launch"},{"action":"tap","label":"Missing"}`,
			wantError:    "screenshots run: step 2 (tap): axe: exit status 7",
			wantCode:     shared.DiagnosticStateNotReady,
			wantJSONHint: stepHint,
			wantTextHint: strings.NewReplacer("STEP_NUMBER", "2", "STEP_ACTION", "tap").Replace(stepHint),
			wantSteps:    []string{"launch:ok", "tap:error"},
		},
		{
			name:         "tool removed during the run",
			steps:        `{"action":"launch"},{"action":"type","text":"hello"}`,
			wantError:    "screenshots run: step 2 (type): axe: exec: \"axe\": executable file not found in $PATH",
			wantCode:     shared.DiagnosticDependencyFailed,
			wantJSONHint: "Install Xcode and AXe, then add xcrun and axe to PATH.",
			wantSteps:    []string{"launch:ok", "type:error"},
			removeAXe:    true,
		},
		{
			name:          "output directory is a file",
			steps:         `{"action":"launch"}`,
			outputDir:     "file",
			wantError:     "screenshots run: create output dir: mkdir OUTPUT: not a directory",
			wantCode:      shared.DiagnosticInvalidInput,
			wantParameter: "--output-dir",
			wantJSONHint:  outputHint,
		},
		{
			name:         "simulated location rejected",
			steps:        `{"action":"launch"}`,
			defaults:     `"location":{"latitude":0,"longitude":0}`,
			wantError:    "screenshots run: apply simulated location: xcrun: exit status 7 (output: location rejected)",
			wantCode:     shared.DiagnosticDependencyFailed,
			wantJSONHint: setupHint,
		},
		{
			name:         "selected developer directory has no simctl",
			steps:        `{"action":"launch"}`,
			wantError:    "screenshots run: find simulator \"SIM-UDID\": simulator inventory could not be read",
			wantCode:     shared.DiagnosticDependencyFailed,
			wantJSONHint: setupHint,
			simctlFails:  true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			binDir, dir := t.TempDir(), t.TempDir()
			axePath := filepath.Join(binDir, "axe")
			writeShotsMatrixExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
if [ "$SIMCTL_FAILS" = "true" ]; then exit 72; fi
if [ "$2" = "list" ]; then
  printf '%s\n' '{"devices":{"runtime":[{"udid":"SIM-UDID","state":"Booted","isAvailable":true}]}}'
  exit 0
fi
if [ "$2" = "location" ]; then echo 'location rejected' >&2; exit 7; fi
if [ "$2" = "launch" ] && [ "$REMOVE_AXE" = "true" ]; then rm -f "$AXE_PATH"; fi
`)
			writeShotsMatrixExecutable(t, axePath, `#!/bin/sh
if [ "$1" = "tap" ]; then exit 7; fi
`)
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/bin"+string(os.PathListSeparator)+"/usr/bin")
			t.Setenv("AXE_PATH", axePath)
			t.Setenv("REMOVE_AXE", strconv.FormatBool(test.removeAXe))
			t.Setenv("SIMCTL_FAILS", strconv.FormatBool(test.simctlFails))
			outputDir := filepath.Join(dir, "output")
			if test.outputDir == "file" {
				writeFile(t, outputDir, "")
			}
			planPath := filepath.Join(dir, "plan.json")
			writeFile(t, planPath, `{"version":1,"app":{"bundle_id":"com.example.app","udid":"SIM-UDID"},"defaults":{`+test.defaults+`},"steps":[`+test.steps+`]}`)

			root, stdoutBuf, _ := shotsRootWithDeps(t)
			if err := root.Parse([]string{"screenshots", "run", "--plan", planPath, "--output-dir", outputDir, "--output", "json"}); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			err := root.Run(context.Background())
			if err == nil || strings.ReplaceAll(err.Error(), outputDir, "OUTPUT") != test.wantError {
				t.Fatalf("error = %v, want %q", err, test.wantError)
			}
			if code := rootcmd.ExitCodeFromError(err); code != rootcmd.ExitError {
				t.Fatalf("exit code = %d, want %d", code, rootcmd.ExitError)
			}
			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok || diagnostic.Code != test.wantCode || diagnostic.Parameter != test.wantParameter {
				t.Fatalf("diagnostic = %+v (ok=%t), want code %q parameter %q", diagnostic, ok, test.wantCode, test.wantParameter)
			}
			if hint := shared.JSONRecoveryHint(err); hint != test.wantJSONHint {
				t.Fatalf("JSON hint = %q, want %q", hint, test.wantJSONHint)
			}
			if test.wantTextHint != "" {
				if hinted, ok := errors.AsType[*shared.HintedError](err); !ok || hinted.Hint != test.wantTextHint {
					t.Fatalf("text hint = %+v, want %q", hinted, test.wantTextHint)
				}
			}
			stdout := stdoutBuf.String()
			if len(test.wantSteps) == 0 {
				if stdout != "" {
					t.Fatalf("stdout = %q, want no receipt", stdout)
				}
				return
			}
			var result screenshots.RunResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("decode receipt: %v; stdout = %q", err, stdout)
			}
			steps := make([]string, 0, len(result.Steps))
			for _, step := range result.Steps {
				steps = append(steps, step.Action+":"+step.Status)
			}
			if strings.Join(steps, ",") != strings.Join(test.wantSteps, ",") {
				t.Fatalf("receipt steps = %v, want %v", steps, test.wantSteps)
			}
		})
	}
}
