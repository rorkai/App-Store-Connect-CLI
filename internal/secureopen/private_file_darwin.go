//go:build darwin

package secureopen

import "os"

func openNewPrivateFileNoFollowInRoot(root *os.Root, name string, perm os.FileMode) (*os.File, error) {
	return OpenNewFileNoFollowInRootNoInherit(root, name, perm)
}
