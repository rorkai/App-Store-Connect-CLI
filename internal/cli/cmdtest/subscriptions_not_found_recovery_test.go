package cmdtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

func TestSubscriptionsReadNotFoundNamesSelectorAndNextCommand(t *testing.T) {
	for _, test := range []struct {
		name     string
		args     []string
		path     string
		wantHint string
	}{
		{
			name:     "list by group",
			args:     []string{"subscriptions", "list", "--group-id", "missing-1"},
			path:     "/v1/subscriptionGroups/missing-1/subscriptions",
			wantHint: "asc subscriptions groups list --app APP_ID --paginate --output json",
		},
		{
			name:     "list by group paginate",
			args:     []string{"subscriptions", "list", "--group-id", "missing-1", "--paginate"},
			path:     "/v1/subscriptionGroups/missing-1/subscriptions",
			wantHint: "asc subscriptions groups list --app APP_ID --paginate --output json",
		},
		{
			name:     "review screenshot by ID",
			args:     []string{"subscriptions", "review", "screenshots", "view", "--screenshot-id", "missing-1"},
			path:     "/v1/subscriptionAppStoreReviewScreenshots/missing-1",
			wantHint: "asc subscriptions review screenshots view --subscription-id SUB_ID",
		},
		{
			name:     "review screenshot by subscription",
			args:     []string{"subscriptions", "review", "screenshots", "view", "--subscription-id", "8000000001"},
			path:     "/v1/subscriptions/8000000001/appStoreReviewScreenshot",
			wantHint: "asc subscriptions list --app APP_ID --paginate --output json",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			// Each path starts with the resource Apple reports as missing: /v1/{type}/{id}.
			segments := strings.Split(test.path, "/")
			notFoundBody := fmt.Sprintf(`{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type '%s' with id '%s'"}]}`, segments[2], segments[3])
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Path != test.path {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
				}
				return jsonHTTPResponse(http.StatusNotFound, notFoundBody), nil
			}))

			stdout, stderr, code := runWithDeps(t, client, append([]string{"--error-format", "json"}, test.args...)...)

			if code != cmd.ExitNotFound || stdout != "" {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			var envelope struct {
				Error struct {
					Type string `json:"type"`
					Hint string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("decode stderr %q: %v", stderr, err)
			}
			if envelope.Error.Type != "resource_not_found" || !strings.Contains(envelope.Error.Hint, test.wantHint) {
				t.Fatalf("error = %+v, want resource_not_found with hint containing %q", envelope.Error, test.wantHint)
			}
		})
	}
}
