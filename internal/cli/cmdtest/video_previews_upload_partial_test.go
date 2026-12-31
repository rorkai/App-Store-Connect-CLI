package cmdtest

import (
	"cmp"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestVideoPreviewsUploadReportsUploadedPreviewsWhenALaterFileFails(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	pathDir := t.TempDir()
	firstSize := writePreviewFile(t, filepath.Join(pathDir, "01-first.mov"))
	secondSize := writePreviewFile(t, filepath.Join(pathDir, "02-second.mov"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appPreviewSets":
			return statusJSONResponse(`{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
			return statusJSONResponse(`{"data":[],"links":{}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appPreviews":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read create preview body: %v", err)
			}
			if strings.Contains(string(body), "02-second.mov") {
				return statusJSONResponse(fmt.Sprintf(
					`{"data":{"type":"appPreviews","id":"preview-second","attributes":{"fileName":"02-second.mov","assetDeliveryState":{"state":"AWAITING_UPLOAD"},"uploadOperations":[{"method":"PUT","url":"https://upload.example/preview-second","length":%d,"offset":0}]}}}`,
					secondSize,
				)), nil
			}
			return statusJSONResponse(fmt.Sprintf(
				`{"data":{"type":"appPreviews","id":"preview-first","attributes":{"fileName":"01-first.mov","uploadOperations":[{"method":"PUT","url":"https://upload.example/preview-first","length":%d,"offset":0}]}}}`,
				firstSize,
			)), nil
		case req.Method == http.MethodPut && req.URL.Host == "upload.example" && req.URL.Path == "/preview-second":
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Body:       io.NopCloser(strings.NewReader("preview upload failed")),
				Header:     http.Header{},
			}, nil
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{},
			}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appPreviews/preview-first":
			return statusJSONResponse(`{"data":{"type":"appPreviews","id":"preview-first","attributes":{"uploaded":true}}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviews/preview-first":
			return statusJSONResponse(`{"data":{"type":"appPreviews","id":"preview-first","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`), nil
		case req.Method == http.MethodDelete && (req.URL.Path == "/v1/appPreviews/preview-first" || req.URL.Path == "/v1/appPreviews/preview-second"):
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{},
			}, nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	exitCode := rootcmd.ExitSuccess
	stdout, stderr := captureOutput(t, func() {
		exitCode = rootcmd.Run([]string{
			"video-previews", "upload",
			"--version-localization", "LOC_123",
			"--path", pathDir,
			"--device-type", "IPHONE_65",
			"--output", "json",
		}, "1.2.3")
	})

	if exitCode == rootcmd.ExitSuccess {
		t.Fatal("expected a non-zero exit code when a preview upload fails")
	}
	if !strings.Contains(stderr, "video-previews upload") {
		t.Fatalf("expected the failure to be attributed to video-previews upload, got stderr=%q", stderr)
	}

	var payload struct {
		SetID   string `json:"setId"`
		Results []struct {
			FileName string `json:"fileName"`
			AssetID  string `json:"assetId"`
			State    string `json:"state"`
		} `json:"results"`
		Failures []struct {
			FileName string `json:"fileName"`
			FilePath string `json:"filePath"`
			Error    string `json:"error"`
		} `json:"failures"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("decode partial receipt: %v\nstdout=%s", err, stdout)
	}
	if payload.SetID != "set-1" {
		t.Fatalf("setId = %q, want set-1", payload.SetID)
	}

	uploaded := make(map[string]string, len(payload.Results))
	for _, item := range payload.Results {
		uploaded[item.FileName] = item.AssetID
	}
	if uploaded["01-first.mov"] != "preview-first" {
		t.Fatalf("expected the already uploaded preview in the receipt, got %s", stdout)
	}

	if len(payload.Failures) != 1 {
		t.Fatalf("expected exactly one failure entry, got %s", stdout)
	}
	failure := payload.Failures[0]
	if failure.FileName != "02-second.mov" {
		t.Fatalf("failure fileName = %q, want 02-second.mov", failure.FileName)
	}
	if !strings.Contains(failure.FilePath, "02-second.mov") {
		t.Fatalf("failure filePath = %q, want the failing preview path", failure.FilePath)
	}
	if strings.TrimSpace(failure.Error) == "" {
		t.Fatalf("expected a failure message, got %s", stdout)
	}

	rolledBackStates := 0
	for _, item := range payload.Results {
		if (item.AssetID == "preview-first" || item.AssetID == "preview-second") && item.State == "rolled-back" {
			rolledBackStates++
		}
	}
	if rolledBackStates != 2 {
		t.Fatalf("expected both receipt items to be marked rolled-back after cleanup, got %s", stdout)
	}
}

func TestVideoPreviewsUploadPosterFrame(t *testing.T) {
	const appleDefault = "00:00:05:01"
	const timeCode = "00:00:07:00"
	tests := []struct {
		name         string
		timeCode     string
		outcomes     []string // per file: "ok", "error" (PATCH 409), "refused" (PATCH 409 pointing at previewFrameTimeCode), "stale" (PATCH and read-back keep Apple's default), "late" (read-back matches after a stale PATCH echo)
		video        []string // videoDeliveryState on each file's successive GETs, the first being the delivery poll; the last repeats
		cancelOnGet  int      // cancel the run on this GET of the first file
		orderFails   bool
		wantFailures []string
	}{
		{name: "omitted flag sends no poster frame", outcomes: []string{"ok"}},
		{name: "requested frame waits for video processing", timeCode: timeCode, outcomes: []string{"ok"}, video: []string{"PROCESSING", "PROCESSING", "COMPLETE"}},
		{name: "failed preview order still sets the frame", timeCode: timeCode, outcomes: []string{"ok"}, orderFails: true},
		{name: "failed video processing keeps the preview", timeCode: timeCode, outcomes: []string{"ok"}, video: []string{"PROCESSING", "FAILED"}, wantFailures: []string{"VIDEO_ERROR: video could not be processed"}},
		{name: "unfinished video processing keeps the preview", timeCode: timeCode, outcomes: []string{"ok"}, video: []string{"PROCESSING"}, cancelOnGet: 2, wantFailures: []string{"canceled waiting for asset"}},
		{name: "read-back match after a stale echo succeeds", timeCode: timeCode, outcomes: []string{"late"}},
		{name: "patch failure keeps the preview and reports the retry", timeCode: timeCode, outcomes: []string{"error"}, wantFailures: []string{"poster frame not changed"}},
		{name: "refused time code keeps the preview and asks for a different one", timeCode: timeCode, outcomes: []string{"refused"}, wantFailures: []string{"set a different frame with asc video-previews set-poster-frame --id preview-1 --time-code TIMECODE"}},
		{name: "read-back mismatch is a failure", timeCode: timeCode, outcomes: []string{"stale"}, wantFailures: []string{`read back "` + appleDefault + `"`}},
		{name: "one file's failure does not hide or stop another's", timeCode: timeCode, outcomes: []string{"error", "stale"}, wantFailures: []string{"poster frame not changed", `read back "` + appleDefault + `"`}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")

			dir := t.TempDir()
			sizes := make([]int64, len(test.outcomes))
			linkages := make([]string, len(test.outcomes))
			readBack := make([]string, len(test.outcomes))
			gets := make([]int, len(test.outcomes))
			lastVideo := make([]string, len(test.outcomes))
			video := test.video
			if video == nil {
				video = []string{"PROCESSING", "COMPLETE"}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			for i := range test.outcomes {
				sizes[i] = writePreviewFile(t, filepath.Join(dir, fmt.Sprintf("%02d.mov", i+1)))
				linkages[i] = fmt.Sprintf(`{"type":"appPreviews","id":"preview-%d"}`, i+1)
				readBack[i] = appleDefault
			}

			var created []map[string]any
			var framePatches []string
			var deleted []string
			previewIndex := func(path string) int {
				index, err := strconv.Atoi(strings.TrimPrefix(path, "/v1/appPreviews/preview-"))
				if err != nil {
					t.Fatalf("preview path %s: %v", path, err)
				}
				return index - 1
			}
			previewJSON := func(i int, frame string) *http.Response {
				return statusJSONResponse(fmt.Sprintf(`{"data":{"type":"appPreviews","id":"preview-%d","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":%q,"errors":[{"code":"VIDEO_ERROR","description":"video could not be processed"}]},"previewFrameTimeCode":%q}}}`, i+1, lastVideo[i], frame))
			}
			originalTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })
			http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appPreviewSets":
					return statusJSONResponse(`{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}],"links":{}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
					return statusJSONResponse(`{"data":[],"links":{}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviewSets/set-1/relationships/appPreviews":
					if test.orderFails {
						return jsonHTTPResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"order not readable","detail":"order not readable"}]}`), nil
					}
					return statusJSONResponse(`{"data":[` + strings.Join(linkages, ",") + `],"links":{}}`), nil
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appPreviews":
					var body struct {
						Data struct {
							Attributes map[string]any `json:"attributes"`
						} `json:"data"`
					}
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
						t.Fatalf("decode create preview body: %v", err)
					}
					created = append(created, body.Data.Attributes)
					id := len(created)
					return statusJSONResponse(fmt.Sprintf(
						`{"data":{"type":"appPreviews","id":"preview-%d","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/preview-%d","length":%d,"offset":0}]}}}`,
						id, id, sizes[id-1],
					)), nil
				case req.Method == http.MethodPut && req.URL.Host == "upload.example":
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				case req.Method == http.MethodPatch && strings.HasPrefix(req.URL.Path, "/v1/appPreviews/preview-"):
					i := previewIndex(req.URL.Path)
					var body struct {
						Data struct {
							Attributes map[string]any `json:"attributes"`
						} `json:"data"`
					}
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
						t.Fatalf("decode patch preview body: %v", err)
					}
					frame, isFramePatch := body.Data.Attributes["previewFrameTimeCode"]
					if !isFramePatch {
						return statusJSONResponse(`{"data":{"type":"appPreviews","id":"preview","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`), nil
					}
					if lastVideo[i] != "COMPLETE" {
						t.Fatalf("poster frame patched before a GET showed preview-%d videoDeliveryState COMPLETE", i+1)
					}
					framePatches = append(framePatches, fmt.Sprintf("preview-%d=%v", i+1, frame))
					switch test.outcomes[i] {
					case "error":
						return jsonHTTPResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"poster frame not changed","detail":"poster frame not changed"}]}`), nil
					case "refused":
						return jsonHTTPResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/previewFrameTimeCode"}}]}`), nil
					case "ok":
						readBack[i] = timeCode
					case "late":
						readBack[i] = timeCode
						return previewJSON(i, appleDefault), nil
					}
					return previewJSON(i, readBack[i]), nil
				case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appPreviews/preview-"):
					i := previewIndex(req.URL.Path)
					lastVideo[i] = video[min(gets[i], len(video)-1)]
					gets[i]++
					if i == 0 && gets[i] == test.cancelOnGet {
						cancel()
					}
					return previewJSON(i, readBack[i]), nil
				case req.Method == http.MethodDelete:
					deleted = append(deleted, req.URL.Path)
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})

			args := []string{"video-previews", "upload", "--version-localization", "LOC_123", "--path", dir, "--device-type", "IPHONE_65", "--output", "json"}
			if test.timeCode != "" {
				args = append(args, "--time-code", test.timeCode)
			}
			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)
			var err error
			stdout, stderr := captureOutput(t, func() {
				if parseErr := root.Parse(args); parseErr != nil {
					t.Fatalf("parse error: %v", parseErr)
				}
				err = root.Run(ctx)
			})

			if len(deleted) != 0 {
				t.Fatalf("deleted delivered previews: %v", deleted)
			}
			for _, attributes := range created {
				if got, sent := attributes["previewFrameTimeCode"]; sent {
					t.Fatalf("create sent previewFrameTimeCode %v; Apple ignores it on POST", got)
				}
			}
			var wantPatches []string
			if test.timeCode != "" && video[len(video)-1] == "COMPLETE" {
				for i := range test.outcomes {
					wantPatches = append(wantPatches, fmt.Sprintf("preview-%d=%s", i+1, test.timeCode))
				}
			}
			if !reflect.DeepEqual(framePatches, wantPatches) {
				t.Fatalf("poster frame patches = %v, want %v", framePatches, wantPatches)
			}
			var receipt struct {
				PreviewFrameTimeCode string `json:"previewFrameTimeCode"`
				Results              []struct {
					AssetID string `json:"assetId"`
					State   string `json:"state"`
				} `json:"results"`
				Failures []struct {
					FileName string `json:"fileName"`
					Error    string `json:"error"`
				} `json:"failures"`
			}
			if decodeErr := json.Unmarshal([]byte(stdout), &receipt); decodeErr != nil {
				t.Fatalf("decode receipt: %v\nstdout=%s\nstderr=%s\nerr=%v", decodeErr, stdout, stderr, err)
			}
			if receipt.PreviewFrameTimeCode != test.timeCode {
				t.Fatalf("receipt previewFrameTimeCode = %q, want %q: %s", receipt.PreviewFrameTimeCode, test.timeCode, stdout)
			}
			if len(receipt.Results) != len(test.outcomes) {
				t.Fatalf("receipt results: %s", stdout)
			}
			for i, item := range receipt.Results {
				if item.AssetID != fmt.Sprintf("preview-%d", i+1) || item.State != "COMPLETE" {
					t.Fatalf("receipt results: %s", stdout)
				}
			}
			if len(receipt.Failures) != len(test.wantFailures) || (err != nil) != (len(test.wantFailures) > 0 || test.orderFails) {
				t.Fatalf("err = %v, stderr = %q, stdout = %s", err, stderr, stdout)
			}
			if test.orderFails && (!strings.Contains(err.Error(), "order not readable") || !strings.Contains(err.Error(), "rerun with --skip-existing and without --replace or --confirm")) {
				t.Fatalf("order error = %v", err)
			}
			for i, want := range test.wantFailures {
				retry := fmt.Sprintf("asc video-previews set-poster-frame --id preview-%d --time-code %s", i+1, test.timeCode)
				failure := receipt.Failures[i]
				refused := test.outcomes[i] == "refused"
				if failure.FileName != fmt.Sprintf("%02d.mov", i+1) || !strings.Contains(failure.Error, want) || strings.Contains(failure.Error, retry) == refused || !strings.Contains(err.Error(), want) || (refused && strings.Contains(err.Error(), retry)) {
					t.Fatalf("failure %d = %+v, err = %v, want %q and %q", i, failure, err, want, retry)
				}
			}
		})
	}
}

// A failed preview must name the step it stopped in, in its error and in the
// receipt's failure entry, so a caller can tell a refused reservation, a failed
// transfer, a commit Apple did not accept and a preview Apple could not process
// apart.
func TestVideoPreviewsUploadFailureNamesPhase(t *testing.T) {
	tests := []struct {
		phase     string
		wantError string
	}{
		{phase: "reserve", wantError: "reserve preview: "},
		{phase: "transfer", wantError: "transfer preview preview-1: "},
		{phase: "commit", wantError: "commit preview preview-1: "},
		{phase: "processing", wantError: "wait for preview preview-1 processing: "},
	}
	for _, test := range tests {
		t.Run(test.phase, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")
			dir := t.TempDir()
			size := writePreviewFile(t, filepath.Join(dir, "01-first.mov"))

			originalTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })
			rejected := func(status int) (*http.Response, error) {
				return &http.Response{
					StatusCode: status,
					Body:       io.NopCloser(strings.NewReader(`{"errors":[{"status":"` + strconv.Itoa(status) + `","code":"ENTITY_ERROR","title":"rejected","detail":"rejected"}]}`)),
					Header:     http.Header{"Content-Type": []string{"application/json"}},
				}, nil
			}
			http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appPreviewSets":
					return statusJSONResponse(`{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}],"links":{}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
					return statusJSONResponse(`{"data":[],"links":{}}`), nil
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appPreviews":
					if test.phase == "reserve" {
						return rejected(http.StatusUnprocessableEntity)
					}
					return statusJSONResponse(fmt.Sprintf(`{"data":{"type":"appPreviews","id":"preview-1","attributes":{"assetDeliveryState":{"state":"AWAITING_UPLOAD"},"uploadOperations":[{"method":"PUT","url":"https://upload.example/preview-1","length":%d,"offset":0}]}}}`, size)), nil
				case req.Method == http.MethodPut && req.URL.Host == "upload.example":
					if test.phase == "transfer" {
						return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
					}
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				case req.Method == http.MethodPatch && req.URL.Path == "/v1/appPreviews/preview-1":
					if test.phase == "commit" {
						return rejected(http.StatusUnprocessableEntity)
					}
					return statusJSONResponse(`{"data":{"type":"appPreviews","id":"preview-1","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviews/preview-1":
					return statusJSONResponse(`{"data":{"type":"appPreviews","id":"preview-1","attributes":{"assetDeliveryState":{"state":"FAILED","errors":[{"code":"VIDEO_ERROR","description":"video could not be processed"}]}}}}`), nil
				case req.Method == http.MethodDelete && req.URL.Path == "/v1/appPreviews/preview-1":
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})

			var exitCode int
			stdout, stderr := captureOutput(t, func() {
				exitCode = rootcmd.Run([]string{
					"video-previews", "upload",
					"--version-localization", "LOC_123",
					"--path", dir,
					"--device-type", "IPHONE_65",
					"--output", "json",
				}, "1.2.3")
			})
			if exitCode == rootcmd.ExitSuccess {
				t.Fatal("expected a non-zero exit code")
			}
			if !strings.HasPrefix(stderr, "Error: video-previews upload: "+test.wantError) {
				t.Fatalf("stderr = %q, want the %s step named", stderr, test.phase)
			}
			var payload struct {
				Failures []struct {
					FailedPhase string `json:"failedPhase"`
					Error       string `json:"error"`
				} `json:"failures"`
			}
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("decode receipt: %v\nstdout=%s", err, stdout)
			}
			if len(payload.Failures) != 1 || payload.Failures[0].FailedPhase != test.phase || !strings.HasPrefix(payload.Failures[0].Error, test.wantError) {
				t.Fatalf("failures = %+v, want one %s failure", payload.Failures, test.phase)
			}
		})
	}
}

// Catches --replace deleting working previews before the new ones are usable,
// and advice after a partial run that would reorder or strand previews.
func TestVideoPreviewsUploadReplaceKeepsPreviewsUntilNewOnesAreReady(t *testing.T) {
	for _, tc := range []struct {
		name        string
		members     []string
		states      []string // videoDeliveryState of each new preview
		flags       []string
		orderFails  bool
		wantMembers []string
		wantErr     string
		notInErr    string
		files       int    // default 2
		keeps       string // preview whose DELETE is refused
		reuses      string // old preview with the content of the last file
		posts       int    // reservations accepted before one is refused; 0 for all
		wantFrames  int
		frameFails  bool
		wantExit    int
	}{
		{name: "all ready", members: []string{"old-1"}, states: []string{"COMPLETE", "COMPLETE"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"new-1", "new-2"}},
		{name: "last one refused", members: []string{"old-1"}, states: []string{"COMPLETE", "FAILED"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"old-1"}, wantErr: "SPEC_MISMATCH"},
		{name: "refused with errors but no video state", members: []string{"old-1"}, states: []string{"COMPLETE", "ERRORS_ONLY"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"old-1"}, wantErr: "SPEC_MISMATCH"},
		{name: "video still processing after delivery", members: []string{"old-1"}, states: []string{"VIDEO_PROCESSING", "COMPLETE"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"old-1", "new-1", "new-2"}, wantErr: "not replaced yet: old-1"},
		{name: "video still processing in a full set with a poster frame", members: []string{"old-1", "old-2"}, states: []string{"VIDEO_PROCESSING", "COMPLETE"}, flags: []string{"--replace", "--confirm", "--time-code", "00:00:01:00"}, wantMembers: []string{"old-1", "old-2", "new-1"}, wantErr: "not replaced yet: old-1, old-2"},
		{name: "video state never reported", files: 1, members: []string{"old-1"}, states: []string{"UNREPORTED"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"old-1", "new-1"}, wantErr: "not known whether the video is processed"},
		{name: "video state never reported with a poster frame", files: 1, members: []string{"old-1"}, states: []string{"UNREPORTED"}, flags: []string{"--replace", "--confirm", "--time-code", "00:00:01:00"}, wantMembers: []string{"old-1", "new-1"}, wantErr: "not replaced yet: old-1"},
		{name: "video ready while its poster frame is set", files: 1, members: []string{"old-1"}, states: []string{"READY_ONCE"}, flags: []string{"--replace", "--confirm", "--time-code", "00:00:01:00"}, wantMembers: []string{"new-1"}, wantFrames: 1},
		{name: "refusal reported once with a poster frame", files: 3, members: []string{"old-1"}, states: []string{"COMPLETE", "FAILED_ONCE"}, flags: []string{"--replace", "--confirm", "--time-code", "00:00:01:00"}, wantMembers: []string{"old-1", "new-1", "new-2"}, wantErr: "SPEC_MISMATCH"},
		{name: "video state only reported at the reservation", files: 1, members: []string{"old-1"}, states: []string{"STALE"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"old-1", "new-1"}, wantErr: "not replaced yet: old-1"},
		{name: "refused later without a video state", files: 1, members: []string{"old-1"}, states: []string{"LEGACY_FAILED"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"old-1"}, wantErr: "delivery failed"},
		{name: "refused before the next slot with a poster frame", files: 3, members: []string{"old-1"}, states: []string{"COMPLETE", "FAILED"}, flags: []string{"--replace", "--confirm", "--time-code", "00:00:01:00"}, wantMembers: []string{"old-1", "new-1", "new-2"}, wantErr: "SPEC_MISMATCH"},
		{name: "refused in a full set", members: []string{"old-1", "old-2"}, states: []string{"COMPLETE", "FAILED"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"old-1", "new-1"}, wantErr: "existing previews already deleted: old-2; previews not replaced yet: old-1"},
		{name: "first of three refused in a full set", files: 3, members: []string{"old-1", "old-2", "old-3"}, states: []string{"FAILED", "COMPLETE", "COMPLETE"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"old-1", "old-2"}, wantErr: "already deleted: old-3; previews still in the set: old-1, old-2", notInErr: "of the new ones is COMPLETE"},
		{name: "last of three refused in a full set", files: 3, members: []string{"old-1", "old-2", "old-3"}, states: []string{"COMPLETE", "COMPLETE", "FAILED"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"new-1", "new-2"}, wantErr: "already deleted: old-3, old-2, old-1"},
		{name: "last delete refused", files: 1, members: []string{"old-1", "old-2", "old-3"}, states: []string{"COMPLETE"}, flags: []string{"--replace", "--confirm"}, keeps: "old-2", wantMembers: []string{"old-2", "new-1"}, wantErr: "already deleted: old-3, old-1; previews not replaced yet: old-2;"},
		{name: "first one still processing", members: []string{"old-1"}, states: []string{"PROCESSING", "COMPLETE"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"old-1", "new-1"}, wantErr: "not replaced yet: old-1; once videoDeliveryState of the new ones is COMPLETE, delete each one that is not among your files with asc video-previews delete"},
		{name: "timeout spares a preview the rerun reuses", members: []string{"old-1", "old-2"}, reuses: "old-2", states: []string{"PROCESSING"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"old-1", "old-2", "new-1"}, wantErr: "before that rerun: asc video-previews delete --id old-1 --confirm", notInErr: "delete --id old-2"},
		{name: "timeout gives up the old copy of a file already uploaded", files: 1, members: []string{"old-1", "old-2", "old-3"}, reuses: "old-1", states: []string{"PROCESSING"}, flags: []string{"--replace", "--confirm"}, wantMembers: []string{"old-1", "old-2", "new-1"}, wantErr: "delete --id old-1 --confirm"},
		{name: "poster frame set on the one kept when the next slot stays taken", members: []string{"old-1", "old-2"}, keeps: "old-2", states: []string{"COMPLETE"}, flags: []string{"--replace", "--confirm", "--time-code", "00:00:01:00"}, wantMembers: []string{"old-1", "old-2", "new-1"}, wantErr: "not replaced yet: old-1, old-2", wantFrames: 1},
		{name: "poster frame of a kept one refused after a refusal", members: []string{"old-1", "old-2"}, states: []string{"COMPLETE", "ASSET_FAILED"}, flags: []string{"--replace", "--confirm", "--time-code", "00:00:01:00"}, wantMembers: []string{"old-1", "new-1"}, frameFails: true, wantErr: "frame refused", wantFrames: 1, wantExit: rootcmd.ExitError},
		{name: "poster frame set on the one kept after a refusal", members: []string{"old-1", "old-2"}, posts: 1, states: []string{"COMPLETE"}, flags: []string{"--replace", "--confirm", "--time-code", "00:00:01:00"}, wantMembers: []string{"old-1", "new-1"}, wantErr: "already deleted: old-2", wantFrames: 1},
		{name: "video refused while setting its poster frame", members: []string{"old-1"}, states: []string{"COMPLETE", "FAILED"}, flags: []string{"--replace", "--confirm", "--time-code", "00:00:01:00"}, wantMembers: []string{"old-1", "new-1", "new-2"}, wantErr: "not replaced yet: old-1"},
		{name: "order unreadable after replace", members: []string{"old-1"}, states: []string{"COMPLETE", "COMPLETE"}, flags: []string{"--replace", "--confirm"}, orderFails: true, wantMembers: []string{"old-1", "new-1", "new-2"}, wantErr: "rerun with --skip-existing and without --replace or --confirm"},
		{name: "order unreadable after append", members: []string{"old-1"}, states: []string{"COMPLETE", "COMPLETE"}, orderFails: true, wantMembers: []string{"old-1", "new-1", "new-2"}, wantErr: `asc video-previews list --version-localization "LOC_123"`, notInErr: "--skip-existing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_UPLOAD_TIMEOUT", "5m")
			dir := t.TempDir()
			for i := range cmp.Or(tc.files, 2) {
				writePreviewFile(t, filepath.Join(dir, fmt.Sprintf("0%d.mov", i+1)))
			}
			members, created, frames := slices.Clone(tc.members), 0, 0
			reads := map[string]int{}
			preview := func(id string) string {
				state, assetState, checksum := "COMPLETE", "COMPLETE", ""
				if id == tc.reuses {
					checksum = fmt.Sprintf("%x", md5.Sum(fmt.Appendf(nil, "preview-bytes-0%d.mov", cmp.Or(tc.files, 2))))
				}
				if index, isNew := strings.CutPrefix(id, "new-"); isNew {
					state = tc.states[int(index[0]-'1')]
				}
				if state == "ASSET_FAILED" {
					state, assetState = "FAILED", "FAILED"
				}
				if state == "PROCESSING" {
					assetState = "UPLOAD_COMPLETE"
				}
				noVideo := state == "UNREPORTED"
				if state == "STALE" { // only the reservation reports a video state
					state, noVideo = "AWAITING_UPLOAD", reads[id] > 0
				}
				if state == "READY_ONCE" { // the second read alone says that the video is ready
					if state, noVideo = "PROCESSING", reads[id] > 2; reads[id] == 2 {
						state = "COMPLETE"
					}
				}
				if state == "FAILED_ONCE" { // only the first read reports the video state
					state, noVideo = "FAILED", reads[id] > 1
				}
				if state == "LEGACY_FAILED" { // fails later, without a video state
					if state, noVideo = "PROCESSING", reads[id] > 1; noVideo {
						assetState = "FAILED"
					}
				}
				if noVideo {
					return fmt.Sprintf(`{"type":"appPreviews","id":%q,"attributes":{"previewFrameTimeCode":"00:00:01:00","assetDeliveryState":{"state":%q},"uploadOperations":[{"method":"PUT","url":"https://upload.example/part","length":1,"offset":0}]}}`, id, assetState)
				}
				videoState := fmt.Sprintf(`"state":%q,`, strings.TrimPrefix(state, "VIDEO_"))
				if state == "ERRORS_ONLY" {
					videoState = ""
				}
				return fmt.Sprintf(`{"type":"appPreviews","id":%q,"attributes":{"sourceFileChecksum":%q,"previewFrameTimeCode":"00:00:01:00","assetDeliveryState":{"state":%q},"videoDeliveryState":{%s"errors":[{"code":"SPEC_MISMATCH"}]},"uploadOperations":[{"method":"PUT","url":"https://upload.example/part","length":1,"offset":0}]}}`, id, checksum, assetState, videoState)
			}
			list := func(item func(string) string) string {
				items := make([]string, len(members))
				for i, member := range members {
					items[i] = item(member)
				}
				return `{"data":[` + strings.Join(items, ",") + `]}`
			}
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				id := strings.TrimPrefix(req.URL.Path, "/v1/appPreviews/")
				switch {
				case req.URL.Host == "upload.example":
					return jsonHTTPResponse(http.StatusOK, ""), nil
				case req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appPreviewSets":
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`), nil
				case req.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
					// The collection is not in store page order; the relationship is.
					slices.Reverse(members)
					defer slices.Reverse(members)
					return jsonHTTPResponse(http.StatusOK, list(preview)), nil
				case req.URL.Path == "/v1/appPreviewSets/set-1/relationships/appPreviews":
					if tc.orderFails {
						return jsonHTTPResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"order not readable"}]}`), nil
					}
					return jsonHTTPResponse(http.StatusOK, list(func(id string) string { return fmt.Sprintf(`{"type":"appPreviews","id":%q}`, id) })), nil
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appPreviews":
					if len(members) >= 3 {
						t.Error("the set already has three previews")
					}
					if tc.posts > 0 && created == tc.posts {
						return jsonHTTPResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"refused"}]}`), nil
					}
					created++
					members = append(members, fmt.Sprintf("new-%d", created))
					return jsonHTTPResponse(http.StatusCreated, `{"data":`+preview(members[len(members)-1])+`}`), nil
				case req.Method == http.MethodDelete && id == tc.keeps:
					return jsonHTTPResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR"}]}`), nil
				case req.Method == http.MethodDelete && slices.Contains(members, id):
					members = slices.DeleteFunc(members, func(member string) bool { return member == id })
					return jsonHTTPResponse(http.StatusNoContent, ""), nil
				case slices.Contains(members, id):
					if req.Method == http.MethodGet {
						reads[id]++
					}
					if req.Method == http.MethodPatch {
						body, _ := io.ReadAll(req.Body)
						if strings.Contains(string(body), "previewFrameTimeCode") {
							frames++
							if tc.frameFails {
								return jsonHTTPResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"frame refused"}]}`), nil
							}
						}
					}
					return jsonHTTPResponse(http.StatusOK, `{"data":`+preview(id)+`}`), nil
				}
				t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				return jsonHTTPResponse(http.StatusBadRequest, `{}`), nil
			})
			installDefaultTransport(t, transport)
			d, stdout, _ := newTestDeps(t, stubClient(t, transport))
			root := rootcmd.RootCommandWithDeps("1.2.3", d)
			args := append([]string{"video-previews", "upload", "--version-localization", "LOC_123", "--path", dir, "--device-type", "IPHONE_65", "--output", "json"}, tc.flags...)
			if err := root.Parse(args); err != nil {
				t.Fatal(err)
			}
			var err error
			synctest.Test(t, func(*testing.T) { err = root.Run(context.Background()) })
			if !slices.Equal(members, tc.wantMembers) || (err != nil) != (tc.wantErr != "") {
				t.Fatalf("previews %v, error %v; want %v", members, err, tc.wantMembers)
			}
			if strings.HasPrefix(tc.name, "video state never reported") && !strings.Contains(stdout.String(), `"failures":[{"fileName":"01.mov"`) {
				t.Fatalf("receipt = %s, want 01.mov under failures", stdout)
			}
			if tc.wantFrames != 0 && frames != tc.wantFrames {
				t.Fatalf("%d poster frames set, want %d", frames, tc.wantFrames)
			}
			if code := rootcmd.ExitCodeFromError(err); tc.wantExit != 0 && code != tc.wantExit {
				t.Fatalf("exit code %d, want %d", code, tc.wantExit)
			}
			message := fmt.Sprint(err)
			if hinted, ok := errors.AsType[*shared.HintedError](err); ok {
				message += hinted.Hint
			}
			if err != nil && (!strings.Contains(message, tc.wantErr) || (tc.notInErr != "" && strings.Contains(message, tc.notInErr))) {
				t.Fatalf("error = %s, want %q", message, tc.wantErr)
			}
		})
	}
}
