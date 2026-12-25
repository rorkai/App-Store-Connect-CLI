package asc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

type timeoutTransportError struct{}

func (timeoutTransportError) Error() string { return "transport timeout" }

func (timeoutTransportError) Timeout() bool { return true }

type unexpectedEOFReader struct {
	read bool
}

func (r *unexpectedEOFReader) Read(p []byte) (int, error) {
	if r.read {
		return 0, io.EOF
	}
	r.read = true
	return copy(p, `{"data":`), io.ErrUnexpectedEOF
}

var (
	cachedHTTPTestKeyOnce sync.Once
	cachedHTTPTestKey     *ecdsa.PrivateKey
	cachedHTTPTestKeyErr  error
)

func testHTTPPrivateKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	cachedHTTPTestKeyOnce.Do(func() {
		cachedHTTPTestKey, cachedHTTPTestKeyErr = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	})
	if cachedHTTPTestKeyErr != nil {
		t.Fatalf("GenerateKey() error: %v", cachedHTTPTestKeyErr)
	}
	return cachedHTTPTestKey
}

func newTestClient(t *testing.T, check func(*http.Request), responses ...*http.Response) *Client {
	t.Helper()
	if len(responses) == 0 {
		t.Fatal("expected at least one response")
	}

	var responseIndex atomic.Int32
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if check != nil {
			check(req)
		}
		index := int(responseIndex.Add(1)) - 1
		if index >= len(responses) {
			t.Fatalf("unexpected request %d: %s %s", index+1, req.Method, req.URL.String())
		}
		return responses[index], nil
	})

	return &Client{
		httpClient: &http.Client{Transport: transport},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: testHTTPPrivateKey(t),
	}
}

func newTestServerClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	key := testHTTPPrivateKey(t)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse test server URL: %v", err)
	}
	serverClient := server.Client()
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		forwarded := req.Clone(req.Context())
		forwarded.URL.Scheme = serverURL.Scheme
		forwarded.URL.Host = serverURL.Host
		return serverClient.Transport.RoundTrip(forwarded)
	})
	return &Client{
		httpClient: &http.Client{Transport: transport},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func assertAuthorized(t *testing.T, req *http.Request) {
	t.Helper()

	auth := req.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		t.Fatalf("expected Authorization bearer token, got %q", auth)
	}
}

func TestGetApps_RateLimitedIncludesRetryAfter(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")

	response := jsonResponse(http.StatusTooManyRequests, `{"errors":[{"title":"Rate limit","detail":"Too many requests"}]}`)
	response.Header.Set("Retry-After", "120")
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		assertAuthorized(t, req)
	}, response)

	_, err := client.GetApps(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !IsRetryable(err) {
		t.Fatalf("expected retryable error, got %v", err)
	}
	if got := GetRetryAfter(err); got != 2*time.Minute {
		t.Fatalf("expected retry-after 2m, got %s", got)
	}
}

func TestRateLimitedRequestNamesMaxRetriesOnlyForWaitsAscTakes(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_MAX_DELAY", "10s")

	for _, test := range []struct {
		name       string
		method     string
		cooldown   time.Duration
		retryAfter string
		timeLimit  time.Duration
		advice     bool
	}{
		{name: "retries used up", method: http.MethodGet, retryAfter: "10", timeLimit: time.Hour, advice: true},
		{name: "wait above the cap", method: http.MethodGet, retryAfter: "11", timeLimit: time.Hour},
		{name: "wait longer than the time left", method: http.MethodGet, retryAfter: "10", timeLimit: 9 * time.Second},
		// A write gets a new time limit once a cooldown ends, but a retry has to
		// fit the original one.
		{name: "write after a cooldown", method: http.MethodDelete, cooldown: 8 * time.Second, retryAfter: "10", timeLimit: 15 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				responses := make([]*http.Response, 2)
				for i := range responses {
					responses[i] = jsonResponse(http.StatusTooManyRequests, `{"errors":[{"title":"Rate limit","detail":"Too many requests"}]}`)
					responses[i].Header.Set("Retry-After", test.retryAfter)
				}
				client := newTestClient(t, nil, responses...)
				client.recordRateLimitCooldown(test.cooldown)
				ctx, cancel := context.WithTimeout(t.Context(), test.timeLimit)
				defer cancel()

				_, err := client.do(ctx, test.method, "/v1/appPreviews/P1", nil)
				if err == nil || !strings.Contains(err.Error(), "wait at least that long before retrying") {
					t.Fatalf("error = %v, want the requested wait", err)
				}
				if got := strings.Contains(err.Error(), "raise ASC_MAX_RETRIES"); got != test.advice {
					t.Fatalf("names ASC_MAX_RETRIES = %t, want %t: %v", got, test.advice, err)
				}
			})
		})
	}
}

func TestGetApps_RateLimitedReportsExhaustedHourlyLimit(t *testing.T) {
	const hourlyHint = "hourly request limit of 3500 is used up; every asc process using this API key shares it, so stop parallel asc calls and wait before retrying, as requests free up over the next hour"
	const shortTermHint = "wait before retrying, or raise ASC_MAX_RETRIES or ASC_BASE_DELAY so asc backs off longer; --retry-log shows each retry"
	tests := []struct {
		name      string
		rateLimit string
		wantHint  string
		avoidHint string
		stream    bool
		attempts  int
	}{
		{name: "no requests remaining", rateLimit: "user-hour-lim:3500;user-hour-rem:0;", wantHint: hourlyHint, avoidHint: shortTermHint, attempts: 1},
		{name: "requests remaining", rateLimit: "user-hour-lim:3500;user-hour-rem:500;", wantHint: shortTermHint, avoidHint: hourlyHint, attempts: 2},
		{name: "header absent", wantHint: shortTermHint, avoidHint: hourlyHint, attempts: 2},
		{name: "streamed report no requests remaining", rateLimit: "user-hour-lim:3500;user-hour-rem:0;", wantHint: hourlyHint, avoidHint: shortTermHint, stream: true, attempts: 1},
		{name: "streamed report header absent", wantHint: shortTermHint, avoidHint: hourlyHint, stream: true, attempts: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setFastRetryEnv(t, "1")
			responses := make([]*http.Response, tt.attempts)
			for i := range responses {
				responses[i] = jsonResponse(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"The request rate limit has been reached."}]}`)
				if tt.rateLimit != "" {
					responses[i].Header.Set("X-Rate-Limit", tt.rateLimit)
				}
			}
			var attempts atomic.Int32
			client := newTestClient(t, func(*http.Request) { attempts.Add(1) }, responses...)

			var err error
			if tt.stream {
				_, err = client.doStream(context.Background(), "https://api.appstoreconnect.apple.com/v1/salesReports", "application/a-gzip")
			} else {
				_, err = client.GetApps(context.Background())
			}
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.wantHint) {
				t.Fatalf("expected hint %q, got: %v", tt.wantHint, err)
			}
			if strings.Contains(err.Error(), tt.avoidHint) {
				t.Fatalf("unexpected hint %q in: %v", tt.avoidHint, err)
			}
			if got := int(attempts.Load()); got != tt.attempts {
				t.Fatalf("attempts = %d, want %d", got, tt.attempts)
			}
		})
	}
}

func TestGetApps_RetryExhaustedExposesHTTPStatus(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	body := `{"errors":[{"code":"UNEXPECTED_ERROR","title":"Service Unavailable","detail":"try again later"}]}`
	client := newTestClient(
		t, nil,
		jsonResponse(http.StatusServiceUnavailable, body),
		jsonResponse(http.StatusServiceUnavailable, body),
	)

	_, err := client.GetApps(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !IsRetryable(err) {
		t.Fatalf("expected retryable error, got %v", err)
	}
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok {
		t.Fatalf("expected *APIError in chain after retries exhausted, got %v", err)
	}
	if apiErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected status %d, got %d", http.StatusServiceUnavailable, apiErr.StatusCode)
	}
	var statusErr interface{ HTTPStatusCode() int }
	if !errors.As(err, &statusErr) || statusErr.HTTPStatusCode() != http.StatusServiceUnavailable {
		t.Fatalf("expected HTTPStatusCode() to report %d, got %v", http.StatusServiceUnavailable, err)
	}
}

func TestClientDo_ConflictStatusMatchesSentinelAndPreservesDetails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/apps" {
			t.Fatalf("expected path /v1/apps, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{
			"errors": [{
				"status": "409",
				"code": "STATE_ERROR.ENTITY_STATE_INVALID",
				"title": "The resource is not in a valid state",
				"detail": "Resolve the conflicting state before retrying."
			}]
		}`)
	}))
	t.Cleanup(server.Close)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	client := &Client{
		httpClient: server.Client(),
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}

	_, err = client.do(context.Background(), http.MethodPost, server.URL+"/v1/apps", nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}

	apiErr, ok := errors.AsType[*APIError](err)
	if !ok {
		t.Fatalf("expected *APIError, got %T", err)
	}
	if apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("expected status %d, got %d", http.StatusConflict, apiErr.StatusCode)
	}
	if apiErr.Code != "STATE_ERROR.ENTITY_STATE_INVALID" {
		t.Fatalf("expected structured code to be preserved, got %q", apiErr.Code)
	}
	if apiErr.Title != "The resource is not in a valid state" {
		t.Fatalf("expected structured title to be preserved, got %q", apiErr.Title)
	}
	if apiErr.Detail != "Resolve the conflicting state before retrying." {
		t.Fatalf("expected structured detail to be preserved, got %q", apiErr.Detail)
	}
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected HTTP 409 to match ErrConflict, got %v", err)
	}
}

func TestBuildRetryableError_CarriesStatusWithoutBody(t *testing.T) {
	err := buildRetryableError(http.StatusServiceUnavailable, 0, nil)

	if got, want := err.Error(), "App Store Connect service unavailable (status 503)"; got != want {
		t.Fatalf("unexpected message: got %q, want %q", got, want)
	}
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok {
		t.Fatalf("expected *APIError in chain, got %v", err)
	}
	if apiErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected status %d, got %d", http.StatusServiceUnavailable, apiErr.StatusCode)
	}
}

func TestGetApps_RetriesTransientServerErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
	}{
		{name: "request timeout", status: http.StatusRequestTimeout},
		{name: "internal server error", status: http.StatusInternalServerError},
		{name: "bad gateway", status: http.StatusBadGateway},
		{name: "gateway timeout", status: http.StatusGatewayTimeout},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ASC_MAX_RETRIES", "1")
			t.Setenv("ASC_BASE_DELAY", "1ms")
			t.Setenv("ASC_MAX_DELAY", "1ms")
			resetConfigCacheForTest()
			t.Cleanup(resetConfigCacheForTest)

			attempts := 0
			client := newTestClient(
				t, func(req *http.Request) {
					attempts++
					if req.Method != http.MethodGet {
						t.Fatalf("expected GET, got %s", req.Method)
					}
				},
				jsonResponse(tt.status, `{"errors":[{"code":"UNEXPECTED_ERROR","detail":"temporary"}]}`),
				jsonResponse(http.StatusOK, `{"data":[]}`),
			)

			if _, err := client.GetApps(context.Background()); err != nil {
				t.Fatalf("GetApps() error: %v", err)
			}
			if attempts != 2 {
				t.Fatalf("expected 2 attempts, got %d", attempts)
			}
		})
	}
}

func TestGetApps_RetriesTransportTimeout(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	attempts := 0
	client := &Client{
		httpClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts++
			if attempts == 1 {
				return nil, timeoutTransportError{}
			}
			return jsonResponse(http.StatusOK, `{"data":[]}`), nil
		})},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}

	if _, err := client.GetApps(context.Background()); err != nil {
		t.Fatalf("GetApps() error: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts)
	}
}

func TestGetApps_RetriesTruncatedSuccessBody(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	attempts := 0
	client := newTestClient(
		t, func(req *http.Request) {
			attempts++
			if req.Method != http.MethodGet {
				t.Fatalf("expected GET, got %s", req.Method)
			}
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(&unexpectedEOFReader{}),
		},
		jsonResponse(http.StatusOK, `{"data":[]}`),
	)

	if _, err := client.GetApps(context.Background()); err != nil {
		t.Fatalf("GetApps() error: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts)
	}
}

func TestGetApps_DoesNotRetryDeadlineExceeded(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	attempts := 0
	client := &Client{
		httpClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts++
			return nil, context.DeadlineExceeded
		})},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}

	_, err = client.GetApps(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context deadline exceeded, got %v", err)
	}
	if attempts != 1 {
		t.Fatalf("expected 1 attempt, got %d", attempts)
	}
}

func TestIsNotFoundAndUnauthorized(t *testing.T) {
	if !IsNotFound(&APIError{Code: "NOT_FOUND", Title: "The specified resource does not exist"}) {
		t.Fatal("expected IsNotFound to return true for NOT_FOUND code")
	}
	if !IsNotFound(&APIError{Code: "SOME_OTHER_CODE", StatusCode: 404}) {
		t.Fatal("expected IsNotFound to return true for HTTP 404 status")
	}
	if IsNotFound(fmt.Errorf("something else")) {
		t.Fatal("expected IsNotFound to return false")
	}
	if !IsUnauthorized(&APIError{Code: "UNAUTHORIZED", Title: "Unauthorized"}) {
		t.Fatal("expected IsUnauthorized to return true")
	}
	if IsUnauthorized(fmt.Errorf("something else")) {
		t.Fatal("expected IsUnauthorized to return false")
	}
}

func TestClientLimitsConcurrentMutatingRequests(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	release := make(chan struct{})
	started := make(chan struct{}, 2)
	var active atomic.Int32
	var maxActive atomic.Int32

	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				current := active.Add(1)
				for {
					existing := maxActive.Load()
					if current <= existing || maxActive.CompareAndSwap(existing, current) {
						break
					}
				}
				started <- struct{}{}
				<-release
				active.Add(-1)
				return jsonResponse(http.StatusCreated, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`), nil
			}),
		},
		keyID:                  "KEY123",
		issuerID:               "ISS456",
		privateKey:             key,
		mutatingRequestLimiter: make(chan struct{}, 1),
	}

	errCh := make(chan error, 2)
	go func() {
		_, err := client.CreateSubscriptionAvailability(context.Background(), "sub-1", []string{"USA"}, SubscriptionAvailabilityAttributes{})
		errCh <- err
	}()
	<-started

	go func() {
		_, err := client.CreateSubscriptionAvailability(context.Background(), "sub-2", []string{"CAN"}, SubscriptionAvailabilityAttributes{})
		errCh <- err
	}()

	select {
	case <-started:
		t.Fatal("expected second mutating request to wait for limiter")
	case <-time.After(20 * time.Millisecond):
	}

	close(release)

	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("CreateSubscriptionAvailability() error: %v", err)
		}
	}

	if maxActive.Load() != 1 {
		t.Fatalf("expected at most 1 concurrent mutating request, got %d", maxActive.Load())
	}
}

// fixedDeadlineContext reports a deadline without arming a timer, so a test can
// check deadline arithmetic without racing the wall clock. It never expires on
// its own. read is closed the first time a caller asks for the deadline.
type fixedDeadlineContext struct {
	context.Context
	deadline time.Time
	read     chan struct{}
	readOnce sync.Once
}

func newFixedDeadlineContext(deadline time.Time) *fixedDeadlineContext {
	return &fixedDeadlineContext{
		Context:  context.Background(),
		deadline: deadline,
		read:     make(chan struct{}),
	}
}

func (c *fixedDeadlineContext) Deadline() (time.Time, bool) {
	c.readOnce.Do(func() { close(c.read) })
	return c.deadline, true
}

func TestClientRenewsMutatingRequestTimeoutAfterLimiterWait(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	release := make(chan struct{})
	started := make(chan struct{}, 2)
	var requests atomic.Int32
	derivedDeadlineCh := make(chan time.Time, 1)

	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				assertAuthorized(t, req)

				attempt := requests.Add(1)
				started <- struct{}{}
				if attempt == 1 {
					<-release
				} else {
					// A zero time reports a missing deadline to the test goroutine.
					deadline, _ := req.Context().Deadline()
					derivedDeadlineCh <- deadline
				}

				return jsonResponse(http.StatusCreated, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`), nil
			}),
		},
		keyID:                  "KEY123",
		issuerID:               "ISS456",
		privateKey:             key,
		mutatingRequestLimiter: make(chan struct{}, 1),
	}

	errCh := make(chan error, 2)
	go func() {
		_, err := client.CreateSubscriptionAvailability(context.Background(), "sub-1", []string{"USA"}, SubscriptionAvailabilityAttributes{})
		errCh <- err
	}()
	<-started

	// The queued request's deadline is fixed data rather than a timer, so a
	// stalled host cannot expire it while the request waits for the slot.
	parent := newFixedDeadlineContext(time.Now().Add(time.Minute))
	go func() {
		_, err := client.CreateSubscriptionAvailability(parent, "sub-2", []string{"CAN"}, SubscriptionAvailabilityAttributes{})
		errCh <- err
	}()

	// The client sizes the queued request's budget from the parent deadline
	// before it waits for the slot the first request still holds.
	select {
	case <-parent.read:
	case <-time.After(30 * time.Second):
		t.Fatal("queued mutating request never read its parent deadline")
	}
	close(release)

	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("CreateSubscriptionAvailability() error: %v", err)
		}
	}

	derivedDeadline := <-derivedDeadlineCh
	if derivedDeadline.IsZero() {
		t.Fatal("expected queued mutating request to have a timeout")
	}
	if !derivedDeadline.After(parent.deadline) {
		t.Fatalf(
			"expected queued request to receive a refreshed timeout deadline after %s, got %s",
			parent.deadline.Format(time.RFC3339Nano),
			derivedDeadline.Format(time.RFC3339Nano),
		)
	}

	if requests.Load() != 2 {
		t.Fatalf("expected 2 mutating requests to reach transport, got %d", requests.Load())
	}
}

func TestClientCancelsMutatingRequestWhileWaitingForLimiter(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	release := make(chan struct{})
	started := make(chan struct{}, 2)
	var requests atomic.Int32

	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				assertAuthorized(t, req)

				attempt := requests.Add(1)
				started <- struct{}{}
				if attempt == 1 {
					<-release
				}

				return jsonResponse(http.StatusCreated, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`), nil
			}),
		},
		keyID:                  "KEY123",
		issuerID:               "ISS456",
		privateKey:             key,
		mutatingRequestLimiter: make(chan struct{}, 1),
	}

	errCh := make(chan error, 2)
	go func() {
		_, err := client.CreateSubscriptionAvailability(context.Background(), "sub-1", []string{"USA"}, SubscriptionAvailabilityAttributes{})
		errCh <- err
	}()
	<-started

	requestCtx, cancel := context.WithCancel(context.Background())
	go func() {
		_, err := client.CreateSubscriptionAvailability(requestCtx, "sub-2", []string{"CAN"}, SubscriptionAvailabilityAttributes{})
		errCh <- err
	}()

	select {
	case <-started:
		t.Fatal("expected second mutating request to wait for limiter")
	case <-time.After(20 * time.Millisecond):
	}

	cancel()

	err = <-errCh
	if err == nil {
		t.Fatal("expected canceled mutating request to fail while waiting for limiter")
	}
	if !strings.Contains(err.Error(), "wait for mutating request slot: context canceled") {
		t.Fatalf("expected limiter wait cancellation error, got %v", err)
	}

	close(release)

	if err := <-errCh; err != nil {
		t.Fatalf("CreateSubscriptionAvailability() error: %v", err)
	}

	if requests.Load() != 1 {
		t.Fatalf("expected only the first mutating request to reach transport, got %d", requests.Load())
	}
}

func TestClientDeadlineExpiresWhileWaitingForLimiter(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	release := make(chan struct{})
	started := make(chan struct{}, 2)
	var requests atomic.Int32

	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				assertAuthorized(t, req)

				attempt := requests.Add(1)
				started <- struct{}{}
				if attempt == 1 {
					<-release
				}

				return jsonResponse(http.StatusCreated, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`), nil
			}),
		},
		keyID:                  "KEY123",
		issuerID:               "ISS456",
		privateKey:             key,
		mutatingRequestLimiter: make(chan struct{}, 1),
	}

	errCh := make(chan error, 2)
	go func() {
		_, err := client.CreateSubscriptionAvailability(context.Background(), "sub-1", []string{"USA"}, SubscriptionAvailabilityAttributes{})
		errCh <- err
	}()
	<-started

	go func() {
		requestCtx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()

		_, err := client.CreateSubscriptionAvailability(requestCtx, "sub-2", []string{"CAN"}, SubscriptionAvailabilityAttributes{})
		errCh <- err
	}()

	select {
	case <-started:
		t.Fatal("expected second mutating request to wait for limiter")
	case <-time.After(20 * time.Millisecond):
	}

	err = <-errCh
	if err == nil {
		t.Fatal("expected queued mutating request to fail when deadline expires")
	}
	if !strings.Contains(err.Error(), "wait for mutating request slot: context deadline exceeded") {
		t.Fatalf("expected limiter wait deadline error, got %v", err)
	}

	close(release)

	if err := <-errCh; err != nil {
		t.Fatalf("CreateSubscriptionAvailability() error: %v", err)
	}

	if requests.Load() != 1 {
		t.Fatalf("expected only the first mutating request to reach transport, got %d", requests.Load())
	}
}

func TestValidateAPIPath_AcceptsValidPaths(t *testing.T) {
	valid := []string{
		"",
		"/v1/apps",
		"/v1/apps/123456789",
		"/v1/apps/123456789/builds",
		"/v1/apps/123456789?filter[bundleId]=com.example",
		"/v2/inAppPurchases/iap-id-123/pricePoints",
		"/v1/betaGroups/BG-abc-def/betaTesters",
		"https://api.appstoreconnect.apple.com/v1/apps?cursor=abc",
		"http://localhost:8080/test",
	}
	for _, path := range valid {
		if err := validateAPIPath(path); err != nil {
			t.Errorf("validateAPIPath(%q) = %v, want nil", path, err)
		}
	}
}

func TestValidateAPIPath_RejectsControlCharacters(t *testing.T) {
	cases := []string{
		"/v1/apps/\x00bad",
		"/v1/apps/\x1fbad",
		"/v1/apps/bad\x7f",
		"/v1/apps/\tbad",
		"/v1/apps/\nbad",
	}
	for _, path := range cases {
		if err := validateAPIPath(path); err == nil {
			t.Errorf("validateAPIPath(%q) = nil, want error for control character", path)
		}
	}
}

func TestValidateAPIPath_RejectsPercentEncoding(t *testing.T) {
	cases := []string{
		"/v1/apps/%2e%2e/builds",
		"/v1/apps/id%3Ffields%3Dname",
		"/v1/apps/100%25done",
	}
	for _, path := range cases {
		if err := validateAPIPath(path); err == nil {
			t.Errorf("validateAPIPath(%q) = nil, want error for %%", path)
		}
	}
}

func TestValidateAPIPath_RejectsFragment(t *testing.T) {
	if err := validateAPIPath("/v1/apps/id#fragment"); err == nil {
		t.Error("validateAPIPath with # = nil, want error")
	}
}

func TestValidateAPIPath_RejectsBackslash(t *testing.T) {
	if err := validateAPIPath("/v1/apps\\builds"); err == nil {
		t.Error("validateAPIPath with \\ = nil, want error")
	}
}

func TestValidateAPIPath_RejectsPathTraversal(t *testing.T) {
	cases := []string{
		"/v1/apps/../secrets",
		"/v1/../v1/apps",
		"/v1/apps/id/../../other",
	}
	for _, path := range cases {
		if err := validateAPIPath(path); err == nil {
			t.Errorf("validateAPIPath(%q) = nil, want error for traversal", path)
		}
	}
}

func TestValidateAPIPath_RejectsEmptySegments(t *testing.T) {
	cases := []string{
		"/v1//apps",
		"/v1/apps//builds",
		"/v1/apps/id//relationships/build",
	}
	for _, path := range cases {
		if err := validateAPIPath(path); err == nil {
			t.Errorf("validateAPIPath(%q) = nil, want error for empty segment", path)
		}
	}
}

func TestValidateAPIPath_RejectsEmbeddedQueryInID(t *testing.T) {
	path := "/v1/apps/fileId?fields=name"
	if err := validateAPIPath(path); err != nil {
		t.Errorf("validateAPIPath(%q) = %v; query string after path is allowed (callers append queries)", path, err)
	}
}

func TestValidateAPIPath_SkipsFullURLs(t *testing.T) {
	urls := []string{
		"https://api.appstoreconnect.apple.com/v1/apps?cursor=abc%3D",
		"http://localhost:8080/test?q=%25",
	}
	for _, u := range urls {
		if err := validateAPIPath(u); err != nil {
			t.Errorf("validateAPIPath(%q) = %v, want nil (full URLs are skipped)", u, err)
		}
	}
}

func TestNewRequest_RejectsUnsafePath(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[]}`)
	client := newTestClient(t, nil, response)

	cases := []string{
		"/v1/apps/\x00injected",
		"/v1/apps/%2e%2e/builds",
		"/v1/apps/../secrets",
		"/v1/apps//builds",
		"/v1/apps/id#fragment",
		"/v1/apps\\builds",
		".attacker.example/v1/apps",
		"@attacker.example/v1/apps",
		":443@attacker.example/v1/apps",
		"//attacker.example/v1/apps",
		"https://user@api.appstoreconnect.apple.com/v1/apps",
	}
	for _, path := range cases {
		_, _, err := client.newRequest(context.Background(), "GET", path, nil)
		if err == nil {
			t.Errorf("newRequest(%q) = nil, want error", path)
		}
	}
}

func TestNewRequest_AcceptsSafePath(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[]}`)
	client := newTestClient(t, nil, response)

	paths := []string{
		"/v1/apps/123456789",
		"/v1/apps/123456789?filter[bundleId]=com.example",
		"https://api.appstoreconnect.apple.com/v1/apps?cursor=abc",
	}
	for _, path := range paths {
		req, _, err := client.newRequest(context.Background(), "GET", path, nil)
		if err != nil {
			t.Errorf("newRequest(%q) error: %v", path, err)
		}
		if req == nil {
			t.Errorf("newRequest(%q) returned nil request", path)
		}
	}
}

func TestRejectedRequestIsKeptOnTheAPIError(t *testing.T) {
	for _, status := range []int{http.StatusUnprocessableEntity, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			client := newTestClient(t, nil, jsonResponse(http.StatusOK, "{}"))
			client.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				response := jsonResponse(status, `{"errors":[{"code":"ENTITY_ERROR.RELATIONSHIP.INVALID","detail":"detail text"}]}`)
				response.Request = req
				return response, nil
			})}

			_, err := client.do(context.Background(), http.MethodPost, "/v1/builds/BUILD-ID/relationships/betaGroups", strings.NewReader("{}"))
			apiErr, ok := errors.AsType[*APIError](err)
			if !ok {
				t.Fatalf("error = %v, want *APIError", err)
			}
			method, path := apiErr.RejectedRequest()
			if method != http.MethodPost || path != "/v1/builds/BUILD-ID/relationships/betaGroups" {
				t.Fatalf("RejectedRequest() = %q %q", method, path)
			}
			if strings.Contains(err.Error(), "BUILD-ID") {
				t.Fatalf("error text carries the request path: %v", err)
			}
		})
	}
}

func TestRejectedRequestNamesTheRequestSentBeforeRedirects(t *testing.T) {
	const sentPath = "/v1/builds/BUILD-ID/relationships/betaGroups"
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == sentPath {
					http.Redirect(w, r, "/v1/elsewhere", status)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = io.WriteString(w, `{"errors":[{"code":"ENTITY_ERROR.RELATIONSHIP.INVALID","detail":"detail text"}]}`)
			}))
			defer server.Close()
			client := newTestClient(t, nil, jsonResponse(http.StatusOK, "{}"))
			client.httpClient = server.Client()

			_, err := client.do(context.Background(), http.MethodPost, server.URL+sentPath, strings.NewReader("{}"))
			apiErr, ok := errors.AsType[*APIError](err)
			if !ok {
				t.Fatalf("error = %v, want *APIError", err)
			}
			if method, path := apiErr.RejectedRequest(); method != http.MethodPost || path != sentPath {
				t.Fatalf("RejectedRequest() = %q %q, want %q %q", method, path, http.MethodPost, sentPath)
			}
		})
	}
}

func TestValidateNextURL(t *testing.T) {
	valid := []string{
		"",
		"/v1/apps?cursor=abc",
		"https://api.appstoreconnect.apple.com/v1/apps?cursor=abc",
	}
	for _, nextURL := range valid {
		if err := validateNextURL(nextURL); err != nil {
			t.Errorf("validateNextURL(%q) = %v, want nil", nextURL, err)
		}
	}

	invalid := []string{
		".attacker.example/v1/apps",
		"@attacker.example/v1/apps",
		":443@attacker.example/v1/apps",
		"v1/apps",
		"//attacker.example/v1/apps",
		"https://user@api.appstoreconnect.apple.com/v1/apps",
		"https://api.appstoreconnect.apple.com/v1/apps#frag",
		"http://api.appstoreconnect.apple.com/v1/apps",
		"https://attacker.example/v1/apps",
	}
	for _, nextURL := range invalid {
		if err := validateNextURL(nextURL); err == nil {
			t.Errorf("validateNextURL(%q) = nil, want error", nextURL)
		}
	}
}

func TestSanitizeErrorBodyStripsSequencesAndRespectsUTF8(t *testing.T) {
	raw := []byte("\x1b]0;pwn\x07\U000E0001" + strings.Repeat("é", 120))
	got := sanitizeErrorBody(raw)
	for _, forbidden := range []string{"\x1b", "\x07", "\U000E0001"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("sanitizeErrorBody left %q in %q", forbidden, got)
		}
	}
	if len(got) > 200 {
		t.Fatalf("sanitizeErrorBody length = %d, want <= 200 bytes", len(got))
	}
	if !strings.HasPrefix(got, "]0;pwné") {
		t.Fatalf("unexpected prefix: %q", got)
	}
	for _, r := range got {
		if r == '\ufffd' {
			t.Fatalf("sanitizeErrorBody split a valid UTF-8 rune: %q", got)
		}
	}
}
