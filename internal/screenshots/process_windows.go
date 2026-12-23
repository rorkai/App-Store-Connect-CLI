package screenshots

import "os/exec"

func isolateScreenshotProcess(*exec.Cmd) {}

func killScreenshotProcess(cmd *exec.Cmd) error { return cmd.Process.Kill() }
