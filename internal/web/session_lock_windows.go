//go:build windows

package web

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

func acquireSharedSessionLockFile(path string) (func(), bool) { return acquireLockFile(path) }

func acquireSharedLockFileWithin(path string, wait, poll time.Duration) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, errLockFileUnusable
	}
	return acquirePreparedLockFileWithin(path, openLockFile, wait, poll)
}

func lockSessionFile(file *os.File) error {
	var overlapped windows.Overlapped
	err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return errSessionLockHeld
	}
	return err
}

func unlockSessionFile(file *os.File) error {
	var overlapped windows.Overlapped
	return windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &overlapped)
}

// isRetryableSessionLockOpenError keeps retrying permission errors on Windows
// because ERROR_ACCESS_DENIED can occur transiently on delete-pending files.
func isRetryableSessionLockOpenError(err error) bool {
	return os.IsNotExist(err) || os.IsPermission(err)
}
