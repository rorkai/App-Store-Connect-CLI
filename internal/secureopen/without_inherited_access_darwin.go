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

// OpenNewFileWithoutInheritedAccess creates a new file that does not take over
// the access-list entries of its directory. A volume without access lists
// refuses to create a file with one, so there it creates an ordinary file.
// Unlike OpenNewPrivateFileNoFollowInRoot, it does not fail on such a volume.
func OpenNewFileWithoutInheritedAccess(root *os.Root, name string, perm os.FileMode) (*os.File, error) {
	file, err := OpenNewPrivateFileNoFollowInRoot(root, name, perm)
	if !errors.Is(err, unix.EINVAL) || hasAccessLists(root) {
		return file, err
	}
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
