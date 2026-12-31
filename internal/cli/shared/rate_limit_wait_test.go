package shared

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// The request that started the pause is canceled during it. The one that joined
// must still wait as long as App Store Connect asked.
func TestWaitOutRateLimitKeepsPauseWhenItsStarterIsCanceled(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		ctx := WithRateLimitWaits(t.Context(), &Deps{IO: &IO{ErrOut: io.Discard}, Now: time.Now, After: time.After})
		limited := &asc.RetryableError{Err: &asc.APIError{StatusCode: http.StatusTooManyRequests}, RetryAfter: 45 * time.Second}
		starterCtx, cancel := context.WithCancel(ctx)
		var group sync.WaitGroup
		group.Go(func() {
			_, err := WaitOutRateLimit(starterCtx, func() (struct{}, error) { return struct{}{}, limited })
			if !errors.Is(err, context.Canceled) {
				t.Errorf("canceled request error = %v, want context.Canceled", err)
			}
		})
		group.Go(func() {
			first := true
			_, err := WaitOutRateLimit(ctx, func() (struct{}, error) {
				if first {
					first = false
					time.Sleep(time.Second)
					return struct{}{}, limited
				}
				if waited := time.Since(start); waited < 46*time.Second {
					t.Errorf("request sent after %s, want 46s", waited)
				}
				return struct{}{}, nil
			})
			if err != nil {
				t.Errorf("joining request error = %v", err)
			}
		})
		time.Sleep(10 * time.Second)
		cancel()
		group.Wait()
	})
}

// Two requests start together. The first is rejected at once without a
// Retry-After, which pauses for 30s, and the second is rejected with one later.
func TestWaitOutRateLimitHonorsLongerRetryAfterOfJoiningRequest(t *testing.T) {
	for _, tc := range []struct {
		name       string
		answeredAt time.Duration
		retryAfter time.Duration
	}{
		{"answered during the pause", 10 * time.Second, 50 * time.Second},
		{"answered after the pause", 40 * time.Second, 45 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_MAX_RETRIES", "3")
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				allowedAt := start.Add(tc.answeredAt + tc.retryAfter)
				ctx := WithRateLimitWaits(t.Context(), &Deps{IO: &IO{ErrOut: io.Discard}, Now: time.Now, After: time.After})
				send := func(answeredAt, retryAfter time.Duration) {
					first := true
					_, err := WaitOutRateLimit(ctx, func() (struct{}, error) {
						if first {
							first = false
							time.Sleep(answeredAt)
							return struct{}{}, &asc.RetryableError{Err: &asc.APIError{StatusCode: http.StatusTooManyRequests}, RetryAfter: retryAfter}
						}
						if sent := time.Now(); !sent.Before(start.Add(tc.answeredAt)) && sent.Before(allowedAt) {
							t.Errorf("request sent after %s, before the %s App Store Connect asked for", sent.Sub(start), allowedAt.Sub(start))
						}
						return struct{}{}, nil
					})
					if err != nil {
						t.Errorf("WaitOutRateLimit() error = %v", err)
					}
				}
				var group sync.WaitGroup
				group.Go(func() { send(tc.answeredAt, tc.retryAfter) })
				synctest.Wait() // the later answer is on its way before the pause starts
				group.Go(func() { send(0, 0) })
				group.Wait()
			})
		})
	}
}
