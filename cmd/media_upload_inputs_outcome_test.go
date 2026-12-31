package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

// TestRunMediaUploadInputFailuresAreClassified covers local --path and
// --device-type failures of the media upload commands. They fail before any
// client is created, keep their message and exit code, and must be reported
// as expected negatives instead of internal errors.
func TestRunMediaUploadInputFailuresAreClassified(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.png")
	junk := filepath.Join(dir, "junk.png")
	if err := os.WriteFile(junk, []byte("junk\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error: %v", junk, err)
	}
	webp, heic := filepath.Join(dir, "webp.png"), filepath.Join(dir, "heic.png")
	for path, data := range map[string]string{webp: "RIFF\x00\x00\x00\x00WEBPVP8 ", heic: "\x00\x00\x00\x18ftypheic\x00\x00\x00\x00"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatalf("WriteFile(%q) error: %v", path, err)
		}
	}
	localized := t.TempDir()
	localizedWebP := filepath.Join(localized, "en-US", "webp.png")
	if err := os.Mkdir(filepath.Dir(localizedWebP), 0o700); err != nil {
		t.Fatalf("Mkdir(%q) error: %v", filepath.Dir(localizedWebP), err)
	}
	if err := os.WriteFile(localizedWebP, []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error: %v", localizedWebP, err)
	}
	emptyDir := filepath.Join(dir, "empty")
	if err := os.Mkdir(emptyDir, 0o700); err != nil {
		t.Fatalf("Mkdir(%q) error: %v", emptyDir, err)
	}
	_, lstatErr := os.Lstat(missing)
	if lstatErr == nil {
		t.Fatalf("os.Lstat(%q) unexpectedly succeeded", missing)
	}

	customScreenshots := func(path string, extra ...string) []string {
		return append([]string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "upload", "--localization-id", "LOC", "--path", path, "--device-type", "IPHONE_65"}, extra...)
	}
	customPreviews := func(path string) []string {
		return []string{"product-pages", "custom-pages", "localizations", "preview-sets", "upload", "--localization-id", "LOC", "--path", path, "--device-type", "IPHONE_65"}
	}
	treatmentScreenshots := func(path string) []string {
		return []string{"product-pages", "experiments", "treatments", "localizations", "screenshot-sets", "upload", "--localization-id", "LOC", "--path", path, "--device-type", "IPHONE_65"}
	}
	treatmentPreviews := func(path string) []string {
		return []string{"product-pages", "experiments", "treatments", "localizations", "preview-sets", "upload", "--localization-id", "LOC", "--path", path, "--device-type", "IPHONE_65"}
	}
	videoPreviews := func(path, deviceType string) []string {
		return []string{"video-previews", "upload", "--version-localization", "LOC", "--path", path, "--device-type", deviceType}
	}
	screenshots := func(path string) []string {
		return []string{"screenshots", "upload", "--version-localization", "LOC", "--path", path, "--device-type", "IPHONE_65"}
	}

	tests := []struct {
		name             string
		args             []string
		wantStderrPrefix string
		wantDiagnosis    shared.DiagnosticCode
		wantParameter    string
	}{
		{
			name:             "custom page screenshots missing path",
			args:             customScreenshots(missing),
			wantStderrPrefix: "Error: custom-pages localizations screenshot-sets upload: " + lstatErr.Error() + "\n",
			wantDiagnosis:    shared.DiagnosticFileNotFound,
			wantParameter:    "--path",
		},
		{
			name:             "custom page screenshots undecodable image",
			args:             customScreenshots(junk),
			wantStderrPrefix: "Error: custom-pages localizations screenshot-sets upload: \"" + junk + "\": decode image format: ",
			wantDiagnosis:    shared.DiagnosticFileInvalidFormat,
			wantParameter:    "--path",
		},
		{
			name:             "custom page screenshots empty directory",
			args:             customScreenshots(emptyDir),
			wantStderrPrefix: "Error: custom-pages localizations screenshot-sets upload: no files found in \"" + emptyDir + "\"\nHint: The directory is empty. Add PNG or JPEG screenshots or point --path at a screenshot.",
			wantDiagnosis:    shared.DiagnosticFileNotFound,
			wantParameter:    "--path",
		},
		{
			name:             "custom page screenshots unknown device type",
			args:             []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "upload", "--localization-id", "LOC", "--path", junk, "--device-type", "NOT_A_DEVICE"},
			wantStderrPrefix: "Error: custom-pages localizations screenshot-sets upload: ",
			wantDiagnosis:    shared.DiagnosticInvalidInput,
			wantParameter:    "--device-type",
		},
		{
			name:             "treatment screenshots missing path",
			args:             treatmentScreenshots(missing),
			wantStderrPrefix: "Error: experiments treatments localizations screenshot-sets upload: " + lstatErr.Error() + "\nHint: Check that --path exists",
			wantDiagnosis:    shared.DiagnosticFileNotFound,
			wantParameter:    "--path",
		},
		{
			name:             "custom page previews unsupported extension",
			args:             customPreviews(junk),
			wantStderrPrefix: "Error: custom-pages localizations preview-sets upload: unsupported preview file extension \".png\"; supported extensions are .mov, .m4v, and .mp4\n",
			wantDiagnosis:    shared.DiagnosticFileInvalidFormat,
			wantParameter:    "--path",
		},
		{
			name:             "custom page previews unknown device type",
			args:             []string{"product-pages", "custom-pages", "localizations", "preview-sets", "upload", "--localization-id", "LOC", "--path", junk, "--device-type", "NOT_A_DEVICE"},
			wantStderrPrefix: "Error: custom-pages localizations preview-sets upload: ",
			wantDiagnosis:    shared.DiagnosticInvalidInput,
			wantParameter:    "--device-type",
		},
		{
			name:             "treatment previews unsupported extension",
			args:             treatmentPreviews(junk),
			wantStderrPrefix: "Error: experiments treatments localizations preview-sets upload: unsupported preview file extension \".png\"; supported extensions are .mov, .m4v, and .mp4\n",
			wantDiagnosis:    shared.DiagnosticFileInvalidFormat,
			wantParameter:    "--path",
		},
		{
			name:             "video previews unsupported extension",
			args:             videoPreviews(junk, "IPHONE_65"),
			wantStderrPrefix: "Error: video-previews upload: unsupported preview file extension \".png\"; supported extensions are .mov, .m4v, and .mp4\n",
			wantDiagnosis:    shared.DiagnosticFileInvalidFormat,
			wantParameter:    "--path",
		},
		{
			name:             "video previews missing path",
			args:             videoPreviews(missing, "IPHONE_65"),
			wantStderrPrefix: "Error: video-previews upload: " + lstatErr.Error() + "\n",
			wantDiagnosis:    shared.DiagnosticFileNotFound,
			wantParameter:    "--path",
		},
		{
			name:             "video previews unknown device type",
			args:             videoPreviews(junk, "NOT_A_DEVICE"),
			wantStderrPrefix: "Error: video-previews upload: ",
			wantDiagnosis:    shared.DiagnosticInvalidInput,
			wantParameter:    "--device-type",
		},
		{
			name:             "screenshots undecodable image",
			args:             screenshots(junk),
			wantStderrPrefix: "Error: screenshots upload: \"" + junk + "\": decode image format: ",
			wantDiagnosis:    shared.DiagnosticFileInvalidFormat,
			wantParameter:    "--path",
		},
		{
			name:             "screenshots WebP data named .png",
			args:             screenshots(webp),
			wantStderrPrefix: fmt.Sprintf("Error: screenshots upload: %q", webp) + ": decode image format: image: unknown format; the file holds WEBP data, so export it again as PNG or JPEG\n",
			wantDiagnosis:    shared.DiagnosticFileInvalidFormat,
			wantParameter:    "--path",
		},
		{
			name:             "screenshots for every language with WebP data named .png",
			args:             []string{"screenshots", "upload", "--app", "123456789", "--version", "1.0", "--path", localized, "--device-type", "IPHONE_65"},
			wantStderrPrefix: fmt.Sprintf("Error: screenshots upload: locale en-US: %q", localizedWebP) + ": decode image format: image: unknown format; the file holds WEBP data, so export it again as PNG or JPEG\n",
			wantDiagnosis:    shared.DiagnosticFileInvalidFormat,
			wantParameter:    "--path",
		},
		{
			name:             "screenshots HEIC data named .png",
			args:             screenshots(heic),
			wantStderrPrefix: fmt.Sprintf("Error: screenshots upload: %q", heic) + ": decode image format: image: unknown format; the file holds HEIC data, so export it again as PNG or JPEG\n",
			wantDiagnosis:    shared.DiagnosticFileInvalidFormat,
			wantParameter:    "--path",
		},
		{
			name:             "screenshots missing path",
			args:             screenshots(missing),
			wantStderrPrefix: "Error: screenshots upload: " + lstatErr.Error() + "\n",
			wantDiagnosis:    shared.DiagnosticFileNotFound,
			wantParameter:    "--path",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			tempDir := t.TempDir()
			t.Setenv("HOME", filepath.Join(tempDir, "home"))
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
			t.Setenv("ASC_APP_ID", "")
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) {
				t.Fatal("unexpected client creation for a local input failure")
				return nil, nil
			}))

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			var code int
			stdout, stderr := captureCommandOutput(t, func() {
				code = Run(test.args, "5.15.0")
			})

			if code != ExitError {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, ExitError, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.HasPrefix(stderr, test.wantStderrPrefix) || strings.Count(stderr, "Error:") != 1 {
				t.Fatalf("stderr = %q, want one error line with prefix %q", stderr, test.wantStderrPrefix)
			}
			if gotContext.OutcomeKind != telemetry.OutcomeExpectedNegative ||
				gotContext.DiagnosticCode != string(test.wantDiagnosis) ||
				gotContext.FailureParameter != test.wantParameter {
				t.Fatalf("telemetry context = %+v, want outcome %q, diagnostic %q, parameter %q",
					gotContext, telemetry.OutcomeExpectedNegative, test.wantDiagnosis, test.wantParameter)
			}
		})
	}
}

func TestScreenshotUploadInputJSONHint(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	path := filepath.Join(t.TempDir(), "private.png")
	if err := os.WriteFile(path, []byte("invalid image"), 0o600); err != nil {
		t.Fatal(err)
	}
	unsupported, nested := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(unsupported, "private.html"), []byte("html"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(nested, "en-US"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		file, device, kind, advice string
	}{
		{filepath.Join(t.TempDir(), "private.png"), "IPHONE_65", "file_not_found", "exists"},
		{t.TempDir(), "IPHONE_65", "file_not_found", "empty"},
		{unsupported, "IPHONE_65", "file_not_found", "extension"},
		{nested, "IPHONE_65", "file_not_found", "subdirectories"},
		{path, "IPHONE_65", "file_invalid_format", "PNG or JPEG"},
		{writeCmdNotFoundTestPNG(t, t.TempDir(), "private.jpg"), "IPHONE_65", "file_invalid_format", "extension"},
		{writeCmdNotFoundTestPNG(t, t.TempDir(), "private.png"), "IPAD_PRO_3GEN_129", "invalid_input", "asc screenshots sizes"},
	} {
		stdout, stderr := captureCommandOutput(t, func() {
			code := Run([]string{"--error-format=json", "screenshots", "upload", "--version-localization", "LOC", "--path", tc.file, "--device-type", tc.device}, "test")
			if code != ExitError {
				t.Errorf("exit = %d, want %d", code, ExitError)
			}
		})
		var envelope struct {
			Error jsonError `json:"error"`
		}
		if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
			t.Fatal(err)
		}
		hint := envelope.Error.Hint
		if stdout != "" || envelope.Error.Type != tc.kind || !strings.Contains(hint, tc.advice) || !strings.Contains(hint, "--path") || !strings.Contains(hint, "asc screenshots validate") || strings.Contains(stderr, "private.") || strings.Contains(stderr, tc.file) {
			t.Fatalf("want %q, stdout = %q, stderr = %q", tc.advice, stdout, stderr)
		}
		if tc.kind == "file_not_found" {
			_, text := captureCommandOutput(t, func() {
				Run([]string{"screenshots", "upload", "--version-localization", "LOC", "--path", tc.file, "--device-type", tc.device}, "test")
			})
			if !strings.Contains(text, "\nHint: "+hint) {
				t.Fatalf("text stderr = %q, want the hint %q", text, hint)
			}
		}
	}
}

func TestRunScreenshotUploadCapacityRefusalsAreExpected(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_UPLOAD_LOCK", "0")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	file := writeOutcomeReviewScreenshotPNG(t)
	dir := filepath.Dir(file)
	var second bytes.Buffer
	if err := png.Encode(&second, image.NewGray(image.Rect(0, 0, 1320, 2868))); err != nil {
		t.Fatalf("encode second screenshot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "second.png"), second.Bytes(), 0o600); err != nil {
		t.Fatalf("write second screenshot: %v", err)
	}

	tests := []struct {
		name      string
		existing  int
		extra     []string
		message   string
		code      shared.DiagnosticCode
		parameter string
	}{
		{name: "full set", existing: 10, message: "already has 10 screenshot(s), so no upload slots remain", code: shared.DiagnosticResourceConflict},
		{name: "append exceeds set capacity", existing: 9, message: "uploading 2 more would exceed App Store screenshot set limit 10", code: shared.DiagnosticResourceConflict},
		{name: "explicit limit is already met", existing: 9, extra: []string{"--max-screenshots", "9"}, message: "--max-screenshots 9 leaves no upload slots", code: shared.DiagnosticInvalidInput, parameter: "--max-screenshots"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			existing := make([]asc.Resource[asc.AppScreenshotAttributes], test.existing)
			for i := range existing {
				existing[i].ID = fmt.Sprintf("old-%d", i+1)
				existing[i].Type = asc.ResourceTypeAppScreenshots
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC/appScreenshotSets":
					fmt.Fprint(w, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_67"}}]}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
					if err := json.NewEncoder(w).Encode(asc.AppScreenshotsResponse{Data: existing}); err != nil {
						t.Errorf("encode screenshot list: %v", err)
					}
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
					http.Error(w, "unexpected request", http.StatusBadRequest)
				}
			}))
			defer server.Close()
			useOutcomeTestClient(t, server.URL)
			gotExit, gotContext := captureOutcomeTelemetry(t)

			args := []string{"screenshots", "upload", "--version-localization", "LOC", "--path", dir, "--device-type", "IPHONE_67"}
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(append(args, test.extra...), "7.8.0"); code != ExitError {
					t.Fatalf("exit code = %d, want %d", code, ExitError)
				}
			})
			if stdout != "" || !strings.Contains(stderr, test.message) {
				t.Fatalf("stdout = %q, stderr = %q, want only capacity error %q", stdout, stderr, test.message)
			}
			assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, test.code, test.parameter)
			if gotContext.FailureStage != telemetry.FailureStageValidation {
				t.Fatalf("failure stage = %q, want %q", gotContext.FailureStage, telemetry.FailureStageValidation)
			}
		})
	}
}
