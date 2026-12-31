package cmdtest

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// A --build-id that names something else ends with what it is and the command
// that takes it.
func TestBuildsInfoSaysWhatAWrongBuildIDIs(t *testing.T) {
	const id = "0a1b2c3d-0000-4000-8000-000000000001"
	for _, test := range []struct {
		name, id, path, body, want string
	}{
		{"build number", "42", "", "", "asc builds info --app APP_ID --build-number 42 --platform PLATFORM"},
		{"upload with build", id, "/v1/buildUploads/" + id, `{"data":{"type":"buildUploads","id":"` + id + `","relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}},"links":{}}`, "asc builds info --build-id build-1"},
		{"upload without build", id, "/v1/buildUploads/" + id, `{"data":{"type":"buildUploads","id":"` + id + `"},"links":{}}`, "asc builds wait --build-id " + id},
		{"pre-release version", id, "/v1/preReleaseVersions/" + id, `{"data":{"type":"preReleaseVersions","id":"` + id + `"},"links":{}}`, "asc testflight pre-release builds list --id " + id},
		{"App Store version", id, "/v1/appStoreVersions/" + id, `{"data":{"type":"appStoreVersions","id":"` + id + `"},"links":{}}`, "asc versions view --version-id " + id + " --include-build"},
		{"unknown", id, "", "", "asc builds list --app APP_ID"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				status, body := http.StatusOK, test.body
				if req.URL.Path != test.path {
					status = http.StatusNotFound
					body = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type '` + strings.Split(req.URL.Path, "/")[2] + `' with id '` + test.id + `'"}]}`
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}))
			d, _, stderr := newTestDeps(t, client)
			code := cmd.RunWithDeps([]string{"builds", "info", "--build-id", test.id}, "1.2.3", d)
			if code != cmd.ExitNotFound || !strings.Contains(stderr.String(), test.want) {
				t.Fatalf("exit code = %d, stderr = %q; want %d and %q", code, stderr, cmd.ExitNotFound, test.want)
			}
		})
	}
}
