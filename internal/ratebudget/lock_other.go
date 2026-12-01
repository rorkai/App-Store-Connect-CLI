//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package ratebudget

import "os"

func lock(*os.File) error { return nil }

func unlock(*os.File) error { return nil }
