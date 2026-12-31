//go:build !darwin

package secureopen

import "os"

// OpenNewFileWithoutInheritedAccess creates a new file that does not take over
// the access-list entries of its directory where the platform supports that.
func OpenNewFileWithoutInheritedAccess(root *os.Root, name string, perm os.FileMode) (*os.File, error) {
	return OpenNewPrivateFileNoFollowInRoot(root, name, perm)
}
