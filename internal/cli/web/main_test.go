package web

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// TestMain isolates the web session cache so package tests that exercise the
// real store resolvers never read or write the developer's own cached
// sessions or open the native keychain.
func TestMain(m *testing.M) {
	tempDir, err := os.MkdirTemp("", "asc-web-cli-test-*")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", tempDir)
	// A temporary HOME alone does not isolate stored config: the upward
	// .asc/config.json search starts at the package directory, so a checkout
	// inside the developer's home reaches their real ~/.asc/config.json.
	// Pin the config path to a file that never exists.
	_ = os.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
	_ = os.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	// The core web package tests read retries; here each fake response is
	// served once so request sequences stay exact.
	_ = os.Setenv("ASC_MAX_RETRIES", "0")
	// The core web package tests the default and rate-limit behavior.
	restorePacing := webcore.DisableRequestPacingForTesting()
	_ = os.Setenv("ASC_WEB_SESSION_CACHE_DIR", tempDir)
	_ = os.Setenv("ASC_WEB_SESSION_CACHE_BACKEND", "file")
	// The Apple ID environment fallback must not leak in from the developer's
	// own shell: a test that does not set it expects no Apple ID at all.
	_ = os.Unsetenv(webAppleIDEnv)
	// Tests stand in for the 2FA prompt, so the host's terminal must not decide
	// whether a sign-in may start.
	twoFactorPromptAvailableFn = func() bool { return true }
	// Many tests share one Apple ID and simulate sign-in 5xx answers; a
	// recorded cooldown would leak into later tests. Tests of the cooldown
	// itself opt back into the real store with useSigninBackoffStore.
	recordSigninBackoffFn = func(string, webcore.SigninBackoff, time.Time) (bool, error) { return false, nil }

	code := m.Run()

	restorePacing()
	_ = os.RemoveAll(tempDir)
	os.Exit(code)
}
