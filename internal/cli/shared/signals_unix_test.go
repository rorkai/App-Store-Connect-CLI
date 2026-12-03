//go:build !windows

package shared

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// A command that ignores cancellation would otherwise outlive every Ctrl-C or
// SIGTERM; after the first one, a second must terminate the process.
func TestNotifyTerminationContextSecondSignalTerminates(t *testing.T) {
	if os.Getenv("ASC_SIGNAL_TEST_CHILD") == "1" {
		ctx, stop := NotifyTerminationContext(context.Background())
		defer stop()
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		<-ctx.Done()
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		select {}
	}

	args := []string{"-test.run=^TestNotifyTerminationContextSecondSignalTerminates$"}
	if deadline, ok := t.Deadline(); ok {
		args = append(args, "-test.timeout="+time.Until(deadline).String())
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "ASC_SIGNAL_TEST_CHILD=1")
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("child exited with %v, want termination by SIGTERM", err)
	}
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Fatalf("child exit = %v, want termination by SIGTERM", err)
	}
}
