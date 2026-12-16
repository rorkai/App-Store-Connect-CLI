package asc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ratebudget"
)

func TestDoStreamNoAuthUsesRequestContextInsteadOfClientTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &Client{httpClient: &http.Client{
			Timeout: 40 * time.Millisecond,
			Transport: streamingTransport(func(w http.ResponseWriter, req *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("arti"))
				// A large download keeps the body open well past the client timeout.
				if stallUntil(req, 150*time.Millisecond) {
					_, _ = w.Write([]byte("fact"))
				}
			}),
		}}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		t.Cleanup(cancel)

		resp, err := client.doStreamNoAuth(ctx, "https://example.com/artifact", "")
		if err != nil {
			t.Fatalf("doStreamNoAuth() error = %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if string(body) != "artifact" {
			t.Fatalf("body = %q", body)
		}
	})
}

func TestDoStreamNoAuthStillHonorsCallerContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &Client{httpClient: &http.Client{
			Timeout: time.Second,
			Transport: streamingTransport(func(w http.ResponseWriter, req *http.Request) {
				if stallUntil(req, 300*time.Millisecond) {
					w.WriteHeader(http.StatusOK)
				}
			}),
		}}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		t.Cleanup(cancel)

		_, err := client.doStreamNoAuth(ctx, "https://example.com/artifact", "")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("doStreamNoAuth() error = %v, want context deadline exceeded", err)
		}
	})
}

func TestDoStreamNoAuthBoundsResponseHeadersByClientTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &Client{httpClient: &http.Client{
			Timeout: 40 * time.Millisecond,
			Transport: streamingTransport(func(w http.ResponseWriter, req *http.Request) {
				if stallUntil(req, 300*time.Millisecond) {
					w.WriteHeader(http.StatusOK)
				}
			}),
		}}

		_, err := client.doStreamNoAuth(context.Background(), "https://example.com/artifact", "")
		if err == nil {
			t.Fatal("expected the client timeout to bound response headers without a caller deadline")
		}
	})
}

func TestDoStreamingRequestClientTimeoutBoundsBodyWithoutEarlierCallerDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &http.Client{
			Timeout: 40 * time.Millisecond,
			Transport: streamingTransport(func(w http.ResponseWriter, req *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("arti"))
				if stallUntil(req, 300*time.Millisecond) {
					_, _ = w.Write([]byte("fact"))
				}
			}),
		}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/artifact", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}

		resp, err := doStreamingRequest(client, req)
		if err != nil {
			t.Fatalf("doStreamingRequest() error = %v", err)
		}
		defer resp.Body.Close()
		_, err = io.ReadAll(resp.Body)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("read body error = %v, want context deadline exceeded", err)
		}
	})
}

func TestDoStreamingRequestBoundsCustomTransportBeforeHeaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			select {
			case <-time.After(300 * time.Millisecond):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       http.NoBody,
					Request:    req,
				}, nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		})
		client := &http.Client{Timeout: 40 * time.Millisecond, Transport: transport}

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/artifact", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}

		start := time.Now()
		if _, err := doStreamingRequest(client, req); err == nil {
			t.Fatal("expected the client timeout to bound a custom transport")
		}
		if elapsed := time.Since(start); elapsed != 40*time.Millisecond {
			t.Fatalf("custom transport was not bounded before headers: elapsed = %s", elapsed)
		}
	})
}

func TestDoStreamingRequestHeaderTimeoutWrapsDeadlineExceeded(t *testing.T) {
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	client := &http.Client{Timeout: 40 * time.Millisecond, Transport: transport}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/artifact", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	_, err = doStreamingRequest(client, req)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("doStreamingRequest() error = %v, want context deadline exceeded", err)
	}
}

func TestDoStreamingRequestCallerCancellationWins(t *testing.T) {
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	client := &http.Client{Timeout: time.Second, Transport: transport}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/artifact", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	_, err = doStreamingRequest(client, req)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("doStreamingRequest() error = %v, want context canceled", err)
	}
}

func TestHeaderTimeoutSettledBeforeExpiryLeavesBodyReadable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	watchdog := &headerTimeout{cancel: cancel, timer: time.NewTimer(time.Hour)}

	if expired := watchdog.settle(); expired {
		t.Fatal("settle() reported an expiry that never happened")
	}
	watchdog.fire()

	if err := ctx.Err(); err != nil {
		t.Fatalf("a settled watchdog must not cancel the body copy: %v", err)
	}
}

func TestHeaderTimeoutExpiryAtSettleBoundaryIsReported(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	watchdog := &headerTimeout{cancel: cancel, timer: time.NewTimer(time.Hour)}

	watchdog.fire()

	if expired := watchdog.settle(); !expired {
		t.Fatal("settle() must report an expiry that already cancelled the request")
	}
	if ctx.Err() == nil {
		t.Fatal("expected the watchdog to cancel the request")
	}
}

func TestDoStreamingRequestClosingBodyReleasesContext(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("artifact"))
	}))
	t.Cleanup(server.Close)

	client := &http.Client{Timeout: time.Second}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	resp, err := doStreamingRequest(client, req)
	if err != nil {
		t.Fatalf("doStreamingRequest() error = %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(body) != "artifact" {
		t.Fatalf("body = %q", body)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatalf("close body: %v", err)
	}
	if err := resp.Request.Context().Err(); err == nil {
		t.Fatal("expected closing the body to cancel the derived request context")
	}
}

// streamingTransport serves handler in-process and streams its writes through
// a pipe, so the response headers reach the client before the handler returns.
// Like net/http.Transport, cancelling the request context aborts the exchange
// and any body read still in progress.
func streamingTransport(handler http.HandlerFunc) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		pr, pw := io.Pipe()
		w := &pipeResponseWriter{header: make(http.Header), body: pw, ready: make(chan struct{})}
		go func() {
			handler(w, req)
			w.WriteHeader(http.StatusOK)
			_ = pw.CloseWithError(req.Context().Err())
		}()
		select {
		case <-w.ready:
		case <-req.Context().Done():
			_ = pr.CloseWithError(req.Context().Err())
			return nil, req.Context().Err()
		}
		context.AfterFunc(req.Context(), func() { _ = pw.CloseWithError(req.Context().Err()) })
		return &http.Response{
			StatusCode: w.status,
			Header:     w.header,
			Body:       pr,
			Request:    req,
		}, nil
	})
}

// stallUntil holds a handler for d, returning false early if the client
// abandons the request, as a real server's request context would.
func stallUntil(req *http.Request, d time.Duration) bool {
	select {
	case <-time.After(d):
		return true
	case <-req.Context().Done():
		return false
	}
}

type pipeResponseWriter struct {
	header http.Header
	body   *io.PipeWriter
	status int
	once   sync.Once
	ready  chan struct{}
}

func (w *pipeResponseWriter) Header() http.Header { return w.header }

func (w *pipeResponseWriter) WriteHeader(status int) {
	w.once.Do(func() {
		w.status = status
		close(w.ready)
	})
}

func (w *pipeResponseWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(p)
}

func mustStreamTestECDSAKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	return key
}

func TestDoStreamRetriesInternalHeaderTimeout(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	synctest.Test(t, func(t *testing.T) {
		var attempts atomic.Int32
		client := &Client{
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: mustStreamTestECDSAKey(t),
			httpClient: &http.Client{
				Timeout: 40 * time.Millisecond,
				Transport: streamingTransport(func(w http.ResponseWriter, req *http.Request) {
					if attempts.Add(1) == 1 {
						stallUntil(req, 300*time.Millisecond)
						return
					}
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte("ok"))
				}),
			},
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		t.Cleanup(cancel)

		resp, err := client.doStream(ctx, "/v1/salesReports", "application/a-gzip")
		if err != nil {
			t.Fatalf("doStream() error = %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if string(body) != "ok" || attempts.Load() != 2 {
			t.Fatalf("body=%q attempts=%d, want ok and 2", string(body), attempts.Load())
		}
	})
}

func TestRetryDownloadRetriesInternalHeaderTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts atomic.Int32
		client := &Client{httpClient: &http.Client{
			Timeout: 40 * time.Millisecond,
			Transport: streamingTransport(func(w http.ResponseWriter, req *http.Request) {
				if attempts.Add(1) == 1 {
					stallUntil(req, 300*time.Millisecond)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("artifact"))
			}),
		}}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		t.Cleanup(cancel)

		body, err := RetryDownload(ctx, "https://example.com/artifact", func() (string, error) {
			resp, err := client.doStreamNoAuth(ctx, "https://example.com/artifact", "")
			if err != nil {
				return "", err
			}
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			return string(data), err
		}, RetryOptions{MaxRetries: 1, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond})
		if err != nil {
			t.Fatalf("RetryDownload() error = %v", err)
		}
		if body != "artifact" || attempts.Load() != 2 {
			t.Fatalf("body=%q attempts=%d, want artifact and 2", body, attempts.Load())
		}
	})
}

func TestDoStreamRecordsRateBudget(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("ASC_MAX_RETRIES", "0")

	client := &Client{
		keyID:      "STREAMKEY",
		issuerID:   "ISS456",
		privateKey: mustStreamTestECDSAKey(t),
		httpClient: &http.Client{
			Timeout: time.Second,
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				h := make(http.Header)
				h.Set("X-Rate-Limit", "user-hour-lim:3600;user-hour-rem:42;")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     h,
					Body:       http.NoBody,
					Request:    req,
				}, nil
			}),
		},
	}

	resp, err := client.doStream(context.Background(), "/v1/salesReports", "application/a-gzip")
	if err != nil {
		t.Fatalf("doStream() error = %v", err)
	}
	_ = resp.Body.Close()
	if err := ratebudget.Flush(); err != nil {
		t.Fatalf("ratebudget.Flush() error = %v", err)
	}
	entries, err := ratebudget.Load()
	if err != nil {
		t.Fatalf("ratebudget.Load() error = %v", err)
	}
	var found *ratebudget.Entry
	for i := range entries {
		if entries[i].KeyID == "STREAMKEY" {
			found = &entries[i]
			break
		}
	}
	if found == nil || found.Remaining != 42 || found.Limit != 3600 {
		t.Fatalf("ratebudget entries = %+v, want STREAMKEY limit=3600 remaining=42", entries)
	}
}
