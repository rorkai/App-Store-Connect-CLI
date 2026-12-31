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

// Catches a preview App Store Connect rejects after preflight being reported
// as skipped when its poster frame needs no update.
func TestUnchangedPreviewRejectedAfterPreflightFails(t *testing.T) {
	const failed, processing, omitted = `,"videoDeliveryState":{"state":"FAILED"}`, `,"videoDeliveryState":{"state":"PROCESSING"}`, ""
	for _, tc := range []struct {
		name   string
		states []string // one per read of the preview set
	}{
		{"before any write", []string{failed}},
		{"before the receipt", []string{processing, failed}},
		{"while another preview was handled", []string{processing, failed, omitted}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			client := importTestClient(t, exportRoundTripper(func(*http.Request) (*http.Response, error) {
				state := tc.states[reads]
				reads++
				return importTestResponse(http.StatusOK, `{"data":[{"type":"appPreviews","id":"OTHER","attributes":{"sourceFileChecksum":"b"}},{"type":"appPreviews","id":"VIDEO","attributes":{"sourceFileChecksum":"a"`+state+`}}]}`), nil
			}))
			ctx := assets.WithPreviewVideoStateTracking(context.Background())
			preview := PreviewLayout{Locale: "en-US", DeviceType: "IPHONE_65", FileName: "one.mov", existingID: "VIDEO", sourceChecksum: "a"}
			plan := &ImportPlan{deps: testDeps(), previewGroups: map[string]*previewGroup{"en-US/IPHONE_65": {SetID: "SET"}}, Previews: []PreviewLayout{preview}}
			err := plan.checkPreviewMatches(ctx, ctx, client)
			if len(tc.states) == 3 {
				other := PreviewLayout{existingID: "OTHER", sourceChecksum: "b"}
				if _, _, err := uploadPreview(ctx, ctx, plan.deps, client, "SET", other); err != nil {
					t.Fatal(err)
				}
			}
			if len(tc.states) > 1 {
				if err != nil {
					t.Fatal(err)
				}
				_, _, err = uploadPreview(ctx, ctx, plan.deps, client, "SET", preview)
			}
			if err == nil || !strings.Contains(err.Error(), "was rejected") {
				t.Fatalf("err = %v, want the rejected preview", err)
			}
		})
	}
}

// Catches a poster frame file applied to another video, ignored after a folder
// change, or chosen silently from two that disagree.
func TestReadPreviewsPosterFrameOwner(t *testing.T) {
	const suffix = ".poster_frame.txt"
	for _, tc := range []struct {
		name, wantErr string
		videos        []string
		posters, want map[string]string
	}{
		{
			name: "names stay unique over the whole folder", videos: []string{"demo.mov", "demo.mp4", "demo.mov.mp4"},
			posters: map[string]string{"demo.mov": "00:00:01:00", "demo.mov.mp4": "00:00:02:00"},
			want:    map[string]string{"demo.mov": "00:00:01:00", "demo.mov.mp4": "00:00:02:00"},
		},
		{
			name: "file kept after its sibling is removed", videos: []string{"demo.mov"},
			posters: map[string]string{"demo.mov": "00:00:01:00"}, want: map[string]string{"demo.mov": "00:00:01:00"},
		},
		{
			name: "older file fits two videos", videos: []string{"demo.mov", "demo.mp4"},
			posters: map[string]string{"demo": "00:00:01:00"}, wantErr: "fits more than one video",
		},
		{
			name: "two files disagree", videos: []string{"demo.mov"},
			posters: map[string]string{"demo": "00:00:01:00", "demo.mov": "00:00:02:00"},
			wantErr: "poster frames demo.poster_frame.txt and demo.mov.poster_frame.txt",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "app_previews", "en-US", "iphone_65")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{}
			for _, video := range tc.videos {
				files[video] = "video"
				if frame := tc.want[video]; frame != "" && len(tc.videos) > 1 && posterFrameFile(video, tc.videos) != video+suffix {
					t.Errorf("poster frame file of %s = %s", video, posterFrameFile(video, tc.videos))
				}
			}
			for poster, frame := range tc.posters {
				files[poster+suffix] = frame
			}
			for name, content := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			previews, err := ReadPreviews(root)
			defer ClosePreviews(previews)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, preview := range previews {
				if preview.PosterFrame != tc.want[preview.FileName] {
					t.Errorf("poster frame of %s = %q, want %q", preview.FileName, preview.PosterFrame, tc.want[preview.FileName])
				}
			}
		})
	}
}
