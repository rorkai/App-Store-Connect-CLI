package assets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

func TestUploadScreenshotsReplaceValidatesOpenedFileBeforeDeletingExistingScreenshots(t *testing.T) {
	for _, tc := range []struct {
		name string
		want []string
	}{
		{name: "format changed", want: []string{"01-home.png", "JPEG", ".png"}},
		{name: "dimensions changed", want: []string{"01-home.png", "unsupported size 8x8", "APP_IPHONE_65"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testReplacementScreenshotValidation(t, tc.name == "dimensions changed", tc.want)
		})
	}
}

func testReplacementScreenshotValidation(t *testing.T, resize bool, wantErrors []string) {
	t.Helper()
	dir := t.TempDir()
	filePath := writeAssetsTestPNGWithSize(t, dir, "01-home.png", 1242, 2688)
	var replacementPath string
	if resize {
		replacementPath = writeAssetsTestPNGWithSize(t, dir, "replacement.png", 8, 8)
	} else {
		replacementPath = filepath.Join(dir, "replacement.jpg")
		replacement, err := os.Create(replacementPath)
		if err != nil {
			t.Fatalf("create replacement: %v", err)
		}
		if err := jpeg.Encode(replacement, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil); err != nil {
			replacement.Close()
			t.Fatalf("encode replacement: %v", err)
		}
		if err := replacement.Close(); err != nil {
			t.Fatalf("close replacement: %v", err)
		}
	}

	if err := validateScreenshotDimensions([]string{filePath}, "APP_IPHONE_65"); err != nil {
		t.Fatalf("initial screenshot preflight failed: %v", err)
	}

	if err := os.Rename(replacementPath, filePath); err != nil {
		t.Fatalf("replace validated screenshot: %v", err)
	}
	deleted := false
	reserved := false
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"old.png"}}],"links":{}}`)
		case req.Method == http.MethodDelete && req.URL.Path == "/v1/appScreenshots/existing-1":
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			reserved = true
			http.Error(w, "replacement reached reservation", http.StatusInternalServerError)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))

	_, err := uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{filePath}, false, true, false)
	if err == nil {
		t.Fatal("uploadScreenshots() error = nil, want invalid replacement")
	}
	for _, want := range wantErrors {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("uploadScreenshots() error = %q, want %q", err, want)
			break
		}
	}
	if deleted {
		t.Error("existing screenshot was deleted before the replacement mismatch was rejected")
	}
	if reserved {
		t.Error("replacement screenshot reached asset reservation")
	}
}

func TestUploadScreenshotsReplaceValidatesRootBeforeDeletingExistingScreenshots(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeAssetsTestPNG(t, outside, "01-home.png")
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatalf("create source symlink: %v", err)
	}
	filePath := filepath.Join(root, "linked", "01-home.png")

	deleted := false
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"old.png"}}],"links":{}}`)
		case req.Method == http.MethodDelete && req.URL.Path == "/v1/appScreenshots/existing-1":
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	}))

	_, err := uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{filePath}, false, true, false)
	if !errors.Is(err, rootfs.ErrSymlink) {
		t.Fatalf("uploadScreenshots() error = %v, want rootfs.ErrSymlink", err)
	}
	if deleted {
		t.Fatal("existing screenshot was deleted before the upload source root was validated")
	}
}

func TestUploadScreenshotsDryRunValidatesSourceRootBeforePreview(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := filepath.Join(t.TempDir(), "nested")
	if err := os.Mkdir(outsideDir, 0o700); err != nil {
		t.Fatalf("create outside directory: %v", err)
	}
	writeAssetsTestPNG(t, outsideDir, "01-home.png")
	linkDir := filepath.Join(rootDir, "linked")
	if err := os.Symlink(filepath.Dir(outsideDir), linkDir); err != nil {
		t.Fatalf("create source symlink: %v", err)
	}
	filePath := filepath.Join(linkDir, filepath.Base(outsideDir), "01-home.png")

	requests := 0
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests++
		writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
	}))

	_, err := uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{filePath}, false, false, true)
	if !errors.Is(err, rootfs.ErrSymlink) {
		t.Fatalf("uploadScreenshots() error = %v, want rootfs.ErrSymlink", err)
	}
	if requests != 0 {
		t.Fatalf("expected source validation before API lookup, got %d requests", requests)
	}
}

func TestUploadScreenshotsSkipExistingStartsUploadTimeoutAfterChecksumFiltering(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "200ms")
	t.Setenv("ASC_UPLOAD_TIMEOUT", "30s")
	t.Cleanup(asc.SetMediaPollIntervalsForTest(time.Millisecond, time.Millisecond))

	filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")
	fileSizeBytes := fileSize(t, filePath)

	origChecksumFunc := screenshotFileChecksumFunc
	screenshotFileChecksumFunc = func(path string) (string, error) {
		time.Sleep(250 * time.Millisecond)
		return computeFileChecksum(path)
	}
	t.Cleanup(func() {
		screenshotFileChecksumFunc = origChecksumFunc
	})

	deliveryCalls := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := req.Context().Err(); err != nil {
			t.Fatalf("request context error: %v", err)
		}

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			uploadURL := "http://" + req.Host + "/new-1"
			body := fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploadOperations":[{"method":"PUT","url":%q,"length":%d,"offset":0}]}}}`, uploadURL, fileSizeBytes)
			writeAssetsTestJSON(w, http.StatusCreated, body)
		case req.Method == http.MethodPut && req.URL.Path == "/new-1":
			writeAssetsTestJSON(w, http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-1":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-1":
			deliveryCalls++
			if deliveryCalls == 1 {
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
				return
			}
			writeAssetsTestJSON(w, http.StatusOK, asctest.CompletedScreenshot(t, "new-1", filePath))
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})
	client := newAssetsUploadTestHandlerClient(t, handler)
	originalTransport := http.DefaultTransport
	http.DefaultTransport = assetsHandlerTransport(handler)
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	var result asc.AppScreenshotUploadResult
	var err error
	synctest.Test(t, func(*testing.T) {
		result, err = uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{filePath}, true, false, false)
	})
	if err != nil {
		t.Fatalf("uploadScreenshots() error: %v", err)
	}

	if len(result.Results) != 1 {
		t.Fatalf("expected 1 upload result, got %d", len(result.Results))
	}
	if result.Results[0].AssetID != "new-1" {
		t.Fatalf("expected uploaded asset ID new-1, got %#v", result.Results[0])
	}
	if deliveryCalls != 2 {
		t.Fatalf("expected delivery polling to wait for the checksum, got %d request(s)", deliveryCalls)
	}
}

func TestUploadScreenshotsSkipExistingSettlesMissingRemoteChecksum(t *testing.T) {
	filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")
	checksum, err := computeFileChecksum(filePath)
	if err != nil {
		t.Fatalf("compute checksum: %v", err)
	}

	createCalls := 0
	detailCalls := 0
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"01-home.png","assetDeliveryState":{"state":"COMPLETE"}}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/existing-1":
			detailCalls++
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"01-home.png","sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}}`, checksum))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1"}],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			createCalls++
			writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","detail":"duplicate reservation"}]}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	}))

	result, err := uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{filePath}, true, false, false)
	if err != nil {
		t.Fatalf("uploadScreenshots() error: %v", err)
	}
	if createCalls != 0 {
		t.Fatalf("expected no screenshot reservation, got %d", createCalls)
	}
	if detailCalls != 1 {
		t.Fatalf("expected one checksum settlement request, got %d", detailCalls)
	}
	if len(result.Results) != 1 || !result.Results[0].Skipped || result.Results[0].AssetID != "existing-1" {
		t.Fatalf("expected existing screenshot to be skipped with its asset ID, got %#v", result.Results)
	}
}

func TestExecuteAppScreenshotUploadSkipExistingSettlesMissingRemoteChecksum(t *testing.T) {
	t.Run("complete", func(t *testing.T) {
		testMissingScreenshotChecksum(t, "COMPLETE", false)
	})
	t.Run("committed", func(t *testing.T) {
		testMissingScreenshotChecksum(t, "UPLOAD_COMPLETE", false)
	})
	t.Run("complete without waiting", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			testMissingScreenshotChecksum(t, "COMPLETE", true)
		})
	})
	t.Run("committed without waiting", func(t *testing.T) {
		testMissingScreenshotChecksum(t, "UPLOAD_COMPLETE", true)
	})
}

func testMissingScreenshotChecksum(t *testing.T, state string, noWait bool) {
	filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")
	checksum, err := computeFileChecksum(filePath)
	if err != nil {
		t.Fatalf("compute checksum: %v", err)
	}

	createCalls := 0
	detailCalls := 0
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"01-home.png","assetDeliveryState":{"state":%q}}}],"links":{}}`, state))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/existing-1":
			detailCalls++
			if noWait && detailCalls == 1 {
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appScreenshots","id":"existing-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
				return
			}
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"01-home.png","sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}}`, checksum))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1"}],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			createCalls++
			writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","detail":"duplicate reservation"}]}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	}))

	result, err := executeAppScreenshotUpload(withScreenshotNoWait(context.Background(), noWait), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps:           newAssetsUploadTestDeps(),
		Client:         client,
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		Files:          []string{filePath},
		SkipExisting:   true,
		Access:         appStoreVersionScreenshotSetAccess,
		BuildResult: func(localizationID string, set asc.Resource[asc.AppScreenshotSetAttributes], dryRun bool, results []asc.AssetUploadResultItem) asc.AppScreenshotUploadResult {
			return buildAppScreenshotUploadResult(localizationID, set, dryRun, results)
		},
	}, "")
	if createCalls != 0 {
		t.Fatalf("expected no screenshot reservation, got %d", createCalls)
	}
	if noWait {
		wantReads := 0
		if state == "COMPLETE" {
			wantReads = 1
		}
		if err == nil || !strings.Contains(shared.JSONRecoveryHint(err), "--skip-existing") || detailCalls != wantReads {
			t.Fatalf("expected recovery guidance without polling, got %v and %d detail calls", err, detailCalls)
		}
		return
	}
	if err != nil {
		t.Fatalf("executeAppScreenshotUpload() error: %v", err)
	}
	if detailCalls != 1 {
		t.Fatalf("expected one checksum settlement request, got %d", detailCalls)
	}
	if len(result.Results) != 1 || !result.Results[0].Skipped || result.Results[0].AssetID != "existing-1" {
		t.Fatalf("expected existing screenshot to be skipped with its asset ID, got %#v", result.Results)
	}
}

func TestExecuteAppScreenshotUploadSkipExistingDoesNotWaitForUndeliveredReservation(t *testing.T) {
	tests := []struct {
		name  string
		state string
	}{
		{name: "awaiting upload", state: "AWAITING_UPLOAD"},
		{name: "failed", state: "FAILED"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")
			detailCalls := 0
			client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
					writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"pending-1","attributes":{"fileName":"old.png","assetDeliveryState":{"state":%q}}}],"links":{}}`, tt.state))
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/pending-1":
					detailCalls++
					writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"fileName":"old.png","assetDeliveryState":{"state":%q}}}}`, tt.state))
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
				}
			}))

			var result asc.AppScreenshotUploadResult
			var err error
			synctest.Test(t, func(*testing.T) {
				result, err = executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
					Deps:           newAssetsUploadTestDeps(),
					Client:         client,
					LocalizationID: "LOC_123",
					DisplayType:    "APP_IPHONE_65",
					Files:          []string{filePath},
					SkipExisting:   true,
					DryRun:         true,
					RequestContext: func(ctx context.Context) (context.Context, context.CancelFunc) {
						return context.WithTimeout(ctx, 20*time.Millisecond)
					},
					Access: appStoreVersionScreenshotSetAccess,
					BuildResult: func(localizationID string, set asc.Resource[asc.AppScreenshotSetAttributes], dryRun bool, results []asc.AssetUploadResultItem) asc.AppScreenshotUploadResult {
						return buildAppScreenshotUploadResult(localizationID, set, dryRun, results)
					},
				}, "")
			})
			if err != nil {
				t.Fatalf("executeAppScreenshotUpload() error: %v", err)
			}
			if detailCalls != 0 {
				t.Fatalf("expected no settlement request for %s reservation, got %d", tt.state, detailCalls)
			}
			if len(result.Results) != 1 || result.Results[0].State != "would-upload" {
				t.Fatalf("expected unrelated local screenshot to remain uploadable, got %#v", result.Results)
			}
		})
	}
}

func TestExecuteAppScreenshotUploadSkipExistingHandlesFailedRemoteScreenshots(t *testing.T) {
	filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")
	checksum, err := computeFileChecksum(filePath)
	if err != nil {
		t.Fatalf("computeFileChecksum() error: %v", err)
	}

	for _, tt := range []struct {
		name           string
		remoteFileName string
		remoteChecksum string
		wantError      bool
		filenameOnly   bool
	}{
		{name: "different name same checksum", remoteFileName: "02-settings.png", remoteChecksum: checksum, wantError: true},
		{name: "same name absent checksum", remoteFileName: "01-home.png", wantError: true, filenameOnly: true},
		{name: "same name conflicting known checksum", remoteFileName: "01-home.png", remoteChecksum: "different-checksum"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
					attributes := fmt.Sprintf(`"fileName":%q,"assetDeliveryState":{"state":"FAILED"}`, tt.remoteFileName)
					if tt.remoteChecksum != "" {
						attributes = fmt.Sprintf(`"fileName":%q,"sourceFileChecksum":%q,"assetDeliveryState":{"state":"FAILED"}`, tt.remoteFileName, tt.remoteChecksum)
					}
					writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"failed-1","attributes":{%s}}],"links":{}}`, attributes))
				default:
					t.Fatalf("failed screenshot skip-existing handling must not mutate remote assets: %s %s", req.Method, req.URL.String())
				}
			}))

			result, err := executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
				Deps:           newAssetsUploadTestDeps(),
				Client:         client,
				LocalizationID: "LOC_123",
				DisplayType:    "APP_IPHONE_65",
				Files:          []string{filePath},
				SkipExisting:   true,
				DryRun:         true,
				Access:         appStoreVersionScreenshotSetAccess,
			}, "")
			if !tt.wantError {
				if err != nil {
					t.Fatalf("executeAppScreenshotUpload() error: %v", err)
				}
				if len(result.Results) != 1 || result.Results[0].State != "would-upload" {
					t.Fatalf("conflicting checksum should remain uploadable, got %#v", result.Results)
				}
				return
			}
			if err == nil {
				t.Fatal("expected failed remote screenshot to block --skip-existing")
			}
			hint := shared.JSONRecoveryHint(err)
			for _, want := range []string{"asc screenshots list --version-localization LOCALIZATION_ID", "verify", "asc screenshots delete --id SCREENSHOT_ID --confirm", "--skip-existing"} {
				if !strings.Contains(strings.ToLower(hint), strings.ToLower(want)) {
					t.Errorf("JSON hint %q missing %q", hint, want)
				}
			}
			for _, private := range []string{"failed-1", "01-home.png", "02-settings.png", "LOC_123"} {
				if strings.Contains(hint, private) {
					t.Fatalf("JSON hint exposed %q", private)
				}
			}
			deleteGuidance := `asc screenshots delete --id "failed-1" --confirm`
			if tt.filenameOnly {
				if !strings.Contains(err.Error(), "remote checksum is unavailable") || !strings.Contains(err.Error(), "Inspect it with") {
					t.Fatalf("filename-only remediation missing inspection guidance: %v", err)
				}
				inspectIndex := strings.Index(err.Error(), "Inspect it with")
				deleteIndex := strings.Index(err.Error(), deleteGuidance)
				if deleteIndex < 0 || inspectIndex > deleteIndex {
					t.Fatalf("filename-only remediation must inspect before deletion: %v", err)
				}
				return
			}
			for _, want := range []string{
				`local screenshot "01-home.png" matches failed remote screenshot "failed-1"`,
				deleteGuidance,
				"retry --skip-existing",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("failed screenshot remediation missing %q: %v", want, err)
				}
			}
		})
	}
}

func TestUploadScreenshotsSkipExistingChecksumTimeoutIncludesAssetID(t *testing.T) {
	filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")

	createCalls := 0
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"unsettled-1","attributes":{"fileName":"01-home.png","assetDeliveryState":{"state":"COMPLETE"}}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/unsettled-1":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appScreenshots","id":"unsettled-1","attributes":{"fileName":"01-home.png","assetDeliveryState":{"state":"COMPLETE"}}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			createCalls++
			writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","detail":"duplicate reservation"}]}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	}))

	var err error
	synctest.Test(t, func(*testing.T) {
		_, err = uploadScreenshotsWithConfig(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
			Deps:           newAssetsUploadTestDeps(),
			Client:         client,
			LocalizationID: "LOC_123",
			DisplayType:    "APP_IPHONE_65",
			Files:          []string{filePath},
			SkipExisting:   true,
			DryRun:         true,
			RequestContext: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, 20*time.Millisecond)
			},
			Access: appStoreVersionScreenshotSetAccess,
			BuildResult: func(localizationID string, set asc.Resource[asc.AppScreenshotSetAttributes], dryRun bool, results []asc.AssetUploadResultItem) asc.AppScreenshotUploadResult {
				return buildAppScreenshotUploadResult(localizationID, set, dryRun, results)
			},
		})
	})
	if err == nil {
		t.Fatal("expected checksum settlement timeout")
	}
	if !strings.Contains(err.Error(), "unsettled-1") || !strings.Contains(strings.ToLower(err.Error()), "checksum") {
		t.Fatalf("expected checksum timeout to preserve the asset ID, got %v", err)
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticStateNotReady {
		t.Fatalf("diagnostic = %+v (ok=%v), want %s for a screenshot still processing", diagnostic, ok, shared.DiagnosticStateNotReady)
	}
	if createCalls != 0 {
		t.Fatalf("expected no screenshot reservation after checksum timeout, got %d", createCalls)
	}
}

func TestWaitForScreenshotSettlementReportsCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(asc.SetMediaPollIntervalsForTest(time.Millisecond, time.Millisecond))
	t.Cleanup(cancel)

	deliveryCalls := 0
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/appScreenshots/canceled-1" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
		deliveryCalls++
		if deliveryCalls == 2 {
			cancel()
		}
		writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appScreenshots","id":"canceled-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
	}))

	_, err := waitForScreenshotSettlement(ctx, nil, client, "canceled-1", "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("waitForScreenshotSettlement() error = %v, want context.Canceled", err)
	}
	if !strings.Contains(err.Error(), "canceled-1") || !strings.Contains(err.Error(), "canceled waiting") || !strings.Contains(err.Error(), "state COMPLETE") {
		t.Fatalf("expected cancellation error to preserve the screenshot ID, got %v", err)
	}
	if strings.Contains(err.Error(), "timed out") {
		t.Fatalf("caller cancellation must not be reported as a timeout: %v", err)
	}
}

func TestScreenshotSettlementTimeoutHintMatchesDeadline(t *testing.T) {
	t.Setenv("ASC_UPLOAD_TIMEOUT", "2ms")
	t.Cleanup(asc.SetMediaPollIntervalsForTest(time.Millisecond, time.Millisecond))
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/appScreenshots/unsettled-1" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appScreenshots","id":"unsettled-1","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
	}))
	for _, tc := range []struct {
		name    string
		context func(context.Context) (context.Context, context.CancelFunc)
		want    string
	}{
		{"upload deadline", contextWithAssetUploadTimeout, "Increase the upload timeout (e.g. set `ASC_UPLOAD_TIMEOUT=45m`)."},
		{"request deadline", func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, 2*time.Millisecond)
		}, "Increase the request timeout (e.g. set `ASC_TIMEOUT=90s`)."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := tc.context(context.Background())
				defer cancel()
				_, err := waitForScreenshotSettlement(ctx, nil, client, "unsettled-1", "")
				if !errors.Is(err, context.DeadlineExceeded) || errfmt.Classify(err).Hint != tc.want {
					t.Fatalf("settlement error = %v, hint = %q, want deadline and %q", err, errfmt.Classify(err).Hint, tc.want)
				}
			})
		})
	}
}

// An existing screenshot Apple keeps in UPLOAD_COMPLETE settles only long
// after the media budget. The request budget sets no deadline, so only the
// media budget can end the --skip-existing settle.
func TestSkipExistingSettleEndsAtTheMediaBudget(t *testing.T) {
	const settleAfterPolls = 10000
	for _, tc := range []struct {
		name string
		run  func(context.Context, screenshotUploadConfig[asc.AppScreenshotUploadResult]) error
	}{
		{"screenshots upload", func(ctx context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult]) error {
			_, err := executeAppScreenshotUpload(ctx, cfg, "")
			return err
		}},
		{"screenshots apply", func(ctx context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult]) error {
			_, err := uploadScreenshotsWithConfig(ctx, cfg)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")
			t.Cleanup(asc.SetMediaPollIntervalsForTest(time.Second, time.Second))
			polls := 0
			origTransport := http.DefaultTransport
			http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
					return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
					return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"01-home.png","fileSize":100,"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}],"links":{}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/existing-1":
					polls++
					if polls > settleAfterPolls {
						return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"01-home.png","fileSize":100,"sourceFileChecksum":"abc","assetDeliveryState":{"state":"COMPLETE"}}}}`)
					}
					return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"01-home.png","fileSize":100,"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})
			t.Cleanup(func() { http.DefaultTransport = origTransport })

			cfg := screenshotUploadConfig[asc.AppScreenshotUploadResult]{
				DryRun:         true,
				Deps:           newAssetsUploadTestDeps(),
				Client:         newAssetsUploadTestClient(t),
				LocalizationID: "LOC_123",
				DisplayType:    "APP_IPHONE_65",
				Files:          []string{filePath},
				SkipExisting:   true,
				RequestContext: func(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) },
				UploadContext: func(ctx context.Context) (context.Context, context.CancelFunc) {
					return context.WithTimeout(ctx, time.Minute)
				},
				Access: appStoreVersionScreenshotSetAccess,
				BuildResult: func(localizationID string, set asc.Resource[asc.AppScreenshotSetAttributes], dryRun bool, results []asc.AssetUploadResultItem) asc.AppScreenshotUploadResult {
					return buildAppScreenshotUploadResult(localizationID, set, dryRun, results)
				},
			}
			var err error
			synctest.Test(t, func(*testing.T) { err = tc.run(context.Background(), cfg) })
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("error = %v after %d settle checks, want the media budget to end the settle", err, polls)
			}
			if polls > settleAfterPolls/10 {
				t.Fatalf("settle checked %d times, want it to stop at the one-minute media budget", polls)
			}
		})
	}
}

func TestContextWithAssetUploadTimeoutWithResolvesUploadSettingThroughDeps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var gotSetting shared.TimeoutSetting
		var gotDefault time.Duration
		d := &shared.Deps{ResolveTimeout: func(setting shared.TimeoutSetting, defaultTimeout time.Duration) time.Duration {
			gotSetting, gotDefault = setting, defaultTimeout
			return 3 * time.Minute
		}}
		ctx, cancel := ContextWithAssetUploadTimeoutWith(context.Background(), d)
		defer cancel()
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) != 3*time.Minute {
			t.Fatalf("deadline = %v (set %t), want 3m from now", deadline, ok)
		}
		if gotSetting != shared.UploadTimeoutSetting || gotDefault != shared.MediaUploadTimeoutForWork(0, 0) {
			t.Fatalf("resolved setting %v with default %s, want the upload setting with the media default %s", gotSetting, gotDefault, shared.MediaUploadTimeoutForWork(0, 0))
		}
		<-ctx.Done()
		if !errors.Is(context.Cause(ctx), errAssetUploadDeadline) {
			t.Fatalf("cause = %v, want the asset upload deadline", context.Cause(ctx))
		}
	})
}

func TestUploadScreenshotsDryRunReportsWouldUpload(t *testing.T) {
	filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")

	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
		default:
			t.Fatalf("unexpected request in dry-run: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newAssetsUploadTestClient(t)
	result, err := uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{filePath}, false, false, true)
	if err != nil {
		t.Fatalf("uploadScreenshots() error: %v", err)
	}

	if !result.DryRun {
		t.Fatal("expected DryRun=true")
	}
	if len(result.Results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(result.Results))
	}
	if result.Results[0].State != "would-upload" {
		t.Fatalf("expected state would-upload, got %q", result.Results[0].State)
	}
	if result.Results[0].AssetID != "" {
		t.Fatalf("expected empty asset ID in dry-run, got %q", result.Results[0].AssetID)
	}
}

func TestUploadScreenshotsDryRunDoesNotCreateSet(t *testing.T) {
	filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")

	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
		default:
			t.Fatalf("dry-run must not issue mutating requests: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newAssetsUploadTestClient(t)
	result, err := uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{filePath}, false, false, true)
	if err != nil {
		t.Fatalf("uploadScreenshots() error: %v", err)
	}

	if !result.DryRun {
		t.Fatal("expected DryRun=true")
	}
	if result.SetID != "" {
		t.Fatalf("expected empty set ID when no set exists, got %q", result.SetID)
	}
	if len(result.Results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(result.Results))
	}
	if result.Results[0].State != "would-upload" {
		t.Fatalf("expected state would-upload, got %q", result.Results[0].State)
	}
}

func TestUploadScreenshotsDryRunWithReplaceReportsWouldDelete(t *testing.T) {
	t.Setenv("ASC_APP_ID", "100")
	filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")

	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123":
			return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"LOC_123","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"VERSION_123"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123":
			return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"old.png","fileSize":100,"sourceFileChecksum":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","assetDeliveryState":{"state":"COMPLETE"}}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1"}],"links":{}}`)
		default:
			t.Fatalf("unexpected request in dry-run --replace: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newAssetsUploadTestClient(t)
	result, err := uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{filePath}, false, true, true)
	if err != nil {
		t.Fatalf("uploadScreenshots() error: %v", err)
	}

	if !result.DryRun {
		t.Fatal("expected DryRun=true")
	}
	if len(result.Results) != 2 {
		t.Fatalf("expected 2 results (1 delete + 1 upload), got %d", len(result.Results))
	}
	if result.Results[0].State != "would-delete" {
		t.Fatalf("expected first result state would-delete, got %q", result.Results[0].State)
	}
	if result.Results[0].AssetID != "existing-1" {
		t.Fatalf("expected would-delete asset ID existing-1, got %q", result.Results[0].AssetID)
	}
	if result.Results[1].State != "would-upload" {
		t.Fatalf("expected second result state would-upload, got %q", result.Results[1].State)
	}
	if result.Uploaded != 0 {
		t.Fatalf("expected uploaded=0 for dry-run replace preview, got %d", result.Uploaded)
	}
}

func TestUploadScreenshotsDryRunWithSkipExistingReportsSkipped(t *testing.T) {
	filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")
	checksum, err := computeFileChecksum(filePath)
	if err != nil {
		t.Fatalf("compute checksum: %v", err)
	}

	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"01-home.png","fileSize":100,"sourceFileChecksum":"%s"}}],"links":{}}`, strings.ToUpper(checksum)))
		default:
			t.Fatalf("unexpected request in dry-run --skip-existing: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newAssetsUploadTestClient(t)
	result, err := uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{filePath}, true, false, true)
	if err != nil {
		t.Fatalf("uploadScreenshots() error: %v", err)
	}

	if !result.DryRun {
		t.Fatal("expected DryRun=true")
	}
	if len(result.Results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(result.Results))
	}
	if result.Results[0].State != "skipped" {
		t.Fatalf("expected state skipped, got %q", result.Results[0].State)
	}
	if !result.Results[0].Skipped {
		t.Fatal("expected Skipped=true")
	}
}

func TestUploadScreenshotsSkipExistingSyncsLocalFileOrder(t *testing.T) {
	dir := t.TempDir()
	fileA := writeAssetsTestPNG(t, dir, "01-home.png")
	fileB := writeAssetsTestPNG(t, dir, "02-settings.png")
	const (
		checksumA = "checksum-a"
		checksumB = "checksum-b"
	)
	origChecksumFunc := screenshotFileChecksumFunc
	screenshotFileChecksumFunc = func(path string) (string, error) {
		switch path {
		case fileA:
			return checksumA, nil
		case fileB:
			return checksumB, nil
		default:
			return computeFileChecksum(path)
		}
	}
	t.Cleanup(func() {
		screenshotFileChecksumFunc = origChecksumFunc
	})

	relationshipPatchCalled := false
	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"existing-b","attributes":{"fileName":"02-settings.png","fileSize":100,"sourceFileChecksum":"%s"}},{"type":"appScreenshots","id":"existing-a","attributes":{"fileName":"01-home.png","fileSize":100,"sourceFileChecksum":"%s"}}],"links":{}}`, checksumB, checksumA))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-b"},{"type":"appScreenshots","id":"existing-a"}],"links":{}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read relationship patch body: %v", err)
			}
			var payload asc.RelationshipRequest
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode relationship patch body: %v", err)
			}
			gotIDs := make([]string, 0, len(payload.Data))
			for _, item := range payload.Data {
				gotIDs = append(gotIDs, item.ID)
			}
			wantIDs := []string{"existing-a", "existing-b"}
			if !reflect.DeepEqual(gotIDs, wantIDs) {
				t.Fatalf("relationship order = %v, want %v", gotIDs, wantIDs)
			}
			relationshipPatchCalled = true
			return assetsJSONResponse(http.StatusNoContent, "")
		default:
			t.Fatalf("unexpected request in --skip-existing reorder: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newAssetsUploadTestClient(t)
	result, err := uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{fileA, fileB}, true, false, false)
	if err != nil {
		t.Fatalf("uploadScreenshots() error: %v", err)
	}

	if len(result.Results) != 2 {
		t.Fatalf("expected 2 skipped results, got %d", len(result.Results))
	}
	if result.Results[0].AssetID != "existing-a" || result.Results[1].AssetID != "existing-b" {
		t.Fatalf("expected skipped results to keep existing IDs in local order, got %#v", result.Results)
	}
	if !relationshipPatchCalled {
		t.Fatal("expected --skip-existing to sync screenshot relationship order")
	}
}

func TestUploadScreenshotsSkipExistingSyncFailurePreservesResults(t *testing.T) {
	dir := t.TempDir()
	fileA := writeAssetsTestPNG(t, dir, "01-home.png")
	fileB := writeAssetsTestPNG(t, dir, "02-settings.png")
	const (
		checksumA = "checksum-a"
		checksumB = "checksum-b"
	)
	origChecksumFunc := screenshotFileChecksumFunc
	screenshotFileChecksumFunc = func(path string) (string, error) {
		switch path {
		case fileA:
			return checksumA, nil
		case fileB:
			return checksumB, nil
		default:
			return computeFileChecksum(path)
		}
	}
	t.Cleanup(func() {
		screenshotFileChecksumFunc = origChecksumFunc
	})

	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"existing-b","attributes":{"fileName":"02-settings.png","fileSize":100,"sourceFileChecksum":"%s"}},{"type":"appScreenshots","id":"existing-a","attributes":{"fileName":"01-home.png","fileSize":100,"sourceFileChecksum":"%s"}}],"links":{}}`, checksumB, checksumA))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-b"},{"type":"appScreenshots","id":"existing-a"}],"links":{}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"reorder failed"}]}`)
		default:
			t.Fatalf("unexpected request in --skip-existing reorder failure: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newAssetsUploadTestClient(t)
	result, err := uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{fileA, fileB}, true, false, false)
	if err == nil {
		t.Fatal("expected uploadScreenshots() error")
	}
	if len(result.Results) != 2 {
		t.Fatalf("expected skipped results to be preserved, got %#v", result.Results)
	}
	if result.Results[0].AssetID != "existing-a" || result.Results[1].AssetID != "existing-b" {
		t.Fatalf("expected skipped results in local order, got %#v", result.Results)
	}
}

func TestExecuteAppScreenshotUploadSkipExistingSyncsLocalFileOrder(t *testing.T) {
	dir := t.TempDir()
	fileA := writeAssetsTestPNG(t, dir, "01-home.png")
	fileB := writeAssetsTestPNG(t, dir, "02-settings.png")
	const (
		checksumA = "checksum-a"
		checksumB = "checksum-b"
	)
	origChecksumFunc := screenshotFileChecksumFunc
	screenshotFileChecksumFunc = func(path string) (string, error) {
		switch path {
		case fileA:
			return checksumA, nil
		case fileB:
			return checksumB, nil
		default:
			return computeFileChecksum(path)
		}
	}
	t.Cleanup(func() {
		screenshotFileChecksumFunc = origChecksumFunc
	})

	relationshipPatchCalled := false
	missing := false
	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"existing-b","attributes":{"fileName":"02-settings.png","fileSize":100,"sourceFileChecksum":"%s"}},{"type":"appScreenshots","id":"existing-a","attributes":{"fileName":"01-home.png","fileSize":100,"sourceFileChecksum":"%s"}}],"links":{}}`, checksumB, checksumA))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			if missing {
				return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-b"}],"links":{}}`)
			}
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-b"},{"type":"appScreenshots","id":"existing-a"}],"links":{}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read relationship patch body: %v", err)
			}
			var payload asc.RelationshipRequest
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode relationship patch body: %v", err)
			}
			gotIDs := make([]string, 0, len(payload.Data))
			for _, item := range payload.Data {
				gotIDs = append(gotIDs, item.ID)
			}
			wantIDs := []string{"existing-a", "existing-b"}
			if !reflect.DeepEqual(gotIDs, wantIDs) {
				t.Fatalf("relationship order = %v, want %v", gotIDs, wantIDs)
			}
			relationshipPatchCalled = true
			return assetsJSONResponse(http.StatusNoContent, "")
		default:
			t.Fatalf("unexpected request in execute --skip-existing reorder: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newAssetsUploadTestClient(t)
	cfg := screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		DryRun:         true,
		Deps:           newAssetsUploadTestDeps(),
		Client:         client,
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		Files:          []string{fileA, fileB},
		SkipExisting:   true,
		Access:         appStoreVersionScreenshotSetAccess,
		BuildResult: func(localizationID string, set asc.Resource[asc.AppScreenshotSetAttributes], dryRun bool, results []asc.AssetUploadResultItem) asc.AppScreenshotUploadResult {
			return buildAppScreenshotUploadResult(localizationID, set, dryRun, results)
		},
	}
	preview, err := executeAppScreenshotUpload(t.Context(), cfg, "")
	if err != nil || relationshipPatchCalled || !preview.DryRun || preview.Skipped != 2 || len(preview.Results) != 2 || preview.Results[0].State != "would-reorder" || preview.Results[1].State != "would-reorder" {
		t.Fatalf("want preview of reversed order without writes, got %+v, patch=%v, err=%v", preview, relationshipPatchCalled, err)
	}
	missing = true
	if _, err := executeAppScreenshotUpload(t.Context(), cfg, ""); err == nil || !strings.Contains(err.Error(), "--skip-existing") || relationshipPatchCalled {
		t.Fatalf("expected a stale preview error without writes, got %v, patch=%v", err, relationshipPatchCalled)
	}
	cfg.DryRun = false
	if _, err := executeAppScreenshotUpload(t.Context(), cfg, filepath.Join(dir, "stale.json")); err == nil || !strings.Contains(err.Error(), "--skip-existing") || relationshipPatchCalled || !strings.Contains(shared.JSONRecoveryHint(err), "screenshots list") {
		t.Fatalf("expected a stale order error without writes, got %v, patch=%v", err, relationshipPatchCalled)
	}
	missing = false
	result, err := executeAppScreenshotUpload(t.Context(), cfg, "")
	if err != nil {
		t.Fatalf("executeAppScreenshotUpload() error: %v", err)
	}

	if len(result.Results) != 2 {
		t.Fatalf("expected 2 skipped results, got %d", len(result.Results))
	}
	if result.Results[0].AssetID != "existing-a" || result.Results[1].AssetID != "existing-b" {
		t.Fatalf("expected skipped results to keep existing IDs in local order, got %#v", result.Results)
	}
	if !relationshipPatchCalled {
		t.Fatal("expected execute --skip-existing to sync screenshot relationship order")
	}
}

func TestExecuteAppScreenshotUploadMaxScreenshotsAccountsForExistingRemoteScreenshots(t *testing.T) {
	byID := make(map[string]string)
	dir := t.TempDir()
	files := make([]string, 0, appScreenshotSetMaxScreenshots)
	sizes := make(map[string]int64, appScreenshotSetMaxScreenshots)
	for i := 1; i <= appScreenshotSetMaxScreenshots; i++ {
		filePath := writeAssetsTestPNG(t, dir, fmt.Sprintf("%02d-home.png", i))
		files = append(files, filePath)
		byID[fmt.Sprintf("new-%d", i)] = filePath
		sizes[filepath.Base(filePath)] = fileSize(t, filePath)
	}

	createCount := 0
	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"old-1","attributes":{"fileName":"old.png","fileSize":100}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"old-1"}],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			createCount++
			if createCount > appScreenshotSetMaxScreenshots-1 {
				t.Fatalf("max-screenshots with one existing remote screenshot must upload at most 9 new files; got create %d", createCount)
			}
			name := fmt.Sprintf("%02d-home.png", createCount)
			return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-%d","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-%d","length":%d,"offset":0}]}}}`, createCount, createCount, sizes[name]))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return assetsJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
			id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
			return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"%s","attributes":{"uploaded":true}}}`, id))
		case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
			id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
			return assetsJSONResponse(http.StatusOK, asctest.CompletedScreenshot(t, id, byID[id]))
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusNoContent, "")
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newAssetsUploadTestClient(t)
	result, err := executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps:           newAssetsUploadTestDeps(),
		Client:         client,
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		Files:          files,
		MaxScreenshots: appScreenshotSetMaxScreenshots,
		Access:         appStoreVersionScreenshotSetAccess,
		BuildResult: func(localizationID string, set asc.Resource[asc.AppScreenshotSetAttributes], dryRun bool, results []asc.AssetUploadResultItem) asc.AppScreenshotUploadResult {
			return buildAppScreenshotUploadResult(localizationID, set, dryRun, results)
		},
	}, "")
	if err != nil {
		t.Fatalf("executeAppScreenshotUpload() error: %v", err)
	}
	if createCount != appScreenshotSetMaxScreenshots-1 {
		t.Fatalf("expected 9 uploaded screenshots, got %d", createCount)
	}
	if result.Uploaded != appScreenshotSetMaxScreenshots-1 {
		t.Fatalf("expected uploaded count 9, got %d", result.Uploaded)
	}
	if result.ExistingCount == nil || *result.ExistingCount != 1 || result.SetCount == nil || *result.SetCount != appScreenshotSetMaxScreenshots {
		t.Fatalf("existingCount, setCount = %v, %v, want 1 and 10", result.ExistingCount, result.SetCount)
	}
}

func TestExecuteAppScreenshotUploadRejectsAppendAboveScreenshotLimit(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		writeAssetsTestPNG(t, dir, "01-home.png"),
		writeAssetsTestPNG(t, dir, "02-home.png"),
	}

	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"old-1"},{"type":"appScreenshots","id":"old-2"},{"type":"appScreenshots","id":"old-3"},{"type":"appScreenshots","id":"old-4"},{"type":"appScreenshots","id":"old-5"},{"type":"appScreenshots","id":"old-6"},{"type":"appScreenshots","id":"old-7"},{"type":"appScreenshots","id":"old-8"},{"type":"appScreenshots","id":"old-9"}],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			t.Fatal("must reject before creating screenshots when append would exceed the set limit")
			return nil, nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newAssetsUploadTestClient(t)
	_, err := executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps:           newAssetsUploadTestDeps(),
		Client:         client,
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		Files:          files,
		Access:         appStoreVersionScreenshotSetAccess,
	}, "")
	if err == nil {
		t.Fatal("expected screenshot set limit error")
	}
	if !strings.Contains(err.Error(), "would exceed App Store screenshot set limit 10") {
		t.Fatalf("expected screenshot set limit error, got %v", err)
	}
}

func TestExecuteAppScreenshotUploadFullSetProvidesUsableRemediation(t *testing.T) {
	dir := t.TempDir()
	filePath := writeAssetsTestPNG(t, dir, "01-home.png")

	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"old-1"},{"type":"appScreenshots","id":"old-2"},{"type":"appScreenshots","id":"old-3"},{"type":"appScreenshots","id":"old-4"},{"type":"appScreenshots","id":"old-5"},{"type":"appScreenshots","id":"old-6"},{"type":"appScreenshots","id":"old-7"},{"type":"appScreenshots","id":"old-8"},{"type":"appScreenshots","id":"old-9"},{"type":"appScreenshots","id":"old-10"}],"links":{}}`)
		default:
			t.Fatalf("full-set remediation must not mutate remote assets: %s %s", req.Method, req.URL.String())
		}
	}))

	_, err := executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps:           newAssetsUploadTestDeps(),
		Client:         client,
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		Files:          []string{filePath},
		Access:         appStoreVersionScreenshotSetAccess,
	}, "")
	if err == nil {
		t.Fatal("expected full screenshot set error")
	}
	errText := err.Error()
	if strings.Contains(errText, "--max-screenshots 0") {
		t.Fatalf("remediation recommends an unusable zero limit: %v", err)
	}
	for _, want := range []string{
		"no upload slots remain",
		"no remote assets were changed for this screenshot set",
		`asc screenshots list --version-localization "LOC_123" --output json`,
		`asc screenshots delete --id "SCREENSHOT_ID" --confirm`,
		"--replace --confirm",
	} {
		if !strings.Contains(errText, want) {
			t.Fatalf("full-set remediation missing %q: %v", want, err)
		}
	}
	hint := shared.JSONRecoveryHint(err)
	for _, want := range []string{"asc screenshots list --version-localization LOCALIZATION_ID", "asc screenshots list --set-id SET_ID", "no slots", "asc screenshots upload --app APP_ID --version-localization LOCALIZATION_ID --device-type DEVICE_TYPE --path SCREENSHOT_PATH --replace --dry-run"} {
		if !strings.Contains(hint, want) {
			t.Errorf("JSON hint %q is missing %q", hint, want)
		}
	}
	for _, private := range []string{"LOC_123", "set-1", "old-"} {
		if strings.Contains(hint, private) {
			t.Errorf("JSON hint exposed private input: %q", hint)
		}
	}
}

func TestExecuteAppScreenshotUploadRejectsAmbiguousRemoteChecksum(t *testing.T) {
	t.Run("skip existing", func(t *testing.T) { testAmbiguousRemoteChecksum(t, false) })
	t.Run("replace", func(t *testing.T) { testAmbiguousRemoteChecksum(t, true) })
}

func testAmbiguousRemoteChecksum(t *testing.T, replace bool) {
	t.Helper()
	dir := t.TempDir()
	filePath := writeAssetsTestPNGWithSize(t, dir, "01-home.png", 1242, 2688)
	checksum, err := computeFileChecksum(filePath)
	if err != nil {
		t.Fatalf("computeFileChecksum() error: %v", err)
	}

	// Copies that are all delivered count as present with --skip-existing.
	state := "COMPLETE"
	if !replace {
		state = "UPLOAD_COMPLETE"
	}

	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"duplicate-c","attributes":{"fileName":"third.png","sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}},{"type":"appScreenshots","id":"duplicate-b","attributes":{"fileName":"copy.png","sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}},{"type":"appScreenshots","id":"duplicate-a","attributes":{"fileName":"original.png","sourceFileChecksum":%q,"assetDeliveryState":{"state":%q}}}],"links":{}}`, checksum, checksum, checksum, state))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"duplicate-c"},{"type":"appScreenshots","id":"duplicate-b"},{"type":"appScreenshots","id":"duplicate-a"}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"LOC_123","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"VERSION_123"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}}}`)
		default:
			t.Fatalf("ambiguous checksum handling must not mutate remote assets: %s %s", req.Method, req.URL.String())
		}
	}))

	deps := newAssetsUploadTestDeps()
	deps.After = afterNow
	_, err = executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps:           deps,
		Client:         client,
		AppID:          "100",
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		Files:          []string{filePath},
		SkipExisting:   !replace,
		Replace:        replace,
		Access:         appStoreVersionScreenshotSetAccess,
	}, "")
	if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticStateNotReady || !shared.IsValidationError(err) {
		t.Fatalf("expected a state_not_ready validation error for ambiguous remote checksums, got %v", err)
	}
	errText := err.Error()
	for _, want := range []string{
		`local screenshot "01-home.png" matches multiple remote screenshots by checksum`,
		`asset IDs: "duplicate-a", "duplicate-b", "duplicate-c"`,
		"no remote assets were changed for this screenshot set",
		`asc screenshots list --version-localization "LOC_123" --output json`,
		`delete one of them with asc screenshots delete --id "SCREENSHOT_ID" --confirm and list the set again`,
		"rerun the same command",
	} {
		if !strings.Contains(errText, want) {
			t.Fatalf("duplicate-checksum remediation missing %q: %v", want, err)
		}
	}
	if strings.Contains(errText+shared.JSONRecoveryHint(err), "--skip-existing") {
		t.Fatalf("remediation must not name a flag the command may not have been given: %v", err)
	}
	if strings.Index(errText, "duplicate-a") > strings.Index(errText, "duplicate-b") {
		t.Fatalf("expected stable asset ID ordering, got %v", err)
	}
	hint := shared.JSONRecoveryHint(err)
	for _, want := range []string{"asc screenshots list --version-localization LOCALIZATION_ID", "asc screenshots list --set-id SET_ID", "retain", "rerunning the same command"} {
		if !strings.Contains(hint, want) {
			t.Errorf("JSON hint %q is missing %q", hint, want)
		}
	}
	for _, private := range []string{"LOC_123", "set-1", "duplicate-a", "01-home.png"} {
		if strings.Contains(hint, private) {
			t.Errorf("JSON hint exposed private input: %q", hint)
		}
	}
}

func TestAppScreenshotUploadNamesScreenshotsItDoesNotChange(t *testing.T) {
	dir := t.TempDir()
	filePath := writeAssetsTestPNGWithSize(t, dir, "01-home.png", 1242, 2688)
	newPath := writeAssetsTestPNGWithSize(t, dir, "02-new.png", 2688, 1242)
	changedPath := writeAssetsTestPNGWithSize(t, dir, "old.png", 2688, 1242)
	checksum, err := computeFileChecksum(filePath)
	if err != nil {
		t.Fatalf("computeFileChecksum() error: %v", err)
	}
	const otherChecksum = "0123456789abcdef0123456789abcdef"
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		screenshot := func(id, checksum string) string {
			return fmt.Sprintf(`{"type":"appScreenshots","id":%q,"attributes":{"fileName":%q,"sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}`, id, id+".png", checksum)
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[
				{"type":"appScreenshotSets","id":"set-65","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}},
				{"type":"appScreenshotSets","id":"set-67","attributes":{"screenshotDisplayType":"APP_IPHONE_67"}},
				{"type":"appScreenshotSets","id":"set-55","attributes":{"screenshotDisplayType":"APP_IPHONE_55"}},
				{"type":"appScreenshotSets","id":"set-ipad","attributes":{"screenshotDisplayType":"APP_IPAD_PRO_3GEN_129"}}],"links":{}}`)
		case "GET /v1/appScreenshotSets/set-65/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[`+screenshot("same-1", checksum)+","+screenshot("same-2", checksum)+","+screenshot("old", otherChecksum)+`],"links":{}}`)
		case "GET /v1/appScreenshotSets/set-67/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[`+screenshot("large-1", otherChecksum)+","+screenshot("large-2", otherChecksum)+`],"links":{}}`)
		case "GET /v1/appScreenshotSets/set-55/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
		case "GET /v1/appScreenshotSets/set-65/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"same-1"},{"type":"appScreenshots","id":"same-2"},{"type":"appScreenshots","id":"old"}],"links":{}}`)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			writeAssetsTestJSON(w, http.StatusNotFound, `{"errors":[]}`)
		}
	}))

	for _, test := range []struct {
		name         string
		files        []string
		skipExisting bool
		want         []string
		unwanted     string
	}{
		{name: "append", files: []string{newPath}, want: []string{
			`Warning: en-US keeps screenshots that this upload does not change: 3 in screenshot set "set-65" (APP_IPHONE_65), 2 in screenshot set "set-67" (APP_IPHONE_67); `,
			"--replace --dry-run",
		}},
		{name: "skip existing with delivered copies", files: []string{filePath, newPath}, skipExisting: true, want: []string{
			`extra copies of files in --path: "same-2" (01-home.png)`,
			`: 1 in screenshot set "set-65" (APP_IPHONE_65), 2 in`,
		}},
		{name: "skip existing with a changed file", files: []string{changedPath, filePath}, skipExisting: true, want: []string{
			`: 1 in screenshot set "set-65" (APP_IPHONE_65), 2 in`,
			"in place of --skip-existing",
		}},
		{name: "nothing to upload", files: []string{filePath}, skipExisting: true, want: []string{`"same-2" (01-home.png)`}, unwanted: "does not change"},
	} {
		t.Run(test.name, func(t *testing.T) {
			deps, _, stderr := newAssetsTestDeps(nil)
			result, err := executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
				Deps: deps, Client: client, LocalizationID: "LOC_123", Locale: "en-US", DisplayType: "APP_IPHONE_65",
				Files: test.files, SkipExisting: test.skipExisting, DryRun: true, Access: appStoreVersionScreenshotSetAccess,
			}, "")
			if err != nil {
				t.Fatalf("executeAppScreenshotUpload() error: %v", err)
			}
			if result.ExistingCount == nil || *result.ExistingCount != 3 || result.SetCount != nil {
				t.Errorf("existingCount, setCount = %v, %v, want 3 and none in a dry run", result.ExistingCount, result.SetCount)
			}
			if test.skipExisting && (result.Results[len(result.Results)-1].AssetID != "same-1" || len(result.Results) != len(test.files)) {
				t.Errorf("expected same-1 to stand for the local file, got %+v", result.Results)
			}
			for _, want := range test.want {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr %q is missing %q", stderr, want)
				}
			}
			if test.unwanted != "" && strings.Contains(stderr.String(), test.unwanted) {
				t.Errorf("unexpected warning %q", stderr)
			}
		})
	}
}

func TestFilterExistingScreenshotFilesDoesNotTreatRepeatedResourceAsAmbiguous(t *testing.T) {
	filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")
	checksum, err := computeFileChecksum(filePath)
	if err != nil {
		t.Fatalf("computeFileChecksum() error: %v", err)
	}
	resource := asc.Resource[asc.AppScreenshotAttributes]{
		ID: "existing-1",
		Attributes: asc.AppScreenshotAttributes{
			SourceFileChecksum: checksum,
		},
	}

	files, skipped, err := filterExistingScreenshotFiles(
		io.Discard,
		[]string{filePath},
		[]asc.Resource[asc.AppScreenshotAttributes]{resource, resource},
		screenshotInspectionCommand("LOC_123"),
	)
	if err != nil {
		t.Fatalf("filterExistingScreenshotFiles() error: %v", err)
	}
	if len(files) != 0 || len(skipped) != 1 || skipped[0].AssetID != "existing-1" {
		t.Fatalf("files = %v, skipped = %#v", files, skipped)
	}
}

func TestVersionLocalizationNotFoundRecoveryNeedsTheFlagAndItsResource(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_MISSING/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'appStoreVersionLocalizations' with id 'LOC_MISSING'"}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_OK":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"LOC_OK","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"VER_MISSING"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VER_MISSING":
			writeAssetsTestJSON(w, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'appStoreVersions' with id 'VER_MISSING'"}]}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	}))
	flagged := context.WithValue(context.Background(), versionLocalizationFlagKey{}, true)

	for name, lookup := range map[string]func() error{
		"discovered localization 404 without the flag": func() error {
			_, err := appStoreVersionScreenshotSetAccess.List(context.Background(), client, "LOC_MISSING", nil)
			return err
		},
		"owned version 404 with the flag": func() error {
			return verifyScreenshotLocalizationApp(flagged, client, "100", "LOC_OK")
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := lookup()
			if !asc.IsNotFound(err) {
				t.Fatalf("expected not found error, got %v", err)
			}
			if diag, ok := shared.DiagnosticFromError(err); ok && diag.Parameter == "--version-localization" {
				t.Fatalf("404 misattributed to --version-localization: %+v", diag)
			}
		})
	}
}

func TestDeleteExistingScreenshotsCompletesInFlightDeletesOnPartialFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		secondStarted := make(chan struct{})
		releaseSecond := make(chan struct{})
		client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodDelete {
				t.Errorf("unexpected method: %s %s", req.Method, req.URL.Path)
				return
			}
			switch req.URL.Path {
			case "/v1/appScreenshots/shot-1":
				<-secondStarted
				writeAssetsTestJSON(w, http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden","detail":"Cannot delete screenshot"}]}`)
			case "/v1/appScreenshots/shot-2":
				close(secondStarted)
				<-releaseSecond
				if req.Context().Err() != nil {
					t.Errorf("in-flight delete was canceled by sibling failure: %v", req.Context().Err())
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			case "/v1/appScreenshots/shot-3":
				t.Errorf("shot-3 should not be started after sibling failure")
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			}
		}))

		screenshots := []asc.Resource[asc.AppScreenshotAttributes]{
			{ID: "shot-1", Attributes: asc.AppScreenshotAttributes{FileName: "1.png"}},
			{ID: "shot-2", Attributes: asc.AppScreenshotAttributes{FileName: "2.png"}},
			{ID: "shot-3", Attributes: asc.AppScreenshotAttributes{FileName: "3.png"}},
		}

		ctx := withScreenshotUploadConcurrency(context.Background(), 2)
		var (
			deleted []asc.AssetUploadResultItem
			err     error
		)
		done := make(chan struct{})
		go func() {
			defer close(done)
			deleted, err = deleteExistingScreenshots(ctx, client, screenshots)
		}()

		<-secondStarted
		synctest.Wait()
		close(releaseSecond)
		<-done

		if err == nil {
			t.Fatal("expected delete error, got nil")
		}
		if len(deleted) != 1 || deleted[0].AssetID != "shot-2" {
			t.Fatalf("expected in-flight shot-2 to finish and be reported as deleted, got %+v", deleted)
		}
	})

	t.Run("returns context error when canceled before starting", func(t *testing.T) {
		client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			t.Fatalf("unexpected request on canceled context: %s %s", req.Method, req.URL.Path)
		}))
		screenshots := []asc.Resource[asc.AppScreenshotAttributes]{
			{ID: "shot-1", Attributes: asc.AppScreenshotAttributes{FileName: "1.png"}},
			{ID: "shot-2", Attributes: asc.AppScreenshotAttributes{FileName: "2.png"}},
		}
		canceledCtx, cancel := context.WithCancel(withScreenshotUploadConcurrency(context.Background(), 2))
		cancel()

		deleted, err := deleteExistingScreenshots(canceledCtx, client, screenshots)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if len(deleted) != 0 {
			t.Fatalf("expected 0 deleted items, got %+v", deleted)
		}
	})
}

func afterNow(time.Duration) <-chan time.Time {
	fired := make(chan time.Time, 1)
	fired <- time.Time{}
	return fired
}

func TestScreenshotReplacementHandlesUnclearRemoteScreenshots(t *testing.T) {
	for _, test := range []struct {
		name string
		// before is what the set holds at the start.
		before []string
		// twinReads is how many reads list the local picture under a second ID.
		twinReads    int
		twinHasNoSum bool
		uploadFails  bool
		listHasNoSum bool
		wantDeleted  []string
		wantErr      string
	}{
		{name: "finished screenshot without a checksum", before: []string{"by-hand"}, wantDeleted: []string{"by-hand"}},
		{name: "deleted together with its second ID", before: []string{"by-hand", "by-hand-2"}, wantDeleted: []string{"by-hand", "by-hand-2"}},
		{name: "second ID goes away", before: []string{"by-hand"}, twinReads: 2, wantDeleted: []string{"by-hand"}},
		{name: "second ID stays", before: []string{"by-hand"}, twinReads: 100, wantErr: `"01-home.png" as "new" and "twin"`},
		{name: "failed upload keeps the old screenshot", before: []string{"by-hand"}, uploadFails: true, wantErr: "1 of 1 file(s) not uploaded"},
		{name: "second ID without a checksum goes away", before: []string{"new"}, twinReads: 2, twinHasNoSum: true},
		{name: "second ID without a checksum stays", before: []string{"new"}, twinReads: 100, twinHasNoSum: true, wantErr: `"01-home.png" as "new" and "twin"`},
		{name: "checksum only on the screenshot itself", before: []string{"new"}, listHasNoSum: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			filePath := writeAssetsTestPNGWithSize(t, t.TempDir(), "01-home.png", 1242, 2688)
			checksum, err := computeFileChecksum(filePath)
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(filePath)
			if err != nil {
				t.Fatal(err)
			}
			type picture struct{ id, name, checksum string }
			pictures := []picture{}
			for _, id := range test.before {
				if id == "new" {
					pictures = append(pictures, picture{id, "01-home.png", checksum})
				} else {
					pictures = append(pictures, picture{id: id, name: "browser.png"})
				}
			}
			twinReads := test.twinReads
			hasNew := func() bool { return slices.ContainsFunc(pictures, func(item picture) bool { return item.id == "new" }) }
			listed := func() []picture {
				if twinReads > 0 && hasNew() {
					twin := picture{"twin", "01-home.png", checksum}
					if test.twinHasNoSum {
						twin.checksum = ""
					}
					return append(slices.Clone(pictures), twin)
				}
				return pictures
			}
			var deleted []string
			client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/appStoreVersionLocalizations/LOC_123":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"LOC_123","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"VERSION_123"}}}}}`)
				case "GET /v1/appStoreVersions/VERSION_123":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}}}`)
				case "GET /v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
				case "GET /v1/appScreenshotSets/set-1/appScreenshots":
					var items []string
					for _, item := range listed() {
						sum := "null"
						if item.checksum != "" && !test.listHasNoSum {
							sum = strconv.Quote(item.checksum)
						}
						items = append(items, fmt.Sprintf(`{"type":"appScreenshots","id":%q,"attributes":{"fileName":%q,"sourceFileChecksum":%s,"assetDeliveryState":{"state":"COMPLETE"}}}`, item.id, item.name, sum))
					}
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[`+strings.Join(items, ",")+`],"links":{}}`)
				case "GET /v1/appScreenshotSets/set-1/relationships/appScreenshots":
					var items []string
					for _, item := range listed() {
						items = append(items, fmt.Sprintf(`{"type":"appScreenshots","id":%q}`, item.id))
					}
					if hasNew() {
						twinReads--
					}
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[`+strings.Join(items, ",")+`],"links":{}}`)
				case "DELETE /v1/appScreenshots/by-hand":
					deleted = append(deleted, "by-hand")
					pictures = slices.DeleteFunc(pictures, func(item picture) bool { return item.id != "new" })
					w.WriteHeader(http.StatusNoContent)
				case "DELETE /v1/appScreenshots/by-hand-2":
					deleted = append(deleted, "by-hand-2")
					writeAssetsTestJSON(w, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not found"}]}`)
				case "POST /v1/appScreenshots":
					pictures = append(pictures, picture{"new", "01-home.png", checksum})
					writeAssetsTestJSON(w, http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new","attributes":{"uploadOperations":[{"method":"PUT","url":"http://%s/upload","length":%d,"offset":0}]}}}`, req.Host, info.Size()))
				case "PUT /upload":
					if test.uploadFails {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					w.WriteHeader(http.StatusOK)
				case "DELETE /v1/appScreenshots/new":
					pictures = slices.DeleteFunc(pictures, func(item picture) bool { return item.id == "new" })
					w.WriteHeader(http.StatusNoContent)
				case "PATCH /v1/appScreenshots/new", "GET /v1/appScreenshots/new":
					writeAssetsTestJSON(w, http.StatusOK, asctest.CompletedScreenshot(t, "new", filePath))
				case "GET /v1/appScreenshots/by-hand", "GET /v1/appScreenshots/by-hand-2", "GET /v1/appScreenshots/twin":
					writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":%q,"attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`, strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")))
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
					http.Error(w, "unexpected request", http.StatusNotFound)
				}
			}))
			deps := newAssetsUploadTestDeps()
			deps.After = afterNow
			result, err := executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
				Deps: deps, Client: client, AppID: "100", LocalizationID: "LOC_123", DisplayType: "APP_IPHONE_65",
				Files: []string{filePath}, Replace: true, Access: appStoreVersionScreenshotSetAccess,
			}, filepath.Join(t.TempDir(), "failure.json"))
			if test.wantErr == "" && err != nil {
				t.Fatalf("executeAppScreenshotUpload() error: %v", err)
			}
			if test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
			wantUploaded := 1
			if test.uploadFails || test.before[0] == "new" {
				wantUploaded = 0
			}
			if !slices.Equal(deleted, test.wantDeleted) || result.Uploaded != wantUploaded {
				t.Fatalf("deleted = %v, uploaded = %d, want %v and %d", deleted, result.Uploaded, test.wantDeleted, wantUploaded)
			}
		})
	}
}

// Catches a replacement dry run that uploads files but does not say that the
// kept screenshots change places.
func TestScreenshotReplacementDryRunShowsTheNewOrder(t *testing.T) {
	dir := t.TempDir()
	var files []string
	items := make([]string, 3)
	for index, name := range []string{"01-new.png", "02-kept.png", "03-kept.png"} {
		path := writeAssetsTestPNGWithSize(t, dir, name, 1242, 2688)
		checksum, err := computeFileChecksum(path)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
		items[2-index] = fmt.Sprintf(`{"type":"appScreenshots","id":"shot-%d","attributes":{"fileName":%q,"sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}`, index+1, name, checksum)
	}
	old := `{"type":"appScreenshots","id":"old","attributes":{"fileName":"old.png","sourceFileChecksum":"00000000000000000000000000000000","assetDeliveryState":{"state":"COMPLETE"}}}`
	set := `{"data":[` + strings.Join(append(items[:2:2], old), ",") + `],"links":{}}`
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/appStoreVersionLocalizations/LOC_123":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"LOC_123","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"VERSION_123"}}}}}`)
		case "GET /v1/appStoreVersions/VERSION_123":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}}}`)
		case "GET /v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case "GET /v1/appScreenshotSets/set-1/appScreenshots", "GET /v1/appScreenshotSets/set-1/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, set)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))
	result, err := executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps: newAssetsUploadTestDeps(), Client: client, AppID: "100", LocalizationID: "LOC_123", DisplayType: "APP_IPHONE_65",
		Files: files, Replace: true, DryRun: true, Access: appStoreVersionScreenshotSetAccess,
	}, filepath.Join(t.TempDir(), "failure.json"))
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, item := range result.Results {
		states[item.AssetID] = item.State
	}
	if len(states) != 4 || states["shot-3"] != "would-reorder" || states["shot-2"] == "would-reorder" {
		t.Fatalf("states = %v, want only shot-3 to change its place", states)
	}
	if last := result.Results[len(result.Results)-1]; last.State != "would-delete" {
		t.Fatalf("results = %v, want the old screenshot deleted after the upload", result.Results)
	}
}
