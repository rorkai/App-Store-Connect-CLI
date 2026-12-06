//go:build linux

package notarization

import (
	"os"

	"golang.org/x/sys/unix"
)

func newStaplerRegularFileAccess(absolute, workingDirectoryPath string, workingDirectory *os.File) (*staplerRegularFileAccess, error) {
	return newStaplerRegularFileAccessWithOps(absolute, workingDirectoryPath, workingDirectory, staplerLinuxRegularFileOpenOps())
}

func staplerLinuxRegularFileOpenOps() staplerRegularFileOpenOps {
	return staplerRegularFileOpenOps{
		openSearchAt: func(parent *os.File, name string) (*os.File, error) {
			return openStaplerUnixAt(parent, name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC)
		},
		openFinalAt: func(parent *os.File, name string) (*os.File, error) {
			return openStaplerUnixAt(parent, name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC)
		},
	}
}
