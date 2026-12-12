package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestPlacementSwapRelationshipFailures(t *testing.T) {
	for _, test := range []struct {
		media, flag string
		exit        int
		hint        string
	}{
		{"IMAGE", "--video-id", ExitUsage, "--image-id"},
		{"VIDEO", "--image-id", ExitUsage, "--video-id"},
		{"IMAGE", "--image-id", ExitConflict, "asc asset-library placements view"},
	} {
		t.Run(test.media+test.flag, func(t *testing.T) {
			resetReportFlags(t)
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key := r.Method + " " + r.URL.Path
				requests = append(requests, key)
				w.Header().Set("Content-Type", "application/json")
				switch key {
				case "GET /v1/appAssetLibraryPlacements/old":
					fmt.Fprintf(w, `{"data":{"id":"old","type":"appAssetLibraryPlacements","attributes":{"mediaType":"%s","placementGroup":"DEFAULT_PROFILE","placementType":"PRODUCT_PAGE_HEADER_ASSET"}}}`, test.media)
				case "POST /v1/appAssetLibraryPlacements":
					w.WriteHeader(http.StatusConflict)
					fmt.Fprint(w, `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"Invalid relationship","detail":"The relationship is invalid."}]}`)
				default:
					t.Errorf("unexpected request %s", key)
					w.WriteHeader(400)
				}
			}))
			defer server.Close()
			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))
			stdout, stderr := captureCommandOutput(t, func() {
				code := Run([]string{"--error-format", "json", "asset-library", "placements", "swap", "--version-localization-id", "loc", "--placement-id", "old", test.flag, "new", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET", "--confirm"}, "test")
				if code != test.exit {
					t.Errorf("exit %d, want %d", code, test.exit)
				}
			})
			want := "GET /v1/appAssetLibraryPlacements/old"
			if test.exit == ExitConflict {
				want += ",POST /v1/appAssetLibraryPlacements"
			}
			if strings.Join(requests, ",") != want {
				t.Errorf("requests %v, want %s", requests, want)
			}
			var result struct{ Error jsonError }
			if stdout != "" || json.Unmarshal([]byte(stderr), &result) != nil || !strings.Contains(result.Error.Hint, test.hint) || (test.exit == ExitConflict && result.Error.HTTPStatus != 409) {
				t.Errorf("stdout %q, stderr %q, want %q", stdout, stderr, test.hint)
			}
		})
	}
}
