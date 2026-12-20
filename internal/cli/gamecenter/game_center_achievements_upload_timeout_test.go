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
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type achievementTimeoutTransport func(*http.Request) (*http.Response, error)

func (fn achievementTimeoutTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestAchievementImageUploadMarksOnlyUploadDeadline(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	imagePath := filepath.Join(t.TempDir(), "badge.png")
	if err := os.WriteFile(imagePath, []byte("fake-png"), 0o600); err != nil {
		t.Fatalf("write image: %v", err)
	}

	commands := []struct {
		name string
		make func(*shared.Deps) *ffcli.Command
	}{
		{name: "v1", make: newGameCenterAchievementImagesUploadCommand},
		{name: "v2", make: newGameCenterAchievementImagesV2UploadCommand},
	}

	for _, cmdCase := range commands {
		for _, tc := range []struct {
			name               string
			uploadExpired      bool
			wantUploadDeadline bool
		}{
			{name: "upload deadline expired", uploadExpired: true, wantUploadDeadline: true},
			{name: "request timeout with active upload context", uploadExpired: false, wantUploadDeadline: false},
		} {
			t.Run(cmdCase.name+"/"+tc.name, func(t *testing.T) {
				client, err := asc.NewClientWithHTTPClient("KEY123", "ISS456", keyPath, &http.Client{
					Transport: achievementTimeoutTransport(func(req *http.Request) (*http.Response, error) {
						return nil, context.DeadlineExceeded
					}),
				})
				if err != nil {
					t.Fatalf("new client: %v", err)
				}
				d := &shared.Deps{
					Client: func() (*asc.Client, error) { return client, nil },
					IO:     &shared.IO{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}},
					UploadTimeout: func(ctx context.Context) (context.Context, context.CancelFunc) {
						if tc.uploadExpired {
							return context.WithDeadline(ctx, time.Now().Add(-time.Second))
						}
						return context.WithTimeout(ctx, time.Minute)
					},
				}

				err = cmdCase.make(d).ParseAndRun(context.Background(), []string{
					"--localization-id", "loc-1",
					"--file", imagePath,
				})
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected context.DeadlineExceeded, got %v", err)
				}
				if got := errors.Is(err, asc.ErrUploadDeadline); got != tc.wantUploadDeadline {
					t.Fatalf("errors.Is(ErrUploadDeadline) = %t, want %t (err=%v)", got, tc.wantUploadDeadline, err)
				}
			})
		}
	}
}
