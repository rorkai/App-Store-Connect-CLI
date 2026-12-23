package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// The client gives up on a 429 after a few seconds of retries, but App Store
// Connect's short-term limit can take over a minute to clear.
var rateLimitWaits = [...]time.Duration{30 * time.Second, time.Minute, time.Minute, time.Minute}

const maxRateLimitRetryAfter = time.Minute

type rateLimitWaiterKey struct{}

// rateLimitWaiter pauses every request of one bulk command together, so
// workers do not keep the limit in place by retrying on their own.
type rateLimitWaiter struct {
	d       *shared.Deps
	mu      sync.Mutex
	waits   int
	cleared chan struct{}
	gaveUp  error
}

// withRateLimitWaits lets the requests that a bulk command sends through
// waitOutRateLimit share one budget of pauses.
func withRateLimitWaits(ctx context.Context, d *shared.Deps) context.Context {
	if asc.ResolveRetryOptions().MaxRetries == 0 {
		return ctx
	}
	return context.WithValue(ctx, rateLimitWaiterKey{}, &rateLimitWaiter{d: d})
}

// waitOutRateLimit reruns request after a pause while App Store Connect rate
// limits it. Once the pauses run out, it fails later requests without sending
// them. request must be safe to repeat after a 429.
func waitOutRateLimit[T any](ctx context.Context, request func() (T, error)) (T, error) {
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

func readWaitingOutRateLimit[T any](ctx context.Context, d *shared.Deps, read func(context.Context) (T, error)) (T, error) {
	return waitOutRateLimit(ctx, func() (T, error) {
		return shared.RetryReadWithFreshTimeoutWith(ctx, d, read)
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

// pause waits for the limit to clear and reports whether to send the request
// again. A request that started before the latest pause joins that pause.
func (w *rateLimitWaiter) pause(ctx context.Context, seen int, err error) bool {
	w.mu.Lock()
	if w.gaveUp != nil {
		w.mu.Unlock()
		return false
	}
	if w.waits != seen {
		w.mu.Unlock()
		return true
	}
	if w.waits == len(rateLimitWaits) {
		w.gaveUp = err
		w.mu.Unlock()
		return false
	}
	delay := max(rateLimitWaits[w.waits], asc.GetRetryAfter(err))
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
		w.gaveUp = err
		w.mu.Unlock()
		return false
	}
	w.waits++
	cleared := make(chan struct{})
	w.cleared = cleared
	fmt.Fprintf(w.d.IO.ErrOut, "App Store Connect is rate limiting requests; waiting %s before continuing...\n", delay)
	w.mu.Unlock()

	defer close(cleared)
	select {
	case <-w.d.After(delay):
	case <-ctx.Done():
	}
	return true
}

// isClearableRateLimit reports whether err is a 429 that a pause can outlast.
// An error that leaves a write's outcome unknown never is.
func isClearableRateLimit(err error) bool {
	if _, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err); unknown || asc.IsHourlyLimitUsedUp(err) {
		return false
	}
	// The pauses are meant to outlast the default cap, but not one the user chose.
	if asc.IsRetryDelayCapped(err) && asc.ResolveRetryOptions().MaxDelay != asc.DefaultMaxDelay {
		return false
	}
	return isRateLimit(err) && asc.GetRetryAfter(err) <= maxRateLimitRetryAfter
}

func isRateLimit(err error) bool {
	retryable, ok := errors.AsType[*asc.RetryableError](err)
	return ok && retryable.HTTPStatusCode() == http.StatusTooManyRequests
}
