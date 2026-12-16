//go:build !darwin || !cgo

package keychainprompt

import (
	"time"

	"github.com/99designs/keyring"
)

// Suppress does nothing outside macOS cgo builds.
func Suppress() (restore func()) {
	return func() {}
}

// Serialize does nothing outside macOS cgo builds.
func Serialize(string, time.Duration) (restore func()) {
	return func() {}
}

// Wrap returns kr unchanged outside macOS cgo builds.
func Wrap(kr keyring.Keyring, _ keyring.Config) keyring.Keyring {
	return kr
}
