package screenshots

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

var (
	ErrAXeRequired = errors.New("AXe is required")
	ErrAXeTooOld   = errors.New("requires AXe 2.0.0 or later")
)

func checkPlanCaptureTools(ctx context.Context, plan *Plan) error {
	var version string
	binary, err := findPlanAXe(ctx, plan, &version)
	if err != nil || binary == "" {
		return err
	}
	return checkAXeFrameworks(ctx, binary)
}

// findPlanAXe returns an AXe executable new enough for plan, or an empty path
// when plan does not need AXe. It reads the AXe version into version unless an
// earlier call already did.
func findPlanAXe(ctx context.Context, plan *Plan, version *string) (string, error) {
	requirement, needsVersionTwo := planCaptureToolRequirement(plan)
	if requirement == "" {
		return "", nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	binary, err := exec.LookPath("axe")
	if err != nil {
		return "", fmt.Errorf("%w by %s; install axe and add it to PATH", ErrAXeRequired, requirement)
	}
	if needsVersionTwo {
		if *version == "" {
			if *version, err = readAXeVersion(ctx, binary, requirement); err != nil {
				return "", err
			}
		}
		if semver.Compare("v"+*version, "v2.0.0") < 0 {
			return "", fmt.Errorf("%s %w; found %s", requirement, ErrAXeTooOld, *version)
		}
	}
	return binary, nil
}

// checkAXeFrameworks lists simulators with AXe, which loads the same Xcode
// frameworks as every capture step and changes nothing. Only a framework load
// failure is reported; the steps report any other AXe problem.
func checkAXeFrameworks(ctx context.Context, binary string) error {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	command := screenshotCommand(probeCtx, binary, "list-simulators")
	output := cappedMatrixBuffer{limit: 64 << 10}
	command.Stdout, command.Stderr = &output, &output
	err := command.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil || !isAXeFrameworkLoadError(string(output.Bytes())) {
		return nil
	}
	version, err := readAXeVersion(ctx, binary, "the framework check")
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return ErrAXeFrameworks
	case semver.Compare("v"+version, "v1.8.0") < 0:
		return fmt.Errorf("%w (found AXe %s; Xcode 27 needs AXe 1.8.0 or later)", ErrAXeFrameworks, version)
	default:
		return fmt.Errorf("%w (found AXe %s)", ErrAXeFrameworks, version)
	}
}

func readAXeVersion(ctx context.Context, binary, requirement string) (string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(probeCtx, binary, "--version")
	command.Env = sanitizedScreenshotChildEnv()
	command.WaitDelay = time.Second
	output := cappedMatrixBuffer{limit: 1024}
	command.Stdout, command.Stderr = &output, io.Discard
	err := command.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if probeCtx.Err() != nil {
		return "", fmt.Errorf("AXe version check timed out while checking %s", requirement)
	}
	if err != nil {
		return "", fmt.Errorf("check AXe version for %s: %w", requirement, err)
	}
	version := strings.TrimPrefix(strings.TrimSpace(string(output.Bytes())), "v")
	if output.exceeded || !semver.IsValid("v"+version) {
		return "", fmt.Errorf("cannot determine AXe version required by %s; install AXe 2.0.0 or later", requirement)
	}
	return version, nil
}

// checkMatrixCaptureTools checks the base plan for the variants that use its
// steps and each variant that has its own, then AXe's frameworks once.
func checkMatrixCaptureTools(ctx context.Context, base *Plan, variants []MatrixContentVariant) error {
	var axe, version string
	baseChecked := false
	for _, variant := range variants {
		if variant.Steps == nil && baseChecked {
			continue
		}
		binary, err := findPlanAXe(ctx, variant.plan(base), &version)
		if err != nil {
			if variant.Steps != nil {
				return fmt.Errorf("content variant %q: %w", variant.ID, err)
			}
			return err
		}
		baseChecked = baseChecked || variant.Steps == nil
		axe = cmp.Or(axe, binary)
	}
	if axe == "" {
		return nil
	}
	return checkAXeFrameworks(ctx, axe)
}

func planCaptureToolRequirement(plan *Plan) (string, bool) {
	if plan.Defaults.StatusBar != "" {
		return "defaults.status_bar", true
	}
	var first string
	for index, step := range plan.Steps {
		action := StepAction(strings.TrimSpace(strings.ToLower(string(step.Action))))
		if action == ActionLaunch || action == ActionWait {
			continue
		}
		requirement := fmt.Sprintf("step %d (%s)", index+1, action)
		if first == "" {
			first = requirement
		}
		switch action {
		case ActionLongPress, ActionPinch, ActionRotate, ActionDoubleTap:
			return requirement, true
		case ActionScroll:
			if step.Distance != nil || hasString(step.Label) || hasString(step.ID) || step.MaxSwipes != nil {
				return requirement, true
			}
		}
	}
	return first, false
}
