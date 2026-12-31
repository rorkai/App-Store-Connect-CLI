package shared

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// The client gives up on a 429 after a few seconds of retries, but App Store
// Connect's short-term limit can take over a minute to clear.
var rateLimitWaits = [...]time.Duration{30 * time.Second, time.Minute, time.Minute, time.Minute}

const maxRateLimitRetryAfter = time.Minute

type rateLimitWaiterKey struct{}

// rateLimitWaiter pauses every request of one bulk command together, so
// workers do not keep the limit in place by retrying on their own.
type rateLimitWaiter struct {
	// ctx ends with the command, not with the request that starts a pause.
	ctx     context.Context
	d       *Deps
	mu      sync.Mutex
	waits   int
	until   time.Time
	pausing bool
	cleared chan struct{}
	gaveUp  error
}

// WithRateLimitWaits lets the requests that a bulk command sends through
// WaitOutRateLimit share one budget of pauses.
func WithRateLimitWaits(ctx context.Context, d *Deps) context.Context {
	if asc.ResolveRetryOptions().MaxRetries == 0 {
		return ctx
	}
	return context.WithValue(ctx, rateLimitWaiterKey{}, &rateLimitWaiter{ctx: ctx, d: d})
}

// WaitOutRateLimit reruns request after a pause while App Store Connect rate
// limits it. Once the pauses run out, it fails later requests without sending
// them. request must be safe to repeat after a 429.
func WaitOutRateLimit[T any](ctx context.Context, request func() (T, error)) (T, error) {
	waiter, _ := ctx.Value(rateLimitWaiterKey{}).(*rateLimitWaiter)
	if waiter == nil {
		return request()
	}
	for {
		waits, err := waiter.ready(ctx)
		if err != nil {
			var zero T
			return zero, err
		}
		value, err := request()
		if err == nil || !isClearableRateLimit(err) || !waiter.pause(ctx, waits, err) {
			return value, err
		}
	}
}

// ReadWaitingOutRateLimit is WaitOutRateLimit for a read that gets a fresh
// request timeout on each attempt.
func ReadWaitingOutRateLimit[T any](ctx context.Context, d *Deps, read func(context.Context) (T, error)) (T, error) {
	return WaitOutRateLimit(ctx, func() (T, error) {
		return RetryReadWithFreshTimeoutWith(ctx, d, read)
	})
}

// ready returns once no pause is running, with the number of pauses so far.
func (w *rateLimitWaiter) ready(ctx context.Context) (int, error) {
	w.mu.Lock()
	waits, cleared, gaveUp := w.waits, w.cleared, w.gaveUp
	w.mu.Unlock()
	if gaveUp != nil {
		return 0, fmt.Errorf("not sent because App Store Connect kept rate limiting requests: %w", gaveUp)
	}
	if cleared != nil {
		select {
		case <-cleared:
		case <-ctx.Done():
		}
	}
	return waits, ctx.Err()
}

// pause starts the wait for the limit to clear, which ready waits out, and
// reports whether to send the request again. A request that started before the
// latest pause joins that pause, and extends it when App Store Connect asked this
// request to wait longer.
func (w *rateLimitWaiter) pause(ctx context.Context, seen int, err error) bool {
	w.mu.Lock()
	if w.gaveUp != nil {
		w.mu.Unlock()
		return false
	}
	delay := asc.GetRetryAfter(err)
	joins := w.waits != seen
	if !joins {
		if w.waits == len(rateLimitWaits) {
			w.gaveUp = err
			w.mu.Unlock()
			return false
		}
		delay = max(rateLimitWaits[w.waits], delay)
	}
	until := w.d.Now().Add(delay)
	if joins && (delay <= 0 || !until.After(w.until)) {
		w.mu.Unlock()
		return true
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
		w.gaveUp = err
		w.mu.Unlock()
		return false
	}
	if !joins {
		w.waits++
	}
	if until.After(w.until) {
		w.until = until
		fmt.Fprintf(w.d.IO.ErrOut, "App Store Connect is rate limiting requests; waiting %s before continuing...\n", delay)
	}
	if w.pausing {
		w.mu.Unlock()
		return true
	}
	w.pausing = true
	cleared := make(chan struct{})
	w.cleared = cleared
	w.mu.Unlock()

	go w.clearAfter(delay, until, cleared)
	return true
}

// clearAfter closes cleared once the pause and its extensions are over.
func (w *rateLimitWaiter) clearAfter(delay time.Duration, until time.Time, cleared chan struct{}) {
	for {
		select {
		case <-w.d.After(delay):
		case <-w.ctx.Done():
		}
		w.mu.Lock()
		if delay = w.until.Sub(until); delay <= 0 || w.ctx.Err() != nil {
			w.pausing = false
			close(cleared)
			w.mu.Unlock()
			return
		}
		until = w.until
		w.mu.Unlock()
	}
}

// isClearableRateLimit reports whether err is a 429 that a pause can outlast.
// An error that leaves a write's outcome unknown never is.
func isClearableRateLimit(err error) bool {
	if _, unknown := errors.AsType[*MutationOutcomeUnknownError](err); unknown || asc.IsHourlyLimitUsedUp(err) {
		return false
	}
	// The pauses are meant to outlast the default cap, but not one the user chose.
	if asc.IsRetryDelayCapped(err) && asc.ResolveRetryOptions().MaxDelay != asc.DefaultMaxDelay {
		return false
	}
	return IsRateLimit(err) && asc.GetRetryAfter(err) <= maxRateLimitRetryAfter
}

// IsRateLimit reports whether err is a 429 from App Store Connect.
func IsRateLimit(err error) bool {
	retryable, ok := errors.AsType[*asc.RetryableError](err)
	return ok && retryable.HTTPStatusCode() == http.StatusTooManyRequests
}
