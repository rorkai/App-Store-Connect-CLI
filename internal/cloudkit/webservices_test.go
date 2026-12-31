package cloudkit

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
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
	_, callerErr := client.Caller(context.Background(), scope.Container, scope.Environment)
	want := fmt.Sprintf("CloudKit response exceeds %d bytes", maxWebResponse)
	for _, err := range []error{queryErr, listErr, callerErr} {
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	}
}

func TestWebServicesDoGetRetriesThrottledResponses(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	scope := Scope{Container: "iCloud.com.example.app", Environment: "development", Database: DatabasePublic}

	for _, tc := range []struct {
		name     string
		status   int
		wantPath string
		body     string
		call     func(*WebServicesClient) error
	}{
		{
			name:     "ListSubscriptions retries 429",
			status:   http.StatusTooManyRequests,
			wantPath: "/database/1/iCloud.com.example.app/development/public/subscriptions/list",
			body:     `{"subscriptions":[{"subscriptionID":"sub-1"}]}`,
			call: func(c *WebServicesClient) error {
				raw, err := c.ListSubscriptions(context.Background(), scope)
				if err != nil {
					return err
				}
				if !strings.Contains(string(raw), `"sub-1"`) {
					return fmt.Errorf("body = %s, want sub-1", raw)
				}
				return nil
			},
		},
		{
			name:     "Caller retries 503",
			status:   http.StatusServiceUnavailable,
			wantPath: "/database/1/iCloud.com.example.app/development/public/users/caller",
			body:     `{"userRecordName":"_caller"}`,
			call: func(c *WebServicesClient) error {
				user, err := c.Caller(context.Background(), scope.Container, scope.Environment)
				if err != nil {
					return err
				}
				if user != "_caller" {
					return fmt.Errorf("user = %q, want _caller", user)
				}
				return nil
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts++
				if r.Method != http.MethodGet || r.URL.Path != tc.wantPath {
					t.Errorf("request = %s %s, want GET %s", r.Method, r.URL.Path, tc.wantPath)
				}
				if attempts == 1 {
					w.Header().Set("Retry-After", "1")
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"serverErrorCode":"THROTTLED","reason":"slow down"}`))
					return
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			var sleeps []time.Duration
			client := NewWebServicesClient("key-1", key, WithBaseURL(server.URL), WithSleep(func(_ context.Context, d time.Duration) error {
				sleeps = append(sleeps, d)
				return nil
			}))
			if err := tc.call(client); err != nil {
				t.Fatalf("call() error = %v", err)
			}
			if attempts != 2 || len(sleeps) != 1 || sleeps[0] != time.Second {
				t.Fatalf("attempts = %d sleeps = %v, want 2 attempts and 1s sleep", attempts, sleeps)
			}
		})
	}

	t.Run("honors HTTP-date Retry-After and preserves provider error past deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			retryAt := time.Now().UTC().Add(20 * time.Second).Truncate(time.Second)
			slept := false
			client := NewWebServicesClient("key-1", key, WithTransport(webRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Retry-After": {retryAt.Format(http.TimeFormat)}},
					Body:       io.NopCloser(strings.NewReader(`{"serverErrorCode":"THROTTLED","reason":"slow down"}`)),
				}, nil
			})), WithSleep(func(_ context.Context, _ time.Duration) error {
				slept = true
				return nil
			}))
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			_, err := client.ListSubscriptions(ctx, scope)
			apiErr, ok := errors.AsType[*WebServicesError](err)
			if !ok || apiErr.StatusCode != http.StatusTooManyRequests || apiErr.RetryAfter <= 2*time.Second {
				t.Fatalf("err = %v, want *WebServicesError 429 with HTTP-date RetryAfter > 2s", err)
			}
			if slept {
				t.Fatal("sleep was called despite Retry-After exceeding context deadline")
			}
		})
	})

	t.Run("fails fast when full Retry-After exceeds deadline even past MaxRetryAfter cap", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			slept := false
			client := NewWebServicesClient("key-1", key, WithTransport(webRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Retry-After": {"120"}},
					Body:       io.NopCloser(strings.NewReader(`{"serverErrorCode":"THROTTLED","reason":"slow down"}`)),
				}, nil
			})), WithSleep(func(_ context.Context, _ time.Duration) error {
				slept = true
				return nil
			}))
			ctx, cancel := context.WithTimeout(context.Background(), MaxRetryAfter+30*time.Second)
			defer cancel()

			_, err := client.ListSubscriptions(ctx, scope)
			apiErr, ok := errors.AsType[*WebServicesError](err)
			if !ok || apiErr.StatusCode != http.StatusTooManyRequests || apiErr.RetryAfter != 120*time.Second {
				t.Fatalf("err = %v, want *WebServicesError 429 with RetryAfter=120s", err)
			}
			if slept {
				t.Fatal("sleep was called even though full Retry-After (120s) exceeded context deadline (90s)")
			}
		})
	})

	t.Run("preserves explicit cancellation over retry deadline shortcut", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			client := NewWebServicesClient("key-1", key, WithTransport(webRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
				cancel()
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Retry-After": {"30"}},
					Body:       io.NopCloser(strings.NewReader(`{"serverErrorCode":"THROTTLED","reason":"slow down"}`)),
				}, nil
			})))

			_, err := client.ListSubscriptions(ctx, scope)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
		})
	})
}

type webRoundTripFunc func(*http.Request) (*http.Response, error)

func (f webRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestParseFilterRejectsTwoConditionsInOneExpression(t *testing.T) {
	for _, tc := range []struct {
		expr string
		want any // nil when the expression must be rejected
	}{
		{expr: `region IN ["US","CA"] AND status == draft`},
		{expr: `region IN ["US"] ["CA"]`},
		{expr: `status != "draft" AND region == "US"`},
		{expr: `status != 'draft' && region == 'US'`},
		{expr: `status != draft or region IN ["US"]`},
		{expr: `status != draft AND region ==US`},
		{expr: `status != draft&&region==US`},
		{expr: `status != draft AND region BEGINS_WITH U`},
		{expr: `status != draft AND region equals US`},
		{expr: `views > 5 and status == draft`},
		{expr: `status != "draft" AND(region == "US")`},
		{expr: `status != draft or(region == US)`},
		{expr: `status != "draft" AND NOT (region == "US")`},
		{expr: `status != "draft" AND !(region == "US")`},
		{expr: `status != "draft" AND ANY tags == "x"`},
		{expr: `status != "draft" AND "region" == "US"`},
		{expr: `status != "draft" AND region BEGINSWITH "U"`},
		{expr: `status != draft AND self contains 'U'`},
		{expr: `status != "draft", region == "US"`},
		{expr: `region IN ["US","CA"] `, want: []any{"US", "CA"}},
		{expr: `title == "salt AND pepper == tasty"`, want: "salt AND pepper == tasty"},
		{expr: `title == 'Bob's notes AND score > 1'`, want: "Bob's notes AND score > 1"},
		{expr: `title == Jack and Jill in Paris`, want: "Jack and Jill in Paris"},
		{expr: `title == salt and pepper`, want: "salt and pepper"},
		{expr: `title == say "hi"`, want: `say "hi"`},
		{expr: `title == cats and dogs like milk`, want: "cats and dogs like milk"},
		{expr: `status != "draft" AND region BEGINSWITH[c] "U"`},
		{expr: `name != 'O'Connor', region == 'US'`},
		{expr: `title == Alice and Bob like '90s music`, want: "Alice and Bob like '90s music"},
		{expr: `title == HOME AND AWAY MATCHES`, want: "HOME AND AWAY MATCHES"},
		{expr: `title == "Rome", or "Paris"`, want: `Rome", or "Paris`},
		{expr: `kind == form-data; name="a"; filename="b"`, want: `form-data; name="a"; filename="b"`},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			filter, err := ParseFilter(tc.expr)
			if tc.want == nil {
				if err == nil || !strings.Contains(err.Error(), "one condition") {
					t.Fatalf("ParseFilter() = %+v, %v, want an error asking for one condition", filter, err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(filter.Value, tc.want) {
				t.Fatalf("ParseFilter() = %#v, %v, want value %#v", filter.Value, err, tc.want)
			}
		})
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
