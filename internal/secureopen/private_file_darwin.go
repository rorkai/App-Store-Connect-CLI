//go:build darwin

package secureopen

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// pathconfExtendedSecurity is _PC_EXTENDED_SECURITY_NP: 0 on volumes without
// access lists, such as exFAT.
const pathconfExtendedSecurity = 13

func openNewPrivateFileNoFollowInRoot(root *os.Root, name string, perm os.FileMode) (*os.File, error) {
	file, err := OpenNewFileNoFollowInRootNoInherit(root, name, perm)
	if !errors.Is(err, unix.EINVAL) || hasAccessLists(root) {
		return file, err
	}
	// The volume refuses any access list, so none can be inherited either.
	return OpenNewFileNoFollowInRoot(root, name, perm)
}

func hasAccessLists(root *os.Root) bool {
	directory, err := root.Open(".")
	if err != nil {
		return true
	}
	defer directory.Close()
	supported, err := unix.Fpathconf(int(directory.Fd()), pathconfExtendedSecurity)
	return err != nil || supported != 0
}
