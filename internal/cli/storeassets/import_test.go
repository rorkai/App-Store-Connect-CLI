package storeassets

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/assets"
)

func TestUploadPreviewKeepsNewerVideoFailureOverPreflightState(t *testing.T) {
	t.Setenv("ASC_BASE_DELAY", "1ms")
	setReads, detailReads := 0, 0
	client := importTestClient(t, exportRoundTripper(func(req *http.Request) (*http.Response, error) {
		body := ""
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/appPreviewSets/SET/appPreviews":
			setReads++
			stateB := ""
			if setReads == 2 {
				stateB = `,"videoDeliveryState":{"state":"FAILED","errors":[{"code":"VIDEO_INVALID","description":"unsupported codec"}]}`
			}
			body = `{"data":[` +
				`{"type":"appPreviews","id":"VIDEO_A","attributes":{"sourceFileChecksum":"a","assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"COMPLETE"}}},` +
				`{"type":"appPreviews","id":"VIDEO_B","attributes":{"sourceFileChecksum":"b","assetDeliveryState":{"state":"COMPLETE"}` + stateB + `}}]}`
		case "GET /v1/appPreviews/VIDEO_B":
			detailReads++
			if detailReads > 1 {
				return importTestResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"exceeded poll budget"}]}`), nil
			}
			body = `{"data":{"type":"appPreviews","id":"VIDEO_B","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			return importTestResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`), nil
		}
		return importTestResponse(http.StatusOK, body), nil
	}))

	ctx := asc.WithMediaPollInterval(context.Background(), time.Millisecond)
	tracked := assets.WithPreviewVideoStateTracking(ctx)
	processing := "PROCESSING"
	d := testDeps()
	plan := &ImportPlan{deps: d, previewGroups: map[string]*previewGroup{"en-US/IPHONE_65": {SetID: "SET"}}, Previews: []PreviewLayout{
		{Locale: "en-US", DeviceType: "IPHONE_65", existingID: "VIDEO_A", sourceChecksum: "a"},
		{Locale: "en-US", DeviceType: "IPHONE_65", existingID: "VIDEO_B", sourceChecksum: "b", observedVideoState: &asc.AppMediaVideoState{State: &processing}, PosterFrame: "00:00:02:00"},
	}}
	if err := plan.checkPreviewMatches(ctx, tracked, client); err != nil {
		t.Fatalf("checkPreviewMatches() error: %v", err)
	}
	if _, action, err := uploadPreview(ctx, tracked, d, client, "SET", plan.Previews[0]); err != nil || action != "skip" {
		t.Fatalf("preview A: action=%q err=%v", action, err)
	}
	_, _, err := uploadPreview(ctx, tracked, d, client, "SET", plan.Previews[1])
	if err == nil || !strings.Contains(err.Error(), "unsupported codec") {
		t.Fatalf("preview B err = %v, want Apple's video failure", err)
	}
	if detailReads != 1 {
		t.Fatalf("preview B detail reads = %d, want 1", detailReads)
	}
}

func importTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}
}

func importTestClient(t *testing.T, transport http.RoundTripper) *asc.Client {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "test-key.p8")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := asc.NewClientWithHTTPClient("KEY", "ISSUER", path, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// Catches a preview App Store Connect rejected being skipped as already
// uploaded because its checksum matches the local file.
func TestResolvePreviewMatchRejectsFailedPreview(t *testing.T) {
	failed := "FAILED"
	for _, video := range []*asc.AppMediaVideoState{{State: &failed}, {Errors: []asc.StateDetail{{Code: "VIDEO_INVALID"}}}} {
		existing := []asc.Resource[asc.AppPreviewAttributes]{{ID: "VIDEO", Attributes: asc.AppPreviewAttributes{
			SourceFileChecksum: "abc", VideoDeliveryState: video,
		}}}
		err := resolvePreviewMatch(context.Background(), testDeps(), nil, &PreviewLayout{FileName: "one.mov", checksum: "abc"}, existing)
		if err == nil || !strings.Contains(err.Error(), `asc video-previews delete --id "VIDEO" --confirm`) {
			t.Fatalf("err = %v, want the failed preview and its delete command", err)
		}
	}
}
