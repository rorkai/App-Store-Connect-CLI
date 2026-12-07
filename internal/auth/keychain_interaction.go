package auth

import "github.com/rudrankriyam/App-Store-Connect-CLI/internal/testguard"

// SuppressKeychainUserInteraction disables macOS SecurityAgent modal prompts
// for the current process and returns a function that restores the prior
// interaction state. It is a no-op on non-macOS or non-cgo builds.
func SuppressKeychainUserInteraction() func() {
	return testguard.SuppressKeychainUserInteraction()
}
