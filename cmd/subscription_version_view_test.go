package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestSubscriptionVersionViewWithPaginate(t *testing.T) {
	for _, tc := range []struct{ args, resource string }{
		{"subscriptions versions view --id v1", "subscriptionVersions"},
		{"subscriptions groups versions view --version-id v1", "subscriptionGroupVersions"},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			result := runSubscriptionPricingCommand(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/"+tc.resource+"/v1?include=localizations" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				fmt.Fprintf(w, `{"data":{"type":%q,"id":"v1","attributes":{"version":1}},"links":{}}`, tc.resource)
			}, strings.Fields(tc.args+" --paginate --include localizations --output json")...)
			if result.exitCode != 0 || !strings.Contains(result.stderr, "--paginate") {
				t.Fatalf("exit %d, stderr %q", result.exitCode, result.stderr)
			}
			var response struct{ Data struct{ ID, Type string } }
			if err := json.Unmarshal([]byte(result.stdout), &response); err != nil || response.Data.ID != "v1" || response.Data.Type != tc.resource {
				t.Fatalf("expected a single version, got %s (error %v)", result.stdout, err)
			}
		})
	}
}
