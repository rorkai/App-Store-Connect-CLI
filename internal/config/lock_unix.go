//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package config

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

var flock = unix.Flock

func tryLockFile(file *os.File) (bool, error) {
	err := flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err == nil || lockUnsupported(err) {
		return true, nil
	}
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
		return false, nil
	}
	return false, err
}

// lockUnsupported reports whether the filesystem of the file cannot lock it,
// as on some network and FUSE file systems, where writes proceed unlocked.
func lockUnsupported(err error) bool {
	return errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOLCK) || errors.Is(err, unix.ENOSYS)
}

func unlockFile(file *os.File) error {
	return unix.Flock(int(file.Fd()), unix.LOCK_UN)
}
