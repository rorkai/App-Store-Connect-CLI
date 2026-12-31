//go:build !windows

package web

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

const controllingTerminalPromptEnv = "ASC_TEST_CONTROLLING_TERMINAL_PROMPT"

// TestPasswordPromptOnControllingTerminalStopsOnSIGTERM prompts in a child
// process with its own controlling terminal, because on macOS /dev/tty behaves
// differently from the terminal device it stands for.
func TestPasswordPromptOnControllingTerminalStopsOnSIGTERM(t *testing.T) {
	if os.Getenv(controllingTerminalPromptEnv) != "" {
		promptOnControllingTerminal(t)
		return
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), controllingTerminalPromptEnv+"=1")
	ptmx, err := pty.Start(cmd)
	if err != nil {
		t.Fatalf("start the prompt on a new terminal: %v", err)
	}
	defer func() { _ = ptmx.Close() }()

	var output strings.Builder
	signaled := false
	buf := make([]byte, 256)
	for {
		n, err := ptmx.Read(buf)
		output.Write(buf[:n])
		if !signaled && strings.Contains(output.String(), "Apple Account password: ") {
			signaled = true
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Errorf("signal the prompt: %v", err)
			}
		}
		if err != nil {
			break
		}
	}
	if err := cmd.Wait(); err != nil || !signaled {
		t.Fatalf("prompt did not stop on SIGTERM: %v, output:\n%s", err, output.String())
	}
}

func promptOnControllingTerminal(t *testing.T) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if _, err := promptPasswordInteractive(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("promptPasswordInteractive() error = %v, want a cancellation", err)
	}
}

type promptWriter func()

func (w promptWriter) Write(p []byte) (int, error) {
	if strings.TrimSpace(string(p)) != "" {
		w()
	}
	return len(p), nil
}

func TestPasswordPromptBackspaceRemovesWholeCharacter(t *testing.T) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatalf("open a terminal: %v", err)
	}
	defer func() { _, _ = ptmx.Close(), tty.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	typeKeys := promptWriter(func() { _, _ = ptmx.WriteString("\x7fé\x7fpass\r") })
	got, err := readHiddenTerminalLine(ctx, tty, typeKeys, "Password: ")
	if err != nil || got != "pass" {
		t.Fatalf("readHiddenTerminalLine() = %q, %v, want %q", got, err, "pass")
	}
}
