package asc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ratebudget"
)

func TestNewClientFromBearerTokenSendsTheTokenAsIs(t *testing.T) {
	token, err := GenerateJWT("KEY123", "ISS456", testJWTPrivateKey(t))
	if err != nil {
		t.Fatalf("GenerateJWT() error: %v", err)
	}

	client, err := NewClientFromBearerToken(context.Background(), " "+token+"\n", nil, 0)
	if err != nil {
		t.Fatalf("NewClientFromBearerToken() error: %v", err)
	}
	req, _, err := client.newRequest(context.Background(), http.MethodGet, "/v1/apps", nil)
	if err != nil {
		t.Fatalf("newRequest() error: %v", err)
	}

	if got := req.Header.Get("Authorization"); got != "Bearer "+token {
		t.Fatalf("Authorization = %q, want the given token", got)
	}
}

func TestNewClientFromBearerTokenRejectsExpiredAndMalformedTokens(t *testing.T) {
	if _, err := NewClientFromBearerToken(context.Background(), "not-a-jwt", nil, 0); err == nil {
		t.Fatal("NewClientFromBearerToken(not-a-jwt) error = nil, want invalid bearer token")
	}

	client, err := NewClientFromBearerToken(context.Background(), mustGenerateJWT(t), nil, 0)
	if err != nil {
		t.Fatalf("NewClientFromBearerToken() error: %v", err)
	}
	if _, err := client.bearer.current(context.Background(), time.Now().Add(tokenLifetime+time.Second)); !errors.Is(err, ErrBearerTokenExpired) {
		t.Fatalf("current() after expiry error = %v, want ErrBearerTokenExpired", err)
	}
}

func TestRenewableBearerTokenRenewsOnceBeforeExpiry(t *testing.T) {
	key := testJWTPrivateKey(t)
	first, err := GenerateJWT("KEY123", "ISS456", key)
	if err != nil {
		t.Fatalf("GenerateJWT() error: %v", err)
	}
	second := signedTestJWT(t, time.Now().Add(2*tokenLifetime))
	var renewals atomic.Int32
	client, err := NewClientFromBearerToken(context.Background(), first, func(context.Context) (string, error) {
		renewals.Add(1)
		return second, nil
	}, 0)
	if err != nil {
		t.Fatalf("NewClientFromBearerToken() error: %v", err)
	}

	if token, err := client.bearer.current(context.Background(), time.Now()); err != nil || token != first {
		t.Fatalf("current() = %q, %v; want the initial token without renewing", token, err)
	}
	nearExpiry := time.Now().Add(tokenLifetime - bearerRenewSkew/2)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if token, err := client.bearer.current(context.Background(), nearExpiry); err != nil || token != second {
				t.Errorf("current() near expiry = %q, %v; want the renewed token", token, err)
			}
		})
	}
	wg.Wait()
	if got := renewals.Load(); got != 1 {
		t.Fatalf("renewals = %d, want 1 shared by concurrent requests", got)
	}
}

func TestRenewableBearerTokenReportsRenewalFailures(t *testing.T) {
	tests := []struct {
		name  string
		renew BearerTokenRenewer
	}{
		{"renewer fails", func(context.Context) (string, error) { return "", errors.New("helper exited with status 1") }},
		{"renewer prints an expired token", func(context.Context) (string, error) { return signedTestJWT(t, time.Now().Add(-time.Minute)), nil }},
		{"renewer prints a token inside the renewal window", func(context.Context) (string, error) { return signedTestJWT(t, time.Now().Add(bearerRenewSkew/2)), nil }},
		{"renewer prints no JWT", func(context.Context) (string, error) { return "not-a-jwt", nil }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewClientFromBearerToken(context.Background(), "", test.renew, 0)
			if !errors.Is(err, ErrBearerTokenRenewal) {
				t.Fatalf("NewClientFromBearerToken() error = %v, want ErrBearerTokenRenewal", err)
			}
		})
	}
}

// Ctrl-C during a renewal is an interruption, not an authentication failure.
func TestRenewableBearerTokenReportsInterruptionAsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewClientFromBearerToken(ctx, "", func(ctx context.Context) (string, error) {
		return "", fmt.Errorf("token command interrupted: %w", ctx.Err())
	}, 0)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrBearerTokenRenewal) {
		t.Fatalf("NewClientFromBearerToken() error = %v, want context.Canceled without ErrBearerTokenRenewal", err)
	}
}

// A request whose context ends while another request renews the token must
// return instead of waiting for that renewal.
func TestRenewableBearerTokenWaitHonorsCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	source := newBearerTokenSource(func(context.Context) (string, error) {
		close(started)
		<-release
		return signedTestJWT(t, time.Now().Add(2*tokenLifetime)), nil
	})
	renewed := make(chan error, 1)
	go func() {
		_, err := source.current(context.Background(), time.Now())
		renewed <- err
	}()
	<-started

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := source.current(ctx, time.Now()); !errors.Is(err, context.Canceled) {
		t.Fatalf("current() while another renewal runs = %v, want context.Canceled", err)
	}
	close(release)
	if err := <-renewed; err != nil {
		t.Fatalf("first renewal error = %v", err)
	}
}

// A slow token command can return a token that was valid when the renewal
// started but expired by the time it finished.
func TestRenewableBearerTokenRejectsATokenThatExpiredWhileRenewing(t *testing.T) {
	source := newBearerTokenSource(func(context.Context) (string, error) {
		return signedTestJWT(t, time.Now().Add(-time.Minute)), nil
	})
	renewalStarted := time.Now().Add(-2 * time.Minute)
	if token, err := source.current(context.Background(), renewalStarted); !errors.Is(err, ErrBearerTokenRenewal) {
		t.Fatalf("current() = %q, %v; want ErrBearerTokenRenewal for a token that expired during renewal", token, err)
	}
}

func TestBearerTokenClientRefusesNotarization(t *testing.T) {
	client, err := NewClientFromBearerToken(context.Background(), mustGenerateJWT(t), nil, 0)
	if err != nil {
		t.Fatalf("NewClientFromBearerToken() error: %v", err)
	}

	if _, err := client.newNotaryRequest(context.Background(), http.MethodGet, "/notary/v2/submissions", nil); !errors.Is(err, ErrNotaryNeedsPrivateKey) {
		t.Fatalf("newNotaryRequest() error = %v, want ErrNotaryNeedsPrivateKey", err)
	}
}

func TestBearerClientRenewalRotatesRateLimitKeyID(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", t.TempDir())
	t.Cleanup(ratebudget.SetDirForTest(t.TempDir()))

	first := signedTestJWTWithKeyID(t, "KEY1", time.Now().Add(2*tokenLifetime))
	second := signedTestJWTWithKeyID(t, "KEY2", time.Now().Add(2*tokenLifetime))

	var renewals atomic.Int32
	client, err := NewClientFromBearerToken(context.Background(), first, func(context.Context) (string, error) {
		renewals.Add(1)
		return second, nil
	}, 0)
	if err != nil {
		t.Fatalf("NewClientFromBearerToken() error: %v", err)
	}

	var calls atomic.Int32
	attachBearerTestServer(t, client, func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch call {
		case 1:
			if got := r.Header.Get("Authorization"); got != "Bearer "+first {
				t.Errorf("first Authorization = %q, want Bearer %q", got, first)
			}
			w.Header().Set("X-Rate-Limit", "user-hour-lim:3600;user-hour-rem:3599;")
		case 2:
			if got := r.Header.Get("Authorization"); got != "Bearer "+second {
				t.Errorf("second Authorization = %q, want Bearer %q", got, second)
			}
			w.Header().Set("X-Rate-Limit", "user-hour-lim:3600;user-hour-rem:3500;")
		default:
			t.Errorf("unexpected request %d", call)
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	})

	if _, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil); err != nil {
		t.Fatalf("first client.do() error: %v", err)
	}

	// Simulate the initial token entering the renewal skew window before the second request.
	client.bearer.lock <- struct{}{}
	client.bearer.expiresAt = time.Now().Add(bearerRenewSkew / 2)
	<-client.bearer.lock

	if _, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil); err != nil {
		t.Fatalf("second client.do() error: %v", err)
	}
	if got := renewals.Load(); got != 1 {
		t.Fatalf("renewals = %d, want 1", got)
	}
	assertRateBudgetEntries(t, map[string]int{"KEY1": 3599, "KEY2": 3500})
}

func TestBearerClientConcurrentRenewalKeepsSentTokenKeyIDForRateLimit(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", t.TempDir())
	t.Cleanup(ratebudget.SetDirForTest(t.TempDir()))

	first := signedTestJWTWithKeyID(t, "KEY1", time.Now().Add(2*tokenLifetime))
	second := signedTestJWTWithKeyID(t, "KEY2", time.Now().Add(2*tokenLifetime))

	client, err := NewClientFromBearerToken(context.Background(), first, func(context.Context) (string, error) {
		return second, nil
	}, 0)
	if err != nil {
		t.Fatalf("NewClientFromBearerToken() error: %v", err)
	}

	req1Started := make(chan struct{})
	releaseReq1 := make(chan struct{})
	attachBearerTestServer(t, client, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Header.Get("Authorization") {
		case "Bearer " + first:
			close(req1Started)
			<-releaseReq1
			w.Header().Set("X-Rate-Limit", "user-hour-lim:3600;user-hour-rem:3599;")
		case "Bearer " + second:
			w.Header().Set("X-Rate-Limit", "user-hour-lim:3600;user-hour-rem:3500;")
		default:
			t.Errorf("unexpected Authorization header %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	})

	req1Err := make(chan error, 1)
	go func() {
		_, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil)
		req1Err <- err
	}()
	<-req1Started

	client.bearer.lock <- struct{}{}
	client.bearer.expiresAt = time.Now().Add(bearerRenewSkew / 2)
	<-client.bearer.lock

	if _, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil); err != nil {
		close(releaseReq1)
		t.Fatalf("second client.do() error: %v", err)
	}
	close(releaseReq1)
	if err := <-req1Err; err != nil {
		t.Fatalf("first client.do() error: %v", err)
	}

	assertRateBudgetEntries(t, map[string]int{"KEY1": 3599, "KEY2": 3500})
}

func TestBearerTokenRenewalFailurePreservesExistingTokenState(t *testing.T) {
	initialExpiry := time.Now().Add(2 * tokenLifetime).Truncate(time.Second)
	initialToken := signedTestJWTWithKeyID(t, "KEY1", initialExpiry)
	nearExpiryToken := signedTestJWTWithKeyID(t, "KEY2", time.Now().Add(bearerRenewSkew/2))

	client, err := NewClientFromBearerToken(context.Background(), initialToken, func(context.Context) (string, error) {
		return nearExpiryToken, nil
	}, 0)
	if err != nil {
		t.Fatalf("NewClientFromBearerToken() error: %v", err)
	}

	err = client.bearer.renewToken(context.Background(), time.Now())
	if !errors.Is(err, ErrBearerTokenRenewal) {
		t.Fatalf("renewToken() error = %v, want ErrBearerTokenRenewal", err)
	}

	info, ok := client.BearerTokenInfo()
	if !ok {
		t.Fatal("BearerTokenInfo() ok = false, want true")
	}
	if info.KeyID != "KEY1" {
		t.Fatalf("BearerTokenInfo().KeyID = %q, want KEY1", info.KeyID)
	}
	if !info.ExpiresAt.Equal(initialExpiry) {
		t.Fatalf("BearerTokenInfo().ExpiresAt = %v, want %v", info.ExpiresAt, initialExpiry)
	}
	if client.bearer.token != initialToken {
		t.Fatal("bearer token was mutated on failed renewal")
	}
}

func assertRateBudgetEntries(t *testing.T, want map[string]int) {
	t.Helper()
	if err := ratebudget.Flush(); err != nil {
		t.Fatalf("ratebudget.Flush() error: %v", err)
	}
	entries, err := ratebudget.Load()
	if err != nil {
		t.Fatalf("ratebudget.Load() error: %v", err)
	}
	expected := make(map[string]int, len(want))
	for k, v := range want {
		expected[k] = v
	}
	if len(entries) != len(expected) {
		t.Fatalf("ratebudget.Load() = %+v, want %d entries (%v)", entries, len(expected), expected)
	}
	for _, entry := range entries {
		rem, ok := expected[entry.KeyID]
		if !ok || entry.Limit != 3600 || entry.Remaining != rem {
			t.Fatalf("unexpected ratebudget entry %+v, want %v", entry, expected)
		}
		delete(expected, entry.KeyID)
	}
}

func attachBearerTestServer(t *testing.T, client *Client, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse test server URL: %v", err)
	}
	serverClient := server.Client()
	client.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			forwarded := req.Clone(req.Context())
			forwarded.URL.Scheme = serverURL.Scheme
			forwarded.URL.Host = serverURL.Host
			return serverClient.Transport.RoundTrip(forwarded)
		}),
	}
}

func signedTestJWTWithKeyID(t *testing.T, keyID string, expiresAt time.Time) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(expiresAt)})
	if keyID != "" {
		token.Header["kid"] = keyID
	}
	signed, err := token.SignedString(testJWTPrivateKey(t))
	if err != nil {
		t.Fatalf("SignedString() error: %v", err)
	}
	return signed
}

func signedTestJWT(t *testing.T, expiresAt time.Time) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(expiresAt)})
	signed, err := token.SignedString(testJWTPrivateKey(t))
	if err != nil {
		t.Fatalf("SignedString() error: %v", err)
	}
	return signed
}

func mustGenerateJWT(t *testing.T) string {
	t.Helper()
	token, err := GenerateJWT("KEY123", "ISS456", testJWTPrivateKey(t))
	if err != nil {
		t.Fatalf("GenerateJWT() error: %v", err)
	}
	return token
}
