package app_events

import (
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

type appEventsRoundTripFunc func(*http.Request) (*http.Response, error)

func (f appEventsRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// Media App Store Connect is still processing when the wait runs out reports
// state_not_ready, like screenshot and preview uploads.
func TestAppEventMediaDeliveryTimeoutReportsStateNotReady(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		wait func(context.Context, *shared.Deps, *asc.Client) error
	}{
		{name: "screenshot", wait: func(ctx context.Context, d *shared.Deps, client *asc.Client) error {
			_, err := waitForAppEventScreenshotDelivery(ctx, d, client, "shot-1")
			return err
		}},
		{name: "video clip", wait: func(ctx context.Context, d *shared.Deps, client *asc.Client) error {
			_, err := waitForAppEventVideoClipDelivery(ctx, d, client, "clip-1")
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, err := asc.NewClientWithHTTPClient("KEY123", "issuer", keyPath, &http.Client{Transport: appEventsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					id := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
					body := `{"data":{"type":"x","id":"` + id + `","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
				})})
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				err = tc.wait(ctx, &shared.Deps{After: time.After}, client)
				diagnostic, ok := shared.DiagnosticFromError(err)
				if !errors.Is(err, context.DeadlineExceeded) || !ok || diagnostic.Code != shared.DiagnosticStateNotReady {
					t.Fatalf("error %v, diagnostic %+v (ok=%v), want state_not_ready", err, diagnostic, ok)
				}
			})
		})
	}
}
