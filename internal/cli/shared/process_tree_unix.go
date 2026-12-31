//go:build !windows

package shared

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// StopProcessTreeOnCancel runs command in its own process group so a timeout or
// cancellation also stops the processes it started.
func StopProcessTreeOnCancel(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
