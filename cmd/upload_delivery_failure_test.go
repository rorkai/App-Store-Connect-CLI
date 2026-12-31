package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

// Catches an upload reported as successful although the answer to its commit
// says that App Store Connect could not process the file.
func TestRunUploadFailsWhenTheCommittedFileIsFailed(t *testing.T) {
	file := filepath.Join(t.TempDir(), "coverage.geojson")
	const content = `{"type":"MultiPolygon","coordinates":[[[[0,0],[1,0],[1,1],[0,0]]]]}`
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	const view = "`asc background-assets upload-files view --upload-file-id "
	for _, test := range []struct {
		name, resource, wantHint, wantJSONHint string
		args                                   []string
		commitOnly                             bool
	}{
		{
			name: "routing coverage", resource: "routingAppCoverages",
			args:         []string{"routing-coverage", "create", "--version-id", "V1", "--file", file},
			wantHint:     "`asc routing-coverage view --version-id V1`. If it is still FAILED, delete it with `asc routing-coverage delete --id U1 --confirm`",
			wantJSONHint: "`asc routing-coverage view --version-id VERSION_ID`",
		},
		{
			name: "background asset create", resource: "backgroundAssetUploadFiles",
			args:         []string{"background-assets", "upload-files", "create", "--version-id", "V1", "--file", file, "--asset-type", "ASSET"},
			wantHint:     view + "U1`",
			wantJSONHint: "`asc background-assets upload-files list --version-id VERSION_ID`",
		},
		{
			name: "background asset update", resource: "backgroundAssetUploadFiles", commitOnly: true,
			args:         []string{"background-assets", "upload-files", "update", "--upload-file-id", "U1", "--uploaded", "true"},
			wantHint:     view + "U1`",
			wantJSONHint: view + "UPLOAD_FILE_ID`",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			want := []string{"POST /v1/" + test.resource, "PUT /U1", "PATCH /v1/" + test.resource + "/U1"}
			if test.commitOnly {
				want = want[2:]
			}
			var requests []string
			outcome := setupBuildFailureOutcomeTest(t, func(req *http.Request) (*http.Response, error) {
				requests = append(requests, req.Method+" "+req.URL.Path)
				if len(requests) > len(want) || requests[len(requests)-1] != want[len(requests)-1] {
					t.Errorf("requests = %q, want %q", requests, want)
				}
				switch req.Method {
				case http.MethodPost:
					return buildFailureJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":%q,"id":"U1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/U1","length":%d,"offset":0}]}}}`, test.resource, len(content)))
				case http.MethodPut:
					return buildFailureJSONResponse(http.StatusOK, "")
				default:
					return buildFailureJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":%q,"id":"U1","attributes":{"assetDeliveryState":{"state":"FAILED","errors":[{"code":"FILE_CORRUPT","description":"The file is damaged."}]}}}}`, test.resource))
				}
			})
			var code int
			stdout, stderr := captureCommandOutput(t, func() { code = Run(test.args, "4.0.0") })
			if code != ExitError || stdout != "" || !slices.Equal(requests, want) {
				t.Fatalf("exit code = %d, stdout = %q, requests = %q; want 1, no output and %q", code, stdout, requests, want)
			}
			if !strings.Contains(stderr, "U1 as FAILED: FILE_CORRUPT") || !strings.Contains(stderr, test.wantHint) {
				t.Errorf("stderr = %q, want Apple's reason and %q", stderr, test.wantHint)
			}
			if outcome.context.OutcomeKind != telemetry.OutcomeExpectedNegative {
				t.Errorf("outcome = %q, want a rejected file", outcome.context.OutcomeKind)
			}

			requests = nil
			stdout, stderr = captureCommandOutput(t, func() { Run(append([]string{"--error-format", "json"}, test.args...), "4.0.0") })
			stderr = stderr[max(strings.Index(stderr, "{"), 0):]
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("decode JSON stderr %q: %v", stderr, err)
			}
			if stdout != "" || envelope.Error.Type != "file_invalid_format" || !strings.Contains(envelope.Error.Hint, test.wantJSONHint) {
				t.Errorf("stdout = %q, JSON error = %+v, want a rejected file and hint %q", stdout, envelope.Error, test.wantJSONHint)
			}
		})
	}
}
