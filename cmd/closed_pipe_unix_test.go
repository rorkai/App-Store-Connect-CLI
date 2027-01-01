//go:build !windows

package cmd

import (
	"bufio"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A receipt written after the reader left, as in `... --stream | head -n 1`,
// must end the session and still save the collected devices.
func TestDevicesViaURLSavesDevicesWhenStdoutClosesWithBuiltBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.tsv")
	register := exec.Command(buildASCBlackboxBinary(t), "devices", "register", "--via-url", "--stream", "--output", "json", "--output-file", path)
	stdout, err := register.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := register.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := register.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = register.Process.Kill() })

	lines := bufio.NewReader(stderr)
	pageURL := ""
	for !strings.HasPrefix(pageURL, "http://") {
		if pageURL, err = lines.ReadString('\n'); err != nil {
			t.Fatalf("read the page URL: %v", err)
		}
	}
	diagnostics := make(chan string, 1)
	go func() {
		rest, _ := io.ReadAll(lines)
		diagnostics <- string(rest)
	}()
	if err := stdout.Close(); err != nil {
		t.Fatal(err)
	}

	resp, err := http.Get(strings.Replace(strings.TrimSpace(pageURL), "/enroll?", "/profile?", 1))
	if err != nil {
		t.Fatal(err)
	}
	profile, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	callback := regexp.MustCompile(`http://[^<]+/callback\?token=[0-9a-f]+`).Find(profile)
	resp, err = http.Post(string(callback), "application/json", strings.NewReader(`{"UDID":"ABC123","PRODUCT":"iPhone"}`))
	if err != nil {
		t.Fatalf("send the device: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d, want 200", resp.StatusCode)
	}

	rest := <-diagnostics
	rest = rest[strings.LastIndex(rest, "\x1b[0m")+1:] // skip the QR code
	if err := register.Wait(); err == nil || register.ProcessState.ExitCode() != ExitError || !strings.Contains(rest, "write device receipt") {
		t.Fatalf("exit = %v, stderr = %q, want the failed receipt write", err, rest)
	}
	saved, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(saved), "ABC123") {
		t.Fatalf("saved devices = %q, %v, want the collected device", saved, err)
	}
}
