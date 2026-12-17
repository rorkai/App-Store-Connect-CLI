package asc

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// RetryIdempotent runs attempt with the shared retry policy when method is
// GET or HEAD, and exactly once for any other method. attempt marks a
// transient failure by returning a *RetryableError. Once retries are
// exhausted, the provider error a single attempt would have returned is
// surfaced with its type, text, and hints, plus any server-requested delay
// that only the retry wrapper carried. When the
// context ends during the retries, the error keeps both the context cause and
// the provider error.
func RetryIdempotent[T any](ctx context.Context, method string, attempt func() (T, error)) (T, error) {
	var opts RetryOptions
	if method == http.MethodGet || method == http.MethodHead {
		opts = ResolveRetryOptions()
	}
	result, err := WithRetry(ctx, attempt, opts)
	if _, ended := errors.AsType[*retryCancelledError](err); err == nil || ended || IsRetryDelayExceeded(err) || errors.Is(err, context.Canceled) {
		return result, err
	}
	if retryErr, ok := errors.AsType[*RetryableError](err); ok {
		if retryErr.RetryAfter > 0 {
			return result, &terminalRetryAfterError{err: retryErr.Err, delay: retryErr.RetryAfter}
		}
		return result, retryErr.Err
	}
	return result, err
}

// terminalRetryAfterError keeps the Retry-After of a request that will not be
// retried again without marking the provider error as retryable.
type terminalRetryAfterError struct {
	err   error
	delay time.Duration
}

func (e *terminalRetryAfterError) Error() string { return e.err.Error() }

func (e *terminalRetryAfterError) Unwrap() error { return e.err }

// RetryAfterDelay reports how long the server asked the caller to wait.
func (e *terminalRetryAfterError) RetryAfterDelay() time.Duration { return e.delay }

// IsRetryableStatus reports whether replaying an idempotent request that got
// statusCode could succeed.
func IsRetryableStatus(statusCode int) bool {
	return isRetryableHTTPStatus(statusCode)
}
