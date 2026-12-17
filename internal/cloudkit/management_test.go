package cloudkit

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

type stubResponse struct {
	status     int
	retryAfter string
	body       string
}

func TestManagementClientRetriesThrottledRequests(t *testing.T) {
	const teams = `{"teams":[{"teamId":"TEAM123","teamName":"Example Team"}]}`
	for _, tc := range []struct {
		name           string
		responses      []stubResponse
		wantWaits      []time.Duration
		wantStatus     int
		wantRetryAfter time.Duration
	}{
		{
			name: "body delay then header delay then success",
			responses: []stubResponse{
				{status: http.StatusTooManyRequests, body: `{"code":429,"message":"throttled","reason":"slow down","retryAfterSeconds":2}`},
				{status: http.StatusServiceUnavailable, retryAfter: "3"},
				{status: http.StatusOK, body: teams},
			},
			wantWaits: []time.Duration{2 * time.Second, 3 * time.Second},
		},
		{
			name: "gives up after the retry budget",
			responses: []stubResponse{
				{status: http.StatusServiceUnavailable},
				{status: http.StatusServiceUnavailable},
				{status: http.StatusServiceUnavailable},
				{status: http.StatusServiceUnavailable},
			},
			wantWaits:  []time.Duration{time.Second, 2 * time.Second, 4 * time.Second},
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:           "does not wait longer than a minute",
			responses:      []stubResponse{{status: http.StatusTooManyRequests, body: `{"code":429,"message":"throttled","reason":"slow down","retryAfterSeconds":3600}`}},
			wantStatus:     http.StatusTooManyRequests,
			wantRetryAfter: time.Hour,
		},
		{
			name:           "reports a header-only wait it does not take",
			responses:      []stubResponse{{status: http.StatusTooManyRequests, retryAfter: "120"}},
			wantStatus:     http.StatusTooManyRequests,
			wantRetryAfter: 2 * time.Minute,
		},
		{
			name:           "fails fast on a header wait too long to represent",
			responses:      []stubResponse{{status: http.StatusTooManyRequests, retryAfter: "9999999999"}},
			wantStatus:     http.StatusTooManyRequests,
			wantRetryAfter: math.MaxInt64,
		},
		{
			name:           "fails fast on a body wait too long to represent",
			responses:      []stubResponse{{status: http.StatusTooManyRequests, body: `{"retryAfterSeconds":9223372037}`}},
			wantStatus:     http.StatusTooManyRequests,
			wantRetryAfter: math.MaxInt64,
		},
		{
			name:       "does not retry other errors",
			responses:  []stubResponse{{status: http.StatusInternalServerError}},
			wantStatus: http.StatusInternalServerError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				if requests == len(tc.responses) {
					t.Fatalf("request %d beyond the %d expected", requests+1, len(tc.responses))
				}
				r := tc.responses[requests]
				requests++
				header := http.Header{}
				if r.retryAfter != "" {
					header.Set("Retry-After", r.retryAfter)
				}
				return &http.Response{StatusCode: r.status, Header: header, Body: io.NopCloser(strings.NewReader(r.body))}, nil
			})
			var waits []time.Duration
			after := func(d time.Duration) <-chan time.Time {
				waits = append(waits, d)
				ch := make(chan time.Time, 1)
				ch <- time.Time{}
				return ch
			}
			raw, err := NewManagementClient("ck-mgmt", transport, after).ListTeams(context.Background())
			if !slices.Equal(waits, tc.wantWaits) {
				t.Fatalf("waits = %v, want %v", waits, tc.wantWaits)
			}
			if requests != len(tc.responses) {
				t.Fatalf("requests = %d, want %d", requests, len(tc.responses))
			}
			if tc.wantStatus == 0 {
				if err != nil || string(raw) != teams {
					t.Fatalf("ListTeams() = %s, %v", raw, err)
				}
				return
			}
			apiErr, ok := errors.AsType[*APIError](err)
			if !ok || apiErr.StatusCode != tc.wantStatus {
				t.Fatalf("err = %v, want HTTP %d", err, tc.wantStatus)
			}
			if got := apiErr.RetryAfterDelay(); got != tc.wantRetryAfter {
				t.Fatalf("RetryAfterDelay() = %v, want %v", got, tc.wantRetryAfter)
			}
		})
	}
}

func TestManagementClientDoesNotRetryWrites(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(*ManagementClient) error
	}{
		{"schema import", func(c *ManagementClient) error {
			return c.ImportSchema(context.Background(), "TEAM123", "iCloud.com.example.app", []byte("DEFINE SCHEMA"))
		}},
		{"development reset", func(c *ManagementClient) error {
			return c.ResetDevelopment(context.Background(), "TEAM123", "iCloud.com.example.app")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				requests++
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{"Retry-After": {"1"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
			})
			after := func(time.Duration) <-chan time.Time {
				t.Fatal("waited to retry a write")
				return nil
			}
			err := tc.call(NewManagementClient("ck-mgmt", transport, after))
			if apiErr, ok := errors.AsType[*APIError](err); !ok || apiErr.StatusCode != http.StatusServiceUnavailable || requests != 1 {
				t.Fatalf("err = %v after %d request(s), want HTTP 503 after 1", err, requests)
			}
		})
	}
}

func TestParseEnvironmentSendsUppercase(t *testing.T) {
	for _, tc := range []struct{ in, want, wantErr string }{
		{in: "development", want: "DEVELOPMENT"},
		{in: "production", want: "PRODUCTION"},
		{in: " Production ", want: "PRODUCTION"},
		{in: "staging", wantErr: "--environment must be development or production"},
	} {
		got, err := ParseEnvironment(tc.in)
		if got != tc.want || (err == nil) != (tc.wantErr == "") || (err != nil && err.Error() != tc.wantErr) {
			t.Errorf("ParseEnvironment(%q) = %q, %v; want %q, %q", tc.in, got, err, tc.want, tc.wantErr)
		}
	}
}
