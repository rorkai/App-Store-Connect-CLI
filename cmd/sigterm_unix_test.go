//go:build !windows

package cmd

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// Service managers and container runtimes stop processes with SIGTERM.
// webhooks serve answers 202 before --exec runs, so a SIGTERM must drain the
// queue like Ctrl-C does instead of killing the process and losing the event.
func TestWebhooksServeDrainsQueuedExecOnSIGTERMWithBuiltBinary(t *testing.T) {
	binaryPath := buildASCBlackboxBinary(t)
	dir := t.TempDir()
	release := filepath.Join(dir, "release")
	done := filepath.Join(dir, "done.json")
	hook := filepath.Join(dir, "hook.sh")
	script := "#!/bin/sh\nwhile [ ! -e '" + release + "' ]; do sleep 0.05; done\ncat > '" + done + "'\n"
	if err := os.WriteFile(hook, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	serve := exec.Command(binaryPath, "webhooks", "serve", "--port", "0", "--output", "text", "--exec", hook)
	stdout, err := serve.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	serve.Stderr = io.Discard
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serve.Process.Kill() })

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("read startup line: %v", err)
	}
	url := strings.TrimSpace(strings.TrimPrefix(line, "Listening for webhook events on "))
	resp, err := http.Post(url, "application/json", strings.NewReader(`{"id":"evt-sigterm","eventType":"TEST_EVENT"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST status = %d, want 202", resp.StatusCode)
	}

	if err := serve.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := serve.Wait(); err != nil {
		t.Fatalf("webhooks serve after SIGTERM: %v, want exit 0 after draining", err)
	}
	got, err := os.ReadFile(done)
	if err != nil {
		t.Fatalf("queued --exec did not finish before exit: %v", err)
	}
	if !strings.Contains(string(got), "evt-sigterm") {
		t.Fatalf("--exec stdin = %q, want the queued event", got)
	}
}

// blockedStdin sends the process SIGTERM once a command reads it, and never
// returns data.
type blockedStdin struct{}

func (blockedStdin) Read([]byte) (int, error) {
	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
	select {}
}

func TestSignalStopsCommandWaitingForStdin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var stdout, stderr bytes.Buffer
	deps := shared.DefaultDeps()
	deps.IO = &shared.IO{In: blockedStdin{}, Out: &stdout, ErrOut: &stderr}

	code := RunWithDeps([]string{"api", "POST", "/v1/bundleIds", "--body-file", "-", "--confirm"}, "test-version", deps)
	if code != ExitError || !strings.Contains(stderr.String(), "context canceled") || strings.Contains(stderr.String(), "USAGE") {
		t.Fatalf("exit code = %d, want %d without usage help; stderr %q", code, ExitError, stderr.String())
	}
}
