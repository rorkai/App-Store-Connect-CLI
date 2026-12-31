//go:build !windows

package workflow

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// ConfigureProcessTree makes canceling the context of command stop the processes
// it started too, not only its shell.
func ConfigureProcessTree(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	command.Cancel = func() error {
		if command.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
