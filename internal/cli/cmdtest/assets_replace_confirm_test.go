package cmdtest

import (
	"crypto/md5"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestUploadReplaceRequiresConfirm(t *testing.T) {
	for _, test := range []struct {
		command string
		wantErr string
	}{
		{command: "screenshots", wantErr: "--confirm is required to delete existing screenshots with --replace"},
		{command: "video-previews", wantErr: "Error: --confirm is required to delete existing previews with --replace\nHint: --replace deletes every existing preview in the target set. Preview the changes with --replace --dry-run, then rerun with --replace --confirm.\n"},
	} {
		t.Run(test.command, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			args := []string{
				test.command, "upload",
				"--version-localization", "LOC_123",
				"--path", filepath.Join(t.TempDir(), "media"),
				"--device-type", "IPHONE_65",
				"--replace",
			}
			stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, asctest.NewRegistry(t)), args...)

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp, got %v", runErr)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected replace confirmation error, got %q", stderr)
			}
		})
	}
}

func TestScreenshotsUploadReplaceDryRunDoesNotRequireConfirm(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	pathDir := t.TempDir()
	writePNG(t, filepath.Join(pathDir, "01-home.png"), 1284, 2778)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`))
	reg.Register(asctest.GET("/v1/appScreenshotSets/set-1/appScreenshots"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"old-1","attributes":{"fileName":"old.png","sourceFileChecksum":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","assetDeliveryState":{"state":"COMPLETE"}}}],"links":{}}`))

	reg.Register(asctest.GET("/v1/appScreenshotSets/set-1/relationships/appScreenshots", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"old-1"}],"links":{}}`))

	installScreenshotReplacementOwnershipFixture(t)
	stdout, stderr, runErr := runRootCommand(t, []string{
		"screenshots", "upload", "--app", "100",
		"--version-localization", "LOC_123",
		"--path", pathDir,
		"--device-type", "IPHONE_65",
		"--replace",
		"--dry-run",
		"--output", "json",
	})

	if runErr != nil {
		t.Fatalf("expected --dry-run to stay exempt from --confirm, got %v (stderr=%q)", runErr, stderr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload struct {
		DryRun  bool `json:"dryRun"`
		Results []struct {
			State string `json:"state"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
	}
	if !payload.DryRun {
		t.Fatalf("expected dryRun=true, got %s", stdout)
	}
	foundWouldDelete := false
	for _, item := range payload.Results {
		if item.State == "would-delete" {
			foundWouldDelete = true
		}
	}
	if !foundWouldDelete {
		t.Fatalf("expected a would-delete preview of the replace, got %s", stdout)
	}
}

func TestScreenshotsUploadReplaceWithConfirmDeletesExistingScreenshots(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	pathDir := t.TempDir()
	imagePath := filepath.Join(pathDir, "01-home.png")
	writePNG(t, imagePath, 1284, 2778)
	fileInfo, err := os.Stat(imagePath)
	if err != nil {
		t.Fatalf("stat screenshot: %v", err)
	}

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	data, err := os.ReadFile(imagePath)
	if err != nil {
		t.Fatal(err)
	}
	checksum := fmt.Sprintf("%x", md5.Sum(data))
	order := []string{"old-1"}
	deleted := make([]string, 0, 1)
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return statusJSONResponse(`{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			items := make([]map[string]any, 0, len(order))
			for _, id := range order {
				sourceChecksum := checksum
				if id == "old-1" {
					sourceChecksum = strings.Repeat("a", 32)
				}
				items = append(items, map[string]any{"type": "appScreenshots", "id": id, "attributes": map[string]any{"fileName": id + ".png", "sourceFileChecksum": sourceChecksum, "assetDeliveryState": map[string]string{"state": "COMPLETE"}}})
			}
			payload, err := json.Marshal(map[string]any{"data": items})
			if err != nil {
				return nil, err
			}
			return statusJSONResponse(string(payload)), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			items := make([]map[string]string, 0, len(order))
			for _, id := range order {
				items = append(items, map[string]string{"type": "appScreenshots", "id": id})
			}
			payload, err := json.Marshal(map[string]any{"data": items})
			if err != nil {
				return nil, err
			}
			return statusJSONResponse(string(payload)), nil
		case req.Method == http.MethodDelete && req.URL.Path == "/v1/appScreenshots/old-1":
			deleted = append(deleted, "old-1")
			order = slices.DeleteFunc(order, func(id string) bool { return id == "old-1" })
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{},
			}, nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			order = append(order, "new-1")
			return statusJSONResponse(fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-1","length":%d,"offset":0}]}}}`, fileInfo.Size())), nil
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{},
			}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-1":
			return statusJSONResponse(`{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploaded":true}}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-1":
			return statusJSONResponse(fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-1","attributes":{"sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}}`, checksum)), nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return statusJSONResponse(`{}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	installScreenshotReplacementOwnershipFixture(t)
	stdout, stderr, runErr := runRootCommand(t, []string{
		"screenshots", "upload", "--app", "100",
		"--version-localization", "LOC_123",
		"--path", pathDir,
		"--device-type", "IPHONE_65",
		"--replace",
		"--confirm",
		"--output", "json",
	})

	if runErr != nil {
		t.Fatalf("run error: %v (stderr=%q)", runErr, stderr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if len(deleted) != 1 || deleted[0] != "old-1" {
		t.Fatalf("expected the existing screenshot to be deleted, got %v", deleted)
	}

	var payload struct {
		Uploaded int `json:"uploaded"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
	}
	if payload.Uploaded != 1 {
		t.Fatalf("expected one uploaded screenshot, got %s", stdout)
	}
}
