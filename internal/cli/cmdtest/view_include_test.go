package cmdtest

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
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
			included: `[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}]`,
		},
		{
			name:     "price schedule by ID",
			args:     []string{"pricing", "schedule", "view", "--id", "123", "--include", "app"},
			request:  "/v1/appPriceSchedules/123?include=app",
			response: `"type":"appPriceSchedules","id":"123"`,
			included: `[{"type":"apps","id":"123","attributes":{"name":"Demo"}}]`,
		},
		{
			name:     "beta group",
			args:     []string{"testflight", "groups", "view", "--id", "group-1", "--include", "app,builds"},
			request:  "/v1/betaGroups/group-1?include=app%2Cbuilds",
			response: `"type":"betaGroups","id":"group-1","attributes":{"name":"Beta"}`,
			included: `[{"type":"apps","id":"123","attributes":{"name":"Demo"}}]`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests []string
			installScreenshotsListTestClient(t, func(w http.ResponseWriter, req *http.Request) {
				requests = append(requests, req.URL.RequestURI())
				writeScreenshotsListJSON(t, w, `{"data":{`+tt.response+`},"included":`+tt.included+`,"links":{}}`)
			})

			stdout, stderr, err := runRootCommand(t, append(tt.args, "--output", "json"))
			if err != nil || len(requests) != 1 || requests[0] != tt.request {
				t.Fatalf("requests = %v, want %s; err = %v, stderr = %q", requests, tt.request, err, stderr)
			}
			var got struct{ Included any }
			var want any
			if err := errors.Join(json.Unmarshal([]byte(stdout), &got), json.Unmarshal([]byte(tt.included), &want)); err != nil {
				t.Fatalf("decode %q: %v", stdout, err)
			}
			if !reflect.DeepEqual(got.Included, want) {
				t.Fatalf("included = %v, want %v", got.Included, want)
			}

			for value, want := range map[string]string{"nope": "--include must be one of: app, ", "": "--include must not be empty"} {
				tt.args[len(tt.args)-1] = value
				assertUsageExit(t, tt.args, want)
			}
			if len(requests) != 1 {
				t.Fatalf("refused includes were sent: %v", requests)
			}
		})
	}
}
