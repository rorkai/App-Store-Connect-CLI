package cmdtest

import (
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// Upload skips a locale that matches App Store Connect, so a URL it already
// holds must not stop the other locales. A URL that changes is still refused.
func TestLocalizationsUploadChecksOnlyTheURLsItSends(t *testing.T) {
	version := []string{"--version", "ver-1"}
	appInfo := []string{"--type", "app-info", "--app", "100000001", "--app-info", "info-1"}
	for _, test := range []struct {
		name, field, resource, remoteURL, wantErr, extraFile, extraJSON string
		target                                                          []string
	}{
		{"version unchanged", "marketingUrl", "/v1/appStoreVersions/ver-1/appStoreVersionLocalizations", "https://example.com/{app}", "", `"whatsNew" = "Fixes";`, `"whatsNew":"Fixes",`, version},
		{"version changed", "marketingUrl", "/v1/appStoreVersions/ver-1/appStoreVersionLocalizations", "https://example.com/", `locale "ja": marketingUrl must be a valid URI: write '{' as %7B`, `"whatsNew" = "Fixes";`, `"whatsNew":"Fixes",`, version},
		{"app info unchanged", "privacyPolicyUrl", "/v1/appInfos/info-1/appInfoLocalizations", "https://example.com/{app}", "", "", "", appInfo},
		{"app info changed", "privacyPolicyUrl", "/v1/appInfos/info-1/appInfoLocalizations", "https://example.com/", `locale "ja": privacyPolicyUrl must be a valid URI: write '{' as %7B`, "", "", appInfo},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupLocUpdateAuth(t)
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "ja.strings"), `"`+test.field+`" = "https://example.com/{app}";`+test.extraFile)
			reg := asctest.NewRegistry(t)
			if test.field == "privacyPolicyUrl" {
				reg.Register(asctest.GET("/v1/appInfos/info-1", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"appInfos","id":"info-1","relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}}`))
			}
			reg.Register(asctest.GET(test.resource, "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"`+path.Base(test.resource)+`","id":"loc-ja","attributes":{"locale":"ja",`+test.extraJSON+`"`+test.field+`":"`+test.remoteURL+`"}}]}`))

			args := append([]string{"localizations", "upload", "--path", dir, "--output", "json"}, test.target...)
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)

			if test.wantErr != "" {
				if code != cmd.ExitUsage || !strings.Contains(stderr, test.wantErr) {
					t.Fatalf("exit code = %d, stderr = %q, want %q", code, stderr, test.wantErr)
				}
				return
			}
			if code != cmd.ExitSuccess || !strings.Contains(stdout, `"action":"skip"`) {
				t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
		})
	}
}
