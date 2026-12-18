package cloudkit

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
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
	client := NewWebServicesClient("key-1", key, WithBaseURL(server.URL), WithSleep(func(_ context.Context, d time.Duration) error {
		delays = append(delays, d)
		return nil
	}))
	if _, err := client.QueryRecords(context.Background(), Scope{Container: "iCloud.com.example.app", Environment: "development", Database: DatabasePublic}, QueryRequest{
		RecordType: "Article",
	}); err != nil {
		t.Fatalf("QueryRecords() error: %v", err)
	}
	if want := []time.Duration{MaxRetryAfter, 2 * time.Second}; !slices.Equal(delays, want) {
		t.Fatalf("delays = %v, want %v", delays, want)
	}
}

func TestParseWebServicesErrorSaturatesRetryAfter(t *testing.T) {
	for name, tc := range map[string]struct {
		header, body string
	}{
		"header": {header: "1e300"},
		"body":   {body: `{"retryAfter":1e300}`},
	} {
		t.Run(name, func(t *testing.T) {
			got := parseWebServicesError(http.StatusServiceUnavailable, []byte(tc.body), tc.header).RetryAfterDelay()
			if got != math.MaxInt64 {
				t.Fatalf("RetryAfterDelay() = %v, want %v", got, time.Duration(math.MaxInt64))
			}
		})
	}
}

func TestQueryPaginationStopsOnRepeatedMarker(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	var markers []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ContinuationMarker string `json:"continuationMarker"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		markers = append(markers, body.ContinuationMarker)
		if len(markers) > 3 {
			t.Fatal("query kept following a repeated marker")
		}
		_, _ = w.Write([]byte(`{"records":[{"recordName":"a"}],"continuationMarker":"M1"}`))
	}))
	defer server.Close()

	client := NewWebServicesClient("key-1", key, WithBaseURL(server.URL))
	result, err := client.QueryRecords(context.Background(), Scope{Container: "iCloud.com.example.app", Environment: "development", Database: DatabasePublic}, QueryRequest{
		RecordType: "Article", Paginate: true, Continuation: "M0",
	})
	if err != nil {
		t.Fatalf("QueryRecords() error: %v", err)
	}
	if !slices.Equal(markers, []string{"M0", "M1"}) || len(result.Records) != 2 || result.Continuation != "" {
		t.Fatalf("markers sent = %q, records = %d, continuation = %q; want M0 then M1 once, 2 records and no marker", markers, len(result.Records), result.Continuation)
	}
}

func TestQueryPaginationFollowsEmptyPageWithNewMarker(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	pages := []string{
		`{"records":[{"recordName":"a"}],"continuationMarker":"M1"}`,
		`{"records":[],"continuationMarker":"M2"}`,
		`{"records":[{"recordName":"b"}]}`,
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls == len(pages) {
			t.Fatal("query asked for a page after the last")
		}
		_, _ = w.Write([]byte(pages[calls]))
		calls++
	}))
	defer server.Close()

	client := NewWebServicesClient("key-1", key, WithBaseURL(server.URL))
	result, err := client.QueryRecords(context.Background(), Scope{Container: "iCloud.com.example.app", Environment: "development", Database: DatabasePublic}, QueryRequest{RecordType: "Article", Paginate: true})
	if err != nil || len(result.Records) != 2 || calls != 3 {
		t.Fatalf("QueryRecords() = %d records after %d requests, %v; want both records from 3 pages", len(result.Records), calls, err)
	}
}

func TestWebServicesReportsOversizedResponse(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"records":[],"pad":"`))
		_, _ = w.Write(bytes.Repeat([]byte("x"), maxWebResponse))
		_, _ = w.Write([]byte(`"}`))
	}))
	defer server.Close()

	client := NewWebServicesClient("key-1", key, WithBaseURL(server.URL))
	scope := Scope{Container: "iCloud.com.example.app", Environment: "development", Database: DatabasePublic}
	_, queryErr := client.QueryRecords(context.Background(), scope, QueryRequest{RecordType: "Article"})
	_, listErr := client.ListSubscriptions(context.Background(), scope)
	want := fmt.Sprintf("CloudKit response exceeds %d bytes", maxWebResponse)
	for _, err := range []error{queryErr, listErr} {
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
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
			got, err := json.Marshal(map[string]any{"value": filter.Value})
			if err != nil {
				t.Fatalf("encode filter value: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("fieldValue = %s, want %s", got, tc.want)
			}
		})
	}
}
