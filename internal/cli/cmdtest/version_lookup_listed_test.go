package cmdtest

import (
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// The version-string filter can miss a version that the app's version list
// already has. The commands use that one exact match instead of reporting a
// version they themselves list as not found.
func TestVersionLookupUsesTheOneListedMatch(t *testing.T) {
	const listed = `{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.0","appVersionState":"PREPARE_FOR_SUBMISSION"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}`
	for _, test := range []struct {
		args []string
		read string
	}{
		{args: []string{"versions", "view", "--app", "123456789", "--version", "1.2.0", "--platform", "IOS"}, read: "/v1/appStoreVersions/version-1"},
		{args: []string{"localizations", "list", "--app", "123456789", "--version", "1.2.0"}, read: "/v1/appStoreVersions/version-1/appStoreVersionLocalizations"},
		{args: []string{"review", "status", "--app", "123456789", "--version", "1.2.0"}, read: "/v1/appStoreVersions/version-1"},
	} {
		t.Run(test.args[0], func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			var mu sync.Mutex
			var paths []string
			_, stderr, code := runWithDeps(t, stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				paths = append(paths, req.URL.Path)
				mu.Unlock()
				switch {
				case req.URL.Path == "/v1/apps/123456789/appStoreVersions" && req.URL.Query().Get("filter[versionString]") != "":
					return jsonResponse(http.StatusOK, `{"data":[],"links":{}}`)
				case req.URL.Path == "/v1/apps/123456789/appStoreVersions":
					return jsonResponse(http.StatusOK, `{"data":[`+listed+`],"links":{}}`)
				case req.URL.Path == "/v1/appStoreVersions/version-1":
					return jsonResponse(http.StatusOK, `{"data":`+listed+`}`)
				case req.URL.Path == "/v1/appStoreVersions/version-1/appStoreReviewDetail":
					return jsonResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`)
				}
				return jsonResponse(http.StatusOK, `{"data":[],"links":{}}`)
			})), test.args...)
			if code != cmd.ExitSuccess || !slices.Contains(paths, test.read) {
				t.Fatalf("exit %d, stderr %q, requests %v", code, stderr, paths)
			}
		})
	}
}
