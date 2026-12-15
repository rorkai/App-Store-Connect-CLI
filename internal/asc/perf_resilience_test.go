package asc

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestIsTransientTransportError_ExtendedCoverage(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "context canceled", err: context.Canceled, want: false},
		{name: "wrapped context canceled", err: fmt.Errorf("request failed: %w", context.Canceled), want: false},
		{name: "context deadline exceeded", err: context.DeadlineExceeded, want: false},
		{name: "conn aborted", err: &net.OpError{Op: "read", Err: syscall.ECONNABORTED}, want: true},
		{name: "temporary dns error", err: &net.DNSError{Name: "api.appstoreconnect.apple.com", IsTemporary: true}, want: true},
		{name: "permanent dns not found", err: &net.DNSError{Name: "nonexistent.example", IsNotFound: true}, want: false},
		{name: "server closed idle conn", err: errors.New("http: server closed idle connection"), want: true},
		{name: "http2 goaway", err: errors.New(`http2: server sent GOAWAY and closed the connection; LastStreamID=1, ErrCode=NO_ERROR, debug=""`), want: true},
		{name: "http2 client connection lost", err: errors.New("http2: client connection lost"), want: true},
		{name: "http2 response body closed", err: errors.New("http2: response body closed"), want: true},
		{name: "http2 stream internal error", err: errors.New("stream error: stream ID 7; INTERNAL_ERROR; received from peer"), want: true},
		{name: "http2 stream refused", err: errors.New("stream error: stream ID 9; REFUSED_STREAM; received from peer"), want: true},
		{name: "http2 stream enhance your calm", err: errors.New("stream error: stream ID 11; ENHANCE_YOUR_CALM"), want: true},
		{name: "http2 stream protocol error", err: errors.New("stream error: stream ID 13; PROTOCOL_ERROR"), want: false},
		{name: "non transient error", err: errors.New("x509: certificate signed by unknown authority"), want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isTransientTransportError(tc.err); got != tc.want {
				t.Fatalf("isTransientTransportError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestClientDo_RetriesGETNotPOSTOnHTTP2StreamRefused(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "2")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "5ms")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var getAttempts atomic.Int32
	var postAttempts atomic.Int32

	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet {
					if getAttempts.Add(1) == 1 {
						return nil, errors.New("stream error: stream ID 5; REFUSED_STREAM; received from peer")
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(`{"data":[]}`)),
						Request:    req,
					}, nil
				}
				postAttempts.Add(1)
				return nil, errors.New("stream error: stream ID 7; REFUSED_STREAM; received from peer")
			}),
		},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: testJWTPrivateKey(t),
	}

	if _, err := client.do(context.Background(), http.MethodGet, "/v1/apps", nil); err != nil {
		t.Fatalf("GET failed after transient HTTP/2 stream error: %v", err)
	}
	if got := getAttempts.Load(); got != 2 {
		t.Fatalf("GET attempts = %d, want 2", got)
	}

	if _, err := client.do(context.Background(), http.MethodPost, "/v1/apps", strings.NewReader(`{}`)); err == nil {
		t.Fatal("POST succeeded, want error")
	}
	if got := postAttempts.Load(); got != 1 {
		t.Fatalf("POST attempts = %d, want 1 (must not retry unsafe mutation on transport error)", got)
	}
}

func TestClientDo_429WithoutRetryAfterSetsDefaultCooldown(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_BASE_DELAY", "2s")
	t.Setenv("ASC_MAX_DELAY", "10s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	var siblingErr error
	var siblingDispatchedAt atomic.Int64

	synctest.Test(t, func(*testing.T) {
		start := time.Now()
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/apps/first":
				w.WriteHeader(http.StatusTooManyRequests)
			case "/v1/apps/sibling":
				siblingDispatchedAt.Store(int64(time.Since(start)))
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		client := &Client{
			httpClient: &http.Client{Transport: inProcessTransport(handler)},
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: testJWTPrivateKey(t),
		}

		_, _ = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/first", nil)
		_, siblingErr = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/sibling", nil)
	})

	if siblingErr != nil {
		t.Fatalf("sibling error: %v", siblingErr)
	}
	if got := time.Duration(siblingDispatchedAt.Load()); got < 2*time.Second {
		t.Fatalf("sibling dispatched after %s, want >= 2s default cooldown", got)
	}
}

func TestClientDo_CooldownWakeStaggerSpreadsConcurrentWaiters(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_BASE_DELAY", "2s")
	t.Setenv("ASC_MAX_DELAY", "10s")
	resetConfigCacheForTest()
	t.Cleanup(resetConfigCacheForTest)

	const workers = 12
	var mu sync.Mutex
	dispatched := make([]time.Duration, 0, workers)

	synctest.Test(t, func(*testing.T) {
		start := time.Now()
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/apps/first" {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			mu.Lock()
			dispatched = append(dispatched, time.Since(start))
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{}`)
		})

		client := &Client{
			httpClient: &http.Client{Transport: inProcessTransport(handler)},
			keyID:      "KEY123",
			issuerID:   "ISS456",
			privateKey: testJWTPrivateKey(t),
		}

		_, _ = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps/first", nil)

		var wg sync.WaitGroup
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, _ = client.do(context.Background(), http.MethodGet, fmt.Sprintf("https://api.appstoreconnect.apple.com/v1/apps/w%d", idx), nil)
			}(i)
		}
		wg.Wait()
	})

	if len(dispatched) != workers {
		t.Fatalf("dispatched count = %d, want %d", len(dispatched), workers)
	}
	unique := make(map[time.Duration]struct{}, workers)
	for _, d := range dispatched {
		if d < 2*time.Second || d > 2*time.Second+maxRateLimitCooldownStagger {
			t.Fatalf("worker dispatched at %s, want within [2s, %s]", d, 2*time.Second+maxRateLimitCooldownStagger)
		}
		unique[d] = struct{}{}
	}
	if len(unique) < 2 {
		t.Fatalf("expected staggered wake times across %d workers, got identical times: %v", workers, dispatched)
	}
}

func TestWaitRateLimitCooldownStaggerDeadlineAndCancel(t *testing.T) {
	expiredCtx, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
	defer cancelExpired()
	if err := waitRateLimitCooldownStagger(expiredCtx, time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitRateLimitCooldownStagger(expired) = %v, want context.DeadlineExceeded", err)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitRateLimitCooldownStagger(canceledCtx, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("waitRateLimitCooldownStagger(canceled) = %v, want context.Canceled", err)
	}
}

func TestWaitForRateLimitCooldownRechecksExtendedCooldownAfterStagger(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &Client{}
		start := time.Now()
		client.rateLimitUntil = start.Add(100 * time.Millisecond)

		done := make(chan error, 1)
		go func() {
			done <- client.waitForRateLimitCooldown(context.Background())
		}()

		// Advance past the initial 100ms cooldown so the waiter enters the stagger
		// window, then extend rateLimitUntil to simulate a sibling hitting another 429.
		time.Sleep(105 * time.Millisecond)
		synctest.Wait()

		extendedUntil := start.Add(700 * time.Millisecond)
		client.rateLimitMu.Lock()
		client.rateLimitUntil = extendedUntil
		client.rateLimitMu.Unlock()

		select {
		case err := <-done:
			t.Fatalf("waiter returned early (%v) before extended cooldown at %v", err, time.Since(start))
		default:
		}

		err := <-done
		if err != nil {
			t.Fatalf("waitForRateLimitCooldown() error = %v", err)
		}
		if time.Now().Before(extendedUntil) {
			t.Fatalf("waiter returned at %v, before extended cooldown %v", time.Since(start), extendedUntil.Sub(start))
		}
	})
}

func TestTransportPreservesOperatorConfiguredBuffersWithoutMutatingDefault(t *testing.T) {
	origDefault := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = origDefault })

	t.Run("preserves larger operator-configured buffers", func(t *testing.T) {
		custom := &http.Transport{
			ReadBufferSize:  128 * 1024,
			WriteBufferSize: 128 * 1024,
		}
		http.DefaultTransport = custom

		httpClient := newDefaultHTTPClient(DefaultTimeout)
		defaultTransport, ok := httpClient.Transport.(*http.Transport)
		if !ok {
			t.Fatalf("expected *http.Transport, got %T", httpClient.Transport)
		}
		if defaultTransport.ReadBufferSize != 128*1024 || defaultTransport.WriteBufferSize != 128*1024 {
			t.Fatalf("default transport buffers = (%d, %d), want preserved (131072, 131072)",
				defaultTransport.ReadBufferSize, defaultTransport.WriteBufferSize)
		}

		_, uploadTransport := newUploadTransport()
		if uploadTransport == nil {
			t.Fatal("expected non-nil owned upload *http.Transport")
		}
		if uploadTransport.ReadBufferSize != 128*1024 || uploadTransport.WriteBufferSize != 128*1024 {
			t.Fatalf("upload transport buffers = (%d, %d), want preserved (131072, 131072)",
				uploadTransport.ReadBufferSize, uploadTransport.WriteBufferSize)
		}
	})

	t.Run("raises small buffers on clones without mutating original transport", func(t *testing.T) {
		custom := &http.Transport{
			ReadBufferSize:  4 * 1024,
			WriteBufferSize: 4 * 1024,
		}
		http.DefaultTransport = custom

		httpClient := newDefaultHTTPClient(DefaultTimeout)
		defaultTransport := httpClient.Transport.(*http.Transport)
		if defaultTransport.ReadBufferSize < 32*1024 || defaultTransport.WriteBufferSize < 32*1024 {
			t.Fatalf("default transport buffers = (%d, %d), want >= 32 KiB",
				defaultTransport.ReadBufferSize, defaultTransport.WriteBufferSize)
		}

		_, uploadTransport := newUploadTransport()
		if uploadTransport.ReadBufferSize < 64*1024 || uploadTransport.WriteBufferSize < 64*1024 {
			t.Fatalf("upload transport buffers = (%d, %d), want >= 64 KiB",
				uploadTransport.ReadBufferSize, uploadTransport.WriteBufferSize)
		}

		if custom.ReadBufferSize != 4*1024 || custom.WriteBufferSize != 4*1024 {
			t.Fatalf("original transport was mutated to (%d, %d), want (4096, 4096)",
				custom.ReadBufferSize, custom.WriteBufferSize)
		}
	})
}

func TestVerifySourceFileChecksumsSinglePassErrorsAndSuccess(t *testing.T) {
	data := bytes.Repeat([]byte("asc-single-pass-checksum-test-"), 4096)
	filePath := filepath.Join(t.TempDir(), "app.ipa")
	if err := os.WriteFile(filePath, data, 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	md5Sum := md5.Sum(data)
	shaSum := sha256.Sum256(data)
	wantMD5 := hex.EncodeToString(md5Sum[:])
	wantSHA := hex.EncodeToString(shaSum[:])

	computed, err := VerifySourceFileChecksums(filePath, &Checksums{
		File:      &Checksum{Hash: wantMD5, Algorithm: ChecksumAlgorithmMD5},
		Composite: &Checksum{Hash: wantSHA, Algorithm: ChecksumAlgorithmSHA256},
	})
	if err != nil {
		t.Fatalf("VerifySourceFileChecksums() error: %v", err)
	}
	if computed.File == nil || computed.File.Hash != wantMD5 {
		t.Fatalf("computed.File = %+v, want %s", computed.File, wantMD5)
	}
	if computed.Composite == nil || computed.Composite.Hash != wantSHA {
		t.Fatalf("computed.Composite = %+v, want %s", computed.Composite, wantSHA)
	}

	if _, err := VerifySourceFileChecksums(filePath, &Checksums{
		File:      &Checksum{Hash: "bad", Algorithm: ChecksumAlgorithmMD5},
		Composite: &Checksum{Hash: "", Algorithm: ChecksumAlgorithmSHA256},
	}); err == nil || !strings.Contains(err.Error(), "file checksum mismatch") {
		t.Fatalf("expected file checksum mismatch precedence, got: %v", err)
	}

	if _, err := VerifySourceFileChecksums(filePath, &Checksums{
		File:      &Checksum{Hash: wantMD5, Algorithm: ChecksumAlgorithmMD5},
		Composite: &Checksum{Hash: "", Algorithm: ChecksumAlgorithmSHA256},
	}); err == nil || !strings.Contains(err.Error(), "composite checksum hash is missing") {
		t.Fatalf("expected composite checksum hash missing error, got: %v", err)
	}
}

func BenchmarkVerifySourceFileChecksumsDualAlgo(b *testing.B) {
	data := bytes.Repeat([]byte("0123456789abcdef"), 256*1024) // 4 MiB
	filePath := filepath.Join(b.TempDir(), "bench.ipa")
	if err := os.WriteFile(filePath, data, 0o600); err != nil {
		b.Fatalf("WriteFile() error: %v", err)
	}
	file, err := os.Open(filePath)
	if err != nil {
		b.Fatalf("Open() error: %v", err)
	}
	defer file.Close()

	md5Sum := md5.Sum(data)
	shaSum := sha256.Sum256(data)
	expected := &Checksums{
		File:      &Checksum{Hash: hex.EncodeToString(md5Sum[:]), Algorithm: ChecksumAlgorithmMD5},
		Composite: &Checksum{Hash: hex.EncodeToString(shaSum[:]), Algorithm: ChecksumAlgorithmSHA256},
	}

	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := VerifySourceFileChecksumsFromFile(file, expected); err != nil {
			b.Fatal(err)
		}
	}
}
