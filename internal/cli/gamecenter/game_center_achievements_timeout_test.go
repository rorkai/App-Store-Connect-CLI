package gamecenter

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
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

type gameCenterRoundTripFunc func(*http.Request) (*http.Response, error)

func (f gameCenterRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newGameCenterHTTPTestClient(t *testing.T, transport gameCenterRoundTripFunc) *asc.Client {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error: %v", err)
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if data == nil {
		t.Fatal("failed to encode PEM")
	}
	keyPath := filepath.Join(t.TempDir(), "key.p8")
	if err := os.WriteFile(keyPath, data, 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	client, err := asc.NewClientWithHTTPClient("KEY123", "ISS456", keyPath, &http.Client{Transport: transport})
	if err != nil {
		t.Fatalf("NewClientWithHTTPClient() error: %v", err)
	}
	return client
}

func gameCenterJSONResponse(body string) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     http.StatusText(http.StatusOK),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func TestGameCenterAchievementsListPaginateRequestTimeout(t *testing.T) {
	isolateGameCenterAuthEnv(t)
	t.Setenv("ASC_TIMEOUT_SECONDS", "")

	for _, timeout := range []string{"", "30s"} {
		t.Run("ASC_TIMEOUT="+timeout, func(t *testing.T) {
			t.Setenv("ASC_TIMEOUT", timeout)
			synctest.Test(t, func(t *testing.T) {
				client := newGameCenterHTTPTestClient(t, func(req *http.Request) (*http.Response, error) {
					switch req.URL.Path {
					case "/v1/apps/app-1/gameCenterDetail":
						return gameCenterJSONResponse(`{"data":{"type":"gameCenterDetails","id":"gc-detail-1"}}`)
					case "/v1/gameCenterDetails/gc-detail-1/gameCenterAchievements":
						select {
						case <-req.Context().Done():
							return nil, req.Context().Err()
						case <-time.After(16 * time.Second):
						}
						if req.URL.Query().Get("cursor") == "next" {
							return gameCenterJSONResponse(`{"data":[{"type":"gameCenterAchievements","id":"ach-2"}]}`)
						}
						return gameCenterJSONResponse(`{"data":[{"type":"gameCenterAchievements","id":"ach-1"}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/gameCenterDetails/gc-detail-1/gameCenterAchievements?cursor=next"}}`)
					default:
						return nil, fmt.Errorf("unexpected request path: %s", req.URL.Path)
					}
				})

				var out bytes.Buffer
				d := shared.DefaultDeps()
				d.IO = &shared.IO{Out: &out, ErrOut: &bytes.Buffer{}}
				d.Client = func() (*asc.Client, error) { return client, nil }

				cmd := newGameCenterAchievementsListCommand(d)
				err := cmd.ParseAndRun(t.Context(), []string{"--app", "app-1", "--paginate", "--output", "json"})
				if timeout != "" {
					if !errors.Is(err, context.DeadlineExceeded) || out.Len() != 0 {
						t.Fatalf("expected command timeout without partial output, got %v, %q", err, out.String())
					}
					return
				}
				if err != nil || !strings.Contains(out.String(), "ach-1") || !strings.Contains(out.String(), "ach-2") {
					t.Fatalf("expected both pages, got %v, %q", err, out.String())
				}
			})
		})
	}
}
