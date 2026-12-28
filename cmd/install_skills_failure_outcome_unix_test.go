//go:build !windows

package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunInstallSkillsFailuresAreClassified(t *testing.T) {
	// fakeGit initializes the checkout and then fails the fetch the way git
	// reports an unreachable remote, so no test reaches the network.
	const fakeGit = `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "fetch" ]; then
    printf "fatal: unable to access 'https://github.com/rorkai/app-store-connect-cli-skills.git/': Could not resolve host: github.com\n" >&2
    exit 128
  fi
done
exit 0
`
	tests := []struct {
		name       string
		setup      func(t *testing.T)
		outcome    telemetry.OutcomeKind
		diagnostic string
		errorType  string
		hint       string
	}{
		{
			name:       "git not installed",
			setup:      func(t *testing.T) { t.Setenv("PATH", t.TempDir()) },
			outcome:    telemetry.OutcomeExpectedNegative,
			diagnostic: "dependency_failed",
			errorType:  "dependency_failed",
			hint:       "Install git",
		},
		{
			name: "skills remote unreachable",
			setup: func(t *testing.T) {
				bin := t.TempDir()
				if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fakeGit), 0o700); err != nil {
					t.Fatalf("WriteFile() git error: %v", err)
				}
				t.Setenv("PATH", bin)
			},
			outcome:   telemetry.OutcomeTransportError,
			errorType: "request_failed",
			hint:      "Check your network connection",
		},
		{
			name: "home directory not writable",
			setup: func(t *testing.T) {
				if os.Geteuid() == 0 {
					t.Skip("directory permission bits do not deny writes to root")
				}
				home := os.Getenv("HOME")
				if err := os.Chmod(home, 0o500); err != nil {
					t.Fatalf("Chmod() home error: %v", err)
				}
				t.Cleanup(func() { _ = os.Chmod(home, 0o700) })
				bin := t.TempDir()
				if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
					t.Fatalf("WriteFile() git error: %v", err)
				}
				t.Setenv("PATH", bin)
			},
			outcome:    telemetry.OutcomeExpectedNegative,
			diagnostic: "file_permission_denied",
			errorType:  "file_permission_denied",
			hint:       "Make sure the directory in the error exists and is writable",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_STATE_HOME", "")
			test.setup(t)

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run([]string{"install-skills"}, "4.0.0"); code != ExitError {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
				}
			})
			if stdout != "" || !strings.Contains(stderr, "Hint: "+test.hint) {
				t.Fatalf("stdout = %q, stderr = %q, want a hint containing %q", stdout, stderr, test.hint)
			}
			if gotContext.OutcomeKind != test.outcome || gotContext.DiagnosticCode != test.diagnostic {
				t.Fatalf("telemetry context = %+v, want outcome %q and diagnostic %q", gotContext, test.outcome, test.diagnostic)
			}

			_, jsonStderr := captureCommandOutput(t, func() {
				if code := Run([]string{"--error-format", "json", "install-skills"}, "4.0.0"); code != ExitError {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
				}
			})
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal([]byte(jsonStderr[strings.LastIndex(strings.TrimSpace(jsonStderr), "\n")+1:]), &envelope); err != nil {
				t.Fatalf("decode JSON stderr %q: %v", jsonStderr, err)
			}
			if envelope.Error.Type != test.errorType || !strings.Contains(envelope.Error.Hint, test.hint) {
				t.Fatalf("JSON error = %+v, want type %q and a hint containing %q", envelope.Error, test.errorType, test.hint)
			}
		})
	}
}
