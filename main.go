package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/term"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/updatenotice"
)

var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

const (
	latestReleaseURL   = "https://github.com/rorkai/App-Store-Connect-CLI/releases/latest"
	updateCheckTimeout = 3 * time.Second
	updateCheckGrace   = time.Second
	updateStateName    = "update-check.json"
)

func versionInfoString() string {
	return fmt.Sprintf("%s (commit: %s, date: %s)", version, commit, date)
}

func run(args []string) int {
	return runCLI(args, processUpdateNotice())
}

// runCLI runs one invocation with an update check beside it. The check
// starts before the command; a command that ends first waits for it up to
// updateCheckGrace, which only the day's first check can cost.
func runCLI(args []string, notice updatenotice.Config) int {
	if telemetry.RunMaintenanceWorkerIfRequested(args) {
		return cmd.ExitSuccess
	}
	notice.MachineRead = func() bool { return cmd.MachineReadInvocation(args) }
	check := updatenotice.Start(notice)
	code := cmd.Run(args, versionInfoString())
	check.Finish()
	return code
}

func processUpdateNotice() updatenotice.Config {
	statePath := ""
	if telemetryPath, err := telemetry.StatePath(); err == nil {
		statePath = filepath.Join(filepath.Dir(telemetryPath), updateStateName)
	}
	executable, err := os.Executable()
	if err == nil {
		if resolved, err := filepath.EvalSymlinks(executable); err == nil {
			executable = resolved
		}
	}
	return updatenotice.Config{
		Version:     version,
		Runtime:     telemetry.DetectRuntimeContext(),
		Source:      telemetry.DetectInvocationSource(),
		StderrTTY:   term.IsTerminal(int(os.Stderr.Fd())),
		MergedPipe:  stderrSharesStdoutPipe(),
		Getenv:      os.Getenv,
		StatePath:   statePath,
		LatestURL:   latestReleaseURL,
		Now:         time.Now,
		Timeout:     updateCheckTimeout,
		Grace:       updateCheckGrace,
		Stderr:      os.Stderr,
		UpgradeHint: updatenotice.UpgradeHint(executable, runtime.GOOS),
	}
}

// stderrSharesStdoutPipe reports whether stderr was merged into a piped
// stdout, as in `asc ... 2>&1 | jq`, where an extra line corrupts the data
// the next program reads.
func stderrSharesStdoutPipe() bool {
	stdout, err := os.Stdout.Stat()
	if err != nil || stdout.Mode()&os.ModeNamedPipe == 0 {
		return false
	}
	stderr, err := os.Stderr.Stat()
	return err == nil && os.SameFile(stdout, stderr)
}

func main() {
	os.Exit(run(os.Args[1:]))
}
