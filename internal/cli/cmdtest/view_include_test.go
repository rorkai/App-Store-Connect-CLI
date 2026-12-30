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
		{
			name:     "pre-release version",
			args:     []string{"testflight", "pre-release", "view", "--id", "r-1", "--include", "app"},
			request:  "/v1/preReleaseVersions/r-1?include=app",
			response: `"type":"preReleaseVersions","id":"r-1","attributes":{}`,
			included: `[{"type":"apps","id":"i-1"}]`,
		},
		{
			name:     "tester",
			args:     []string{"testflight", "testers", "view", "--id", "r-1", "--include", "apps,betaGroups"},
			request:  "/v1/betaTesters/r-1?include=apps%2CbetaGroups",
			response: `"type":"betaTesters","id":"r-1","attributes":{}`,
			included: `[{"type":"betaGroups","id":"i-1"}]`,
		},
		{
			name:     "category",
			args:     []string{"categories", "view", "--category-id", "r-1", "--include", "subcategories,parent"},
			request:  "/v1/appCategories/r-1?include=subcategories%2Cparent",
			response: `"type":"appCategories","id":"r-1","attributes":{}`,
			included: `[{"type":"appCategories","id":"i-1"}]`,
		},
		{
			name:     "product",
			args:     []string{"xcode-cloud", "products", "view", "--id", "r-1", "--include", "app,primaryRepositories"},
			request:  "/v1/ciProducts/r-1?include=app%2CprimaryRepositories",
			response: `"type":"ciProducts","id":"r-1","attributes":{}`,
			included: `[{"type":"apps","id":"i-1"}]`,
		},
		{
			name:     "workflow",
			args:     []string{"xcode-cloud", "workflows", "view", "--id", "r-1", "--include", "product,macOsVersion"},
			request:  "/v1/ciWorkflows/r-1?include=product%2CmacOsVersion",
			response: `"type":"ciWorkflows","id":"r-1","attributes":{}`,
			included: `[{"type":"ciProducts","id":"i-1"}]`,
		},
		{
			name:     "build run",
			args:     []string{"xcode-cloud", "build-runs", "view", "--id", "r-1", "--include", "sourceBranchOrTag"},
			request:  "/v1/ciBuildRuns/r-1?include=sourceBranchOrTag",
			response: `"type":"ciBuildRuns","id":"r-1","attributes":{}`,
			included: `[{"type":"scmGitReferences","id":"i-1"}]`,
		},
		{
			name:     "build action",
			args:     []string{"xcode-cloud", "actions", "view", "--id", "r-1", "--include", "buildRun"},
			request:  "/v1/ciBuildActions/r-1?include=buildRun",
			response: `"type":"ciBuildActions","id":"r-1","attributes":{}`,
			included: `[{"type":"ciBuildRuns","id":"i-1"}]`,
		},
		{
			name:     "macOS version",
			args:     []string{"xcode-cloud", "macos-versions", "view", "--id", "r-1", "--include", "xcodeVersions"},
			request:  "/v1/ciMacOsVersions/r-1?include=xcodeVersions",
			response: `"type":"ciMacOsVersions","id":"r-1","attributes":{}`,
			included: `[{"type":"ciXcodeVersions","id":"i-1","attributes":{}}]`,
		},
		{
			name:     "Xcode version",
			args:     []string{"xcode-cloud", "xcode-versions", "view", "--id", "r-1", "--include", "macOsVersions"},
			request:  "/v1/ciXcodeVersions/r-1?include=macOsVersions",
			response: `"type":"ciXcodeVersions","id":"r-1","attributes":{}`,
			included: `[{"type":"ciMacOsVersions","id":"i-1","attributes":{}}]`,
		},
		{
			name:     "repository",
			args:     []string{"xcode-cloud", "scm", "repositories", "view", "--id", "r-1", "--include", "defaultBranch"},
			request:  "/v1/scmRepositories/r-1?include=defaultBranch",
			response: `"type":"scmRepositories","id":"r-1","attributes":{}`,
			included: `[{"type":"scmGitReferences","id":"i-1"}]`,
		},
		{
			name:     "git reference",
			args:     []string{"xcode-cloud", "scm", "git-references", "view", "--id", "r-1", "--include", "repository"},
			request:  "/v1/scmGitReferences/r-1?include=repository",
			response: `"type":"scmGitReferences","id":"r-1","attributes":{}`,
			included: `[{"type":"scmRepositories","id":"i-1"}]`,
		},
		{
			name:     "pull request",
			args:     []string{"xcode-cloud", "scm", "pull-requests", "view", "--id", "r-1", "--include", "repository"},
			request:  "/v1/scmPullRequests/r-1?include=repository",
			response: `"type":"scmPullRequests","id":"r-1","attributes":{}`,
			included: `[{"type":"scmRepositories","id":"i-1"}]`,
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

			for value, want := range map[string]string{"nope": "--include must be one of: ", "": "--include must not be empty"} {
				tt.args[len(tt.args)-1] = value
				assertUsageExit(t, tt.args, want)
			}
			if len(requests) != 1 {
				t.Fatalf("refused includes were sent: %v", requests)
			}
		})
	}
}
