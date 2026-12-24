package screenshots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/credentialenv"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// RunStepResult reports one executed step.
type RunStepResult struct {
	Index      int    `json:"index"`
	Action     string `json:"action"`
	Status     string `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

// RunResult is the structured output for a plan run.
type RunResult struct {
	BundleID  string                        `json:"bundle_id"`
	UDID      string                        `json:"udid"`
	OutputDir string                        `json:"output_dir"`
	Steps     []RunStepResult               `json:"steps"`
	Location  *asc.ScreenshotLocationResult `json:"location,omitempty"`

	FailureEvidence *asc.ScreenshotFailureEvidence `json:"failureEvidence,omitempty"`
}

// RunStage names the part of a plan run that failed.
type RunStage string

const (
	RunStageOutput RunStage = "output"
	RunStageSetup  RunStage = "setup"
	RunStageStep   RunStage = "step"
)

// RunError attributes a RunPlan failure to its stage. Step and Action name the
// failed step when Stage is RunStageStep. Its message is Err's.
type RunError struct {
	Stage  RunStage
	Step   int
	Action StepAction
	Err    error
}

func (e *RunError) Error() string { return e.Err.Error() }
func (e *RunError) Unwrap() error { return e.Err }

// DefaultPlanOutputDir is where a plan without app.output_dir writes its
// screenshots, relative to the working directory.
const DefaultPlanOutputDir = "./screenshots/raw"

// RunPlan executes a validated plan.
func RunPlan(ctx context.Context, plan *Plan) (*RunResult, error) {
	return runPlan(ctx, plan, nil)
}

// runPlanWithRoot is the matrix-only execution path. Its screenshot output is
// published through the retained rooted destination instead of handing the
// private attempt pathname to a provider that may write through a swapped
// directory entry.
func runPlanWithRoot(ctx context.Context, plan *Plan, outputRoot rootfs.Root) (*RunResult, error) {
	return runPlan(ctx, plan, &outputRoot)
}

func runPlan(ctx context.Context, plan *Plan, rootedOutput *rootfs.Root) (_ *RunResult, runErr error) {
	if plan == nil {
		return nil, fmt.Errorf("plan is required")
	}
	if err := validatePlan(plan); err != nil {
		return nil, err
	}
	if rootedOutput == nil {
		if err := checkPlanCaptureTools(ctx, plan); err != nil {
			return nil, &RunError{Stage: RunStageSetup, Err: err}
		}
	}

	udid := strings.TrimSpace(plan.App.UDID)
	if udid == "" {
		udid = "booted"
	}
	for _, step := range plan.Steps {
		if plan.Defaults.StatusBar != "" || plan.Defaults.Location != nil || StepAction(strings.TrimSpace(strings.ToLower(string(step.Action)))) != ActionWait {
			if rootedOutput != nil && !strings.EqualFold(udid, "booted") && plan.matrixTargetVerified {
				break
			}
			resolved, err := resolveSimulatorUDID(ctx, udid)
			if err != nil {
				return nil, &RunError{Stage: RunStageSetup, Err: err}
			}
			udid = resolved
			if rootedOutput == nil {
				release, lockErr := acquireMatrixSimulatorLock(ctx, udid)
				if lockErr != nil {
					return nil, lockErr
				}
				defer func() { runErr = errors.Join(runErr, release()) }()
			}
			break
		}
	}
	outputDir := plan.App.OutputDir
	if strings.TrimSpace(outputDir) == "" {
		outputDir = DefaultPlanOutputDir
	}
	var absOutputDir string
	var err error
	if rootedOutput == nil {
		absOutputDir, err = filepath.Abs(outputDir)
		if err != nil {
			return nil, &RunError{Stage: RunStageOutput, Err: fmt.Errorf("resolve output dir: %w", err)}
		}
		if err := os.MkdirAll(absOutputDir, 0o755); err != nil {
			return nil, &RunError{Stage: RunStageOutput, Err: fmt.Errorf("create output dir: %w", err)}
		}
	} else {
		absOutputDir = rootedOutput.Path()
	}
	failureTarget := plan.failureTarget
	if plan.Defaults.FailureScreenshot && failureTarget == nil {
		failureRoot, err := rootfs.New(absOutputDir)
		if err != nil {
			return nil, &RunError{Stage: RunStageOutput, Err: fmt.Errorf("prepare failure screenshot output: %w", err)}
		}
		defer func() { runErr = errors.Join(runErr, failureRoot.Close()) }()
		failureTarget = &failureScreenshotTarget{root: failureRoot, outputDir: absOutputDir}
	}

	result := &RunResult{
		BundleID:  plan.App.BundleID,
		UDID:      udid,
		OutputDir: absOutputDir,
		Steps:     make([]RunStepResult, 0, len(plan.Steps)),
	}
	terminateRunningProcess := plan.App.terminateRunningProcess
	for _, arg := range plan.App.LaunchArguments {
		if isLocaleLaunchArgument(arg) {
			terminateRunningProcess = true
			break
		}
	}

	if location := plan.Defaults.Location; location != nil {
		coordinate := formatFloat(*location.Latitude) + "," + formatFloat(*location.Longitude)
		locationCtx, cancel := context.WithTimeout(ctx, matrixSubprocessTimeout)
		err := runExternal(locationCtx, "xcrun", "simctl", "location", udid, "set", coordinate)
		cancel()
		if err != nil {
			return nil, &RunError{Stage: RunStageSetup, Err: fmt.Errorf("apply simulated location: %w", err)}
		}
		result.Location = &asc.ScreenshotLocationResult{
			Latitude: *location.Latitude, Longitude: *location.Longitude, Status: "applied",
		}
	}

	if preset := plan.Defaults.StatusBar; preset != "" {
		defer func() {
			clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), matrixSubprocessTimeout)
			defer cancel()
			if clearErr := runExternal(clearCtx, "axe", "settings", "status-bar", "clear", "--udid", udid); clearErr != nil {
				runErr = errors.Join(runErr, &RunError{Stage: RunStageSetup, Err: fmt.Errorf("clear status bar overrides: %w", clearErr)})
			}
		}()
		if err := runExternal(ctx, "axe", "settings", "status-bar", "preset", preset, "--udid", udid); err != nil {
			err = &RunError{Stage: RunStageSetup, Err: fmt.Errorf("apply status bar preset %q: %w", preset, err)}
			if result.Location != nil {
				return result, err
			}
			return nil, err
		}
	}

	for i, step := range plan.Steps {
		start := time.Now()
		action := StepAction(strings.TrimSpace(strings.ToLower(string(step.Action))))
		stepResult := RunStepResult{
			Index:  i + 1,
			Action: string(action),
			Status: "ok",
		}

		if err := runStep(ctx, action, step, plan.App.BundleID, plan.App.LaunchArguments, terminateRunningProcess, udid, absOutputDir, rootedOutput); err != nil {
			if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
				tool := "axe"
				if action == ActionLaunch {
					tool = "xcrun"
				}
				err = fmt.Errorf("%s: %w", tool, exitErr)
			}
			stepResult.Status = "error"
			stepResult.Error = err.Error()
			stepResult.DurationMS = time.Since(start).Milliseconds()
			result.Steps = append(result.Steps, stepResult)
			if plan.Defaults.FailureScreenshot {
				result.FailureEvidence = collectFailureScreenshot(ctx, *failureTarget, udid, stepResult)
			}
			return result, &RunError{Stage: RunStageStep, Step: i + 1, Action: action, Err: fmt.Errorf("step %d (%s): %w", i+1, string(action), err)}
		}
		if action == ActionLaunch {
			terminateRunningProcess = false
		}
		stepResult.DurationMS = time.Since(start).Milliseconds()
		result.Steps = append(result.Steps, stepResult)

		if action == ActionScreenshot && i == len(plan.Steps)-1 {
			break
		}
		if plan.Defaults.PostActionDelayMS > 0 && action != ActionWait && action != ActionWaitFor {
			delay := time.Duration(plan.Defaults.PostActionDelayMS) * time.Millisecond
			if err := waitContext(ctx, delay); err != nil {
				return result, err
			}
		}
	}

	return result, nil
}

func runStep(ctx context.Context, action StepAction, step PlanStep, bundleID string, launchArguments []string, terminateRunningProcess bool, udid, outputDir string, rootedOutput *rootfs.Root) error {
	switch action {
	case ActionLaunch:
		args := []string{"simctl", "launch"}
		if terminateRunningProcess {
			args = append(args, "--terminate-running-process")
		}
		args = append(args, udid, bundleID)
		args = append(args, launchArguments...)
		return runExternal(ctx, "xcrun", args...)
	case ActionTap:
		return runTapStep(ctx, step, udid)
	case ActionLongPress:
		holdMS := 1000
		if step.DurationMS != nil {
			holdMS = *step.DurationMS
		}
		return runTapStep(ctx, step, udid, "--hold", formatFloat(float64(holdMS)/1000))
	case ActionButton:
		args := []string{"button", stringValue(step.Button)}
		if step.DurationMS != nil {
			args = append(args, "--duration", formatFloat(float64(*step.DurationMS)/1000))
		}
		args = append(args, "--udid", udid)
		return runExternal(ctx, "axe", args...)
	case ActionPinch:
		args := []string{"gesture", "pinch", "--scale", formatFloat(floatValue(step.Scale))}
		if step.X != nil {
			args = append(args, "-x", formatFloat(*step.X), "-y", formatFloat(floatValue(step.Y)))
		}
		if step.Radius != nil {
			args = append(args, "--radius", formatFloat(*step.Radius))
		}
		args = append(args, "--udid", udid)
		return runExternal(ctx, "axe", args...)
	case ActionRotate:
		return runExternal(ctx, "axe", "gesture", "rotate",
			"-x", formatFloat(floatValue(step.X)),
			"-y", formatFloat(floatValue(step.Y)),
			"--radius", formatFloat(floatValue(step.Radius)),
			"--degrees="+formatFloat(floatValue(step.Degrees)),
			"--udid", udid)
	case ActionDoubleTap:
		return runExternal(ctx, "axe", "gesture", "double-tap",
			"-x", formatFloat(floatValue(step.X)),
			"-y", formatFloat(floatValue(step.Y)),
			"--udid", udid)
	case ActionType:
		text := stringValue(step.Text)
		if strings.HasPrefix(text, "-") {
			return runExternal(ctx, "axe", "type", "--udid", udid, "--", text)
		}
		return runExternal(ctx, "axe", "type", text, "--udid", udid)
	case ActionKeySequence:
		keycodes := make([]string, 0, len(step.Keycodes))
		for _, keycode := range step.Keycodes {
			keycodes = append(keycodes, strconv.Itoa(keycode))
		}
		return runExternal(ctx, "axe", "key-sequence", "--keycodes", strings.Join(keycodes, ","), "--udid", udid)
	case ActionScroll:
		return runScrollStep(ctx, step, udid)
	case ActionSwipe:
		args := []string{
			"swipe",
			"--start-x", formatFloat(floatValue(step.X)),
			"--start-y", formatFloat(floatValue(step.Y)),
			"--end-x", formatFloat(floatValue(step.EndX)),
			"--end-y", formatFloat(floatValue(step.EndY)),
		}
		if step.DurationMS != nil {
			args = append(args, "--duration", formatFloat(float64(*step.DurationMS)/1000))
		}
		args = append(args, "--udid", udid)
		return runExternal(ctx, "axe", args...)
	case ActionWait:
		return waitContext(ctx, time.Duration(intValue(step.DurationMS))*time.Millisecond)
	case ActionWaitFor:
		return runWaitForStep(ctx, step, udid, axeMatchesTarget, time.Now)
	case ActionScreenshot:
		req := CaptureRequest{
			Provider: ProviderAXe,
			// Screenshot steps capture the current app session state; launch is explicit.
			BundleID:          "",
			UDID:              udid,
			simulatorResolved: true,
			Name:              stringValue(step.Name),
			OutputDir:         outputDir,
		}
		var err error
		if rootedOutput != nil {
			_, err = captureWithRoot(ctx, req, *rootedOutput)
		} else {
			_, err = Capture(ctx, req)
		}
		return err
	default:
		return fmt.Errorf("unsupported action %q", action)
	}
}

func runWaitForStep(ctx context.Context, step PlanStep, udid string, matchesTarget func(context.Context, string, PlanStep) (bool, error), now func() time.Time) error {
	timeout := intValue(step.TimeoutMS)
	if timeout <= 0 {
		timeout = 15000
	}
	poll := intValue(step.PollIntervalMS)
	if poll <= 0 {
		poll = 400
	}

	deadline := now().Add(time.Duration(timeout) * time.Millisecond)
	deadlineErr := fmt.Errorf("wait_for timed out after %dms", timeout)
	if parentDeadline, ok := ctx.Deadline(); ok && !parentDeadline.After(deadline) {
		deadline = parentDeadline
		deadlineErr = context.DeadlineExceeded
	}
	stepCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for {
		matched, err := matchesTarget(stepCtx, udid, step)
		if err := ctx.Err(); err != nil {
			return err
		}
		if stepCtx.Err() != nil || !now().Before(deadline) {
			return deadlineErr
		}
		if err != nil {
			return err
		}
		if matched {
			return nil
		}
		if err := waitContext(stepCtx, time.Duration(poll)*time.Millisecond); err != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			return deadlineErr
		}
	}
}

func runTapStep(ctx context.Context, step PlanStep, udid string, extra ...string) error {
	var args []string
	switch {
	case hasString(step.Label):
		args = appendAxeFlagValue([]string{"tap"}, "--label", stringValue(step.Label))
	case hasString(step.ID):
		args = appendAxeFlagValue([]string{"tap"}, "--id", stringValue(step.ID))
	default:
		args = []string{"tap", "-x", formatFloat(floatValue(step.X)), "-y", formatFloat(floatValue(step.Y))}
	}
	args = append(args, extra...)
	args = append(args, "--udid", udid)
	return runExternal(ctx, "axe", args...)
}

func runScrollStep(ctx context.Context, step PlanStep, udid string) error {
	args := []string{"gesture", "scroll-" + stringValue(step.Direction)}
	if step.Distance != nil {
		args = append(args, "--distance", formatFloat(*step.Distance))
	}
	switch {
	case hasString(step.Label):
		args = appendAxeFlagValue(args, "--until-label", stringValue(step.Label))
	case hasString(step.ID):
		args = appendAxeFlagValue(args, "--until-id", stringValue(step.ID))
	}
	if step.MaxSwipes != nil {
		args = append(args, "--max-swipes", strconv.Itoa(*step.MaxSwipes))
	}
	args = append(args, "--udid", udid)
	return runExternal(ctx, "axe", args...)
}

func appendAxeFlagValue(args []string, flagName, value string) []string {
	if strings.HasPrefix(value, "-") {
		return append(args, flagName+"="+value)
	}
	return append(args, flagName, value)
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func axeMatchesTarget(ctx context.Context, udid string, step PlanStep) (bool, error) {
	out, err := runExternalOutput(ctx, "axe", "describe-ui", "--udid", udid)
	if err != nil {
		return false, err
	}

	var root any
	if err := json.Unmarshal([]byte(out), &root); err != nil {
		return false, fmt.Errorf("axe describe-ui: parse JSON: %w", err)
	}

	targetID := strings.TrimSpace(stringValue(step.ID))
	targetLabel := strings.TrimSpace(stringValue(step.Label))
	targetContains := strings.ToLower(strings.TrimSpace(stringValue(step.Contains)))
	return nodeMatches(root, targetID, targetLabel, targetContains), nil
}

func nodeMatches(node any, targetID, targetLabel, targetContains string) bool {
	switch n := node.(type) {
	case map[string]any:
		id := toString(n["AXUniqueId"])
		label := toString(n["AXLabel"])
		value := toString(n["AXValue"])

		if targetID != "" && strings.EqualFold(id, targetID) {
			return true
		}
		if targetLabel != "" && strings.EqualFold(label, targetLabel) {
			return true
		}
		if targetContains != "" {
			labelLC := strings.ToLower(label)
			valueLC := strings.ToLower(value)
			if strings.Contains(labelLC, targetContains) || strings.Contains(valueLC, targetContains) {
				return true
			}
		}

		for _, v := range n {
			if nodeMatches(v, targetID, targetLabel, targetContains) {
				return true
			}
		}
	case []any:
		for _, v := range n {
			if nodeMatches(v, targetID, targetLabel, targetContains) {
				return true
			}
		}
	}
	return false
}

func toString(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	default:
		return fmt.Sprintf("%v", t)
	}
}

func runExternal(ctx context.Context, name string, args ...string) error {
	_, err := runExternalOutput(ctx, name, args...)
	return err
}

func screenshotCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = sanitizedScreenshotChildEnv()
	isolateScreenshotProcess(cmd)
	// A command that succeeded fails if its output pipes outlast this delay,
	// which a busy host easily stretches past a few milliseconds.
	cmd.WaitDelay = 5 * time.Second
	// A canceled command's output is discarded, so don't wait for it. os/exec
	// reads WaitDelay only after Cancel returns.
	cmd.Cancel = func() error {
		cmd.WaitDelay = 50 * time.Millisecond
		return killScreenshotProcess(cmd)
	}
	return cmd
}

func runExternalOutput(ctx context.Context, name string, args ...string) (string, error) {
	cmd := screenshotCommand(ctx, name, args...)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		output := strings.TrimSpace(string(out))
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			stderr := strings.TrimSpace(string(exitErr.Stderr))
			if stderr != "" {
				if output != "" {
					output += "\n" + stderr
				} else {
					output = stderr
				}
			}
		}
		if name == "axe" && isAXeFrameworkLoadError(output) {
			return "", ErrAXeFrameworks
		}
		if output == "" {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		return "", fmt.Errorf("%s: %w (output: %s)", name, err, output)
	}
	return string(out), nil
}

func sanitizedScreenshotChildEnv() []string {
	env := os.Environ()
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if credentialenv.IsSensitive(name) {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func waitContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func intValue(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func floatValue(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

func isLocaleLaunchArgument(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == "-AppleLocale" || name == "-AppleLanguages"
}
