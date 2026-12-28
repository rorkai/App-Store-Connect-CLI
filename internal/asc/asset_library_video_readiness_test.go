package asc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCreativeVideoPlacementReadinessPreservesStandaloneUploads(t *testing.T) {
	for _, tc := range []struct {
		name                                                   string
		placement                                              bool
		category, assetField, frameState, frameCode, wantError string
		polls                                                  int
	}{
		{name: "standalone waits for URI", assetField: `,"videoAsset":null`, polls: 2},
		{name: "standalone different requested poster", assetField: `,"videoAsset":"https://video.example/v.mp4"`, frameCode: "00:00:01:00", wantError: "poster frame 00:00:01:00 instead of the requested 00:00:00:00", polls: 1},
		{name: "creative explicit null", placement: true, assetField: `,"videoAsset":null`, polls: 1},
		{name: "creative missing field waits", placement: true, polls: 2},
		{name: "creative empty string waits", placement: true, assetField: `,"videoAsset":""`, polls: 2},
		{name: "creative poster processing waits", placement: true, assetField: `,"videoAsset":null`, frameState: "PROCESSING", polls: 2},
		{name: "native preview keeps URI readiness", placement: true, category: "APP_SCREENSHOTS_AND_PREVIEWS", assetField: `,"videoAsset":null`, polls: 2},
		{name: "missing poster identity", placement: true, assetField: `,"videoAsset":null`, frameCode: "missing", wantError: "poster identity is unavailable", polls: 1},
		{name: "failed poster", placement: true, assetField: `,"videoAsset":null`, frameState: "FAILED", wantError: "preview frame reached FAILED", polls: 1},
		{name: "different requested poster", placement: true, assetField: `,"videoAsset":null`, frameCode: "00:00:01:00", wantError: "poster frame 00:00:01:00 instead of the requested 00:00:00:00", polls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(SetMediaPollIntervalsForTest(time.Nanosecond, time.Nanosecond))
			var transfers atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, _ := io.ReadAll(r.Body)
				if r.Method != "PUT" || string(data) != "abc" {
					t.Errorf("transfer %s %q", r.Method, data)
				}
				transfers.Add(1)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			resource := func(asset, state, code string) string {
				if state == "" {
					state = "COMPLETE"
				}
				if code == "" {
					code = "00:00:00:00"
				}
				codeField := fmt.Sprintf(`,"previewFrameTimeCode":%q`, code)
				if code == "missing" {
					codeField = ""
				}
				return fmt.Sprintf(`{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"PREPARE_FOR_SUBMISSION","specId":"video-spec"%s%s,"previewFrameImage":{"state":{"state":%q},"image":{"width":176,"height":144}}}}}`, asset, codeField, state)
			}
			response := func(status int, body string) *http.Response {
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
			}
			calls := []string{}
			client := newTestClient(t, func(r *http.Request) { calls = append(calls, r.Method+" "+r.URL.Path) },
				response(201, fmt.Sprintf(`{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"uploadOperations":[{"method":"PUT","url":%q,"length":3,"offset":0}]}}}`, server.URL)),
				response(200, `{"data":{"id":"video1"}}`),
				response(200, resource(tc.assetField, tc.frameState, tc.frameCode)),
				response(200, resource(`,"videoAsset":"https://example.invalid/video.mp4"`, "COMPLETE", "00:00:00:00")))
			ctx := context.Background()
			if tc.placement {
				ctx = WithCreativeVideoPlacementReadiness(ctx)
			}
			category := tc.category
			if category == "" {
				category = "CREATIVE_ASSETS"
			}
			file := createTempAssetFile(t, []byte("abc"))
			defer file.Close()
			var stderr strings.Builder
			result, err := client.UploadAssetLibraryVideoWithCategory(ctx, &stderr, "library", "clip.mp4", file, 3, category, "", "00:00:00:00", nil)
			if (tc.wantError == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("err=%v want=%q", err, tc.wantError)
			}
			if !strings.Contains(stderr.String(), "Video video1 uploaded; waiting for App Store Connect processing") {
				t.Fatalf("stderr = %q, want a processing wait notice naming the video", stderr.String())
			}
			if result.VideoID != "video1" || !result.Uploaded || result.Ready != (err == nil) || len(calls) != 2+tc.polls || transfers.Load() != 1 {
				t.Fatalf("result=%+v calls=%v transfers=%d", result, calls, transfers.Load())
			}
		})
	}
}

func TestUploadAssetLibraryVideoNoWaitCommitValidation(t *testing.T) {
	tests := []struct {
		name         string
		timeCode     string
		patchBody    string
		getBody      string
		wantErr      string
		wantPhase    UploadPhase
		wantUploaded bool
		wantState    string
		wantSpecID   string
		wantCalls    int
	}{
		{
			name:      "malformed patch json",
			patchBody: `{"data":`,
			wantErr:   "parse video commit video1",
			wantPhase: UploadPhaseCommit,
		},
		{
			name:      "mismatched id",
			patchBody: `{"data":{"type":"appAssetLibraryVideos","id":"video-other","attributes":{"state":"UPLOAD_COMPLETE"}}}`,
			wantErr:   "does not identify reserved video video1",
			wantPhase: UploadPhaseCommit,
		},
		{
			name:      "mismatched type",
			patchBody: `{"data":{"type":"appAssetLibraryImages","id":"video1","attributes":{"state":"UPLOAD_COMPLETE"}}}`,
			wantErr:   "does not identify reserved video video1",
			wantPhase: UploadPhaseCommit,
		},
		{
			name:         "failed video state",
			patchBody:    `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"FAILED"}}}`,
			wantErr:      "processing reached FAILED",
			wantPhase:    UploadPhaseProcessing,
			wantUploaded: true,
		},
		{
			name:         "failed preview frame state with time code",
			timeCode:     "00:00:03:00",
			patchBody:    `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"UPLOAD_COMPLETE","previewFrameImage":{"state":{"state":"FAILED"}}}}}`,
			wantErr:      "preview frame reached FAILED",
			wantPhase:    UploadPhaseProcessing,
			wantUploaded: true,
		},
		{
			name:      "stale awaiting upload state",
			patchBody: `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"AWAITING_UPLOAD"}}}`,
			wantErr:   "upload commit not confirmed",
			wantPhase: UploadPhaseCommit,
		},
		{
			name:         "omitted patch state confirmed by single fallback get",
			patchBody:    `{"data":{"type":"appAssetLibraryVideos","id":"video1"}}`,
			getBody:      `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"UPLOAD_COMPLETE","specId":"video-spec"}}}`,
			wantUploaded: true,
			wantState:    "UPLOAD_COMPLETE",
			wantSpecID:   "video-spec",
			wantCalls:    3,
		},
		{
			name:      "omitted patch state fallback get awaiting upload",
			patchBody: `{"data":{"type":"appAssetLibraryVideos","id":"video1"}}`,
			getBody:   `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"AWAITING_UPLOAD"}}}`,
			wantErr:   "upload commit not confirmed",
			wantPhase: UploadPhaseCommit,
			wantCalls: 3,
		},
		{
			name:      "omitted patch state fallback get omits state",
			patchBody: `{"data":{"type":"appAssetLibraryVideos","id":"video1"}}`,
			getBody:   `{"data":{"type":"appAssetLibraryVideos","id":"video1"}}`,
			wantErr:   "upload commit not confirmed",
			wantPhase: UploadPhaseCommit,
			wantCalls: 3,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()

			response := func(status int, body string) *http.Response {
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
			}
			responses := []*http.Response{
				response(201, fmt.Sprintf(`{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"AWAITING_UPLOAD","uploadOperations":[{"method":"PUT","url":%q,"length":3,"offset":0}]}}}`, server.URL)),
				response(200, tc.patchBody),
			}
			if tc.getBody != "" {
				responses = append(responses, response(200, tc.getBody))
			}
			calls := []string{}
			client := newTestClient(t, func(r *http.Request) { calls = append(calls, r.Method+" "+r.URL.Path) }, responses...)

			file := createTempAssetFile(t, []byte("abc"))
			defer file.Close()

			ctx := WithAssetLibraryVideoNoWait(context.Background())

			result, err := client.UploadAssetLibraryVideoWithCategory(ctx, io.Discard, "library", "clip.mp4", file, 3, "CREATIVE_ASSETS", "", tc.timeCode, nil)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				if UploadPhaseOf(err) != tc.wantPhase || result.FailedPhase != string(tc.wantPhase) {
					t.Fatalf("phase = %q / result.FailedPhase = %q, want %q", UploadPhaseOf(err), result.FailedPhase, tc.wantPhase)
				}
			}
			if result.Uploaded != tc.wantUploaded {
				t.Fatalf("result.Uploaded = %v, want %v", result.Uploaded, tc.wantUploaded)
			}
			if tc.wantState != "" && result.State != tc.wantState {
				t.Fatalf("result.State = %q, want %q", result.State, tc.wantState)
			}
			if tc.wantSpecID != "" && result.SpecID != tc.wantSpecID {
				t.Fatalf("result.SpecID = %q, want %q", result.SpecID, tc.wantSpecID)
			}
			wantCalls := tc.wantCalls
			if wantCalls == 0 {
				wantCalls = 2
			}
			if len(calls) != wantCalls {
				t.Fatalf("calls = %v, want %d calls", calls, wantCalls)
			}
		})
	}
}

func TestUploadAssetLibraryVideoCommitReadBackRecovery(t *testing.T) {
	tests := []struct {
		name         string
		getBody      string
		wantErr      string
		wantPhase    UploadPhase
		wantUploaded bool
		wantState    string
	}{
		{
			name:         "recovers when read-back confirms upload",
			getBody:      `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"UPLOAD_COMPLETE","specId":"spec-1"}}}`,
			wantUploaded: true,
			wantState:    "UPLOAD_COMPLETE",
		},
		{
			name:         "reports processing failure when read-back is FAILED",
			getBody:      `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"FAILED"}}}`,
			wantErr:      "processing reached FAILED",
			wantPhase:    UploadPhaseProcessing,
			wantUploaded: true,
			wantState:    "FAILED",
		},
		{
			name:      "keeps commit error when read-back is AWAITING_UPLOAD",
			getBody:   `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"AWAITING_UPLOAD"}}}`,
			wantErr:   "commit video video1",
			wantPhase: UploadPhaseCommit,
			wantState: "AWAITING_UPLOAD",
		},
		{
			name:      "keeps commit error when read-back identity mismatches",
			getBody:   `{"data":{"type":"appAssetLibraryImages","id":"video1","attributes":{"state":"UPLOAD_COMPLETE"}}}`,
			wantErr:   "commit video video1",
			wantPhase: UploadPhaseCommit,
			wantState: "AWAITING_UPLOAD",
		},
		{
			name:      "keeps commit error when read-back returns unrecognized state",
			getBody:   `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"UNKNOWN_FUTURE_STATE"}}}`,
			wantErr:   "commit video video1",
			wantPhase: UploadPhaseCommit,
			wantState: "AWAITING_UPLOAD",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()

			response := func(status int, body string) *http.Response {
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
			}
			var calls []string
			client := newTestClient(
				t,
				func(r *http.Request) { calls = append(calls, r.Method+" "+r.URL.Path) },
				response(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"AWAITING_UPLOAD","uploadOperations":[{"method":"PUT","url":%q,"length":3,"offset":0}]}}}`, server.URL)),
				response(http.StatusBadGateway, `{"errors":[{"status":"502","code":"BAD_GATEWAY","title":"Bad Gateway"}]}`),
				response(http.StatusOK, tc.getBody),
			)

			file := createTempAssetFile(t, []byte("abc"))
			defer file.Close()

			ctx := WithAssetLibraryVideoNoWait(context.Background())
			result, err := client.UploadAssetLibraryVideoWithCategory(ctx, io.Discard, "library", "clip.mp4", file, 3, "CREATIVE_ASSETS", "", "", nil)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				if UploadPhaseOf(err) != tc.wantPhase || result.FailedPhase != string(tc.wantPhase) {
					t.Fatalf("phase = %q / result.FailedPhase = %q, want %q", UploadPhaseOf(err), result.FailedPhase, tc.wantPhase)
				}
			}
			if result.Uploaded != tc.wantUploaded {
				t.Fatalf("result.Uploaded = %v, want %v", result.Uploaded, tc.wantUploaded)
			}
			if tc.wantState != "" && result.State != tc.wantState {
				t.Fatalf("result.State = %q, want %q", result.State, tc.wantState)
			}
			if len(calls) != 3 || calls[2] != "GET /v1/appAssetLibraryVideos/video1" {
				t.Fatalf("calls = %v, want POST, PATCH, GET", calls)
			}
		})
	}

	t.Run("preserves context cancellation during recovery GET", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusNoContent)
		}))
		defer server.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var step atomic.Int32
		client := newTestClient(t, nil, jsonResponse(http.StatusOK, `{}`))
		client.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch step.Add(1) {
			case 1:
				return &http.Response{
					StatusCode: http.StatusCreated,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(fmt.Sprintf(`{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"AWAITING_UPLOAD","uploadOperations":[{"method":"PUT","url":%q,"length":3,"offset":0}]}}}`, server.URL))),
				}, nil
			case 2:
				return &http.Response{
					StatusCode: http.StatusBadGateway,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"errors":[{"status":"502","code":"BAD_GATEWAY","title":"Bad Gateway"}]}`)),
				}, nil
			default:
				cancel()
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)),
				}, nil
			}
		})}

		file := createTempAssetFile(t, []byte("abc"))
		defer file.Close()

		result, err := client.UploadAssetLibraryVideoWithCategory(ctx, io.Discard, "library", "clip.mp4", file, 3, "CREATIVE_ASSETS", "", "", nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled preserved", err)
		}
		if !strings.Contains(err.Error(), "commit video video1") {
			t.Fatalf("err = %v, want original commit error preserved", err)
		}
		if UploadPhaseOf(err) != UploadPhaseCommit || result.FailedPhase != string(UploadPhaseCommit) {
			t.Fatalf("phase = %q / result.FailedPhase = %q, want %q", UploadPhaseOf(err), result.FailedPhase, UploadPhaseCommit)
		}
		if result.State != "AWAITING_UPLOAD" {
			t.Fatalf("result.State = %q, want %q", result.State, "AWAITING_UPLOAD")
		}
	})

	t.Run("accepts ready video from recovery GET without extra poll", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusNoContent)
		}))
		defer server.Close()

		response := func(status int, body string) *http.Response {
			return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
		}
		var calls []string
		client := newTestClient(
			t,
			func(r *http.Request) { calls = append(calls, r.Method+" "+r.URL.Path) },
			response(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"AWAITING_UPLOAD","uploadOperations":[{"method":"PUT","url":%q,"length":3,"offset":0}]}}}`, server.URL)),
			response(http.StatusBadGateway, `{"errors":[{"status":"502","code":"BAD_GATEWAY","title":"Bad Gateway"}]}`),
			response(http.StatusOK, `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"PREPARE_FOR_SUBMISSION","specId":"video-spec","videoAsset":"https://example.invalid/video.mp4","previewFrameImage":{"state":{"state":"COMPLETE"},"image":{"width":176,"height":144}}}}}`),
		)

		file := createTempAssetFile(t, []byte("abc"))
		defer file.Close()

		result, err := client.UploadAssetLibraryVideoWithCategory(context.Background(), io.Discard, "library", "clip.mp4", file, 3, "CREATIVE_ASSETS", "", "", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !result.Uploaded || !result.Ready || result.SpecID != "video-spec" || result.Width != 176 || result.Height != 144 {
			t.Fatalf("result = %+v, want uploaded & ready video", result)
		}
		if len(calls) != 3 {
			t.Fatalf("calls = %v, want exactly 3 calls (no extra poll)", calls)
		}
	})

	t.Run("does not reuse stale poster dimensions when later poll omits image", func(t *testing.T) {
		t.Cleanup(SetMediaPollIntervalsForTest(time.Nanosecond, time.Nanosecond))
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusNoContent)
		}))
		defer server.Close()

		response := func(status int, body string) *http.Response {
			return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
		}
		var calls []string
		client := newTestClient(
			t,
			func(r *http.Request) { calls = append(calls, r.Method+" "+r.URL.Path) },
			response(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"AWAITING_UPLOAD","uploadOperations":[{"method":"PUT","url":%q,"length":3,"offset":0}]}}}`, server.URL)),
			response(http.StatusBadGateway, `{"errors":[{"status":"502","code":"BAD_GATEWAY","title":"Bad Gateway"}]}`),
			response(http.StatusOK, `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"PREPARE_FOR_SUBMISSION","specId":"video-spec","videoAsset":null,"previewFrameTimeCode":"00:00:00:00","previewFrameImage":{"state":{"state":"PROCESSING"},"image":{"width":176,"height":144}}}}}`),
			response(http.StatusOK, `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"PREPARE_FOR_SUBMISSION","specId":"video-spec","videoAsset":null,"previewFrameTimeCode":"00:00:00:00","previewFrameImage":{"state":{"state":"COMPLETE"}}}}}`),
			response(http.StatusOK, `{"data":{"type":"appAssetLibraryVideos","id":"video1","attributes":{"state":"PREPARE_FOR_SUBMISSION","specId":"video-spec","videoAsset":null,"previewFrameTimeCode":"00:00:00:00","previewFrameImage":{"state":{"state":"COMPLETE"},"image":{"width":320,"height":180}}}}}`),
		)

		file := createTempAssetFile(t, []byte("abc"))
		defer file.Close()

		ctx := WithCreativeVideoPlacementReadiness(context.Background())
		result, err := client.UploadAssetLibraryVideoWithCategory(ctx, io.Discard, "library", "clip.mp4", file, 3, "CREATIVE_ASSETS", "", "00:00:00:00", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !result.Ready || result.Width != 320 || result.Height != 180 {
			t.Fatalf("result = %+v, want ready with 320x180 from third observation", result)
		}
		if len(calls) != 5 {
			t.Fatalf("calls = %v, want 5 calls (POST, PATCH, recovery GET, 2 polls)", calls)
		}
	})
}
