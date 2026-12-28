package telemetry

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/credentialenv"
)

const (
	internalWorkerArg      = "--asc-internal-telemetry-worker"
	internalWorkerEnvVar   = "ASC_INTERNAL_TELEMETRY_WORKER"
	workerResourceName     = "telemetry-worker"
	workerDiagnosticName   = "telemetry-worker.log"
	maintenanceWorkerBatch = 16
	workerLockHandoff      = 100 * time.Millisecond
)

type eventSender func(Event, string) error

var startMaintenanceWorker = startDetachedMaintenanceWorker

func RunMaintenanceWorkerIfRequested(args []string) bool {
	if !isMaintenanceWorkerInvocation(args) {
		return false
	}
	if err := runDefaultMaintenanceWorker(); err != nil {
		debugf("telemetry worker failed: %v", err)
	}
	return true
}

func isMaintenanceWorkerInvocation(args []string) bool {
	return len(args) == 1 && args[0] == internalWorkerArg && os.Getenv(internalWorkerEnvVar) == "1"
}

func runDefaultMaintenanceWorker() error {
	store, err := defaultSpoolStore()
	if err != nil {
		return err
	}
	workerPath := filepath.Join(filepath.Dir(store.path), workerResourceName)
	return runMaintenanceWorker(workerPath, store, sendHTTPEventToEndpoint)
}

func runMaintenanceWorker(workerPath string, store spoolStore, deliver eventSender) error {
	unlock, err := lockTelemetryFile(workerPath, workerLockHandoff, "worker")
	if errors.Is(err, errTelemetryLockBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()

	// An event keeps the install ID it was queued with, which the user may have
	// deleted or replaced since.
	var installID string
	return flushSpoolWhileEnabled(store, func(event Event, endpoint string) error {
		if event.InstallID != nil && *event.InstallID != installID {
			event.InstallID = nil
		}
		return deliver(event, endpoint)
	}, func() (allowed bool, err error) {
		allowed, installID, err = telemetryDeliveryAllowed(store)
		return allowed, err
	})
}

func flushSpoolWhileEnabled(
	store spoolStore,
	deliver eventSender,
	deliveryAllowed func() (bool, error),
) error {
	failedEndpoints := make(map[string]struct{})
	for {
		records, err := store.snapshot()
		if err != nil {
			return err
		}

		delivered := make(map[string]struct{}, maintenanceWorkerBatch)
		attempts := 0
		for _, record := range records {
			if attempts == maintenanceWorkerBatch {
				break
			}
			if _, failed := failedEndpoints[record.Endpoint]; failed {
				continue
			}
			allowed, err := deliveryAllowed()
			if err != nil {
				return err
			}
			if !allowed {
				return nil
			}
			attempts++
			if err := deliver(record.Event, record.Endpoint); err != nil {
				if isPermanentDeliveryError(err) {
					delivered[record.Event.EventID] = struct{}{}
					debugf("telemetry event permanently rejected: %v", err)
					continue
				}
				failedEndpoints[record.Endpoint] = struct{}{}
				debugf("telemetry send failed: %v", err)
				continue
			}
			delivered[record.Event.EventID] = struct{}{}
		}
		if err := store.removeDelivered(delivered); err != nil {
			return err
		}
		if attempts == 0 {
			return nil
		}
	}
}

// telemetryDeliveryAllowed reports whether queued events may be sent and the
// install ID they may carry, empty when none.
func telemetryDeliveryAllowed(store spoolStore) (allowed bool, installID string, err error) {
	if reason := environmentOptOutReason(); reason != "" {
		purgeSpoolAfterOptOut(store, reason)
		return false, "", nil
	}
	state, err := loadCurrentState()
	if err != nil {
		debugf("telemetry worker disabled: %v", err)
		return false, "", nil
	}
	if enabled, reason := enabledFromState(state); !enabled {
		purgeSpoolAfterOptOut(store, reason)
		return false, "", nil
	}
	if state.InstallIDOptIn {
		installID = state.InstallID
	}
	return true, installID, nil
}

func purgeSpoolAfterOptOut(store spoolStore, reason string) {
	if err := store.purge(); err != nil {
		debugf("telemetry spool purge failed after %s: %v", reason, err)
		return
	}
	debugf("telemetry spool purged after %s", reason)
}

func startDetachedMaintenanceWorker() error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	command := exec.Command(executable, internalWorkerArg)
	command.Env = maintenanceWorkerEnvironment(os.Environ())
	configureDetachedProcess(command)

	var diagnostic *os.File
	if debugEnabled() {
		store, pathErr := defaultSpoolStore()
		if pathErr != nil {
			debugf("telemetry worker diagnostics unavailable: %v", pathErr)
		} else if err := ensureSecureTelemetryDirectory(filepath.Dir(store.path)); err != nil {
			debugf("telemetry worker diagnostics unavailable: %v", err)
		} else {
			diagnosticPath := filepath.Join(filepath.Dir(store.path), workerDiagnosticName)
			diagnostic, err = os.OpenFile(diagnosticPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				debugf("telemetry worker diagnostics unavailable: %v", err)
			} else if err := diagnostic.Chmod(0o600); err != nil {
				_ = diagnostic.Close()
				diagnostic = nil
				debugf("telemetry worker diagnostics unavailable: %v", err)
			} else {
				command.Stderr = diagnostic
				debugf("telemetry worker diagnostics: %s", diagnosticPath)
			}
		}
	}

	if err := command.Start(); err != nil {
		if diagnostic != nil {
			_ = diagnostic.Close()
		}
		return fmt.Errorf("start worker: %w", err)
	}
	if diagnostic != nil {
		_ = diagnostic.Close()
	}
	if err := command.Process.Release(); err != nil {
		return fmt.Errorf("release worker: %w", err)
	}
	return nil
}

func maintenanceWorkerEnvironment(environment []string) []string {
	result := make([]string, 0, len(environment)+1)
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		if isSensitiveTelemetryWorkerEnvKey(name) {
			continue
		}
		result = append(result, entry)
	}
	return setEnvironmentValue(result, internalWorkerEnvVar, "1")
}

func isSensitiveTelemetryWorkerEnvKey(name string) bool {
	return credentialenv.IsSensitive(name) || strings.EqualFold(strings.TrimSpace(name), "ASC_VENDOR_NUMBER")
}

func setEnvironmentValue(environment []string, key, value string) []string {
	result := make([]string, 0, len(environment)+1)
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		if name != key {
			result = append(result, entry)
		}
	}
	return append(result, key+"="+value)
}
