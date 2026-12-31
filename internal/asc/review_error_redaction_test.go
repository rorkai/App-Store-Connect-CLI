package asc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

const submittedPasswordErrorSentinel = "asc-submitted-password-sentinel-91a47f"

func echoedPasswordErrorResponse(status int, code string) *http.Response {
	return jsonResponse(
		status,
		`{"errors":[{"code":"`+code+`","title":"Invalid password `+
			submittedPasswordErrorSentinel+
			`","detail":"demoAccountPassword `+
			submittedPasswordErrorSentinel+
			` is rejected","meta":{"associatedErrors":{"reviewDetail":[{"detail":"bad `+
			submittedPasswordErrorSentinel+
			`"},{"title":"Rejected `+
			submittedPasswordErrorSentinel+
			`","source":{"pointer":"/`+
			submittedPasswordErrorSentinel+
			`"}}]}}},{"code":"`+code+`","title":"Invalid `+
			submittedPasswordErrorSentinel+
			`","source":{"pointer":"/`+
			submittedPasswordErrorSentinel+
			`"}}]}`,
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

// Catches a password with outer spaces that survives in the retry message,
// which trims the error detail before it is redacted.
func TestReviewDetailWritesRedactPasswordWithOuterSpaces(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	password := submittedPasswordErrorSentinel + " "
	client := newTestClient(t, nil, jsonResponse(http.StatusTooManyRequests, `{"errors":[{"code":"RATE_LIMIT_EXCEEDED","title":"Rejected","detail":"bad `+password+`"}]}`))
	_, err := client.UpdateAppStoreReviewDetail(context.Background(), "detail-1", AppStoreReviewDetailUpdateAttributes{DemoAccountPassword: &password})
	if err == nil || strings.Contains(err.Error(), submittedPasswordErrorSentinel) {
		t.Fatalf("error=%v, want the password redacted", err)
	}
}

func TestReviewDetailWritesRedactSubmittedPasswordFromAPIError(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	on := true
	SetRetryLogOverride(&on)
	SetDebugOverride(&on)
	originalRetryLogger, originalDebugLogger := retryLogger, debugLogger
	t.Cleanup(func() {
		SetRetryLogOverride(nil)
		SetDebugOverride(nil)
		retryLogger, debugLogger = originalRetryLogger, originalDebugLogger
	})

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
		{"raw update of app store review detail", func(c *Client) error {
			_, err := c.RawRequest(context.Background(), http.MethodPatch, "/v1/appStoreReviewDetails/detail-1", []byte(`{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"demoAccountPassw\u006frd":"`+password+`"}}}`))
			return err
		}},
		{"update webhook", func(c *Client) error {
			_, err := c.UpdateWebhook(context.Background(), "webhook-1", WebhookUpdateAttributes{Secret: &password})
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var retryLog, debugLog strings.Builder
			retryLogger = slog.New(slog.NewTextHandler(&retryLog, nil))
			debugLogger = slog.New(slog.NewTextHandler(&debugLog, nil))
			client := newTestClient(t, nil, echoedPasswordErrorResponse(http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED"), echoedPasswordErrorResponse(http.StatusBadRequest, "BAD_REQUEST"))
			assertSubmittedPasswordRedacted(t, tc.call(client))
			for name, log := range map[string]string{"retry": retryLog.String(), "debug": debugLog.String()} {
				if strings.Contains(log, submittedPasswordErrorSentinel) || !strings.Contains(log, RedactedValuePlaceholder) {
					t.Errorf("%s log did not redact the submitted password: %s", name, log)
				}
			}

			client.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, fmt.Errorf("proxy refused %s: %w", password, context.DeadlineExceeded)
			})}
			err := tc.call(client)
			if err == nil || strings.Contains(err.Error(), password) || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("transport error = %v, want it redacted with its cause", err)
			}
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
	rateLimitBody := `{"errors":[{"code":"RATE_LIMIT_EXCEEDED","title":"Rate limit ` + password + `","detail":"Password ` + password + ` rejected"}]}`

	t.Run("hourly limit used up on 429", func(t *testing.T) {
		t.Setenv("ASC_MAX_RETRIES", "1")
		t.Setenv("ASC_BASE_DELAY", "1ms")
		resp := jsonResponse(http.StatusTooManyRequests, rateLimitBody)
		resp.Header.Set("X-Rate-Limit", "user-hour-lim:3600;user-hour-rem:0;")
		client := newTestClient(t, nil, resp)

		_, err := client.UpdateAppStoreReviewDetail(context.Background(), "detail-1", AppStoreReviewDetailUpdateAttributes{DemoAccountPassword: &password})
		if err == nil {
			t.Fatal("expected rate-limit error")
		}
		if strings.Contains(err.Error(), password) {
			t.Fatalf("error leaked password: %v", err)
		}
		if !IsHourlyLimitUsedUp(err) {
			t.Fatalf("IsHourlyLimitUsedUp = false, want true: %v", err)
		}
		if !IsRetryable(err) {
			t.Fatalf("IsRetryable = false, want true: %v", err)
		}
		if got, ok := errors.AsType[*retryableStatusError](err); !ok || strings.Contains(got.Error(), password) {
			t.Fatalf("retryableStatusError ok=%v err=%v", ok, got)
		}
	})

	t.Run("retry delay capped on 429", func(t *testing.T) {
		t.Setenv("ASC_MAX_RETRIES", "1")
		t.Setenv("ASC_BASE_DELAY", "1ms")
		t.Setenv("ASC_MAX_DELAY", "1ms")
		resp := jsonResponse(http.StatusTooManyRequests, rateLimitBody)
		resp.Header.Set("Retry-After", "60")
		client := newTestClient(t, nil, resp)

		_, err := client.UpdateAppStoreReviewDetail(context.Background(), "detail-1", AppStoreReviewDetailUpdateAttributes{DemoAccountPassword: &password})
		if err == nil {
			t.Fatal("expected delay-capped error")
		}
		if strings.Contains(err.Error(), password) {
			t.Fatalf("error leaked password: %v", err)
		}
		if !IsRetryDelayExceeded(err) || !IsRetryDelayCapped(err) {
			t.Fatalf("IsRetryDelayExceeded=%v IsRetryDelayCapped=%v, want true/true: %v", IsRetryDelayExceeded(err), IsRetryDelayCapped(err), err)
		}
		if got, ok := errors.AsType[*retryDelayExceededError](err); !ok || strings.Contains(got.Error(), password) {
			t.Fatalf("retryDelayExceededError ok=%v err=%v", ok, got)
		}
	})

	t.Run("retry budget exhausted on 429", func(t *testing.T) {
		t.Setenv("ASC_MAX_RETRIES", "1")
		t.Setenv("ASC_BASE_DELAY", "1ms")
		resp1 := jsonResponse(http.StatusTooManyRequests, rateLimitBody)
		resp1.Header.Set("Retry-After", "0")
		resp2 := jsonResponse(http.StatusTooManyRequests, rateLimitBody)
		resp2.Header.Set("Retry-After", "0")
		client := newTestClient(t, nil, resp1, resp2)

		_, err := client.UpdateAppStoreReviewDetail(context.Background(), "detail-1", AppStoreReviewDetailUpdateAttributes{DemoAccountPassword: &password})
		if err == nil {
			t.Fatal("expected retry-budget-exhausted error")
		}
		if strings.Contains(err.Error(), password) {
			t.Fatalf("error leaked password: %v", err)
		}
		if !IsRetryBudgetExhausted(err) {
			t.Fatalf("IsRetryBudgetExhausted = false, want true: %v", err)
		}
		if got, ok := errors.AsType[*retryBudgetExceededError](err); !ok || strings.Contains(got.Error(), password) {
			t.Fatalf("retryBudgetExceededError ok=%v err=%v", ok, got)
		}
	})

	t.Run("retry cancelled during 429 backoff", func(t *testing.T) {
		t.Setenv("ASC_MAX_RETRIES", "1")
		t.Setenv("ASC_BASE_DELAY", "5s")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		client := newTestClient(t, func(*http.Request) { cancel() }, jsonResponse(http.StatusTooManyRequests, rateLimitBody))

		_, err := client.UpdateAppStoreReviewDetail(ctx, "detail-1", AppStoreReviewDetailUpdateAttributes{DemoAccountPassword: &password})
		if err == nil {
			t.Fatal("expected cancelled retry error")
		}
		if strings.Contains(err.Error(), password) {
			t.Fatalf("error leaked password: %v", err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("errors.Is(context.Canceled) = false, want true: %v", err)
		}
		if !IsRetryBudgetExhausted(err) {
			t.Fatalf("IsRetryBudgetExhausted = false, want true: %v", err)
		}
		if !IsRetryable(err) {
			t.Fatalf("IsRetryable = false, want true: %v", err)
		}
		if got, ok := errors.AsType[*retryCancelledError](err); !ok || strings.Contains(got.Error(), password) {
			t.Fatalf("retryCancelledError ok=%v err=%v", ok, got)
		}
		if got, ok := errors.AsType[*retryBudgetExceededError](err); !ok || strings.Contains(got.Error(), password) {
			t.Fatalf("retryBudgetExceededError ok=%v err=%v", ok, got)
		}
		if got, ok := errors.AsType[*retryableStatusError](err); !ok || strings.Contains(got.Error(), password) {
			t.Fatalf("retryableStatusError ok=%v err=%v", ok, got)
		}
	})
}
