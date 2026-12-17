//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package config

import "os"

func tryLockFile(*os.File) (bool, error) { return true, nil }

func unlockFile(*os.File) error { return nil }
