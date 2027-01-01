package shared

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// ReportClosedPipes makes a write to a closed stdout or stderr return an error
// until the returned function runs. By default Go ends the process with SIGPIPE
// there, which would lose work that a command saves only when it ends.
func ReportClosedPipes() func() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGPIPE)
	return func() { signal.Stop(signals) }
}

// NotifyTerminationContext cancels ctx on Ctrl-C or SIGTERM, the signal that
// service managers and container runtimes send, so commands clean up the same
// way for both. On Windows, Go reports console close and shutdown as SIGTERM.
// The default handlers come back before ctx is canceled, so a second signal
// terminates a command that does not stop, unless the command registered its
// own handler for that signal.
func NotifyTerminationContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-signals:
		case <-ctx.Done():
		}
		signal.Stop(signals)
		cancel()
	}()
	return ctx, func() {
		signal.Stop(signals)
		cancel()
	}
}
