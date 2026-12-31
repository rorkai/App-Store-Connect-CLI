package assets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

func TestScreenshotResumeInputDiagnostics(t *testing.T) {
	pendingPNG := func(t *testing.T, dir string) string {
		return writeAssetsTestPNGWithSize(t, dir, "01-home.png", 1242, 2688)
	}
	for _, tc := range []struct {
		name, payload string
		pending       func(t *testing.T, dir string) []string
		code          shared.DiagnosticCode
		hint          string
	}{
		{name: "missing", code: shared.DiagnosticFileNotFound},
		{name: "malformed", payload: "{", code: shared.DiagnosticFileInvalidFormat},
		{name: "wrong type", payload: `{"pendingFiles":123}`, code: shared.DiagnosticFileInvalidFormat},
		{name: "missing set", payload: "{}", code: shared.DiagnosticFileInvalidFormat},
		{name: "nothing to resume", payload: `{"setId":"set-1"}`, code: shared.DiagnosticInvalidInput},
		{name: "pending file missing", pending: func(t *testing.T, dir string) []string {
			return []string{filepath.Join(dir, "01-home.png")}
		}, code: shared.DiagnosticFileNotFound, hint: "pendingFiles"},
		{name: "pending file not decodable", pending: func(t *testing.T, dir string) []string {
			path := pendingPNG(t, dir)
			if err := os.Truncate(path, 100); err != nil {
				t.Fatal(err)
			}
			return []string{path}
		}, code: shared.DiagnosticFileInvalidFormat, hint: "pendingFiles"},
		{name: "pending files identical", pending: func(t *testing.T, dir string) []string {
			original := pendingPNG(t, dir)
			data, err := os.ReadFile(original)
			if err != nil {
				t.Fatal(err)
			}
			duplicate := filepath.Join(dir, "02-copy.png")
			if err := os.WriteFile(duplicate, data, 0o600); err != nil {
				t.Fatal(err)
			}
			return []string{original, duplicate}
		}, code: shared.DiagnosticInvalidInput, hint: "pendingFiles"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "receipt.json")
			payload := tc.payload
			if tc.pending != nil {
				encoded, err := json.Marshal(map[string]any{"setId": "set-1", "pendingFiles": tc.pending(t, dir)})
				if err != nil {
					t.Fatal(err)
				}
				payload = string(encoded)
			}
			if payload != "" {
				if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			wantHint := tc.hint
			if wantHint == "" {
				wantHint = "failureArtifactPath"
			}
			_, err := resumeAppScreenshotUpload(t.Context(), newAssetsUploadTestDeps(), nil, path, assetsScreenshotResumeTarget(), nil)
			diag, ok := shared.DiagnosticFromError(err)
			hint := shared.JSONRecoveryHint(err)
			if !shared.IsValidationError(err) || !ok || diag.Code != tc.code || diag.Parameter != "--resume" || !strings.Contains(hint, wantHint) || strings.Contains(hint, dir) {
				t.Fatalf("resume error %v, diagnostic %+v, hint %q", err, diag, hint)
			}
		})
	}
}

func TestExecuteAppScreenshotUploadDryRunValidatesSourceRootBeforePreview(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	writeAssetsTestPNG(t, outsideDir, "01-home.png")
	linkDir := filepath.Join(rootDir, "linked")
	if err := os.Symlink(outsideDir, linkDir); err != nil {
		t.Fatalf("create source symlink: %v", err)
	}
	filePath := filepath.Join(linkDir, "01-home.png")

	requests := 0
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests++
		writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
	}))

	_, err := executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps:           newAssetsUploadTestDeps(),
		Client:         client,
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		RootPath:       rootDir,
		Files:          []string{filePath},
		DryRun:         true,
		RequestContext: contextWithAssetUploadTimeout,
		UploadContext:  contextWithAssetUploadTimeout,
		Access:         appStoreVersionScreenshotSetAccess,
	}, "")
	if !errors.Is(err, rootfs.ErrSymlink) {
		t.Fatalf("executeAppScreenshotUpload() error = %v, want rootfs.ErrSymlink", err)
	}
	if requests != 0 {
		t.Fatalf("expected source validation before API lookup, got %d requests", requests)
	}
}

func TestExecuteAppScreenshotUploadDryRunRejectsSymlinkAboveSelectedFileRoot(t *testing.T) {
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

	_, err := executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps:           newAssetsUploadTestDeps(),
		Client:         client,
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		RootPath:       filePath,
		Files:          []string{filePath},
		DryRun:         true,
		RequestContext: contextWithAssetUploadTimeout,
		UploadContext:  contextWithAssetUploadTimeout,
		Access:         appStoreVersionScreenshotSetAccess,
	}, "")
	if !errors.Is(err, rootfs.ErrSymlink) {
		t.Fatalf("executeAppScreenshotUpload() error = %v, want rootfs.ErrSymlink", err)
	}
	if requests != 0 {
		t.Fatalf("expected source validation before API lookup, got %d requests", requests)
	}
}

func TestExecuteAppScreenshotUploadDryRunAllowsSystemAliasedSourceDirectories(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("system directory aliases are Unix-only")
	}

	// macOS reaches /tmp, /var and /etc through symlinks into /private, so a
	// source path under any of them must not be reported as an untrusted
	// symlink the caller never wrote.
	for _, base := range []string{"/tmp", "/var/tmp"} {
		t.Run(base, func(t *testing.T) {
			workDir, err := os.MkdirTemp(base, "asc-screenshot-source-*")
			if err != nil {
				t.Fatalf("create temporary screenshot directory: %v", err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(workDir); err != nil {
					t.Errorf("remove temporary screenshot directory: %v", err)
				}
			})
			filePath := writeAssetsTestPNG(t, workDir, "01-home.png")

			requests := 0
			client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				requests++
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
			}))

			_, err = executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
				Deps:           newAssetsUploadTestDeps(),
				Client:         client,
				LocalizationID: "LOC_123",
				DisplayType:    "APP_IPHONE_65",
				Files:          []string{filePath},
				DryRun:         true,
				RequestContext: contextWithAssetUploadTimeout,
				UploadContext:  contextWithAssetUploadTimeout,
				Access:         appStoreVersionScreenshotSetAccess,
			}, "")
			if err != nil {
				t.Fatalf("executeAppScreenshotUpload() error: %v", err)
			}
			if requests == 0 {
				t.Fatal("expected dry-run API lookup after source validation")
			}
		})
	}
}

func TestResolveScreenshotUploadRootRejectsSymlinkedSourceFileOutsideTrustedRoots(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("system directory aliases are Unix-only")
	}

	targetPath := writeAssetsTestPNG(t, t.TempDir(), "real.png")
	workDir, err := os.MkdirTemp("/var/tmp", "asc-screenshot-source-*")
	if err != nil {
		t.Fatalf("create temporary screenshot directory: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(workDir); err != nil {
			t.Errorf("remove temporary screenshot directory: %v", err)
		}
	})
	linkPath := filepath.Join(workDir, "01-home.png")
	if err := os.Symlink(targetPath, linkPath); err != nil {
		t.Fatalf("create screenshot symlink: %v", err)
	}

	if _, err := resolveScreenshotUploadRoot(newAssetsUploadTestDeps(), "", []string{linkPath}); !errors.Is(err, rootfs.ErrSymlink) {
		t.Fatalf("resolveScreenshotUploadRoot() error = %v, want rootfs.ErrSymlink", err)
	}
}

func TestExecuteAppScreenshotUploadSkipExistingDoesNotPatchOrderingWhenAlreadyMatched(t *testing.T) {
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
			return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"01-home.png","fileSize":100,"sourceFileChecksum":"%s"}}],"links":{}}`, checksum))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1"},{"type":"appScreenshots","id":"unrelated-1"}],"links":{}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			t.Fatalf("unexpected remote order patch when skip-existing order already matches")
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
	cfg := screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		DryRun:         true,
		Deps:           newAssetsUploadTestDeps(),
		Client:         client,
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		Files:          []string{filePath},
		SkipExisting:   true,
		RequestContext: contextWithAssetUploadTimeout,
		UploadContext:  contextWithAssetUploadTimeout,
		Access:         appStoreVersionScreenshotSetAccess,
	}
	preview, err := executeAppScreenshotUpload(t.Context(), cfg, "")
	if err != nil || len(preview.Results) != 1 || preview.Results[0].State != "skipped" {
		t.Fatalf("want preview with unchanged order, got %+v, err=%v", preview, err)
	}
	mixed := cfg
	mixed.Files = []string{writeAssetsTestPNGWithSize(t, filepath.Dir(filePath), "00-first.png", 9, 8), filePath}
	preview, err = executeAppScreenshotUpload(t.Context(), mixed, "")
	if err != nil || preview.Skipped != 1 || len(preview.Results) != 2 || preview.Results[0].State != "would-upload" || preview.Results[1].State != "would-reorder" {
		t.Fatalf("want preview of insertion before skipped file, got %+v, err=%v", preview, err)
	}
	cfg.DryRun = false
	result, err := executeAppScreenshotUpload(t.Context(), cfg, "")
	if err != nil {
		t.Fatalf("executeAppScreenshotUpload() error: %v", err)
	}

	if len(result.Results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(result.Results))
	}
	if result.Results[0].State != "skipped" {
		t.Fatalf("expected skipped result, got %#v", result.Results[0])
	}
	if result.Uploaded != 0 {
		t.Fatalf("expected uploaded=0, got %d", result.Uploaded)
	}
	if result.Skipped != 1 {
		t.Fatalf("expected skipped=1, got %d", result.Skipped)
	}
}

func TestResumeAppScreenshotUploadRejectsInvalidPendingPixelsBeforeLock(t *testing.T) {
	dir := t.TempDir()
	valid := writeAssetsTestPNGWithSize(t, dir, "home.png", 1242, 2688)
	small := writeAssetsTestPNG(t, dir, "small.png")
	truncated := writeAssetsTestPNGWithSize(t, dir, "truncated.png", 1242, 2688)
	if err := os.Truncate(truncated, 56); err != nil {
		t.Fatal(err)
	}
	duplicate := filepath.Join(dir, "copy.png")
	data, err := os.ReadFile(valid)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(duplicate, data, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ file, want string }{
		{small, "unsupported size"}, {truncated, "decode image pixels"}, {duplicate, "identical"},
	} {
		t.Run(filepath.Base(tc.file), func(t *testing.T) {
			d := newAssetsUploadTestDeps()
			path, err := persistScreenshotUploadFailureArtifact(d, filepath.Join(dir, "failure.json"), screenshotUploadFailureArtifact{
				VersionLocalizationID: "LOC_123", DisplayType: "APP_IPHONE_65", SetID: "set-1",
				RootPath: dir, PendingFiles: []string{valid, tc.file},
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = resumeAppScreenshotUpload(t.Context(), d, nil, path, assetsScreenshotResumeTarget(), func(context.Context) (func(), error) {
				return nil, errors.New("reached upload lock")
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), filepath.Base(tc.file)) {
				t.Fatalf("want validation error for %s containing %q, got %v", tc.file, tc.want, err)
			}
		})
	}
}

func TestResumeAppScreenshotUploadReplacesResolvedFailures(t *testing.T) {
	workDir := t.TempDir()
	fileB := writeAssetsTestPNGWithSize(t, workDir, "02-settings.png", 1242, 2688)
	fileC := writeAssetsTestPNGWithSize(t, workDir, "03-profile.png", 1242, 2688)

	artifactPath := filepath.Join(workDir, "resume-artifact.json")
	_, err := persistScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath, screenshotUploadFailureArtifact{
		VersionLocalizationID: "LOC_123",
		DisplayType:           "APP_IPHONE_65",
		SetID:                 "set-1",
		OrderedIDs:            []string{"new-1"},
		PendingFiles:          []string{fileB, fileC},
		Results: []asc.AssetUploadResultItem{
			{FileName: "01-home.png", FilePath: filepath.Join(workDir, "01-home.png"), AssetID: "new-1", State: "COMPLETE"},
		},
		Failures: []asc.AssetUploadFailureItem{
			{FileName: filepath.Base(fileB), FilePath: fileB, Error: "previous create failed"},
		},
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("persistScreenshotUploadFailureArtifact() error: %v", err)
	}

	fileBSize := fileSize(t, fileB)

	origTransport := http.DefaultTransport
	createCount := 0
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		members := []string{"new-1"}
		if createCount > 0 {
			members = append(members, "new-2")
		}
		if payload, ok := screenshotResumeScopeTestPayloadWithFiles(t, req, members, map[string]string{"new-2": fileB}); ok {
			return assetsJSONResponse(http.StatusOK, payload)
		}
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			createCount++
			if createCount == 1 {
				return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-2","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-2","length":%d,"offset":0}]}}}`, fileBSize))
			}
			return assetsJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"upload create failed"}]}`)
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return assetsJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-2":
			return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-2","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-2":
			return assetsJSONResponse(http.StatusOK, asctest.CompletedScreenshot(t, "new-2", fileB))
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			t.Fatalf("unexpected relationship patch after mid-resume upload failure")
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
	result, err := resumeAppScreenshotUpload(context.Background(), newAssetsUploadTestDeps(), client, artifactPath, assetsScreenshotResumeTarget(), nil)
	if err == nil {
		t.Fatal("expected resumeAppScreenshotUpload() error")
	}

	if len(result.Results) != 2 {
		t.Fatalf("expected 2 successful results carried forward, got %#v", result.Results)
	}
	if result.Results[1].FilePath != fileB {
		t.Fatalf("expected resumed success for %q, got %#v", fileB, result.Results[1])
	}
	if result.Pending != 1 {
		t.Fatalf("expected pending=1, got %d", result.Pending)
	}
	if result.Failed != 1 {
		t.Fatalf("expected failed=1, got %d", result.Failed)
	}
	if len(result.Failures) != 1 {
		t.Fatalf("expected 1 current failure, got %#v", result.Failures)
	}
	if result.Failures[0].FilePath != fileC {
		t.Fatalf("expected only %q to remain failed, got %#v", fileC, result.Failures)
	}

	artifactData, err := loadScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath)
	if err != nil {
		t.Fatalf("loadScreenshotUploadFailureArtifact() error: %v", err)
	}
	if len(artifactData.Failures) != 1 || artifactData.Failures[0].FilePath != fileC {
		serialized, _ := json.Marshal(artifactData.Failures)
		t.Fatalf("expected rewritten artifact failures to only include %q, got %s", fileC, string(serialized))
	}
	if len(artifactData.PendingFiles) != 1 || artifactData.PendingFiles[0] != fileC {
		t.Fatalf("expected rewritten artifact pending files to only include %q, got %#v", fileC, artifactData.PendingFiles)
	}
}

func TestResumeAppScreenshotUploadRefusesReceiptCleanupWithoutWrites(t *testing.T) {
	artifactPath := filepath.Join(t.TempDir(), "resume-artifact.json")
	if _, err := persistScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath, screenshotUploadFailureArtifact{
		SetID: "set-1", OrderedIDs: []string{"existing-1"},
		CleanupFailures: []screenshotPendingAsset{{AssetID: "untrusted-asset", State: "COMPLETE"}},
	}); err != nil {
		t.Fatal(err)
	}
	requests := 0
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests++
		w.WriteHeader(http.StatusNoContent)
	}))
	for range 2 {
		result, err := resumeAppScreenshotUpload(context.Background(), newAssetsUploadTestDeps(), client, artifactPath, assetsScreenshotResumeTarget(), nil)
		if !result.Resumed || result.FailureArtifactPath != artifactPath || len(result.Failures) != 1 {
			t.Fatalf("blocked append resume lost its receipt: %+v", result)
		}
		if err == nil || !strings.Contains(err.Error(), "receipts do not authorize screenshot deletion") || requests != 0 || strings.Contains(err.Error(), "--replace") {
			t.Fatalf("error=%v requests=%d; cleanup must require a fresh targeted command", err, requests)
		}
		hint := shared.JSONRecoveryHint(err)
		if !strings.Contains(hint, "asc screenshots upload --version-localization LOCALIZATION_ID --device-type DEVICE_TYPE --path SCREENSHOT_PATH --skip-existing --dry-run") ||
			strings.Contains(hint, "--app") || strings.Contains(hint, "untrusted-asset") {
			t.Fatalf("expected a scoped append preview without a write, got %q", hint)
		}
	}
}

func TestExecuteAppScreenshotUploadSurfacesCleanupFailures(t *testing.T) {
	workDir := t.TempDir()
	files := []string{
		writeAssetsTestPNG(t, workDir, "01-home.png"),
		writeAssetsTestPNG(t, workDir, "02-settings.png"),
		writeAssetsTestPNG(t, workDir, "03-profile.png"),
	}
	artifactPath := filepath.Join(workDir, "failure-artifact.json")
	uploadErr := errors.New("upload failed")
	previous := uploadOneScreenshot
	t.Cleanup(func() { uploadOneScreenshot = previous })
	uploadOneScreenshot = func(_ context.Context, _ io.Writer, _ *asc.Client, _, filePath, _ string, _ openedScreenshotFiles) (asc.AssetUploadResultItem, screenshotPendingAsset, error) {
		if filepath.Base(filePath) == "01-home.png" {
			return asc.AssetUploadResultItem{}, screenshotPendingAsset{}, uploadErr
		}
		return asc.AssetUploadResultItem{
			FileName: filepath.Base(filePath),
			FilePath: filePath,
			AssetID:  "asset-" + filepath.Base(filePath),
		}, screenshotPendingAsset{}, nil
	}

	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1"}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1"}],"links":{}}`)
		case req.Method == http.MethodDelete:
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"cleanup failed"}]}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	}))

	var (
		result asc.AppScreenshotUploadResult
		err    error
	)
	d, _, stderrBuf := newAssetsTestDeps(nil)
	result, err = executeAppScreenshotUpload(
		withScreenshotUploadConcurrency(context.Background(), 3),
		screenshotUploadConfig[asc.AppScreenshotUploadResult]{
			Deps:           d,
			Client:         client,
			LocalizationID: "LOC_123",
			DisplayType:    "APP_IPHONE_65",
			Files:          files,
			RequestContext: contextWithAssetUploadTimeout,
			UploadContext:  contextWithAssetUploadTimeout,
			Access:         appStoreVersionScreenshotSetAccess,
		},
		artifactPath,
	)
	stderr := stderrBuf.String()
	if !errors.Is(err, uploadErr) || !strings.Contains(err.Error(), "cleanup failed") {
		t.Fatalf("executeAppScreenshotUpload() error = %v, want upload and cleanup failures", err)
	}
	if _, ok := errors.AsType[shared.ReportedError](err); !ok {
		t.Fatalf("executeAppScreenshotUpload() error = %v, want reported error", err)
	}
	if !strings.Contains(stderr, "upload failed") || !strings.Contains(stderr, "cleanup failed") {
		t.Fatalf("stderr = %q, want upload and cleanup failures", stderr)
	}
	_, failure, _ := strings.Cut(stderr, "Error: ")
	if strings.Contains(failure, "--replace") || !strings.Contains(failure, "--skip-existing") {
		t.Fatalf("additive cleanup should explain how to retain existing screenshots and retry missing files: %s", stderr)
	}
	if len(result.Failures) != 2 {
		t.Fatalf("result failures = %#v, want upload plus cleanup entries", result.Failures)
	}
	if result.Failures[0].FilePath != files[0] || result.Failures[1].FileName != "screenshot cleanup" {
		t.Fatalf("result failures = %#v, want failed file and cleanup entries", result.Failures)
	}
	artifact, err := loadScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath)
	if err != nil {
		t.Fatalf("load failure artifact: %v", err)
	}
	if len(artifact.OrderedIDs) != 1 || artifact.OrderedIDs[0] != "existing-1" {
		t.Fatalf("expected the pre-existing screenshot in the append receipt: %v", artifact.OrderedIDs)
	}
	if len(artifact.CleanupFailures) != 2 {
		t.Fatalf("artifact cleanup failures = %#v, want unresolved siblings", artifact.CleanupFailures)
	}
}

func TestResumeAppScreenshotUploadReusesCreatedAssetAfterCommitFailure(t *testing.T) {
	workDir := t.TempDir()
	filePath := writeAssetsTestPNGWithSize(t, workDir, "01-home.png", 1242, 2688)
	fileSizeBytes := fileSize(t, filePath)
	checksum, checksumErr := computeFileChecksum(filePath)
	if checksumErr != nil {
		t.Fatal(checksumErr)
	}
	artifactPath := filepath.Join(workDir, "resume-artifact.json")

	createCount := 0
	commitCount := 0
	committed := false
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		members := []string{}
		if createCount > 0 {
			members = append(members, "pending-1")
		}
		if committed && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots" {
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"pending-1","attributes":{"sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}]}`, checksum))
			return
		}
		if payload, ok := screenshotResumeScopeTestPayload(t, req, members); ok {
			writeAssetsTestJSON(w, http.StatusOK, payload)
			return
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			createCount++
			writeAssetsTestJSON(w, http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"uploadOperations":[{"method":"PUT","url":"http://%s/uploads/pending-1","length":%d,"offset":0}]}}}`, req.Host, fileSizeBytes))
		case req.Method == http.MethodPut && req.URL.Path == "/uploads/pending-1":
			writeAssetsTestJSON(w, http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/pending-1":
			commitCount++
			if commitCount == 1 {
				writeAssetsTestJSON(w, http.StatusBadRequest, `{"errors":[{"status":"400","code":"ENTITY_ERROR","detail":"commit interrupted"}]}`)
				return
			}
			committed = true
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/pending-1":
			if committed {
				writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}}`, checksum))
				return
			}
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"assetDeliveryState":{"state":"AWAITING_UPLOAD"}}}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusNoContent, "")
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	}))

	result, err := executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps:           newAssetsUploadTestDeps(),
		Client:         client,
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		Files:          []string{filePath},
		RequestContext: contextWithAssetUploadTimeout,
		UploadContext:  contextWithAssetUploadTimeout,
		Access:         appStoreVersionScreenshotSetAccess,
	}, artifactPath)
	if err == nil {
		t.Fatal("expected initial upload error")
	}
	if result.Pending != 1 || result.FailureArtifactPath == "" {
		t.Fatalf("expected resumable failure result, got %#v", result)
	}

	artifact, err := loadScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath)
	if err != nil {
		t.Fatalf("loadScreenshotUploadFailureArtifact() error: %v", err)
	}
	if len(artifact.PendingAssets) != 1 {
		t.Fatalf("expected one pending remote asset, got %#v", artifact.PendingAssets)
	}
	pending := artifact.PendingAssets[0]
	if pending.AssetID != "pending-1" || pending.FilePath != filePath || pending.State != "UPLOADED" || pending.Checksum == "" {
		t.Fatalf("unexpected pending asset: %#v", pending)
	}

	result, err = resumeAppScreenshotUpload(context.Background(), newAssetsUploadTestDeps(), client, artifactPath, assetsScreenshotResumeTarget(), nil)
	if err != nil {
		t.Fatalf("resumeAppScreenshotUpload() error: %v", err)
	}
	if len(result.Results) != 1 || result.Results[0].AssetID != "pending-1" || result.Results[0].State != "COMPLETE" {
		t.Fatalf("expected resumed result to reuse pending-1, got %#v", result.Results)
	}
	if createCount != 1 {
		t.Fatalf("expected exactly one screenshot reservation, got %d", createCount)
	}
	if commitCount != 2 {
		t.Fatalf("expected resume to retry the commit once, got %d attempts", commitCount)
	}
}

func TestReconcilePendingScreenshotWaitsForCompletedAssetChecksum(t *testing.T) {
	t.Run("already settled", func(t *testing.T) {
		assertPendingScreenshotSettles(t, 1)
	})
	t.Run("checksum still pending", func(t *testing.T) {
		assertPendingScreenshotSettles(t, 2)
	})
}

func assertPendingScreenshotSettles(t *testing.T, wantCalls int) {
	t.Helper()
	workDir := t.TempDir()
	filePath := writeAssetsTestPNG(t, workDir, "01-home.png")
	checksum, err := computeFileChecksum(filePath)
	if err != nil {
		t.Fatalf("computeFileChecksum() error: %v", err)
	}

	detailCalls := 0
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/appScreenshots/pending-1" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
		detailCalls++
		if detailCalls > wantCalls {
			w.Header().Set("Retry-After", "999")
			writeAssetsTestJSON(w, http.StatusTooManyRequests, `{"errors":[{"code":"RATE_LIMIT_EXCEEDED","detail":"unnecessary detail request"}]}`)
			return
		}
		if detailCalls < wantCalls {
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
			return
		}
		writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}}`, strings.ToUpper(checksum)))
	}))

	result, pending, err := reconcilePendingScreenshotAsset(context.Background(), nil, client, screenshotPendingAsset{
		FileName: filepath.Base(filePath),
		FilePath: filePath,
		AssetID:  "pending-1",
		Checksum: checksum,
		State:    "COMPLETE",
	}, workDir)
	if err != nil {
		t.Fatalf("reconcilePendingScreenshotAsset() error: %v", err)
	}
	if pending.AssetID != "" {
		t.Fatalf("expected settled pending asset to be cleared, got %#v", pending)
	}
	if result.AssetID != "pending-1" || result.State != "COMPLETE" {
		t.Fatalf("unexpected completed result: %#v", result)
	}
	if detailCalls != wantCalls {
		t.Fatalf("detail calls = %d, want %d", detailCalls, wantCalls)
	}
}

func TestResumeAppScreenshotUploadRejectsChecksumMismatchForCompletedReservation(t *testing.T) {
	for _, tc := range []struct {
		name, wantError              string
		changeLocal, checksumPending bool
	}{
		{name: "changed local file", wantError: "pending screenshot file changed after upload", changeLocal: true},
		{name: "different remote checksum", wantError: "pending screenshot source checksum does not match"},
		{name: "different remote checksum after settlement", wantError: "pending screenshot source checksum does not match", checksumPending: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertScreenshotResumeRejectsChecksumMismatch(t, tc.changeLocal, tc.checksumPending, tc.wantError)
		})
	}
}

func assertScreenshotResumeRejectsChecksumMismatch(t *testing.T, changeLocal, checksumPending bool, wantError string) {
	t.Helper()
	workDir := t.TempDir()
	filePath := writeAssetsTestPNGWithSize(t, workDir, "01-home.png", 1242, 2688)
	checksum, err := computeFileChecksum(filePath)
	if err != nil {
		t.Fatalf("computeFileChecksum() error: %v", err)
	}
	artifactPath := filepath.Join(workDir, "resume-artifact.json")
	_, err = persistScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath, screenshotUploadFailureArtifact{
		VersionLocalizationID: "LOC_123",
		DisplayType:           "APP_IPHONE_65",
		RootPath:              workDir,
		SetID:                 "set-1",
		PendingFiles:          []string{filePath},
		PendingAssets: []screenshotPendingAsset{{
			FileName: filepath.Base(filePath),
			FilePath: filePath,
			AssetID:  "pending-1",
			Checksum: checksum,
			State:    "UPLOAD_COMPLETE",
		}},
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("persistScreenshotUploadFailureArtifact() error: %v", err)
	}
	if changeLocal {
		writeAssetsTestPNGWithSize(t, workDir, filepath.Base(filePath), 1284, 2778)
	}
	const otherChecksum = "0123456789abcdef0123456789abcdef"
	detailReads := 0
	orderPatched := false
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		members := []string{"pending-1"}
		if payload, ok := screenshotResumeScopeTestPayload(t, req, members); ok {
			writeAssetsTestJSON(w, http.StatusOK, payload)
			return
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/pending-1":
			detailReads++
			remoteChecksum := otherChecksum
			if checksumPending && detailReads == 1 {
				remoteChecksum = ""
			}
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}}`, remoteChecksum))
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			orderPatched = true
			writeAssetsTestJSON(w, http.StatusNoContent, "")
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	}))

	result, err := resumeAppScreenshotUpload(context.Background(), newAssetsUploadTestDeps(), client, artifactPath, assetsScreenshotResumeTarget(), nil)
	if err == nil {
		t.Fatal("expected a checksum mismatch to fail resume")
	}
	if len(result.Failures) != 1 || !strings.Contains(result.Failures[0].Error, wantError) {
		t.Fatalf("want failure detail %q, got %#v", wantError, result.Failures)
	}
	if orderPatched {
		t.Fatal("did not expect ordering to be updated for a stale completed reservation")
	}
	artifact, err := loadScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifact.PendingAssets) != 1 || artifact.PendingAssets[0].AssetID != "pending-1" || artifact.PendingAssets[0].Checksum != checksum {
		t.Fatalf("resume discarded pending asset evidence: %+v", artifact.PendingAssets)
	}
}

func TestResumeAppScreenshotUploadRejectsSymlinkedParentBelowRecordedRoot(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	outsidePath := writeAssetsTestPNG(t, outsideDir, "01-home.png")
	linkDir := filepath.Join(rootDir, "linked")
	if err := os.Symlink(outsideDir, linkDir); err != nil {
		t.Fatalf("create parent symlink: %v", err)
	}
	linkedPath := filepath.Join(linkDir, filepath.Base(outsidePath))
	checksum, err := computeFileChecksum(linkedPath)
	if err != nil {
		t.Fatalf("computeFileChecksum() error: %v", err)
	}
	artifactPath := filepath.Join(rootDir, "resume-artifact.json")
	artifactData, err := json.MarshalIndent(screenshotUploadFailureArtifact{
		RootPath:     rootDir,
		SetID:        "set-1",
		PendingFiles: []string{linkedPath},
		PendingAssets: []screenshotPendingAsset{{
			FileName: filepath.Base(linkedPath),
			FilePath: linkedPath,
			AssetID:  "pending-1",
			Checksum: checksum,
			State:    "UPLOAD_COMPLETE",
		}},
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		t.Fatalf("marshal screenshot artifact: %v", err)
	}
	root, err := rootfs.New(rootDir)
	if err != nil {
		t.Fatalf("rootfs.New() error: %v", err)
	}
	if err := root.WriteFile(filepath.Base(artifactPath), append(artifactData, '\n'), 0o600); err != nil {
		t.Fatalf("write screenshot artifact: %v", err)
	}

	requests := 0
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests++
		writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"sourceFileChecksum":"settled","assetDeliveryState":{"state":"COMPLETE"}}}}`)
	}))

	_, err = resumeAppScreenshotUpload(context.Background(), newAssetsUploadTestDeps(), client, artifactPath, assetsScreenshotResumeTarget(), nil)
	if !errors.Is(err, rootfs.ErrSymlink) {
		t.Fatalf("resumeAppScreenshotUpload() error = %v, want rootfs.ErrSymlink", err)
	}
	if requests != 0 {
		t.Fatalf("expected source validation before API lookup, got %d requests", requests)
	}
}

func TestUploadScreenshotAssetRejectsSymlinkedParentBelowSourceRoot(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	outsidePath := writeAssetsTestPNG(t, outsideDir, "01-home.png")
	linkDir := filepath.Join(rootDir, "linked")
	if err := os.Symlink(outsideDir, linkDir); err != nil {
		t.Fatalf("create parent symlink: %v", err)
	}

	_, _, err := uploadScreenshotAsset(context.Background(), nil, nil, "set-1", rootDir, filepath.Join(linkDir, filepath.Base(outsidePath)))
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "symlink") {
		t.Fatalf("expected rooted parent-symlink rejection, got %v", err)
	}
}

func TestResumeScreenshotsRefusesDestructivePendingRecovery(t *testing.T) {
	for _, state := range []string{"FAILED", "AWAITING_UPLOAD", ""} {
		t.Run(state, func(t *testing.T) {
			filePath := writeAssetsTestPNG(t, t.TempDir(), "01-home.png")
			reads, writes := 0, 0
			client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet {
					writes++
					w.WriteHeader(http.StatusNoContent)
					return
				}
				reads++
				if req.URL.Path != "/v1/appScreenshots/untrusted-asset" {
					t.Fatalf("unexpected read: %s", req.URL.Path)
				}
				writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"untrusted-asset","attributes":{"assetDeliveryState":{"state":%q}}}}`, state))
			}))
			progress, err := resumeScreenshotsWithOrderStateWithOpenedFiles(context.Background(), nil, shared.ContextWithTimeout,
				client, "set-1", nil, []string{filePath}, []screenshotPendingAsset{{
					FileName: filepath.Base(filePath), FilePath: filePath, AssetID: "untrusted-asset", State: "AWAITING_UPLOAD",
				}}, filepath.Dir(filePath), true, true, nil)
			if err == nil || !strings.Contains(err.Error(), "receipts do not authorize screenshot deletion") || reads != 1 || writes != 0 {
				t.Fatalf("error=%v reads=%d writes=%d", err, reads, writes)
			}
			if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticResourceConflict {
				t.Fatalf("diagnostic = %+v (ok=%v), want resource_conflict", diagnostic, ok)
			}
			if len(progress.Results) != 0 || len(progress.PendingAssets) != 1 || progress.PendingAssets[0].AssetID != "untrusted-asset" {
				t.Fatalf("pending recovery state changed: %+v", progress)
			}
		})
	}
}

// A receipt this CLI did not write, or an asset in a state it does not know,
// stops the resume before any write with a typed error.
func TestResumeScreenshotsClassifiesUnresumablePendingAssets(t *testing.T) {
	for _, tc := range []struct {
		name        string
		remoteState string
		pending     func(first, second string) []screenshotPendingAsset
		wantError   string
		wantCode    shared.DiagnosticCode
	}{
		{
			name: "multiple in-flight assets",
			pending: func(first, second string) []screenshotPendingAsset {
				return []screenshotPendingAsset{{FilePath: first, AssetID: "pending-1", State: "UPLOADED"}, {FilePath: second, AssetID: "pending-2", State: "UPLOADED"}}
			},
			wantError: "resume artifact contains multiple in-flight screenshot assets",
			wantCode:  shared.DiagnosticResourceConflict,
		},
		{
			name: "pending asset for another file",
			pending: func(_, second string) []screenshotPendingAsset {
				return []screenshotPendingAsset{{FilePath: second, AssetID: "pending-1", State: "UPLOADED"}}
			},
			wantError: "pending screenshot asset does not match the first pending file",
			wantCode:  shared.DiagnosticResourceConflict,
		},
		{
			name:        "unrecognized delivery state",
			remoteState: "PROCESSING",
			pending: func(first, _ string) []screenshotPendingAsset {
				return []screenshotPendingAsset{{FilePath: first, AssetID: "pending-1", State: "UPLOADED"}}
			},
			wantError: `screenshot pending-1 has unrecognized delivery state "PROCESSING"`,
			wantCode:  shared.DiagnosticStateNotReady,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			first := writeAssetsTestPNG(t, dir, "01-home.png")
			second := writeAssetsTestPNG(t, dir, "02-settings.png")
			writes := 0
			client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || tc.remoteState == "" {
					writes++
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"assetDeliveryState":{"state":%q}}}}`, tc.remoteState))
			}))
			_, err := resumeScreenshotsWithOrderStateWithOpenedFiles(context.Background(), nil, shared.ContextWithTimeout,
				client, "set-1", nil, []string{first, second}, tc.pending(first, second), dir, true, true, nil)
			if err == nil || err.Error() != tc.wantError || writes != 0 {
				t.Fatalf("error=%v writes=%d, want %q", err, writes, tc.wantError)
			}
			if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != tc.wantCode || !shared.IsValidationError(err) {
				t.Fatalf("diagnostic = %+v (ok=%v), want %s", diagnostic, ok, tc.wantCode)
			}
		})
	}
}

func TestResumeScreenshotsDoesNotCreateWhenPendingLookupFails(t *testing.T) {
	for _, tc := range []struct {
		name, path     string
		failOn, status int
		wantError      error
	}{
		{"forbidden detail", "/v1/appScreenshots/pending-1", 1, http.StatusForbidden, asc.ErrForbidden},
		{"missing detail", "/v1/appScreenshots/pending-1", 1, http.StatusNotFound, asc.ErrNotFound},
		{"missing owner on recheck", "/v1/appStoreVersions/VERSION_123", 2, http.StatusNotFound, asc.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := writeAssetsTestPNGWithSize(t, dir, "home.png", 1242, 2688)
			pending := screenshotPendingAsset{FilePath: file, FileName: "home.png", AssetID: "pending-1", State: "UPLOAD_COMPLETE"}
			d := newAssetsUploadTestDeps()
			path, err := persistScreenshotUploadFailureArtifact(d, filepath.Join(dir, "resume.json"), screenshotUploadFailureArtifact{
				VersionLocalizationID: "LOC_123", DisplayType: "APP_IPHONE_65", SetID: "set-1",
				Files: []string{file}, PendingFiles: []string{file}, PendingAssets: []screenshotPendingAsset{pending},
			})
			if err != nil {
				t.Fatal(err)
			}
			reads, writes := 0, 0
			client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet {
					writes++
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if req.URL.Path == tc.path {
					reads++
					if reads == tc.failOn {
						writeAssetsTestJSON(w, tc.status, fmt.Sprintf(`{"errors":[{"status":"%d","detail":"lookup unavailable"}]}`, tc.status))
						return
					}
				}
				payload, ok := screenshotResumeScopeTestPayload(t, req, []string{pending.AssetID})
				if !ok {
					t.Fatalf("unexpected request: %s", req.URL)
				}
				writeAssetsTestJSON(w, http.StatusOK, payload)
			}))
			result, err := resumeAppScreenshotUpload(context.Background(), d, client, path, assetsScreenshotResumeTarget(), nil)
			if !errors.Is(err, tc.wantError) || writes != 0 || result.FailureArtifactPath != path {
				t.Fatalf("error=%v writes=%d receipt=%q", err, writes, result.FailureArtifactPath)
			}
			record, err := loadScreenshotUploadFailureArtifact(d, path)
			if err != nil || len(record.PendingAssets) != 1 || record.PendingAssets[0] != pending {
				t.Fatalf("pending reservation lost: %+v, err=%v", record.PendingAssets, err)
			}
		})
	}
}

func TestExecuteAppScreenshotUploadKeepsUploadErrorWhenArtifactWriteFails(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	workDir := t.TempDir()
	filePath := writeAssetsTestPNG(t, workDir, "01-home.png")

	// Make the artifact directory unusable by putting a regular file where the
	// artifact's parent directory has to be.
	blockedDir := filepath.Join(workDir, "reports")
	if err := os.WriteFile(blockedDir, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	artifactPath := filepath.Join(blockedDir, "failure-artifact.json")

	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			return assetsJSONResponse(http.StatusUnauthorized, `{"errors":[{"status":"401","code":"NOT_AUTHORIZED","detail":"authentication credentials are missing"}]}`)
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
		Files:          []string{filePath},
		RequestContext: contextWithAssetUploadTimeout,
		UploadContext:  contextWithAssetUploadTimeout,
		Access:         appStoreVersionScreenshotSetAccess,
	}, artifactPath)
	if err == nil {
		t.Fatal("expected executeAppScreenshotUpload() error")
	}
	if !strings.Contains(err.Error(), "write screenshot upload failure artifact") {
		t.Fatalf("expected artifact write failure in error, got %v", err)
	}
	if !strings.Contains(err.Error(), "authentication credentials are missing") {
		t.Fatalf("expected the original upload failure to survive, got %v", err)
	}
}

func TestExecuteAppScreenshotUploadOrderSyncFailureSurfacesOrderingError(t *testing.T) {
	workDir := t.TempDir()
	filePath := writeAssetsTestPNG(t, workDir, "01-home.png")
	fileSizeBytes := fileSize(t, filePath)
	artifactPath := filepath.Join(workDir, "failure-artifact.json")

	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-1","length":%d,"offset":0}]}}}`, fileSizeBytes))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return assetsJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-1":
			return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-1":
			return assetsJSONResponse(http.StatusOK, asctest.CompletedScreenshot(t, "new-1", filePath))
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"reorder failed"}]}`)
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
		Files:          []string{filePath},
		RequestContext: contextWithAssetUploadTimeout,
		UploadContext:  contextWithAssetUploadTimeout,
		Access:         appStoreVersionScreenshotSetAccess,
	}, artifactPath)
	if err == nil {
		t.Fatal("expected executeAppScreenshotUpload() error")
	}

	var reported shared.ReportedError
	if !errors.As(err, &reported) {
		t.Fatalf("expected ReportedError, got %T: %v", err, err)
	}
	if err.Error() != "screenshots upload: retry needed to sync screenshot ordering: App Store Connect internal server error (status 500): reorder failed" {
		t.Fatalf("unexpected retry message: %v", err)
	}
	if result.Pending != 0 {
		t.Fatalf("expected pending=0 for order-only retry, got %d", result.Pending)
	}
	if result.Failed != 1 {
		t.Fatalf("expected failed=1, got %d", result.Failed)
	}
	if len(result.Failures) != 1 {
		t.Fatalf("expected 1 failure entry, got %#v", result.Failures)
	}
	if result.Failures[0].FileName != "screenshot ordering" {
		t.Fatalf("expected ordering failure row, got %#v", result.Failures[0])
	}
	if !strings.Contains(result.Failures[0].Error, "reorder failed") {
		t.Fatalf("expected ordering failure detail, got %#v", result.Failures[0])
	}
	if result.FailureArtifactPath == "" {
		t.Fatalf("expected failure artifact path, got %#v", result)
	}

	artifactData, err := loadScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath)
	if err != nil {
		t.Fatalf("loadScreenshotUploadFailureArtifact() error: %v", err)
	}
	if len(artifactData.PendingFiles) != 0 {
		t.Fatalf("expected no pending files for order-only retry, got %#v", artifactData.PendingFiles)
	}
	if len(artifactData.OrderedIDs) != 1 || artifactData.OrderedIDs[0] != "new-1" {
		t.Fatalf("expected artifact to preserve uploaded ordering, got %#v", artifactData.OrderedIDs)
	}
	if len(artifactData.Failures) != 1 || artifactData.Failures[0].FileName != "screenshot ordering" {
		t.Fatalf("expected ordering failure in artifact, got %#v", artifactData.Failures)
	}
}

func TestResumeAppScreenshotUploadOrderingOnlyDoesNotRequireSourceRoot(t *testing.T) {
	workDir := t.TempDir()
	missingRoot := filepath.Join(workDir, "removed-screenshots")
	artifactPath := filepath.Join(workDir, "failure-artifact.json")
	_, err := persistScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath, screenshotUploadFailureArtifact{
		VersionLocalizationID: "LOC_123",
		DisplayType:           "APP_IPHONE_65",
		RootPath:              missingRoot,
		SetID:                 "set-1",
		Files:                 []string{filepath.Join(missingRoot, "01-home.png")},
		OrderedIDs:            []string{"existing-1", "new-1"},
		Results: []asc.AssetUploadResultItem{{
			FileName: "01-home.png",
			FilePath: filepath.Join(missingRoot, "01-home.png"),
			AssetID:  "new-1",
			State:    "COMPLETE",
		}},
		Error:       "reorder failed",
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("persistScreenshotUploadFailureArtifact() error: %v", err)
	}

	patched := false
	members := []string{"existing-1", "new-1"}
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if payload, ok := screenshotResumeScopeTestPayload(t, req, members); ok {
			writeAssetsTestJSON(w, http.StatusOK, payload)
			return
		}
		if req.Method != http.MethodPatch || req.URL.Path != "/v1/appScreenshotSets/set-1/relationships/appScreenshots" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
		patched = true
		writeAssetsTestJSON(w, http.StatusNoContent, "")
	}))

	result, err := resumeAppScreenshotUpload(context.Background(), newAssetsUploadTestDeps(), client, artifactPath, assetsScreenshotResumeTarget(), nil)
	if err != nil {
		t.Fatalf("resumeAppScreenshotUpload() error: %v", err)
	}
	if patched {
		t.Fatal("matching order was patched again")
	}
	members = []string{"new-1", "existing-1"}
	if _, err := resumeAppScreenshotUpload(t.Context(), newAssetsUploadTestDeps(), client, artifactPath, assetsScreenshotResumeTarget(), nil); err != nil || !patched {
		t.Fatalf("reversed order must be corrected, patched=%v err=%v", patched, err)
	}
	if len(result.Results) != 1 || result.Results[0].AssetID != "new-1" {
		t.Fatalf("expected preserved completed result, got %#v", result.Results)
	}
}

func TestExecuteAppScreenshotUploadSkipExistingPatchFailurePersistsLocalOrder(t *testing.T) {
	workDir := t.TempDir()
	newPath := writeAssetsTestPNGWithSize(t, workDir, "01-new.png", 9, 8)
	existingPath := writeAssetsTestPNG(t, workDir, "02-existing.png")
	newSizeBytes := fileSize(t, newPath)
	existingChecksum, err := computeFileChecksum(existingPath)
	if err != nil {
		t.Fatalf("compute existing checksum: %v", err)
	}
	artifactPath := filepath.Join(workDir, "failure-artifact.json")

	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"02-existing.png","fileSize":100,"sourceFileChecksum":"%s"}}],"links":{}}`, existingChecksum))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1"},{"type":"appScreenshots","id":"unrelated-1"}],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-1","length":%d,"offset":0}]}}}`, newSizeBytes))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return assetsJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-1":
			return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-1":
			return assetsJSONResponse(http.StatusOK, asctest.CompletedScreenshot(t, "new-1", newPath))
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"reorder failed"}]}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newAssetsUploadTestClient(t)
	_, err = executeAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps:           newAssetsUploadTestDeps(),
		Client:         client,
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		Files:          []string{newPath, existingPath},
		SkipExisting:   true,
		RequestContext: contextWithAssetUploadTimeout,
		UploadContext:  contextWithAssetUploadTimeout,
		Access:         appStoreVersionScreenshotSetAccess,
	}, artifactPath)
	if err == nil {
		t.Fatal("expected executeAppScreenshotUpload() error")
	}

	artifactData, err := loadScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath)
	if err != nil {
		t.Fatalf("loadScreenshotUploadFailureArtifact() error: %v", err)
	}
	if got, want := strings.Join(artifactData.OrderedIDs, ","), "new-1,existing-1,unrelated-1"; got != want {
		t.Fatalf("expected artifact to preserve local file order %q, got %q", want, got)
	}
}

func TestExecuteAppScreenshotUploadSkipExistingSyncFailurePersistsLocalOrder(t *testing.T) {
	workDir := t.TempDir()
	newPath := writeAssetsTestPNGWithSize(t, workDir, "01-new.png", 9, 8)
	existingPath := writeAssetsTestPNG(t, workDir, "02-existing.png")
	newSizeBytes := fileSize(t, newPath)
	existingChecksum, err := computeFileChecksum(existingPath)
	if err != nil {
		t.Fatalf("compute existing checksum: %v", err)
	}
	artifactPath := filepath.Join(workDir, "failure-artifact.json")

	origTransport := http.DefaultTransport
	committed := false
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"existing-1","attributes":{"fileName":"02-existing.png","fileSize":100,"sourceFileChecksum":"%s"}}],"links":{}}`, existingChecksum))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			if !committed {
				return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1"}],"links":{}}`)
			}
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing-1"},{"type":"appScreenshots","id":"new-1"}],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-1","length":%d,"offset":0}]}}}`, newSizeBytes))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return assetsJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-1":
			committed = true
			return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-1":
			return assetsJSONResponse(http.StatusOK, asctest.CompletedScreenshot(t, "new-1", newPath))
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			var order asc.RelationshipRequest
			if err := json.NewDecoder(req.Body).Decode(&order); err != nil {
				t.Fatal(err)
			}
			if len(order.Data) != 2 || order.Data[0].ID != "new-1" || order.Data[1].ID != "existing-1" {
				t.Fatalf("unexpected intermediate order: %+v", order.Data)
			}
			return assetsJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"reorder failed"}]}`)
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
		Files:          []string{newPath, existingPath},
		SkipExisting:   true,
		RequestContext: contextWithAssetUploadTimeout,
		UploadContext:  contextWithAssetUploadTimeout,
		Access:         appStoreVersionScreenshotSetAccess,
	}, artifactPath)
	if err == nil {
		t.Fatal("expected executeAppScreenshotUpload() error")
	}
	if len(result.Results) != 2 {
		t.Fatalf("expected skipped and uploaded results to be preserved, got %#v", result.Results)
	}
	if result.FailureArtifactPath == "" {
		t.Fatalf("expected failure artifact path, got %#v", result)
	}

	artifactData, err := loadScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath)
	if err != nil {
		t.Fatalf("loadScreenshotUploadFailureArtifact() error: %v", err)
	}
	if got, want := strings.Join(artifactData.OrderedIDs, ","), "new-1,existing-1"; got != want {
		t.Fatalf("expected artifact to preserve local file order %q, got %q", want, got)
	}
	if len(artifactData.Failures) != 1 || artifactData.Failures[0].FileName != "screenshot ordering" {
		t.Fatalf("expected ordering failure in artifact, got %#v", artifactData.Failures)
	}
}

func TestResumeAppScreenshotUploadSkipExistingPreservesPendingLocalOrder(t *testing.T) {
	workDir := t.TempDir()
	newPath := writeAssetsTestPNGWithSize(t, workDir, "01-new.png", 9, 8)
	pendingPath := writeAssetsTestPNGWithSize(t, workDir, "02-pending.png", 1242, 2688)
	existingPath := writeAssetsTestPNG(t, workDir, "03-existing.png")
	pendingSizeBytes := fileSize(t, pendingPath)
	artifactPath := filepath.Join(workDir, "failure-artifact.json")

	_, err := persistScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath, screenshotUploadFailureArtifact{
		VersionLocalizationID: "LOC_123",
		Path:                  artifactPath,
		DisplayType:           "APP_IPHONE_65",
		SkipExisting:          true,
		SetID:                 "set-1",
		Files:                 []string{newPath, pendingPath, existingPath},
		OrderedIDs:            []string{"new-1", "existing-1"},
		PendingFiles:          []string{pendingPath},
		Results: []asc.AssetUploadResultItem{
			{FileName: filepath.Base(existingPath), FilePath: existingPath, AssetID: "existing-1", State: "skipped", Skipped: true},
			{FileName: filepath.Base(newPath), FilePath: newPath, AssetID: "new-1", State: "COMPLETE"},
		},
		Error:       "screenshots upload: 1 file(s) pending retry",
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("persistScreenshotUploadFailureArtifact() error: %v", err)
	}

	relationshipPatches := make([][]string, 0, 2)
	members := []string{"unrelated-1", "new-1", "existing-1"}
	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if payload, ok := screenshotResumeScopeTestPayloadWithFiles(t, req, members, map[string]string{"pending-1": pendingPath}); ok {
			return assetsJSONResponse(http.StatusOK, payload)
		}
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			members = append(members, "pending-1")
			return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/pending-1","length":%d,"offset":0}]}}}`, pendingSizeBytes))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return assetsJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/pending-1":
			return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"pending-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/pending-1":
			return assetsJSONResponse(http.StatusOK, asctest.CompletedScreenshot(t, "pending-1", pendingPath))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"unrelated-1"},{"type":"appScreenshots","id":"new-1"},{"type":"appScreenshots","id":"existing-1"},{"type":"appScreenshots","id":"pending-1"}],"links":{}}`)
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
			relationshipPatches = append(relationshipPatches, gotIDs)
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
	result, err := resumeAppScreenshotUpload(context.Background(), newAssetsUploadTestDeps(), client, artifactPath, assetsScreenshotResumeTarget(), nil)
	if err != nil {
		t.Fatalf("resumeAppScreenshotUpload() error: %v", err)
	}
	if len(result.Results) != 3 {
		t.Fatalf("expected previous and resumed results, got %#v", result.Results)
	}
	if len(relationshipPatches) == 0 {
		t.Fatal("expected relationship patch during resume")
	}
	wantFinalOrder := []string{"new-1", "pending-1", "existing-1", "unrelated-1"}
	if got := relationshipPatches[len(relationshipPatches)-1]; !reflect.DeepEqual(got, wantFinalOrder) {
		t.Fatalf("final relationship order = %v, want %v", got, wantFinalOrder)
	}
}

func TestResumeAppScreenshotUploadSkipExistingRechecksPendingFile(t *testing.T) {
	t.Run("new member", func(t *testing.T) {
		checkResumedScreenshotMatch(t, nil)
	})
	t.Run("member already in saved order", func(t *testing.T) {
		checkResumedScreenshotMatch(t, []string{"landed"})
	})
}

func checkResumedScreenshotMatch(t *testing.T, orderedIDs []string) {
	t.Helper()
	dir := t.TempDir()
	file := writeAssetsTestPNGWithSize(t, dir, "home.png", 1242, 2688)
	d := newAssetsUploadTestDeps()
	path, err := persistScreenshotUploadFailureArtifact(d, filepath.Join(dir, "resume.json"), screenshotUploadFailureArtifact{
		VersionLocalizationID: "LOC_123", DisplayType: "APP_IPHONE_65", SetID: "set-1", SkipExisting: true,
		RootPath: dir, Files: []string{file}, PendingFiles: []string{file}, OrderedIDs: orderedIDs,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, members := range [][]string{{"landed"}, {"landed", "copy"}} {
		writes := 0
		client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				writes++
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			payload, ok := screenshotResumeScopeTestPayloadWithFiles(t, r, members, map[string]string{"landed": file, "copy": file})
			if !ok {
				t.Fatalf("unexpected request: %s", r.URL.Path)
			}
			writeAssetsTestJSON(w, http.StatusOK, payload)
		}))
		result, err := resumeAppScreenshotUpload(t.Context(), d, client, path, assetsScreenshotResumeTarget(), nil)
		if writes != 0 {
			t.Fatalf("resume attempted %d writes for a matching pending file", writes)
		}
		if len(members) > 1 {
			if err == nil || !strings.Contains(err.Error(), "multiple remote screenshots") {
				t.Fatalf("expected ambiguous checksum error, got %v", err)
			}
		} else if err != nil || result.Uploaded != 0 || result.Skipped != 1 || len(result.Results) != 1 || result.Results[0].AssetID != "landed" {
			t.Fatalf("expected one skipped match, got %+v, err=%v", result, err)
		}
	}
}

// Catches a resume that reports screenshots from a --no-wait run as uploaded
// although App Store Connect could not process them, or before it processed
// them, and a receipt that a later resume cannot use once the file is gone.
func TestResumeAppScreenshotUploadChecksRecordedScreenshots(t *testing.T) {
	const (
		complete = `"sourceFileChecksum":"abc","assetDeliveryState":{"state":"COMPLETE"}`
		failed   = `"assetDeliveryState":{"state":"FAILED","errors":[{"code":"IMAGE_BAD","description":"unreadable"}]}`
	)
	for _, tc := range []struct {
		name, first, second, wantState, wantErr string
		wantFailed, wantPending                 int
	}{
		{name: "processed", first: complete, second: complete, wantState: "COMPLETE"},
		{name: "failed", first: failed, second: failed, wantErr: "2 of 2 file(s) not uploaded", wantFailed: 2, wantPending: 2},
		{name: "no state", wantState: "UPLOAD_COMPLETE", wantErr: "not processed yet", wantFailed: 2},
		{name: "failed after one without a state", second: failed, wantState: "UPLOAD_COMPLETE", wantErr: "1 of 2 file(s) not uploaded", wantFailed: 2, wantPending: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			d := newAssetsUploadTestDeps()
			var recorded []asc.AssetUploadResultItem
			for _, id := range []string{"id-1", "id-2"} {
				recorded = append(recorded, asc.AssetUploadResultItem{FileName: id + ".png", FilePath: filepath.Join(dir, id+".png"), AssetID: id, State: "UPLOAD_COMPLETE"})
			}
			artifactPath, err := persistScreenshotUploadFailureArtifact(d, filepath.Join(dir, "resume.json"), screenshotUploadFailureArtifact{
				VersionLocalizationID: "LOC_123", DisplayType: "APP_IPHONE_65", SetID: "set-1", RootPath: dir, OrderedIDs: []string{"id-1", "id-2"}, Results: recorded,
			})
			if err != nil {
				t.Fatal(err)
			}
			client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				payload, ok := screenshotResumeScopeTestPayload(t, r, []string{"id-1", "id-2"})
				if r.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots" {
					payload = `{"data":[{"type":"appScreenshots","id":"id-1","attributes":{` + tc.first + `}},{"type":"appScreenshots","id":"id-2","attributes":{` + tc.second + `}}]}`
				} else if !ok {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				writeAssetsTestJSON(w, http.StatusOK, payload)
			}))

			result, err := resumeAppScreenshotUpload(withScreenshotNoWait(t.Context(), true), d, client, artifactPath, assetsScreenshotResumeTarget(), nil)
			if (err != nil) != (tc.wantErr != "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
			if result.Uploaded != 2-tc.wantPending || result.Failed != tc.wantFailed || tc.wantState != "" && result.Results[0].State != tc.wantState {
				t.Fatalf("result = %+v", result)
			}
			if err == nil {
				return
			}
			artifact, err := loadScreenshotUploadFailureArtifact(d, artifactPath)
			if err != nil || len(artifact.PendingAssets) != tc.wantPending || len(artifact.PendingFiles) != tc.wantPending || len(artifact.Results) != 2-tc.wantPending {
				t.Fatalf("artifact = %+v, error = %v, want %d pending", artifact, err, tc.wantPending)
			}
			if tc.wantPending != 2 {
				return
			}
			// The next resume must still name both screenshots.
			for _, item := range recorded {
				writeAssetsTestPNGWithSize(t, dir, item.FileName, 1242, 2688)
			}
			result, err = resumeAppScreenshotUpload(withScreenshotNoWait(t.Context(), true), d, client, artifactPath, assetsScreenshotResumeTarget(), nil)
			if !errors.Is(err, errScreenshotReceiptCannotDelete) || result.Failed != 2 || !strings.Contains(result.Failures[1].Error, "id-2 failed processing") {
				t.Fatalf("second resume: result = %+v, error = %v", result, err)
			}
		})
	}
}

func TestResumeAppScreenshotUploadSkipExistingNoWait(t *testing.T) {
	t.Run("ignores recorded UPLOAD_COMPLETE screenshot from initial run", func(t *testing.T) {
		dir := t.TempDir()
		first := writeAssetsTestPNGWithSize(t, dir, "01-first.png", 1242, 2688)
		second := writeAssetsTestPNGWithSize(t, dir, "02-second.png", 1242, 2688)
		secondSize := fileSize(t, second)
		d := newAssetsUploadTestDeps()
		artifactPath, err := persistScreenshotUploadFailureArtifact(d, filepath.Join(dir, "resume.json"), screenshotUploadFailureArtifact{
			VersionLocalizationID: "LOC_123",
			DisplayType:           "APP_IPHONE_65",
			SetID:                 "set-1",
			SkipExisting:          true,
			RootPath:              dir,
			Files:                 []string{first, second},
			OrderedIDs:            []string{"id-1"},
			PendingFiles:          []string{second},
			Results: []asc.AssetUploadResultItem{
				{FileName: filepath.Base(first), FilePath: first, AssetID: "id-1", State: "UPLOAD_COMPLETE"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}

		members := []string{"id-1"}
		origTransport := http.DefaultTransport
		http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots" {
				if len(members) == 1 {
					return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"id-1","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}],"links":{}}`)
				}
				return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"id-1","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}},{"type":"appScreenshots","id":"id-2","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}],"links":{}}`)
			}
			if payload, ok := screenshotResumeScopeTestPayload(t, req, members); ok {
				return assetsJSONResponse(http.StatusOK, payload)
			}
			switch {
			case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
				members = append(members, "id-2")
				return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"id-2","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/id-2","length":%d,"offset":0}]}}}`, secondSize))
			case req.Method == http.MethodPut && req.URL.Host == "upload.example":
				return assetsJSONResponse(http.StatusOK, `{}`)
			case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/id-2":
				return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"id-2","attributes":{"uploaded":true}}}`)
			case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/id-2":
				return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"id-2","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
			case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
				return assetsJSONResponse(http.StatusNoContent, "")
			default:
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
				return nil, nil
			}
		})
		t.Cleanup(func() { http.DefaultTransport = origTransport })

		client := newAssetsUploadTestClient(t)
		result, err := resumeAppScreenshotUpload(withScreenshotNoWait(t.Context(), true), d, client, artifactPath, assetsScreenshotResumeTarget(), nil)
		if err != nil {
			t.Fatalf("resumeAppScreenshotUpload() error: %v", err)
		}
		if len(result.Results) != 2 || result.Results[1].AssetID != "id-2" {
			t.Fatalf("expected resumed upload to succeed, got %+v", result)
		}
	})

	t.Run("hints --resume without --no-wait for unaccounted UPLOAD_COMPLETE screenshot", func(t *testing.T) {
		dir := t.TempDir()
		first := writeAssetsTestPNGWithSize(t, dir, "01-first.png", 1242, 2688)
		d := newAssetsUploadTestDeps()
		artifactPath, err := persistScreenshotUploadFailureArtifact(d, filepath.Join(dir, "resume.json"), screenshotUploadFailureArtifact{
			VersionLocalizationID: "LOC_123",
			DisplayType:           "APP_IPHONE_65",
			SetID:                 "set-1",
			SkipExisting:          true,
			RootPath:              dir,
			Files:                 []string{first},
			PendingFiles:          []string{first},
		})
		if err != nil {
			t.Fatal(err)
		}

		client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots" {
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"id-new","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}],"links":{}}`)
				return
			}
			payload, ok := screenshotResumeScopeTestPayload(t, r, []string{"id-new"})
			if !ok {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			writeAssetsTestJSON(w, http.StatusOK, payload)
		}))

		_, err = resumeAppScreenshotUpload(withScreenshotNoWait(t.Context(), true), d, client, artifactPath, assetsScreenshotResumeTarget(), nil)
		if err == nil {
			t.Fatal("expected error for unaccounted UPLOAD_COMPLETE screenshot under --no-wait")
		}
		diag, ok := shared.DiagnosticFromError(err)
		if !ok || diag.Code != shared.DiagnosticStateNotReady {
			t.Fatalf("diagnostic = (%+v, %t), want %q", diag, ok, shared.DiagnosticStateNotReady)
		}
		if !strings.Contains(err.Error(), "Retry --resume without --no-wait") || strings.Contains(err.Error(), "--skip-existing") {
			t.Fatalf("error = %q, want --resume without --no-wait and no --skip-existing", err.Error())
		}
	})
}

func TestResumeAppScreenshotUploadSkipExistingRetriesOrderingWithoutIDs(t *testing.T) {
	workDir := t.TempDir()
	existingPath := writeAssetsTestPNG(t, workDir, "01-existing.png")
	artifactPath := filepath.Join(workDir, "failure-artifact.json")

	_, err := persistScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath, screenshotUploadFailureArtifact{
		VersionLocalizationID: "LOC_123",
		Path:                  artifactPath,
		DisplayType:           "APP_IPHONE_65",
		SkipExisting:          true,
		SetID:                 "set-1",
		Files:                 []string{existingPath},
		Results: []asc.AssetUploadResultItem{
			{FileName: filepath.Base(existingPath), FilePath: existingPath, AssetID: "existing-1", State: "skipped", Skipped: true},
		},
		Error:       "relationship lookup failed",
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("persistScreenshotUploadFailureArtifact() error: %v", err)
	}

	relationshipPatchCalled := false
	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		members := []string{"unrelated-1", "existing-1"}
		if payload, ok := screenshotResumeScopeTestPayload(t, req, members); ok {
			return assetsJSONResponse(http.StatusOK, payload)
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return assetsJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"unrelated-1"},{"type":"appScreenshots","id":"existing-1"}],"links":{}}`)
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
			wantIDs := []string{"existing-1", "unrelated-1"}
			if !reflect.DeepEqual(gotIDs, wantIDs) {
				t.Fatalf("relationship order = %v, want %v", gotIDs, wantIDs)
			}
			relationshipPatchCalled = true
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
	result, err := resumeAppScreenshotUpload(context.Background(), newAssetsUploadTestDeps(), client, artifactPath, assetsScreenshotResumeTarget(), nil)
	if err != nil {
		t.Fatalf("resumeAppScreenshotUpload() error: %v", err)
	}
	if len(result.Results) != 1 {
		t.Fatalf("expected preserved skipped result, got %#v", result.Results)
	}
	if !relationshipPatchCalled {
		t.Fatal("expected relationship patch during resume")
	}
}

func TestPersistScreenshotUploadFailureArtifactNormalizesPendingPathsForResume(t *testing.T) {
	workDir := t.TempDir()
	otherDir := t.TempDir()
	screenshotsDir := filepath.Join(workDir, "screenshots")
	if err := os.MkdirAll(screenshotsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error: %v", err)
	}

	previousDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error: %v", err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatalf("Chdir(%q) error: %v", workDir, err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(previousDir)
	})

	relativeFile := filepath.Join("screenshots", "02-settings.png")
	absoluteFile := writeAssetsTestPNGWithSize(t, screenshotsDir, "02-settings.png", 1242, 2688)
	artifactPath := filepath.Join(workDir, "resume-artifact.json")
	expectedPendingPath, err := filepath.Abs(relativeFile)
	if err != nil {
		t.Fatalf("Abs(%q) error: %v", relativeFile, err)
	}

	_, err = persistScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath, screenshotUploadFailureArtifact{
		VersionLocalizationID: "LOC_123",
		DisplayType:           "APP_IPHONE_65",
		SetID:                 "set-1",
		OrderedIDs:            []string{"new-1"},
		PendingFiles:          []string{relativeFile},
		GeneratedAt:           time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("persistScreenshotUploadFailureArtifact() error: %v", err)
	}

	artifactData, err := loadScreenshotUploadFailureArtifact(newAssetsUploadTestDeps(), artifactPath)
	if err != nil {
		t.Fatalf("loadScreenshotUploadFailureArtifact() error: %v", err)
	}
	if len(artifactData.PendingFiles) != 1 || artifactData.PendingFiles[0] != expectedPendingPath {
		t.Fatalf("expected absolute pending file path %q, got %#v", expectedPendingPath, artifactData.PendingFiles)
	}

	if err := os.Chdir(otherDir); err != nil {
		t.Fatalf("Chdir(%q) error: %v", otherDir, err)
	}

	fileSizeBytes := fileSize(t, absoluteFile)
	members := []string{"new-1"}
	origTransport := http.DefaultTransport
	http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if payload, ok := screenshotResumeScopeTestPayloadWithFiles(t, req, members, map[string]string{"new-2": absoluteFile}); ok {
			return assetsJSONResponse(http.StatusOK, payload)
		}
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			members = append(members, "new-2")
			return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-2","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-2","length":%d,"offset":0}]}}}`, fileSizeBytes))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return assetsJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-2":
			return assetsJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-2","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-2":
			return assetsJSONResponse(http.StatusOK, asctest.CompletedScreenshot(t, "new-2", absoluteFile))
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
	result, err := resumeAppScreenshotUpload(context.Background(), newAssetsUploadTestDeps(), client, artifactPath, assetsScreenshotResumeTarget(), nil)
	if err != nil {
		t.Fatalf("resumeAppScreenshotUpload() error: %v", err)
	}

	if len(result.Results) != 1 {
		t.Fatalf("expected 1 resumed result, got %#v", result.Results)
	}
	if result.Results[0].FilePath != expectedPendingPath {
		t.Fatalf("expected resumed upload to use absolute file path %q, got %#v", expectedPendingPath, result.Results[0])
	}
}
