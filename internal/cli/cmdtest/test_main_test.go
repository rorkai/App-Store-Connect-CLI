package cmdtest

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	publishcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/publish"
	webcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	xcodecli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/xcode"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/uploadlock"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

var (
	testConfigPath string
	testTempDir    string
)

// testTempDirVariable names the folder of the test binary that started this
// one. Helper processes re-run the binary and exit from inside a test, which
// skips the cleanup at the end of TestMain, so their folder goes inside it.
const testTempDirVariable = "ASC_CMDTEST_TEMP_DIR"

func TestMain(m *testing.M) {
	tempDir, err := os.MkdirTemp(os.Getenv(testTempDirVariable), "asc-cmdtest-*")
	if err != nil {
		panic(err)
	}
	testTempDir = tempDir
	testConfigPath = filepath.Join(tempDir, "config.json")
	testStdin, err := os.Open(os.DevNull)
	if err != nil {
		panic(err)
	}
	originalStdin := os.Stdin
	os.Stdin = testStdin
	restoreControllingTTY := webcli.DisableControllingTTYForTesting()
	// The core web package tests the default and rate-limit behavior.
	restorePacing := webcore.DisableRequestPacingForTesting()
	restoreAssetLibraryPoll := asc.SetMediaPollIntervalsForTest(time.Millisecond, time.Millisecond)
	// The upload lock lives under the OS account's home, not HOME.
	restoreUploadLockDir := uploadlock.SetDirForTest(filepath.Join(tempDir, "upload-lock"))
	// Publish journals live under the working directory and would let one
	// test resume another's run. Tests that cover them root them per test.
	restorePublishJournals := publishcli.SetJournalRootForTest("-")
	// Local Xcode commands refuse non-macOS hosts; tests replace their tools.
	restoreXcodeGOOS := xcodecli.SetCommandGOOSForTesting("darwin")

	_ = os.Setenv(testTempDirVariable, tempDir)
	_ = os.Setenv("ASC_CONFIG_PATH", testConfigPath)
	_ = os.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	_ = os.Setenv("ASC_MAX_RETRIES", "0")
	_ = os.Setenv("ASC_TELEMETRY_DISABLED", "1")
	_ = os.Setenv("HOME", tempDir)
	// The Apple ID environment fallback for "asc web" commands is a
	// process-wide input: a developer or CI host that exports it would
	// otherwise select an account for every session-resolving command under
	// test. Tests that want it set it themselves.
	_ = os.Unsetenv(webAppleIDEnvNameForTest())

	code := m.Run()

	restoreUploadLockDir()
	restorePublishJournals()
	restoreXcodeGOOS()
	restoreAssetLibraryPoll()
	restorePacing()
	restoreControllingTTY()
	os.Stdin = originalStdin
	_ = testStdin.Close()
	_ = os.RemoveAll(tempDir)
	os.Exit(code)
}
