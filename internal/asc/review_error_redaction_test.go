package asc

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

const submittedPasswordErrorSentinel = "asc-submitted-password-sentinel-91a47f"

func echoedPasswordErrorResponse() *http.Response {
	return jsonResponse(
		http.StatusBadRequest,
		`{"errors":[{"code":"BAD_REQUEST","title":"Invalid password `+
			submittedPasswordErrorSentinel+
			`","detail":"demoAccountPassword `+
			submittedPasswordErrorSentinel+
			` is rejected","meta":{"associatedErrors":{"reviewDetail":[{"detail":"bad `+
			submittedPasswordErrorSentinel+
			`"}]}}}]}`,
	)
}

func assertSubmittedPasswordRedacted(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected API error")
	}
	if strings.Contains(err.Error(), submittedPasswordErrorSentinel) {
		t.Fatalf("API error exposed submitted password: %v", err)
	}
	if !strings.Contains(err.Error(), RedactedValuePlaceholder) {
		t.Fatalf("API error did not mark redacted password: %v", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("API error classification was not preserved: %T: %v", err, err)
	}
	if strings.Contains(apiErr.Error(), submittedPasswordErrorSentinel) {
		t.Fatalf("errors.As exposed submitted password: %v", apiErr)
	}
	for _, detail := range apiErr.AllDetails {
		if strings.Contains(detail, submittedPasswordErrorSentinel) {
			t.Fatalf("errors.As exposed submitted password through AllDetails: %q", detail)
		}
	}
	if len(apiErr.Entries) == 0 {
		t.Fatalf("errors.As lost the per-entry errors: %+v", apiErr)
	}
	for _, entry := range apiErr.Entries {
		if strings.Contains(entry.Detail, submittedPasswordErrorSentinel) {
			t.Fatalf("errors.As exposed submitted password through Entries: %q", entry.Detail)
		}
	}
	if !errors.Is(err, ErrBadRequest) {
		t.Fatalf("bad-request classification was not preserved: %v", err)
	}
}

func TestReviewDetailWritesRedactSubmittedPasswordFromAPIError(t *testing.T) {
	password := submittedPasswordErrorSentinel
	tests := []struct {
		name string
		call func(*Client) error
	}{
		{"create app store review detail", func(c *Client) error {
			_, err := c.CreateAppStoreReviewDetail(context.Background(), "version-1", &AppStoreReviewDetailCreateAttributes{DemoAccountPassword: &password})
			return err
		}},
		{"update app store review detail", func(c *Client) error {
			_, err := c.UpdateAppStoreReviewDetail(context.Background(), "detail-1", AppStoreReviewDetailUpdateAttributes{DemoAccountPassword: &password})
			return err
		}},
		{"update beta app review detail", func(c *Client) error {
			_, err := c.UpdateBetaAppReviewDetail(context.Background(), "detail-1", BetaAppReviewDetailUpdateAttributes{DemoAccountPassword: &password})
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertSubmittedPasswordRedacted(t, tc.call(newTestClient(t, nil, echoedPasswordErrorResponse())))
		})
	}
}

func TestSubmittedPasswordRedactionPreservesProtocolCodeClassification(t *testing.T) {
	password := "BAD"
	response := jsonResponse(
		http.StatusBadRequest,
		`{"errors":[{"code":"BAD_REQUEST","title":"Invalid submitted credential","detail":"credential rejected"}]}`,
	)
	client := newTestClient(t, nil, response)
	_, err := client.UpdateAppStoreReviewDetail(
		context.Background(),
		"detail-1",
		AppStoreReviewDetailUpdateAttributes{DemoAccountPassword: &password},
	)
	if !errors.Is(err, ErrBadRequest) {
		t.Fatalf("errors.Is(err, ErrBadRequest) = false: %v", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("errors.As(err, *APIError) = false: %T", err)
	}
	if apiErr.Code != "BAD_REQUEST" {
		t.Fatalf("safe API error code = %q, want BAD_REQUEST", apiErr.Code)
	}
}

func TestReviewPasswordRedactionKeepsRetryableChainSafe(t *testing.T) {
	response := jsonResponse(
		http.StatusInternalServerError,
		`{"errors":[{"code":"INTERNAL_ERROR","title":"temporary failure `+
			submittedPasswordErrorSentinel+
			`","detail":"retry `+
			submittedPasswordErrorSentinel+
			`"}]}`,
	)
	client := newTestClient(t, nil, response)
	password := submittedPasswordErrorSentinel
	_, err := client.UpdateAppStoreReviewDetail(
		context.Background(),
		"detail-1",
		AppStoreReviewDetailUpdateAttributes{DemoAccountPassword: &password},
	)
	if err == nil {
		t.Fatal("expected retryable API error")
	}
	if !IsRetryable(err) {
		t.Fatalf("retryable classification was not preserved: %v", err)
	}
	var retryable *RetryableError
	if !errors.As(err, &retryable) {
		t.Fatalf("retryable error was not inspectable: %v", err)
	}
	if strings.Contains(retryable.Error(), submittedPasswordErrorSentinel) {
		t.Fatalf("errors.As exposed submitted password through RetryableError: %v", retryable)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("API error was not inspectable: %v", err)
	}
	if strings.Contains(apiErr.Error(), submittedPasswordErrorSentinel) {
		t.Fatalf("errors.As exposed submitted password through APIError: %v", apiErr)
	}
}

func TestSubmittedPasswordRedactionPreservesRetryMetadata(t *testing.T) {
	password := submittedPasswordErrorSentinel
	apiErr := &APIError{
		Code:       "RATE_LIMIT_EXCEEDED",
		Title:      "Rate limit " + password,
		Detail:     "Password " + password + " rejected",
		StatusCode: http.StatusTooManyRequests,
	}
	statusErr := &retryableStatusError{
		message:           "rate limit for " + password,
		apiErr:            apiErr,
		hourlyLimitUsedUp: true,
	}
	retryable := &RetryableError{Err: statusErr}
	combinedDelay := &retryDelayExceededError{
		err:    &wrappedTestErr{msg: "delay exceeded for " + password, cause: retryable},
		capped: true,
	}
	budgetErr := &retryBudgetExceededError{
		attempts: 3,
		err:      combinedDelay,
	}
	cancelledErr := &retryCancelledError{
		contextErr: context.Canceled,
		err:        budgetErr,
	}

	redacted := redactSubmittedSecretFromError(cancelledErr, &password)
	if strings.Contains(redacted.Error(), password) {
		t.Fatalf("top-level error leaked secret: %v", redacted)
	}
	if !IsHourlyLimitUsedUp(redacted) {
		t.Fatalf("IsHourlyLimitUsedUp = false, want true")
	}
	if !IsRetryable(redacted) {
		t.Fatalf("IsRetryable = false, want true")
	}
	if !IsRetryDelayExceeded(redacted) || !IsRetryDelayCapped(redacted) {
		t.Fatalf("IsRetryDelayExceeded=%v IsRetryDelayCapped=%v, want true/true", IsRetryDelayExceeded(redacted), IsRetryDelayCapped(redacted))
	}
	if !IsRetryBudgetExhausted(redacted) {
		t.Fatalf("IsRetryBudgetExhausted = false, want true")
	}
	if !errors.Is(redacted, context.Canceled) {
		t.Fatalf("errors.Is(context.Canceled) = false, want true")
	}

	if got, ok := errors.AsType[*retryableStatusError](redacted); !ok || strings.Contains(got.Error(), password) {
		t.Fatalf("retryableStatusError ok=%v err=%v", ok, got)
	}
	if got, ok := errors.AsType[*retryDelayExceededError](redacted); !ok || strings.Contains(got.Error(), password) {
		t.Fatalf("retryDelayExceededError ok=%v err=%v", ok, got)
	}
	if got, ok := errors.AsType[*retryBudgetExceededError](redacted); !ok || strings.Contains(got.Error(), password) {
		t.Fatalf("retryBudgetExceededError ok=%v err=%v", ok, got)
	}
	if got, ok := errors.AsType[*retryCancelledError](redacted); !ok || strings.Contains(got.Error(), password) {
		t.Fatalf("retryCancelledError ok=%v err=%v", ok, got)
	}
}

type wrappedTestErr struct {
	msg   string
	cause error
}

func (e *wrappedTestErr) Error() string { return e.msg }
func (e *wrappedTestErr) Unwrap() error { return e.cause }
