package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestXcodeCloudRunChecksWorkflowIDBelongsToApp(t *testing.T) {
	for _, test := range []struct {
		name, relationships, wantErr string
	}{
		{"own workflow", `{"product":{"data":{"type":"ciProducts","id":"product-1"}}}`, ""},
		{"workflow of another app", `{"product":{"data":{"type":"ciProducts","id":"other"}}}`, `workflow "wf-1" does not belong to app "123456789"`},
		{"product of another type", `{"product":{"data":{"type":"apps","id":"product-1"}}}`, "does not name the workflow's product"},
		{"response without the product", `{}`, "does not name the workflow's product"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/ciProducts", "filter[app]=123456789", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"ciProducts","id":"product-1"}]}`))
			reg.Register(asctest.GET("/v1/ciWorkflows/wf-1", "include=product"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"ciWorkflows","id":"wf-1","attributes":{"name":"CI"},"relationships":`+test.relationships+`}}`))
			if test.wantErr == "" {
				reg.Register(asctest.POST("/v1/ciBuildRuns").JSONBody(`{"data":{"type":"ciBuildRuns","relationships":{"workflow":{"data":{"type":"ciWorkflows","id":"wf-1"}},"sourceBranchOrTag":{"data":{"type":"scmGitReferences","id":"ref-1"}}}}}`),
					asctest.JSON(http.StatusCreated, `{"data":{"type":"ciBuildRuns","id":"run-1"}}`))
			}
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "xcode-cloud", "run", "--app", "123456789", "--workflow-id", "wf-1", "--git-reference-id", "ref-1")
			if test.wantErr == "" {
				if code != 0 || !strings.Contains(stdout, `"buildRunId":"run-1"`) {
					t.Fatalf("code=%d stdout=%q stderr=%q, want a started build", code, stdout, stderr)
				}
			} else if code != 1 || stdout != "" || !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("code=%d stdout=%q stderr=%q, want %q", code, stdout, stderr, test.wantErr)
			}
		})
	}
}

func TestXcodeCloudListsAcceptProductAndAppSelectors(t *testing.T) {
	const runs, workflows = "/v1/ciProducts/product-1/buildRuns", "/v1/ciProducts/product-1/workflows"
	for _, test := range []struct {
		name, collection, resource string
		args                       []string
		lookup                     bool
	}{
		{"workflows by product", workflows, "ciWorkflows", []string{"workflows", "list", "--product-id", "product-1"}, false},
		{"runs by product", runs, "ciBuildRuns", []string{"build-runs", "list", "--product-id", "product-1"}, false},
		{"runs by app", runs, "ciBuildRuns", []string{"build-runs", "list", "--app", "123456789"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			// A configured app must not replace the product the caller named.
			t.Setenv("ASC_APP_ID", "999")
			reg := asctest.NewRegistry(t)
			if test.lookup {
				reg.Register(asctest.GET("/v1/ciProducts", "filter[app]=123456789", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"ciProducts","id":"product-1"}]}`))
			}
			reg.Register(asctest.GET(test.collection, "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"`+test.resource+`","id":"first"}],"links":{"next":"`+asc.BaseURL+test.collection+`?cursor=next"}}`))
			reg.Register(asctest.GET(test.collection, "cursor=next"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"`+test.resource+`","id":"second"}]}`))
			args := append(append([]string{"xcode-cloud"}, test.args...), "--paginate")
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code != 0 || !strings.Contains(stdout, `"id":"first"`) || !strings.Contains(stdout, `"id":"second"`) {
				t.Fatalf("code=%d stdout=%q stderr=%q, want both pages", code, stdout, stderr)
			}
		})
	}
}

func TestXcodeCloudListSelectorsRejectBlankAndConflictingValues(t *testing.T) {
	t.Setenv("ASC_APP_ID", "999")
	for _, test := range []struct {
		wantErr string
		args    []string
	}{
		{"--product-id must not be empty", []string{"workflows", "list", "--product-id", ""}},
		{"--app and --product-id are mutually exclusive", []string{"workflows", "list", "--product-id", "product-1", "--app", "123456789"}},
		{"--product-id must not be empty", []string{"build-runs", "list", "--product-id", ""}},
		{"--workflow-id must not be empty", []string{"build-runs", "list", "--workflow-id", ""}},
		{"--workflow-id, --product-id, and --app are mutually exclusive", []string{"build-runs", "list", "--workflow-id", "wf-1", "--app", "123456789"}},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), append([]string{"xcode-cloud"}, test.args...)...)
			if code != 2 || !strings.Contains(stderr, test.wantErr) || stdout != "" || len(reg.Requests()) != 0 {
				t.Fatalf("code=%d stdout=%q stderr=%q requests=%d, want a usage error before any request", code, stdout, stderr, len(reg.Requests()))
			}
		})
	}
}
