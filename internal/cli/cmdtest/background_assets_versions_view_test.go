package cmdtest

import (
	"encoding/json"
	"testing"
)

func TestBackgroundAssetsVersionsViewSendsIncludeAndKeepsIncludedReleases(t *testing.T) {
	const (
		versionPath = "/v1/backgroundAssetVersions/version-1"
		version     = `"data":{"type":"backgroundAssetVersions","id":"version-1","attributes":{"state":"COMPLETE","version":"1","platforms":["VISION_OS"]}`
	)
	included := `,"relationships":{` +
		`"internalBetaRelease":{"data":{"type":"backgroundAssetVersionInternalBetaReleases","id":"internal-1"}},` +
		`"externalBetaRelease":{"data":{"type":"backgroundAssetVersionExternalBetaReleases","id":"external-1"}}}},` +
		`"included":[` +
		`{"type":"backgroundAssetVersionInternalBetaReleases","id":"internal-1","attributes":{"state":"READY_FOR_TESTING"}},` +
		`{"type":"backgroundAssetVersionExternalBetaReleases","id":"external-1","attributes":{"state":"READY_FOR_BETA_SUBMISSION"}}]`

	tests := []struct {
		name         string
		include      string
		wantQuery    []string
		body         string
		wantIncluded map[string]string
	}{
		{
			name: "default sends no include",
			body: "{" + version + "}}",
		},
		{
			name:      "include sends the requested releases",
			include:   "internalBetaRelease, externalBetaRelease,internalBetaRelease",
			wantQuery: []string{"include=internalBetaRelease,externalBetaRelease"},
			body:      "{" + version + included + "}",
			wantIncluded: map[string]string{
				"internal-1": "READY_FOR_TESTING",
				"external-1": "READY_FOR_BETA_SUBMISSION",
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := []string{"background-assets", "versions", "view", "--version-id", "version-1", "--output", "json"}
			if test.include != "" {
				args = append(args, "--include", test.include)
			}
			stdout, stderr, err := runBackgroundAssetsCommandWithTransport(t, args, versionPath, test.wantQuery, test.body)
			if err != nil || stderr != "" {
				t.Fatalf("view failed: err=%v stderr=%q", err, stderr)
			}

			var response struct {
				Data struct {
					ID            string `json:"id"`
					Relationships map[string]struct {
						Data struct {
							ID string `json:"id"`
						} `json:"data"`
					} `json:"relationships"`
				} `json:"data"`
				Included []struct {
					ID         string `json:"id"`
					Attributes struct {
						State string `json:"state"`
					} `json:"attributes"`
				} `json:"included"`
			}
			if err := json.Unmarshal([]byte(stdout), &response); err != nil {
				t.Fatalf("decode response: %v\n%s", err, stdout)
			}
			if response.Data.ID != "version-1" {
				t.Fatalf("expected version-1, got %s", stdout)
			}
			got := map[string]string{}
			for _, item := range response.Included {
				got[item.ID] = item.Attributes.State
			}
			if len(got) != len(test.wantIncluded) {
				t.Fatalf("expected included %v, got %s", test.wantIncluded, stdout)
			}
			for id, state := range test.wantIncluded {
				if got[id] != state {
					t.Fatalf("expected included %s in state %s, got %s", id, state, stdout)
				}
			}
			if test.wantIncluded != nil && response.Data.Relationships["externalBetaRelease"].Data.ID != "external-1" {
				t.Fatalf("expected the externalBetaRelease linkage in data.relationships, got %s", stdout)
			}
		})
	}
}

func TestBackgroundAssetsVersionsViewRejectsUnknownInclude(t *testing.T) {
	assertUsageExitWithDeps(t, nil,
		[]string{"background-assets", "versions", "view", "--version-id", "version-1", "--include", "betaRelease"},
		`--include must be a comma-separated list of: backgroundAsset, internalBetaRelease, externalBetaRelease, appStoreRelease, assetFile, manifestFile (unknown value "betaRelease")`)
}
