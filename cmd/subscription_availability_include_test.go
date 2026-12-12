package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestSubscriptionAvailabilityInclude(t *testing.T) {
	for _, tc := range []struct{ selector, path string }{
		{"--subscription-id 123", "/v1/subscriptions/123/subscriptionAvailability"},
		{"--availability-id 456", "/v1/subscriptionAvailabilities/456"},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			result := runSubscriptionPricingCommand(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.RequestURI() != tc.path+"?include=availableTerritories" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				fmt.Fprint(w, `{"data":{"type":"subscriptionAvailabilities","id":"456"},"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{}}`)
			}, strings.Fields("subscriptions pricing availability view "+tc.selector+" --include availableTerritories --output json")...)
			if result.exitCode != 0 {
				t.Fatalf("exit %d: %s", result.exitCode, result.stderr)
			}
			var response struct{ Included []struct{ ID string } }
			if err := json.Unmarshal([]byte(result.stdout), &response); err != nil || len(response.Included) != 1 || response.Included[0].ID != "USA" {
				t.Fatalf("expected an included territory, got %s (%v)", result.stdout, err)
			}
		})
	}
}
