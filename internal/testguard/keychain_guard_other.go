//go:build !darwin || !cgo

package testguard

import "github.com/99designs/keyring"

// SuppressKeychainUserInteraction disables macOS SecurityAgent modal prompts
// for the current process and returns a restore function. On non-macOS
// platforms or builds without cgo it is a no-op.
func SuppressKeychainUserInteraction() func() {
	return func() {}
}

func wrapKeyring(kr keyring.Keyring, _ keyring.Config) keyring.Keyring {
	return kr
}
