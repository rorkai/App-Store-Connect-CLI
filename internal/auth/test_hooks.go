package auth

import "github.com/99designs/keyring"

// ResetInvalidBypassKeychainWarningsForTest clears cached invalid-bypass warnings for tests.
func ResetInvalidBypassKeychainWarningsForTest() {
	resetInvalidBypassKeychainWarnings()
}

// SetKeyringForTest makes kr both the current and the legacy keychain until
// restore is called.
func SetKeyringForTest(kr keyring.Keyring) (restore func()) {
	previous, previousLegacy := keyringOpener, legacyKeyringOpener
	open := func() (keyring.Keyring, error) { return kr, nil }
	keyringOpener, legacyKeyringOpener = open, open
	return func() { keyringOpener, legacyKeyringOpener = previous, previousLegacy }
}
