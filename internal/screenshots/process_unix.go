//go:build !windows

package screenshots

import (
	"os/exec"
	"syscall"
)

// isolateScreenshotProcess gives the command its own process group, so that a
// cancellation also stops the processes it started.
func isolateScreenshotProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killScreenshotProcess(cmd *exec.Cmd) error {
	if syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) == nil {
		return nil
	}
	return cmd.Process.Kill()
}
