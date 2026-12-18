package cmdtest

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestVersionMetadataJSONErrorsNameTheNextStep(t *testing.T) {
	const noVersions = `{"data":[],"links":{"next":""}}`
	for _, test := range []struct {
		name     string
		args     []string
		versions []string
		listed   string
		public   bool
		wantCode int
		wantType string
		wantHint string
	}{
		{name: "versions view include", args: []string{"versions", "view", "--version-id", "version-1", "--include", "localizations"}, wantCode: rootcmd.ExitUsage, wantType: "invalid_input", wantHint: "--include list from: ageRatingDeclaration, app, appStoreVersionLocalizations"},
		{name: "apps info view fields", args: []string{"apps", "info", "view", "--app", "100000001", "--fields", "name"}, wantCode: rootcmd.ExitUsage, wantType: "invalid_input", wantHint: "--fields list from: appStoreState, state"},
		{name: "apps info view state", args: []string{"apps", "info", "view", "--app", "100000001", "--state", "READY"}, wantCode: rootcmd.ExitUsage, wantType: "invalid_input", wantHint: "--state must be one of: ACCEPTED"},
		{name: "background-assets versions view include", args: []string{"background-assets", "versions", "view", "--version-id", "version-1", "--include", "betaRelease"}, wantCode: rootcmd.ExitUsage, wantType: "invalid_input", wantHint: "--include list from: backgroundAsset, internalBetaRelease, externalBetaRelease"},
		{name: "localizations list include", args: []string{"localizations", "list", "--version", "version-1", "--include", "builds"}, wantCode: rootcmd.ExitUsage, wantType: "invalid_input", wantHint: "--include list from: appStoreVersion, appScreenshotSets"},
		{
			name:     "localizations list without a default version",
			args:     []string{"localizations", "list", "--app", "100000001"},
			versions: []string{editableVersionStateQuery, removedEditableStateQuery, liveVersionStateQuery, liveVersionModernStateQuery},
			wantCode: rootcmd.ExitNotFound,
			wantType: "resource_not_found",
			wantHint: "`asc versions create --app APP_ID --version VERSION --platform PLATFORM`",
		},
		{
			name:     "metadata pull without a default version",
			args:     []string{"metadata", "pull", "--app", "100000001", "--dir", "metadata"},
			versions: []string{editableVersionStateQuery, removedEditableStateQuery, liveVersionStateQuery, liveVersionModernStateQuery},
			listed:   `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0","platform":"IOS","appVersionState":"IN_REVIEW"}}],"links":{"next":""}}`,
			wantCode: rootcmd.ExitNotFound,
			wantType: "resource_not_found",
			wantHint: "The app has no editable or live App Store version.",
		},
		{name: "apps public view missing listing", args: []string{"apps", "public", "view", "--app", "100000001"}, public: true, wantCode: rootcmd.ExitNotFound, wantType: "resource_not_found", wantHint: "retry with another --country"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			for _, query := range test.versions {
				reg.Register(asctest.GET("/v1/apps/100000001/appStoreVersions", query, "limit=200"), asctest.JSON(http.StatusOK, noVersions))
			}
			if test.listed != "" {
				reg.Register(asctest.GET("/v1/apps/100000001/appStoreVersions", "limit=1"), asctest.JSON(http.StatusOK, test.listed))
				reg.Register(asctest.GET("/v1/apps/100000001/appStoreVersions", "limit=200"), asctest.JSON(http.StatusOK, test.listed))
			}
			if test.public {
				asctest.SwapDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.URL.Host != "itunes.apple.com" || req.URL.Path != "/lookup" {
						t.Fatalf("unexpected request %s", req.URL)
					}
					return jsonResponse(http.StatusOK, `{"resultCount":0,"results":[]}`)
				}))
			}

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", "json"}, test.args...)...)

			var envelope struct {
				Error struct {
					Type string `json:"type"`
					Hint string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(stderr)), &envelope); err != nil {
				t.Fatalf("decode JSON stderr %q: %v", stderr, err)
			}
			if code != test.wantCode || stdout != "" || envelope.Error.Type != test.wantType || !strings.Contains(envelope.Error.Hint, test.wantHint) {
				t.Fatalf("exit %d, stdout %q, error %+v; want exit %d, type %q, hint containing %q", code, stdout, envelope.Error, test.wantCode, test.wantType, test.wantHint)
			}
		})
	}
}
