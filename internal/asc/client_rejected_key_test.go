package asc

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

const rejectedKeyBody = `{"errors":[{"status":"401","code":"NOT_AUTHORIZED","title":"Authentication credentials are missing or invalid.","detail":"Provide a properly configured and signed bearer token."}]}`

type rejectedKeyServer struct {
	mu     sync.Mutex
	tokens []string
	bodies []string
}

// newRejectedKeyClient answers request n (1-based) with 401 when reject(n,
// token) is true and with an empty collection otherwise.
func newRejectedKeyClient(t *testing.T, baseDelay string, reject func(n int, token string) bool) (*Client, *rejectedKeyServer) {
	t.Helper()
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", baseDelay)
	t.Setenv("ASC_MAX_DELAY", baseDelay)
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	seen := &rejectedKeyServer{}
	client := newTestServerClient(t, func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
		seen.mu.Lock()
		seen.tokens = append(seen.tokens, token)
		seen.bodies = append(seen.bodies, string(body))
		rejected := reject(len(seen.tokens), token)
		seen.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if rejected {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, rejectedKeyBody)
			return
		}
		if req.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"data":{"type":"betaGroups","id":"1"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[],"links":{}}`)
	})
	return client, seen
}

func assertFinalUnauthorized(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("error = %v, want the 401", err)
	}
	if IsRetryable(err) || IsTransientWaitError(context.Background(), err) {
		t.Fatalf("error %v must be final for wait and recovery loops", err)
	}
}

func TestAcceptedKeyRejectedOnceIsRetriedWithNewToken(t *testing.T) {
	send := map[string]func(*Client) error{
		"read": func(c *Client) error {
			_, err := c.do(context.Background(), http.MethodGet, "/v1/apps", nil)
			return err
		},
		"write": func(c *Client) error {
			_, err := c.do(context.Background(), http.MethodPost, "/v1/betaGroups", strings.NewReader(`{"data":{"type":"betaGroups","attributes":{"name":"Testers"},"relationships":{"app":{"data":{"type":"apps","id":"1"}}}}}`))
			return err
		},
		"guarded write": func(c *Client) error {
			_, err := RetryGuardedMutation(context.Background(), func(ctx context.Context, _ bool) ([]byte, error) {
				return c.do(ctx, http.MethodPost, "/v1/betaGroups", strings.NewReader(`{"data":{"type":"betaGroups","attributes":{"name":"Testers"},"relationships":{"app":{"data":{"type":"apps","id":"1"}}}}}`))
			})
			return err
		},
		"stream": func(c *Client) error {
			resp, err := c.doStream(context.Background(), "/v1/apps", "application/json")
			if err == nil {
				_ = resp.Body.Close()
			}
			return err
		},
	}
	for name, request := range send {
		t.Run(name, func(t *testing.T) {
			client, seen := newRejectedKeyClient(t, "1ms", func(n int, _ string) bool { return n == 2 })
			for i := range 2 {
				if err := request(client); err != nil {
					t.Fatalf("request %d: %v", i+1, err)
				}
			}
			if len(seen.tokens) != 3 {
				t.Fatalf("sent %d requests, want 3", len(seen.tokens))
			}
			if seen.tokens[2] == seen.tokens[1] {
				t.Fatal("the retry reused the refused token")
			}
			if seen.bodies[2] != seen.bodies[1] {
				t.Fatalf("retried body = %q, want %q", seen.bodies[2], seen.bodies[1])
			}
		})
	}
}

func TestFirstRequestRejectedFailsAtOnce(t *testing.T) {
	client, seen := newRejectedKeyClient(t, "1ms", func(int, string) bool { return true })
	_, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil)
	assertFinalUnauthorized(t, err)
	if want := "Authentication credentials are missing or invalid.: Provide a properly configured and signed bearer token."; err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
	if len(seen.tokens) != 1 {
		t.Fatalf("sent %d requests, want 1", len(seen.tokens))
	}
}

func TestRevokedKeyIsRetriedOnlyOnce(t *testing.T) {
	client, seen := newRejectedKeyClient(t, "1ms", func(n int, _ string) bool { return n > 1 })
	if _, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil); err != nil {
		t.Fatal(err)
	}
	// 1 success, 1 rejection with 3 retries, then one request per later call.
	for _, want := range []int{5, 6, 7} {
		_, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil)
		assertFinalUnauthorized(t, err)
		if len(seen.tokens) != want {
			t.Fatalf("sent %d requests, want %d", len(seen.tokens), want)
		}
	}
}

func TestRejectedKeyRetryStopsWithItsContext(t *testing.T) {
	client, seen := newRejectedKeyClient(t, "1h", func(n int, _ string) bool { return n == 2 || n == 4 })
	if _, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil); err != nil {
		t.Fatal(err)
	}

	// The wait would outlast the deadline of a read inside a guarded write, so
	// the 401 is reported right away and the write is not started again.
	_, err := RetryGuardedMutation(context.Background(), func(ctx context.Context, _ bool) ([]byte, error) {
		deadlineCtx, cancelDeadline := context.WithTimeout(ctx, time.Minute)
		defer cancelDeadline()
		return client.do(deadlineCtx, http.MethodGet, "/v1/apps", nil)
	})
	assertFinalUnauthorized(t, err)
	if IsRetryDelayExceeded(err) || client.keyAccepted.Load() {
		t.Fatalf("error = %v, key still accepted = %t, want the plain 401 and no more retries", err, client.keyAccepted.Load())
	}

	// A deadline that passes while the 401 is read must not replace it.
	expiredCtx, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	refused := &rejectedKeyError{client: client, err: ErrUnauthorized}
	_, err = WithRetry(expiredCtx, func() (struct{}, error) { return struct{}{}, refused }, ResolveRetryOptions())
	assertFinalUnauthorized(t, err)

	if _, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil); err != nil {
		t.Fatal(err)
	}

	// Canceling ends the wait of a request that has no deadline.
	cancelCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelCtx = context.WithValue(cancelCtx, requestObservationKey{}, &requestObservation{retry: func(error) { cancel() }})
	_, err = client.do(cancelCtx, http.MethodPost, "/v1/betaGroups", strings.NewReader(`{}`))
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("error = %v, want the cancellation and the 401", err)
	}
	if len(seen.tokens) != 4 {
		t.Fatalf("sent %d requests, want 4", len(seen.tokens))
	}
}

func TestBearerTokenRejectedMidRunIsNotRetried(t *testing.T) {
	client, seen := newRejectedKeyClient(t, "1ms", func(n int, _ string) bool { return n > 1 })
	client.bearer = newBearerTokenSource(nil)
	if err := client.bearer.set(mustGenerateJWT(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil); err != nil {
		t.Fatal(err)
	}
	_, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil)
	assertFinalUnauthorized(t, err)
	if len(seen.tokens) != 2 {
		t.Fatalf("sent %d requests, want 2", len(seen.tokens))
	}
}

func TestParallelRejectionsShareOneNewToken(t *testing.T) {
	var first string
	client, seen := newRejectedKeyClient(t, "1ms", func(n int, token string) bool {
		if n == 1 {
			first = token
			return false
		}
		return token == first
	})
	if _, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := client.do(context.Background(), http.MethodPatch, "/v1/apps/1", strings.NewReader(`{}`)); err != nil {
				t.Errorf("parallel write: %v", err)
			}
		})
	}
	wg.Wait()
	distinct := map[string]bool{}
	for _, token := range seen.tokens {
		distinct[token] = true
	}
	if len(distinct) != 2 {
		t.Fatalf("signed %d tokens, want 2", len(distinct))
	}
}
