package screenshots

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AXeProvider captures a screenshot via the AXe CLI.
type AXeProvider struct{}

// Capture launches the requested app and captures a screenshot via AXe.
func (p *AXeProvider) Capture(ctx context.Context, req CaptureRequest) (string, error) {
	udid, err := req.simulatorUDID(ctx)
	if err != nil {
		return "", err
	}
	req.UDID = udid
	return captureAXe(ctx, req)
}

func (req CaptureRequest) simulatorUDID(ctx context.Context) (string, error) {
	if req.simulatorResolved {
		return req.UDID, nil
	}
	return resolveSimulatorUDID(ctx, req.UDID)
}

func captureAXe(ctx context.Context, req CaptureRequest) (string, error) {
	pngPath := filepath.Join(req.OutputDir, req.Name+".png")
	cmd := screenshotCommand(ctx, "axe", "screenshot", "--output", pngPath, "--udid", req.UDID)
	bundleID := strings.TrimSpace(req.BundleID)
	if bundleID != "" {
		if err := validateScreenshotBundleID(bundleID); err != nil {
			return "", err
		}
		if cmd.Err != nil {
			return "", fmt.Errorf("%w for screenshot capture; install axe and add it to PATH: %w", ErrAXeRequired, cmd.Err)
		}
		launchCmd := screenshotCommand(ctx, "xcrun", "simctl", "launch", req.UDID, bundleID)
		launchOut, launchErr := launchCmd.CombinedOutput()
		if launchErr != nil {
			return "", fmt.Errorf("xcrun simctl launch %q: %w (output: %s)", bundleID, launchErr, strings.TrimSpace(string(launchOut)))
		}
	}

	if req.WaitForLabel != "" {
		if err := runWaitForStep(ctx, PlanStep{Label: &req.WaitForLabel}, req.UDID, axeMatchesTarget, time.Now); err != nil {
			return "", fmt.Errorf("wait for app readiness: %w", err)
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if isAXeFrameworkLoadError(string(out)) {
			return "", ErrAXeFrameworks
		}
		return "", fmt.Errorf("axe: %w (output: %s)", err, strings.TrimSpace(string(out)))
	}

	if _, statErr := os.Stat(pngPath); statErr != nil {
		return "", fmt.Errorf("axe: screenshot not found at %q: %w", pngPath, statErr)
	}
	return pngPath, nil
}

func isAXeFrameworkLoadError(output string) bool {
	return strings.Contains(output, "Failed to load essential private frameworks") && strings.Contains(output, "SimulatorKit") ||
		strings.Contains(output, "could not load simulator support from the selected Xcode")
}

// ErrAXeFrameworks reports an AXe build that cannot load the selected Xcode's
// simulator frameworks.
var ErrAXeFrameworks = errors.New("AXe could not load SimulatorKit; check the selected Xcode with xcode-select -p, or install an AXe version compatible with it")

type SimulatorSelectionError struct{ error }

func (e *SimulatorSelectionError) Unwrap() error { return e.error }

// resolveSimulatorUDID validates an explicit UDID or selects the one booted
// iPhone or iPad simulator, because the AXe CLI needs a concrete, ready target.
func resolveSimulatorUDID(ctx context.Context, requested string) (string, error) {
	udid := strings.TrimSpace(requested)
	explicit := udid != "" && !strings.EqualFold(udid, "booted")
	devices, err := readMatrixSimulatorInventory(ctx)
	if err != nil {
		if explicit {
			return "", fmt.Errorf("find simulator %q: %w", udid, err)
		}
		return "", fmt.Errorf("find booted simulator: %w", err)
	}
	if explicit {
		device, found := findMatrixSimulatorDevice(devices, udid)
		if !found {
			return "", &SimulatorSelectionError{fmt.Errorf("simulator %q was not found; choose a UDID from xcrun simctl list devices", udid)}
		}
		if err := validateMatrixSimulatorDevice(device); err != nil {
			return "", &SimulatorSelectionError{fmt.Errorf("simulator %q: %w; select an available, booted simulator from xcrun simctl list devices", udid, err)}
		}
		return strings.TrimSpace(device.UDID), nil
	}
	var booted []matrixSimulatorDevice
	for _, device := range devices {
		family := matrixSimulatorFamily(device)
		if validateMatrixSimulatorDevice(device) == nil && (family == "iphone" || family == "ipad") {
			booted = append(booted, device)
		}
	}
	switch len(booted) {
	case 1:
		return strings.TrimSpace(booted[0].UDID), nil
	case 0:
		return "", &SimulatorSelectionError{errors.New("no iPhone or iPad simulator is booted; boot one or pass --udid")}
	default:
		names := make([]string, 0, len(booted))
		for _, device := range booted {
			names = append(names, fmt.Sprintf("%s (%s)", device.Name, device.UDID))
		}
		return "", &SimulatorSelectionError{fmt.Errorf("%d simulators are booted (%s); pass --udid to choose one", len(booted), strings.Join(names, ", "))}
	}
}
