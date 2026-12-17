package cmdtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestBackgroundAssetsExternalBetaSubmitSubmitsOnlyAReadyRelease(t *testing.T) {
	const (
		versionPath    = "/v1/backgroundAssetVersions/version-1"
		includeRelease = "include=externalBetaRelease"
		submitPath     = "/v1/betaBackgroundAssetReviewSubmissions"
		submitBody     = `{"data":{"type":"betaBackgroundAssetReviewSubmissions","relationships":{"backgroundAssetVersion":{"data":{"type":"backgroundAssetVersions","id":"version-1"}}}}}`
		// submitResponse has the shape of the live resource, as
		// GET /v1/betaBackgroundAssetReviewSubmissions/{id} returned it.
		submitResponse = `{"data":{"type":"betaBackgroundAssetReviewSubmissions","id":"submission-1",` +
			`"attributes":{"submittedDate":"2026-12-17T15:58:13.532Z","state":"WAITING_FOR_REVIEW"},` +
			`"relationships":{"backgroundAssetVersion":{"links":{"related":"https://api.appstoreconnect.apple.com/v1/betaBackgroundAssetReviewSubmissions/submission-1/backgroundAssetVersion"}},` +
			`"backgroundAsset":{"links":{"related":"https://api.appstoreconnect.apple.com/v1/betaBackgroundAssetReviewSubmissions/submission-1/backgroundAsset"}}}},` +
			`"links":{"self":"https://api.appstoreconnect.apple.com/v1/betaBackgroundAssetReviewSubmissions/submission-1"}}`
	)
	// version answers GET /v1/backgroundAssetVersions/{id}?include=externalBetaRelease
	// in the shape the live API returns: the version's linkage to its external
	// beta release, and the release with its state in included.
	version := func(versionState, releaseState string) string {
		if releaseState == "" {
			return `{"data":{"type":"backgroundAssetVersions","id":"version-1","attributes":{"state":"` + versionState + `","version":"2"},"relationships":{"externalBetaRelease":{"data":null}}}}`
		}
		return `{"data":{"type":"backgroundAssetVersions","id":"version-1","attributes":{"state":"` + versionState + `","version":"2"},` +
			`"relationships":{"externalBetaRelease":{"data":{"type":"backgroundAssetVersionExternalBetaReleases","id":"external-1"}}}},` +
			`"included":[{"type":"backgroundAssetVersionExternalBetaReleases","id":"external-1","attributes":{"state":"` + releaseState + `"}}]}`
	}

	tests := []struct {
		name       string
		stubs      func(reg *asctest.Registry)
		wantCode   int
		wantResult map[string]any
		wantStderr string
	}{
		{
			name: "ready release is submitted and read back",
			stubs: func(reg *asctest.Registry) {
				reg.Register(asctest.GET(versionPath, includeRelease), asctest.JSON(http.StatusOK, version("COMPLETE", "READY_FOR_BETA_SUBMISSION")))
				reg.Register(asctest.POST(submitPath).JSONBody(submitBody), asctest.JSON(http.StatusCreated, submitResponse))
				reg.Register(asctest.GET(versionPath, includeRelease), asctest.JSON(http.StatusOK, version("COMPLETE", "WAITING_FOR_REVIEW")))
			},
			wantCode: rootcmd.ExitSuccess,
			wantResult: map[string]any{
				"versionId":             "version-1",
				"externalBetaReleaseId": "external-1",
				"submissionId":          "submission-1",
				"previousState":         "READY_FOR_BETA_SUBMISSION",
				"state":                 "WAITING_FOR_REVIEW",
				"status":                "submitted",
			},
		},
		{
			name: "already submitted release sends nothing",
			stubs: func(reg *asctest.Registry) {
				reg.Register(asctest.GET(versionPath, includeRelease), asctest.JSON(http.StatusOK, version("COMPLETE", "IN_REVIEW")))
			},
			wantCode: rootcmd.ExitSuccess,
			wantResult: map[string]any{
				"versionId":             "version-1",
				"externalBetaReleaseId": "external-1",
				"previousState":         "IN_REVIEW",
				"state":                 "IN_REVIEW",
				"status":                "unchanged",
			},
		},
		{
			name: "rejected release is refused before any write",
			stubs: func(reg *asctest.Registry) {
				reg.Register(asctest.GET(versionPath, includeRelease), asctest.JSON(http.StatusOK, version("COMPLETE", "REJECTED")))
			},
			wantCode:   rootcmd.ExitError,
			wantStderr: `external beta release "external-1" of version "version-1" is REJECTED; only a release in READY_FOR_BETA_SUBMISSION can be submitted`,
		},
		{
			name: "version without an external beta release is refused before any write",
			stubs: func(reg *asctest.Registry) {
				reg.Register(asctest.GET(versionPath, includeRelease), asctest.JSON(http.StatusOK, version("PROCESSING", "")))
			},
			wantCode:   rootcmd.ExitError,
			wantStderr: `version "version-1" (state PROCESSING) has no external beta release yet; submit it once it is COMPLETE`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			reg := asctest.NewRegistry(t)
			test.stubs(reg)

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
				"background-assets", "external-beta-releases", "submit", "--version-id", "version-1", "--confirm", "--output", "json")
			if code != test.wantCode {
				t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", code, test.wantCode, stdout, stderr)
			}
			if test.wantStderr != "" {
				if stdout != "" || !strings.Contains(stderr, test.wantStderr) {
					t.Fatalf("expected no stdout and stderr containing %q, got stdout=%q stderr=%q", test.wantStderr, stdout, stderr)
				}
				return
			}
			if stderr != "" {
				t.Fatalf("unexpected stderr %q", stderr)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("decode receipt: %v\n%s", err, stdout)
			}
			if len(got) != len(test.wantResult) {
				t.Fatalf("receipt = %v, want %v", got, test.wantResult)
			}
			for key, want := range test.wantResult {
				if got[key] != want {
					t.Fatalf("receipt %s = %v, want %v (receipt %s)", key, got[key], want, stdout)
				}
			}
		})
	}
}

func TestBackgroundAssetsExternalBetaSubmitValidatesBeforeRequests(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"--confirm"}, "--version-id is required"},
		{[]string{"--version-id", "version-1"}, "--confirm is required"},
		{[]string{"--version-id", "version-1", "--confirm", "--output", "yaml"}, `(got "yaml")`},
	} {
		assertUsageExitWithDeps(t, nil, append([]string{"background-assets", "external-beta-releases", "submit"}, tc.args...), tc.message)
	}
}
