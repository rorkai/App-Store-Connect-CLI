package asc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/urlsanitize"
)

// RetryDownload retries a read-only download, including consumption of its body.
// Each attempt must discard incomplete output and reset any accumulated state.
func RetryDownload[T any](ctx context.Context, rawURL string, attempt func() (T, error), opts RetryOptions) (T, error) {
	return withRetry(ctx, func() (T, error) {
		if err := ctx.Err(); err != nil {
			var zero T
			return zero, err
		}
		result, err := attempt()
		var networkError net.Error
		if errors.As(err, &networkError) && !isLocalSystemError(err) {
			err = newSanitizedNoAuthStreamError("download", rawURL, err)
		}
		return result, err
	}, opts, func(err error) bool {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || IsRetryBudgetExhausted(err) || IsRetryDelayExceeded(err) {
			return false
		}
		return IsRetryable(err) || isTransientTransportError(err)
	})
}

// isLocalSystemError reports an operating system error that did not come from a
// connection, such as a full disk or an unwritable folder. syscall.Errno has the
// methods of net.Error, so errors.As alone takes it for a network error.
func isLocalSystemError(err error) bool {
	_, ok := errors.AsType[syscall.Errno](err)
	return ok && urlsanitize.TransportCause(err) == nil
}

// DownloadResponseError retains the HTTP status and server delay without
// exposing a signed download URL or an untrusted response body.
func DownloadResponseError(status int, retryAfter string) error {
	err := &APIError{Code: apiErrorCodeFromStatus(status), Title: fmt.Sprintf("download request failed with status %d", status), StatusCode: status}
	if isRetryableHTTPStatus(status) {
		return &RetryableError{Err: err, RetryAfter: parseRetryAfterHeader(retryAfter)}
	}
	return err
}

// ParseRetryAfter returns the server delay expressed as seconds or an HTTP date.
func ParseRetryAfter(value string) time.Duration {
	return parseRetryAfterHeader(value)
}
