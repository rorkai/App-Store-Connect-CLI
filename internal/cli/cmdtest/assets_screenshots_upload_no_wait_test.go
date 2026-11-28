package cmdtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// --no-wait must check each committed screenshot exactly once instead of
// polling until processing finishes. Unconfirmed commits and failed deliveries,
// with or without --no-wait, must exit non-zero with the JSON receipt and a
// failure artifact and recovery guidance appropriate to the delivery state.
func TestRunScreenshotsUploadChecksDeliveryState(t *testing.T) {
	tests := []struct {
		name             string
		wait             bool
		partial          bool
		state            string
		wantCode         int
		wantState        string
		wantStderr       string
		wantPendingState string
	}{
		{name: "committed", state: "UPLOAD_COMPLETE", wantCode: cmd.ExitSuccess, wantState: "UPLOAD_COMPLETE"},
		{name: "processed", state: "COMPLETE", wantCode: cmd.ExitSuccess, wantState: "COMPLETE"},
		{name: "awaiting", state: "AWAITING_UPLOAD", wantCode: cmd.ExitError, wantStderr: `upload commit not confirmed: delivery state "AWAITING_UPLOAD"`, wantPendingState: "UPLOAD_COMPLETE"},
		{name: "missing state", wantCode: cmd.ExitError, wantStderr: "upload commit not confirmed: missing delivery state", wantPendingState: "UPLOAD_COMPLETE"},
		{name: "failed", state: "FAILED", wantCode: cmd.ExitError, wantStderr: "delivery failed: IMAGE_INCORRECT_DIMENSIONS", wantPendingState: "FAILED"},
		{name: "wait failed", wait: true, state: "FAILED", wantCode: cmd.ExitError, wantStderr: "delivery failed: IMAGE_INCORRECT_DIMENSIONS", wantPendingState: "FAILED"},
		{name: "partial failed", partial: true, state: "FAILED", wantCode: cmd.ExitError, wantStderr: "delivery failed: IMAGE_INCORRECT_DIMENSIONS", wantPendingState: "FAILED"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")

			workDir := t.TempDir()
			file := writeCmdtestScreenshotPNG(t, workDir, "01-home.png")
			files := []string{file}
			completed := 0
			if test.partial {
				files = append(files, writeCmdtestScreenshotPNG(t, workDir, "02-settings.png"), writeCmdtestScreenshotPNG(t, workDir, "03-profile.png"))
				file = workDir
				completed = 1
			}
			failedID := fmt.Sprintf("new-%d", completed+1)

			originalTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })

			var mu sync.Mutex
			stateChecks := make(map[string]int)
			creates := 0
			http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
					return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
				case req.Method == http.MethodGet && (req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots" ||
					req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots"):
					return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
					creates++
					if creates > completed+1 {
						t.Fatalf("unexpected reservation after failed delivery: %d", creates)
					}
					return screenshotsUploadJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-%d","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-%d","length":%d,"offset":0}]}}}`, creates, creates, cmdtestFileSize(t, files[creates-1])))
				case req.Method == http.MethodPut && req.URL.Host == "upload.example":
					return screenshotsUploadJSONResponse(http.StatusOK, `{}`)
				case req.Method == http.MethodPatch && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
					return screenshotsUploadJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":%q,"attributes":{"uploaded":true,"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`, filepath.Base(req.URL.Path)))
				case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
					id := filepath.Base(req.URL.Path)
					mu.Lock()
					stateChecks[id]++
					check := stateChecks[id]
					mu.Unlock()
					if check > 1 {
						return screenshotsUploadJSONResponse(http.StatusBadRequest, `{"errors":[{"detail":"unexpected extra state check"}]}`)
					}
					state := test.state
					if test.partial && id == "new-1" {
						state = "COMPLETE"
					}
					if state == "" {
						return screenshotsUploadJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":%q,"attributes":{}}}`, id))
					}
					return screenshotsUploadJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":%q,"attributes":{"assetDeliveryState":{"state":%q,"errors":[{"code":"IMAGE_INCORRECT_DIMENSIONS","description":"bad size"}]}}}}`, id, state))
				case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
					return screenshotsUploadJSONResponse(http.StatusNoContent, "")
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})

			previousDir, err := os.Getwd()
			if err != nil {
				t.Fatalf("Getwd() error: %v", err)
			}
			if err := os.Chdir(workDir); err != nil {
				t.Fatalf("Chdir() error: %v", err)
			}
			t.Cleanup(func() { _ = os.Chdir(previousDir) })

			args := []string{
				"screenshots", "upload",
				"--version-localization", "LOC_123",
				"--path", file,
				"--device-type", "IPHONE_65",
				"--concurrency", "1",
				"--output", "json",
			}
			if !test.wait {
				args = append(args, "--no-wait")
			}
			var code int
			stdout, stderr := captureOutput(t, func() {
				code = cmd.Run(args, "1.2.3")
			})
			if code != test.wantCode {
				t.Fatalf("exit code = %d, want %d; stderr = %q", code, test.wantCode, stderr)
			}

			if len(stateChecks) != completed+1 {
				t.Fatalf("state checks = %v, want one per committed asset", stateChecks)
			}
			for id, count := range stateChecks {
				if count != 1 {
					t.Fatalf("state checks for %s = %d, want exactly 1", id, count)
				}
			}
			var result struct {
				FailureArtifactPath string `json:"failureArtifactPath"`
				Pending             int    `json:"pending"`
				Results             []struct {
					AssetID string `json:"assetId"`
					State   string `json:"state"`
				} `json:"results"`
			}
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("parse stdout: %v\nstdout=%s", err, stdout)
			}
			if test.wantStderr != "" {
				if !strings.Contains(stderr, "screenshot "+failedID+" "+test.wantStderr) {
					t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
				}
				if len(result.Results) != completed || result.Pending != len(files)-completed || result.FailureArtifactPath == "" {
					t.Fatalf("expected completed results and pending failure receipt, got %s", stdout)
				}
				if test.partial && (result.Results[0].AssetID != "new-1" || result.Results[0].State != "COMPLETE") {
					t.Fatalf("completed screenshot lost: %+v", result.Results)
				}
				if test.wantPendingState == "FAILED" {
					if strings.Contains(stderr, "--resume") || !strings.Contains(stderr, "keep completed screenshots") || !strings.Contains(stderr, "--skip-existing --dry-run") {
						t.Fatalf("failed delivery needs cleanup guidance on the initial error, got %q", stderr)
					}
				} else if !strings.Contains(stderr, "Hint: verify the target, then") || !strings.Contains(stderr, "--resume") {
					t.Fatalf("unconfirmed delivery should retain its resume hint, got %q", stderr)
				}
				data, err := os.ReadFile(result.FailureArtifactPath)
				if err != nil {
					t.Fatal(err)
				}
				var artifact struct {
					PendingFiles  []string `json:"pendingFiles"`
					PendingAssets []struct {
						AssetID string `json:"assetId"`
						State   string `json:"state"`
					} `json:"pendingAssets"`
				}
				if err := json.Unmarshal(data, &artifact); err != nil {
					t.Fatal(err)
				}
				if len(artifact.PendingAssets) != 1 || artifact.PendingAssets[0].AssetID != failedID || artifact.PendingAssets[0].State != test.wantPendingState {
					t.Fatalf("pending assets = %+v, want %s in %s", artifact.PendingAssets, failedID, test.wantPendingState)
				}
				if !slices.Equal(artifact.PendingFiles, files[completed:]) {
					t.Fatalf("pending files = %v, want %v", artifact.PendingFiles, files[completed:])
				}
				return
			}
			if len(result.Results) != 1 || result.Results[0].AssetID != "new-1" || result.Results[0].State != test.wantState {
				t.Fatalf("results = %+v, want new-1 in %s", result.Results, test.wantState)
			}
		})
	}
}
