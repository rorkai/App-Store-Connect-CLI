package cmdtest

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// Catches a malformed time code reaching Apple, or leaving a half-created clip
// behind, because validation ran after the first request.
func TestAppEventVideoClipsTimeCodeUsageErrorsBeforeHTTP(t *testing.T) {
	create := []string{"app-events", "video-clips", "create", "--localization-id", "LOC_1", "--path", "./clip.mov", "--asset-type", "EVENT_CARD"}
	setPosterFrame := []string{"app-events", "video-clips", "set-poster-frame", "--clip-id", "clip-1"}

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"create rejects a malformed value on the older flag", append(create[:9:9], "--preview-frame-time-code", "5s"), "--preview-frame-time-code must be in HH:MM:SS:FF format"},
		{"create does not ignore an explicitly empty time code", append(create[:9:9], "--time-code", " "), "--time-code must be in HH:MM:SS:FF format"},
		{"create rejects both spellings", append(create[:9:9], "--time-code", "00:00:05:00", "--preview-frame-time-code", "00:00:06:00"), "--time-code and --preview-frame-time-code are mutually exclusive"},
		{"set-poster-frame rejects a malformed time code", append(setPosterFrame[:5:5], "--time-code", "00:00:05.000"), "--time-code must be in HH:MM:SS:FF format"},
		{"set-poster-frame requires a time code", setPosterFrame, "--time-code is required"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, stderr, exitCode := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), test.args...)

			if exitCode != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d; stderr=%q", exitCode, rootcmd.ExitUsage, stderr)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantErr)
			}
		})
	}
}

// Catches Apple getting a clip whose poster frame is past its end: it accepts
// the upload and then fails the clip without a reason.
func TestAppEventVideoClipsCreateRefusesTimeCodePastTheEnd(t *testing.T) {
	dir := t.TempDir()
	clip := filepath.Join(dir, "clip.mov")
	if err := os.WriteFile(clip, []byte("clip-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeFFprobeFixture(t, dir, `"width":886,"height":1920`)

	_, stderr, exitCode := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "app-events", "video-clips", "create", "--localization-id", "LOC_1", "--path", clip, "--asset-type", "EVENT_CARD", "--time-code", "00:59:00:00")

	if want := "--time-code 00:59:00:00 is past the end of the video, which is 5 seconds long"; exitCode != rootcmd.ExitUsage || !strings.Contains(stderr, want) {
		t.Fatalf("exit code %d, stderr %q; want %q", exitCode, stderr, want)
	}
}

// Catches either spelling not reaching the POST, and an omitted flag sending a
// time code. Every status read reports no frame state, and a second read fails
// the test, so it also catches create polling for a frame. A frame reported as
// FAILED must not exit as a delivered clip.
func TestAppEventVideoClipsCreateTimeCodeRequestWiring(t *testing.T) {
	tests := []struct {
		name     string
		global   []string
		flags    []string
		wantCode any
		frame    string
		wantErr  string
	}{
		{name: "time code", flags: []string{"--time-code", " 00:00:05:00 "}, wantCode: "00:00:05:00"},
		{name: "older spelling", flags: []string{"--preview-frame-time-code", "00:00:05:00"}, wantCode: "00:00:05:00"},
		{name: "omitted"},
		{
			name: "failed frame", flags: []string{"--time-code", "00:00:05:00"}, wantCode: "00:00:05:00",
			frame:   `,"previewFrameImage":{"state":{"state":"FAILED","errors":[{"code":"FRAME_ERROR","description":"No frame there."}]}}`,
			wantErr: "video clip clip-1 was delivered, but its poster frame failed: FRAME_ERROR: No frame there.",
		},
		{
			name: "failed frame in the JSON error", flags: []string{"--time-code", "00:00:05:00"}, global: []string{"--error-format", "json"}, wantCode: "00:00:05:00",
			frame:   `,"previewFrameImage":{"state":{"state":"FAILED"}}`,
			wantErr: "stays attached, but its poster frame failed",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			clipPath := filepath.Join(t.TempDir(), "clip.mov")
			if err := os.WriteFile(clipPath, []byte("clip-bytes"), 0o600); err != nil {
				t.Fatalf("write clip: %v", err)
			}

			var createAttributes map[string]any
			gets := 0
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appEventVideoClips":
					var payload struct {
						Data struct {
							Attributes map[string]any `json:"attributes"`
						} `json:"data"`
					}
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
						t.Fatalf("decode create body: %v", err)
					}
					createAttributes = payload.Data.Attributes
					return statusJSONResponse(`{"data":{"type":"appEventVideoClips","id":"clip-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/clip-1","length":10,"offset":0}]}}}`), nil
				case req.Method == http.MethodPut && req.URL.Host == "upload.example":
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				case req.Method == http.MethodPatch && req.URL.Path == "/v1/appEventVideoClips/clip-1":
					return statusJSONResponse(`{"data":{"type":"appEventVideoClips","id":"clip-1"}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appEventVideoClips/clip-1":
					gets++
					if gets > 1 {
						t.Fatalf("polled again after delivery")
					}
					return statusJSONResponse(`{"data":{"type":"appEventVideoClips","id":"clip-1","attributes":{"videoDeliveryState":{"state":"COMPLETE"}` + test.frame + `}}}`), nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			}))

			args := append(slices.Concat(test.global, []string{
				"app-events", "video-clips", "create",
				"--localization-id", "LOC_1",
				"--path", clipPath,
				"--asset-type", "EVENT_CARD",
				"--output", "json",
			}), test.flags...)
			exitCode := rootcmd.ExitError
			_, stderr := captureOutput(t, func() {
				exitCode = rootcmd.Run(args, "1.2.3")
			})

			if failed := exitCode != rootcmd.ExitSuccess; failed != (test.wantErr != "") || !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("exit code = %d, stderr=%q, want error %q", exitCode, stderr, test.wantErr)
			}
			if got := createAttributes["previewFrameTimeCode"]; got != test.wantCode {
				t.Fatalf("previewFrameTimeCode = %v, want %v", got, test.wantCode)
			}
		})
	}
}

// Catches set-poster-frame patching the wrong clip, or sending `uploaded` and
// re-committing an upload the user only wanted to retime.
func TestAppEventVideoClipsSetPosterFramePatchesOnlyTheTimeCode(t *testing.T) {
	const wantBody = `{"data":{"type":"appEventVideoClips","id":"clip-1","attributes":{"previewFrameTimeCode":"00:00:05:00"}}}`
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.PATCH("/v1/appEventVideoClips/clip-1").JSONBody(wantBody),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appEventVideoClips","id":"clip-1"}}`))

	_, stderr, exitCode := runWithDeps(t, stubClient(t, reg),
		"app-events", "video-clips", "set-poster-frame",
		"--clip-id", "clip-1",
		"--time-code", "00:00:05:00",
		"--output", "json",
	)

	if exitCode != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr=%q", exitCode, stderr)
	}
	if gotBody := strings.TrimSpace(string(reg.Requests()[0].Body)); gotBody != wantBody {
		t.Fatalf("body = %s, want %s", gotBody, wantBody)
	}
}

// Catches the server error App Store Connect answers for a processed clip
// being blamed on Apple's service health instead of naming the way out.
func TestAppEventVideoClipsSetPosterFrameExplainsProcessedClip(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.PATCH("/v1/appEventVideoClips/clip-1"),
		asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred.","detail":"An unexpected error occurred on the server side."}]}`))

	_, stderr, exitCode := runWithDeps(t, stubClient(t, reg),
		"app-events", "video-clips", "set-poster-frame", "--clip-id", "clip-1", "--time-code", "00:00:05:00")

	if want := `asc app-events video-clips delete --clip-id "clip-1" --confirm`; exitCode != rootcmd.ExitHTTPInternalServer || !strings.Contains(stderr, want) {
		t.Fatalf("exit code = %d, stderr = %q, want %d and %q", exitCode, stderr, rootcmd.ExitHTTPInternalServer, want)
	}
}
