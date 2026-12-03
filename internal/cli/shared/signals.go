package shared

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// NotifyTerminationContext cancels ctx on Ctrl-C or SIGTERM, the signal that
// service managers and container runtimes send, so commands clean up the same
// way for both. On Windows, Go reports console close and shutdown as SIGTERM.
func NotifyTerminationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
}
