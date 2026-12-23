package config

import "testing"

// /proc rejects a directory fsync with EINVAL, as some network and FUSE
// filesystems do.
func TestSyncDirToleratesFilesystemWithoutDirectorySync(t *testing.T) {
	if err := syncDir("/proc"); err != nil {
		t.Fatalf("syncDir() error = %v, want an unsupported directory sync ignored", err)
	}
}
