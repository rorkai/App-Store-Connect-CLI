package testflight

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type betaTestersRoundTripFunc func(*http.Request) (*http.Response, error)

func (f betaTestersRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestBetaTestersListPaginateRequestTimeout(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_TIMEOUT_SECONDS", "")

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error: %v", err)
	}
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write private key: %v", err)
	}

	for _, timeout := range []string{"", "30s"} {
		t.Run("ASC_TIMEOUT="+timeout, func(t *testing.T) {
			t.Setenv("ASC_TIMEOUT", timeout)
			synctest.Test(t, func(t *testing.T) {
				httpClient := &http.Client{
					Transport: betaTestersRoundTripFunc(func(req *http.Request) (*http.Response, error) {
						select {
						case <-req.Context().Done():
							return nil, req.Context().Err()
						case <-time.After(16 * time.Second):
						}
						body := `{"data":[{"type":"betaTesters","id":"tester-1","attributes":{"email":"one@example.com"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/betaTesters?cursor=next"}}`
						if req.URL.Query().Get("cursor") == "next" {
							body = `{"data":[{"type":"betaTesters","id":"tester-2","attributes":{"email":"two@example.com"}}]}`
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Status:     http.StatusText(http.StatusOK),
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
						}, nil
					}),
				}
				client, err := asc.NewClientWithHTTPClient("KEY123", "ISS456", keyPath, httpClient)
				if err != nil {
					t.Fatalf("NewClientWithHTTPClient() error: %v", err)
				}

				var out bytes.Buffer
				d := shared.DefaultDeps()
				d.IO = &shared.IO{Out: &out, ErrOut: &bytes.Buffer{}}
				d.Client = func() (*asc.Client, error) { return client, nil }
				cmd := newBetaTestersListCommand(d)
				err = cmd.ParseAndRun(t.Context(), []string{"--app", "123456789", "--paginate", "--output", "json"})
				if timeout != "" {
					if !errors.Is(err, context.DeadlineExceeded) || out.Len() != 0 {
						t.Fatalf("expected command timeout without partial output, got %v, %q", err, out.String())
					}
					return
				}
				if err != nil || !strings.Contains(out.String(), "tester-1") || !strings.Contains(out.String(), "tester-2") {
					t.Fatalf("expected both pages, got %v, %q", err, out.String())
				}
			})
		})
	}
}
