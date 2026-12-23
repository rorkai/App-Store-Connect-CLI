package appleads

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func testPrivateKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	return key
}

func marshalECPrivateKeyPEM(t *testing.T, key *ecdsa.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalECPrivateKey() error: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
}

func TestGenerateClientSecretClaims(t *testing.T) {
	now := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	tokenString, err := GenerateClientSecret("KEY123", "TEAM123", "CLIENT123", testPrivateKey(t), now, 10*time.Minute)
	if err != nil {
		t.Fatalf("GenerateClientSecret() error: %v", err)
	}

	claims := jwt.MapClaims{}
	token, _, err := jwt.NewParser().ParseUnverified(tokenString, claims)
	if err != nil {
		t.Fatalf("ParseUnverified() error: %v", err)
	}
	if got := token.Header["kid"]; got != "KEY123" {
		t.Fatalf("kid = %v, want KEY123", got)
	}
	if got := token.Method.Alg(); got != "ES256" {
		t.Fatalf("alg = %q, want ES256", got)
	}
	assertClaim(t, claims, "iss", "TEAM123")
	assertClaim(t, claims, "aud", "https://appleid.apple.com")
	assertClaim(t, claims, "sub", "CLIENT123")
	// Issued-at is backdated so a client clock running ahead of Apple's does not
	// sign a secret that is rejected as issued in the future. Expiry stays
	// anchored to the signing time, so the requested lifetime is unchanged.
	if got, want := int64(claims["iat"].(float64)), now.Add(-jwtIssuedAtSkew).Unix(); got != want {
		t.Fatalf("iat = %d, want %d", got, want)
	}
	if got, want := int64(claims["exp"].(float64)), now.Add(10*time.Minute).Unix(); got != want {
		t.Fatalf("exp = %d, want %d", got, want)
	}
}

// Apple caps a client secret at 180 days. The signed token spans the backdated
// issued-at through expiry, so the guard has to measure that whole span.
func TestGenerateClientSecretRejectsLifetimeExceedingAppleMaximum(t *testing.T) {
	now := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)

	rejected := []struct {
		name     string
		lifetime time.Duration
	}{
		{name: "span exceeds the cap once the skew is counted", lifetime: maxClientSecretSpan},
		// Measuring the span must not overflow: a wrapped sum would slip past the
		// guard and sign a secret with a nonsense expiry.
		{name: "maximum representable duration", lifetime: time.Duration(math.MaxInt64)},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := GenerateClientSecret("KEY123", "TEAM123", "CLIENT123", testPrivateKey(t), now, tt.lifetime); err == nil {
				t.Fatalf("expected error for lifetime %s, got nil", tt.lifetime)
			}
		})
	}

	tokenString, err := GenerateClientSecret("KEY123", "TEAM123", "CLIENT123", testPrivateKey(t), now, maxClientSecretSpan-jwtIssuedAtSkew)
	if err != nil {
		t.Fatalf("GenerateClientSecret() error: %v", err)
	}

	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(tokenString, claims); err != nil {
		t.Fatalf("ParseUnverified() error: %v", err)
	}
	span := time.Duration(int64(claims["exp"].(float64)-claims["iat"].(float64))) * time.Second
	if span != maxClientSecretSpan {
		t.Fatalf("exp-iat = %s, want %s", span, maxClientSecretSpan)
	}
}

func TestAccessTokenUsesAppleOAuthClientCredentialsRequest(t *testing.T) {
	requests := 0
	client, err := NewClient(Credentials{
		ClientID:      "CLIENT123",
		TeamID:        "TEAM123",
		KeyID:         "KEY123",
		PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
	}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests++
			if req.Method != http.MethodPost {
				t.Fatalf("token method = %s, want POST", req.Method)
			}
			if got := req.URL.String(); got != "https://appleid.test/auth/oauth2/token" {
				t.Fatalf("token URL = %s", got)
			}
			if got := req.Header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
				t.Fatalf("Content-Type = %q, want form encoded", got)
			}
			data, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("ReadAll(body) error: %v", err)
			}
			form, err := url.ParseQuery(string(data))
			if err != nil {
				t.Fatalf("ParseQuery() error: %v", err)
			}
			if form.Get("grant_type") != "client_credentials" {
				t.Fatalf("grant_type = %q", form.Get("grant_type"))
			}
			if form.Get("client_id") != "CLIENT123" {
				t.Fatalf("client_id = %q", form.Get("client_id"))
			}
			if form.Get("scope") != "searchadsorg" {
				t.Fatalf("scope = %q", form.Get("scope"))
			}
			if form.Get("client_secret") == "" {
				t.Fatal("client_secret is empty")
			}
			return jsonResponse(200, `{"access_token":"ACCESS","token_type":"Bearer","expires_in":3600}`), nil
		}),
	}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	token, err := client.AccessToken(context.Background())
	if err != nil {
		t.Fatalf("AccessToken() error: %v", err)
	}
	if token != "ACCESS" {
		t.Fatalf("token = %q, want ACCESS", token)
	}
	token, err = client.AccessToken(context.Background())
	if err != nil {
		t.Fatalf("second AccessToken() error: %v", err)
	}
	if token != "ACCESS" || requests != 1 {
		t.Fatalf("token cache got token %q requests %d, want ACCESS requests 1", token, requests)
	}
}

func TestRequestForVersionRoutesPlatformAPIAndAdAccountContext(t *testing.T) {
	seen := []string{}
	client, err := NewClient(
		Credentials{AccessToken: "ACCESS", OrgID: "LEGACY_ORG", AdAccountID: "AD_ACCOUNT"},
		WithPlatformBaseURL("https://api.ads.apple.com/v1/"),
		WithHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			seen = append(seen, req.Method+" "+req.URL.String()+" "+req.Header.Get("X-AP-Context"))
			if got := req.Header.Get("Authorization"); got != "Bearer ACCESS" {
				t.Fatalf("Authorization = %q, want bearer token", got)
			}
			response := jsonResponse(200, `{"result":{}}`)
			response.Header.Set("RateLimit-Limit", "100")
			response.Header.Set("RateLimit-Remaining", "99")
			return response, nil
		})}),
	)
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	if _, err := client.RequestForVersion(context.Background(), APIVersionPlatformV1, http.MethodGet, "v1/me", nil, nil, ContextNone); err != nil {
		t.Fatalf("platform me request error: %v", err)
	}
	if _, err := client.Do(context.Background(), EndpointSpec{
		Method:  http.MethodGet,
		Path:    "v1/campaigns/{campaignId}",
		Version: APIVersionPlatformV1,
		Context: ContextAdAccount,
	}, map[string]string{"campaignId": "123"}, url.Values{"include": {"budget"}}, nil); err != nil {
		t.Fatalf("platform campaign request error: %v", err)
	}

	want := []string{
		"GET https://api.ads.apple.com/v1/me ",
		"GET https://api.ads.apple.com/v1/campaigns/123?include=budget adAccountId=AD_ACCOUNT;",
	}
	if strings.Join(seen, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests:\n%s\nwant:\n%s", strings.Join(seen, "\n"), strings.Join(want, "\n"))
	}
	if rate := client.lastRateLimit; rate.Limit != "100" || rate.Remaining != "99" {
		t.Fatalf("lastRateLimit = %+v", rate)
	}
}

func TestNewClientRejectsUnsafeAdAccountIDs(t *testing.T) {
	for _, value := range []string{
		"123;orgId=999",
		"123\n456",
		"123\r456",
		"123\t456",
		"\n123",
	} {
		t.Run(value, func(t *testing.T) {
			_, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: value})
			if err == nil || !strings.Contains(err.Error(), "invalid ad account ID") {
				t.Fatalf("NewClient() error = %v, want invalid ad account ID", err)
			}
		})
	}
}

func TestNewClientRejectsUnsafeOrgIDs(t *testing.T) {
	for _, value := range []string{
		"123;adAccountId=999",
		"123\n456",
		"123\r456",
		"123\t456",
		"\n123",
	} {
		t.Run(value, func(t *testing.T) {
			_, err := NewClient(Credentials{AccessToken: "ACCESS", OrgID: value})
			if err == nil || !strings.Contains(err.Error(), "invalid organization ID") {
				t.Fatalf("NewClient() error = %v, want invalid organization ID", err)
			}
		})
	}
}

func TestContextHeaderRejectsUnsafeAdAccountIDBeforeHTTP(t *testing.T) {
	requests := 0
	client, err := NewClient(Credentials{AccessToken: "ACCESS"}, WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests++
			return jsonResponse(http.StatusOK, `{}`), nil
		}),
	}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	client.credentials.AdAccountID = "123;orgId=999"

	_, err = client.RequestForVersion(context.Background(), APIVersionPlatformV1, http.MethodGet, "v1/campaigns", nil, nil, ContextAdAccount)
	if err == nil || !strings.Contains(err.Error(), "invalid ad account ID") {
		t.Fatalf("RequestForVersion() error = %v, want invalid ad account ID", err)
	}
	if requests != 0 {
		t.Fatalf("HTTP requests = %d, want 0", requests)
	}
}

func TestWithBlankPlatformBaseURLFallsBackToDefault(t *testing.T) {
	client, err := NewClient(
		Credentials{AccessToken: "ACCESS"},
		WithPlatformBaseURL("   "),
	)
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	if client.platformBaseURL != PlatformBaseURL {
		t.Fatalf("platformBaseURL = %q, want default %q", client.platformBaseURL, PlatformBaseURL)
	}
}

func TestRequestForVersionRejectsCrossVersionTargetsBeforeHTTP(t *testing.T) {
	requests := 0
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "AD_ACCOUNT"}, WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests++
			return jsonResponse(200, `{}`), nil
		}),
	}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	for _, path := range []string{
		"v5/me",
		"https://api.searchads.apple.com/api/v5/me",
		"https://api.ads.apple.com/v1/../campaigns",
		"https://api.ads.apple.com/v1/%2e%2e/campaigns",
		"v1/%2e%2e/campaigns",
		"v1//example.com/campaigns",
		"v1/https://example.com/campaigns",
		"https://example.com@api.ads.apple.com/v1/me",
		"https://example.com/v1/me",
	} {
		if _, err := client.RequestForVersion(context.Background(), APIVersionPlatformV1, http.MethodGet, path, nil, nil, ContextNone); err == nil {
			t.Fatalf("RequestForVersion(%q) unexpectedly succeeded", path)
		}
	}
	if requests != 0 {
		t.Fatalf("HTTP requests = %d, want 0", requests)
	}
}

func TestRequestForVersionRejectsCrossVersionContextBeforeHTTP(t *testing.T) {
	requests := 0
	client, err := NewClient(Credentials{AccessToken: "ACCESS", OrgID: "ORG", AdAccountID: "ACCOUNT"}, WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests++
			return jsonResponse(200, `{}`), nil
		}),
	}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	tests := []struct {
		version APIVersion
		path    string
		context ContextKind
	}{
		{version: "", path: "v1/me", context: ContextNone},
		{version: "campaign-v5", path: "v5/me", context: ContextNone},
	}
	for _, tt := range tests {
		if _, err := client.RequestForVersion(context.Background(), tt.version, http.MethodGet, tt.path, nil, nil, tt.context); err == nil {
			t.Fatalf("RequestForVersion(%s, %d) unexpectedly succeeded", tt.version, tt.context)
		}
	}
	if requests != 0 {
		t.Fatalf("HTTP requests = %d, want 0", requests)
	}
}

func TestRequestForVersionRequiresAdAccountBeforeTokenResolution(t *testing.T) {
	requests := 0
	client, err := NewClient(Credentials{
		ClientID:       "CLIENT",
		TeamID:         "TEAM",
		KeyID:          "KEY",
		PrivateKeyPath: "missing.pem",
	}, WithHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		return jsonResponse(200, `{}`), nil
	})}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	_, err = client.RequestForVersion(context.Background(), APIVersionPlatformV1, http.MethodGet, "v1/campaigns/123", nil, nil, ContextAdAccount)
	if err == nil || !strings.Contains(err.Error(), "ad account ID is required") {
		t.Fatalf("RequestForVersion() error = %v, want missing ad account", err)
	}
	if requests != 0 {
		t.Fatalf("HTTP requests = %d, want 0", requests)
	}
}

func TestRequestParsesPlatformErrorAndRateLimitHeaders(t *testing.T) {
	requests := 0
	client, err := NewClient(Credentials{AccessToken: "ACCESS"}, WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests++
			response := jsonResponse(429, `{"error":{"code":"RATE_LIMITED","message":"Slow down","details":[{"code":"ACCOUNT_LIMIT","message":"Try later","info":{"policy":"account"}}]}}`)
			response.Header.Set("RateLimit-Limit", "100")
			response.Header.Set("RateLimit-Remaining", "0")
			response.Header.Set("RateLimit-Reset", "42")
			return response, nil
		}),
	}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	_, err = client.RequestForVersion(context.Background(), APIVersionPlatformV1, http.MethodPost, "v1/ad-accounts", nil, nil, ContextNone)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("RequestForVersion() error = %v, want *APIError", err)
	}
	if apiErr.Version != APIVersionPlatformV1 || apiErr.Code != "RATE_LIMITED" || apiErr.Message != "Slow down" {
		t.Fatalf("APIError = %+v", apiErr)
	}
	if len(apiErr.Details) != 1 || apiErr.Details[0].Code != "ACCOUNT_LIMIT" || apiErr.Details[0].Info["policy"] != "account" {
		t.Fatalf("APIError details = %+v", apiErr.Details)
	}
	if apiErr.RateLimit.Limit != "100" || apiErr.RateLimit.Remaining != "0" || apiErr.RateLimit.Reset != "42" {
		t.Fatalf("APIError rate limit = %+v", apiErr.RateLimit)
	}
	var provider interface{ RetryAfterDelay() time.Duration }
	if !errors.As(err, &provider) || provider.RetryAfterDelay() != 42*time.Second {
		t.Fatalf("error = %#v, want a 42s Retry-After delay", err)
	}
	if requests != 1 {
		t.Fatalf("mutation requests = %d, want 1", requests)
	}
}

func TestPlatformGetRetriesTransientFailure(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)

	requests := 0
	client, err := NewClient(Credentials{AccessToken: "ACCESS"}, WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests++
			if requests == 1 {
				return jsonResponse(http.StatusServiceUnavailable, `{"error":{"code":"UNAVAILABLE","message":"Try again"}}`), nil
			}
			return jsonResponse(http.StatusOK, `{}`), nil
		}),
	}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	if _, err := client.RequestForVersion(context.Background(), APIVersionPlatformV1, http.MethodGet, "v1/me", nil, nil, ContextNone); err != nil {
		t.Fatalf("RequestForVersion() error: %v", err)
	}
	if requests != 2 {
		t.Fatalf("platform GET requests = %d, want 2", requests)
	}
}

// A read sent on an HTTP/2 connection that stopped answering is retried on a
// new connection instead of waiting out its deadline.
func TestPlatformGetRetriesOnDeadConnection(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)

	synctest.Test(t, func(t *testing.T) {
		server := asctest.StartDeadPeerServer(`{}`)
		base := http.DefaultTransport.(*http.Transport).Clone()
		base.Proxy = nil
		base.Protocols = asctest.UnencryptedHTTP2Only()
		base.DialContext = server.Dial
		client, err := NewClient(Credentials{AccessToken: "ACCESS"}, WithTransport(base), WithPlatformBaseURL("http://ads.test/api"))
		if err != nil {
			t.Fatalf("NewClient() error: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_, err = client.RequestForVersion(ctx, APIVersionPlatformV1, http.MethodGet, "v1/me", nil, nil, ContextNone)
		cancel()
		client.httpClient.CloseIdleConnections()
		server.Close()

		if err != nil || server.Requests() != 2 {
			t.Fatalf("RequestForVersion() err=%v requests=%d, want the read retried on a second request", err, server.Requests())
		}
	})
}

func TestPlatformRetrySafeQueryPostRetriesRateLimit(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)

	attempts := 0
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "123"}, WithHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return jsonResponse(http.StatusTooManyRequests, `{"code":"RATE_LIMITED","message":"Slow down"}`), nil
		}
		return jsonResponse(http.StatusOK, `{"result":[]}`), nil
	})}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	client.now = func() time.Time { return time.Unix(0, 0) }
	spec := EndpointSpec{
		Method:    http.MethodPost,
		Path:      "v1/resources/query",
		Version:   APIVersionPlatformV1,
		Context:   ContextAdAccount,
		RetrySafe: true,
	}

	if _, err := client.Do(context.Background(), spec, nil, nil, json.RawMessage(`{}`)); err != nil {
		t.Fatalf("Do() error: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
}

func TestRequestOnceOnlyRetriesTransientTransportErrors(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "2")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)

	spec := EndpointSpec{
		Method:    http.MethodPost,
		Path:      "v1/resources/query",
		Version:   APIVersionPlatformV1,
		Context:   ContextAdAccount,
		RetrySafe: true,
	}

	t.Run("non-transient transport error fails without retry", func(t *testing.T) {
		attempts := 0
		terminalErr := errors.New("certificate signed by unknown authority")
		client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "123"}, WithHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts++
			return nil, terminalErr
		})}))
		if err != nil {
			t.Fatalf("NewClient() error: %v", err)
		}
		_, err = client.Do(context.Background(), spec, nil, nil, json.RawMessage(`{}`))
		if !errors.Is(err, terminalErr) {
			t.Fatalf("Do() error = %v, want %v", err, terminalErr)
		}
		if attempts != 1 {
			t.Fatalf("attempts = %d, want 1", attempts)
		}
	})

	t.Run("transient transport error retries", func(t *testing.T) {
		attempts := 0
		client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "123"}, WithHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts++
			if attempts == 1 {
				return nil, io.ErrUnexpectedEOF
			}
			return jsonResponse(http.StatusOK, `{"result":[]}`), nil
		})}))
		if err != nil {
			t.Fatalf("NewClient() error: %v", err)
		}
		if _, err := client.Do(context.Background(), spec, nil, nil, json.RawMessage(`{}`)); err != nil {
			t.Fatalf("Do() error: %v", err)
		}
		if attempts != 2 {
			t.Fatalf("attempts = %d, want 2", attempts)
		}
	})
}

// A write whose 5xx response was lost may already have been applied, so Do
// must send every non-read Platform spec exactly once. This catches a write
// spec marked RetrySafe and a client that widens its retry predicate.
func TestPlatformWriteSpecsAreNeverReplayed(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)

	writes := 0
	for _, spec := range PlatformEndpointSpecs() {
		if spec.ReadOnlyRequest() {
			continue
		}
		writes++
		t.Run(spec.Name, func(t *testing.T) {
			requests := 0
			client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "123"}, WithHTTPClient(&http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					requests++
					return jsonResponse(http.StatusServiceUnavailable, `{"error":{"code":"UNAVAILABLE","message":"Try again"}}`), nil
				}),
			}))
			if err != nil {
				t.Fatalf("NewClient() error: %v", err)
			}
			pathParams := map[string]string{}
			for _, param := range spec.PathParams {
				pathParams[param.Name] = "1"
			}

			if _, err := client.Do(context.Background(), spec, pathParams, nil, json.RawMessage(`{}`)); err == nil {
				t.Fatal("Do() error = nil, want 503")
			}
			if requests != 1 {
				t.Fatalf("%s %s requests = %d, want exactly 1", spec.Method, spec.Path, requests)
			}
		})
	}
	if writes == 0 {
		t.Fatal("PlatformEndpointSpecs() has no write specs")
	}
}

func TestParsePlatformErrorAcceptsDirectEnvelopeAndStructuredInfo(t *testing.T) {
	err := parseErrorForVersion(
		[]byte(`{"code":"BAD_REQUEST","message":"Invalid request","details":[{"code":"BAD_FILTER","message":"Invalid filter","info":{"index":2,"values":["A","B"]}}]}`),
		400,
		http.Header{"Ratelimit-Limit": {"50"}},
		APIVersionPlatformV1,
	)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want *APIError", err)
	}
	if apiErr.Code != "BAD_REQUEST" || len(apiErr.Details) != 1 || apiErr.Details[0].Info["index"] != float64(2) {
		t.Fatalf("APIError = %+v", apiErr)
	}
	if apiErr.RateLimit.Limit != "50" {
		t.Fatalf("rate limit = %+v", apiErr.RateLimit)
	}
	if got := apiErr.Error(); !strings.Contains(got, "BAD_FILTER") || !strings.Contains(got, "Invalid filter") || !strings.Contains(got, `"index":2`) {
		t.Fatalf("APIError.Error() = %q, want structured validation details", got)
	}
}

func TestParsePlatformErrorSurfacesDetailsOnlyEnvelope(t *testing.T) {
	err := parseErrorForVersion(
		[]byte(`{"details":[{"code":"BAD_FILTER","message":"Invalid filter"}]}`),
		400,
		nil,
		APIVersionPlatformV1,
	)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want *APIError", err)
	}
	if apiErr.Field != "BAD_FILTER" || apiErr.Detail != "Invalid filter" {
		t.Fatalf("APIError = %+v, want first detail surfaced", apiErr)
	}
	if got := apiErr.Error(); !strings.Contains(got, "BAD_FILTER") || !strings.Contains(got, "Invalid filter") {
		t.Fatalf("APIError.Error() = %q, want structured detail", got)
	} else if strings.Count(got, "BAD_FILTER") != 1 || strings.Count(got, "Invalid filter") != 1 {
		t.Fatalf("APIError.Error() = %q, want detail surfaced once", got)
	}
}

func TestParsePlatformErrorDoesNotRepeatTopLevelDetail(t *testing.T) {
	err := parseErrorForVersion(
		[]byte(`{"code":"INVALID_VALUE","message":"One or more validation errors occurred.","details":[{"code":"INVALID_VALUE","message":"One or more validation errors occurred."}]}`),
		400,
		nil,
		APIVersionPlatformV1,
	)
	got := err.Error()
	if strings.Count(got, "INVALID_VALUE") != 1 || strings.Count(got, "One or more validation errors occurred.") != 1 {
		t.Fatalf("APIError.Error() = %q, want repeated top-level detail surfaced once", got)
	}
}

func TestEmptySuccessBodyReturnsEmptyObject(t *testing.T) {
	client, err := NewClient(Credentials{AccessToken: "ACCESS"}, WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return jsonResponse(200, ""), nil
		}),
	}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	platform, err := client.RequestForVersion(context.Background(), APIVersionPlatformV1, http.MethodGet, "v1/me", nil, nil, ContextNone)
	if err != nil {
		t.Fatalf("platform request error: %v", err)
	}
	if string(platform) != `{}` {
		t.Fatalf("empty body = %s, want {}", platform)
	}
}

func TestAdsRetryDelayPrefersRetryAfterThenRateLimitReset(t *testing.T) {
	now := time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		headers http.Header
		want    time.Duration
	}{
		{name: "retry after seconds", headers: http.Header{"Retry-After": {"3"}, "RateLimit-Reset": {"9"}}, want: 3 * time.Second},
		{name: "retry after date", headers: http.Header{"Retry-After": {now.Add(4 * time.Second).Format(http.TimeFormat)}}, want: 4 * time.Second},
		{name: "rate limit reset delta", headers: http.Header{"Retry-After": {"invalid"}, "RateLimit-Reset": {"5"}}, want: 5 * time.Second},
		{name: "zero ignored", headers: http.Header{"Retry-After": {"0"}, "RateLimit-Reset": {"0"}}, want: 0},
		{name: "negative ignored", headers: http.Header{"RateLimit-Reset": {"-1"}}, want: 0},
		{name: "retry after overflow saturates", headers: http.Header{"Retry-After": {"9223372036854775807"}}, want: time.Duration(1<<63 - 1)},
		{name: "rate limit reset overflow saturates", headers: http.Header{"RateLimit-Reset": {"9223372036854775807"}}, want: time.Duration(1<<63 - 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := adsRetryDelay(tt.headers, now); got != tt.want {
				t.Fatalf("adsRetryDelay() = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestRequestParsesAppleAdsErrorEnvelope(t *testing.T) {
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "123456"}, WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return jsonResponse(400, `{"error":{"errors":[{"field":"campaignId","message":"Invalid campaign","messageCode":"INVALID_INPUT"}]}}`), nil
		}),
	}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	campaigns, ok := PlatformEndpointByCommandPath("campaigns", "view")
	if !ok {
		t.Fatal("missing campaigns view endpoint")
	}
	_, err = client.Do(context.Background(), campaigns, map[string]string{"id": "1"}, nil, nil)
	if err == nil {
		t.Fatal("expected API error")
	}
	if got := err.Error(); !strings.Contains(got, "HTTP 400: INVALID_INPUT: campaignId: Invalid campaign") {
		t.Fatalf("error = %q", got)
	}
}

func TestPaginateAllAggregatesPlatformV1Envelope(t *testing.T) {
	requests := []string{}
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "123"}, WithHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.URL.Query().Get("offset"))
		if req.URL.Query().Get("offset") == "0" {
			return jsonResponse(200, `{"result":[{"adamId":1},{"adamId":2}],"pagination":{"totalCount":3,"offset":0,"pageSize":2}}`), nil
		}
		return jsonResponse(200, `{"result":[{"adamId":3}],"pagination":{"totalCount":3,"offset":2,"pageSize":2}}`), nil
	})}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	spec := EndpointSpec{Version: APIVersionPlatformV1, Context: ContextAdAccount, Method: "GET", Path: "v1/search/apps"}
	raw, err := client.PaginateAll(context.Background(), spec, nil, url.Values{"query": {"test"}}, 0, 2, nil)
	if err != nil {
		t.Fatalf("PaginateAll() error = %v", err)
	}
	var got struct {
		Result []map[string]int `json:"result"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Result) != 3 || got.Result[2]["adamId"] != 3 {
		t.Fatalf("result = %+v error = %v", got.Result, err)
	}
	if strings.Join(requests, ",") != "0,2" {
		t.Fatalf("offsets = %v", requests)
	}
}

func TestPaginateAllPlatformV1ToleratesMissingTotalCount(t *testing.T) {
	requests := []string{}
	client, err := NewClient(Credentials{AccessToken: "ACCESS", AdAccountID: "123"}, WithHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		offset := req.URL.Query().Get("offset")
		requests = append(requests, offset)
		switch offset {
		case "0":
			return jsonResponse(200, `{"result":[{"adamId":1},{"adamId":2}],"pagination":{"offset":0,"pageSize":2}}`), nil
		case "2":
			return jsonResponse(200, `{"result":[{"adamId":3}],"pagination":{"offset":2,"pageSize":2}}`), nil
		default:
			t.Fatalf("unexpected offset %q", offset)
			return nil, nil
		}
	})}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	spec := EndpointSpec{Version: APIVersionPlatformV1, Context: ContextAdAccount, Method: "GET", Path: "v1/search/apps"}
	raw, err := client.PaginateAll(context.Background(), spec, nil, url.Values{"query": {"test"}}, 0, 2, nil)
	if err != nil {
		t.Fatalf("PaginateAll() error = %v", err)
	}
	var got struct {
		Result     []map[string]int `json:"result"`
		Pagination map[string]any   `json:"pagination"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Result) != 3 || got.Result[2]["adamId"] != 3 {
		t.Fatalf("result = %+v error = %v", got.Result, err)
	}
	if _, present := got.Pagination["totalCount"]; present {
		t.Fatalf("pagination unexpectedly invented totalCount: %+v", got.Pagination)
	}
	if strings.Join(requests, ",") != "0,2" {
		t.Fatalf("offsets = %v", requests)
	}
}

func assertClaim(t *testing.T, claims jwt.MapClaims, name, want string) {
	t.Helper()
	if got := claims[name]; got != want {
		t.Fatalf("%s = %v, want %s", name, got, want)
	}
}

func TestWithTransportKeepsTheRequestTimeout(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "17s")
	transport := &stubRoundTripper{}
	withDefault, err := NewClient(Credentials{AccessToken: "ACCESS"})
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	client, err := NewClient(Credentials{AccessToken: "ACCESS"}, WithTransport(transport))
	if err != nil {
		t.Fatalf("NewClient(WithTransport) error: %v", err)
	}
	if client.httpClient.Transport != transport {
		t.Fatalf("transport = %v, want the injected transport", client.httpClient.Transport)
	}
	if client.httpClient.Timeout != 17*time.Second || withDefault.httpClient.Timeout != 17*time.Second {
		t.Fatalf("timeout = %v, default client timeout = %v, want 17s for both", client.httpClient.Timeout, withDefault.httpClient.Timeout)
	}
}

type stubRoundTripper struct{}

func (*stubRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("unexpected request")
}

func TestAppleAdsAPIErrorSanitizesTerminalSequences(t *testing.T) {
	err := &APIError{
		StatusCode:  400,
		MessageCode: "BAD\x1b[31m",
		Message:     "oops\x1b]0;pwn\x07\u202e",
		Details:     []APIErrorDetail{{Code: "D\x1b[0m", Message: "detail\U000E0001"}},
	}
	msg := err.Error()
	for _, forbidden := range []string{"\x1b", "\x07", "\u202e", "\U000E0001"} {
		if strings.Contains(msg, forbidden) {
			t.Fatalf("APIError.Error() left unsafe sequence %q in %q", forbidden, msg)
		}
	}
}

// The monotonic clock stops while a computer sleeps, so an expiry that carries
// a monotonic reading keeps an expired token in use after it wakes.
func TestBearerTokenExpiryUsesWallClock(t *testing.T) {
	client, err := NewClient(Credentials{
		ClientID:      "CLIENT123",
		TeamID:        "TEAM123",
		KeyID:         "KEY123",
		PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
	}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusOK, `{"access_token":"ACCESS","token_type":"Bearer","expires_in":3600}`), nil
		}),
	}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	if _, err := client.AccessToken(context.Background()); err != nil {
		t.Fatalf("AccessToken() error: %v", err)
	}
	if expiry := client.token.expiresAt.String(); strings.Contains(expiry, " m=") {
		t.Fatalf("cached token expiry %q carries a monotonic reading, want wall clock only", expiry)
	}
}

func TestBearerTokenSerializesConcurrentRefreshes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tokenRequests atomic.Int32
		release := make(chan struct{})

		client, err := NewClient(Credentials{
			ClientID:      "CLIENT123",
			TeamID:        "TEAM123",
			KeyID:         "KEY123",
			PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
		}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if tokenRequests.Add(1) == 1 {
					<-release
				}
				return jsonResponse(http.StatusOK, `{"access_token":"SHARED_TOKEN","token_type":"Bearer","expires_in":3600}`), nil
			}),
		}))
		if err != nil {
			t.Fatalf("NewClient() error: %v", err)
		}

		const liveCallers = 5
		tokens := make([]string, liveCallers)
		errs := make([]error, liveCallers)
		var wg sync.WaitGroup
		for i := range liveCallers {
			wg.Go(func() {
				tokens[i], errs[i] = client.AccessToken(context.Background())
			})
		}
		synctest.Wait()

		// The canceled waiter joins the in-flight refresh before it is
		// canceled, so it must leave on its own context.
		canceledCtx, cancel := context.WithCancel(context.Background())
		waiterErr := make(chan error, 1)
		go func() {
			_, err := client.AccessToken(canceledCtx)
			waiterErr <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-waiterErr; !errors.Is(err, context.Canceled) {
			close(release)
			t.Fatalf("canceled waiter error = %v, want context.Canceled", err)
		}

		close(release)
		wg.Wait()

		for i := range liveCallers {
			if errs[i] != nil {
				t.Fatalf("caller %d error = %v, want nil", i, errs[i])
			}
			if tokens[i] != "SHARED_TOKEN" {
				t.Fatalf("caller %d token = %q, want SHARED_TOKEN", i, tokens[i])
			}
		}
		if got := tokenRequests.Load(); got != 1 {
			t.Fatalf("token HTTP requests = %d, want 1", got)
		}
	})
}

func TestBearerTokenRetriesTransientErrorsWithoutAmplification(t *testing.T) {
	t.Run("retries transient 503, 429, and connection reset then succeeds", func(t *testing.T) {
		t.Setenv("ASC_MAX_RETRIES", "3")
		t.Setenv("ASC_BASE_DELAY", "1ms")
		t.Setenv("ASC_MAX_DELAY", "1ms")
		asc.ResetConfigCacheForTest()
		t.Cleanup(asc.ResetConfigCacheForTest)

		attempts := 0
		client, err := NewClient(Credentials{
			ClientID:      "CLIENT123",
			TeamID:        "TEAM123",
			KeyID:         "KEY123",
			PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
		}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				switch attempts {
				case 1:
					return jsonResponse(http.StatusServiceUnavailable, `{"error":"temporarily_unavailable"}`), nil
				case 2:
					return jsonResponse(http.StatusTooManyRequests, `{"error":"rate_limited"}`), nil
				case 3:
					return nil, syscall.ECONNRESET
				default:
					return jsonResponse(http.StatusOK, `{"access_token":"RECOVERED","token_type":"Bearer","expires_in":3600}`), nil
				}
			}),
		}))
		if err != nil {
			t.Fatalf("NewClient() error: %v", err)
		}

		token, err := client.AccessToken(context.Background())
		if err != nil {
			t.Fatalf("AccessToken() error = %v, want nil", err)
		}
		if token != "RECOVERED" {
			t.Fatalf("token = %q, want RECOVERED", token)
		}
		if attempts != 4 {
			t.Fatalf("token attempts = %d, want 4", attempts)
		}
	})

	t.Run("exhausted token retries do not amplify through requestForVersion", func(t *testing.T) {
		t.Setenv("ASC_MAX_RETRIES", "2")
		t.Setenv("ASC_BASE_DELAY", "1ms")
		t.Setenv("ASC_MAX_DELAY", "1ms")
		asc.ResetConfigCacheForTest()
		t.Cleanup(asc.ResetConfigCacheForTest)

		tokenAttempts := 0
		apiAttempts := 0
		client, err := NewClient(Credentials{
			ClientID:      "CLIENT123",
			TeamID:        "TEAM123",
			KeyID:         "KEY123",
			PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
		}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() == "https://appleid.test/auth/oauth2/token" {
					tokenAttempts++
					return jsonResponse(http.StatusServiceUnavailable, `{"error":"temporarily_unavailable"}`), nil
				}
				apiAttempts++
				return jsonResponse(http.StatusOK, `{}`), nil
			}),
		}))
		if err != nil {
			t.Fatalf("NewClient() error: %v", err)
		}

		_, err = client.RequestForVersion(context.Background(), APIVersionPlatformV1, http.MethodGet, "v1/me", nil, nil, ContextNone)
		if err == nil {
			t.Fatal("RequestForVersion() error = nil, want error")
		}
		if asc.IsRetryable(err) {
			t.Fatalf("RequestForVersion() returned retryable error %v, want terminal token error", err)
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("RequestForVersion() error = %v, want wrapped HTTP 503 *APIError", err)
		}
		if apiAttempts != 0 {
			t.Fatalf("API attempts = %d, want 0", apiAttempts)
		}
		if tokenAttempts != 3 {
			t.Fatalf("token attempts = %d, want 3 (MaxRetries+1, no quadratic amplification)", tokenAttempts)
		}
	})
}

func TestBearerTokenDoesNotRetryTerminalTokenErrors(t *testing.T) {
	tests := []struct {
		name     string
		response func() (*http.Response, error)
	}{
		{
			name: "400 invalid_client",
			response: func() (*http.Response, error) {
				return jsonResponse(http.StatusBadRequest, `{"error":"invalid_client"}`), nil
			},
		},
		{
			name: "401",
			response: func() (*http.Response, error) {
				return jsonResponse(http.StatusUnauthorized, `{"error":{"errors":[{"messageCode":"UNAUTHORIZED","message":"Invalid token"}]}}`), nil
			},
		},
		{
			name: "429 asking to wait past ASC_MAX_DELAY",
			response: func() (*http.Response, error) {
				resp := jsonResponse(http.StatusTooManyRequests, `{}`)
				resp.Header.Set("Retry-After", "120")
				return resp, nil
			},
		},
		{
			name: "non-transient transport error",
			response: func() (*http.Response, error) {
				return nil, errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ASC_MAX_RETRIES", "2")
			t.Setenv("ASC_BASE_DELAY", "1ms")
			t.Setenv("ASC_MAX_DELAY", "1ms")
			asc.ResetConfigCacheForTest()
			t.Cleanup(asc.ResetConfigCacheForTest)

			attempts := 0
			client, err := NewClient(Credentials{
				ClientID:      "CLIENT123",
				TeamID:        "TEAM123",
				KeyID:         "KEY123",
				PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
			}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithHTTPClient(&http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					attempts++
					return tt.response()
				}),
			}))
			if err != nil {
				t.Fatalf("NewClient() error: %v", err)
			}

			if _, err := client.AccessToken(context.Background()); err == nil {
				t.Fatal("AccessToken() error = nil, want error")
			}
			if attempts != 1 {
				t.Fatalf("token attempts = %d, want 1", attempts)
			}
		})
	}
}

func TestBearerTokenCanceledRefreshIsNotSharedOrCached(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tokenRequests atomic.Int32

		client, err := NewClient(Credentials{
			ClientID:      "CLIENT123",
			TeamID:        "TEAM123",
			KeyID:         "KEY123",
			PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
		}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if tokenRequests.Add(1) == 1 {
					<-req.Context().Done()
					return nil, req.Context().Err()
				}
				return jsonResponse(http.StatusOK, `{"access_token":"FRESH_TOKEN","token_type":"Bearer","expires_in":3600}`), nil
			}),
		}))
		if err != nil {
			t.Fatalf("NewClient() error: %v", err)
		}

		holderCtx, cancelHolder := context.WithCancel(context.Background())
		holderErr := make(chan error, 1)
		go func() {
			_, err := client.AccessToken(holderCtx)
			holderErr <- err
		}()
		synctest.Wait()

		// Every waiter joins the holder's refresh before the holder cancels it.
		const waiters = 3
		tokens := make([]string, waiters)
		errs := make([]error, waiters)
		var wg sync.WaitGroup
		for i := range waiters {
			wg.Go(func() {
				tokens[i], errs[i] = client.AccessToken(context.Background())
			})
		}
		synctest.Wait()

		cancelHolder()
		if err := <-holderErr; !errors.Is(err, context.Canceled) {
			t.Fatalf("holder error = %v, want context.Canceled", err)
		}
		wg.Wait()

		for i := range waiters {
			if errs[i] != nil || tokens[i] != "FRESH_TOKEN" {
				t.Fatalf("waiter %d = (%q, %v), want FRESH_TOKEN", i, tokens[i], errs[i])
			}
		}
		if got := tokenRequests.Load(); got != 2 {
			t.Fatalf("token HTTP requests = %d, want 2 (canceled refresh, then one fresh refresh)", got)
		}
	})
}

func TestBearerTokenSharesFailedRefreshWithWaiters(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "2")
	t.Setenv("ASC_BASE_DELAY", "1s")
	t.Setenv("ASC_MAX_DELAY", "1s")
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)

	tests := []struct {
		name         string
		response     func() *http.Response
		wantStatus   int
		wantRequests int32
	}{
		{
			name:         "retries exhausted",
			response:     func() *http.Response { return jsonResponse(http.StatusInternalServerError, `{"error":"server_error"}`) },
			wantStatus:   http.StatusInternalServerError,
			wantRequests: 3,
		},
		{
			name: "Retry-After past ASC_MAX_DELAY",
			response: func() *http.Response {
				resp := jsonResponse(http.StatusTooManyRequests, `{"error":"rate_limited"}`)
				resp.Header.Set("Retry-After", "120")
				return resp
			},
			wantStatus:   http.StatusTooManyRequests,
			wantRequests: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var tokenRequests atomic.Int32
				release := make(chan struct{})
				client, err := NewClient(Credentials{
					ClientID:      "CLIENT123",
					TeamID:        "TEAM123",
					KeyID:         "KEY123",
					PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
				}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithHTTPClient(&http.Client{
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						if tokenRequests.Add(1) == 1 {
							<-release
						}
						return tt.response(), nil
					}),
				}))
				if err != nil {
					t.Fatalf("NewClient() error: %v", err)
				}

				ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
				defer cancel()
				const callers = 5
				errs := make([]error, callers)
				var wg sync.WaitGroup
				for i := range callers {
					wg.Go(func() {
						_, errs[i] = client.AccessToken(ctx)
					})
				}
				synctest.Wait()
				close(release)
				wg.Wait()

				for i, err := range errs {
					var apiErr *APIError
					if !errors.As(err, &apiErr) || apiErr.StatusCode != tt.wantStatus {
						t.Fatalf("caller %d error = %v, want HTTP %d *APIError", i, err, tt.wantStatus)
					}
				}
				if got := tokenRequests.Load(); got != tt.wantRequests {
					t.Fatalf("token HTTP requests = %d, want %d (one refresh shared by %d callers)", got, tt.wantRequests, callers)
				}
			})
		})
	}
}

func TestBearerTokenWaiterOutlivesInitiatorRetryDeadline(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1s")
	t.Setenv("ASC_MAX_DELAY", "30s")
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)

	tests := []struct {
		name                string
		initiatorTimeout    time.Duration
		cancelInitiatorAt   time.Duration
		wantInitiatorCtxErr error
	}{
		{
			name:             "initiator deadline shorter than Retry-After",
			initiatorTimeout: 5 * time.Second,
		},
		{
			name:                "initiator canceled during Retry-After wait",
			initiatorTimeout:    time.Hour,
			cancelInitiatorAt:   3 * time.Second,
			wantInitiatorCtxErr: context.Canceled,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var tokenRequests atomic.Int32
				var retriedAt time.Time
				release := make(chan struct{})
				client, err := NewClient(Credentials{
					ClientID:      "CLIENT123",
					TeamID:        "TEAM123",
					KeyID:         "KEY123",
					PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
				}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithHTTPClient(&http.Client{
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						if tokenRequests.Add(1) == 1 {
							<-release
							resp := jsonResponse(http.StatusTooManyRequests, `{"error":"rate_limited"}`)
							resp.Header.Set("Retry-After", "10")
							return resp, nil
						}
						retriedAt = time.Now()
						return jsonResponse(http.StatusOK, `{"access_token":"FRESH_TOKEN","token_type":"Bearer","expires_in":3600}`), nil
					}),
				}))
				if err != nil {
					t.Fatalf("NewClient() error: %v", err)
				}

				initiatorCtx, cancel := context.WithTimeout(context.Background(), tt.initiatorTimeout)
				defer cancel()
				waiterCtx, cancelWaiter := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancelWaiter()
				var initiatorErr, initiatorCtxErr, waiterErr error
				var waiterToken string
				var wg sync.WaitGroup
				wg.Go(func() {
					_, initiatorErr = client.AccessToken(initiatorCtx)
					initiatorCtxErr = initiatorCtx.Err()
				})
				synctest.Wait()
				wg.Go(func() { waiterToken, waiterErr = client.AccessToken(waiterCtx) })
				synctest.Wait()
				rateLimitedAt := time.Now()
				if tt.cancelInitiatorAt > 0 {
					time.AfterFunc(tt.cancelInitiatorAt, cancel)
				}
				close(release)
				wg.Wait()

				if initiatorErr == nil || !errors.Is(initiatorCtxErr, tt.wantInitiatorCtxErr) || (tt.wantInitiatorCtxErr == nil && initiatorCtxErr != nil) {
					t.Fatalf("initiator = %v with context %v, want an error with context %v", initiatorErr, initiatorCtxErr, tt.wantInitiatorCtxErr)
				}
				if waiterErr != nil || waiterToken != "FRESH_TOKEN" {
					t.Fatalf("waiter = (%q, %v), want FRESH_TOKEN", waiterToken, waiterErr)
				}
				if got := tokenRequests.Load(); got != 2 {
					t.Fatalf("token HTTP requests = %d, want 2 (initiator's rate-limited refresh, then the waiter's own)", got)
				}
				if waited := retriedAt.Sub(rateLimitedAt); waited < 10*time.Second {
					t.Fatalf("waiter's token request sent %s after the 429, want at least the 10s Retry-After", waited)
				}
			})
		})
	}
}

func TestBearerTokenHonorsRetryAfterTheInitiatorCouldNotWaitFor(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1s")
	t.Setenv("ASC_MAX_DELAY", "30s")
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)

	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var requestTimes []time.Time
		client, err := NewClient(Credentials{
			ClientID:      "CLIENT123",
			TeamID:        "TEAM123",
			KeyID:         "KEY123",
			PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
		}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requestTimes = append(requestTimes, time.Now())
				if len(requestTimes) == 1 {
					resp := jsonResponse(http.StatusTooManyRequests, `{"error":"rate_limited"}`)
					resp.Header.Set("Retry-After", "10")
					return resp, nil
				}
				return jsonResponse(http.StatusOK, `{"access_token":"FRESH_TOKEN","token_type":"Bearer","expires_in":3600}`), nil
			}),
		}))
		if err != nil {
			t.Fatalf("NewClient() error: %v", err)
		}

		accessToken := func(timeout time.Duration) (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			return client.AccessToken(ctx)
		}

		if _, err := accessToken(5 * time.Second); err == nil {
			t.Fatal("first caller error = nil, want the Retry-After failure it cannot wait for")
		}

		_, err = accessToken(3 * time.Second)
		var provider interface{ RetryAfterDelay() time.Duration }
		if !errors.As(err, &provider) || provider.RetryAfterDelay() != 10*time.Second {
			t.Fatalf("short-deadline caller error = %v, want a fail-fast error with the 10s Retry-After", err)
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("short-deadline caller error = %v, want the HTTP 429 *APIError", err)
		}

		token, err := accessToken(30 * time.Second)
		if err != nil || token != "FRESH_TOKEN" {
			t.Fatalf("long-deadline caller = (%q, %v), want FRESH_TOKEN", token, err)
		}
		if len(requestTimes) != 2 {
			t.Fatalf("token HTTP requests = %d, want 2 (the rate-limited refresh, then one after Retry-After)", len(requestTimes))
		}
		if waited := requestTimes[1].Sub(start); waited < 10*time.Second {
			t.Fatalf("second token request sent %s after the 429, want at least the 10s Retry-After", waited)
		}
	})
}

func TestBearerTokenFailsFastDuringRetryAfterPastRetryCap(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1s")
	t.Setenv("ASC_MAX_DELAY", "30s")
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)

	synctest.Test(t, func(t *testing.T) {
		var tokenRequests atomic.Int32
		client, err := NewClient(Credentials{
			ClientID:      "CLIENT123",
			TeamID:        "TEAM123",
			KeyID:         "KEY123",
			PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
		}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				tokenRequests.Add(1)
				resp := jsonResponse(http.StatusTooManyRequests, `{"error":"rate_limited"}`)
				resp.Header.Set("Retry-After", "120")
				return resp, nil
			}),
		}))
		if err != nil {
			t.Fatalf("NewClient() error: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		if _, err := client.AccessToken(ctx); err == nil {
			t.Fatal("first caller error = nil, want the capped Retry-After failure")
		}

		_, err = client.AccessToken(ctx)
		var provider interface{ RetryAfterDelay() time.Duration }
		if !errors.As(err, &provider) || provider.RetryAfterDelay() != 120*time.Second {
			t.Fatalf("second caller error = %v, want a fail-fast error with the 120s Retry-After", err)
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("second caller error = %v, want the HTTP 429 *APIError", err)
		}
		if got := tokenRequests.Load(); got != 1 {
			t.Fatalf("token HTTP requests = %d, want 1 (the second caller must not ask again during the cooldown)", got)
		}
	})
}

type failingAdsBodyReader struct{ err error }

func (r failingAdsBodyReader) Read([]byte) (int, error) { return 0, r.err }

func TestRequestDoesNotRetryNonTransientResponseBodyError(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "2")
	var apiRequests atomic.Int32
	bodyErr := errors.New("corrupted stream")
	client, err := NewClient(Credentials{
		ClientID:      "CLIENT123",
		TeamID:        "TEAM123",
		KeyID:         "KEY123",
		PrivateKeyPEM: marshalECPrivateKeyPEM(t, testPrivateKey(t)),
	}, WithTokenURL("https://appleid.test/auth/oauth2/token"), WithPlatformBaseURL("https://api.ads.test/v1"), WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "appleid.test" {
				return jsonResponse(http.StatusOK, `{"access_token":"tok-1","token_type":"Bearer","expires_in":3600}`), nil
			}
			apiRequests.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(failingAdsBodyReader{err: bodyErr}),
			}, nil
		}),
	}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	_, err = client.RequestForVersion(context.Background(), APIVersionPlatformV1, http.MethodGet, "v1/campaigns", nil, nil, ContextNone)
	if !errors.Is(err, bodyErr) {
		t.Fatalf("RequestForVersion() error = %v, want wrapped %v", err, bodyErr)
	}
	if got := apiRequests.Load(); got != 1 {
		t.Fatalf("API requests = %d, want 1 (non-transient response body error must not be retried)", got)
	}
}
