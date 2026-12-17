package web

import (
	"os"
	"testing"

	"github.com/99designs/keyring"
)

func TestMain(m *testing.M) {
	sessionKeyringOpen = func() (keyring.Keyring, error) {
		panic("internal/web test opened the system keychain for web sessions; install a fake keyring")
	}
	passwordKeyringOpen = func() (keyring.Keyring, error) {
		panic("internal/web test opened the system keychain for web passwords; install a fake keyring")
	}
	// Read retries resolve through the environment; retry tests opt back in
	// with t.Setenv so other tests see each response exactly once.
	_ = os.Setenv("ASC_MAX_RETRIES", "0")
	os.Exit(m.Run())
}
