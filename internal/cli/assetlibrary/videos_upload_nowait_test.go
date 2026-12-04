package assetlibrary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func setupNoWaitVideoFixture(t *testing.T) (string, []byte) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ffprobe fixture")
	}
	dir := t.TempDir()
	videoPath := filepath.Join(dir, "video.mp4")
	content := []byte("bounded video fixture")
	if err := os.WriteFile(videoPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	probe := `#!/bin/sh
printf '%s' '{"streams":[{"codec_type":"video","codec_name":"h264","width":1920,"height":1280,"avg_frame_rate":"30/1"}],"format":{"duration":"5","format_name":"mov,mp4,m4a,3gp,3g2,mj2","tags":{"major_brand":"isom"}}}'
`
	if err := os.WriteFile(filepath.Join(dir, "ffprobe"), []byte(probe), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return videoPath, content
}

func TestVideosUploadNoWaitSkipsPolling(t *testing.T) {
	videoPath, content := setupNoWaitVideoFixture(t)

	var transferred []byte
	uploadServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Errorf("unexpected upload method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var err error
		transferred, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upload body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer uploadServer.Close()

	var calls []string
	var pollGets int
	client := manifestTestClient(t, manifestRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.Method+" "+req.URL.Path)
		jsonResp := func(status int, body string) (*http.Response, error) {
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/appAssetLibraryRefData":
			return jsonResp(http.StatusOK, `{"data":[{"attributes":{"videoSpecs":[{"dimensions":{"minWidth":1920,"maxWidth":3840,"minHeight":1280,"maxHeight":2560},"aspectRatio":"3:2","compatiblePlacementTypes":["APP_STORE_SEARCH_RESULTS_ASSET"],"frameRates":[{"minFps":30,"maxFps":30}],"duration":{"min":"PT5S","max":"PT30S"},"fileExtensions":[".mp4"],"mimeTypes":["video/mp4"],"maxFileSize":524288000}]}}]}`)
		case "POST /v1/appAssetLibraryVideos":
			return jsonResp(http.StatusCreated, `{"data":{"id":"video-1","type":"appAssetLibraryVideos","attributes":{"state":"AWAITING_UPLOAD","uploadOperations":[{"method":"PUT","url":"`+uploadServer.URL+`/video","offset":0,"length":21}]}}}`)
		case "PATCH /v1/appAssetLibraryVideos/video-1":
			return jsonResp(http.StatusOK, `{"data":{"id":"video-1","type":"appAssetLibraryVideos","attributes":{"state":"UPLOAD_COMPLETE","specId":"spec-1"}}}`)
		case "GET /v1/appAssetLibraryVideos/video-1":
			pollGets++
			return jsonResp(http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected poll"}]}`)
		default:
			return jsonResp(http.StatusNotFound, `{"errors":[{"status":"404","detail":"unexpected route"}]}`)
		}
	}))

	var stdout, stderr bytes.Buffer
	d := &shared.Deps{
		IO:     &shared.IO{Out: &stdout, ErrOut: &stderr},
		Client: func() (*asc.Client, error) { return client, nil },
		Timeout: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, 5*time.Second)
		},
		ResolveTimeout: shared.ResolveTimeoutSetting,
	}

	cmd := videosUploadCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--library-id", "library-1", "--file", videoPath, "--no-wait", "--output", "json"}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if err := cmd.Exec(context.Background(), cmd.FlagSet.Args()); err != nil {
		t.Fatalf("Exec() error = %v, stderr = %q", err, stderr.String())
	}

	if pollGets != 0 {
		t.Fatalf("polling GET requests = %d, want 0 (calls=%v)", pollGets, calls)
	}
	if string(transferred) != string(content) {
		t.Fatalf("transferred = %q, want %q", transferred, content)
	}
	var got asc.AssetLibraryVideoUploadResult
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout %q: %v", stdout.String(), err)
	}
	if !got.Uploaded || got.Ready || got.VideoID != "video-1" || got.State != "UPLOAD_COMPLETE" || got.SpecID != "spec-1" {
		t.Fatalf("receipt = %+v", got)
	}
}

func TestVideosUploadNoWaitRejectsPollInterval(t *testing.T) {
	var stdout, stderr bytes.Buffer
	d := &shared.Deps{
		IO: &shared.IO{Out: &stdout, ErrOut: &stderr},
	}

	cmd := videosUploadCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--library-id", "library-1", "--file", "./video.mp4", "--no-wait", "--poll-interval", "5s"}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	err := cmd.Exec(context.Background(), cmd.FlagSet.Args())
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("Exec() err = %v, want flag.ErrHelp", err)
	}
	if stdout.String() != "" {
		t.Fatalf("expected empty stdout, got %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "--no-wait cannot be combined with --poll-interval") {
		t.Fatalf("stderr = %q, want conflict message", stderr.String())
	}
}

func TestVideosUploadNoWaitCommitFailures(t *testing.T) {
	tests := []struct {
		name      string
		patchBody string
		wantPhase string
		wantState string
	}{
		{
			name:      "patch returns FAILED state",
			patchBody: `{"data":{"id":"video-1","type":"appAssetLibraryVideos","attributes":{"state":"FAILED"}}}`,
			wantPhase: "processing",
			wantState: "FAILED",
		},
		{
			name:      "patch returns malformed json",
			patchBody: `{"data":`,
			wantPhase: "commit",
			wantState: "AWAITING_UPLOAD",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			videoPath, _ := setupNoWaitVideoFixture(t)

			uploadServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				w.WriteHeader(http.StatusOK)
			}))
			defer uploadServer.Close()

			client := manifestTestClient(t, manifestRoundTrip(func(req *http.Request) (*http.Response, error) {
				jsonResp := func(status int, body string) (*http.Response, error) {
					return &http.Response{
						StatusCode: status,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
					}, nil
				}
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/appAssetLibraryRefData":
					return jsonResp(http.StatusOK, `{"data":[{"attributes":{"videoSpecs":[{"dimensions":{"minWidth":1920,"maxWidth":3840,"minHeight":1280,"maxHeight":2560},"aspectRatio":"3:2","compatiblePlacementTypes":["APP_STORE_SEARCH_RESULTS_ASSET"],"frameRates":[{"minFps":30,"maxFps":30}],"duration":{"min":"PT5S","max":"PT30S"},"fileExtensions":[".mp4"],"mimeTypes":["video/mp4"],"maxFileSize":524288000}]}}]}`)
				case "POST /v1/appAssetLibraryVideos":
					return jsonResp(http.StatusCreated, `{"data":{"id":"video-1","type":"appAssetLibraryVideos","attributes":{"state":"AWAITING_UPLOAD","uploadOperations":[{"method":"PUT","url":"`+uploadServer.URL+`/video","offset":0,"length":21}]}}}`)
				case "PATCH /v1/appAssetLibraryVideos/video-1":
					return jsonResp(http.StatusOK, tc.patchBody)
				default:
					return jsonResp(http.StatusNotFound, `{"errors":[{"status":"404","detail":"unexpected route"}]}`)
				}
			}))

			var stdout, stderr bytes.Buffer
			d := &shared.Deps{
				IO:     &shared.IO{Out: &stdout, ErrOut: &stderr},
				Client: func() (*asc.Client, error) { return client, nil },
				Timeout: func(ctx context.Context) (context.Context, context.CancelFunc) {
					return context.WithTimeout(ctx, 5*time.Second)
				},
				ResolveTimeout: shared.ResolveTimeoutSetting,
			}

			cmd := videosUploadCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse([]string{"--library-id", "library-1", "--file", videoPath, "--no-wait", "--output", "json"}); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			if err := cmd.Exec(context.Background(), cmd.FlagSet.Args()); err == nil {
				t.Fatalf("expected error, got nil (stdout=%q)", stdout.String())
			}

			var got asc.AssetLibraryVideoUploadResult
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("unmarshal stdout %q: %v", stdout.String(), err)
			}
			if got.VideoID != "video-1" || got.FailedPhase != tc.wantPhase || got.State != tc.wantState {
				t.Fatalf("receipt = %+v, want video-1 phase=%q state=%q", got, tc.wantPhase, tc.wantState)
			}
		})
	}
}
