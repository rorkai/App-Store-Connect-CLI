package xcode

import (
	"context"
	"fmt"
	"io"
)

// RunCKTool executes the trusted Xcode-bundled cktool binary with explicit
// stdio and environment streams on macOS.
func RunCKTool(ctx context.Context, args, environment []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if runtimeGOOS != "darwin" {
		return fmt.Errorf("supported on macOS only; current platform is %s", runtimeGOOS)
	}
	cmd, err := trustedXcodeCommand(ctx, "cktool", args, environment)
	if err != nil {
		return err
	}
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return runXcodeCommand(cmd)
}
