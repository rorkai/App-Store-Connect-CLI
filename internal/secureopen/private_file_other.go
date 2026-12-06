//go:build !windows && !darwin && !linux

package secureopen

import "os"

func openNewPrivateFileNoFollowInRoot(root *os.Root, name string, perm os.FileMode) (*os.File, error) {
	return OpenNewFileNoFollowInRoot(root, name, perm)
}
