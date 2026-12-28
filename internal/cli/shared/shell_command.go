package shared

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"time"
)

// shellCommandPipeWaitDelay bounds the wait for a command's output to close
// after the shell exits or is killed. Cancelling kills only the shell, so in a
// pipeline such as `signer | jq -r .token` the other processes could keep
// stdout open and hold asc indefinitely.
const shellCommandPipeWaitDelay = 250 * time.Millisecond

// ShellCommand runs a user-supplied command line through the platform shell,
// without login-shell startup files whose output would precede the command's.
func ShellCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, shellCommandName(), shellCommandArgs(command)...)
}

// ShellCommandOutput runs cmd and returns its stdout. It does not wait for
// processes that outlive the shell.
func ShellCommandOutput(cmd *exec.Cmd) ([]byte, error) {
	cmd.WaitDelay = shellCommandPipeWaitDelay
	output, err := cmd.Output()
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		err = nil
	}
	return output, err
}

func shellCommandName() string {
	if runtime.GOOS == "windows" {
		return "cmd"
	}
	return "/bin/sh"
}

func shellCommandArgs(command string) []string {
	if runtime.GOOS == "windows" {
		return []string{"/d", "/s", "/c", command}
	}
	return []string{"-c", command}
}
