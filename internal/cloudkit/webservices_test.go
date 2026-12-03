package cloudkit

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestQueryRetriesThrottledReadWithCappedRetryAfter(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch calls {
		case 1:
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"uuid":"u1","serverErrorCode":"THROTTLED","reason":"Request throttled"}`))
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"uuid":"u2","serverErrorCode":"TRY_AGAIN_LATER","reason":"Try again later","retryAfter":2}`))
		default:
			_, _ = w.Write([]byte(`{"records":[]}`))
		}
	}))
	defer server.Close()

	var delays []time.Duration
	client, err := NewClient("key-1", key, WithBaseURL(server.URL), WithSleep(func(_ context.Context, d time.Duration) error {
		delays = append(delays, d)
		return nil
	}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	if _, err := client.QueryRecords(context.Background(), QueryRequest{
		Target:     Target{Container: "iCloud.com.example.app", Environment: "development"},
		RecordType: "Article",
	}); err != nil {
		t.Fatalf("QueryRecords() error: %v", err)
	}
	if want := []time.Duration{MaxRetryAfter, 2 * time.Second}; !slices.Equal(delays, want) {
		t.Fatalf("delays = %v, want %v", delays, want)
	}
}

func TestParseFilterSendsOnlyJSONNumbersAsNumbers(t *testing.T) {
	for _, tc := range []struct {
		expr string
		want string
	}{
		{expr: "n == -12.5e3", want: `{"value":-12.5e3}`},
		{expr: "n == 9007199254740993", want: `{"value":9007199254740993}`},
		{expr: "zip == 007", want: `{"value":"007"}`},
		{expr: "name == NaN", want: `{"value":"NaN"}`},
		{expr: "name == inf", want: `{"value":"inf"}`},
		{expr: "n == 1_0", want: `{"value":"1_0"}`},
		{expr: "n == +1", want: `{"value":"+1"}`},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			filter, err := ParseFilter(tc.expr)
			if err != nil {
				t.Fatalf("ParseFilter() error: %v", err)
			}
			got, err := json.Marshal(filter.FieldValue)
			if err != nil {
				t.Fatalf("encode filter value: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("fieldValue = %s, want %s", got, tc.want)
			}
		})
	}
}
