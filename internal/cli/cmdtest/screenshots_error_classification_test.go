package cmdtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestScreenshotsErrorsCarryDiagnostics(t *testing.T) {
	tests := []struct {
		name          string
		args          []string
		responses     func(t *testing.T) ([]string, roundTripFunc)
		wantMessage   string
		wantExit      int
		wantCode      shared.DiagnosticCode
		wantParameter string
		wantJSONHint  string
	}{
		{
			name:          "unsupported device type",
			args:          []string{"screenshots", "upload", "--version-localization", "LOC_123", "--path", "./shots", "--device-type", "BOGUS"},
			wantMessage:   `Error: unsupported screenshot display type "APP_BOGUS"`,
			wantExit:      rootcmd.ExitUsage,
			wantCode:      shared.DiagnosticInvalidInput,
			wantParameter: "--device-type",
		},
		{
			name:          "device type family names its display types",
			args:          []string{"screenshots", "validate", "--path", "./shots", "--device-type", "iphone"},
			wantMessage:   `unsupported screenshot display type "APP_IPHONE"; use one of APP_IPHONE_35, APP_IPHONE_40, APP_IPHONE_47, APP_IPHONE_55, APP_IPHONE_58, APP_IPHONE_61, APP_IPHONE_65, APP_IPHONE_67, APP_IPHONE_69, APP_IPHONE_DUO`,
			wantExit:      rootcmd.ExitUsage,
			wantCode:      shared.DiagnosticInvalidInput,
			wantParameter: "--device-type",
		},
		{
			name:          "device type with screen size names the display type",
			args:          []string{"screenshots", "upload", "--version-localization", "LOC_123", "--path", "./shots", "--device-type", "iphone-6.9"},
			wantMessage:   `unsupported screenshot display type "APP_IPHONE-6.9"; use APP_IPHONE_69`,
			wantExit:      rootcmd.ExitUsage,
			wantCode:      shared.DiagnosticInvalidInput,
			wantParameter: "--device-type",
		},
		{
			name:          "iPad size names its one current display type",
			args:          []string{"screenshots", "upload", "--version-localization", "LOC_123", "--path", "./shots", "--device-type", "IPAD_13"},
			wantMessage:   `unsupported screenshot display type "APP_IPAD_13"; use APP_IPAD_PRO_3GEN_129`,
			wantExit:      rootcmd.ExitUsage,
			wantCode:      shared.DiagnosticInvalidInput,
			wantParameter: "--device-type",
		},
		{
			name:          "concurrency out of range",
			args:          []string{"screenshots", "upload", "--version-localization", "LOC_123", "--path", "./shots", "--device-type", "IPHONE_65", "--concurrency", "0"},
			wantMessage:   "Error: screenshots upload: --concurrency must be between 1 and",
			wantExit:      rootcmd.ExitUsage,
			wantCode:      shared.DiagnosticInvalidInput,
			wantParameter: "--concurrency",
		},
		{
			name:          "resume without device type",
			args:          []string{"screenshots", "upload", "--resume", "./failures.json", "--app", "123456789", "--version-localization", "LOC_123"},
			wantMessage:   "Error: --resume requires independently selected --version-localization and --device-type",
			wantExit:      rootcmd.ExitUsage,
			wantCode:      shared.DiagnosticRequiredInputMissing,
			wantParameter: "--device-type",
		},
		{
			name:          "replace with bundle ID app",
			args:          []string{"screenshots", "upload", "--app", "com.example.app", "--version-localization", "LOC_123", "--path", "./shots", "--device-type", "IPHONE_65", "--replace", "--confirm", "--output", "json"},
			wantMessage:   "--replace requires a canonical numeric app ID",
			wantExit:      rootcmd.ExitUsage,
			wantCode:      shared.DiagnosticInvalidInput,
			wantParameter: "--app",
		},
		{
			name: "list locale not on version",
			args: []string{"screenshots", "list", "--version-id", "version-1", "--locale", "de-DE"},
			responses: func(t *testing.T) ([]string, roundTripFunc) {
				return nil, func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations" {
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-en","attributes":{"locale":"en-US"}}],"links":{}}`)
					}
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					return screenshotsUploadJSONResponse(http.StatusNotFound, `{"errors":[]}`)
				}
			},
			wantMessage:   `no App Store version localization found for locale "de-DE"; available locales: en-US`,
			wantExit:      rootcmd.ExitNotFound,
			wantCode:      shared.DiagnosticResourceNotFound,
			wantParameter: "--locale",
		},
		{
			name: "coverage on version without localizations",
			args: []string{"screenshots", "coverage", "--version", "ver-1", "--output", "json"},
			responses: func(t *testing.T) ([]string, roundTripFunc) {
				return nil, func(req *http.Request) (*http.Response, error) {
					switch {
					case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/ver-1":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"ver-1","attributes":{"versionString":"1.0","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}}`)
					case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"bundleId":"com.example.app","primaryLocale":"en-US"}}}`)
					case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/ver-1/appStoreVersionLocalizations":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
					}
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					return screenshotsUploadJSONResponse(http.StatusNotFound, `{"errors":[]}`)
				}
			},
			wantMessage: "create one with: asc localizations create --version ver-1 --locale en-US",
			wantExit:    rootcmd.ExitNotFound,
			wantCode:    shared.DiagnosticResourceNotFound,
		},
		{
			name:        "delivery failed",
			args:        []string{"screenshots", "upload", "--version-localization", "LOC_123", "--device-type", "IPHONE_65", "--no-wait", "--output", "json"},
			responses:   screenshotCommitCheckResponses(`{"state":"FAILED","errors":[{"code":"IMAGE_INCORRECT_DIMENSIONS","description":"bad size"}]}`, ""),
			wantMessage: "screenshot new-1 delivery failed: IMAGE_INCORRECT_DIMENSIONS",
			wantExit:    rootcmd.ExitError,
			wantCode:    shared.DiagnosticFileInvalidFormat,
		},
		{
			name:        "uploaded checksum differs",
			args:        []string{"screenshots", "upload", "--version-localization", "LOC_123", "--device-type", "IPHONE_65", "--no-wait", "--output", "json"},
			responses:   screenshotCommitCheckResponses(`{"state":"UPLOAD_COMPLETE"}`, strings.Repeat("a", 32)),
			wantMessage: "pending screenshot source checksum does not match for asset new-1",
			wantExit:    rootcmd.ExitError,
			wantCode:    shared.DiagnosticResourceConflict,
		},
		{
			name:        "commit not confirmed",
			args:        []string{"screenshots", "upload", "--version-localization", "LOC_123", "--device-type", "IPHONE_65", "--no-wait", "--output", "json"},
			responses:   screenshotCommitCheckResponses(`{"state":"AWAITING_UPLOAD"}`, ""),
			wantMessage: `screenshot new-1 upload commit not confirmed: delivery state "AWAITING_UPLOAD"`,
			wantExit:    rootcmd.ExitError,
			wantCode:    shared.DiagnosticStateNotReady,
		},
		{
			name: "screenshot reservation without upload operations",
			args: []string{"screenshots", "upload", "--version-localization", "LOC_123", "--device-type", "IPHONE_65", "--output", "json"},
			responses: func(t *testing.T) ([]string, roundTripFunc) {
				t.Chdir(t.TempDir())
				file := writeCmdtestScreenshotPNG(t, t.TempDir(), "01-home.png")
				return []string{"--path", file}, func(req *http.Request) (*http.Response, error) {
					switch {
					case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
					case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appScreenshotSets/set-1/"):
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
					case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
						return screenshotsUploadJSONResponse(http.StatusCreated, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"assetDeliveryState":{"state":"AWAITING_UPLOAD"}}}}`)
					case req.Method == http.MethodDelete && req.URL.Path == "/v1/appScreenshots/new-1":
						return screenshotsUploadJSONResponse(http.StatusNoContent, ``)
					}
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					return screenshotsUploadJSONResponse(http.StatusNotFound, `{"errors":[]}`)
				}
			},
			wantMessage: `no upload operations returned for "01-home.png"`,
			wantExit:    rootcmd.ExitError,
			wantCode:    shared.DiagnosticRequestFailed,
		},
		{
			name: "preview reservation without upload operations",
			args: []string{"video-previews", "upload", "--version-localization", "LOC_123", "--device-type", "IPHONE_65", "--output", "json"},
			responses: func(t *testing.T) ([]string, roundTripFunc) {
				dir := t.TempDir()
				writePreviewFile(t, filepath.Join(dir, "01-first.mov"))
				return []string{"--path", dir}, func(req *http.Request) (*http.Response, error) {
					switch {
					case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appPreviewSets":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}],"links":{}}`)
					case req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
					case req.Method == http.MethodPost && req.URL.Path == "/v1/appPreviews":
						return screenshotsUploadJSONResponse(http.StatusCreated, `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"assetDeliveryState":{"state":"AWAITING_UPLOAD"}}}}`)
					case req.Method == http.MethodDelete && req.URL.Path == "/v1/appPreviews/preview-1":
						return screenshotsUploadJSONResponse(http.StatusNoContent, ``)
					}
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					return screenshotsUploadJSONResponse(http.StatusNotFound, `{"errors":[]}`)
				}
			},
			wantMessage: `reserve preview: no upload operations returned for "01-first.mov"`,
			wantExit:    rootcmd.ExitError,
			wantCode:    shared.DiagnosticRequestFailed,
		},
		{
			name: "preview delivery failed",
			args: []string{"video-previews", "upload", "--version-localization", "LOC_123", "--device-type", "IPHONE_65", "--output", "json"},
			responses: func(t *testing.T) ([]string, roundTripFunc) {
				dir := t.TempDir()
				size := writePreviewFile(t, filepath.Join(dir, "01-first.mov"))
				return []string{"--path", dir}, func(req *http.Request) (*http.Response, error) {
					switch {
					case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appPreviewSets":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}],"links":{}}`)
					case req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
					case req.Method == http.MethodPost && req.URL.Path == "/v1/appPreviews":
						return screenshotsUploadJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appPreviews","id":"preview-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/preview-1","length":%d,"offset":0}]}}}`, size))
					case req.Method == http.MethodPut && req.URL.Host == "upload.example":
						return screenshotsUploadJSONResponse(http.StatusOK, `{}`)
					case req.Method == http.MethodPatch && req.URL.Path == "/v1/appPreviews/preview-1":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
					case req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviews/preview-1":
						return screenshotsUploadJSONResponse(http.StatusOK, `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"assetDeliveryState":{"state":"FAILED","errors":[{"code":"VIDEO_ERROR","description":"video could not be processed"}]}}}}`)
					case req.Method == http.MethodDelete && req.URL.Path == "/v1/appPreviews/preview-1":
						return screenshotsUploadJSONResponse(http.StatusNoContent, ``)
					}
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					return screenshotsUploadJSONResponse(http.StatusNotFound, `{"errors":[]}`)
				}
			},
			wantMessage: "asset preview-1 delivery failed: VIDEO_ERROR: video could not be processed",
			wantExit:    rootcmd.ExitError,
			wantCode:    shared.DiagnosticFileInvalidFormat,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			args := test.args
			if test.responses != nil {
				extraArgs, transport := test.responses(t)
				args = append(args, extraArgs...)
				originalTransport := http.DefaultTransport
				t.Cleanup(func() { http.DefaultTransport = originalTransport })
				http.DefaultTransport = transport
			}

			_, stderr, runErr := runRootCommand(t, args)
			if runErr == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(stderr+runErr.Error(), test.wantMessage) {
				t.Fatalf("stderr = %q, err = %v, want %q", stderr, runErr, test.wantMessage)
			}
			if got := rootcmd.ExitCodeFromError(runErr); got != test.wantExit {
				t.Fatalf("exit code = %d, want %d (err=%v)", got, test.wantExit, runErr)
			}
			// A malformed App Store Connect response is an upstream failure, not an expected negative.
			if wantValidation := test.wantCode != shared.DiagnosticRequestFailed; test.wantExit == rootcmd.ExitError && shared.IsValidationError(runErr) != wantValidation {
				t.Fatalf("validation-classified = %v, want %v (err=%v)", !wantValidation, wantValidation, runErr)
			}
			diagnostic, ok := shared.DiagnosticFromError(runErr)
			if !ok || diagnostic.Code != test.wantCode || diagnostic.Parameter != test.wantParameter {
				t.Fatalf("diagnostic = %+v (ok=%v), want %s on %q", diagnostic, ok, test.wantCode, test.wantParameter)
			}
			if hint := shared.JSONRecoveryHint(runErr); !strings.Contains(hint, test.wantJSONHint) {
				t.Fatalf("JSON recovery hint = %q, want it to contain %q", hint, test.wantJSONHint)
			}
			if test.wantCode == shared.DiagnosticRequestFailed {
				var code int
				_, jsonStderr := captureOutput(t, func() { code = rootcmd.Run(append([]string{"--error-format", "json"}, args...), "1.2.3") })
				var envelope struct {
					Error struct {
						Type     string `json:"type"`
						ExitCode int    `json:"exit_code"`
					} `json:"error"`
				}
				if err := json.Unmarshal([]byte(jsonStderr[strings.LastIndex(jsonStderr, "{\"schema_version\""):]), &envelope); err != nil || code != test.wantExit || envelope.Error.Type != string(test.wantCode) || envelope.Error.ExitCode != test.wantExit {
					t.Fatalf("JSON error: exit %d, %+v, err %v, stderr %q", code, envelope.Error, err, jsonStderr)
				}
			}
		})
	}
}

// screenshotCommitCheckResponses fakes a one-file screenshots upload --no-wait
// whose single post-commit read returns deliveryState and sourceFileChecksum.
func screenshotCommitCheckResponses(deliveryState, sourceFileChecksum string) func(t *testing.T) ([]string, roundTripFunc) {
	return func(t *testing.T) ([]string, roundTripFunc) {
		file := writeCmdtestScreenshotPNG(t, t.TempDir(), "01-home.png")
		return []string{"--path", file}, func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
				return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
			case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appScreenshotSets/set-1/"):
				return screenshotsUploadJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
			case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
				return screenshotsUploadJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-1","length":%d,"offset":0}]}}}`, cmdtestFileSize(t, file)))
			case req.Method == http.MethodPut && req.URL.Host == "upload.example":
				return screenshotsUploadJSONResponse(http.StatusOK, `{}`)
			case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-1":
				return screenshotsUploadJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploaded":true,"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
			case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-1":
				return screenshotsUploadJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-1","attributes":{"sourceFileChecksum":%q,"assetDeliveryState":%s}}}`, sourceFileChecksum, deliveryState))
			}
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return screenshotsUploadJSONResponse(http.StatusNotFound, `{"errors":[]}`)
		}
	}
}
