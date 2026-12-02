package signing

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// Signing tests use mock 5xx servers to exercise failure and rollback paths,
	// so keep client calls on a single attempt instead of sleeping through retry backoff.
	_ = os.Setenv("ASC_MAX_RETRIES", "0")
	cleanup := setupSigningTestEnvironment()
	code := m.Run()
	cleanup()
	os.Exit(code)
}
