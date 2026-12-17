package cloudkit

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// ErrAuth marks a CloudKit request that had no token, or whose token Apple
// rejected. The CLI maps it to the authentication exit code.
var ErrAuth = errors.New("CloudKit credentials missing or rejected")

// statusAuthenticationRequired is CloudKit's AuthenticationRequiredError status.
const statusAuthenticationRequired = 421

// APIError is a non-2xx response from a CloudKit API. Its text fields are
// Apple's, sanitized for the terminal. Apple puts the error code, such as
// "authorization-failed", in message and the explanation in reason.
type APIError struct {
	StatusCode        int
	Message           string
	Reason            string
	RequestUUID       string
	RetryAfterSeconds int
}

func (e *APIError) Error() string {
	parts := []string{fmt.Sprintf("CloudKit API HTTP %d", e.StatusCode)}
	if e.Message != "" {
		parts = append(parts, e.Message)
	}
	if e.Reason != "" {
		parts = append(parts, e.Reason)
	}
	if len(parts) == 1 {
		if text := http.StatusText(e.StatusCode); text != "" {
			parts = append(parts, text)
		}
	}
	msg := strings.Join(parts, ": ")
	if e.RequestUUID != "" {
		msg += " (request " + e.RequestUUID + ")"
	}
	return msg
}

// HTTPStatusCode returns the response status.
func (e *APIError) HTTPStatusCode() int { return e.StatusCode }

// RetryAfterDelay reports how long Apple asked the caller to wait, or zero.
func (e *APIError) RetryAfterDelay() time.Duration {
	if int64(e.RetryAfterSeconds) > int64(math.MaxInt64/time.Second) {
		return math.MaxInt64
	}
	return time.Duration(max(e.RetryAfterSeconds, 0)) * time.Second
}

// Is reports a rejected or missing token as ErrAuth, and an unknown or
// inaccessible team or container as asc.ErrNotFound. Apple answers both
// "does not exist" and "no access" with 403 authorization-failed.
func (e *APIError) Is(target error) bool {
	switch target {
	case ErrAuth:
		return e.StatusCode == http.StatusUnauthorized || e.StatusCode == statusAuthenticationRequired ||
			(e.StatusCode == http.StatusForbidden && !e.isNotFound())
	case asc.ErrNotFound:
		return e.isNotFound()
	}
	return false
}

func (e *APIError) isNotFound() bool {
	return e.StatusCode == http.StatusNotFound || (e.StatusCode == http.StatusForbidden && e.Message == "authorization-failed")
}

// NotFoundTarget names what a not-found error is about: "container", "team",
// or "" when Apple's reason does not say.
func (e *APIError) NotFoundTarget() string {
	reason := strings.ToLower(e.Reason)
	switch {
	case strings.Contains(reason, "container"):
		return "container"
	case strings.Contains(reason, "team"):
		return "team"
	}
	return ""
}
