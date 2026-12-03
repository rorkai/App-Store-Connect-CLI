package cloudkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

var (
	// ErrMissingCredentials indicates no usable CloudKit credentials were found.
	ErrMissingCredentials = errors.New("missing CloudKit credentials")
	// ErrCredentialsNotFound indicates a named or typed CloudKit credential does not exist.
	ErrCredentialsNotFound = errors.New("CloudKit credentials not found")
	// ErrUnauthorized indicates CloudKit rejected authentication (HTTP 401 or AUTHENTICATION_FAILED).
	ErrUnauthorized = errors.New("CloudKit authentication failed")
	// ErrForbidden indicates CloudKit denied authorization (HTTP 403 or ACCESS_DENIED).
	ErrForbidden = errors.New("CloudKit access denied")
)

// APIError describes an error returned by CloudKit Web Services.
type APIError struct {
	StatusCode      int
	ServerErrorCode string
	Reason          string
	RetryAfter      time.Duration
	UUID            string
	Body            string
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	parts := []string{fmt.Sprintf("CloudKit HTTP %d", e.StatusCode)}
	if code := strings.TrimSpace(asc.SanitizeTerminalText(e.ServerErrorCode)); code != "" {
		parts = append(parts, code)
	}
	reason := strings.TrimSpace(asc.SanitizeTerminalText(e.Reason))
	if reason == "" {
		reason = strings.TrimSpace(asc.SanitizeTerminalText(e.Body))
	}
	if reason == "" {
		reason = http.StatusText(e.StatusCode)
	}
	if reason != "" {
		parts = append(parts, reason)
	}
	return strings.Join(parts, ": ")
}

// HTTPStatusCode returns the HTTP status code associated with the error.
func (e *APIError) HTTPStatusCode() int {
	if e == nil {
		return 0
	}
	return e.StatusCode
}

// Unwrap exposes sentinel classifications for exit-code mapping and callers.
func (e *APIError) Unwrap() error {
	if e == nil {
		return nil
	}
	switch e.StatusCode {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrForbidden
	}
	switch strings.ToUpper(strings.TrimSpace(e.ServerErrorCode)) {
	case "AUTHENTICATION_FAILED", "AUTHENTICATION_REQUIRED":
		return ErrUnauthorized
	case "ACCESS_DENIED":
		return ErrForbidden
	}
	return nil
}

func parseAPIError(body []byte, statusCode int, retryAfterHeader string, now time.Time) error {
	var payload struct {
		ServerErrorCode string  `json:"serverErrorCode"`
		Reason          string  `json:"reason"`
		UUID            string  `json:"uuid"`
		RetryAfter      float64 `json:"retryAfter"`
	}
	_ = json.Unmarshal(body, &payload)

	apiErr := &APIError{
		StatusCode:      statusCode,
		ServerErrorCode: strings.TrimSpace(asc.SanitizeTerminalText(payload.ServerErrorCode)),
		Reason:          strings.TrimSpace(asc.SanitizeTerminalText(payload.Reason)),
		UUID:            strings.TrimSpace(asc.SanitizeTerminalText(payload.UUID)),
		Body:            sanitizedBody(body),
	}

	if d := parseRetryAfter(retryAfterHeader, now); d > 0 {
		apiErr.RetryAfter = d
	} else if payload.RetryAfter > 0 {
		apiErr.RetryAfter = time.Duration(payload.RetryAfter * float64(time.Second))
	}

	return apiErr
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds > 0 {
		return time.Duration(seconds * float64(time.Second))
	}
	if parsedTime, err := http.ParseTime(value); err == nil {
		if d := parsedTime.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

func sanitizedBody(body []byte) string {
	value := strings.TrimSpace(asc.SanitizeTerminalText(string(body)))
	if len(value) > 4096 {
		return value[:4096]
	}
	return value
}
