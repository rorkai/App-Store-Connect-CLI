//go:build !windows

package storekit

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRunNotificationExecStopsProcessesTheCommandStarted(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "worker")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- runNotificationExec(ctx, "(echo started; sleep 3; echo worked) > '"+fifo+"' & wait", nil)
	}()
	worker, err := os.Open(fifo)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	started := make([]byte, len("started\n"))
	if _, err := io.ReadFull(worker, started); err != nil {
		t.Fatal(err)
	}
	cancel()
	// The read ends when the worker has exited and closed its end.
	if rest, err := io.ReadAll(worker); err != nil || len(rest) != 0 {
		t.Fatalf("worker went on after the command was stopped: %q (%v)", rest, err)
	}
	if err := <-result; err == nil {
		t.Fatal("stopped command reported success")
	}
}
