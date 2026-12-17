package asc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

func rateLimitedError(retryAfter time.Duration) error {
	return &RetryableError{
		Err:        buildRetryableError(http.StatusTooManyRequests, retryAfter, nil),
		RetryAfter: retryAfter,
	}
}

func retryableHTTPError(statusCode int, retryAfter time.Duration) error {
	return &RetryableError{
		Err:        buildRetryableError(statusCode, retryAfter, nil),
		RetryAfter: retryAfter,
	}
}

func TestParseRetryAfterHeaderHandlesNumericDateAndBoundaryValues(t *testing.T) {
	const maxRetryAfterDuration = time.Duration(1<<63 - 1)

	tests := []struct {
		name  string
		value string
		check func(t *testing.T, got time.Duration)
	}{
		{
			name:  "numeric seconds",
			value: "7",
			check: func(t *testing.T, got time.Duration) {
				if got != 7*time.Second {
					t.Fatalf("parseRetryAfterHeader() = %s, want 7s", got)
				}
			},
		},
		{
			name:  "zero falls back",
			value: "0",
			check: func(t *testing.T, got time.Duration) {
				if got != 0 {
					t.Fatalf("parseRetryAfterHeader() = %s, want 0", got)
				}
			},
		},
		{
			name:  "negative falls back",
			value: "-7",
			check: func(t *testing.T, got time.Duration) {
				if got != 0 {
					t.Fatalf("parseRetryAfterHeader() = %s, want 0", got)
				}
			},
		},
		{
			name:  "huge numeric saturates",
			value: "9223372036854775807",
			check: func(t *testing.T, got time.Duration) {
				if got != maxRetryAfterDuration {
					t.Fatalf("parseRetryAfterHeader() = %s, want %s", got, maxRetryAfterDuration)
				}
			},
		},
		{
			name:  "unsigned range numeric saturates",
			value: "9223372036854775808",
			check: func(t *testing.T, got time.Duration) {
				if got != maxRetryAfterDuration {
					t.Fatalf("parseRetryAfterHeader() = %s, want %s", got, maxRetryAfterDuration)
				}
			},
		},
		{
			name:  "unsigned range numeric with plus saturates",
			value: "+9223372036854775808",
			check: func(t *testing.T, got time.Duration) {
				if got != maxRetryAfterDuration {
					t.Fatalf("parseRetryAfterHeader() = %s, want %s", got, maxRetryAfterDuration)
				}
			},
		},
		{
			name:  "uint64 maximum numeric saturates",
			value: "18446744073709551615",
			check: func(t *testing.T, got time.Duration) {
				if got != maxRetryAfterDuration {
					t.Fatalf("parseRetryAfterHeader() = %s, want %s", got, maxRetryAfterDuration)
				}
			},
		},
		{
			name:  "overflow with trailing text is malformed",
			value: "18446744073709551616x",
			check: func(t *testing.T, got time.Duration) {
				if got != 0 {
					t.Fatalf("parseRetryAfterHeader() = %s, want 0", got)
				}
			},
		},
		{
			name:  "future http date",
			value: time.Now().UTC().Add(2 * time.Second).Format(http.TimeFormat),
			check: func(t *testing.T, got time.Duration) {
				if got < 500*time.Millisecond || got > 3*time.Second {
					t.Fatalf("parseRetryAfterHeader() = %s, want roughly 2s", got)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, parseRetryAfterHeader(tt.value))
		})
	}
}

// A Retry-After Apple can actually satisfy is waited out exactly, not replaced
// by the shorter exponential backoff.
func TestWithRetry_HonorsRetryAfterWithinCap(t *testing.T) {
	var attempts atomic.Int32

	var err error
	var elapsed time.Duration
	synctest.Test(t, func(*testing.T) {
		start := time.Now()
		_, err = WithRetry(context.Background(), func() (struct{}, error) {
			if attempts.Add(1) == 1 {
				return struct{}{}, rateLimitedError(60 * time.Millisecond)
			}
			return struct{}{}, nil
		}, RetryOptions{MaxRetries: 2, BaseDelay: time.Millisecond, MaxDelay: 5 * time.Second})
		elapsed = time.Since(start)
	})

	if err != nil {
		t.Fatalf("WithRetry() error: %v", err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected 2 attempts, got %d", got)
	}
	if elapsed < 60*time.Millisecond {
		t.Fatalf("expected the 60ms Retry-After to be honored, retried after %s", elapsed)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("expected the wait to track Retry-After, waited %s", elapsed)
	}
}

// A Retry-After beyond the configured cap cannot be honored, and sleeping the
// capped amount only collects the same rejection again. Report the numbers
// instead of stalling.
func TestWithRetry_FailsFastWhenRetryAfterExceedsCap(t *testing.T) {
	var attempts atomic.Int32

	var err error
	var elapsed time.Duration
	synctest.Test(t, func(*testing.T) {
		// Bound the test: a regression sleeps the server's hint, and this turns that
		// into a failure instead of an hour-long hang.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		start := time.Now()
		_, err = WithRetry(ctx, func() (struct{}, error) {
			attempts.Add(1)
			return struct{}{}, rateLimitedError(time.Hour)
		}, RetryOptions{MaxRetries: 3, BaseDelay: time.Millisecond, MaxDelay: 30 * time.Second})
		elapsed = time.Since(start)
	})

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected exactly 1 attempt, got %d", got)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected an immediate failure, took %s", elapsed)
	}

	message := err.Error()
	if !strings.Contains(message, "1h0m0s") {
		t.Fatalf("expected the requested wait in the message, got %q", message)
	}
	if !strings.Contains(message, "30s") {
		t.Fatalf("expected the retry cap in the message, got %q", message)
	}
	if !strings.Contains(message, "rate limited") {
		t.Fatalf("expected the message to name rate limiting, got %q", message)
	}
	if !strings.Contains(message, "context deadline") {
		t.Fatalf("expected the message to name the context deadline, got %q", message)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("did not expect context deadline classification before the parent context expires, got %v", err)
	}

	apiErr, ok := errors.AsType[*APIError](err)
	if !ok {
		t.Fatalf("expected *APIError in chain, got %v", err)
	}
	if apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, apiErr.StatusCode)
	}
}

func TestWithRetry_FailsFastWhenRetryAfterExceedsContextBudget(t *testing.T) {
	var attempts atomic.Int32

	var err error
	var elapsed time.Duration
	synctest.Test(t, func(*testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err = WithRetry(ctx, func() (struct{}, error) {
			attempts.Add(1)
			return struct{}{}, rateLimitedError(5 * time.Second)
		}, RetryOptions{MaxRetries: 3, BaseDelay: time.Millisecond, MaxDelay: 10 * time.Second})
		elapsed = time.Since(start)
	})

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected exactly 1 attempt, got %d", got)
	}
	if elapsed > 250*time.Millisecond {
		t.Fatalf("expected an immediate failure, took %s", elapsed)
	}
	if message := err.Error(); !strings.Contains(message, "context deadline") || !strings.Contains(message, "5s") {
		t.Fatalf("expected the requested wait and context deadline in the message, got %q", message)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("did not expect context deadline classification before the parent context expires, got %v", err)
	}

	apiErr, ok := errors.AsType[*APIError](err)
	if !ok {
		t.Fatalf("expected *APIError in chain, got %v", err)
	}
	if apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, apiErr.StatusCode)
	}
}

func TestWithRetry_FailsFastWhenOptedInFallbackExceedsContextBudget(t *testing.T) {
	var attempts atomic.Int32

	var err error
	var elapsed time.Duration
	synctest.Test(t, func(*testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err = WithRetry(ctx, func() (struct{}, error) {
			attempts.Add(1)
			return struct{}{}, &RetryableError{
				Err:                     buildRetryableError(http.StatusTooManyRequests, 0, nil),
				PreserveErrorOnDeadline: true,
			}
		}, RetryOptions{MaxRetries: 3, BaseDelay: time.Second, MaxDelay: time.Second})
		elapsed = time.Since(start)
	})

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected exactly 1 attempt, got %d", got)
	}
	if elapsed >= 250*time.Millisecond {
		t.Fatalf("elapsed = %s, want an immediate fallback deadline failure", elapsed)
	}
	if !IsRetryDelayExceeded(err) {
		t.Fatalf("expected retry-delay-exceeded marker, got %v", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("did not expect context deadline classification before the parent context expires, got %v", err)
	}
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok {
		t.Fatalf("expected *APIError in chain, got %v", err)
	}
	if apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, apiErr.StatusCode)
	}
}

func TestWithRetry_ExplicitCancellationWinsWhenOptedInFallbackExceedsContextBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	cancel()

	_, err := WithRetry(ctx, func() (struct{}, error) {
		return struct{}{}, &RetryableError{
			Err:                     errors.New("retryable failure"),
			PreserveErrorOnDeadline: true,
		}
	}, RetryOptions{MaxRetries: 1, BaseDelay: time.Second, MaxDelay: time.Second})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want explicit context cancellation", err)
	}
	if IsRetryDelayExceeded(err) {
		t.Fatalf("did not expect fallback deadline classification to hide cancellation, got %v", err)
	}
}

func TestWithRetry_FinalFallbackAttemptPreservesExplicitCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var attempts atomic.Int32
	_, err := WithRetry(ctx, func() (struct{}, error) {
		if attempts.Add(1) == 2 {
			cancel()
		}
		return struct{}{}, &RetryableError{
			Err:                     buildRetryableError(http.StatusTooManyRequests, 0, nil),
			PreserveErrorOnDeadline: true,
		}
	}, RetryOptions{MaxRetries: 1, BaseDelay: time.Millisecond, MaxDelay: time.Second})

	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected the final allowed attempt, got %d attempts", got)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want explicit context cancellation", err)
	}
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok {
		t.Fatalf("expected *APIError in chain, got %v", err)
	}
	if apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, apiErr.StatusCode)
	}
}

func TestWithRetry_FinalFallbackAttemptRetainsBudgetWithoutCancellation(t *testing.T) {
	var attempts atomic.Int32
	_, err := WithRetry(context.Background(), func() (struct{}, error) {
		attempts.Add(1)
		return struct{}{}, &RetryableError{
			Err:                     buildRetryableError(http.StatusTooManyRequests, 0, nil),
			PreserveErrorOnDeadline: true,
		}
	}, RetryOptions{MaxRetries: 1, BaseDelay: time.Millisecond, MaxDelay: time.Second})

	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected the final allowed attempt, got %d attempts", got)
	}
	if !IsRetryBudgetExhausted(err) {
		t.Fatalf("expected retry budget exhaustion, got %v", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("did not expect cancellation without a canceled context, got %v", err)
	}
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok {
		t.Fatalf("expected *APIError in chain, got %v", err)
	}
	if apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, apiErr.StatusCode)
	}
}

func TestWithRetry_ClassifiesOverCapHintBeforeFinalRetryBudget(t *testing.T) {
	var attempts atomic.Int32

	_, err := WithRetry(context.Background(), func() (struct{}, error) {
		if attempts.Add(1) == 1 {
			return struct{}{}, retryableHTTPError(http.StatusServiceUnavailable, 0)
		}
		return struct{}{}, rateLimitedError(time.Hour)
	}, RetryOptions{MaxRetries: 1, BaseDelay: time.Millisecond, MaxDelay: time.Second})
	if err == nil {
		t.Fatal("expected over-cap Retry-After error, got nil")
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected final allowed attempt to be made, got %d attempts", got)
	}
	if !strings.Contains(err.Error(), "retry cap") {
		t.Fatalf("expected retry-cap diagnostic, got %v", err)
	}
	if IsRetryBudgetExhausted(err) {
		t.Fatalf("did not expect retry budget marker to hide over-cap diagnostic, got %v", err)
	}
	if IsTransientWaitError(context.Background(), err) {
		t.Fatalf("expected over-cap final attempt to be terminal to poll recovery, got %v", err)
	}
}

func TestWithRetry_CancellationPreservesRetryableCause(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var attempts atomic.Int32
	_, err := WithRetry(ctx, func() (struct{}, error) {
		attempts.Add(1)
		cancel()
		return struct{}{}, rateLimitedError(time.Second)
	}, RetryOptions{MaxRetries: 3, BaseDelay: time.Millisecond, MaxDelay: 10 * time.Second})

	if err == nil {
		t.Fatal("expected cancellation error, got nil")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected exactly one attempt after cancellation, got %d", got)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation in error chain, got %v", err)
	}
	if !IsRetryable(err) {
		t.Fatalf("expected the original 429 to remain retryable, got %v", err)
	}
	if IsRetryBudgetExhausted(err) {
		t.Fatalf("did not expect retry budget exhaustion before a retry, got %v", err)
	}
	if got := GetRetryAfter(err); got != time.Second {
		t.Fatalf("expected Retry-After to be preserved, got %s", got)
	}
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok {
		t.Fatalf("expected *APIError in chain, got %v", err)
	}
	if apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, apiErr.StatusCode)
	}
}

func TestWithRetry_OverCapNonRateLimitUsesStatusNeutralMessage(t *testing.T) {
	var attempts atomic.Int32

	_, err := WithRetry(context.Background(), func() (struct{}, error) {
		attempts.Add(1)
		return struct{}{}, retryableHTTPError(http.StatusServiceUnavailable, time.Hour)
	}, RetryOptions{MaxRetries: 3, BaseDelay: time.Millisecond, MaxDelay: 30 * time.Second})

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected exactly 1 attempt, got %d", got)
	}
	message := err.Error()
	if strings.Contains(message, "rate limited") {
		t.Fatalf("expected status-neutral retry-cap wording, got %q", message)
	}
	if !strings.Contains(message, "retry cap") || !strings.Contains(message, "service unavailable") {
		t.Fatalf("expected the cap and wrapped service error in the message, got %q", message)
	}
}

func TestWithRetry_RetryAfterAtCapIsHonored(t *testing.T) {
	var attempts atomic.Int32

	_, err := WithRetry(context.Background(), func() (struct{}, error) {
		if attempts.Add(1) == 1 {
			return struct{}{}, rateLimitedError(20 * time.Millisecond)
		}
		return struct{}{}, nil
	}, RetryOptions{MaxRetries: 2, BaseDelay: time.Millisecond, MaxDelay: 20 * time.Millisecond})
	if err != nil {
		t.Fatalf("WithRetry() error: %v", err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected 2 attempts, got %d", got)
	}
}

// Without a cap check the client sleeps the server's full hint and the command
// ends on its context deadline, never telling the operator it was rate limited.
func TestClientDo_RateLimitBeyondCapFailsWithoutWaiting(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "2s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var attempts atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"Too many requests"}]}`)
	})

	client := &Client{
		httpClient: &http.Client{Transport: inProcessTransport(handler)},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: testJWTPrivateKey(t),
	}

	var err error
	var elapsed time.Duration
	synctest.Test(t, func(*testing.T) {
		// Bound the test the same way: without the cap check this sleeps the full
		// hour the server asked for.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		start := time.Now()
		_, err = client.do(ctx, http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps", nil)
		elapsed = time.Since(start)
	})

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected exactly 1 request, got %d", got)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected an immediate failure, took %s", elapsed)
	}
	if message := err.Error(); !strings.Contains(message, "1h0m0s") || !strings.Contains(message, "2s") {
		t.Fatalf("expected the requested wait and the cap in the message, got %q", message)
	}
}

func TestClientDo_RateLimitWithHugeNumericRetryAfterFailsWithoutRetry(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "2s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	const hugeRetryAfter = "9223372036854775807"
	var attempts atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After", hugeRetryAfter)
		w.WriteHeader(http.StatusTooManyRequests)
	})

	client := &Client{
		httpClient: &http.Client{Transport: inProcessTransport(handler)},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: testJWTPrivateKey(t),
	}

	var err error
	var elapsed time.Duration
	synctest.Test(t, func(*testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		start := time.Now()
		_, err = client.do(ctx, http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps", nil)
		elapsed = time.Since(start)
	})

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected exactly 1 request, got %d (Retry-After overflow was ignored)", got)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("expected an immediate failure, took %s", elapsed)
	}
	if !strings.Contains(err.Error(), "retry cap") {
		t.Fatalf("expected retry-cap error, got %q", err)
	}
}

func TestClientDo_SharedRateLimitCooldownDelaysConcurrentSibling(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "5s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var firstAttempts atomic.Int32
	var siblingAttempts atomic.Int32
	var siblingDispatchedAt atomic.Int64

	var firstErr, siblingErr error
	synctest.Test(t, func(*testing.T) {
		start := time.Now()
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/apps/first":
				if firstAttempts.Add(1) == 1 {
					w.Header().Set("Retry-After", "2")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{}`)
			case "/v1/apps/sibling":
				siblingAttempts.Add(1)
				siblingDispatchedAt.Store(int64(time.Since(start)))
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		client := &Client{
			httpClient: &http.Client{Transport: inProcessTransport(handler)},
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: testJWTPrivateKey(t),
		}

		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			_, firstErr = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/first", nil)
		}()

		synctest.Wait()

		siblingDone := make(chan struct{})
		go func() {
			defer close(siblingDone)
			_, siblingErr = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/sibling", nil)
		}()

		<-firstDone
		<-siblingDone
	})

	if firstErr != nil {
		t.Fatalf("first request error: %v", firstErr)
	}
	if siblingErr != nil {
		t.Fatalf("sibling request error: %v", siblingErr)
	}
	if got := firstAttempts.Load(); got != 2 {
		t.Fatalf("first attempts = %d, want 2", got)
	}
	if got := siblingAttempts.Load(); got != 1 {
		t.Fatalf("sibling attempts = %d, want 1", got)
	}
	if dispatched := time.Duration(siblingDispatchedAt.Load()); dispatched < 2*time.Second {
		t.Fatalf("sibling dispatched after %s, want >= 2s cooldown", dispatched)
	}
}

func TestClientDo_SharedRateLimitCooldownIgnoresHugeRetryAfter(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "2s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var siblingAttempts atomic.Int32
	var firstErr, siblingErr error
	var siblingElapsed time.Duration

	synctest.Test(t, func(*testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/apps/first":
				w.Header().Set("Retry-After", "3600")
				w.WriteHeader(http.StatusTooManyRequests)
			case "/v1/apps/sibling":
				siblingAttempts.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		client := &Client{
			httpClient: &http.Client{Transport: inProcessTransport(handler)},
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: testJWTPrivateKey(t),
		}

		_, firstErr = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/first", nil)

		siblingStart := time.Now()
		_, siblingErr = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/sibling", nil)
		siblingElapsed = time.Since(siblingStart)
	})

	if firstErr == nil || !strings.Contains(firstErr.Error(), "retry cap") {
		t.Fatalf("first error = %v, want retry-cap error", firstErr)
	}
	if siblingErr != nil {
		t.Fatalf("sibling request error: %v", siblingErr)
	}
	if got := siblingAttempts.Load(); got != 1 {
		t.Fatalf("sibling attempts = %d, want 1", got)
	}
	if siblingElapsed > 100*time.Millisecond {
		t.Fatalf("sibling waited %s, want immediate dispatch when Retry-After exceeds MaxDelay", siblingElapsed)
	}
}

func TestClientDo_SharedRateLimitCooldownReturnsContextErrorOnCancel(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_MAX_DELAY", "5s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var siblingAttempts atomic.Int32
	var siblingErr error
	var elapsed time.Duration

	synctest.Test(t, func(*testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/apps/first":
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
			case "/v1/apps/sibling":
				siblingAttempts.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		client := &Client{
			httpClient: &http.Client{Transport: inProcessTransport(handler)},
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: testJWTPrivateKey(t),
		}

		_, _ = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/first", nil)

		siblingCtx, cancel := context.WithCancel(context.Background())
		start := time.Now()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, siblingErr = client.do(siblingCtx, http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/sibling", nil)
		}()

		synctest.Wait()
		cancel()
		<-done
		elapsed = time.Since(start)
	})

	if !errors.Is(siblingErr, context.Canceled) {
		t.Fatalf("sibling error = %v, want context.Canceled", siblingErr)
	}
	if got := siblingAttempts.Load(); got != 0 {
		t.Fatalf("sibling attempts = %d, want 0", got)
	}
	if elapsed > 100*time.Millisecond {
		t.Fatalf("cancel took %s, want immediate return", elapsed)
	}
}

func TestClientDo_SharedRateLimitCooldownFailsFastWhenDeadlineShorterThanWait(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "2")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "5s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var siblingAttempts atomic.Int32
	var siblingErr error
	var elapsed time.Duration

	synctest.Test(t, func(*testing.T) {
		var firstAttempts atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/apps/first":
				if firstAttempts.Add(1) == 1 {
					w.Header().Set("Retry-After", "3")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{}`)
			case "/v1/apps/sibling":
				siblingAttempts.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		client := &Client{
			httpClient: &http.Client{Transport: inProcessTransport(handler)},
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: testJWTPrivateKey(t),
		}

		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			_, _ = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/first", nil)
		}()

		synctest.Wait()

		siblingCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, siblingErr = client.do(siblingCtx, http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/sibling", nil)
		elapsed = time.Since(start)

		<-firstDone
	})

	if siblingErr == nil {
		t.Fatal("expected error, got nil")
	}
	if !IsRetryDelayExceeded(siblingErr) {
		t.Fatalf("expected retry-delay-exceeded error, got %v", siblingErr)
	}
	if errors.Is(siblingErr, context.DeadlineExceeded) {
		t.Fatalf("did not expect context.DeadlineExceeded, got %v", siblingErr)
	}
	if got := siblingAttempts.Load(); got != 0 {
		t.Fatalf("sibling attempts = %d, want 0", got)
	}
	if elapsed >= 100*time.Millisecond {
		t.Fatalf("elapsed = %s, want immediate fail-fast (< 100ms)", elapsed)
	}
}

func TestClientDo_SharedRateLimitCooldownPostDoesNotHoldLimiterOrShrinkDeadline(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_MAX_DELAY", "5s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var postErr error
	var mutatingSlotsDuringWait int
	var bulkSlotsDuringWait int
	var dispatchedAt atomic.Int64
	var requestRemainingBudget atomic.Int64

	synctest.Test(t, func(*testing.T) {
		start := time.Now()
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/apps/first":
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
			case "/v1/apps/mutate":
				dispatchedAt.Store(int64(time.Since(start)))
				if deadline, ok := r.Context().Deadline(); ok {
					requestRemainingBudget.Store(int64(time.Until(deadline)))
				}
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		client := &Client{
			httpClient: &http.Client{Transport: inProcessTransport(handler)},
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: testJWTPrivateKey(t),
		}

		_, _ = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/first", nil)

		postCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		done := make(chan struct{})
		go func() {
			defer close(done)
			_, postErr = client.do(postCtx, http.MethodPost, "https://api.appstoreconnect.apple.com/v1/apps/mutate", strings.NewReader(`{}`))
		}()

		synctest.Wait()
		mutatingSlotsDuringWait = len(client.getMutatingRequestLimiter())
		bulkSlotsDuringWait = len(client.getBulkMutatingRequestLimiter())

		<-done
	})

	if postErr != nil {
		t.Fatalf("POST error: %v", postErr)
	}
	if mutatingSlotsDuringWait != 0 || bulkSlotsDuringWait != 0 {
		t.Fatalf("limiter slots held during cooldown = (%d, %d), want (0, 0)", mutatingSlotsDuringWait, bulkSlotsDuringWait)
	}
	if got := time.Duration(dispatchedAt.Load()); got < 2*time.Second {
		t.Fatalf("POST dispatched after %s, want >= 2s", got)
	}
	if got := time.Duration(requestRemainingBudget.Load()); got < 4500*time.Millisecond {
		t.Fatalf("POST requestCtx remaining budget = %s, want >= 4.5s", got)
	}
}

func TestClientDo_SharedRateLimitCooldownReWaitsWhenExtended(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_MAX_DELAY", "10s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var waiterErr error
	var waiterDispatchedAt atomic.Int64

	synctest.Test(t, func(*testing.T) {
		start := time.Now()
		inflightEntered := make(chan struct{})
		releaseInflight := make(chan struct{})

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/apps/inflight":
				close(inflightEntered)
				<-releaseInflight
				w.Header().Set("Retry-After", "4")
				w.WriteHeader(http.StatusTooManyRequests)
			case "/v1/apps/first":
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
			case "/v1/apps/waiter":
				waiterDispatchedAt.Store(int64(time.Since(start)))
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		client := &Client{
			httpClient: &http.Client{Transport: inProcessTransport(handler)},
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: testJWTPrivateKey(t),
		}

		inflightDone := make(chan struct{})
		go func() {
			defer close(inflightDone)
			_, _ = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/inflight", nil)
		}()
		<-inflightEntered

		_, _ = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/first", nil)

		waiterDone := make(chan struct{})
		go func() {
			defer close(waiterDone)
			_, waiterErr = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/waiter", nil)
		}()

		synctest.Wait()
		time.Sleep(time.Second)
		close(releaseInflight)
		<-inflightDone
		<-waiterDone
	})

	if waiterErr != nil {
		t.Fatalf("waiter error: %v", waiterErr)
	}
	if got := time.Duration(waiterDispatchedAt.Load()); got < 5*time.Second {
		t.Fatalf("waiter dispatched after %s, want >= 5s after cooldown extension", got)
	}
}

func TestClientDoStream_RespectsAndRecordsSharedRateLimitCooldown(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_MAX_DELAY", "5s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var streamErr, afterErr error
	var streamDispatchedAt atomic.Int64
	var afterDispatchedAt atomic.Int64

	synctest.Test(t, func(*testing.T) {
		start := time.Now()
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/apps/first":
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
			case "/v1/salesReports":
				streamDispatchedAt.Store(int64(time.Since(start)))
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
			case "/v1/apps/after":
				afterDispatchedAt.Store(int64(time.Since(start)))
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		client := &Client{
			httpClient: &http.Client{Transport: inProcessTransport(handler)},
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: testJWTPrivateKey(t),
		}

		_, _ = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/first", nil)

		resp, err := client.doStream(context.Background(), "https://api.appstoreconnect.apple.com/v1/salesReports", "application/a-gzip")
		if resp != nil {
			_ = resp.Body.Close()
		}
		streamErr = err

		_, afterErr = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/after", nil)
	})

	if streamErr == nil {
		t.Fatal("expected 429 error from doStream, got nil")
	}
	if afterErr != nil {
		t.Fatalf("after request error: %v", afterErr)
	}
	if got := time.Duration(streamDispatchedAt.Load()); got < 2*time.Second {
		t.Fatalf("doStream dispatched after %s, want >= 2s", got)
	}
	if got := time.Duration(afterDispatchedAt.Load()); got < 4*time.Second {
		t.Fatalf("after request dispatched after %s, want >= 4s after doStream 429", got)
	}
}

func TestClientDoStream_RetriesRateLimitBeforeReturningBody(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_MAX_DELAY", "5s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var attempts atomic.Int32
	var body []byte
	var streamErr error

	synctest.Test(t, func(*testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if attempts.Add(1) == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"Too many requests"}]}`)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "full report body")
		})

		client := &Client{
			httpClient: &http.Client{Transport: inProcessTransport(handler)},
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: testJWTPrivateKey(t),
		}

		resp, err := client.doStream(context.Background(), "https://api.appstoreconnect.apple.com/v1/salesReports", "application/a-gzip")
		streamErr = err
		if resp != nil {
			body, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}
	})

	if streamErr != nil {
		t.Fatalf("doStream() error: %v", streamErr)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected 2 requests (one retry), got %d", got)
	}
	if string(body) != "full report body" {
		t.Fatalf("body = %q, want %q", body, "full report body")
	}
}

func TestClientDo_SharedRateLimitCooldownRefusesReadOnlyPostImmediately(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_MAX_DELAY", "5s")
	t.Setenv(readonly.EnvVar, "1")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var postAttempts atomic.Int32
	var postErr error
	var elapsed time.Duration

	synctest.Test(t, func(*testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/apps/first":
				w.Header().Set("Retry-After", "3")
				w.WriteHeader(http.StatusTooManyRequests)
			case "/v1/apps/mutate":
				postAttempts.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		client := &Client{
			httpClient: &http.Client{Transport: inProcessTransport(handler)},
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: testJWTPrivateKey(t),
		}

		_, _ = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/first", nil)

		postCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, postErr = client.do(postCtx, http.MethodPost, "https://api.appstoreconnect.apple.com/v1/apps/mutate", strings.NewReader(`{}`))
		elapsed = time.Since(start)
	})

	if !errors.Is(postErr, readonly.ErrRefused) {
		t.Fatalf("POST error = %v, want readonly.ErrRefused", postErr)
	}
	if IsRetryDelayExceeded(postErr) {
		t.Fatalf("did not expect retry-delay-exceeded error, got %v", postErr)
	}
	if got := postAttempts.Load(); got != 0 {
		t.Fatalf("POST attempts = %d, want 0", got)
	}
	if elapsed >= 100*time.Millisecond {
		t.Fatalf("elapsed = %s, want immediate refusal (< 100ms)", elapsed)
	}
}

func inProcessTransport(handler http.Handler) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		if err := req.Context().Err(); err != nil {
			return nil, err
		}
		return recorder.Result(), nil
	})
}

// A long retry budget must keep waiting near MaxDelay. If the fallback backoff
// falls back to BaseDelay after retry 31, or wraps on overflow, every later
// retry hits a struggling server almost immediately.
func TestWithRetry_FallbackBackoffNeverFallsBelowExponentialTarget(t *testing.T) {
	for _, opts := range []RetryOptions{
		{MaxRetries: 34, BaseDelay: time.Second, MaxDelay: 30 * time.Second},
		{MaxRetries: 31, BaseDelay: 1<<34 + 1, MaxDelay: 1000 * time.Hour},
	} {
		t.Run(fmt.Sprintf("base %s max %s", opts.BaseDelay, opts.MaxDelay), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts []time.Time
				_, _ = withRetry(context.Background(), func() (struct{}, error) {
					attempts = append(attempts, time.Now())
					return struct{}{}, &RetryableError{Err: errors.New("service unavailable")}
				}, opts, IsRetryable)

				if len(attempts) != opts.MaxRetries+1 {
					t.Fatalf("attempts = %d, want %d", len(attempts), opts.MaxRetries+1)
				}
				for retry := 0; retry < opts.MaxRetries; retry++ {
					target := opts.MaxDelay
					if opts.BaseDelay <= opts.MaxDelay>>retry {
						target = opts.BaseDelay << retry
					}
					// Jitter is ±25% of the target.
					if wait := attempts[retry+1].Sub(attempts[retry]); wait < target*3/4 || wait > target*5/4 {
						t.Errorf("retry %d waited %s, want within 25%% of %s", retry+1, wait, target)
					}
				}
			})
		})
	}
}

func TestRetryIdempotent_EndedContextKeepsContextAndProviderCauses(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "10s")
	t.Setenv("ASC_MAX_DELAY", "10s")

	tests := []struct {
		name    string
		wantErr error
		end     func(context.Context) (context.Context, context.CancelFunc, func())
	}{
		{name: "cancellation", wantErr: context.Canceled, end: func(parent context.Context) (context.Context, context.CancelFunc, func()) {
			ctx, cancel := context.WithCancel(parent)
			return ctx, cancel, cancel
		}},
		{name: "deadline during backoff", wantErr: context.DeadlineExceeded, end: func(parent context.Context) (context.Context, context.CancelFunc, func()) {
			ctx, cancel := context.WithTimeout(parent, 5*time.Second)
			return ctx, cancel, func() {}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel, during := test.end(context.Background())
				defer cancel()
				_, err := RetryIdempotent(ctx, http.MethodGet, func() (struct{}, error) {
					during()
					return struct{}{}, retryableHTTPError(http.StatusServiceUnavailable, 0)
				})
				if !errors.Is(err, test.wantErr) {
					t.Fatalf("expected %v in error chain, got %v", test.wantErr, err)
				}
				if apiErr, ok := errors.AsType[*APIError](err); !ok || apiErr.StatusCode != http.StatusServiceUnavailable {
					t.Fatalf("expected the 503 provider error in chain, got %v", err)
				}
			})
		})
	}
}
