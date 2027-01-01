package cmdtest

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestMetadataLocalInputErrorsAreTyped(t *testing.T) {
	dir := t.TempDir()
	for _, locale := range []string{"en-US", "en_US"} {
		if err := os.MkdirAll(filepath.Join(dir, "metadata", locale), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(dir, "file")
	writeFile(t, file, "")

	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantType string
	}{
		{"validate duplicate locale", []string{"migrate", "validate", "--fastlane-dir", dir}, cmd.ExitError, "invalid_input"},
		{"validate missing directory", []string{"migrate", "validate", "--fastlane-dir", filepath.Join(dir, "missing")}, cmd.ExitError, "file_not_found"},
		{"import duplicate locale", []string{"migrate", "import", "--app", "1", "--version-id", "ver-1", "--fastlane-dir", dir, "--dry-run"}, cmd.ExitError, "invalid_input"},
		{"push directory is a file", []string{"metadata", "push", "--app", "1", "--version", "1.0", "--dir", file, "--dry-run"}, cmd.ExitUsage, "invalid_input"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, stderr := captureOutput(t, func() {
				if code := cmd.Run(append([]string{"--error-format", "json"}, test.args...), "1.2.3"); code != test.wantCode {
					t.Errorf("exit code = %d, want %d", code, test.wantCode)
				}
			})
			if !strings.Contains(stderr, `"type":"`+test.wantType+`"`) {
				t.Fatalf("stderr = %q, want error type %q", stderr, test.wantType)
			}
		})
	}
}

func TestMetadataPushWithoutVersionNamesTheVersionsInDir(t *testing.T) {
	dir := t.TempDir()
	for _, version := range []string{"1.2.3", "1.3.0"} {
		writeMetadataScopeFile(t, filepath.Join(dir, "version", version, "en-US.json"), `{"description":"Text"}`)
	}
	_, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "metadata", "push", "--app", "100000001", "--dir", dir)
	if want := "--version is required. The files in --dir are for versions 1.2.3, 1.3.0;"; code != cmd.ExitUsage || !strings.Contains(stderr, want) {
		t.Fatalf("exit=%d stderr=%q, want %q", code, stderr, want)
	}
}

func TestMetadataPullExplainsPreviewWithoutVideo(t *testing.T) {
	preview := `{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"demo.mp4","videoDeliveryState":{"state":"PROCESSING"}}}`
	bodies := map[string]string{
		"/v1/appStoreVersions/ver-1":                              `{"data":{"type":"appStoreVersions","id":"ver-1","attributes":{"versionString":"1.0","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"1000000001"}}}}}`,
		"/v1/appStoreVersions/ver-1/appStoreVersionLocalizations": `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}]}`,
		"/v1/appStoreVersionLocalizations/loc-1/appPreviewSets":   `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`,
		"/v1/appPreviewSets/set-1/appPreviews":                    `{"data":[` + preview + `]}`,
		"/v1/appPreviewSets/set-1/relationships/appPreviews":      `{"data":[{"type":"appPreviews","id":"preview-1"}]}`,
		"/v1/appPreviews/preview-1":                               `{"data":` + preview + `}`,
		"/v1/apps/1000000001/appInfos":                            `{"data":[{"type":"appInfos","id":"info-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`,
		"/v1/apps/1000000001/appStoreVersions":                    `{"data":[{"type":"appStoreVersions","id":"ver-1","attributes":{"versionString":"1.0","platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"}}]}`,
	}
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, ok := bodies[req.URL.Path]
		if req.Method != http.MethodGet || !ok {
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
		}
		return cloudKitJSONResponse(http.StatusOK, body), nil
	}))

	code := 0
	_, stderr := captureOutput(t, func() {
		code = cmd.Run([]string{"metadata", "pull", "--app", "1000000001", "--version", "1.0", "--dir", t.TempDir(), "--include", "previews"}, "1.2.3")
	})
	if code != cmd.ExitError || !strings.Contains(stderr, "preview preview-1 (demo.mp4, en-US) has no video to download: its videoDeliveryState is PROCESSING") || !strings.Contains(stderr, "Hint: ") {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
}

func TestLocalizationsDownloadWritesNothingNextToAnExistingFile(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_APP_ID", "")
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-en","attributes":{"locale":"en-US","description":"English"}},{"type":"appStoreVersionLocalizations","id":"loc-ja","attributes":{"locale":"ja","description":"日本語"}}]}`))
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "ja.strings"), "mine")

	code := 0
	_, stderr := captureOutput(t, func() {
		code = cmd.Run([]string{"localizations", "download", "--version", "version-1", "--path", dir}, "1.2.3")
	})
	if code != cmd.ExitError || !strings.Contains(stderr, "output file already exists") || !strings.Contains(stderr, "Hint: Nothing was written.") {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "en-US.strings")); !os.IsNotExist(err) {
		t.Fatalf("en-US.strings was written before the refusal: %v", err)
	}
}
