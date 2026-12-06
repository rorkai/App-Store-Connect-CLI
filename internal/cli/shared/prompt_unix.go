//go:build !windows

package shared

import "os"

func openPromptTerminal() (*os.File, *os.File, func(), error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, nil, err
	}
	return tty, tty, func() { _ = tty.Close() }, nil
}

func preparePromptOutput(*os.File) (func(), error) {
	return func() {}, nil
}
