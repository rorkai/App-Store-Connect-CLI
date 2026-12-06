//go:build darwin || linux

package notarization

import (
	"errors"
	"os"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"golang.org/x/sys/unix"
)

func openStaplerUnixAt(parent *os.File, name string, flags int) (*os.File, error) {
	if parent == nil {
		return nil, errors.New("regular-file parent descriptor is missing")
	}
	connection, err := parent.SyscallConn()
	if err != nil {
		return nil, err
	}
	var (
		fd      int
		openErr error
	)
	if err := connection.Control(func(rawFD uintptr) {
		fd, openErr = unix.Openat(int(rawFD), name, flags, 0)
	}); err != nil {
		return nil, err
	}
	if openErr != nil {
		if errors.Is(openErr, unix.ELOOP) {
			return nil, rootfs.ErrSymlink
		}
		return nil, openErr
	}
	return os.NewFile(uintptr(fd), name), nil
}
