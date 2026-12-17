package notarization

import (
	"os"
	"testing"
)

// TestMain serves each fake Notary response once. The asc package tests the
// request-level retries; these tests exercise the wait loop's own polling.
func TestMain(m *testing.M) {
	_ = os.Setenv("ASC_MAX_RETRIES", "0")
	os.Exit(m.Run())
}
