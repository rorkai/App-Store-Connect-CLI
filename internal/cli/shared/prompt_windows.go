//go:build windows

package shared

import (
	"os"

	"golang.org/x/sys/windows"
)

func openPromptTerminal() (*os.File, *os.File, func(), error) {
	input, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, nil, err
	}
	output, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		_ = input.Close()
		return nil, nil, nil, err
	}
	return input, output, func() {
		_ = output.Close()
		_ = input.Close()
	}, nil
}

func preparePromptOutput(output *os.File) (func(), error) {
	handle := windows.Handle(output.Fd())
	var mode uint32
	if windows.GetConsoleMode(handle, &mode) != nil || mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING != 0 {
		return func() {}, nil
	}
	if err := windows.SetConsoleMode(handle, mode|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		return nil, err
	}
	return func() { _ = windows.SetConsoleMode(handle, mode) }, nil
}
