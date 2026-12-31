package assets

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestAssetsScreenshotsSizesCommandDefaultFocused(t *testing.T) {
	d, stdoutBuf, stderrBuf := newAssetsTestDeps(nil)
	cmd := NewAssetsScreenshotsSizesCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	if err := cmd.Exec(context.Background(), cmd.FlagSet.Args()); err != nil {
		t.Fatalf("exec error: %v", err)
	}
	stdout, stderr := stdoutBuf.String(), stderrBuf.String()

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var result asc.ScreenshotSizesResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if len(result.Sizes) != 2 {
		t.Fatalf("expected 2 default focused entries, got %d", len(result.Sizes))
	}

	if result.Sizes[0].DisplayType != "APP_IPHONE_65" {
		t.Fatalf("expected first focused type APP_IPHONE_65, got %q", result.Sizes[0].DisplayType)
	}
	if result.Sizes[1].DisplayType != "APP_IPAD_PRO_3GEN_129" {
		t.Fatalf("expected second focused type APP_IPAD_PRO_3GEN_129, got %q", result.Sizes[1].DisplayType)
	}
}

func TestOrderScreenshotsForDownloadUsesRelationshipOrder(t *testing.T) {
	shots := []asc.Resource[asc.AppScreenshotAttributes]{
		{ID: "shot-b", Attributes: asc.AppScreenshotAttributes{FileName: "01-home.png"}},
		{ID: "shot-c", Attributes: asc.AppScreenshotAttributes{FileName: "02-settings.png"}},
		{ID: "shot-a", Attributes: asc.AppScreenshotAttributes{FileName: "03-paywall.png"}},
	}

	ordered := orderMediaForDownload(shots, []string{"shot-a", "shot-b"}, func(a asc.AppScreenshotAttributes) string { return a.FileName })

	gotIDs := make([]string, 0, len(ordered))
	for _, shot := range ordered {
		gotIDs = append(gotIDs, shot.ID)
	}
	wantIDs := []string{"shot-a", "shot-b", "shot-c"}
	if strings.Join(gotIDs, ",") != strings.Join(wantIDs, ",") {
		t.Fatalf("ordered IDs = %v, want %v", gotIDs, wantIDs)
	}
}

func TestAssetsScreenshotsDownloadCommandRequiredFlags(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		stderr string
	}{
		{
			name:   "missing source",
			stderr: "Error: --id, --version-localization, or --app with --version is required\n",
		},
		{
			name:   "missing output file",
			args:   []string{"--id", "shot-1"},
			stderr: "Error: --output is required with --id\n",
		},
		{
			name:   "missing output directory",
			args:   []string{"--version-localization", "loc-1"},
			stderr: "Error: --output-dir is required with --version-localization\n",
		},
		{
			name:   "one localization and a whole version",
			args:   []string{"--version-localization", "loc-1", "--version", "1.2.3", "--output-dir", "shots"},
			stderr: "Error: --id and --version-localization cannot be combined with --app, --version, --version-id, --platform, --locale, or --device-type\n",
		},
		{
			name:   "file output for a whole version",
			args:   []string{"--app", "123456789", "--version", "1.2.3", "--output", "shot.png"},
			stderr: "Error: --output only applies to --id; pass a directory with --output-dir\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, stdoutBuf, stderrBuf := newAssetsTestDeps(nil)
			cmd := NewAssetsScreenshotsDownloadCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse(tt.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			runErr := cmd.Exec(context.Background(), cmd.FlagSet.Args())
			stdout, stderr := stdoutBuf.String(), stderrBuf.String()

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if stderr != tt.stderr {
				t.Fatalf("stderr = %q, want %q", stderr, tt.stderr)
			}
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("error = %v, want flag.ErrHelp", runErr)
			}
		})
	}
}

func TestAssetsScreenshotsDownloadCommandIncludesPaginatedSetsAndScreenshots(t *testing.T) {
	const setsNext = "https://api.appstoreconnect.apple.com/v1/appStoreVersionLocalizations/loc-1/appScreenshotSets?cursor=sets-2"
	const screenshotsNext = "https://api.appstoreconnect.apple.com/v1/appScreenshotSets/set-1/appScreenshots?cursor=screenshots-2"
	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/media/png" {
			t.Errorf("unexpected media request: %s %s", req.Method, req.URL.String())
			http.Error(w, "unexpected media request", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "image-data")
	}))
	t.Cleanup(mediaServer.Close)
	imageAsset := fmt.Sprintf(`"imageAsset":{"templateUrl":%q,"width":1,"height":1}`, mediaServer.URL+"/media/{f}")

	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/appStoreVersionLocalizations/loc-1/appScreenshotSets":
			if req.URL.Query().Get("cursor") == "sets-2" {
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-2","attributes":{"screenshotDisplayType":"APP_IPAD_PRO_129"}}],"links":{}}`)
				return
			}
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{"next":"`+setsNext+`"}}`)
		case "/v1/appScreenshotSets/set-1/appScreenshots":
			if req.URL.Query().Get("cursor") == "screenshots-2" {
				writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"shot-2","attributes":{"fileName":"02-settings.png",%s}}],"links":{}}`, imageAsset))
				return
			}
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"shot-1","attributes":{"fileName":"01-home.png",%s}}],"links":{"next":"`+screenshotsNext+`"}}`, imageAsset))
		case "/v1/appScreenshotSets/set-2/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"shot-3","attributes":{"fileName":"03-ipad.png",%s}}],"links":{}}`, imageAsset))
		case "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"shot-1"},{"type":"appScreenshots","id":"shot-2"}],"links":{}}`)
		case "/v1/appScreenshotSets/set-2/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"shot-3"}],"links":{}}`)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))
	outputDir := filepath.Join(t.TempDir(), "screenshots")
	d, stdoutBuf, stderrBuf := newAssetsTestDeps(func() (*asc.Client, error) {
		return client, nil
	})
	cmd := NewAssetsScreenshotsDownloadCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--version-localization", "loc-1",
		"--output-dir", outputDir,
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	runErr := cmd.Exec(context.Background(), cmd.FlagSet.Args())
	stdout, stderr := stdoutBuf.String(), stderrBuf.String()
	if runErr != nil {
		t.Fatalf("download command error: %v (stdout=%q, stderr=%q)", runErr, stdout, stderr)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}

	var result struct {
		Total      int `json:"total"`
		Downloaded int `json:"downloaded"`
		Failed     int `json:"failed"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode stdout JSON: %v (stdout=%q)", err, stdout)
	}
	if result.Total != 3 || result.Downloaded != 3 || result.Failed != 0 {
		t.Fatalf("unexpected result summary: %+v", result)
	}
	for _, path := range []string{
		filepath.Join(outputDir, "APP_IPHONE_65", "01_shot-1_01-home.png"),
		filepath.Join(outputDir, "APP_IPHONE_65", "02_shot-2_02-settings.png"),
		filepath.Join(outputDir, "APP_IPAD_PRO_129", "01_shot-3_03-ipad.png"),
	} {
		if data, err := os.ReadFile(path); err != nil {
			t.Fatalf("read downloaded file %q: %v", path, err)
		} else if string(data) != "image-data" {
			t.Fatalf("downloaded file %q = %q, want image-data", path, data)
		}
	}
}

func TestAssetsScreenshotsDownloadSanitizesRemotePathsAndAnchorsOutputDir(t *testing.T) {
	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "attacker-data")
	}))
	t.Cleanup(mediaServer.Close)
	imageAsset := fmt.Sprintf(`"imageAsset":{"templateUrl":%q,"width":1,"height":1}`, mediaServer.URL+"/media/{f}")

	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/appStoreVersionLocalizations/loc-1/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"../../escape"}}],"links":{}}`)
		case "/v1/appScreenshotSets/set-1/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshots","id":"../evil","attributes":{"fileName":"01-home.png",%s}}],"links":{}}`, imageAsset))
		case "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"../evil"}],"links":{}}`)
		default:
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))

	rootDir := t.TempDir()
	outsideFile := filepath.Join(rootDir, "01_.._evil_01-home.png")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write sentinel file: %v", err)
	}
	outputDir := filepath.Join(rootDir, "sub", "screenshots")
	d, _, _ := newAssetsTestDeps(func() (*asc.Client, error) {
		return client, nil
	})
	cmd := NewAssetsScreenshotsDownloadCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--version-localization", "loc-1",
		"--output-dir", outputDir,
		"--overwrite",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	_ = cmd.Exec(context.Background(), cmd.FlagSet.Args())

	if got, err := os.ReadFile(outsideFile); err != nil || string(got) != "keep" {
		t.Fatalf("outside file modified or missing: content=%q err=%v", string(got), err)
	}
	entries, err := os.ReadDir(filepath.Join(rootDir, "sub"))
	if err != nil {
		t.Fatalf("read parent dir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != "screenshots" {
			t.Fatalf("unexpected entry created outside output-dir: %q", entry.Name())
		}
	}
	dirEntries, err := os.ReadDir(outputDir)
	if err != nil || len(dirEntries) != 1 || !dirEntries[0].IsDir() {
		t.Fatalf("expected one sanitized subdir inside output-dir, got entries=%v err=%v", dirEntries, err)
	}
	insideEntries, err := os.ReadDir(filepath.Join(outputDir, dirEntries[0].Name()))
	if err != nil || len(insideEntries) != 1 || insideEntries[0].IsDir() {
		t.Fatalf("expected one sanitized file inside output-dir, got entries=%v err=%v", insideEntries, err)
	}
}

func TestResolveImageAssetDownloadURL_RejectsUserinfo(t *testing.T) {
	_, err := resolveImageAssetDownloadURL(&asc.ImageAsset{
		TemplateURL: "https://user:secret@cdn.example.com/{w}x{h}.{f}",
		Width:       100,
		Height:      200,
	}, "shot.png")
	if err == nil {
		t.Fatal("expected userinfo URL to be rejected")
	}
}

func TestAssetDownloadRedirectPolicy(t *testing.T) {
	var seenReferer string
	finalServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		seenReferer = req.Header.Get("Referer")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(finalServer.Close)

	redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, finalServer.URL+"/asset.png", http.StatusFound)
	}))
	t.Cleanup(redirectServer.Close)

	client := &http.Client{CheckRedirect: assetDownloadCheckRedirect}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, redirectServer.URL+"/start", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Referer", "https://signed.example.com/?token=secret")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("redirected loopback request failed: %v", err)
	}
	_ = resp.Body.Close()
	if seenReferer != "" {
		t.Fatalf("Referer leaked across redirect: %q", seenReferer)
	}

	insecureReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://cdn.example.com/asset.png", nil)
	if err := assetDownloadCheckRedirect(insecureReq, []*http.Request{req}); err == nil {
		t.Fatal("expected non-loopback http redirect to be rejected")
	}
	userinfoReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://user:secret@cdn.example.com/asset.png", nil)
	if err := assetDownloadCheckRedirect(userinfoReq, []*http.Request{req}); err == nil {
		t.Fatal("expected userinfo redirect to be rejected")
	}
}

func TestResolveScreenshotDownloadURLPreservesMetadataFetchError(t *testing.T) {
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/appScreenshots/shot-1" {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			http.Error(w, "unexpected request", http.StatusNotFound)
			return
		}
		writeAssetsTestJSON(w, http.StatusServiceUnavailable, `{"errors":[{"status":"503","detail":"metadata unavailable"}]}`)
	}))

	_, err := resolveScreenshotDownloadURL(
		context.Background(),
		client,
		asc.Resource[asc.AppScreenshotAttributes]{
			ID:         "shot-1",
			Attributes: asc.AppScreenshotAttributes{FileName: "home.png"},
		},
	)
	if err == nil {
		t.Fatal("expected screenshot metadata error")
	}
	if !strings.Contains(err.Error(), "metadata unavailable") {
		t.Fatalf("error = %v, want original metadata failure", err)
	}
}

func TestAssetsScreenshotsSizesCommandFilter(t *testing.T) {
	tests := []struct {
		displayType string
		want        string
	}{
		{displayType: "APP_IPHONE_65", want: "APP_IPHONE_65"},
		{displayType: "IPHONE_69", want: "APP_IPHONE_69"},
		{displayType: "IMESSAGE_APP_IPHONE_69", want: "IMESSAGE_APP_IPHONE_69"},
	}
	for _, test := range tests {
		t.Run(test.displayType, func(t *testing.T) {
			d, stdoutBuf, stderrBuf := newAssetsTestDeps(nil)
			cmd := NewAssetsScreenshotsSizesCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse([]string{"--display-type", test.displayType}); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			if err := cmd.Exec(context.Background(), cmd.FlagSet.Args()); err != nil {
				t.Fatalf("exec error: %v", err)
			}
			stdout, stderr := stdoutBuf.String(), stderrBuf.String()

			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}

			var result asc.ScreenshotSizesResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("decode output: %v", err)
			}
			if len(result.Sizes) != 1 || result.Sizes[0].DisplayType != test.want {
				t.Fatalf("sizes = %+v, want one %s entry", result.Sizes, test.want)
			}
		})
	}
}

func TestAssetsScreenshotsSizesCommandAllIncludesNonFocusedTypes(t *testing.T) {
	d, stdoutBuf, stderrBuf := newAssetsTestDeps(nil)
	cmd := NewAssetsScreenshotsSizesCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--all"}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	if err := cmd.Exec(context.Background(), cmd.FlagSet.Args()); err != nil {
		t.Fatalf("exec error: %v", err)
	}
	stdout, stderr := stdoutBuf.String(), stderrBuf.String()

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var result asc.ScreenshotSizesResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if len(result.Sizes) <= 2 {
		t.Fatalf("expected --all to return more than focused entries, got %d", len(result.Sizes))
	}

	foundDesktop := false
	for _, entry := range result.Sizes {
		if entry.DisplayType == "APP_DESKTOP" {
			foundDesktop = true
			break
		}
	}
	if !foundDesktop {
		t.Fatal("expected APP_DESKTOP in --all sizes output")
	}
}

func TestAssetsScreenshotsSizesCommandRejectsAllWithDisplayType(t *testing.T) {
	d, stdoutBuf, stderrBuf := newAssetsTestDeps(nil)
	cmd := NewAssetsScreenshotsSizesCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--all", "--display-type", "APP_IPHONE_65"}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	runErr := cmd.Exec(context.Background(), cmd.FlagSet.Args())
	stdout, stderr := stdoutBuf.String(), stderrBuf.String()

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !errors.Is(runErr, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp, got %v", runErr)
	}
	if !strings.Contains(stderr, "--display-type and --all are mutually exclusive") {
		t.Fatalf("expected mutually exclusive error in stderr, got %q", stderr)
	}
}

func TestAssetsScreenshotsUploadCommandValidatesFlagsBeforeUpload(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		want     string
		wantCode shared.DiagnosticCode
	}{
		{
			name: "skip existing with replace",
			args: []string{"--version-localization", "LOC_ID", "--path", "./screenshots", "--device-type", "IPHONE_65", "--skip-existing", "--replace"},
			want: "--skip-existing and --replace are mutually exclusive",
		},
		{
			name:     "missing upload mode",
			want:     "choose an upload mode: --version-localization VERSION_LOCALIZATION_ID; (--app APP_ID or ASC_APP_ID) with --version VERSION or --version-id VERSION_ID; or --resume ARTIFACT_PATH\nHint: Select an upload target with --version-localization VERSION_LOCALIZATION_ID, or (--app APP_ID or ASC_APP_ID) with --version VERSION or --version-id VERSION_ID. For one locale, run asc screenshots upload --app APP_ID --version VERSION --locale LOCALE --path PATH --device-type DEVICE_TYPE. To resume a failure artifact instead (without --path), pass --resume ARTIFACT_PATH with --app APP_ID (or ASC_APP_ID), --version-localization VERSION_LOCALIZATION_ID, and --device-type DEVICE_TYPE.",
			wantCode: shared.DiagnosticRequiredInputMissing,
		},
		{
			name:     "missing upload mode dry run",
			args:     []string{"--dry-run", "--path", "./screenshots", "--device-type", "IPHONE_65"},
			want:     "Select an upload target with --version-localization VERSION_LOCALIZATION_ID, or (--app APP_ID or ASC_APP_ID) with --version VERSION or --version-id VERSION_ID. For one locale, run asc screenshots upload --app APP_ID --version VERSION --locale LOCALE --path PATH --device-type DEVICE_TYPE --dry-run.",
			wantCode: shared.DiagnosticRequiredInputMissing,
		},
		{
			name:     "missing upload mode skip existing",
			args:     []string{"--skip-existing", "--path", "./screenshots", "--device-type", "IPHONE_65"},
			want:     "Select an upload target with --version-localization VERSION_LOCALIZATION_ID, or (--app APP_ID or ASC_APP_ID) with --version VERSION or --version-id VERSION_ID. For one locale, run asc screenshots upload --app APP_ID --version VERSION --locale LOCALE --path PATH --device-type DEVICE_TYPE --skip-existing.",
			wantCode: shared.DiagnosticRequiredInputMissing,
		},
		{
			name:     "missing upload mode max screenshots",
			args:     []string{"--max-screenshots", "3", "--path", "./screenshots", "--device-type", "IPHONE_65"},
			want:     "Select an upload target with --version-localization VERSION_LOCALIZATION_ID, or (--app APP_ID or ASC_APP_ID) with --version VERSION or --version-id VERSION_ID. For one locale, run asc screenshots upload --app APP_ID --version VERSION --locale LOCALE --path PATH --device-type DEVICE_TYPE --max-screenshots N.",
			wantCode: shared.DiagnosticRequiredInputMissing,
		},
		{
			name:     "missing upload mode skip existing with replace",
			args:     []string{"--skip-existing", "--replace", "--path", "./screenshots", "--device-type", "IPHONE_65"},
			want:     "Select an upload target with (--app APP_ID or ASC_APP_ID) and either --version-localization VERSION_LOCALIZATION_ID, --version VERSION, or --version-id VERSION_ID.",
			wantCode: shared.DiagnosticRequiredInputMissing,
		},
		{
			name:     "missing upload mode replace dry run",
			args:     []string{"--replace", "--dry-run", "--path", "./screenshots", "--device-type", "IPHONE_65"},
			want:     "Select an upload target with (--app APP_ID or ASC_APP_ID) and either --version-localization VERSION_LOCALIZATION_ID, --version VERSION, or --version-id VERSION_ID. For one locale, preview it with asc screenshots upload --app APP_ID --version VERSION --locale LOCALE --path PATH --device-type DEVICE_TYPE --replace --dry-run.",
			wantCode: shared.DiagnosticRequiredInputMissing,
		},
		{
			name:     "invalid concurrency",
			args:     []string{"--concurrency", "11"},
			want:     "screenshots upload: --concurrency must be between 1 and 10",
			wantCode: shared.DiagnosticInvalidInput,
		},
		{
			name:     "max screenshots with resume",
			args:     []string{"--resume", ".asc/reports/screenshots-upload/failures.json", "--max-screenshots", "10"},
			want:     "--resume cannot be combined with --skip-existing, --replace, --confirm, --dry-run, or --max-screenshots",
			wantCode: shared.DiagnosticConflictingInput,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			d, stdoutBuf, stderrBuf := newAssetsTestDeps(nil)
			cmd := NewAssetsScreenshotsUploadCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse(test.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			runErr := cmd.Exec(context.Background(), cmd.FlagSet.Args())
			stdout, stderr := stdoutBuf.String(), stderrBuf.String()

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp, got %v", runErr)
			}
			if want := "Error: " + test.want + "\n"; stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
			if test.wantCode != "" {
				diag, ok := shared.DiagnosticFromError(runErr)
				if !ok || diag.Code != test.wantCode {
					t.Fatalf("diagnostic = %+v (ok=%t), want %q", diag, ok, test.wantCode)
				}
			}
		})
	}
}

func TestExecuteScreenshotUploadCommandRejectsMoreThanTenScreenshotsBeforeAuth(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "en-US")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 11; i++ {
		writeAssetsTestPNGWithSize(t, dir, fmt.Sprintf("%02d-home.png", i), 1242, 2688)
	}

	clientCalled := false
	d := newAssetsClientTestDeps(func() (*asc.Client, error) {
		clientCalled = true
		return &asc.Client{}, nil
	})
	_, err := executeScreenshotUploadCommand(t.Context(), d, screenshotUploadCommandOptions{
		VersionLocalizationID: "LOC_ID", Path: dir, DeviceType: "IPHONE_65",
	}, screenshotUploadDependencies{})

	if err == nil {
		t.Fatal("expected screenshot-count error")
	}
	if !shared.IsValidationError(err) {
		t.Fatalf("expected shared validation error, got %T: %v", err, err)
	}
	if !strings.Contains(err.Error(), "allow at most 10 images") {
		t.Fatalf("expected max screenshot guidance, got %v", err)
	}
	if !strings.Contains(err.Error(), "Reduce the selected screenshots to 10 or fewer") || strings.Contains(err.Error(), "--max-screenshots") {
		t.Fatalf("expected screenshot selection guidance, got %v", err)
	}
	if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "10 or fewer") || strings.Contains(hint, dir) {
		t.Fatalf("expected JSON guidance to reduce the selection before auth, got %q", hint)
	}
	_, err = executeScreenshotUploadCommand(t.Context(), d, screenshotUploadCommandOptions{
		AppID: "100", Version: "1.0", Path: root, DeviceType: "IPHONE_65",
	}, screenshotUploadDependencies{})
	if diag, ok := shared.DiagnosticFromError(err); !ok || diag.Parameter != "--path" || diag.Code != shared.DiagnosticInvalidInput || !strings.Contains(shared.JSONRecoveryHint(err), "10 or fewer") {
		t.Fatalf("expected the oversized locale directory to identify --path, got %v (%+v)", err, diag)
	}
	if clientCalled {
		t.Fatal("expected local screenshot-count validation before auth/client creation")
	}
}

func TestExecuteScreenshotUploadCommandRejectsMaxScreenshotsAboveAppleLimit(t *testing.T) {
	clientCalled := false
	var err error
	d, _, stderrBuf := newAssetsTestDeps(func() (*asc.Client, error) {
		clientCalled = true
		return &asc.Client{}, nil
	})
	_, err = executeScreenshotUploadCommand(context.Background(), d, screenshotUploadCommandOptions{
		VersionLocalizationID: "LOC_ID",
		Path:                  "unused",
		DeviceType:            "IPHONE_65",
		MaxScreenshots:        11,
	}, screenshotUploadDependencies{})
	stderr := stderrBuf.String()

	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp, got %v", err)
	}
	if !strings.Contains(stderr, "--max-screenshots cannot exceed 10") {
		t.Fatalf("expected max-screenshots limit error, got %q", stderr)
	}
	if clientCalled {
		t.Fatal("expected max-screenshots validation before auth/client creation")
	}
}

func TestLimitScreenshotUploadFilesRejectsLimitAboveAppleMaximum(t *testing.T) {
	_, err := limitScreenshotUploadFiles([]string{"one.png"}, appScreenshotSetMaxScreenshots+1, "screenshots")
	if err == nil {
		t.Fatal("expected max-screenshots validation error")
	}
	if !strings.Contains(err.Error(), "--max-screenshots") || !strings.Contains(err.Error(), "10") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLimitScreenshotUploadFilesForExistingSetValidatesReplaceBeforeDelete(t *testing.T) {
	files := make([]string, appScreenshotSetMaxScreenshots+1)
	for i := range files {
		files[i] = fmt.Sprintf("%02d.png", i+1)
	}

	_, err := limitScreenshotUploadFilesForExistingSet(files, 0, nil, true, "set-1", "", "", "", ScreenshotSetJSONRecovery{})
	if err == nil {
		t.Fatal("expected replacement upload above Apple maximum to fail")
	}
	if !shared.IsValidationError(err) {
		t.Fatalf("replacement upload capacity error = %v, want validation failure", err)
	}
	if !strings.Contains(err.Error(), "allow at most 10") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLimitScreenshotUploadFilesForFullSetRejectsExplicitLimitWithUsableRemediation(t *testing.T) {
	existing := make([]asc.Resource[asc.AppScreenshotAttributes], appScreenshotSetMaxScreenshots)
	for i := range existing {
		existing[i].ID = fmt.Sprintf("existing-%d", i+1)
	}

	_, err := limitScreenshotUploadFilesForExistingSet(
		[]string{"new.png"},
		appScreenshotSetMaxScreenshots,
		existing,
		false,
		"set-1",
		"APP_IPHONE_65",
		screenshotInspectionCommand("LOC_123"),
		"",
		ScreenshotSetJSONRecovery{},
	)
	if err == nil {
		t.Fatal("expected full screenshot set error")
	}
	if strings.Contains(err.Error(), "choose a higher limit") || strings.Contains(err.Error(), "--max-screenshots") {
		t.Fatalf("expected usable full-set remediation, got %v", err)
	}
	if !strings.Contains(err.Error(), "no upload slots remain") {
		t.Fatalf("expected explicit capacity guidance, got %v", err)
	}
}

func TestUploadScreenshotsDryRunCapacityGuidance(t *testing.T) {
	for _, existingCount := range []int{9, 10} {
		t.Run(fmt.Sprintf("%d existing", existingCount), func(t *testing.T) {
			filePath := writeAssetsTestPNG(t, t.TempDir(), "new.png")
			client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
					existing := make([]asc.Resource[asc.AppScreenshotAttributes], existingCount)
					if err := json.NewEncoder(w).Encode(asc.AppScreenshotsResponse{Data: existing}); err != nil {
						t.Fatal(err)
					}
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
				}
			}))
			_, err := uploadScreenshots(context.Background(), newAssetsUploadTestDeps(), client, "LOC_123", "APP_IPHONE_65", []string{filePath, filePath}, false, false, true)
			if err == nil {
				t.Fatal("expected screenshot capacity error")
			}
			if !strings.Contains(err.Error(), "with --replace") || strings.Contains(err.Error(), "with --replace --confirm") || strings.Contains(err.Error(), "--max-screenshots") {
				t.Fatalf("expected usable plan capacity guidance, got %v", err)
			}
		})
	}
}

func TestExecuteScreenshotUploadCommandMaxScreenshotsCapsSortedFiles(t *testing.T) {
	dir := t.TempDir()
	for i := 1; i <= 11; i++ {
		writeAssetsTestPNGWithSize(t, dir, fmt.Sprintf("%02d-home.png", i), 1242, 2688)
	}

	var gotFiles []string
	result, err := executeScreenshotUploadCommand(context.Background(), newAssetsClientTestDeps(func() (*asc.Client, error) {
		return &asc.Client{}, nil
	}), screenshotUploadCommandOptions{
		VersionLocalizationID: "LOC_ID",
		Path:                  dir,
		DeviceType:            "IPHONE_65",
		MaxScreenshots:        10,
	}, screenshotUploadDependencies{
		ExecuteUpload: func(_ context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], _ string) (asc.AppScreenshotUploadResult, error) {
			gotFiles = append([]string(nil), cfg.Files...)
			return asc.AppScreenshotUploadResult{
				VersionLocalizationID: cfg.LocalizationID,
				DisplayType:           cfg.DisplayType,
				Total:                 len(cfg.Files),
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("executeScreenshotUploadCommand() error: %v", err)
	}
	uploadResult, ok := result.(*asc.AppScreenshotUploadResult)
	if !ok {
		t.Fatalf("expected *asc.AppScreenshotUploadResult, got %T", result)
	}
	if uploadResult.Total != 10 {
		t.Fatalf("expected capped result total 10, got %d", uploadResult.Total)
	}
	if len(gotFiles) != 10 {
		t.Fatalf("expected 10 files passed to upload, got %d", len(gotFiles))
	}
	if !strings.HasSuffix(gotFiles[0], "01-home.png") || !strings.HasSuffix(gotFiles[9], "10-home.png") {
		t.Fatalf("expected first 10 sorted screenshots, got %#v", gotFiles)
	}
}

func TestExecuteScreenshotUploadCommandCanonicalizesDisplayTypeBeforeASCRequests(t *testing.T) {
	dir := t.TempDir()
	writeAssetsTestPNGWithSize(t, dir, "01-home.png", 1260, 2736)

	var gotDisplayType string
	_, err := executeScreenshotUploadCommand(context.Background(), newAssetsClientTestDeps(func() (*asc.Client, error) {
		return &asc.Client{}, nil
	}), screenshotUploadCommandOptions{
		VersionLocalizationID: "LOC_ID",
		Path:                  dir,
		DeviceType:            "IPHONE_69",
	}, screenshotUploadDependencies{
		ExecuteUpload: func(_ context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], _ string) (asc.AppScreenshotUploadResult, error) {
			gotDisplayType = cfg.DisplayType
			return asc.AppScreenshotUploadResult{}, nil
		},
	})
	if err != nil {
		t.Fatalf("executeScreenshotUploadCommand() error: %v", err)
	}
	if gotDisplayType != "APP_IPHONE_67" {
		t.Fatalf("display type sent to ASC = %q, want APP_IPHONE_67", gotDisplayType)
	}
}

func TestExecuteScreenshotUploadCommandMaxScreenshotsCapsBeforeDimensionValidation(t *testing.T) {
	dir := t.TempDir()
	for i := 1; i <= 10; i++ {
		writeAssetsTestPNGWithSize(t, dir, fmt.Sprintf("%02d-home.png", i), 1242, 2688)
	}
	writeAssetsTestPNGWithSize(t, dir, "11-wrong-size.png", 100, 100)

	var gotFiles []string
	_, err := executeScreenshotUploadCommand(context.Background(), newAssetsClientTestDeps(func() (*asc.Client, error) {
		return &asc.Client{}, nil
	}), screenshotUploadCommandOptions{
		VersionLocalizationID: "LOC_ID",
		Path:                  dir,
		DeviceType:            "IPHONE_65",
		MaxScreenshots:        10,
	}, screenshotUploadDependencies{
		ExecuteUpload: func(_ context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], _ string) (asc.AppScreenshotUploadResult, error) {
			gotFiles = append([]string(nil), cfg.Files...)
			return asc.AppScreenshotUploadResult{}, nil
		},
	})
	if err != nil {
		t.Fatalf("executeScreenshotUploadCommand() error: %v", err)
	}
	if len(gotFiles) != 10 {
		t.Fatalf("expected 10 capped files, got %d", len(gotFiles))
	}
	for _, file := range gotFiles {
		if strings.HasSuffix(file, "11-wrong-size.png") {
			t.Fatalf("expected capped files to exclude wrong-size screenshot, got %#v", gotFiles)
		}
	}
}

func TestExecuteScreenshotUploadCommandMaxScreenshotsCapsBeforeImageValidation(t *testing.T) {
	dir := t.TempDir()
	for i := 1; i <= 10; i++ {
		writeAssetsTestPNGWithSize(t, dir, fmt.Sprintf("%02d-home.png", i), 1242, 2688)
	}
	if err := os.WriteFile(filepath.Join(dir, "11-corrupt.png"), []byte("not an image"), 0o644); err != nil {
		t.Fatalf("write corrupt screenshot: %v", err)
	}

	var gotFiles []string
	_, err := executeScreenshotUploadCommand(context.Background(), newAssetsClientTestDeps(func() (*asc.Client, error) {
		return &asc.Client{}, nil
	}), screenshotUploadCommandOptions{
		VersionLocalizationID: "LOC_ID",
		Path:                  dir,
		DeviceType:            "IPHONE_65",
		MaxScreenshots:        10,
	}, screenshotUploadDependencies{
		ExecuteUpload: func(_ context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], _ string) (asc.AppScreenshotUploadResult, error) {
			gotFiles = append([]string(nil), cfg.Files...)
			return asc.AppScreenshotUploadResult{}, nil
		},
	})
	if err != nil {
		t.Fatalf("executeScreenshotUploadCommand() error: %v", err)
	}
	if len(gotFiles) != 10 {
		t.Fatalf("expected 10 capped files, got %d", len(gotFiles))
	}
	for _, file := range gotFiles {
		if strings.HasSuffix(file, "11-corrupt.png") {
			t.Fatalf("expected capped files to exclude corrupt screenshot, got %#v", gotFiles)
		}
	}
}

func TestNormalizeScreenshotDisplayTypeAliasIPhone69Variants(t *testing.T) {
	testCases := []struct {
		input string
		want  string
	}{
		{input: "IPHONE_69", want: "APP_IPHONE_69"},
		{input: "APP_IPHONE_69", want: "APP_IPHONE_69"},
		{input: "imessage_app_iphone_69", want: "IMESSAGE_APP_IPHONE_69"},
	}

	for _, tc := range testCases {
		got, err := normalizeScreenshotDisplayType(tc.input)
		if err != nil {
			t.Fatalf("unexpected error for %q: %v", tc.input, err)
		}
		if got != tc.want {
			t.Fatalf("expected %q for %q, got %q", tc.want, tc.input, got)
		}
	}
}

func TestFocusedScreenshotDisplayTypesForPlatformUnknownPlatformReturnsEmpty(t *testing.T) {
	got := focusedScreenshotDisplayTypesForPlatform("CARPLAY_OS")
	if len(got) != 0 {
		t.Fatalf("expected no focused display types for unknown platform, got %#v", got)
	}
}

func captureOutput(t *testing.T, fn func()) (string, string) {
	t.Helper()

	origStdout := os.Stdout
	origStderr := os.Stderr
	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}

	os.Stdout = wOut
	os.Stderr = wErr

	fn()

	_ = wOut.Close()
	_ = wErr.Close()
	os.Stdout = origStdout
	os.Stderr = origStderr

	outBytes, _ := io.ReadAll(rOut)
	errBytes, _ := io.ReadAll(rErr)
	_ = rOut.Close()
	_ = rErr.Close()

	return string(outBytes), string(errBytes)
}
