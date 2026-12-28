//go:build windows

package secureopen

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPrivateFileCreatorProtectsDACLAtCreation(t *testing.T) {
	directory := t.TempDir()
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatalf("OpenRoot() error = %v", err)
	}
	defer root.Close()

	const name = ".private-file-security-test"
	file, err := OpenNewPrivateFileNoFollowInRoot(root, name, 0o600)
	if err != nil {
		t.Fatalf("OpenNewPrivateFileNoFollowInRoot() error = %v", err)
	}
	defer file.Close()
	defer root.Remove(name)

	if err := VerifyPrivateFile(file); err != nil {
		t.Fatalf("VerifyPrivateFile() error = %v, want owner-only DACL at creation", err)
	}
	inherited, err := os.Create(filepath.Join(directory, "inherited"))
	if err != nil {
		t.Fatal(err)
	}
	defer inherited.Close()
	if err := VerifyPrivateFile(inherited); err == nil {
		t.Fatal("VerifyPrivateFile() accepted a file with an inherited DACL")
	}
	if err := PreparePrivateFile(file, 0o600); err != nil {
		t.Fatalf("PreparePrivateFile() error = %v after creation-time protection", err)
	}
}

func TestPrivateFileOwnerAccessMaskUsesFileRights(t *testing.T) {
	mask := privateFileOwnerAccessMask()
	required := uint32(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.WRITE_DAC | windows.DELETE)
	if mask&required != required {
		t.Fatalf("privateFileOwnerAccessMask() = %#x, want read/write/delete rights %#x", mask, required)
	}
	if mask&windows.GENERIC_ALL != 0 {
		t.Fatalf("privateFileOwnerAccessMask() = %#x, want file-specific rights", mask)
	}
}
