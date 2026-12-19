package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunMetadataPullFailuresAfterReadsAreClassified(t *testing.T) {
	newServer := func(t *testing.T, mediaStatus int) *httptest.Server {
		t.Helper()
		var serverURL string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch req.URL.Path {
			case "/v1/apps/123456789/appStoreVersions":
				fmt.Fprint(w, `{"data":[{"type":"appStoreVersions","id":"VERSION_ID","attributes":{"versionString":"1.0","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`)
			case "/v1/apps/123456789/appInfos":
				fmt.Fprint(w, `{"data":[{"type":"appInfos","id":"APP_INFO","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`)
			case "/v1/appInfos/APP_INFO/appInfoLocalizations":
				fmt.Fprint(w, `{"data":[{"type":"appInfoLocalizations","id":"INFO_LOC","attributes":{"locale":"en-US","name":"App"}}],"links":{}}`)
			case "/v1/appStoreVersions/VERSION_ID/appStoreVersionLocalizations":
				fmt.Fprint(w, `{"data":[{"type":"appStoreVersionLocalizations","id":"LOC","attributes":{"locale":"en-US","description":"Desc"}}],"links":{}}`)
			case "/v1/appStoreVersionLocalizations/LOC/appPreviewSets":
				fmt.Fprint(w, `{"data":[{"type":"appPreviewSets","id":"SET","attributes":{"previewType":"IPHONE_65"}}],"links":{}}`)
			case "/v1/appPreviewSets/SET/appPreviews":
				fmt.Fprintf(w, `{"data":[{"type":"appPreviews","id":"PREVIEW","attributes":{"fileName":"demo.mp4","videoUrl":"%s/media/demo.mp4","previewFrameTimeCode":"00:00:01.000"}}],"links":{}}`, serverURL)
			case "/v1/appPreviewSets/SET/relationships/appPreviews":
				fmt.Fprint(w, `{"data":[{"type":"appPreviews","id":"PREVIEW"}],"links":{}}`)
			case "/media/demo.mp4":
				w.WriteHeader(mediaStatus)
			default:
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		serverURL = server.URL
		t.Cleanup(server.Close)
		return server
	}
	setup := func(t *testing.T, mediaStatus int) {
		t.Helper()
		resetReportFlags(t)
		tempDir := t.TempDir()
		t.Setenv("HOME", filepath.Join(tempDir, "home"))
		t.Setenv("ASC_APP_ID", "")
		t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
		t.Setenv("ASC_MAX_RETRIES", "0")
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
		useOutcomeTestClient(t, newServer(t, mediaStatus).URL)
	}

	t.Run("partial preview export keeps exit 1 and reports the download status", func(t *testing.T) {
		setup(t, http.StatusInternalServerError)
		dir := t.TempDir()
		gotExit, gotContext := captureOutcomeTelemetry(t)
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"metadata", "pull", "--app", "123456789", "--version", "1.0", "--dir", dir, "--include", "localizations,previews", "--output", "json"}, "5.15.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		var result struct {
			Failure string `json:"failure"`
		}
		if err := json.Unmarshal([]byte(stdout), &result); err != nil || result.Failure == "" {
			t.Fatalf("stdout = %q, want JSON result with failure: %v", stdout, err)
		}
		if want := "Error: metadata pull: partial export: "; !strings.HasPrefix(stderr, want) || strings.Count(stderr, "Error:") != 1 {
			t.Fatalf("stderr = %q, want prefix %q with one error line", stderr, want)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeAPIServerError, shared.DiagnosticRequestFailed, "")
		if gotContext.HTTPStatus != http.StatusInternalServerError {
			t.Fatalf("http status = %d, want %d", gotContext.HTTPStatus, http.StatusInternalServerError)
		}
	})

	t.Run("refused preview link is not an API key failure", func(t *testing.T) {
		setup(t, http.StatusForbidden)
		gotExit, gotContext := captureOutcomeTelemetry(t)
		_, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"metadata", "pull", "--app", "123456789", "--version", "1.0", "--dir", t.TempDir(), "--include", "localizations,previews", "--output", "json"}, "5.15.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		if !strings.Contains(stderr, "refused the download link") || strings.Contains(stderr, "API key") || strings.Contains(stderr, "/media/") {
			t.Fatalf("stderr = %q, want the media link hint without the API key hint or the URL", stderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeAPIClientError, shared.DiagnosticRequestFailed, "")
	})

	t.Run("unwritable --dir is a local file failure", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("directory permission bits do not deny writes here")
		}
		setup(t, http.StatusInternalServerError)
		dir := filepath.Join(t.TempDir(), "metadata")
		if err := os.Mkdir(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		gotExit, gotContext := captureOutcomeTelemetry(t)
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"metadata", "pull", "--app", "123456789", "--version", "1.0", "--dir", dir, "--output", "json"}, "5.15.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		if want := "Error: metadata pull: write "; stdout != "" || !strings.HasPrefix(stderr, want) {
			t.Fatalf("stdout=%q stderr=%q, want stderr prefix %q", stdout, stderr, want)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticFilePermissionDenied, "--dir")
	})
}
