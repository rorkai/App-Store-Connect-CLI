package telemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

const (
	stateDirName       = ".asc"
	stateFileName      = "telemetry.json"
	lockTimeout        = 2 * time.Second
	lockPollInterval   = 10 * time.Millisecond
	noticeLockTimeout  = 25 * time.Millisecond
	stateReadLockWait  = 100 * time.Millisecond
	legacyLockStaleAge = 30 * time.Second
	maxStateFileBytes  = 64 * 1024
)

var errTelemetryLockBusy = errors.New("telemetry lock busy")

type State struct {
	InstallID      string `json:"install_id,omitempty"`
	InstallIDOptIn bool   `json:"install_id_opt_in,omitempty"`
	Disabled       bool   `json:"disabled,omitempty"`
	NoticeShown    bool   `json:"notice_shown,omitempty"`
	UpdatedAt      string `json:"updated_at,omitempty"`
}

type Status struct {
	Path             string `json:"path"`
	Enabled          bool   `json:"enabled"`
	InstallIDEnabled bool   `json:"install_id_enabled"`
	InstallID        string `json:"install_id,omitempty"`
	Reason           string `json:"reason,omitempty"`
	Endpoint         string `json:"endpoint,omitempty"`
}

func StatePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("telemetry: failed to resolve home directory: %w", err)
	}
	return filepath.Join(home, stateDirName, stateFileName), nil
}

func ReadStatus() (Status, error) {
	path, err := StatePath()
	if err != nil {
		return Status{}, err
	}
	st, err := loadState(path)
	if err != nil {
		return Status{}, err
	}
	enabled, reason := enabledFromState(st)
	status := Status{
		Path:             path,
		Enabled:          enabled,
		InstallIDEnabled: st.InstallIDOptIn,
		Reason:           reason,
		Endpoint:         endpoint(),
	}
	if st.InstallIDOptIn {
		status.InstallID = st.InstallID
	}
	return status, nil
}

// optedInInstallID returns the install ID only when the user opted in to it.
// Without opt-in it reads state and writes nothing.
func optedInInstallID() (string, bool) {
	st, err := loadCurrentState()
	if err != nil || !st.InstallIDOptIn {
		return "", false
	}
	if st.InstallID != "" {
		return st.InstallID, true
	}
	id, err := ensureInstallID(0)
	if err != nil || id == "" {
		return "", false
	}
	return id, true
}

func ensureInstallID(wait time.Duration) (string, error) {
	path, err := StatePath()
	if err != nil {
		return "", err
	}

	var installID string
	if err := updateStateWithLockTimeout(path, wait, func(st *State) error {
		if strings.TrimSpace(st.InstallID) == "" {
			st.InstallID = uuid.NewString()
		}
		installID = st.InstallID
		return nil
	}); err != nil {
		return "", err
	}
	return installID, nil
}

func SetEnabled(enabled bool) error {
	path, err := StatePath()
	if err != nil {
		return err
	}
	if err := updateState(path, func(st *State) error {
		st.Disabled = !enabled
		if !enabled {
			st.InstallIDOptIn = false
			st.InstallID = ""
		}
		return nil
	}); err != nil {
		return err
	}
	if enabled {
		return nil
	}
	store, err := defaultSpoolStore()
	if err != nil {
		return err
	}
	store.lockWait = lockTimeout
	if err := errors.Join(store.purge(), removeActivity()); err != nil {
		return fmt.Errorf("telemetry is disabled, but its local files could not all be deleted; run \"asc telemetry disable\" again: %w", err)
	}
	return nil
}

// lockEnabledState keeps telemetry enabled until unlock is called, so that
// nothing is written after SetEnabled(false) deletes the local files. The lock
// is shared: commands never wait for each other. It returns nil when telemetry
// is off or its state stays locked.
func lockEnabledState() (unlock func()) {
	path, err := StatePath()
	if err != nil {
		debugf("telemetry disabled: %v", err)
		return nil
	}
	unlock, err = lockTelemetryFileMode(path, stateReadLockWait, "state", true)
	if err != nil {
		debugf("telemetry event not recorded: %v", err)
		return nil
	}
	st, err := loadState(path)
	if err != nil {
		debugf("telemetry disabled: %v", err)
	} else if enabled, reason := enabledFromState(st); enabled {
		return unlock
	} else {
		debugf("telemetry disabled by %s", reason)
	}
	unlock()
	return nil
}

// SetInstallIDEnabled records whether events may carry the install ID. Opting
// in creates the ID; opting out deletes it. It returns the ID after opt-in.
func SetInstallIDEnabled(enabled bool) (string, error) {
	path, err := StatePath()
	if err != nil {
		return "", err
	}

	var installID string
	if err := updateState(path, func(st *State) error {
		st.InstallIDOptIn = enabled
		if !enabled {
			st.InstallID = ""
			return nil
		}
		if strings.TrimSpace(st.InstallID) == "" {
			st.InstallID = uuid.NewString()
		}
		installID = st.InstallID
		return nil
	}); err != nil {
		return "", err
	}
	return installID, nil
}

// ResetInstallID replaces the install ID when the user opted in to it, and
// otherwise deletes any stored ID and returns "".
func ResetInstallID() (string, error) {
	path, err := StatePath()
	if err != nil {
		return "", err
	}

	var installID string
	if err := updateState(path, func(st *State) error {
		if !st.InstallIDOptIn {
			st.InstallID = ""
			return nil
		}
		st.InstallID = uuid.NewString()
		installID = st.InstallID
		return nil
	}); err != nil {
		return "", err
	}
	return installID, nil
}

// markNoticeShown records that the telemetry notice was printed, waiting only
// briefly for the state lock. marked is false when another process already
// recorded it, including while that process still holds the lock. newInstall
// reports that this installation has no state from an earlier asc: no install
// ID, which earlier versions always created, no opt-in and no opt-out. A stored
// install ID without opt-in is deleted in the same write.
func markNoticeShown() (marked, newInstall bool, err error) {
	path, err := StatePath()
	if err != nil {
		return false, false, err
	}

	err = updateStateWithLockTimeout(path, noticeLockTimeout, func(st *State) error {
		if st.NoticeShown {
			if !st.InstallIDOptIn {
				st.InstallID = ""
			}
			return nil
		}
		newInstall = strings.TrimSpace(st.InstallID) == "" && !st.InstallIDOptIn && !st.Disabled
		if !st.InstallIDOptIn {
			st.InstallID = ""
		}
		st.NoticeShown = true
		marked = true
		return nil
	})
	if errors.Is(err, errTelemetryLockBusy) {
		if st, loadErr := loadState(path); loadErr == nil && st.NoticeShown {
			return false, false, nil
		}
	}
	if err != nil {
		return false, false, err
	}
	return marked, newInstall, nil
}

func loadState(path string) (State, error) {
	file, err := openStateFileForRead(path)
	if errors.Is(err, os.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("telemetry: failed to read state: %w", err)
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxStateFileBytes+1))
	if err != nil {
		return State{}, fmt.Errorf("telemetry: failed to read state: %w", err)
	}
	if len(data) > maxStateFileBytes {
		return State{}, fmt.Errorf("telemetry: state file is too large")
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return State{}, fmt.Errorf("telemetry: failed to parse state: %w", err)
	}
	if strings.TrimSpace(st.InstallID) != "" {
		if _, err := uuid.Parse(st.InstallID); err != nil {
			st.InstallID = ""
		}
	}
	return st, nil
}

func updateState(path string, mutate func(*State) error) error {
	return updateStateWithLockTimeout(path, lockTimeout, mutate)
}

func updateStateWithLockTimeout(path string, wait time.Duration, mutate func(*State) error) error {
	deadline := time.Now().Add(wait)
	unlock, err := lockState(path, wait)
	if err != nil {
		return err
	}
	defer unlock()

	st, err := loadState(path)
	if err != nil {
		return err
	}
	before := st
	if err := mutate(&st); err != nil {
		return err
	}
	if st == before {
		return nil
	}
	replaceWait := wait
	if wait > 0 {
		replaceWait = max(time.Duration(0), time.Until(deadline))
	}
	return saveState(path, st, replaceWait)
}

func lockState(path string, wait time.Duration) (func(), error) {
	return lockTelemetryFile(path, wait, "state")
}

func lockTelemetryFile(path string, wait time.Duration, purpose string) (func(), error) {
	return lockTelemetryFileMode(path, wait, purpose, false)
}

func lockTelemetryFileMode(path string, wait time.Duration, purpose string, shared bool) (func(), error) {
	dir := filepath.Dir(path)
	if err := ensureSecureTelemetryDirectory(dir); err != nil {
		return nil, fmt.Errorf("telemetry: failed to create %s directory: %w", purpose, err)
	}
	lockPath := path + ".lock"
	deadline := time.Now().Add(wait)
	for {
		lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			info, statErr := statStateLock(lockPath)
			if errors.Is(statErr, os.ErrNotExist) {
				if !waitForStateLockRetry(wait, deadline) {
					return nil, telemetryLockBusyError(purpose)
				}
				continue
			}
			if statErr != nil || !info.IsDir() {
				return nil, fmt.Errorf("telemetry: failed to open %s lock: %w", purpose, err)
			}
			if time.Since(info.ModTime()) > legacyLockStaleAge {
				migrated, migrateErr := migrateLegacyStateLockDirectory(lockPath, info)
				if migrateErr != nil {
					return nil, fmt.Errorf("telemetry: failed to migrate legacy %s lock: %w", purpose, migrateErr)
				}
				if migrated {
					continue
				}
			}
			if wait <= 0 || time.Now().After(deadline) {
				return nil, telemetryLockBusyError(purpose)
			}
			if !waitForStateLockRetry(wait, deadline) {
				return nil, telemetryLockBusyError(purpose)
			}
			continue
		}
		if err := lockFile.Chmod(0o600); err != nil {
			_ = lockFile.Close()
			return nil, fmt.Errorf("telemetry: failed to secure %s lock: %w", purpose, err)
		}
		locked, lockErr := tryLockStateFile(lockFile, shared)
		if lockErr != nil {
			_ = lockFile.Close()
			return nil, fmt.Errorf("telemetry: failed to lock %s: %w", purpose, lockErr)
		}
		if locked {
			return func() {
				_ = unlockStateFile(lockFile)
				_ = lockFile.Close()
			}, nil
		}
		if wait <= 0 || time.Now().After(deadline) {
			_ = lockFile.Close()
			return nil, telemetryLockBusyError(purpose)
		}
		if !waitForStateLockRetry(wait, deadline) {
			_ = lockFile.Close()
			return nil, telemetryLockBusyError(purpose)
		}
		_ = lockFile.Close()
	}
}

func telemetryLockBusyError(purpose string) error {
	return fmt.Errorf("telemetry: timed out locking %s: %w", purpose, errTelemetryLockBusy)
}

func ensureSecureTelemetryDirectory(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

func migrateLegacyStateLockDirectory(lockPath string, expected os.FileInfo) (bool, error) {
	markerPath := filepath.Join(lockPath, ".asc-migrating")
	marker, err := os.OpenFile(markerPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			markerInfo, statErr := os.Stat(markerPath)
			if statErr == nil && time.Since(markerInfo.ModTime()) > legacyLockStaleAge {
				current, currentErr := statStateLock(lockPath)
				if currentErr != nil {
					if errors.Is(currentErr, os.ErrNotExist) {
						return true, nil
					}
					return false, currentErr
				}
				if os.SameFile(expected, current) {
					return quarantineLegacyStateLockDirectory(lockPath, markerPath)
				}
			}
			return false, nil
		}
		current, statErr := os.Stat(lockPath)
		if errors.Is(statErr, os.ErrNotExist) || statErr == nil && !current.IsDir() {
			return true, nil
		}
		return false, err
	}
	if closeErr := marker.Close(); closeErr != nil {
		_ = os.Remove(markerPath)
		return false, closeErr
	}

	current, err := statStateLock(lockPath)
	if err != nil {
		_ = os.Remove(markerPath)
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		return false, err
	}
	if !os.SameFile(expected, current) {
		_ = os.Remove(markerPath)
		return false, nil
	}

	return quarantineLegacyStateLockDirectory(lockPath, markerPath)
}

func quarantineLegacyStateLockDirectory(lockPath, markerPath string) (bool, error) {
	quarantinePath := lockPath + ".legacy-" + uuid.NewString()
	if err := os.Rename(lockPath, quarantinePath); err != nil {
		_ = os.Remove(markerPath)
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		return false, err
	}
	if err := os.Remove(filepath.Join(quarantinePath, filepath.Base(markerPath))); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := removeLegacyStateLockDirectory(quarantinePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return true, nil
}

func statStateLock(path string) (os.FileInfo, error) {
	file, err := openStateLockForStat(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}

func waitForStateLockRetry(wait time.Duration, deadline time.Time) bool {
	if wait <= 0 {
		return false
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return false
	}
	time.Sleep(min(lockPollInterval, remaining))
	return true
}

func saveState(path string, st State, wait time.Duration) error {
	st.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("telemetry: failed to encode state: %w", err)
	}
	return writeTelemetryFile(path, append(data, '\n'), wait)
}

// writeTelemetryFile replaces path with data through a private temp file and
// a rename, so concurrent readers see the old or the new file, never a mix.
func writeTelemetryFile(path string, data []byte, wait time.Duration) error {
	dir := filepath.Dir(path)
	if err := ensureSecureTelemetryDirectory(dir); err != nil {
		return fmt.Errorf("telemetry: failed to create state directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("telemetry: failed to create temp state: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("telemetry: failed to write state: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("telemetry: failed to set state permissions: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("telemetry: failed to close state: %w", err)
	}
	if err := replaceStateFile(tmpPath, path, wait); err != nil {
		return fmt.Errorf("telemetry: failed to replace state: %w", err)
	}
	return nil
}

func enabledFromState(st State) (bool, string) {
	if reason := environmentOptOutReason(); reason != "" {
		return false, reason
	}
	if st.Disabled {
		return false, "state"
	}
	return true, ""
}

var processOptOut atomic.Bool

// SetProcessOptOut turns telemetry off for the rest of this process, as the
// root --no-telemetry flag does. It does not change stored state.
func SetProcessOptOut(optOut bool) {
	processOptOut.Store(optOut)
}

// ProcessOptedOut reports whether SetProcessOptOut turned telemetry off.
func ProcessOptedOut() bool {
	return processOptOut.Load()
}

func environmentOptOutReason() string {
	if envTruthy("ASC_TELEMETRY_DISABLED") {
		return "ASC_TELEMETRY_DISABLED"
	}
	if envTruthy("DO_NOT_TRACK") {
		return "DO_NOT_TRACK"
	}
	return ""
}
