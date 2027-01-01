package storekit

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
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestClientSignsStoreKitJWT(t *testing.T) {
	now := time.Date(2026, 6, 18, 12, 0, 0, 0, time.UTC)
	client, err := NewClient(testCredentials(t), Sandbox, WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	tokenString, err := client.signedToken()
	if err != nil {
		t.Fatalf("signedToken() error = %v", err)
	}

	parsed, _, err := new(jwt.Parser).ParseUnverified(tokenString, jwt.MapClaims{})
	if err != nil {
		t.Fatalf("ParseUnverified() error = %v", err)
	}
	if parsed.Method.Alg() != "ES256" {
		t.Fatalf("alg = %q, want ES256", parsed.Method.Alg())
	}
	if got := parsed.Header["kid"]; got != "STOREKIT_KEY" {
		t.Fatalf("kid = %v, want STOREKIT_KEY", got)
	}
	if got := parsed.Header["typ"]; got != "JWT" {
		t.Fatalf("typ = %v, want JWT", got)
	}
	claims := parsed.Claims.(jwt.MapClaims)
	if got := claims["iss"]; got != "STOREKIT_ISSUER" {
		t.Fatalf("iss = %v, want STOREKIT_ISSUER", got)
	}
	if got := claims["aud"]; got != "appstoreconnect-v1" {
		t.Fatalf("aud = %v, want appstoreconnect-v1", got)
	}
	if got := claims["bid"]; got != "com.example.app" {
		t.Fatalf("bid = %v, want com.example.app", got)
	}
	// Issued-at is backdated so a client clock running ahead of Apple's does not
	// produce a token that is rejected as issued in the future.
	if got, want := int64(claims["iat"].(float64)), now.Add(-jwtIssuedAtSkew).Unix(); got != want {
		t.Fatalf("iat = %d, want %d", got, want)
	}
	if got := int64(claims["exp"].(float64)); got != now.Add(20*time.Minute).Unix() {
		t.Fatalf("exp = %d, want %d", got, now.Add(20*time.Minute).Unix())
	}
}

func TestRetentionMessagingEndpoints(t *testing.T) {
	type invocation struct {
		name        string
		method      string
		path        string
		query       string
		contentType string
		response    string
		call        func(context.Context, *Client) error
	}

	message := Message{
		Header: "Still enjoying Example?",
		Body:   "Keep your subscription and keep everything you have unlocked.",
		Image:  &MessageImage{ImageIdentifier: "22222222-2222-4222-8222-222222222222", AltText: "Example app"},
	}
	tests := []invocation{
		{name: "upload image", method: http.MethodPut, path: "/inApps/v1/messaging/image/11111111-1111-4111-8111-111111111111", query: "imageSize=FULL_SIZE", contentType: "image/png", call: func(ctx context.Context, c *Client) error {
			return c.UploadImage(ctx, "11111111-1111-4111-8111-111111111111", ImageSizeFull, []byte("\x89PNG\r\n\x1a\nimage"))
		}},
		{name: "upload universal asset image", method: http.MethodPut, path: "/inApps/v1/messaging/image/11111111-1111-4111-8111-111111111111", query: "imageSize=UNIVERSAL_ASSET", contentType: "image/png", call: func(ctx context.Context, c *Client) error {
			return c.UploadImage(ctx, "11111111-1111-4111-8111-111111111111", ImageSizeUniversalAsset, []byte("\x89PNG\r\n\x1a\nimage"))
		}},
		{name: "delete image", method: http.MethodDelete, path: "/inApps/v1/messaging/image/11111111-1111-4111-8111-111111111111", call: func(ctx context.Context, c *Client) error {
			return c.DeleteImage(ctx, "11111111-1111-4111-8111-111111111111")
		}},
		{name: "list images", method: http.MethodGet, path: "/inApps/v1/messaging/image/list", response: `{"imageIdentifiers":[]}`, call: func(ctx context.Context, c *Client) error { _, err := c.ListImages(ctx); return err }},
		{name: "upload message", method: http.MethodPut, path: "/inApps/v1/messaging/message/33333333-3333-4333-8333-333333333333", contentType: "application/json", call: func(ctx context.Context, c *Client) error {
			return c.UploadMessage(ctx, "33333333-3333-4333-8333-333333333333", message)
		}},
		{name: "delete message", method: http.MethodDelete, path: "/inApps/v1/messaging/message/33333333-3333-4333-8333-333333333333", call: func(ctx context.Context, c *Client) error {
			return c.DeleteMessage(ctx, "33333333-3333-4333-8333-333333333333")
		}},
		{name: "list messages", method: http.MethodGet, path: "/inApps/v1/messaging/message/list", response: `{"messageIdentifiers":[]}`, call: func(ctx context.Context, c *Client) error { _, err := c.ListMessages(ctx); return err }},
		{name: "set default", method: http.MethodPut, path: "/inApps/v1/messaging/default/monthly/en-US", contentType: "application/json", response: `{"messageIdentifier":"33333333-3333-4333-8333-333333333333"}`, call: func(ctx context.Context, c *Client) error {
			_, err := c.SetDefault(ctx, "monthly", "en-US", "33333333-3333-4333-8333-333333333333")
			return err
		}},
		{name: "get default", method: http.MethodGet, path: "/inApps/v1/messaging/default/monthly/en-US", response: `{"messageIdentifier":"33333333-3333-4333-8333-333333333333"}`, call: func(ctx context.Context, c *Client) error {
			_, err := c.GetDefault(ctx, "monthly", "en-US")
			return err
		}},
		{name: "delete default", method: http.MethodDelete, path: "/inApps/v1/messaging/default/monthly/en-US", call: func(ctx context.Context, c *Client) error { return c.DeleteDefault(ctx, "monthly", "en-US") }},
		{name: "set endpoint", method: http.MethodPut, path: "/inApps/v1/messaging/realtime/url", contentType: "application/json", response: `{"realtimeURL":"https://example.com/retention"}`, call: func(ctx context.Context, c *Client) error {
			_, err := c.SetRealtimeURL(ctx, "https://example.com/retention")
			return err
		}},
		{name: "get endpoint", method: http.MethodGet, path: "/inApps/v1/messaging/realtime/url", response: `{"realtimeURL":"https://example.com/retention"}`, call: func(ctx context.Context, c *Client) error { _, err := c.GetRealtimeURL(ctx); return err }},
		{name: "delete endpoint", method: http.MethodDelete, path: "/inApps/v1/messaging/realtime/url", call: func(ctx context.Context, c *Client) error { return c.DeleteRealtimeURL(ctx) }},
		{name: "start performance test", method: http.MethodPost, path: "/inApps/v1/messaging/performanceTest", contentType: "application/json", response: `{"config":{"duration":60},"requestId":"request-1"}`, call: func(ctx context.Context, c *Client) error {
			_, err := c.StartPerformanceTest(ctx, "2000000000000000")
			return err
		}},
		{name: "get performance test", method: http.MethodGet, path: "/inApps/v1/messaging/performanceTest/result/request-1", response: `{"requestId":"request-1","result":"PASS","successRate":1}`, call: func(ctx context.Context, c *Client) error {
			_, err := c.GetPerformanceTestResult(ctx, "request-1")
			return err
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tt.method {
					t.Errorf("method = %s, want %s", r.Method, tt.method)
				}
				if r.URL.Path != tt.path {
					t.Errorf("path = %s, want %s", r.URL.Path, tt.path)
				}
				if r.URL.RawQuery != tt.query {
					t.Errorf("query = %q, want %q", r.URL.RawQuery, tt.query)
				}
				if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
					t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
				}
				if tt.contentType != "" && r.Header.Get("Content-Type") != tt.contentType {
					t.Errorf("Content-Type = %q, want %q", r.Header.Get("Content-Type"), tt.contentType)
				}
				if tt.method == http.MethodPut || tt.method == http.MethodPost {
					body, err := io.ReadAll(r.Body)
					if err != nil || len(body) == 0 {
						t.Errorf("expected request body, body=%q err=%v", body, err)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if tt.response == "" {
					w.WriteHeader(http.StatusOK)
					return
				}
				_, _ = io.WriteString(w, tt.response)
			}))
			defer server.Close()

			client, err := NewClient(testCredentials(t), Sandbox, WithHTTPClient(server.Client()), WithBaseURL(server.URL))
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			if err := tt.call(context.Background(), client); err != nil {
				t.Fatalf("call error = %v", err)
			}
		})
	}
}

func TestClientDecodesAPIErrorAndRetryAfter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "1781798400000")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]string{"errorCode": "RATE_LIMIT_EXCEEDED", "errorMessage": "Slow down"})
	}))
	defer server.Close()

	client, err := NewClient(testCredentials(t), Sandbox, WithHTTPClient(server.Client()), WithBaseURL(server.URL))
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	_, err = client.ListMessages(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %T %v, want *APIError", err, err)
	}
	if apiErr.StatusCode != http.StatusTooManyRequests || apiErr.Code != "RATE_LIMIT_EXCEEDED" || apiErr.Message != "Slow down" {
		t.Fatalf("APIError = %#v", apiErr)
	}
	if got := apiErr.RetryAfter.UnixMilli(); got != 1781798400000 {
		t.Fatalf("RetryAfter = %d", got)
	}
}

func TestClientRetriesTransientStatusOnlyForReads(t *testing.T) {
	tests := []struct {
		name         string
		method       string
		call         func(context.Context, *Client) error
		wantAttempts int32
		wantErr      bool
		cutOff       bool
	}{
		{name: "read succeeds after 503", method: http.MethodGet, wantAttempts: 2, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListMessages(ctx)
			return err
		}},
		{name: "read succeeds after an answer cut off", method: http.MethodGet, cutOff: true, wantAttempts: 2, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListMessages(ctx)
			return err
		}},
		{name: "write is sent once on 503", method: http.MethodDelete, wantAttempts: 1, wantErr: true, call: func(ctx context.Context, c *Client) error {
			return c.DeleteMessage(ctx, "33333333-3333-4333-8333-333333333333")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ASC_MAX_RETRIES", "2")
			t.Setenv("ASC_BASE_DELAY", "1ms")
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tt.method {
					t.Errorf("method = %s, want %s", r.Method, tt.method)
				}
				if attempts.Add(1) == 1 {
					if tt.cutOff {
						w.Header().Set("Content-Length", "100")
						_, _ = io.WriteString(w, `{"messageIdentifiers"`)
						return
					}
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"messageIdentifiers":[]}`)
			}))
			defer server.Close()

			client, err := NewClient(testCredentials(t), Sandbox, WithHTTPClient(server.Client()), WithBaseURL(server.URL))
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			err = tt.call(context.Background(), client)
			if tt.wantErr {
				var apiErr *APIError
				if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable {
					t.Fatalf("error = %v, want the 503 APIError", err)
				}
			} else if err != nil {
				t.Fatalf("call error = %v", err)
			}
			if got := attempts.Load(); got != tt.wantAttempts {
				t.Fatalf("attempts = %d, want %d", got, tt.wantAttempts)
			}
		})
	}
}

func TestClientKeepsTheStatusOfAnErrorAnswerCutOff(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "2")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	for _, tt := range []struct {
		status       int
		retryAfter   string
		wantAttempts int32
	}{
		{status: http.StatusUnauthorized, wantAttempts: 1},
		{status: http.StatusForbidden, wantAttempts: 1},
		// An hour is longer than asc waits, so a second attempt means the
		// Retry-After was lost.
		{status: http.StatusTooManyRequests, retryAfter: strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10), wantAttempts: 1},
	} {
		t.Run(strconv.Itoa(tt.status), func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempts.Add(1)
				if tt.retryAfter != "" {
					w.Header().Set("Retry-After", tt.retryAfter)
				}
				w.Header().Set("Content-Length", "100")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, `{"errorCode"`)
			}))
			defer server.Close()
			client, err := NewClient(testCredentials(t), Sandbox, WithHTTPClient(server.Client()), WithBaseURL(server.URL))
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			_, err = client.ListMessages(context.Background())
			apiErr, ok := errors.AsType[*APIError](err)
			if !ok || apiErr.StatusCode != tt.status || (tt.retryAfter != "" && apiErr.RetryAfterDelay() <= 0) {
				t.Fatalf("error = %#v, want the HTTP %d APIError with its Retry-After", err, tt.status)
			}
			if got := attempts.Load(); got != tt.wantAttempts {
				t.Fatalf("attempts = %d, want %d", got, tt.wantAttempts)
			}
		})
	}
}

func TestClientKeepsACancellationDuringAnErrorAnswer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := NewClient(testCredentials(t), Sandbox, WithTransport(cancelMidBodyTransport{cancel}))
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	if _, err := client.ListMessages(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %#v, want the cancellation, not the HTTP 401", err)
	}
}

// cancelMidBodyTransport answers 401 and cancels the request while its body is
// being read.
type cancelMidBodyTransport struct{ cancel context.CancelFunc }

func (transport cancelMidBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Request: req, Body: io.NopCloser(readerFunc(func([]byte) (int, error) {
		transport.cancel()
		return 0, req.Context().Err()
	}))}, nil
}

type readerFunc func([]byte) (int, error)

func (read readerFunc) Read(p []byte) (int, error) { return read(p) }

func TestClientDecodesNumericAPIErrorCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"errorCode":4000001,"errorMessage":"Too many bullet points"}`)
	}))
	defer server.Close()

	client, err := NewClient(testCredentials(t), Sandbox, WithHTTPClient(server.Client()), WithBaseURL(server.URL))
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	_, err = client.ListMessages(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %T %v, want *APIError", err, err)
	}
	if apiErr.Code != "4000001" || apiErr.Message != "Too many bullet points" {
		t.Fatalf("APIError = %#v", apiErr)
	}
}

func TestConfigureReturnsRequestedValueForEmptySuccessResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	client, err := NewClient(testCredentials(t), Sandbox, WithHTTPClient(server.Client()), WithBaseURL(server.URL))
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	configuredDefault, err := client.SetDefault(context.Background(), "monthly", "en-US", "33333333-3333-4333-8333-333333333333")
	if err != nil {
		t.Fatalf("SetDefault() error = %v", err)
	}
	if configuredDefault.MessageIdentifier != "33333333-3333-4333-8333-333333333333" {
		t.Fatalf("SetDefault() = %#v", configuredDefault)
	}
	configuredURL, err := client.SetRealtimeURL(context.Background(), "https://example.com/retention")
	if err != nil {
		t.Fatalf("SetRealtimeURL() error = %v", err)
	}
	if configuredURL.RealtimeURL != "https://example.com/retention" {
		t.Fatalf("SetRealtimeURL() = %#v", configuredURL)
	}
}

// An empty answer to a read is no transaction; it was printed as null.
func TestReadRefusesEmptySuccessResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "\n")
	}))
	defer server.Close()
	client, err := NewClient(testCredentials(t), Sandbox, WithHTTPClient(server.Client()), WithBaseURL(server.URL))
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	if response, err := client.GetTransactionInfo(context.Background(), "2000000000000001"); err == nil || !strings.Contains(err.Error(), "response is empty") {
		t.Fatalf("GetTransactionInfo() = %q, %v; want the empty response refused", response, err)
	}
}

func TestValidateMessageRequiresImageAccessibilityText(t *testing.T) {
	message := Message{Header: "Stay", Body: "Keep your subscription", Image: &MessageImage{ImageIdentifier: "22222222-2222-4222-8222-222222222222"}}
	if err := ValidateMessage(message); err == nil || !strings.Contains(err.Error(), "image alt text is required") {
		t.Fatalf("ValidateMessage() error = %v", err)
	}
	message.Image = &MessageImage{ImageIdentifier: "x22222222-2222-4222-8222-222222222222y", AltText: "Logo"}
	if err := ValidateMessage(message); err == nil || !strings.Contains(err.Error(), "image identifier must be a UUID") {
		t.Fatalf("ValidateMessage() error = %v", err)
	}
	message.Image = nil
	message.BulletPoints = []MessageBulletPoint{{ImageIdentifier: "22222222-2222-4222-8222-222222222222", Text: "One benefit"}}
	if err := ValidateMessage(message); err == nil || !strings.Contains(err.Error(), "bullet point 1 alt text is required") {
		t.Fatalf("ValidateMessage() error = %v", err)
	}
	message.BulletPoints = nil
	message.HeaderPosition = HeaderAboveImage
	if err := ValidateMessage(message); err == nil || !strings.Contains(err.Error(), "ABOVE_IMAGE requires an image") {
		t.Fatalf("ValidateMessage() error = %v", err)
	}
	message.HeaderPosition = ""
	message.BulletPoints = make([]MessageBulletPoint, 6)
	if err := ValidateMessage(message); err == nil || !strings.Contains(err.Error(), "at most 5 bullet points") {
		t.Fatalf("ValidateMessage() error = %v", err)
	}
}

func testCredentials(t *testing.T) Credentials {
	t.Helper()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error = %v", err)
	}
	return Credentials{
		KeyID:         "STOREKIT_KEY",
		IssuerID:      "STOREKIT_ISSUER",
		PrivateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		BundleID:      "com.example.app",
	}
}

func TestWithTransportKeepsTheRequestTimeout(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "17s")
	credentials := testCredentials(t)
	transport := &http.Transport{}
	withDefault, err := NewClient(credentials, Sandbox)
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	client, err := NewClient(credentials, Sandbox, WithTransport(transport))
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

func TestParseAPIErrorSanitizesTerminalSequences(t *testing.T) {
	err := parseAPIError([]byte(`{"errorCode":"401\u001b[31m","errorMessage":"bad\u001b]0;pwn\x07msg\u202e"}`), http.StatusUnauthorized, "")
	msg := err.Error()
	for _, forbidden := range []string{"\x1b", "\x07", "\u202e"} {
		if strings.Contains(msg, forbidden) {
			t.Fatalf("APIError.Error() left unsafe sequence %q in %q", forbidden, msg)
		}
	}
}

// A read sent on an HTTP/2 connection that stopped answering is retried on a
// new connection instead of waiting out its deadline. A write is not repeated.
func TestClientRetriesOnlyReadsOnDeadConnection(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	t.Setenv("ASC_TIMEOUT", "30s")
	credentials := testCredentials(t)
	for _, tc := range []struct {
		name         string
		call         func(context.Context, *Client) error
		wantRequests int32
	}{
		{"read", func(ctx context.Context, c *Client) error { _, err := c.LookUpOrderID(ctx, "ORDER"); return err }, 2},
		{"write", func(ctx context.Context, c *Client) error { return c.FinishTransaction(ctx, "1") }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server := asctest.StartDeadPeerServer(`{}`)
				transport := &http.Transport{Protocols: asctest.UnencryptedHTTP2Only(), DialContext: server.Dial}
				asc.CheckConnectionHealth(transport)
				client, err := NewClient(credentials, Production, WithTransport(transport), WithBaseURL("http://storekit.test"))
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				err = tc.call(ctx, client)
				cancel()
				transport.CloseIdleConnections()
				server.Close()
				if (err == nil) != (tc.wantRequests == 2) || server.Requests() != tc.wantRequests {
					t.Fatalf("err = %v after %d requests, want %d", err, server.Requests(), tc.wantRequests)
				}
			})
		})
	}
}
