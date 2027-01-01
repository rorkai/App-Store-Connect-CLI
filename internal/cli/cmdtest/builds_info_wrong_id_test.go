package cmdtest

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// A --build-id that names something else ends with what it is and the command
// that takes it.
func TestBuildsInfoSaysWhatAWrongBuildIDIs(t *testing.T) {
	const id = "0a1b2c3d-0000-4000-8000-000000000001"
	t.Setenv("ASC_TEST_APP", "123456789")
	typedApp, _ := shared.ShellQuote("@env:ASC_TEST_APP")
	for _, test := range []struct {
		name, id, path, body, want string
		app                        string
	}{
		{"dotted build number", "1.2.3", "", "", "asc builds info --app APP_ID --build-number 1.2.3 --platform PLATFORM", ""},
		{"dotted build number of an app", "1.2.3", "", "", "asc builds info --app " + typedApp + " --build-number 1.2.3 --platform PLATFORM", "@env:ASC_TEST_APP"},
		{"upload", id, "/v1/buildUploads/" + id, `{"data":{"type":"buildUploads","id":"` + id + `","attributes":{"state":{"state":"PROCESSING"}}},"links":{}}`, "asc builds wait --build-id " + id, ""},
		{"upload with an app", id, "/v1/buildUploads/" + id, `{"data":{"type":"buildUploads","id":"` + id + `","attributes":{"state":{"state":"PROCESSING"}}},"links":{}}`, "asc builds wait --app 123456789 --build-id " + id, "123456789"},
		{"app not found", id, "/v1/buildUploads/" + id, `{"data":{"type":"buildUploads","id":"` + id + `","attributes":{"state":{"state":"PROCESSING"}}},"links":{}}`, `app "com.example.none" not found`, "com.example.none"},
		{"failed upload", id, "/v1/buildUploads/" + id, `{"data":{"type":"buildUploads","id":"` + id + `","attributes":{"state":{"state":"FAILED"}}},"links":{}}`, "that failed, so it has no build. Read the reason with asc builds uploads view --id " + id, ""},
		{"pre-release version", id, "/v1/preReleaseVersions/" + id, `{"data":{"type":"preReleaseVersions","id":"` + id + `"},"links":{}}`, "asc testflight pre-release builds list --id " + id, ""},
		{"App Store version", id, "/v1/appStoreVersions/" + id, `{"data":{"type":"appStoreVersions","id":"` + id + `"},"links":{}}`, "asc versions view --version-id " + id + " --include-build", ""},
		{"unknown", id, "", "", "asc builds list --app APP_ID", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				status, body := http.StatusOK, test.body
				if req.URL.Path == "/v1/apps" {
					body = `{"data":[],"links":{}}`
				} else if req.URL.Path != test.path {
					status = http.StatusNotFound
					body = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type '` + strings.Split(req.URL.Path, "/")[2] + `' with id '` + test.id + `'"}]}`
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}))
			d, _, stderr := newTestDeps(t, client)
			args := []string{"builds", "info", "--build-id", test.id}
			if test.app != "" {
				args = append(args, "--app", test.app)
			}
			code := cmd.RunWithDeps(args, "1.2.3", d)
			if code != cmd.ExitNotFound || !strings.Contains(stderr.String(), test.want) || (test.name == "app not found" && strings.Contains(stderr.String(), "build upload")) {
				t.Fatalf("exit code = %d, stderr = %q; want %d and %q", code, stderr, cmd.ExitNotFound, test.want)
			}
		})
	}
}
