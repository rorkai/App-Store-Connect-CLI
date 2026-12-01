//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package ratebudget

import "os"

func tryLock(*os.File) (bool, error) { return true, nil }

func unlock(*os.File) error { return nil }
