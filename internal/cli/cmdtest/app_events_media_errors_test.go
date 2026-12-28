package cmdtest

import (
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// Catches an unusable --path being reported only after the localization lookup
// reached App Store Connect, and being reported as an unclassified failure.
func TestAppEventMediaCreateRejectsUnusablePathBeforeRequests(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.png")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatalf("write empty file: %v", err)
	}
	missing := filepath.Join(dir, "missing.png")

	tests := []struct {
		name     string
		args     []string
		wantCode shared.DiagnosticCode
	}{
		{"screenshot missing file", []string{"app-events", "screenshots", "create", "--event-id", "EVENT_1", "--path", missing, "--asset-type", "EVENT_CARD"}, shared.DiagnosticFileNotFound},
		{"screenshot empty file", []string{"app-events", "screenshots", "create", "--event-id", "EVENT_1", "--path", empty, "--asset-type", "EVENT_CARD"}, shared.DiagnosticFileInvalidFormat},
		{"video clip missing file", []string{"app-events", "video-clips", "create", "--event-id", "EVENT_1", "--path", missing, "--asset-type", "EVENT_CARD"}, shared.DiagnosticFileNotFound},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := runRootWithDeps(t, stubClient(t, asctest.NewRegistry(t)), test.args...)

			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok || diagnostic.Code != test.wantCode || diagnostic.Parameter != "--path" {
				t.Fatalf("diagnostic = %+v (ok=%v), want %s for --path; err=%v", diagnostic, ok, test.wantCode, err)
			}
			if !shared.IsValidationError(err) {
				t.Fatalf("err = %v, want a validation error", err)
			}
		})
	}
}

// Catches a FAILED delivery being reported as an unclassified failure without
// the delete step a retry needs: App Store Connect refuses another upload of
// the same asset type while the failed screenshot remains.
func TestAppEventScreenshotsCreateFailedDeliveryNamesDeleteStep(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	path := filepath.Join(t.TempDir(), "card.png")
	if err := os.WriteFile(path, []byte("card-bytes"), 0o600); err != nil {
		t.Fatalf("write screenshot: %v", err)
	}
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appEventScreenshots":
			return statusJSONResponse(`{"data":{"type":"appEventScreenshots","id":"shot-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/shot-1","length":10,"offset":0}]}}}`), nil
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appEventScreenshots/shot-1":
			return statusJSONResponse(`{"data":{"type":"appEventScreenshots","id":"shot-1"}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appEventScreenshots/shot-1":
			return statusJSONResponse(`{"data":{"type":"appEventScreenshots","id":"shot-1","attributes":{"assetDeliveryState":{"state":"FAILED"},"appEventAssetType":"EVENT_CARD"}}}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	installDefaultTransport(t, transport)

	_, _, err := runRootWithDeps(t, stubClient(t, transport),
		"app-events", "screenshots", "create",
		"--localization-id", "LOC_1",
		"--path", path,
		"--asset-type", "EVENT_CARD",
	)

	const wantStep = `delete it with asc app-events screenshots delete --screenshot-id "shot-1" --confirm`
	if err == nil || !strings.Contains(err.Error(), wantStep) {
		t.Fatalf("err = %v, want it to contain %q", err, wantStep)
	}
	diagnostic, ok := shared.DiagnosticFromError(err)
	if !ok || diagnostic.Code != shared.DiagnosticFileInvalidFormat || !shared.IsValidationError(err) {
		t.Fatalf("diagnostic = %+v (ok=%v), validation=%v; want a file_invalid_format validation error", diagnostic, ok, shared.IsValidationError(err))
	}
}

// Catches a failed transfer leaving its reservation attached, where App Store
// Connect refuses the retry of the same asset type.
func TestAppEventMediaCreateFailedTransferDeletesReservation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "card.mov")
	if err := os.WriteFile(path, []byte("card-bytes"), 0o600); err != nil {
		t.Fatalf("write media: %v", err)
	}
	for _, test := range []struct{ command, resource string }{
		{"screenshots", "appEventScreenshots"},
		{"video-clips", "appEventVideoClips"},
	} {
		t.Run(test.command, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			deleted := false
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodPost && req.URL.Path == "/v1/"+test.resource:
					return statusJSONResponse(`{"data":{"type":"` + test.resource + `","id":"media-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/media-1","length":10,"offset":0}]}}}`), nil
				case req.Method == http.MethodPut && req.URL.Host == "upload.example":
					return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				case req.Method == http.MethodDelete && req.URL.Path == "/v1/"+test.resource+"/media-1":
					deleted = true
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})
			installDefaultTransport(t, transport)

			_, _, err := runRootWithDeps(t, stubClient(t, transport),
				"app-events", test.command, "create",
				"--localization-id", "LOC_1", "--path", path, "--asset-type", "EVENT_CARD",
			)
			if err == nil || !strings.Contains(err.Error(), "upload failed") {
				t.Fatalf("err = %v, want the upload failure", err)
			}
			if !deleted {
				t.Fatal("the reservation of the failed upload was not deleted")
			}
		})
	}
}

// Catches media that App Store Connect may have accepted being deleted after
// the reply to its commit was lost.
func TestAppEventMediaCreateFailedCommitDeletesOnlyRefusedMedia(t *testing.T) {
	path := filepath.Join(t.TempDir(), "card.mov")
	if err := os.WriteFile(path, []byte("card-bytes"), 0o600); err != nil {
		t.Fatalf("write media: %v", err)
	}
	for _, test := range []struct {
		name, command, resource string
		refused                 bool
	}{
		{name: "screenshot reply lost", command: "screenshots", resource: "appEventScreenshots"},
		{name: "video clip reply lost", command: "video-clips", resource: "appEventVideoClips"},
		{name: "video clip refused", command: "video-clips", resource: "appEventVideoClips", refused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			deleted := false
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodPost && req.URL.Path == "/v1/"+test.resource:
					return statusJSONResponse(`{"data":{"type":"` + test.resource + `","id":"media-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/media-1","length":10,"offset":0}]}}}`), nil
				case req.Method == http.MethodPut && req.URL.Host == "upload.example":
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				case req.Method == http.MethodPatch && req.URL.Path == "/v1/"+test.resource+"/media-1":
					if test.refused {
						return jsonHTTPResponse(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE","title":"Unprocessable"}]}`), nil
					}
					return nil, errors.New("stream error: stream ID 3; PROTOCOL_ERROR; received from peer")
				case req.Method == http.MethodDelete && req.URL.Path == "/v1/"+test.resource+"/media-1":
					deleted = true
					return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})
			installDefaultTransport(t, transport)

			_, _, err := runRootWithDeps(t, stubClient(t, transport),
				"app-events", test.command, "create",
				"--localization-id", "LOC_1", "--path", path, "--asset-type", "EVENT_CARD",
			)
			if err == nil || deleted != test.refused || strings.Contains(err.Error(), "may still have been accepted") == test.refused {
				t.Fatalf("err = %v, deleted = %t, want the media deleted only when the commit was refused", err, deleted)
			}
		})
	}
}

// Catches media being uploaded to another event or locale when
// --localization-id contradicts --event-id or --locale, and a matching
// combination being refused.
func TestAppEventMediaRejectsContradictingLocalizationSelectors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "card.png")
	if err := os.WriteFile(path, []byte("card-bytes"), 0o600); err != nil {
		t.Fatalf("write media: %v", err)
	}
	for _, test := range []struct {
		name, want string
		args       []string
	}{
		{"screenshot for another event", `"LOC_2" does not belong to --event-id "EVENT_1"`, []string{"screenshots", "create", "--event-id", "EVENT_1", "--localization-id", "LOC_2", "--path", path, "--asset-type", "EVENT_CARD"}},
		{"video clip for another locale of the event", `is for locale "en-US", not --locale "fr-FR"`, []string{"video-clips", "create", "--event-id", "EVENT_1", "--localization-id", "LOC_1", "--locale", "fr-FR", "--path", path, "--asset-type", "EVENT_CARD"}},
		{"list for another locale", `is for locale "fr-FR", not --locale "en-US"`, []string{"screenshots", "list", "--localization-id", "LOC_2", "--locale", "en-US"}},
		{"matching event and locale", "", []string{"screenshots", "list", "--event-id", "EVENT_1", "--localization-id", "LOC_1", "--locale", "en_US"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/appEvents/EVENT_1/localizations":
					return statusJSONResponse(`{"data":[{"type":"appEventLocalizations","id":"LOC_1","attributes":{"locale":"en-US"}}]}`), nil
				case "GET /v1/appEventLocalizations/LOC_1/appEventScreenshots":
					return statusJSONResponse(`{"data":[]}`), nil
				case "GET /v1/appEventLocalizations/LOC_2":
					return statusJSONResponse(`{"data":{"type":"appEventLocalizations","id":"LOC_2","attributes":{"locale":"fr-FR"}}}`), nil
				}
				t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				return nil, errors.New("unexpected request")
			})
			installDefaultTransport(t, transport)
			_, stderr, err := runRootWithDeps(t, stubClient(t, transport), append([]string{"app-events"}, test.args...)...)
			if test.want == "" {
				if err != nil {
					t.Fatalf("matching selectors refused: %v, stderr = %q", err, stderr)
				}
				return
			}
			if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, test.want) {
				t.Fatalf("err = %v, stderr = %q, want a usage error with %q", err, stderr, test.want)
			}
		})
	}
}
