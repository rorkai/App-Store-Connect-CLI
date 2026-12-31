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
	dir := t.TempDir()
	output, release := filepath.Join(dir, "output"), filepath.Join(dir, "release")
	for _, fifo := range []string{output, release} {
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- runNotificationExec(ctx, "(echo started; read go < '"+release+"'; echo worked) > '"+output+"' & wait", nil)
	}()
	worker, err := os.Open(output)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	started := make([]byte, len("started\n"))
	if _, err := io.ReadFull(worker, started); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-result; err == nil {
		t.Fatal("stopped command reported success")
	}
	// Opened for reading too, so it does not wait for a worker that is gone.
	releaseFile, err := os.OpenFile(release, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseFile.Close()
	if _, err := releaseFile.WriteString("go\n"); err != nil {
		t.Fatal(err)
	}
	// The read ends when the worker has exited and closed its end.
	if rest, err := io.ReadAll(worker); err != nil || len(rest) != 0 {
		t.Fatalf("worker went on after the command was stopped: %q (%v)", rest, err)
	}
}
