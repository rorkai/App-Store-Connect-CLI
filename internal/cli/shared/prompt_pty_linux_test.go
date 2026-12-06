//go:build linux

package shared

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

func openLinuxPTY(t *testing.T) (master *os.File, slave *os.File) {
	t.Helper()

	masterFD, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	master = os.NewFile(uintptr(masterFD), "/dev/ptmx")
	t.Cleanup(func() { _ = master.Close() })

	if err := unix.IoctlSetPointerInt(masterFD, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatalf("unlock pty: %v", err)
	}
	ptyNum, err := unix.IoctlGetInt(masterFD, unix.TIOCGPTN)
	if err != nil {
		t.Fatalf("get pty index: %v", err)
	}
	slavePath := fmt.Sprintf("/dev/pts/%d", ptyNum)
	slaveFD, err := unix.Open(slavePath, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open %s: %v", slavePath, err)
	}
	slave = os.NewFile(uintptr(slaveFD), slavePath)
	t.Cleanup(func() { _ = slave.Close() })

	ws := &unix.Winsize{Row: 24, Col: 80}
	if err := unix.IoctlSetWinsize(masterFD, unix.TIOCSWINSZ, ws); err != nil {
		t.Fatalf("set pty winsize: %v", err)
	}
	return master, slave
}

type ptyOutputRecorder struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	updated chan struct{}
	done    chan struct{}
}

func startPTYRecorder(master *os.File) *ptyOutputRecorder {
	rec := &ptyOutputRecorder{
		updated: make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	go func() {
		defer close(rec.done)
		chunk := make([]byte, 4096)
		for {
			n, err := master.Read(chunk)
			if n > 0 {
				rec.mu.Lock()
				rec.buf.Write(chunk[:n])
				rec.mu.Unlock()
				select {
				case rec.updated <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return rec
}

func (r *ptyOutputRecorder) waitFor(t *testing.T, offset int, substr string, errCh <-chan error) int {
	t.Helper()
	for {
		r.mu.Lock()
		s := r.buf.String()
		r.mu.Unlock()
		if idx := strings.Index(s[offset:], substr); idx >= 0 {
			return offset + idx + len(substr)
		}
		select {
		case <-r.updated:
		case err := <-errCh:
			t.Fatalf("AskOne returned early (%v) before seeing %q in output %q", err, substr, r.String()[offset:])
		case <-r.done:
			r.mu.Lock()
			s := r.buf.String()
			r.mu.Unlock()
			if idx := strings.Index(s[offset:], substr); idx >= 0 {
				return offset + idx + len(substr)
			}
			t.Fatalf("PTY closed before seeing %q in output %q", substr, s[offset:])
		}
	}
}

func (r *ptyOutputRecorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

func TestAskOnePTYPasswordSelectAndInterruptRestoreTerminal(t *testing.T) {
	master, slave := openLinuxPTY(t)

	before, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatalf("read initial termios: %v", err)
	}
	if before.Lflag&unix.ICANON == 0 || before.Lflag&unix.ECHO == 0 {
		t.Fatalf("expected canonical+echo initial PTY termios, got lflag=%#x", before.Lflag)
	}

	origStdin, origStdout, origStderr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = slave, slave, slave
	defer func() {
		os.Stdin, os.Stdout, os.Stderr = origStdin, origStdout, origStderr
	}()

	rec := startPTYRecorder(master)
	offset := 0

	// 1. Password prompt: wait for prompt after MakeRaw, preserve spaces, never echo secret, restore termios.
	var password string
	errCh := make(chan error, 1)
	go func() {
		errCh <- AskOne(&PromptPassword{Message: "Password:"}, &password, PromptRequired)
	}()
	offset = rec.waitFor(t, offset, "Password: ", errCh)
	if _, err := io.WriteString(master, "  s3cr3t pass  \r"); err != nil {
		t.Fatalf("write password to pty: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("AskOne(PromptPassword) unexpected error: %v", err)
	}
	if password != "  s3cr3t pass  " {
		t.Fatalf("password = %q, want %q", password, "  s3cr3t pass  ")
	}

	afterPassword, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatalf("read termios after password: %v", err)
	}
	if afterPassword.Lflag != before.Lflag {
		t.Fatalf("termios Lflag not restored after password: got %#x, want %#x", afterPassword.Lflag, before.Lflag)
	}

	// 2. Select prompt with redirected stderr falls back to terminal stdout.
	pipeR, pipeW, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stderr redirect pipe: %v", err)
	}
	defer func() {
		_ = pipeR.Close()
		_ = pipeW.Close()
	}()
	os.Stderr = pipeW
	var platform string
	sel := &PromptSelect{Message: "Platform:", Default: "IOS", Options: []string{"IOS", "MAC_OS"}}
	go func() {
		errCh <- AskOne(sel, &platform)
	}()
	offset = rec.waitFor(t, offset, "Platform: ", errCh)
	if _, err := io.WriteString(master, "9\r"); err != nil {
		t.Fatalf("write invalid choice to pty: %v", err)
	}
	offset = rec.waitFor(t, offset, "choose an option by number or name", errCh)
	offset = rec.waitFor(t, offset, "Platform: ", errCh)
	if _, err := io.WriteString(master, "2\r"); err != nil {
		t.Fatalf("write valid choice to pty: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("AskOne(PromptSelect) unexpected error: %v", err)
	}
	if platform != "MAC_OS" {
		t.Fatalf("platform = %q, want %q", platform, "MAC_OS")
	}
	os.Stderr = slave

	// 3. Pasting U+FFFD or invalid UTF-8 does not wedge the line editor or Ctrl-C.
	var appName string
	go func() {
		errCh <- AskOne(&PromptInput{Message: "App name:"}, &appName)
	}()
	offset = rec.waitFor(t, offset, "App name: ", errCh)
	if _, err := io.WriteString(master, "my\uFFFDapp\r"); err != nil {
		t.Fatalf("write U+FFFD input to pty: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("AskOne(U+FFFD input) unexpected error: %v", err)
	}
	if appName != "myapp" {
		t.Fatalf("appName = %q, want %q", appName, "myapp")
	}

	// 4. Ctrl-C after U+FFFD during password prompt returns non-usage io.EOF and restores terminal state.
	interrupted := "unchanged"
	go func() {
		errCh <- AskOne(&PromptPassword{Message: "Secret:"}, &interrupted)
	}()
	_ = rec.waitFor(t, offset, "Secret: ", errCh)
	if _, err := io.WriteString(master, "partial\uFFFD\x03"); err != nil {
		t.Fatalf("write interrupt to pty: %v", err)
	}
	err = <-errCh
	if !errors.Is(err, io.EOF) || errors.Is(err, flag.ErrHelp) {
		t.Fatalf("AskOne(Ctrl-C) error = %v, want non-usage io.EOF", err)
	}
	if interrupted != "unchanged" {
		t.Fatalf("target mutated on interrupt: got %q", interrupted)
	}

	afterInterrupt, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatalf("read termios after interrupt: %v", err)
	}
	if afterInterrupt.Lflag != before.Lflag {
		t.Fatalf("termios Lflag not restored after Ctrl-C: got %#x, want %#x", afterInterrupt.Lflag, before.Lflag)
	}

	_ = slave.Close()
	<-rec.done

	rendered := rec.String()
	if strings.Contains(rendered, "s3cr3t") || strings.Contains(rendered, "partial") {
		t.Fatalf("PTY output leaked password text: %q", rendered)
	}
	if !strings.Contains(rendered, "1) IOS [default]") || !strings.Contains(rendered, "2) MAC_OS") {
		t.Fatalf("PTY output missing rendered select options: %q", rendered)
	}
}
