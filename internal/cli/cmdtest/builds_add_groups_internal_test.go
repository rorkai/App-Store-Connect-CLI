package cmdtest

import (
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func assertBuildsRequestOrder(t *testing.T, reg *asctest.Registry, want ...string) {
	t.Helper()
	var got []string
	for _, req := range reg.Requests() {
		got = append(got, req.Method+" "+req.URL.Path)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("requests = %q, want %q", got, want)
	}
}

func registerAddGroupsLookups(reg *asctest.Registry, groupsBody string) {
	reg.Register(asctest.GET("/v1/builds/build-1/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/apps/app-1/betaGroups", "limit=200"), asctest.JSON(http.StatusOK, groupsBody))
}

// registerGroupTester stubs the read of one tester after a build was assigned.
func registerGroupTester(reg *asctest.Registry, groupID string) {
	reg.Register(asctest.GET("/v1/betaGroups/"+groupID+"/relationships/betaTesters", "limit=1"), asctest.JSON(http.StatusOK, `{"data":[{"type":"betaTesters","id":"tester-1"}]}`))
}

func TestBuildsAddGroupsInternalGroupAddsGroup(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	registerAddGroupsLookups(reg, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Friends & Family","isInternalGroup":true}}]}`)
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","expired":false,"usesNonExemptEncryption":false}}}`))
	registerGroupTester(reg, "group-internal")
	registerAddGroupsPost(reg, "group-internal")

	stdout, stderr, err := runCommand(t, []string{"builds", "add-groups", "--build-id", "build-1", "--group", "group-internal"})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	assertBuildsRequestOrder(t, reg,
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
		"GET /v1/builds/build-1",
		"POST /v1/builds/build-1/relationships/betaGroups",
		"GET /v1/betaGroups/group-internal/relationships/betaTesters",
	)
	if !strings.Contains(stdout, `"groupIds":["group-internal"]`) {
		t.Fatalf("expected internal group in output, got %q", stdout)
	}
	if !strings.Contains(stderr, "Successfully added 1 group(s) to build build-1") {
		t.Fatalf("expected success message, got %q", stderr)
	}
}

func TestBuildsAddGroupsAddsMixedInternalAndExternalGroups(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	registerAddGroupsLookups(reg, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Friends & Family","isInternalGroup":true}},{"type":"betaGroups","id":"group-external","attributes":{"name":"External QA","isInternalGroup":false,"publicLinkEnabled":true}}]}`)
	registerGroupTester(reg, "group-internal")
	registerAddGroupsExternalPreflight(reg, "READY_FOR_BETA_TESTING")
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-internal"},{"type":"betaGroups","id":"group-external"}]}`),
		asctest.JSON(http.StatusNoContent, ""))

	stdout, stderr, err := runCommand(t, []string{
		"builds", "add-groups",
		"--build-id", "build-1",
		"--group", "group-internal,group-external",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	assertBuildsRequestOrder(t, reg,
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
		"GET /v1/builds/build-1",
		"GET /v1/builds/build-1/buildBetaDetail",
		"POST /v1/builds/build-1/relationships/betaGroups",
		"GET /v1/betaGroups/group-internal/relationships/betaTesters",
	)
	if !strings.Contains(stdout, `"groupIds":["group-internal","group-external"]`) {
		t.Fatalf("expected both groups in output, got %q", stdout)
	}
	if !strings.Contains(stderr, "Successfully added 2 group(s) to build build-1") {
		t.Fatalf("expected success message, got %q", stderr)
	}
}

func TestBuildsAddGroupsNotesGroupsWithoutTesters(t *testing.T) {
	const addTester = "asc testflight testers add --app \"app-1\" --email EMAIL --group \"group-1\""
	for _, test := range []struct {
		name, attributes string
		status           int
		testers          string
		wantNote         string
	}{
		{name: "external without testers", attributes: `"name":"QA"`, status: http.StatusOK, testers: `{"data":[]}`, wantNote: `Note: group "QA" has no testers, so nobody can install the build through it. Add one with ` + addTester + "\n"},
		{name: "internal without testers", attributes: `"name":"QA","isInternalGroup":true`, status: http.StatusOK, testers: `{"data":[]}`, wantNote: addTester + " (only members of your App Store Connect team can join an internal group)\n"},
		{name: "external with a tester", attributes: `"name":"QA"`, status: http.StatusOK, testers: `{"data":[{"type":"betaTesters","id":"tester-1"}]}`},
		{name: "testers unreadable", attributes: `"name":"QA"`, status: http.StatusForbidden, testers: `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden"}]}`},
		{name: "public link", attributes: `"name":"QA","publicLinkEnabled":true`},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			registerAddGroupsLookups(reg, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{`+test.attributes+`}}]}`)
			if strings.Contains(test.attributes, "isInternalGroup") {
				reg.Register(asctest.GET("/v1/builds/build-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","expired":false,"usesNonExemptEncryption":false}}}`))
			} else {
				registerAddGroupsExternalPreflight(reg, "READY_FOR_BETA_TESTING")
			}
			registerAddGroupsPost(reg, "group-1")
			if test.status != 0 {
				reg.Register(asctest.GET("/v1/betaGroups/group-1/relationships/betaTesters", "limit=1"), asctest.JSON(test.status, test.testers))
			}

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "builds", "add-groups", "--build-id", "build-1", "--group", "group-1", "--output", "json")
			if err != nil || !strings.Contains(stdout, `"groupIds":["group-1"]`) {
				t.Fatalf("stdout = %q, stderr = %q, err = %v", stdout, stderr, err)
			}
			if !strings.Contains(stderr, test.wantNote) || strings.Contains(stderr, "has no testers") != (test.wantNote != "") {
				t.Fatalf("stderr = %q, want note %q", stderr, test.wantNote)
			}
		})
	}
}

func TestBuildsAddGroupsSkipInternalAddsOnlyExternalGroups(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	registerAddGroupsLookups(reg, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Friends & Family","isInternalGroup":true}},{"type":"betaGroups","id":"group-external","attributes":{"name":"External QA","isInternalGroup":false,"publicLinkEnabled":true}}]}`)
	registerAddGroupsExternalPreflight(reg, "READY_FOR_BETA_TESTING")
	registerAddGroupsPost(reg, "group-external")

	stdout, stderr, err := runCommand(t, []string{
		"builds", "add-groups",
		"--build-id", "build-1",
		"--group", "group-internal,group-external",
		"--skip-internal",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	assertBuildsRequestOrder(t, reg,
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
		"GET /v1/builds/build-1",
		"GET /v1/builds/build-1/buildBetaDetail",
		"POST /v1/builds/build-1/relationships/betaGroups",
	)
	if !strings.Contains(stdout, `"groupIds":["group-external"]`) {
		t.Fatalf("expected only external group in output, got %q", stdout)
	}
	if !strings.Contains(stderr, `Skipped internal group "Friends & Family"`) {
		t.Fatalf("expected skipped internal group message, got %q", stderr)
	}
}

func TestBuildsAddGroupsSkipInternalWithOnlyInternalGroupsIsNoOp(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	registerAddGroupsLookups(reg, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Friends & Family","isInternalGroup":true}}]}`)

	stdout, stderr, err := runCommand(t, []string{
		"builds", "add-groups",
		"--build-id", "build-1",
		"--group", "group-internal",
		"--skip-internal",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	assertBuildsRequestOrder(t, reg,
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
	)
	if !strings.Contains(stdout, `"groupIds":[]`) {
		t.Fatalf("expected empty group list output, got %q", stdout)
	}
	if !strings.Contains(stderr, "No groups to add for build build-1 after applying filters") {
		t.Fatalf("expected no-op message, got %q", stderr)
	}
}

func TestBuildsAddGroupsTriesTrailingCommaNameFirst(t *testing.T) {
	for _, test := range []struct{ groups, want string }{
		{`{"type":"betaGroups","id":"group-2","attributes":{"name":"QA"}},{"type":"betaGroups","id":"group-3","attributes":{"name":"QA,"}}`, `"groupIds":["group-3"]`},
		{`{"type":"betaGroups","id":"group-2","attributes":{"name":"QA"}}`, `"groupIds":["group-2"]`},
	} {
		reg := asctest.NewRegistry(t)
		registerAddGroupsLookups(reg, `{"data":[`+test.groups+`]}`)
		registerAddGroupsExternalPreflight(reg, "READY_FOR_BETA_TESTING")
		stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "builds", "add-groups", "--build-id", "build-1", "--group", "QA,", "--dry-run", "--output", "json")
		if err != nil || !strings.Contains(stdout, test.want) {
			t.Fatalf("stdout = %q, stderr = %q, err = %v, want %s", stdout, stderr, err, test.want)
		}
	}
}

func TestBuildsRemoveGroupsResolvesNames(t *testing.T) {
	const groupsBody = `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External Testers"}},{"type":"betaGroups","id":"group-2","attributes":{"name":"QA"}},{"type":"betaGroups","id":"group-3","attributes":{"name":"QA,"}}]}`

	for _, test := range []struct{ group, wantData, wantIDs string }{
		{"external testers,group-2", `{"type":"betaGroups","id":"group-1"},{"type":"betaGroups","id":"group-2"}`, `["group-1","group-2"]`},
		{"group-1,,group-2,", `{"type":"betaGroups","id":"group-1"},{"type":"betaGroups","id":"group-2"}`, `["group-1","group-2"]`},
		{"QA,", `{"type":"betaGroups","id":"group-3"}`, `["group-3"]`},
	} {
		reg := asctest.NewRegistry(t)
		registerAddGroupsLookups(reg, groupsBody)
		reg.Register(asctest.DELETE("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[`+test.wantData+`]}`), asctest.JSON(http.StatusNoContent, ""))
		stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "builds", "remove-groups", "--build-id", "build-1", "--group", test.group, "--confirm", "--output", "json")
		if err != nil {
			t.Fatalf("remove %q failed: %v; stderr %q", test.group, err, stderr)
		}
		if !strings.Contains(stdout, `"groupIds":`+test.wantIDs) {
			t.Fatalf("stdout = %q, want group IDs %s", stdout, test.wantIDs)
		}
	}

	for group, want := range map[string]string{
		"Typo":              `beta group "Typo" not found in app app-1. Its groups: "External Testers" (group-1, external)`,
		"External Testers,": `no beta group is named "External Testers,", and as a list it has an empty part`,
	} {
		reg := asctest.NewRegistry(t)
		registerAddGroupsLookups(reg, groupsBody)
		_, _, err := runRootWithDeps(t, stubClient(t, reg), "builds", "remove-groups", "--build-id", "build-1", "--group", group, "--confirm")
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "groups create") {
			t.Fatalf("error = %v, want %q without a create command", err, want)
		}
	}
}
