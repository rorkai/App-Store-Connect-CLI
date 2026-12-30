package cmdtest

import (
	"net/http"
	"strings"
	"testing"
)

func TestViewIncludesRelatedResources(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		request  string
		response string
		included string
	}{
		{
			name:     "price schedule by app",
			args:     []string{"pricing", "schedule", "view", "--app", "123", "--include", "baseTerritory,manualPrices"},
			request:  "/v1/apps/123/appPriceSchedule?include=baseTerritory%2CmanualPrices",
			response: `"type":"appPriceSchedules","id":"123"`,
			included: `"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}]`,
		},
		{
			name:     "price schedule by ID",
			args:     []string{"pricing", "schedule", "view", "--id", "123", "--include", "app"},
			request:  "/v1/appPriceSchedules/123?include=app",
			response: `"type":"appPriceSchedules","id":"123"`,
			included: `"included":[{"type":"apps","id":"123","attributes":{"name":"Demo"}}]`,
		},
		{
			name:     "beta group",
			args:     []string{"testflight", "groups", "view", "--id", "group-1", "--include", "app,builds"},
			request:  "/v1/betaGroups/group-1?include=app%2Cbuilds",
			response: `"type":"betaGroups","id":"group-1","attributes":{"name":"Beta"}`,
			included: `"included":[{"type":"apps","id":"123","attributes":{"name":"Demo"}}]`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests []string
			installScreenshotsListTestClient(t, func(w http.ResponseWriter, req *http.Request) {
				requests = append(requests, req.URL.RequestURI())
				writeScreenshotsListJSON(t, w, `{"data":{`+tt.response+`},`+tt.included+`,"links":{}}`)
			})

			stdout, stderr, err := runRootCommand(t, append(tt.args, "--output", "json"))
			if err != nil || len(requests) != 1 || requests[0] != tt.request || !strings.Contains(stdout, tt.included) {
				t.Fatalf("requests = %v, want %s; err = %v, stdout = %q, stderr = %q", requests, tt.request, err, stdout, stderr)
			}

			tt.args[len(tt.args)-1] = "nope"
			if _, stderr, err := runRootCommand(t, tt.args); !isUsageClassError(err) || !strings.Contains(stderr, "--include must be one of") || len(requests) != 1 {
				t.Fatalf("unsupported include: requests = %v, err = %v, stderr = %q", requests, err, stderr)
			}
		})
	}
}
