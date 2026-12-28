package cmdtest

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// App Store Connect can hold a URL it would refuse today. Pushing another field
// must not fail on it, because push sends only the fields that change.
func TestMetadataPushChecksOnlyTheURLsItSends(t *testing.T) {
	for _, test := range []struct {
		name, remoteURL, localURL, localPrivacyURL, wantErr string
	}{
		{"unchanged with an unescaped character", "https://example.com/ü", "https://example.com/ü", "https://example.com/ü", ""},
		{"unchanged with a space", "https://example.com/a b", "https://example.com/a b", "https://example.com/a b", ""},
		{"changed privacy policy", "https://example.com/", "https://example.com/", "example.com/privacy", "privacyPolicyUrl must be a valid URI"},
		{"changed", "https://example.com/", "https://example.com/ü", "https://example.com/", `marketingUrl must be a valid URI: write 'ü' as %C3%BC`},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			dir := t.TempDir()
			writeMetadataScopeFile(t, filepath.Join(dir, "app-info", "ja.json"), `{"name":"App","privacyPolicyUrl":"`+test.localPrivacyURL+`"}`)
			writeMetadataScopeFile(t, filepath.Join(dir, "version", "1.2.3", "ja.json"), `{"description":"New","marketingUrl":"`+test.localURL+`"}`)
			var patches []string
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/apps/123456789/appStoreVersions":
					return cloudKitJSONResponse(200, metadataPushVersionsList), nil
				case "GET /v1/apps/123456789/appInfos":
					return cloudKitJSONResponse(200, metadataPushAppInfosList), nil
				case "GET /v1/appInfos/appinfo-1/appInfoLocalizations":
					return cloudKitJSONResponse(200, `{"data":[{"type":"appInfoLocalizations","id":"info-ja","attributes":{"locale":"ja","name":"App","privacyPolicyUrl":"`+test.remoteURL+`"}}]}`), nil
				case "GET /v1/appStoreVersions/version-1/appStoreVersionLocalizations":
					return cloudKitJSONResponse(200, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-ja","attributes":{"locale":"ja","description":"Old","marketingUrl":"`+test.remoteURL+`"}}]}`), nil
				case "PATCH /v1/appStoreVersionLocalizations/loc-ja":
					body, err := io.ReadAll(req.Body)
					patches = append(patches, string(body))
					return cloudKitJSONResponse(200, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-ja","attributes":{"locale":"ja","description":"New"}}}`), err
				}
				return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
			}))

			code := 0
			_, stderr := captureOutput(t, func() {
				code = cmd.Run([]string{"metadata", "push", "--app", "123456789", "--version", "1.2.3", "--dir", dir, "--confirm", "--output", "json"}, "1.2.3")
			})
			if test.wantErr != "" {
				if code != cmd.ExitUsage || !strings.Contains(stderr, test.wantErr) || len(patches) != 0 {
					t.Fatalf("exit code = %d, stderr = %q, patches = %q", code, stderr, patches)
				}
				return
			}
			if code != cmd.ExitSuccess || len(patches) != 1 || !strings.Contains(patches[0], `"description":"New"`) || strings.Contains(patches[0], "marketingUrl") {
				t.Fatalf("exit code = %d, stderr = %q, patches = %q, want only the description sent", code, stderr, patches)
			}
		})
	}
}
