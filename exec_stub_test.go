package main

import (
	"os"
	"syscall"
	"testing"
)

// writeExecutableStub writes an executable stub while holding syscall.ForkLock
// for reading. Parallel tests in this package start subprocesses, and on Linux
// a child forked while the stub is open for writing inherits that descriptor
// until it execs; executing the stub in that window fails with ETXTBSY.
// os/exec holds ForkLock for writing across fork, so no fork can overlap the
// write.
func writeExecutableStub(t *testing.T, path, contents string) {
	t.Helper()
	syscall.ForkLock.RLock()
	err := os.WriteFile(path, []byte(contents), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatalf("write executable stub: %v", err)
	}
}
