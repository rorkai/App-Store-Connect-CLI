package cloudkit

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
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
