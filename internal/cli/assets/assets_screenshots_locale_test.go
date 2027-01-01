package assets

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const screenshotLocaleTestLocalizationsJSON = `{"data":[` +
	`{"type":"appStoreVersionLocalizations","id":"loc-en","attributes":{"locale":"en-US"}},` +
	`{"type":"appStoreVersionLocalizations","id":"loc-fr","attributes":{"locale":"fr-FR"}}` +
	`],"links":{}}`

// isOtherLocaleScreenshotRequest reports whether a request touches the fr-FR
// localization, its screenshot set, or its screenshots.
func isOtherLocaleScreenshotRequest(req *http.Request) bool {
	return strings.Contains(req.URL.Path, "loc-fr") ||
		strings.Contains(req.URL.Path, "set-fr") ||
		strings.Contains(req.URL.Path, "existing-fr")
}

func TestExecuteScreenshotUploadCommandLocaleReplaceTouchesOnlySelectedLocaleSet(t *testing.T) {
	t.Chdir(t.TempDir())
	localeDir := t.TempDir()
	filePath := writeAssetsTestPNGWithSize(t, localeDir, "01-home.png", 1242, 2688)
	fileSizeBytes := fileSize(t, filePath)
	checksum, err := computeFileChecksumInRoot(localeDir, filePath)
	if err != nil {
		t.Fatal(err)
	}
	order := []string{"existing-en-1"}

	var (
		mu               sync.Mutex
		deleted          []string
		otherLocaleCalls []string
		reservedSets     []string
	)
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if isOtherLocaleScreenshotRequest(req) {
			otherLocaleCalls = append(otherLocaleCalls, req.Method+" "+req.URL.Path)
			http.Error(w, "other locale must not be touched", http.StatusConflict)
			return
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/loc-en":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-en","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789/appStoreVersions":
			if got := req.URL.Query().Get("filter[versionString]"); got != "1.2.3" {
				t.Errorf("filter[versionString] = %q, want 1.2.3", got)
			}
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations":
			writeAssetsTestJSON(w, http.StatusOK, screenshotLocaleTestLocalizationsJSON)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/loc-en/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-en","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-en/appScreenshots":
			data := make([]map[string]any, 0, len(order))
			for _, id := range order {
				sourceChecksum := checksum
				if id == "existing-en-1" {
					sourceChecksum = strings.Repeat("a", 32)
				}
				data = append(data, map[string]any{"type": "appScreenshots", "id": id, "attributes": map[string]any{"fileName": id + ".png", "sourceFileChecksum": sourceChecksum, "assetDeliveryState": map[string]string{"state": "COMPLETE"}}})
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"data": data}); err != nil {
				t.Error(err)
			}
		case req.Method == http.MethodDelete && req.URL.Path == "/v1/appScreenshots/existing-en-1":
			deleted = append(deleted, "existing-en-1")
			order = slices.DeleteFunc(order, func(id string) bool { return id == "existing-en-1" })
			w.WriteHeader(http.StatusNoContent)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			reservedSets = append(reservedSets, "set-en")
			order = append(order, "new-en-1")
			writeAssetsTestJSON(w, http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-en-1","attributes":{"uploadOperations":[{"method":"PUT","url":"http://%s/uploads/new-en-1","length":%d,"offset":0}]}}}`, req.Host, fileSizeBytes))
		case req.Method == http.MethodPut && req.URL.Path == "/uploads/new-en-1":
			writeAssetsTestJSON(w, http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-en-1":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-en-1","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-en-1":
			writeAssetsTestJSON(w, http.StatusOK, asctest.CompletedScreenshot(t, "new-en-1", filePath))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-en/relationships/appScreenshots":
			data := make([]map[string]string, 0, len(order))
			for _, id := range order {
				data = append(data, map[string]string{"type": "appScreenshots", "id": id})
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"data": data}); err != nil {
				t.Error(err)
			}
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-en/relationships/appScreenshots":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))

	result, err := executeScreenshotUploadCommand(context.Background(), newAssetsClientTestDeps(func() (*asc.Client, error) { return client, nil }), screenshotUploadCommandOptions{
		AppID:      "123456789",
		Version:    "1.2.3",
		Locale:     "en-us",
		Path:       localeDir,
		DeviceType: "IPHONE_65",
		Replace:    true,
		Confirm:    true,
	}, screenshotUploadDependencies{})
	if err != nil {
		t.Fatalf("executeScreenshotUploadCommand() error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(otherLocaleCalls) > 0 {
		t.Fatalf("--replace with --locale en-US touched fr-FR resources: %v", otherLocaleCalls)
	}
	if strings.Join(deleted, ",") != "existing-en-1" {
		t.Fatalf("deleted = %v, want only existing-en-1", deleted)
	}
	if strings.Join(reservedSets, ",") != "set-en" {
		t.Fatalf("reservations = %v, want one in set-en", reservedSets)
	}

	fanout, ok := result.(*asc.AppScreenshotFanoutUploadResult)
	if !ok {
		t.Fatalf("result type = %T, want *asc.AppScreenshotFanoutUploadResult", result)
	}
	if fanout.AppID != "123456789" || fanout.Version != "1.2.3" || fanout.VersionID != "version-1" || fanout.Platform != "IOS" {
		t.Fatalf("unexpected fan-out header: %#v", fanout)
	}
	if len(fanout.Localizations) != 1 {
		t.Fatalf("expected exactly one localization result, got %#v", fanout.Localizations)
	}
	got := fanout.Localizations[0]
	if got.Locale != "en-US" || got.VersionLocalizationID != "loc-en" || got.SetID != "set-en" || got.Uploaded != 1 {
		t.Fatalf("unexpected localization result: %#v", got)
	}
}

func TestExecuteScreenshotUploadCommandLocaleDryRunAcceptsSingleFilePath(t *testing.T) {
	localeDir := t.TempDir()
	filePath := writeAssetsTestPNGWithSize(t, localeDir, "01-home.png", 1242, 2688)

	var otherLocaleCalls []string
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if isOtherLocaleScreenshotRequest(req) {
			otherLocaleCalls = append(otherLocaleCalls, req.Method+" "+req.URL.Path)
			http.Error(w, "other locale must not be touched", http.StatusConflict)
			return
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations":
			writeAssetsTestJSON(w, http.StatusOK, screenshotLocaleTestLocalizationsJSON)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/loc-en/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))

	result, err := executeScreenshotUploadCommand(context.Background(), newAssetsClientTestDeps(func() (*asc.Client, error) { return client, nil }), screenshotUploadCommandOptions{
		AppID:      "123456789",
		VersionID:  "version-1",
		Locale:     "en-US",
		Path:       filePath,
		DeviceType: "IPHONE_65",
		DryRun:     true,
	}, screenshotUploadDependencies{})
	if err != nil {
		t.Fatalf("executeScreenshotUploadCommand() error: %v", err)
	}
	if len(otherLocaleCalls) > 0 {
		t.Fatalf("--locale en-US dry run touched fr-FR resources: %v", otherLocaleCalls)
	}
	fanout, ok := result.(*asc.AppScreenshotFanoutUploadResult)
	if !ok {
		t.Fatalf("result type = %T, want *asc.AppScreenshotFanoutUploadResult", result)
	}
	if !fanout.DryRun || len(fanout.Localizations) != 1 {
		t.Fatalf("unexpected dry-run result: %#v", fanout)
	}
	item := fanout.Localizations[0]
	if item.Locale != "en-US" || len(item.Results) != 1 || item.Results[0].State != "would-upload" || item.Results[0].FileName != "01-home.png" {
		t.Fatalf("unexpected dry-run localization result: %#v", item)
	}
}

// --locale points --path directly at the locale's files, so a directory that
// contains locale subdirectories is not scanned as a fan-out tree.
func TestExecuteScreenshotUploadCommandLocaleDoesNotScanLocaleSubdirectories(t *testing.T) {
	rootDir := t.TempDir()
	for _, locale := range []string{"en-US", "fr-FR"} {
		dir := filepath.Join(rootDir, locale)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll() error: %v", err)
		}
		writeAssetsTestPNGWithSize(t, dir, "01-home.png", 1242, 2688)
	}

	clientCalled := false
	_, err := executeScreenshotUploadCommand(context.Background(), newAssetsClientTestDeps(func() (*asc.Client, error) {
		clientCalled = true
		return nil, errors.New("client must not be created")
	}), screenshotUploadCommandOptions{
		AppID:      "123456789",
		Version:    "1.2.3",
		Locale:     "en-US",
		Path:       rootDir,
		DeviceType: "IPHONE_65",
		DryRun:     true,
	}, screenshotUploadDependencies{})
	if err == nil {
		t.Fatal("expected an error for a --locale path without screenshot files")
	}
	if !strings.Contains(err.Error(), "no files found") {
		t.Fatalf("error = %v, want no files found", err)
	}
	if clientCalled {
		t.Fatal("client was created before local validation failed")
	}
}

func TestExecuteScreenshotUploadCommandLocaleMissingRemoteLocalizationListsValidLocales(t *testing.T) {
	localeDir := t.TempDir()
	writeAssetsTestPNGWithSize(t, localeDir, "01-home.png", 1242, 2688)

	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789/appStoreVersions":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations":
			writeAssetsTestJSON(w, http.StatusOK, screenshotLocaleTestLocalizationsJSON)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))

	result, err := executeScreenshotUploadCommand(context.Background(), newAssetsClientTestDeps(func() (*asc.Client, error) { return client, nil }), screenshotUploadCommandOptions{
		AppID:      "123456789",
		Version:    "1.2.3",
		Locale:     "de-DE",
		Path:       localeDir,
		DeviceType: "IPHONE_65",
		Replace:    true,
		Confirm:    true,
	}, screenshotUploadDependencies{})
	if err == nil {
		t.Fatal("expected missing localization error")
	}
	want := `no App Store version localization found for locale "de-DE"; available locales: en-US, fr-FR`
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
	if fanout, ok := result.(*asc.AppScreenshotFanoutUploadResult); ok && len(fanout.Localizations) > 0 {
		t.Fatalf("expected no localization results, got %#v", fanout.Localizations)
	}
}

func TestScreenshotUploadConfiguredAppNeedsVersion(t *testing.T) {
	t.Setenv("ASC_APP_ID", "123456789")
	d, _, stderr := newAssetsTestDeps(nil)
	_, err := executeScreenshotUploadCommand(t.Context(), d, screenshotUploadCommandOptions{Locale: "en-US"}, screenshotUploadDependencies{})
	diagnostic, ok := shared.DiagnosticFromError(err)
	if !errors.Is(err, flag.ErrHelp) || !ok || diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter == "--app" {
		t.Fatalf("expected a missing version, got %v (%+v)", err, diagnostic)
	}
	for _, message := range []string{stderr.String(), shared.JSONRecoveryHint(err)} {
		if !strings.Contains(message, "--version ") || !strings.Contains(message, "--version-id") || strings.Contains(message, "--version-localization") {
			t.Fatalf("expected both version options, got %q", message)
		}
	}
}

func TestExecuteScreenshotUploadCommandLocaleUsageErrors(t *testing.T) {
	localeDir := t.TempDir()
	writeAssetsTestPNGWithSize(t, localeDir, "01-home.png", 1242, 2688)

	tests := []struct {
		name      string
		opts      screenshotUploadCommandOptions
		want      string
		wantCode  shared.DiagnosticCode
		wantParam string
	}{
		{
			name:      "with version localization",
			opts:      screenshotUploadCommandOptions{VersionLocalizationID: "LOC_ID", Locale: "en-US"},
			want:      "--locale cannot be combined with --version-localization",
			wantCode:  shared.DiagnosticConflictingInput,
			wantParam: "--locale",
		},
		{
			name:      "asset library with version localization",
			opts:      screenshotUploadCommandOptions{AssetLibrary: true, VersionLocalizationID: "LOC_ID", Locale: "en-US"},
			want:      "--locale cannot be combined with --version-localization",
			wantCode:  shared.DiagnosticConflictingInput,
			wantParam: "--locale",
		},
		{
			name:      "without app-scoped mode",
			opts:      screenshotUploadCommandOptions{Locale: "en-US"},
			want:      "--locale requires --app with --version or --version-id",
			wantCode:  shared.DiagnosticRequiredInputMissing,
			wantParam: "--app",
		},
		{
			name:      "multiple locales",
			opts:      screenshotUploadCommandOptions{AppID: "123456789", Version: "1.2.3", Locale: "en-US,fr-FR"},
			want:      "--locale accepts exactly one locale",
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--locale",
		},
		{
			name:      "invalid locale",
			opts:      screenshotUploadCommandOptions{AppID: "123456789", Version: "1.2.3", Locale: "not a locale"},
			want:      "--locale",
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--locale",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			opts := test.opts
			opts.Path = localeDir
			opts.DeviceType = "IPHONE_65"
			clientCalled := false
			_, err := executeScreenshotUploadCommand(context.Background(), newAssetsClientTestDeps(func() (*asc.Client, error) {
				clientCalled = true
				return nil, errors.New("client must not be created")
			}), opts, screenshotUploadDependencies{})
			if err == nil {
				t.Fatal("expected usage error")
			}
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("error = %v, want usage error", err)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
			diag, ok := shared.DiagnosticFromError(err)
			if !ok || diag.Code != test.wantCode || diag.Parameter != test.wantParam {
				t.Fatalf("diagnostic = %+v (ok=%t), want (%q, %q)", diag, ok, test.wantCode, test.wantParam)
			}
			if clientCalled {
				t.Fatal("client was created before the usage error")
			}
		})
	}
}

func TestScreenshotUploadChecksTheAppOfASelectedLocalization(t *testing.T) {
	dir := t.TempDir()
	writeAssetsTestPNGWithSize(t, dir, "01-home.png", 1242, 2688)
	for _, test := range []struct {
		name, app string
		wantErr   bool
	}{
		{name: "its app", app: "100"},
		{name: "another app", app: "200", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/appStoreVersionLocalizations/loc-1":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`)
				case "GET /v1/appStoreVersions/version-1":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}}}`)
				case "GET /v1/appStoreVersionLocalizations/loc-1/appScreenshotSets":
					if test.wantErr {
						t.Error("read the sets of a localization that belongs to another app")
					}
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
					http.Error(w, "unexpected request", http.StatusNotFound)
				}
			}))
			deps := newAssetsClientTestDeps(func() (*asc.Client, error) { return client, nil })
			_, err := executeScreenshotUploadCommand(context.Background(), deps, screenshotUploadCommandOptions{
				VersionLocalizationID: "loc-1", AppID: test.app, Path: dir, DeviceType: "IPHONE_65", DryRun: true,
			}, screenshotUploadDependencies{})
			if (err != nil) != test.wantErr {
				t.Fatalf("error = %v, want error %t", err, test.wantErr)
			}
		})
	}
}
