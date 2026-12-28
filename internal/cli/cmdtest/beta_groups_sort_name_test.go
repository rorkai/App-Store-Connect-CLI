package cmdtest

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// TestBetaGroupsListSortPropagates proves --sort reaches the API.
func TestBetaGroupsListSortPropagates(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaGroups", "filter[app]=app-1", "sort=-createdDate"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))

	stdout, stderr := runBetaGroupsList(t, reg, "--app", "app-1", "--sort", "-createdDate")

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"data":[]`) {
		t.Fatalf("expected empty data envelope, got %q", stdout)
	}
}

// TestBetaGroupsListGlobalNameAndSortPropagate proves --name and --sort reach
// the global endpoint together.
func TestBetaGroupsListGlobalNameAndSortPropagate(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaGroups", "filter[name]=QA Testers", "sort=name"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))

	_, stderr := runBetaGroupsList(t, reg, "--global", "--name", "QA Testers", "--sort", "name")

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}

// TestBetaGroupsListNameFilterUsesTopLevelEndpoint proves --name routes the
// app-scoped lookup through the endpoint that supports filter[name], and that
// a name typed with ASCII spaces finds Apple's default group, whose name has a
// non-breaking space, with one extra lookup and no extra request on an exact match.
func TestBetaGroupsListNameFilterUsesTopLevelEndpoint(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	const appGroups = `{"data":[` +
		`{"type":"betaGroups","id":"bg-default","attributes":{"name":"App\u00a0Store Connect Users"}},` +
		`{"type":"betaGroups","id":"bg-qa","attributes":{"name":"QA"}}]}`
	const nbspGroup = `{"data":[{"type":"betaGroups","id":"bg-default","attributes":{"name":"App\u00a0Store Connect Users"}}]}`

	type request struct{ path, name, body string }
	tests := []struct {
		name       string
		nameFlag   string
		args       []string
		requests   []request
		wantStdout string
	}{
		{
			name:     "exact match makes no extra request",
			nameFlag: "Beta Testers",
			requests: []request{
				{"/v1/betaGroups", "Beta Testers", `{"data":[{"type":"betaGroups","id":"bg-1","attributes":{"name":"Beta Testers"}}]}`},
			},
			wantStdout: `"id":"bg-1"`,
		},
		{
			name:     "ASCII spaces resolve the NBSP-named group",
			nameFlag: "app store connect users",
			requests: []request{
				{"/v1/betaGroups", "app store connect users", `{"data":[]}`},
				{"/v1/apps/app-1/betaGroups", "", appGroups},
				{"/v1/betaGroups", "App\u00a0Store Connect Users", nbspGroup},
			},
			wantStdout: `"id":"bg-default"`,
		},
		{
			// Apple reads the comma as OR and would answer with "QA".
			name:     "a name with a comma selects that group by ID",
			nameFlag: "QA,Family",
			requests: []request{
				{"/v1/apps/app-1/betaGroups", "", `{"data":[{"type":"betaGroups","id":"bg-qa","attributes":{"name":"QA"}},{"type":"betaGroups","id":"bg-both","attributes":{"name":"QA,Family"}}]}`},
				{"/v1/betaGroups", "id:bg-both", `{"data":[{"type":"betaGroups","id":"bg-both","attributes":{"name":"QA,Family"}}]}`},
			},
			wantStdout: `"id":"bg-both"`,
		},
		{
			name:     "another --id excludes the group whose name has a comma",
			nameFlag: "QA,Family",
			args:     []string{"--id", "bg-qa"},
			requests: []request{
				{"/v1/apps/app-1/betaGroups", "", `{"data":[{"type":"betaGroups","id":"bg-qa","attributes":{"name":"QA"}},{"type":"betaGroups","id":"bg-both","attributes":{"name":"QA,Family"}}]}`},
			},
			wantStdout: `"data":[]`,
		},
		{
			name:     "a list of names still filters by each name",
			nameFlag: "QA,Beta",
			requests: []request{
				{"/v1/apps/app-1/betaGroups", "", appGroups},
				{"/v1/betaGroups", "QA,Beta", `{"data":[{"type":"betaGroups","id":"bg-qa","attributes":{"name":"QA"}}]}`},
			},
			wantStdout: `"id":"bg-qa"`,
		},
		{
			name:     "every spelling is tried when a filter excludes the exact one",
			nameFlag: "QA Team",
			args:     []string{"--internal"},
			requests: []request{
				{"/v1/betaGroups", "QA Team", `{"data":[]}`},
				{"/v1/apps/app-1/betaGroups", "", `{"data":[{"type":"betaGroups","id":"bg-external","attributes":{"name":"QA Team"}},{"type":"betaGroups","id":"bg-internal","attributes":{"name":"QA\u00a0Team","isInternalGroup":true}}]}`},
				{"/v1/betaGroups", "QA Team,QA\u00a0Team", `{"data":[{"type":"betaGroups","id":"bg-internal","attributes":{"name":"QA\u00a0Team","isInternalGroup":true}}]}`},
			},
			wantStdout: `"id":"bg-internal"`,
		},
		{
			name:     "no match prints the empty envelope after one lookup",
			nameFlag: "Missing Group",
			requests: []request{
				{"/v1/betaGroups", "Missing Group", `{"data":[]}`},
				{"/v1/apps/app-1/betaGroups", "", appGroups},
			},
			wantStdout: `"data":[]`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			for _, want := range test.requests {
				query := []string{"fields[betaGroups]=name", "limit=200"}
				if want.path == "/v1/betaGroups" {
					query = []string{"filter[app]=app-1", "filter[name]=" + want.name}
					if id, ok := strings.CutPrefix(want.name, "id:"); ok {
						query[1] = "filter[id]=" + id
					}
					if slices.Contains(test.args, "--internal") {
						query = append(query, "filter[isInternalGroup]=true")
					}
				}
				reg.Register(asctest.GET(want.path, query...), asctest.JSON(http.StatusOK, want.body))
			}

			stdout, stderr := runBetaGroupsList(t, reg, append([]string{"--app", "app-1", "--name", test.nameFlag, "--output", "json"}, test.args...)...)

			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
			if count := len(reg.Requests()); count != len(test.requests) {
				t.Fatalf("made %d requests, want %d", count, len(test.requests))
			}
			if !strings.Contains(stdout, test.wantStdout) {
				t.Fatalf("stdout = %q, want %s", stdout, test.wantStdout)
			}
		})
	}
}

// TestBetaGroupsListInvalidSortIsUsageError proves an unsupported --sort value
// fails with a usage error that lists the valid values.
func TestBetaGroupsListInvalidSortIsUsageError(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	assertUsageExitWithDeps(
		t,
		nil,
		[]string{"testflight", "groups", "list", "--app", "app-1", "--sort", "nope"},
		"--sort must be one of: name, -name, createdDate, -createdDate, publicLinkEnabled, -publicLinkEnabled, publicLinkLimit, -publicLinkLimit",
	)
}

// TestBetaGroupsListBlankSortAndNameAreUsageErrors proves an explicitly blank
// --name or --sort is reported instead of quietly widening the listing.
func TestBetaGroupsListBlankSortAndNameAreUsageErrors(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	tests := []struct {
		args    []string
		wantErr string
	}{
		{[]string{"testflight", "groups", "list", "--app", "app-1", "--sort", ""}, "--sort cannot be empty"},
		{[]string{"testflight", "groups", "list", "--app", "app-1", "--sort", "   "}, "--sort cannot be empty"},
		{[]string{"testflight", "groups", "list", "--app", "app-1", "--name", ""}, "--name cannot be empty"},
		{[]string{"testflight", "groups", "list", "--app", "app-1", "--name", "   "}, "--name cannot be empty"},
	}
	for _, test := range tests {
		assertUsageExitWithDeps(t, nil, test.args, test.wantErr)
	}
}

// TestBetaGroupsListSortAndNameRejectedWithBuildID proves the membership lookup
// does not silently ignore query flags it cannot honor.
func TestBetaGroupsListSortAndNameRejectedWithBuildID(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	tests := [][]string{
		{"testflight", "groups", "list", "--build-id", "build-1", "--sort", "name"},
		{"testflight", "groups", "list", "--build-id", "build-1", "--name", "Beta Testers"},
	}
	for _, args := range tests {
		assertUsageExitWithDeps(t, nil, args, "Error: "+args[5]+" cannot be used with --build-id")
	}
}
