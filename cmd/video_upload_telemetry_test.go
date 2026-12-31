package cmd

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestScreenshotUploadTelemetry(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_UPLOAD_LOCK", "0")
	t.Setenv("ASC_APP_ID", "")
	t.Chdir(t.TempDir())
	file := writeCmdNotFoundTestPNG(t, t.TempDir(), "image.png")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/appStoreVersionLocalizations/loc/appScreenshotSets":
			_, _ = fmt.Fprint(w, `{"data":[{"type":"appScreenshotSets","id":"set","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}]}`)
		case "GET /v1/appScreenshotSets/set/appScreenshots", "GET /v1/appScreenshotSets/set/relationships/appScreenshots":
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		case "GET /v1/appStoreVersionLocalizations/loc":
			http.NotFound(w, r)
		case "POST /v1/appScreenshots":
			w.WriteHeader(http.StatusConflict)
			_, _ = fmt.Fprint(w, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Conflict"}]}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	client := newHTTPStatusTestClient(t, server.URL)
	t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))
	original := emitTelemetry
	t.Cleanup(func() { emitTelemetry = original })
	var event telemetry.Event
	emitTelemetry = func(name, version string, elapsed time.Duration, code int, facts telemetry.EventContext) {
		event, _ = telemetry.BuildEventWithContext(name, version, elapsed, code, facts)
	}
	_, stderr := captureCommandOutput(t, func() {
		if Run([]string{"screenshots", "upload", "--version-localization", "loc", "--path", file, "--device-type", "IPHONE_65"}, "1.2.3") == ExitSuccess {
			t.Error("upload succeeded after reservation failed")
		}
	})
	if event.UploadPhase == nil || *event.UploadPhase != "reserve" || event.UploadSizeBucket != nil || event.HTTPStatus == nil || *event.HTTPStatus != 409 {
		t.Fatalf("expected reservation failure without a size, stderr %q", stderr)
	}
}

func TestVideoUploadTelemetry(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_UPLOAD_LOCK", "0")
	t.Setenv("ASC_APP_ID", "")
	dir := t.TempDir()
	for name, size := range map[string]int{"01.mov": 5, "02.mov": 1 << 20} {
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var committed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/appStoreVersionLocalizations/loc/appPreviewSets":
			_, _ = fmt.Fprint(w, `{"data":[{"type":"appPreviewSets","id":"set","attributes":{"previewType":"IPHONE_65"}}]}`)
		case "GET /v1/appPreviewSets/set/appPreviews":
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		case "POST /v1/appPreviews":
			if committed.Load() {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprintf(w, `{"data":{"type":"appPreviews","id":"first","attributes":{"uploadOperations":[{"method":"PUT","url":"http://%s/part","offset":0,"length":5}]}}}`, r.Context().Value(http.LocalAddrContextKey).(net.Addr).String())
		case "PUT /part":
			w.WriteHeader(http.StatusOK)
		case "PATCH /v1/appPreviews/first":
			committed.Store(true)
			_, _ = fmt.Fprint(w, `{"data":{"type":"appPreviews","id":"first","attributes":{"videoDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
		case "DELETE /v1/appPreviews/first":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	client := newHTTPStatusTestClient(t, server.URL)
	t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))
	original := emitTelemetry
	t.Cleanup(func() { emitTelemetry = original })
	var event telemetry.Event
	emitTelemetry = func(name, version string, elapsed time.Duration, code int, facts telemetry.EventContext) {
		event, _ = telemetry.BuildEventWithContext(name, version, elapsed, code, facts)
	}
	_, stderr := captureCommandOutput(t, func() {
		if Run([]string{"video-previews", "upload", "--version-localization", "loc", "--path", dir, "--device-type", "IPHONE_65", "--no-wait"}, "1.2.3") == ExitSuccess {
			t.Error("upload succeeded after a dropped reservation response")
		}
	})
	if event.UploadPhase == nil || *event.UploadPhase != "reserve" || event.UploadSizeBucket == nil || *event.UploadSizeBucket != "1mb_10mb" {
		t.Fatalf("want the failed second video's phase and range, got %+v, stderr %q", event, stderr)
	}
}
