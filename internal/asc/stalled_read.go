package asc

import (
	"context"
	"fmt"
	"time"
)

// minStalledReadBudget is the shortest remaining deadline worth splitting. A
// read with less time left keeps all of it.
const minStalledReadBudget = 10 * time.Second

type resendStalledReadKey struct{}

// ResendStalledRead marks ctx for a read attempt that the retry policy will
// follow with another attempt if this one fails.
func ResendStalledRead(ctx context.Context) context.Context {
	return context.WithValue(ctx, resendStalledReadKey{}, true)
}

// StalledRead ends a read attempt that has no response by two thirds of its
// remaining deadline, so the retry policy keeps time to send it again.
type StalledRead struct {
	after  time.Duration
	timer  *time.Timer
	cancel context.CancelFunc
}

// GuardStalledRead returns the context to send one read attempt with. The guard
// is nil unless ctx came from ResendStalledRead and has at least
// minStalledReadBudget left.
func GuardStalledRead(ctx context.Context) (context.Context, *StalledRead) {
	if ctx.Value(resendStalledReadKey{}) == nil {
		return ctx, nil
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) < minStalledReadBudget {
		return ctx, nil
	}
	attemptCtx, cancel := context.WithCancel(ctx)
	guard := &StalledRead{after: time.Until(deadline) * 2 / 3, cancel: cancel}
	guard.timer = time.AfterFunc(guard.after, cancel)
	return attemptCtx, guard
}

// Responded stops the guard once the response headers arrive. It reports false
// when the attempt was already ended for having no response.
func (g *StalledRead) Responded() bool {
	return g == nil || g.timer.Stop()
}

// Err is the retryable error for an attempt ended by the guard.
func (g *StalledRead) Err() error {
	return &RetryableError{Err: fmt.Errorf("request failed: no response after %s: %w", g.after.Round(time.Second), context.DeadlineExceeded)}
}

// Release frees the attempt context after the response body has been read.
func (g *StalledRead) Release() {
	if g != nil {
		g.timer.Stop()
		g.cancel()
	}
}
