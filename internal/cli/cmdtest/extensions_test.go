package cmdtest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

var (
	testExtensionOnce   sync.Once
	testExtensionPath   string
	testExtensionOutput []byte
	testExtensionErr    error
)

// installTestExtensions builds internal/extension/testdata/extension once and installs it under
// a fresh HOME as asc-<name> for each name. PATH is emptied so only these
// extensions exist.
func installTestExtensions(t *testing.T, names ...string) string {
	t.Helper()
	testExtensionOnce.Do(func() {
		testExtensionPath = filepath.Join(testTempDir, "test-extension")
		build := exec.Command("go", "build", "-o", testExtensionPath, "../../extension/testdata/extension")
		build.Env = append(os.Environ(), "HOME="+goBuildHome)
		testExtensionOutput, testExtensionErr = build.CombinedOutput()
	})
	if testExtensionErr != nil {
		t.Fatalf("build test extension: %v\n%s", testExtensionErr, testExtensionOutput)
	}
	binary, err := os.ReadFile(testExtensionPath)
	if err != nil {
		t.Fatal(err)
	}
	home := setCmdtestHome(t)
	t.Setenv("PATH", t.TempDir())
	for _, name := range names {
		file := "asc-" + name
		if runtime.GOOS == "windows" {
			file += ".exe"
		}
		path := filepath.Join(home, ".asc", "extensions", name, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, binary, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestExtensionDispatch(t *testing.T) {
	installTestExtensions(t, "hello", "version", "future")
	t.Cleanup(func() { shared.SetSelectedProfile("") })
	t.Setenv("ASC_PRIVATE_KEY", "private-key-contents")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "/keys/AuthKey.p8")
	t.Setenv("ASC_KEY_ID", "KEY_ID")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_BEARER_TOKEN", "")
	t.Setenv("ASC_BEARER_TOKEN_COMMAND", "")

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ascPath, err := filepath.Abs(executable)
	if err != nil {
		t.Fatal(err)
	}
	quotedPath, _ := shared.ShellQuote(ascPath)

	tests := []struct {
		name         string
		args         []string
		wantCode     int
		wantArgs     []string
		tokenCommand string
		wantStdout   string
		wantStderr   string
	}{
		{
			name:         "unknown command runs the extension with the rest of the arguments",
			args:         []string{"--profile", "work", "hello", "--help", "--profile", "other", "a"},
			wantArgs:     []string{"--help", "--profile", "other", "a"},
			tokenCommand: quotedPath + " auth token --confirm --name work",
		},
		{
			name:         "extension exit code passes through",
			args:         []string{"hello", "exit", "7"},
			wantCode:     7,
			wantArgs:     []string{"exit", "7"},
			tokenCommand: quotedPath + " auth token --confirm",
		},
		{
			name:       "built-in command wins over an extension with its name",
			args:       []string{"version"},
			wantStdout: "1.2.3\n",
		},
		{
			name:         "extensions exec runs an extension a built-in shadows",
			args:         []string{"extensions", "exec", "version", "--output", "json"},
			wantArgs:     []string{"--output", "json"},
			tokenCommand: quotedPath + " auth token --confirm",
		},
		{
			name:       "extension with an unsupported metadata schema does not run",
			args:       []string{"future", "a"},
			wantCode:   rootcmd.ExitError,
			wantStderr: "Error: extension \"future\" cannot run: metadata schemaVersion 2 is not supported (this asc reads 1); upgrade asc or the extension; asc extensions exec future runs it anyway\n",
		},
		{
			name:       "no matching extension keeps the unknown-command error",
			args:       []string{"helo"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: unknown command `asc helo`\nFor help:\n  asc --help\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, nil, test.args...)
			if code != test.wantCode {
				t.Fatalf("exit code = %d, want %d; stderr %q", code, test.wantCode, stderr)
			}
			if stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if test.wantArgs == nil {
				if stdout != test.wantStdout {
					t.Fatalf("stdout = %q, want %q", stdout, test.wantStdout)
				}
				return
			}
			var got struct {
				Args []string          `json:"args"`
				Env  map[string]string `json:"env"`
			}
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("extension output %q: %v", stdout, err)
			}
			if !slices.Equal(got.Args, test.wantArgs) {
				t.Fatalf("extension args = %q, want %q", got.Args, test.wantArgs)
			}
			wantEnv := map[string]string{
				"ASC_PATH":                 ascPath,
				"ASC_EXTENSION":            "1",
				"ASC_BEARER_TOKEN_COMMAND": test.tokenCommand,
			}
			for key, want := range wantEnv {
				if got.Env[key] != want {
					t.Fatalf("%s = %q, want %q", key, got.Env[key], want)
				}
			}
			for _, key := range []string{"ASC_PRIVATE_KEY", "ASC_PRIVATE_KEY_PATH", "ASC_KEY_ID", "ASC_PROFILE"} {
				if value, ok := got.Env[key]; ok {
					t.Fatalf("extension received %s=%q", key, value)
				}
			}
		})
	}
}

func TestExtensionsListJSON(t *testing.T) {
	home := installTestExtensions(t, "hello", "future", "version")
	stdout, stderr, code := runWithDeps(t, nil, "extensions", "list", "--output", "json")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr %q", code, stderr)
	}
	var got asc.ExtensionsListResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("output %q: %v", stdout, err)
	}
	path := func(name string) string {
		file := "asc-" + name
		if runtime.GOOS == "windows" {
			file += ".exe"
		}
		return filepath.Join(home, ".asc", "extensions", name, file)
	}
	want := []asc.InstalledExtension{
		{Name: "future", Source: "installed", Path: path("future"), Status: "broken", Error: "metadata schemaVersion 2 is not supported (this asc reads 1); upgrade asc or the extension"},
		{Name: "hello", Version: "1.0.0", ShortHelp: "Test extension", Source: "installed", Path: path("hello"), Status: "ok"},
		{Name: "version", Version: "1.0.0", ShortHelp: "Test extension", Source: "installed", Path: path("version"), Status: "shadowed", Error: "the built-in asc version runs instead; use asc extensions exec version"},
	}
	if !slices.Equal(got.Extensions, want) {
		t.Fatalf("extensions = %+v\nwant %+v", got.Extensions, want)
	}
	if strings.TrimSpace(stderr) != "" {
		t.Fatalf("stderr = %q", stderr)
	}
}
