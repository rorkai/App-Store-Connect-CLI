package screenshots

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestRunWaitForStepHonorsDeadline(t *testing.T) {
	hierarchyErr := errors.New("hierarchy read failed")
	for _, test := range []struct {
		name           string
		readDuration   time.Duration
		matched        bool
		readErr        error
		clockAdvance   time.Duration
		cancelParent   bool
		parentDeadline bool
		wantDuration   time.Duration
		wantErr        error
		wantTimeout    bool
	}{
		{name: "hierarchy read", readDuration: 80 * time.Millisecond, matched: true, wantDuration: 50 * time.Millisecond, wantTimeout: true},
		{name: "step deadline before timer callback", clockAdvance: 80 * time.Millisecond, matched: true, wantTimeout: true},
		{name: "unmatched read after deadline", clockAdvance: 80 * time.Millisecond, wantTimeout: true},
		{name: "caller deadline before timer callback", clockAdvance: 80 * time.Millisecond, matched: true, parentDeadline: true, wantErr: context.DeadlineExceeded},
		{name: "poll interval", readDuration: 20 * time.Millisecond, wantDuration: 50 * time.Millisecond, wantTimeout: true},
		{name: "caller cancellation", readDuration: 80 * time.Millisecond, cancelParent: true, wantDuration: 20 * time.Millisecond, wantErr: context.Canceled},
		{name: "caller deadline", readDuration: 80 * time.Millisecond, parentDeadline: true, wantDuration: 20 * time.Millisecond, wantErr: context.DeadlineExceeded},
		{name: "match before deadline", readDuration: 10 * time.Millisecond, matched: true, wantDuration: 10 * time.Millisecond},
		{name: "hierarchy error", readDuration: 10 * time.Millisecond, readErr: hierarchyErr, wantDuration: 10 * time.Millisecond, wantErr: hierarchyErr},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if test.parentDeadline {
					var cancelDeadline context.CancelFunc
					ctx, cancelDeadline = context.WithTimeout(ctx, 20*time.Millisecond)
					defer cancelDeadline()
				}
				if test.cancelParent {
					go func() {
						<-time.After(20 * time.Millisecond)
						cancel()
					}()
				}
				calls := 0
				var clockAdvance time.Duration
				now := func() time.Time { return time.Now().Add(clockAdvance) }
				readHierarchy := func(ctx context.Context, _ string, _ PlanStep) (bool, error) {
					calls++
					select {
					case <-ctx.Done():
						return false, hierarchyErr
					case <-time.After(test.readDuration):
						clockAdvance = test.clockAdvance
						return test.matched, test.readErr
					}
				}
				timeout, poll := 50, 400
				start := time.Now()
				err := runWaitForStep(ctx, PlanStep{TimeoutMS: &timeout, PollIntervalMS: &poll}, "simulator", readHierarchy, now)
				if test.wantTimeout {
					if err == nil || err.Error() != "wait_for timed out after 50ms" {
						t.Fatalf("error = %v, want the step timeout", err)
					}
				} else if !errors.Is(err, test.wantErr) {
					t.Fatalf("error = %v, want %v", err, test.wantErr)
				}
				if elapsed := time.Since(start); elapsed != test.wantDuration || calls != 1 {
					t.Fatalf("duration = %v, hierarchy reads = %d; want %v and one read", elapsed, calls, test.wantDuration)
				}
			})
		})
	}
}

func skipWindowsUnixExecutableFixtures(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixtures require a Unix PATH")
	}
}

func skipWindowsUnixFileModes(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not preserve Unix permission bits")
	}
}

func TestAxeMatchesTarget_ParsesJSONWhenStderrHasWarnings(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	binDir := t.TempDir()
	axePath := filepath.Join(binDir, "axe")
	script := `#!/bin/sh
if [ "$1" = "describe-ui" ]; then
  echo "warning: test noise" 1>&2
  echo '{"AXLabel":"Ready"}'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(axePath, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", axePath, err)
	}
	t.Setenv("PATH", binDir)

	label := "Ready"
	matched, err := axeMatchesTarget(context.Background(), "booted", PlanStep{Label: &label})
	if err != nil {
		t.Fatalf("axeMatchesTarget() error = %v", err)
	}
	if !matched {
		t.Fatal("expected matcher to find AXLabel in describe-ui output")
	}
}

func TestRunExternalOutputReturnsContextOnCanceledWrapper(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := filepath.Join(t.TempDir(), "ready")
	canceled := make(chan time.Time, 1)
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(ready); err == nil {
				canceled <- time.Now()
				cancel()
				return
			}
			runtime.Gosched()
		}
	}()
	_, err := runExternalOutput(ctx, "sh", "-c", `sleep 60 & : > "$0"; wait`, ready)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if elapsed := time.Since(<-canceled); elapsed > 30*time.Second {
		t.Fatalf("returned after %s, want no wait for the output of a canceled command", elapsed)
	}
}

func TestScreenshotCommandCancelStopsChildren(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// The child holds the pipe open for as long as it runs.
	cmd := screenshotCommand(ctx, "sh", "-c", "sleep 60 & echo ready >&3; wait")
	cmd.ExtraFiles = []*os.File{writer}
	err = cmd.Start()
	_ = writer.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(reader, make([]byte, len("ready\n"))); err != nil {
		t.Fatal(err)
	}
	cancel()
	_ = cmd.Wait()
	if err := reader.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("read after cancel = %v, want EOF because the child was stopped", err)
	}
}

func TestRunExternalOutputWaitsForSuccessfulCommandOutput(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	// The child holds the output open for 0.3 seconds after its parent is gone.
	output, err := runExternalOutput(t.Context(), "sh", "-c", "echo early; (while kill -0 $$; do sleep 0.01; done; sleep 0.3; echo late) 2>/dev/null &")
	if err != nil || output != "early\nlate\n" {
		t.Fatalf("output = %q, error = %v; want all output of the successful command", output, err)
	}
}

func TestRunExternalOutput_IncludesStderrOnFailure(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	binDir := t.TempDir()
	cmdPath := filepath.Join(binDir, "tool")
	script := `#!/bin/sh
echo "stdout text"
echo "stderr text" 1>&2
exit 1
`
	if err := os.WriteFile(cmdPath, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", cmdPath, err)
	}
	t.Setenv("PATH", binDir)

	_, err := runExternalOutput(context.Background(), "tool")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "stderr text") {
		t.Fatalf("expected stderr output in error, got %v", err)
	}
}

func TestRunPlan_RejectsNilPlan(t *testing.T) {
	_, err := RunPlan(context.Background(), nil)
	if err == nil {
		t.Fatal("expected error for nil plan")
	}
	if !strings.Contains(err.Error(), "plan is required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunPlanPreservesLiteralOutputDirectorySpelling(t *testing.T) {
	outputDir := filepath.Join(t.TempDir(), "run ")
	waitMS := 1
	plan := &Plan{
		Version: 1,
		App:     PlanApp{BundleID: "com.example.app", OutputDir: outputDir},
		Steps:   []PlanStep{{Action: ActionWait, DurationMS: &waitMS}},
	}
	result, err := RunPlan(context.Background(), plan)
	if err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	want, err := filepath.Abs(outputDir)
	if err != nil {
		t.Fatalf("resolve output directory: %v", err)
	}
	if result.OutputDir != want {
		t.Fatalf("RunPlan() OutputDir = %q, want %q", result.OutputDir, want)
	}
}

func TestRunPlanUsesDefaultOutputDirForWhitespaceOnly(t *testing.T) {
	waitMS := 1
	plan := &Plan{
		Version: 1,
		App:     PlanApp{BundleID: "com.example.app", OutputDir: "   "},
		Steps:   []PlanStep{{Action: ActionWait, DurationMS: &waitMS}},
	}
	result, err := RunPlan(context.Background(), plan)
	if err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	want, err := filepath.Abs("./screenshots/raw")
	if err != nil {
		t.Fatalf("resolve default output directory: %v", err)
	}
	if result.OutputDir != want {
		t.Fatalf("RunPlan() OutputDir = %q, want default %q", result.OutputDir, want)
	}
}

func TestRunPlanDoesNotSleepAfterFinalScreenshot(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	bin := t.TempDir()
	writeExecutable(t, filepath.Join(bin, "xcrun"), `#!/bin/sh
 echo '{"devices":{"runtime":[{"udid":"SIM-1","name":"iPhone","state":"Booted","isAvailable":true}]}}'
 `)
	writeMinimalPNG(t, filepath.Join(bin, "fixture.png"), 10, 10)
	writeExecutable(t, filepath.Join(bin, "axe"), `#!/bin/sh
 if [ "$1" = "list-simulators" ]; then exit 0; fi
 if [ "$1" = "--version" ];then echo 2.0.0;exit 0;fi
 /bin/cp "$FIXTURE" "$3"
 `)
	t.Setenv("PATH", bin)
	t.Setenv("FIXTURE", filepath.Join(bin, "fixture.png"))
	name := "home"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := RunPlan(ctx, &Plan{Version: 1, App: PlanApp{BundleID: "com.example.app", OutputDir: t.TempDir()}, Defaults: PlanDefaults{PostActionDelayMS: 60000}, Steps: []PlanStep{{Action: ActionScreenshot, Name: &name}}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRunPlan_ScreenshotStepsDoNotRelaunchApp(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	binDir := t.TempDir()
	logDir := t.TempDir()
	xcrunLog := filepath.Join(logDir, "xcrun.log")
	axeLog := filepath.Join(logDir, "axe.log")
	templatePNG := filepath.Join(logDir, "template.png")
	writeMinimalPNG(t, templatePNG, 10, 10)

	writeExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$XCRUN_LOG"
if [ "$1" = "simctl" ] && [ "$2" = "list" ]; then
  printf '%s\n' '{"devices":{"runtime":[{"udid":"SIM-UDID-123","state":"Booted","isAvailable":true}]}}'
  exit 0
fi
`)
	writeExecutable(t, filepath.Join(binDir, "axe"), `#!/bin/sh
set -eu
if [ "$1" = "list-simulators" ]; then exit 0; fi
printf '%s\n' "$*" >> "$AXE_LOG"
out=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--output" ]; then
    out="$2"
    break
  fi
  shift
done
if [ -z "$out" ]; then
  exit 1
fi
cp "$AXE_TEMPLATE_PNG" "$out"
`)

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XCRUN_LOG", xcrunLog)
	t.Setenv("AXE_LOG", axeLog)
	t.Setenv("AXE_TEMPLATE_PNG", templatePNG)

	name1 := "home"
	name2 := "settings"
	plan := &Plan{
		Version: 1,
		App: PlanApp{
			BundleID:        "com.example.app",
			UDID:            "SIM-UDID-123",
			OutputDir:       t.TempDir(),
			LaunchArguments: []string{"--fixture", "empty"},
		},
		Steps: []PlanStep{
			{Action: ActionLaunch},
			{Action: ActionScreenshot, Name: &name1},
			{Action: ActionScreenshot, Name: &name2},
		},
	}

	result, err := RunPlan(context.Background(), plan)
	if err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	if len(result.Steps) != 3 {
		t.Fatalf("expected 3 step results, got %d", len(result.Steps))
	}

	xcrunArgs, err := os.ReadFile(xcrunLog)
	if err != nil {
		t.Fatalf("read xcrun log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(xcrunArgs)), "\n")
	if len(lines) != 2 || lines[0] != "simctl list devices --json" || lines[1] != "simctl launch SIM-UDID-123 com.example.app --fixture empty" {
		t.Fatalf("expected one inventory lookup and one app launch, got %q", xcrunArgs)
	}

	axeArgs, err := os.ReadFile(axeLog)
	if err != nil {
		t.Fatalf("read axe log: %v", err)
	}
	if strings.Count(string(axeArgs), "screenshot") != 2 {
		t.Fatalf("expected two screenshot captures, got %q", string(axeArgs))
	}
}

func TestRunPlan_ScrollAndSwipeStepsCallAXe(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	binDir := t.TempDir()
	axeLog := filepath.Join(t.TempDir(), "axe.log")
	writeExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
printf '%s\n' '{"devices":{"runtime":[{"udid":"SIM-UDID-123","state":"Booted","isAvailable":true}]}}'
`)
	writeExecutable(t, filepath.Join(binDir, "axe"), `#!/bin/sh
set -eu
if [ "$1" = "list-simulators" ]; then exit 0; fi
if [ "$1" = "--version" ]; then printf '2.0.0\n'; exit 0; fi
printf '%s\n' "$*" >> "$AXE_LOG"
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AXE_LOG", axeLog)

	path := writePlanFile(t, `{
  "version": 1,
  "app": { "bundle_id": "com.example.app", "udid": "SIM-UDID-123", "output_dir": "`+t.TempDir()+`" },
  "steps": [
    { "action": "scroll", "direction": "up", "label": "Privacy", "distance": 0.6, "max_swipes": 20 },
    { "action": "swipe", "x": 350, "y": 400, "end_x": 50, "end_y": 400.5, "duration_ms": 250 },
    { "action": "long_press", "label": "Photo" },
    { "action": "long_press", "x": 120, "y": 300.5, "duration_ms": 2500 },
    { "action": "button", "button": "home" },
    { "action": "button", "button": "Lock", "duration_ms": 1500 },
    { "action": "pinch", "scale": 2 },
    { "action": "pinch", "scale": 0.5, "x": 200, "y": 400.5, "radius": 60 },
    { "action": "rotate", "x": 200, "y": 400, "radius": 80, "degrees": -90 },
    { "action": "double_tap", "x": 120, "y": 300.5 }
  ]
}`)
	plan, err := LoadPlan(path)
	if err != nil {
		t.Fatalf("LoadPlan() error = %v", err)
	}
	if _, err := RunPlan(context.Background(), plan); err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	data, err := os.ReadFile(axeLog)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", axeLog, err)
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{
		"gesture scroll-up --distance 0.6 --until-label Privacy --max-swipes 20 --udid SIM-UDID-123",
		"swipe --start-x 350 --start-y 400 --end-x 50 --end-y 400.5 --duration 0.25 --udid SIM-UDID-123",
		"tap --label Photo --hold 1 --udid SIM-UDID-123",
		"tap -x 120 -y 300.5 --hold 2.5 --udid SIM-UDID-123",
		"button home --udid SIM-UDID-123",
		"button lock --duration 1.5 --udid SIM-UDID-123",
		"gesture pinch --scale 2 --udid SIM-UDID-123",
		"gesture pinch --scale 0.5 -x 200 -y 400.5 --radius 60 --udid SIM-UDID-123",
		"gesture rotate -x 200 -y 400 --radius 80 --degrees=-90 --udid SIM-UDID-123",
		"gesture double-tap -x 120 -y 300.5 --udid SIM-UDID-123",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("axe calls = %q, want %q", got, want)
	}
}

func TestRunPlanLocaleLaunch(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	dir := t.TempDir()
	log := filepath.Join(dir, "launch")
	writeExecutable(t, filepath.Join(dir, "xcrun"), `#!/bin/sh
if [ "$2" = list ]; then
 echo '{"devices":{"runtime":[{"udid":"phone","state":"Booted","isAvailable":true}]}}'
else
 echo "$*" >> "$CALLS"
fi
`)
	t.Setenv("PATH", dir)
	t.Setenv("CALLS", log)
	plan := &Plan{Version: 1, App: PlanApp{UDID: "phone", BundleID: "com.example.app", OutputDir: dir, LaunchArguments: []string{"-AppleLocale", "it_IT"}}, Steps: []PlanStep{{Action: ActionLaunch}, {Action: ActionLaunch}}}
	if _, err := RunPlan(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(log)
	if err != nil || string(calls) != "simctl launch --terminate-running-process phone com.example.app -AppleLocale it_IT\nsimctl launch phone com.example.app -AppleLocale it_IT\n" {
		t.Fatalf("launches: %q %v", calls, err)
	}
}

func TestRunPlan_TerminatesOnlyTheInitialMatrixLaunch(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	binDir := t.TempDir()
	xcrunLog := filepath.Join(t.TempDir(), "xcrun.log")
	writeExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
set -eu
if [ "$1" = "simctl" ] && [ "$2" = "list" ]; then
  printf '%s\n' '{"devices":{"runtime":[{"udid":"SIM-UDID-123","state":"Booted","isAvailable":true}]}}'
  exit 0
fi
printf '%s\n' "$*" >> "$XCRUN_LOG"
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XCRUN_LOG", xcrunLog)

	plan := &Plan{
		Version: 1,
		App: PlanApp{
			BundleID:                "com.example.app",
			UDID:                    "SIM-UDID-123",
			OutputDir:               t.TempDir(),
			LaunchArguments:         []string{"--fixture", "empty"},
			terminateRunningProcess: true,
		},
		Steps: []PlanStep{{Action: ActionLaunch}, {Action: ActionLaunch}},
	}
	if _, err := RunPlan(context.Background(), plan); err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	data, err := os.ReadFile(xcrunLog)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", xcrunLog, err)
	}
	launches := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{
		"simctl launch --terminate-running-process SIM-UDID-123 com.example.app --fixture empty",
		"simctl launch SIM-UDID-123 com.example.app --fixture empty",
	}
	if len(launches) != len(want) || launches[0] != want[0] || launches[1] != want[1] {
		t.Fatalf("launches = %q, want %q", launches, want)
	}
}

func TestRunPlanResolvesSimulatorBeforeDeviceActions(t *testing.T) {
	tests := []struct {
		name    string
		udid    string
		devices string
		wantErr []string
	}{
		{
			name:    "explicit normalized UDID",
			udid:    " booted-1 ",
			devices: `[{"udid":"BOOTED-1","name":"iPhone 17","state":"Booted","isAvailable":true}]`,
		},
		{
			name:    "explicit missing UDID",
			udid:    "MISSING",
			devices: `[]`,
			wantErr: []string{"MISSING", "not found", "xcrun simctl list devices"},
		},
		{
			name:    "explicit unavailable simulator",
			udid:    "BOOTED-1",
			devices: `[{"udid":"BOOTED-1","name":"iPhone 17","state":"Booted","isAvailable":false}]`,
			wantErr: []string{"BOOTED-1", "unavailable"},
		},
		{
			name:    "explicit shutdown simulator",
			udid:    "BOOTED-1",
			devices: `[{"udid":"BOOTED-1","name":"iPhone 17","state":"Shutdown","isAvailable":true}]`,
			wantErr: []string{"BOOTED-1", "not booted", "xcrun simctl list devices"},
		},
		{
			name:    "one booted",
			devices: `[{"udid":"BOOTED-1","name":"iPhone 17","state":"Booted","isAvailable":true},{"udid":"SHUTDOWN-1","name":"iPad Air","state":"Shutdown","isAvailable":true}]`,
		},
		{
			name:    "null device list",
			devices: `null`,
			wantErr: []string{"simulator inventory was invalid"},
		},
		{
			name:    "booted device without an identifier",
			devices: `[{"name":"iPhone 17","state":"Booted","isAvailable":true}]`,
			wantErr: []string{"simulator inventory was invalid"},
		},
		{
			name:    "none booted",
			devices: `[{"udid":"SHUTDOWN-1","name":"iPad Air","state":"Shutdown","isAvailable":true}]`,
			wantErr: []string{"no iPhone or iPad simulator is booted", "--udid"},
		},
		{
			name:    "another platform booted alongside",
			devices: `[{"udid":"BOOTED-1","name":"iPhone 17","state":"Booted","isAvailable":true},{"udid":"BOOTED-TV","name":"Apple TV 4K","state":"Booted","isAvailable":true}]`,
		},
		{
			name:    "several booted",
			devices: `[{"udid":"BOOTED-1","name":"iPhone 17","state":"Booted","isAvailable":true},{"udid":"BOOTED-2","name":"iPad Air","state":"Booted","isAvailable":true}]`,
			wantErr: []string{"2 simulators are booted", "iPhone 17 (BOOTED-1)", "iPad Air (BOOTED-2)", "--udid"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			binDir := t.TempDir()
			logDir := t.TempDir()
			xcrunLog := filepath.Join(logDir, "xcrun.log")
			axeLog := filepath.Join(logDir, "axe.log")
			templatePNG := filepath.Join(logDir, "template.png")
			writeMinimalPNG(t, templatePNG, 10, 10)
			writeExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
set -eu
if [ "$1" = "simctl" ] && [ "$2" = "list" ]; then
  printf '{"devices":{"runtime":%s}}\n' "$SIMCTL_DEVICES"
  exit 0
fi
printf '%s\n' "$*" >> "$XCRUN_LOG"
`)
			writeExecutable(t, filepath.Join(binDir, "axe"), `#!/bin/sh
set -eu
if [ "$1" = "list-simulators" ]; then exit 0; fi
printf '%s\n' "$*" >> "$AXE_LOG"
out=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--output" ]; then out="$2"; break; fi
  shift
done
if [ -n "$out" ]; then cp "$AXE_TEMPLATE_PNG" "$out"; fi
`)
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("SIMCTL_DEVICES", test.devices)
			t.Setenv("XCRUN_LOG", xcrunLog)
			t.Setenv("AXE_LOG", axeLog)
			t.Setenv("AXE_TEMPLATE_PNG", templatePNG)

			text := "hello"
			name := "home"
			plan := &Plan{
				Version: 1,
				App:     PlanApp{BundleID: "com.example.app", UDID: test.udid, OutputDir: t.TempDir()},
				Steps: []PlanStep{
					{Action: ActionLaunch},
					{Action: ActionType, Text: &text},
					{Action: ActionScreenshot, Name: &name},
				},
			}
			result, err := RunPlan(context.Background(), plan)
			if test.wantErr != nil {
				if err == nil {
					t.Fatalf("RunPlan() error = nil, want %q", test.wantErr)
				}
				for _, want := range test.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("RunPlan() error = %q, want it to contain %q", err, want)
					}
				}
				if _, statErr := os.Stat(axeLog); !os.IsNotExist(statErr) {
					t.Fatalf("axe ran before the simulator was resolved")
				}
				if _, statErr := os.Stat(xcrunLog); !os.IsNotExist(statErr) {
					t.Fatalf("xcrun launch ran before the simulator was resolved")
				}
				return
			}
			if err != nil {
				t.Fatalf("RunPlan() error = %v", err)
			}
			axeArgs, err := os.ReadFile(axeLog)
			if err != nil {
				t.Fatalf("read axe log: %v", err)
			}
			calls := strings.Split(strings.TrimSpace(string(axeArgs)), "\n")
			if len(calls) != 2 {
				t.Fatalf("axe calls = %q, want type and screenshot", calls)
			}
			for _, call := range calls {
				if !strings.HasSuffix(call, "--udid BOOTED-1") {
					t.Fatalf("axe call %q does not target BOOTED-1", call)
				}
			}
			launch, err := os.ReadFile(xcrunLog)
			if err != nil {
				t.Fatalf("read xcrun log: %v", err)
			}
			if got := strings.TrimSpace(string(launch)); got != "simctl launch BOOTED-1 com.example.app" {
				t.Fatalf("launch args = %q", got)
			}
			if result.UDID != "BOOTED-1" {
				t.Fatalf("RunResult.UDID = %q, want BOOTED-1", result.UDID)
			}
		})
	}
}

func TestRunPlanAppliesAndClearsStatusBarPreset(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	text := "hello"
	name := "home"
	waitMS := 1
	appSteps := []PlanStep{{Action: ActionLaunch}, {Action: ActionType, Text: &text}, {Action: ActionScreenshot, Name: &name}}
	tests := []struct {
		name      string
		statusBar string
		steps     []PlanStep
		failOn    string
		failClear bool
		wantErr   string
		alsoErr   string
		wantCode  PlanValidationCode
		wantCalls []string
	}{
		{
			name:      "preset before the first step and clear last",
			statusBar: " Screenshot ",
			steps:     appSteps,
			wantCalls: []string{
				"settings status-bar preset screenshot --udid BOOTED-1",
				"type hello --udid BOOTED-1",
				"screenshot --output home.png --udid BOOTED-1",
				"settings status-bar clear --udid BOOTED-1",
			},
		},
		{
			name:      "wait-only plan still targets the booted simulator",
			statusBar: "charging",
			steps:     []PlanStep{{Action: ActionWait, DurationMS: &waitMS}},
			wantCalls: []string{
				"settings status-bar preset charging --udid BOOTED-1",
				"settings status-bar clear --udid BOOTED-1",
			},
		},
		{
			name:      "failing step still clears and keeps the step error",
			statusBar: "no-service",
			steps:     appSteps,
			failOn:    "type",
			wantErr:   "step 2 (type)",
			wantCalls: []string{
				"settings status-bar preset no-service --udid BOOTED-1",
				"type hello --udid BOOTED-1",
				"settings status-bar clear --udid BOOTED-1",
			},
		},
		{
			name:      "failing step and failing clear are both reported",
			statusBar: "screenshot",
			steps:     appSteps,
			failOn:    "type",
			failClear: true,
			wantErr:   "step 2 (type)",
			alsoErr:   "clear status bar overrides",
			wantCalls: []string{
				"settings status-bar preset screenshot --udid BOOTED-1",
				"type hello --udid BOOTED-1",
				"settings status-bar clear --udid BOOTED-1",
			},
		},
		{
			name:      "partial preset and cleanup failures are both reported",
			statusBar: "screenshot", steps: appSteps, failOn: "settings",
			wantErr: "apply status bar preset", alsoErr: "clear status bar overrides",
			wantCalls: []string{"settings status-bar preset screenshot --udid BOOTED-1", "settings status-bar clear --udid BOOTED-1"},
		},
		{
			name:      "unknown preset fails validation before anything runs",
			statusBar: "sunny",
			steps:     appSteps,
			wantCode:  PlanErrInvalidStatusBar,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			binDir := t.TempDir()
			logDir := t.TempDir()
			axeLog := filepath.Join(logDir, "axe.log")
			templatePNG := filepath.Join(logDir, "template.png")
			writeMinimalPNG(t, templatePNG, 10, 10)
			writeExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
if [ "$1" = "simctl" ] && [ "$2" = "list" ]; then
  printf '{"devices":{"runtime":[{"udid":"BOOTED-1","name":"iPhone 17","state":"Booted","isAvailable":true}]}}\n'
fi
`)
			writeExecutable(t, filepath.Join(binDir, "axe"), `#!/bin/sh
set -eu
if [ "$1" = "list-simulators" ]; then exit 0; fi
if [ "$1" = "--version" ]; then printf '2.0.0\n'; exit 0; fi
out=""
if [ "$1" = "screenshot" ] && [ "$2" = "--output" ]; then
  out="$3"
  shift 3
  set -- screenshot --output "${out##*/}" "$@"
fi
printf '%s\n' "$*" >> "$AXE_LOG"
if [ "$1" = "$AXE_FAIL_ON" ]; then exit 1; fi
if [ "$AXE_FAIL_CLEAR" = "1" ] && [ "$1" = "settings" ] && [ "$3" = "clear" ]; then exit 1; fi
if [ -n "$out" ]; then cp "$AXE_TEMPLATE_PNG" "$out"; fi
`)
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("AXE_LOG", axeLog)
			t.Setenv("AXE_FAIL_ON", test.failOn)
			failClear := "0"
			if test.failClear {
				failClear = "1"
			}
			t.Setenv("AXE_FAIL_CLEAR", failClear)
			t.Setenv("AXE_TEMPLATE_PNG", templatePNG)

			outputDir := t.TempDir()
			plan := &Plan{
				Version:  1,
				App:      PlanApp{BundleID: "com.example.app", OutputDir: outputDir},
				Defaults: PlanDefaults{StatusBar: test.statusBar},
				Steps:    test.steps,
			}
			_, err := RunPlan(context.Background(), plan)
			switch {
			case test.wantCode != "":
				assertValidationCode(t, err, test.wantCode)
			case test.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), test.wantErr) || !strings.Contains(err.Error(), test.alsoErr) {
					t.Fatalf("RunPlan() error = %v, want %q and %q", err, test.wantErr, test.alsoErr)
				}
			case err != nil:
				t.Fatalf("RunPlan() error = %v", err)
			}
			var calls []string
			if data, readErr := os.ReadFile(axeLog); readErr == nil {
				calls = strings.Split(strings.TrimSpace(string(data)), "\n")
			}
			if err == nil && test.steps[len(test.steps)-1].Action == ActionScreenshot {
				if _, err := os.Stat(filepath.Join(outputDir, name+".png")); err != nil {
					t.Fatalf("published screenshot: %v", err)
				}
			}
			if strings.Join(calls, "\n") != strings.Join(test.wantCalls, "\n") {
				t.Fatalf("axe calls = %q, want %q", calls, test.wantCalls)
			}
		})
	}
}

func TestRunPlan_AxeProtectsLeadingDashArguments(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	binDir := t.TempDir()
	axeLog := filepath.Join(t.TempDir(), "axe.log")
	axeEnvLog := filepath.Join(t.TempDir(), "axe-env.log")
	writeExecutable(t, filepath.Join(binDir, "xcrun"), `#!/bin/sh
if [ "$1" = "simctl" ] && [ "$2" = "list" ]; then
  printf '{"devices":{"runtime":[{"udid":"BOOTED-1","name":"iPhone 17","state":"Booted","isAvailable":true}]}}\n'
fi
`)
	writeExecutable(t, filepath.Join(binDir, "axe"), `#!/bin/sh
if [ "$1" = "list-simulators" ]; then exit 0; fi
printf '%s\n' "$*" >> "$AXE_LOG"
printf '%s\n' "${ASC_PRIVATE_KEY:-}" >> "$AXE_ENV_LOG"
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AXE_LOG", axeLog)
	t.Setenv("AXE_ENV_LOG", axeEnvLog)
	t.Setenv("ASC_PRIVATE_KEY", "must-not-leak")

	dashText := "-50%"
	dashLabel := "-minus"
	plan := &Plan{
		Version: 1,
		App:     PlanApp{BundleID: "com.example.app", OutputDir: t.TempDir()},
		Steps: []PlanStep{
			{Action: ActionType, Text: &dashText},
			{Action: ActionTap, Label: &dashLabel},
		},
	}
	if _, err := RunPlan(context.Background(), plan); err != nil {
		t.Fatalf("RunPlan() error = %v", err)
	}
	data, err := os.ReadFile(axeLog)
	if err != nil {
		t.Fatal(err)
	}
	envData, err := os.ReadFile(axeEnvLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(envData), "must-not-leak") {
		t.Fatalf("expected ASC_PRIVATE_KEY to be stripped from axe env, got %q", string(envData))
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{
		"type --udid BOOTED-1 -- -50%",
		"tap --label=-minus --udid BOOTED-1",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("axe calls = %q, want %q", got, want)
	}
}

func TestStandaloneSimulatorOwnership(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	dir := t.TempDir()
	previous := matrixGlobalLockBaseDirForTest
	matrixGlobalLockBaseDirForTest = filepath.Join(dir, "xcrun")
	t.Cleanup(func() { matrixGlobalLockBaseDirForTest = previous })
	writeExecutable(t, filepath.Join(dir, "xcrun"), `#!/bin/sh
if [ "$2" = list ]; then
 echo '{"devices":{"runtime":[{"udid":"phone","name":"iPhone","state":"Booted","isAvailable":true}]}}'
else
 echo launch >> "$MARK"
fi
`)
	writeExecutable(t, filepath.Join(dir, "axe"), "#!/bin/sh\nexit 1\n")
	t.Setenv("PATH", dir)
	mark := filepath.Join(dir, "launches")
	t.Setenv("MARK", mark)
	app := PlanApp{BundleID: "com.example.app", UDID: "phone", OutputDir: dir}
	_, runErr := RunPlan(t.Context(), &Plan{Version: 1, App: app, Steps: []PlanStep{{Action: ActionLaunch}}})
	_, captureErr := Capture(t.Context(), CaptureRequest{Provider: ProviderAXe, BundleID: app.BundleID, UDID: app.UDID, Name: "home", OutputDir: dir})
	if _, err := os.Stat(mark); !os.IsNotExist(err) || runErr == nil || captureErr == nil {
		t.Fatalf("unlocked launch: marker %v, run %v, capture %v", err, runErr, captureErr)
	}
}
