package storekit

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

func TestReadPNGValidatesDocumentedImageRequirements(t *testing.T) {
	valid := writeTestPNG(t, image.Rect(0, 0, 3840, 160), color.NRGBA{R: 20, G: 30, B: 40, A: 255})
	if _, err := readPNG(valid, storekitapi.ImageSizeFull); err != nil {
		t.Fatalf("readPNG(valid) error = %v", err)
	}

	wrongSize := writeTestPNG(t, image.Rect(0, 0, 100, 100), color.NRGBA{A: 255})
	if _, err := readPNG(wrongSize, storekitapi.ImageSizeFull); err == nil || !strings.Contains(err.Error(), "3840 pixels wide") {
		t.Fatalf("readPNG(wrong size) error = %v", err)
	}
	if _, err := readPNG(wrongSize, storekitapi.ImageSizeUniversalAsset); err == nil || !strings.Contains(err.Error(), "5244x2950") {
		t.Fatalf("readPNG(wrong universal asset size) error = %v", err)
	}

	transparent := writeTestPNG(t, image.Rect(0, 0, 1024, 1024), color.NRGBA{R: 20, A: 100})
	if _, err := readPNG(transparent, storekitapi.ImageSizeBulletPoint); err == nil || !strings.Contains(err.Error(), "must not contain transparency") {
		t.Fatalf("readPNG(transparent) error = %v", err)
	}
}

func TestPerformanceWaitFailsWhenAppleReportsFail(t *testing.T) {
	failed := &storekitapi.PerformanceTestResult{RequestID: "request-1", Result: "FAIL"}
	if err := performanceResultError(failed); err == nil || !strings.Contains(err.Error(), "request-1") {
		t.Fatalf("performanceResultError(FAIL) = %v", err)
	}
	passed := &storekitapi.PerformanceTestResult{RequestID: "request-2", Result: "PASS"}
	if err := performanceResultError(passed); err != nil {
		t.Fatalf("performanceResultError(PASS) = %v", err)
	}
	missing := &storekitapi.PerformanceTestResult{RequestID: "request-3"}
	if err := performanceResultError(missing); err == nil || !strings.Contains(err.Error(), "no known result") {
		t.Fatalf("performanceResultError(missing result) = %v, want an error", err)
	}
}

type performanceRoundTripFunc func(*http.Request) (*http.Response, error)

func (f performanceRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestWaitForPerformancePollsAtInterval(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	results := []string{"PENDING", "PENDING", "PASS"}
	requests := 0
	client, err := storekitapi.NewClient(storekitapi.Credentials{
		KeyID: "STOREKIT_KEY", IssuerID: "STOREKIT_ISSUER", BundleID: "com.example.app",
		PrivateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	}, storekitapi.Sandbox, storekitapi.WithTransport(performanceRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/inApps/v1/messaging/performanceTest/result/request-1" {
			t.Errorf("path = %q", r.URL.Path)
		}
		body := fmt.Sprintf(`{"result":%q}`, results[min(requests, len(results)-1)])
		requests++
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})))
	if err != nil {
		t.Fatal(err)
	}

	d := &shared.Deps{
		IO:      &shared.IO{Out: io.Discard, ErrOut: io.Discard},
		Timeout: shared.ContextWithTimeout,
		After:   time.After,
	}
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		result, err := waitForPerformance(context.Background(), d, client, "request-1", 30*time.Second, time.Hour)
		if err != nil {
			t.Fatalf("waitForPerformance() error: %v", err)
		}
		if result.Result != "PASS" || result.RequestID != "request-1" {
			t.Fatalf("result = %+v, want PASS for request-1", result)
		}
		if waited := time.Since(started); waited != time.Minute || requests != 3 {
			t.Fatalf("waited %s over %d requests, want 1m0s over 3", waited, requests)
		}
	})
}

func writeTestPNG(t *testing.T, bounds image.Rectangle, fill color.NRGBA) string {
	t.Helper()
	img := image.NewNRGBA(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			img.SetNRGBA(x, y, fill)
		}
	}
	path := filepath.Join(t.TempDir(), "image.png")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, img); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}
