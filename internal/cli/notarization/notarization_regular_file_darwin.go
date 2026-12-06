//go:build darwin

package notarization

import (
	"os"

	"golang.org/x/sys/unix"
)

func newStaplerRegularFileAccess(absolute, workingDirectoryPath string, workingDirectory *os.File) (*staplerRegularFileAccess, error) {
	return newStaplerRegularFileAccessWithOps(absolute, workingDirectoryPath, workingDirectory, staplerDarwinRegularFileOpenOps())
}

func staplerDarwinRegularFileOpenOps() staplerRegularFileOpenOps {
	return staplerRegularFileOpenOps{
		openSearchAt: func(parent *os.File, name string) (*os.File, error) {
			return openStaplerUnixAt(parent, name, darwinOSearch|unix.O_NOFOLLOW|unix.O_CLOEXEC)
		},
		openFinalAt: func(parent *os.File, name string) (*os.File, error) {
			return openStaplerUnixAt(parent, name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC)
		},
	}
}
