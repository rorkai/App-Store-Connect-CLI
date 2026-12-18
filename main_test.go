package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/updatenotice"
)

func TestVersionInfoString(t *testing.T) {
	prevVersion, prevCommit, prevDate := version, commit, date
	t.Cleanup(func() {
		version = prevVersion
		commit = prevCommit
		date = prevDate
	})

	version = "v1.2.3"
	commit = "abc123"
	date = "2026-02-10T00:00:00Z"

	got := versionInfoString()
	if !strings.Contains(got, "v1.2.3") || !strings.Contains(got, "abc123") || !strings.Contains(got, "2026-02-10T00:00:00Z") {
		t.Fatalf("unexpected version info string: %q", got)
	}
}

func TestRunVersionFlagReturnsSuccess(t *testing.T) {
	code := run([]string{"--version"})
	if code != cmd.ExitSuccess {
		t.Fatalf("expected exit success (%d), got %d", cmd.ExitSuccess, code)
	}
}

func TestRunHandlesInternalTelemetryWorkerBeforeCLI(t *testing.T) {
	t.Setenv("ASC_INTERNAL_TELEMETRY_WORKER", "1")
	t.Setenv("HOME", t.TempDir())

	code := run([]string{"--asc-internal-telemetry-worker"})
	if code != cmd.ExitSuccess {
		t.Fatalf("internal telemetry worker exit code = %d, want %d", code, cmd.ExitSuccess)
	}
}

func TestUpdateNoticeOnlyReachesPeopleAndAgents(t *testing.T) {
	const notice = "asc 7.22.0 is available; you are running 7.0.0.\n"
	tests := []struct {
		name       string
		args       []string
		env        map[string]string
		configure  func(*updatenotice.Config)
		wantNotice bool
	}{
		{name: "agent reading stderr", args: []string{"version"}, wantNotice: true},
		{name: "person at a terminal", args: []string{"version"}, wantNotice: true, configure: func(c *updatenotice.Config) {
			c.Source, c.StderrTTY = telemetry.SourceTerminal, true
		}},
		{name: "unstamped build", args: []string{"version"}, configure: func(c *updatenotice.Config) { c.Version = "dev" }},
		{name: "Nix build", args: []string{"version"}, configure: func(c *updatenotice.Config) { c.Version = "dev-1a2b3c4" }},
		{name: "commit-stamped build", args: []string{"version"}, configure: func(c *updatenotice.Config) { c.Version = "1a2b3c4" }},
		{name: "build between tags", args: []string{"version"}, configure: func(c *updatenotice.Config) { c.Version = "7.0.0-3-g1a2b3c4" }},
		{name: "ASC_NO_UPDATE_NOTICE", args: []string{"version"}, configure: func(c *updatenotice.Config) {
			c.Getenv = func(key string) string {
				if key == "ASC_NO_UPDATE_NOTICE" {
					return "true"
				}
				return ""
			}
		}},
		{name: "CI", args: []string{"version"}, configure: func(c *updatenotice.Config) { c.Runtime = telemetry.RuntimeCI }},
		{name: "Rork sandbox", args: []string{"version"}, configure: func(c *updatenotice.Config) { c.Runtime = telemetry.RuntimeRorkSandbox }},
		{name: "Rork GitHub workflow", args: []string{"version"}, configure: func(c *updatenotice.Config) { c.Runtime = telemetry.RuntimeRorkGitHubWorkflow }},
		{name: "ephemeral runtime", args: []string{"version"}, configure: func(c *updatenotice.Config) { c.Runtime = telemetry.RuntimeEphemeral }},
		{name: "script without a terminal", args: []string{"version"}, configure: func(c *updatenotice.Config) {
			c.Source, c.StderrTTY = telemetry.SourceTerminal, false
		}},
		{name: "stderr merged into a stdout pipe", args: []string{"version"}, configure: func(c *updatenotice.Config) { c.MergedPipe = true }},
		{name: "shell completion", args: []string{"--profile", "work", "completion", "--shell", "zsh"}},
		{name: "JSON error envelope", args: []string{"--error-format", "json", "version"}},
		{name: "telemetry worker", args: []string{"--asc-internal-telemetry-worker"}, env: map[string]string{"ASC_INTERNAL_TELEMETRY_WORKER": "1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				http.Redirect(w, r, "/rorkai/App-Store-Connect-CLI/releases/tag/7.22.0", http.StatusFound)
			}))
			t.Cleanup(server.Close)

			statePath := filepath.Join(t.TempDir(), "update-check.json")
			storedState := []byte(`{"latest_version":"7.22.0","checked_at":"2026-12-01T00:00:00Z"}`)
			if err := os.WriteFile(statePath, storedState, 0o600); err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			config := updatenotice.Config{
				Version:     "7.0.0",
				Runtime:     telemetry.RuntimeLocal,
				Source:      telemetry.SourceClaudeCode,
				Getenv:      func(string) string { return "" },
				StatePath:   statePath,
				LatestURL:   server.URL + "/rorkai/App-Store-Connect-CLI/releases/latest",
				Transport:   server.Client().Transport,
				Now:         func() time.Time { return time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC) },
				Timeout:     time.Minute,
				Stderr:      &stderr,
				UpgradeHint: "Upgrade with: brew upgrade asc",
			}
			if tt.configure != nil {
				tt.configure(&config)
			}

			if code := runCLI(tt.args, config); code != cmd.ExitSuccess {
				t.Fatalf("exit code = %d, want %d", code, cmd.ExitSuccess)
			}

			if tt.wantNotice {
				if !strings.HasPrefix(stderr.String(), notice) {
					t.Fatalf("stderr = %q, want the notice", stderr.String())
				}
				return
			}
			if stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want nothing", stderr.String())
			}
			if got := requests.Load(); got != 0 {
				t.Fatalf("requests = %d, want none", got)
			}
			if got, err := os.ReadFile(statePath); err != nil || !bytes.Equal(got, storedState) {
				t.Fatalf("state = %q (%v), want it untouched", got, err)
			}
		})
	}
}
