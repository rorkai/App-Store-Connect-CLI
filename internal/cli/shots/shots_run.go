package shots

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/screenshots"
)

// NewShotsRunCommand returns the screenshots run subcommand.
func NewShotsRunCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("run", flag.ExitOnError)
	planPath := fs.String("plan", ".asc/screenshots.json", "Path to screenshot run plan JSON")
	bundleID := fs.String("bundle-id", "", "Override app bundle ID from plan")
	udid := fs.String("udid", "", "Override simulator UDID from plan")
	outputDir := fs.String("output-dir", "", "Override output directory from plan")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "run",
		ShortUsage: "asc screenshots run [--plan .asc/screenshots.json] [flags]",
		ShortHelp:  "Run a deterministic screenshot sequence from JSON.",
		LongHelp: `Run a deterministic screenshot automation sequence.

By default it loads .asc/screenshots.json from the current project root.
Supported actions: launch, tap, type, key_sequence, wait, wait_for (polling), scroll, swipe, long_press, button, pinch, rotate, double_tap, screenshot.
scroll takes direction up, down, left, or right, the way the finger moves: up drags the content up to show what is below it.
long_press takes label, id, or x and y, and duration_ms from 1 to 10000 (default 1000).
button takes button apple-pay, home, lock, side-button, or siri, and optional duration_ms from 1 to 10000.
pinch takes scale above 0 and not 1 (above 1 zooms in), and optional x and y (default: the screen centre) and radius.
rotate takes x, y, radius, and degrees from -360 to 360, not 0 (clockwise).
double_tap takes x and y; it does not accept label or id.
long_press, pinch, rotate, double_tap, and scroll with distance, label, id, or
max_swipes need AXe 2.0 or later. Required tools, and that AXe can load
the selected Xcode's simulator frameworks, are checked before steps run.
Set defaults.status_bar to screenshot, low-battery, no-service, or charging to
override the simulator status bar during the run (needs AXe 2.0+ and Xcode 27+).
When the run ends, every status bar override on that simulator is cleared,
including any that were set before the run.
Set defaults.location to {"latitude": 37.7749, "longitude": -122.4194} to apply
a simulated location before the steps. The location receipt reports command
acknowledgement; use app readback to verify delivery. This setting persists
after the run; clear it with xcrun simctl location <UDID> clear when wanted.
Set defaults.failure_screenshot to true to collect the current simulator display
after a failed step, with a five-second capture budget that respects cancellation.
It does not relaunch the app and may show another app or the home screen.
The original failure is retained. Evidence paths are relative to output_dir.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			planPathVal := *planPath
			if strings.TrimSpace(planPathVal) == "" {
				return d.RequiredFlag("--plan")
			}

			absPlanPath, err := d.Abs(planPathVal)
			if err != nil {
				return fmt.Errorf("screenshots run: resolve plan path: %w", err)
			}

			plan, err := screenshots.LoadPlanUnvalidated(absPlanPath)
			if err != nil {
				err = shared.ClassifyLocalFileError(err, "--plan", shared.DiagnosticFileInvalidFormat)
				if shared.IsValidationError(err) {
					err = shared.WithJSONRecoveryHint(err, "Check that --plan points to a readable file and run asc screenshots validate-plan --plan PLAN_PATH.")
				}
				return fmt.Errorf("screenshots run: %w", err)
			}

			if override := strings.TrimSpace(*bundleID); override != "" {
				plan.App.BundleID = override
			}
			if override := strings.TrimSpace(*udid); override != "" {
				plan.App.UDID = override
			}
			outputParameter := "--output-dir"
			if override := *outputDir; strings.TrimSpace(override) != "" {
				plan.App.OutputDir = override
			} else if strings.TrimSpace(plan.App.OutputDir) != "" {
				outputParameter = "--plan"
			}
			if strings.TrimSpace(plan.App.OutputDir) == "" {
				plan.App.OutputDir = screenshots.DefaultPlanOutputDir
			}
			plan.App.OutputDir = d.OSPath(plan.App.OutputDir)

			result, err := screenshots.RunPlan(ctx, plan)
			if err != nil {
				err = classifyRunPreflightError(err, strings.TrimSpace(*bundleID) != "")
				if _, typed := shared.DiagnosticFromError(err); !typed {
					err = classifyRunStageError(err, outputParameter)
				}
				err = fmt.Errorf("screenshots run: %w", err)
			}
			if result != nil {
				return errors.Join(err, d.PrintOutput(result, *output.Output, *output.Pretty))
			}
			return err
		},
	}
}

// hostGOOS is the platform the command runs on. Simulators exist only on macOS.
var hostGOOS = runtime.GOOS

func classifyRunPreflightError(err error, bundleOverride bool) error {
	diagnose := func(code shared.DiagnosticCode, parameter string, hint shared.JSONHint) error {
		return shared.WithJSONRecoveryHint(shared.WithDiagnostic(shared.NewValidationError(err), code, parameter), hint)
	}
	if validation, ok := errors.AsType[*screenshots.PlanValidationError](err); ok {
		if bundleOverride && validation.Code == screenshots.PlanErrInvalidBundleID {
			return diagnose(shared.DiagnosticInvalidInput, "--bundle-id", "Check the bundle identifier supplied with --bundle-id.")
		}
		return diagnose(shared.DiagnosticInvalidInput, "--plan", "Run asc screenshots validate-plan --plan PLAN_PATH to check the plan fields and steps.")
	}
	if _, ok := errors.AsType[*screenshots.SimulatorSelectionError](err); ok {
		return diagnose(shared.DiagnosticStateNotReady, "--udid", "Run xcrun simctl list devices and pass the UDID of an available, booted simulator with --udid.")
	}
	switch {
	case hostGOOS != "darwin" && (errors.Is(err, screenshots.ErrAXeRequired) || errors.Is(err, screenshots.ErrXcrunNotFound)):
		const hint = "Run this command on a Mac with Xcode and AXe installed."
		err = shared.NewErrorWithCause(fmt.Errorf("iOS simulators run only on macOS; current platform is %s", hostGOOS), err)
		return shared.WithDiagnostic(shared.WithRecoveryHints(shared.NewValidationError(err), hint, hint), shared.DiagnosticDependencyFailed, "")
	case errors.Is(err, screenshots.ErrAXeRequired):
		return diagnose(shared.DiagnosticDependencyFailed, "", "Install AXe and add axe to PATH.")
	case errors.Is(err, screenshots.ErrAXeTooOld):
		return diagnose(shared.DiagnosticDependencyFailed, "", "Install AXe 2.0.0 or later and check axe --version.")
	case errors.Is(err, screenshots.ErrAXeFrameworks):
		return diagnose(shared.DiagnosticDependencyFailed, "", "Check the selected Xcode with xcode-select -p, or install an AXe version compatible with it.")
	case errors.Is(err, screenshots.ErrXcrunNotFound):
		return diagnose(shared.DiagnosticDependencyFailed, "", "Install Xcode and add xcrun to PATH.")
	default:
		return err
	}
}

const runStepHint shared.JSONHint = "Step STEP_NUMBER (STEP_ACTION) did not complete. Check its error in the receipt on stdout and that the app shows what the step needs. Set defaults.failure_screenshot to true to capture the screen when a step fails."

// classifyRunStageError types a failure RunPlan attributed to its output
// directory, simulator setup, or a step. outputParameter names the input that
// chose the output directory. Cancellation stays untyped.
func classifyRunStageError(err error, outputParameter string) error {
	runErr, ok := errors.AsType[*screenshots.RunError](err)
	if !ok || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	diagnose := func(code shared.DiagnosticCode, parameter string, hint shared.JSONHint) error {
		return shared.WithJSONRecoveryHint(shared.WithDiagnostic(shared.NewValidationError(err), code, parameter), hint)
	}
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return diagnose(shared.DiagnosticDependencyFailed, "", "Install Xcode and AXe, then add xcrun and axe to PATH.")
	case runErr.Stage == screenshots.RunStageSetup:
		return diagnose(shared.DiagnosticDependencyFailed, "", "Check that xcrun simctl and axe can control the selected simulator. defaults.status_bar needs AXe 2.0 or later and Xcode 27 or later.")
	}
	if runErr.Stage == screenshots.RunStageOutput || runErr.Action == screenshots.ActionScreenshot {
		code, ok := shared.LocalFileDiagnostic(err, "")
		if !ok && errors.Is(err, syscall.ENOTDIR) {
			code, ok = shared.DiagnosticInvalidInput, true
		}
		if ok {
			return diagnose(code, outputParameter, "Set --output-dir, or app.output_dir in the plan, to a directory path you can write.")
		}
	}
	if runErr.Stage != screenshots.RunStageStep {
		return err
	}
	return shared.WithRecoveryTemplate(shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, ""), runStepHint,
		"STEP_NUMBER", strconv.Itoa(runErr.Step), "STEP_ACTION", string(runErr.Action))
}
