package asc

import (
	"context"
	"errors"
	"net/http"
)

// RetryIdempotent runs attempt with the shared retry policy when method is
// GET or HEAD, and exactly once for any other method. attempt marks a
// transient failure by returning a *RetryableError. Once retries are
// exhausted, the provider error a single attempt would have returned is
// surfaced unchanged, so callers keep its type, text, and hints. When the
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
		return result, retryErr.Err
	}
	return result, err
}

// IsRetryableStatus reports whether replaying an idempotent request that got
// statusCode could succeed.
func IsRetryableStatus(statusCode int) bool {
	return isRetryableHTTPStatus(statusCode)
}
