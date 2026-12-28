package storekit

import "github.com/99designs/keyring"

// SetKeyringForTest makes kr the keychain until restore is called.
func SetKeyringForTest(kr keyring.Keyring) (restore func()) {
	previous := openStoreKitKeyring
	openStoreKitKeyring = func() (keyring.Keyring, error) { return kr, nil }
	return func() { openStoreKitKeyring = previous }
}
