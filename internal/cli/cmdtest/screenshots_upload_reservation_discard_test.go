package cmdtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// A screenshot upload deletes the reservation it created when the bytes never
// arrive, exactly once, and leaves the file resumable. It never deletes after a
// commit attempt, whose outcome may be unknown.
func TestScreenshotsUploadDiscardsItsReservationBeforeCommit(t *testing.T) {
	for _, tc := range []struct {
		name                                                  string
		noOperations, transferFails, deleteFails, commitFails bool
		wantDeletes, wantCommits, wantExit                    int
		wantPendingAsset                                      bool
		wantStderr, wantJSONHint                              string
	}{
		{name: "reservation without upload operations", noOperations: true, wantDeletes: 1, wantStderr: "Deleted reserved screenshot new-1\n", wantJSONHint: "--resume FILE"},
		{name: "transfer failure", transferFails: true, wantDeletes: 1, wantStderr: "Deleted reserved screenshot new-1\n", wantJSONHint: "--resume FILE"},
		{
			name: "failed delete keeps the reservation and the upload failure's exit code", noOperations: true, deleteFails: true, wantDeletes: 1, wantExit: rootcmd.ExitError, wantPendingAsset: true,
			wantStderr: "asc screenshots delete --id new-1 --confirm", wantJSONHint: "asc screenshots delete --id SCREENSHOT_ID --confirm",
		},
		{name: "commit failure keeps the reservation", commitFails: true, wantCommits: 1, wantPendingAsset: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []string{"text", "json"} {
				setupAuth(t)
				t.Setenv("ASC_APP_ID", "")
				t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
				workDir := t.TempDir()
				t.Chdir(workDir)
				file := writeCmdtestScreenshotPNG(t, workDir, "01-home.png")
				operations := fmt.Sprintf(`,"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-1","length":%d,"offset":0}]`, cmdtestFileSize(t, file))
				if tc.noOperations {
					operations = ""
				}
				deletes, commits := 0, 0
				originalTransport := http.DefaultTransport
				t.Cleanup(func() { http.DefaultTransport = originalTransport })
				http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch {
					case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
					case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appScreenshotSets/set-1/"):
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
					case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123":
						return screenshotsUploadJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"not found"}]}`)
					case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
						return screenshotsUploadJSONResponse(http.StatusCreated, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"assetDeliveryState":{"state":"AWAITING_UPLOAD"}`+operations+`}}}`)
					case req.Method == http.MethodPut && req.URL.Host == "upload.example":
						if tc.transferFails {
							return screenshotsUploadJSONResponse(http.StatusForbidden, `{}`)
						}
						return screenshotsUploadJSONResponse(http.StatusOK, `{}`)
					case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-1":
						commits++
						return screenshotsUploadJSONResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"conflict","detail":"conflict"}]}`)
					case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-1":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"assetDeliveryState":{"state":"AWAITING_UPLOAD"}}}}`)
					case req.Method == http.MethodDelete && req.URL.Path == "/v1/appScreenshots/new-1":
						deletes++
						if commits > 0 {
							t.Error("deleted the screenshot after a commit attempt")
						}
						if tc.deleteFails {
							return screenshotsUploadJSONResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"conflict","detail":"conflict"}]}`)
						}
						return screenshotsUploadJSONResponse(http.StatusNoContent, ``)
					}
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					return screenshotsUploadJSONResponse(http.StatusNotFound, `{"errors":[]}`)
				})

				var code int
				stdout, stderr := captureOutput(t, func() {
					code = rootcmd.Run([]string{"--error-format", mode, "screenshots", "upload", "--version-localization", "LOC_123", "--device-type", "IPHONE_65", "--path", file, "--output", "json"}, "1.2.3")
				})
				if code == 0 || (tc.wantExit != 0 && code != tc.wantExit) || deletes != tc.wantDeletes || commits != tc.wantCommits {
					t.Fatalf("%s: exit %d, deletes %d, commits %d; want %d deletes and %d commits; stderr %q", mode, code, deletes, commits, tc.wantDeletes, tc.wantCommits, stderr)
				}
				var result struct {
					FailureArtifactPath string `json:"failureArtifactPath"`
				}
				if err := json.Unmarshal([]byte(stdout), &result); err != nil || result.FailureArtifactPath == "" {
					t.Fatalf("%s: stdout %q (err %v), want a resume receipt", mode, stdout, err)
				}
				receipt, err := os.ReadFile(result.FailureArtifactPath)
				if err != nil {
					t.Fatal(err)
				}
				if got := strings.Contains(string(receipt), `"pendingAssets"`); got != tc.wantPendingAsset || !strings.Contains(string(receipt), "01-home.png") {
					t.Fatalf("%s: receipt %s, want pending asset %v and the file still pending", mode, receipt, tc.wantPendingAsset)
				}
				if mode == "text" && !strings.Contains(stderr, tc.wantStderr) {
					t.Fatalf("stderr %q, want %q", stderr, tc.wantStderr)
				}
				if mode == "json" {
					var envelope struct {
						Error struct{ Hint string } `json:"error"`
					}
					if err := json.Unmarshal([]byte(stderr[strings.LastIndex(stderr, `{"schema_version"`):]), &envelope); err != nil || !strings.Contains(envelope.Error.Hint, tc.wantJSONHint) || strings.Contains(envelope.Error.Hint, "new-1") {
						t.Fatalf("JSON hint %q (err %v), want %q without the screenshot ID", envelope.Error.Hint, err, tc.wantJSONHint)
					}
				}
			}
		})
	}
}
