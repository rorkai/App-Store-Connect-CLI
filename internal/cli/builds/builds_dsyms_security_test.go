package builds

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

func TestDownloadDSYMRefusesRedirectWithoutForwardingReferer(t *testing.T) {
	var redirectedRequests atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectedRequests.Add(1)
		t.Errorf("redirect target received request with referer %q", r.Referer())
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/capture", http.StatusFound)
	}))
	defer source.Close()

	_, _, err := downloadDSYMInRoot(
		context.Background(),
		dsymDownloadTestDeps(source.Client().Transport),
		source.URL+"/symbols?Signature=signed-secret",
		openDSYMTestRoot(t, t.TempDir()),
		"symbols.zip",
	)
	if err == nil {
		t.Fatal("expected redirect response to fail")
	}
	if got := redirectedRequests.Load(); got != 0 {
		t.Fatalf("redirect target received %d requests, want 0", got)
	}
	if strings.Contains(err.Error(), "signed-secret") {
		t.Fatalf("redirect error leaked signed query: %v", err)
	}
}

func TestDownloadDSYMSanitizesTransportErrorAndPreservesCause(t *testing.T) {
	sentinel := errors.New("dial failed for https://download.example/file?Signature=signed-secret")
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, sentinel
	})

	_, _, err := downloadDSYMInRoot(
		context.Background(),
		dsymDownloadTestDeps(transport),
		"https://download.example/file?Signature=signed-secret",
		openDSYMTestRoot(t, t.TempDir()),
		"symbols.zip",
	)
	if err == nil {
		t.Fatal("expected transport error")
	}
	if strings.Contains(err.Error(), "signed-secret") || strings.Contains(err.Error(), "Signature") {
		t.Fatalf("transport error leaked signed query: %v", err)
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("transport cause was not preserved: %v", err)
	}
}

func TestDownloadDSYMDoesNotWriteRedirectOrErrorBody(t *testing.T) {
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusForbidden,
			Status:     "403 Forbidden",
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("signed-secret")),
		}, nil
	})

	dest := filepath.Join(t.TempDir(), "symbols.zip")
	if _, _, err := downloadDSYMInRoot(context.Background(), dsymDownloadTestDeps(transport), "https://download.example/file", openDSYMTestRoot(t, filepath.Dir(dest)), filepath.Base(dest)); err == nil {
		t.Fatal("expected HTTP error")
	}
}

func TestDownloadDSYMInRootStreamsSHA256WithoutRereadingDisk(t *testing.T) {
	payload := []byte("dsym-archive-bytes")
	sumBytes := sha256.Sum256(payload)
	wantSum := hex.EncodeToString(sumBytes[:])

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	deps := dsymDownloadTestDeps(server.Client().Transport)

	written, sum, err := downloadDSYMInRoot(
		context.Background(),
		deps,
		server.URL+"/symbols.dSYM.zip",
		openDSYMTestRoot(t, t.TempDir()),
		"symbols.dSYM.zip",
	)
	if err != nil {
		t.Fatalf("downloadDSYMInRoot() error = %v", err)
	}
	if written != int64(len(payload)) {
		t.Fatalf("downloadDSYMInRoot() written = %d, want %d", written, len(payload))
	}
	if sum != wantSum {
		t.Fatalf("downloadDSYMInRoot() sha256 = %q, want %q", sum, wantSum)
	}

	savedSize, savedSum, skipped, err := saveOneDSYMInRoot(
		context.Background(),
		deps,
		server.URL+"/symbols.dSYM.zip",
		openDSYMTestRoot(t, t.TempDir()),
		"symbols.dSYM.zip",
	)
	if err != nil {
		t.Fatalf("saveOneDSYMInRoot() error = %v", err)
	}
	if skipped {
		t.Fatal("saveOneDSYMInRoot() skipped = true, want false")
	}
	if savedSize != int64(len(payload)) {
		t.Fatalf("saveOneDSYMInRoot() size = %d, want %d", savedSize, len(payload))
	}
	if savedSum != wantSum {
		t.Fatalf("saveOneDSYMInRoot() sha256 = %q, want %q", savedSum, wantSum)
	}
}

func openDSYMTestRoot(t *testing.T, dir string) rootfs.Root {
	t.Helper()
	root, err := rootfs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}
