//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package ratebudget

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWithStateClosesRootWhenStateDirectoryCannotBeCreated(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
	t.Cleanup(SetDirForTest(filepath.Join(parent, "state")))

	countOpenDescriptors := func() int {
		entries, err := os.ReadDir("/dev/fd")
		if err != nil {
			t.Fatalf("ReadDir(/dev/fd) error: %v", err)
		}
		return len(entries)
	}

	before := countOpenDescriptors()
	for i := range 64 {
		if err := withState(true, func(*state) bool { return true }); err == nil {
			t.Fatalf("withState() iteration %d succeeded, want a create error", i)
		}
	}
	if after := countOpenDescriptors(); after > before+4 {
		t.Fatalf("open descriptors grew from %d to %d after failed state creation", before, after)
	}
}
