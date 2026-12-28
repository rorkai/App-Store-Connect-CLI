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

// ClearUnanswered does nothing outside macOS cgo builds.
func ClearUnanswered(string) {}

// WaitsForApproval reports false outside macOS cgo builds, where nothing
// limits how long a read waits.
func WaitsForApproval() bool {
	return false
}

// CanPrompt reports true outside macOS cgo builds, where keychain prompts are
// not limited.
func CanPrompt() bool {
	return true
}

// Wrap returns kr unchanged outside macOS cgo builds.
func Wrap(kr keyring.Keyring, _ keyring.Config) keyring.Keyring {
	return kr
}
