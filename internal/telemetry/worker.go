package telemetry

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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

	return flushSpoolWhileEnabled(store, deliver, func() (bool, error) {
		return telemetryDeliveryAllowed(store)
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

func telemetryDeliveryAllowed(store spoolStore) (bool, error) {
	if reason := environmentOptOutReason(); reason != "" {
		purgeSpoolAfterOptOut(store, reason)
		return false, nil
	}
	state, err := loadCurrentState()
	if err != nil {
		debugf("telemetry worker disabled: %v", err)
		return false, nil
	}
	if enabled, reason := enabledFromState(state); !enabled {
		purgeSpoolAfterOptOut(store, reason)
		return false, nil
	}
	return true, nil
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
	for _, exact := range []string{
		"ASC_WEB_SESSION",
		"ASC_WEB_BROKER_TOKEN",
		"ASC_PRIVATE_KEY",
		"ASC_PRIVATE_KEY_B64",
		"ASC_PRIVATE_KEY_PATH",
		"ASC_BEARER_TOKEN",
		"ASC_BEARER_TOKEN_COMMAND",
		"ASC_KEY_ID",
		"ASC_ISSUER_ID",
		"ASC_SIGNING_SYNC_PASSWORD",
		"ASC_ENCRYPTION_KEY",
		"ASC_VENDOR_NUMBER",
	} {
		if strings.EqualFold(name, exact) {
			return true
		}
	}
	upper := strings.ToUpper(strings.TrimSpace(name))
	for _, prefix := range []string{"ASC_PRIVATE_KEY", "ASC_BEARER_TOKEN", "ASC_WEB_", "ASC_STOREKIT_", "ASC_ADS_"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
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
