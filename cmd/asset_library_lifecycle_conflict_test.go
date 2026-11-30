package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunAssetLibraryLifecycleConflicts(t *testing.T) {
	const (
		invalidState  = `{"errors":[{"status":"409","code":"STATE_ERROR.INVALID_ASSET_STATE","title":"Invalid state","detail":"Only an approved asset can be archived."}]}`
		hasPlacements = `{"errors":[{"status":"409","code":"STATE_ERROR.ASSET_HAS_PLACEMENTS","title":"Asset has placements","detail":"The asset cannot be deleted while placements still use it. Delete those placements first."}]}`
	)
	type response struct {
		status int
		body   string
	}
	tests := []struct {
		name          string
		args          []string
		responses     map[string]response
		wantRequests  []string
		wantExit      int
		wantStdout    string
		wantError     string
		wantHint      string
		wantCode      shared.DiagnosticCode
		wantParameter string
	}{
		{
			name: "archive of an archived image converges",
			args: []string{"asset-library", "images", "archive", "--id", "img-1", "--confirm", "--output", "json"},
			responses: map[string]response{
				"PATCH /v1/appAssetLibraryImages/img-1": {http.StatusConflict, invalidState},
				"GET /v1/appAssetLibraryImages/img-1":   {http.StatusOK, `{"data":{"type":"appAssetLibraryImages","id":"img-1","attributes":{"state":"ARCHIVED"}}}`},
			},
			wantRequests: []string{"PATCH /v1/appAssetLibraryImages/img-1", "GET /v1/appAssetLibraryImages/img-1"},
			wantExit:     ExitSuccess,
			wantStdout:   `{"assetId":"img-1","assetType":"appAssetLibraryImages","action":"archive","archived":true}`,
		},
		{
			name: "unarchive of an active video converges",
			args: []string{"asset-library", "videos", "unarchive", "--id", "vid-1", "--output", "json"},
			responses: map[string]response{
				"PATCH /v1/appAssetLibraryVideos/vid-1": {http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR.INVALID_ASSET_STATE","title":"Invalid state","detail":"The asset is not archived."}]}`},
				"GET /v1/appAssetLibraryVideos/vid-1":   {http.StatusOK, `{"data":{"type":"appAssetLibraryVideos","id":"vid-1","attributes":{"state":"APPROVED"}}}`},
			},
			wantRequests: []string{"PATCH /v1/appAssetLibraryVideos/vid-1", "GET /v1/appAssetLibraryVideos/vid-1"},
			wantExit:     ExitSuccess,
			wantStdout:   `{"assetId":"vid-1","assetType":"appAssetLibraryVideos","action":"unarchive","archived":false}`,
		},
		{
			name: "archive of an unapproved video names its state",
			args: []string{"asset-library", "videos", "archive", "--id", "vid-1", "--confirm"},
			responses: map[string]response{
				"PATCH /v1/appAssetLibraryVideos/vid-1": {http.StatusConflict, invalidState},
				"GET /v1/appAssetLibraryVideos/vid-1":   {http.StatusOK, `{"data":{"type":"appAssetLibraryVideos","id":"vid-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}}`},
			},
			wantRequests:  []string{"PATCH /v1/appAssetLibraryVideos/vid-1", "GET /v1/appAssetLibraryVideos/vid-1"},
			wantExit:      ExitConflict,
			wantError:     "Error: asset-library archive: Invalid state: Only an approved asset can be archived.\n",
			wantHint:      "Hint: Asset vid-1 is PREPARE_FOR_SUBMISSION, and App Store Connect archives only APPROVED assets; an asset is approved with the App Store submission it is placed on. To remove an unapproved asset instead, list its placements with `asc asset-library placements list --video-id vid-1`, delete each with `asc asset-library placements delete --id PLACEMENT_ID --confirm`, then run `asc asset-library videos delete --id vid-1 --confirm`.\n",
			wantCode:      shared.DiagnosticStateNotReady,
			wantParameter: "--id",
		},
		{
			name: "archive refusal keeps its classification when the read-back fails",
			args: []string{"asset-library", "images", "archive", "--id", "img-1", "--confirm"},
			responses: map[string]response{
				"PATCH /v1/appAssetLibraryImages/img-1": {http.StatusConflict, invalidState},
				"GET /v1/appAssetLibraryImages/img-1":   {http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"error"}]}`},
			},
			wantRequests:  []string{"PATCH /v1/appAssetLibraryImages/img-1", "GET /v1/appAssetLibraryImages/img-1"},
			wantExit:      ExitConflict,
			wantError:     "Error: asset-library archive: Invalid state: Only an approved asset can be archived.\n",
			wantHint:      "Hint: App Store Connect archives only APPROVED assets. Check the asset's state with `asc asset-library images view --id img-1`.\n",
			wantCode:      shared.DiagnosticStateNotReady,
			wantParameter: "--id",
		},
		{
			name: "delete of a placed image names the placement commands",
			args: []string{"asset-library", "images", "delete", "--id", "img-1", "--confirm"},
			responses: map[string]response{
				"DELETE /v1/appAssetLibraryImages/img-1": {http.StatusConflict, hasPlacements},
			},
			wantRequests:  []string{"DELETE /v1/appAssetLibraryImages/img-1"},
			wantExit:      ExitConflict,
			wantError:     "Error: asset-library delete: Asset has placements: The asset cannot be deleted while placements still use it. Delete those placements first.\n",
			wantHint:      "Hint: App Store Connect deletes an asset only after its placements are gone. List them with `asc asset-library placements list --image-id img-1`, delete each with `asc asset-library placements delete --id PLACEMENT_ID --confirm`, then delete the asset again.\n",
			wantCode:      shared.DiagnosticResourceConflict,
			wantParameter: "--id",
		},
		{
			name: "other delete conflicts are classified without a guessed cause",
			args: []string{"asset-library", "videos", "delete", "--id", "vid-1", "--confirm"},
			responses: map[string]response{
				"DELETE /v1/appAssetLibraryVideos/vid-1": {http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Asset is locked","detail":"Asset is locked by an embedded review submission."}]}`},
			},
			wantRequests:  []string{"DELETE /v1/appAssetLibraryVideos/vid-1"},
			wantExit:      ExitConflict,
			wantError:     "Error: asset-library delete: Asset is locked: Asset is locked by an embedded review submission.\n",
			wantCode:      shared.DiagnosticStateNotReady,
			wantParameter: "--id",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)

			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				key := req.Method + " " + req.URL.Path
				requests = append(requests, key)
				if req.Method == http.MethodPatch {
					body, _ := io.ReadAll(req.Body)
					if !strings.Contains(string(body), `"archived":`) {
						t.Errorf("PATCH body = %s, want the archived attribute", body)
					}
				}
				resp, ok := test.responses[key]
				if !ok {
					t.Errorf("unexpected request: %s", key)
					resp = response{http.StatusInternalServerError, `{"errors":[]}`}
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(resp.status)
				_, _ = io.WriteString(w, resp.body)
			}))
			defer server.Close()

			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "7.9.0"); code != test.wantExit {
					t.Errorf("Run() exit code = %d, want %d", code, test.wantExit)
				}
			})

			if strings.Join(requests, ", ") != strings.Join(test.wantRequests, ", ") {
				t.Fatalf("requests = %v, want %v", requests, test.wantRequests)
			}
			if test.wantExit == ExitSuccess {
				if strings.TrimSpace(stdout) != test.wantStdout || stderr != "" {
					t.Fatalf("stdout = %q stderr = %q, want receipt %s", stdout, stderr, test.wantStdout)
				}
				return
			}
			if stdout != "" || !strings.HasPrefix(stderr, test.wantError) {
				t.Fatalf("stdout = %q stderr = %q, want Apple's refusal %q", stdout, stderr, test.wantError)
			}
			if test.wantHint != "" && (!strings.HasSuffix(stderr, test.wantHint) || strings.Count(stderr, "Hint:") != 1) {
				t.Fatalf("stderr = %q, want one hint line %q", stderr, test.wantHint)
			}
			if test.wantHint == "" && strings.Contains(stderr, "asset-library placements") {
				t.Fatalf("stderr = %q, want no placement guidance for an unknown conflict", stderr)
			}
			if gotContext.OutcomeKind != telemetry.OutcomeConflict ||
				gotContext.HTTPStatus != http.StatusConflict ||
				gotContext.DiagnosticCode != string(test.wantCode) ||
				gotContext.FailureParameter != test.wantParameter {
				t.Fatalf("unexpected telemetry: %+v", gotContext)
			}
		})
	}
}
