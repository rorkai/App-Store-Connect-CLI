package cmdtest

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// Catches an upload reported as successful although the answer to its commit
// says that App Store Connect could not process the file.
func TestUploadCommandsFailWhenTheCommittedFileIsFailed(t *testing.T) {
	setupAuth(t)
	file := filepath.Join(t.TempDir(), "coverage.geojson")
	content := `{"type":"MultiPolygon","coordinates":[[[[0,0],[1,0],[1,1],[0,0]]]]}`
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, resource string
		args           []string
	}{
		{
			name: "routing coverage", resource: "routingAppCoverages",
			args: []string{"routing-coverage", "create", "--version-id", "V1", "--file", file},
		},
		{
			name: "background asset create", resource: "backgroundAssetUploadFiles",
			args: []string{"background-assets", "upload-files", "create", "--version-id", "V1", "--file", file, "--asset-type", "ASSET"},
		},
		{
			name: "background asset update", resource: "backgroundAssetUploadFiles",
			args: []string{"background-assets", "upload-files", "update", "--upload-file-id", "U1", "--uploaded", "true"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method {
				case http.MethodPost:
					return jsonHTTPResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":%q,"id":"U1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/U1","length":%d,"offset":0}]}}}`, test.resource, len(content))), nil
				case http.MethodPatch:
					return jsonHTTPResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":%q,"id":"U1","attributes":{"assetDeliveryState":{"state":"FAILED","errors":[{"code":"FILE_CORRUPT","description":"The file is damaged."}]}}}}`, test.resource)), nil
				default:
					return jsonHTTPResponse(http.StatusOK, ""), nil
				}
			})
			installDefaultTransport(t, transport)

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, transport), test.args...)
			if err == nil || rootcmd.ExitCodeFromError(err) != rootcmd.ExitError {
				t.Fatalf("error = %v, stdout = %q, stderr = %q, want exit code 1", err, stdout, stderr)
			}
			if !strings.Contains(err.Error(), "U1 as FAILED: FILE_CORRUPT") {
				t.Fatalf("error = %v, want Apple's reason", err)
			}
		})
	}
}
