package storekit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// APIError describes an error returned by the Retention Messaging API.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	RetryAfter time.Time
	Body       string
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	parts := []string{fmt.Sprintf("StoreKit API HTTP %d", e.StatusCode)}
	if code := strings.TrimSpace(asc.SanitizeTerminalText(e.Code)); code != "" {
		parts = append(parts, code)
	}
	message := strings.TrimSpace(asc.SanitizeTerminalText(e.Message))
	if message == "" {
		message = strings.TrimSpace(asc.SanitizeTerminalText(e.Body))
	}
	if message == "" {
		message = http.StatusText(e.StatusCode)
	}
	if message != "" {
		parts = append(parts, message)
	}
	return strings.Join(parts, ": ")
}

func (e *APIError) HTTPStatusCode() int {
	if e == nil {
		return 0
	}
	return e.StatusCode
}

// StoreKitKeyRefused reports whether Apple rejected the In-App Purchase key.
func (e *APIError) StoreKitKeyRefused() bool {
	return e.HTTPStatusCode() == http.StatusUnauthorized
}

// RetryAfterDelay reports how long Apple asked the caller to wait, or zero.
func (e *APIError) RetryAfterDelay() time.Duration {
	if e == nil || e.RetryAfter.IsZero() {
		return 0
	}
	return max(time.Until(e.RetryAfter), 0)
}

func parseAPIError(body []byte, statusCode int, retryAfter string) *APIError {
	var response struct {
		Code    json.RawMessage `json:"errorCode"`
		Message string          `json:"errorMessage"`
	}
	_ = json.Unmarshal(body, &response)
	err := &APIError{
		StatusCode: statusCode,
		Code:       strings.TrimSpace(asc.SanitizeTerminalText(decodeErrorCode(response.Code))),
		Message:    strings.TrimSpace(asc.SanitizeTerminalText(response.Message)),
		Body:       sanitizedBody(body),
	}
	if milliseconds, parseErr := strconv.ParseInt(strings.TrimSpace(retryAfter), 10, 64); parseErr == nil && milliseconds > 0 {
		err.RetryAfter = time.UnixMilli(milliseconds)
	}
	return err
}

func decodeErrorCode(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var stringCode string
	if err := json.Unmarshal(raw, &stringCode); err == nil {
		return strings.TrimSpace(stringCode)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var number json.Number
	if err := decoder.Decode(&number); err == nil {
		return number.String()
	}
	return ""
}

func sanitizedBody(body []byte) string {
	value := strings.TrimSpace(asc.SanitizeTerminalText(string(body)))
	if len(value) > 4096 {
		return value[:4096]
	}
	return value
}
