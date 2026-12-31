package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type buildGroupMembershipOutput struct {
	BuildID      string                        `json:"buildId"`
	AppID        string                        `json:"appId"`
	Complete     bool                          `json:"complete"`
	LookupMethod string                        `json:"lookupMethod"`
	GroupCount   int                           `json:"groupCount"`
	Groups       []buildGroupMembershipRecord  `json:"groups"`
	Failures     []buildGroupMembershipFailure `json:"failures"`

	Data []asc.BuildBetaGroupMembershipResource `json:"data"`
}

type buildGroupMembershipRecord struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	Type                 string `json:"type"`
	Membership           string `json:"membership"`
	HasAccessToAllBuilds bool   `json:"hasAccessToAllBuilds"`
}

type buildGroupMembershipFailure struct {
	GroupID string `json:"groupId"`
	Error   string `json:"error"`
}

func TestBuildsGroupsListCommandHasNarrowBuildSurface(t *testing.T) {
	root := RootCommand("1.2.3")
	list := findCommand(root, "builds", "groups", "list")
	if list == nil {
		t.Fatal("expected builds groups list command")
	}

	wantFlags := map[string]bool{
		"build-id": true,
		"output":   true,
		"pretty":   true,
	}
	list.FlagSet.VisitAll(func(value *flag.Flag) {
		if shared.IsFlagAlias(value) {
			return
		}
		if !wantFlags[value.Name] {
			t.Errorf("unexpected --%s flag on builds groups list", value.Name)
		}
		delete(wantFlags, value.Name)
	})
	for name := range wantFlags {
		t.Errorf("missing --%s flag on builds groups list", name)
	}
}

func TestBuildsGroupsListRequiresBuildIDBeforeAuth(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STRICT_AUTH", "")

	tests := []struct {
		name       string
		args       []string
		diagnostic string
	}{
		{name: "missing", args: nil, diagnostic: "Error: --build-id is required"},
		{name: "blank", args: []string{"--build-id", " "}, diagnostic: "Error: --build-id cannot be empty"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)
			var runErr error
			args := append([]string{"builds", "groups", "list"}, test.args...)
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				runErr = root.Run(context.Background())
			})

			if got := rootcmd.ExitCodeFromError(runErr); got != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitUsage, runErr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.diagnostic) {
				t.Fatalf("expected %q diagnostic, got %q", test.diagnostic, stderr)
			}
			if strings.Contains(stderr, "authentication") || strings.Contains(stderr, "credentials") {
				t.Fatalf("required flag must fail before auth, got %q", stderr)
			}
		})
	}
}

func TestBuildsGroupsListUsesExistingBuildMembershipLookup(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "ambient-app-must-not-be-used")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[app]=app-1", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External QA","isInternalGroup":false}}]}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[builds]=build-1", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External QA","isInternalGroup":false}}]}`))

	stdout, stderr, runErr := runCommand(t, []string{"builds", "groups", "list", "--output", "json", "--build-id", "build-1"})

	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount := len(reg.Requests()); requestCount != 3 {
		t.Fatalf("expected three requests, got %d", requestCount)
	}

	var got buildGroupMembershipOutput
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("decode output: %v\n%s", err, stdout)
	}
	if got.BuildID != "build-1" || got.AppID != "app-1" || !got.Complete || got.GroupCount != 1 {
		t.Fatalf("unexpected lookup result: %#v", got)
	}
	if len(got.Groups) != 1 || got.Groups[0].ID != "group-1" || got.Groups[0].Membership != "explicit" {
		t.Fatalf("unexpected groups: %#v", got.Groups)
	}
}

func TestBuildsGroupsListMatchesTestFlightBuildMembershipSurface(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "ambient-app-must-not-be-used")

	const groups = `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External QA","isInternalGroup":false}}]}`
	reg := asctest.NewRegistry(t)
	reg.Install()
	for range 2 {
		reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"),
			asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
		reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[app]=app-1", "limit=200"),
			asctest.JSON(http.StatusOK, groups))
		reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[builds]=build-1", "limit=200"),
			asctest.JSON(http.StatusOK, groups))
	}

	run := func(args []string) (string, string, []string, error) {
		t.Helper()
		before := len(reg.Requests())
		stdout, stderr, runErr := runCommand(t, args)
		requests := make([]string, 0, 3)
		for _, req := range reg.Requests()[before:] {
			requests = append(requests, req.Method+" "+req.URL.String())
		}
		return stdout, stderr, requests, runErr
	}

	buildsStdout, buildsStderr, buildsRequests, buildsErr := run([]string{"builds", "groups", "list", "--build-id", "build-1"})
	testflightStdout, testflightStderr, testflightRequests, testflightErr := run([]string{"testflight", "groups", "list", "--build-id", "build-1"})

	if buildsErr != nil || testflightErr != nil {
		t.Fatalf("unexpected parity errors: builds=%v testflight=%v", buildsErr, testflightErr)
	}
	if buildsStdout != testflightStdout || buildsStderr != testflightStderr {
		t.Fatalf("surface output differs:\nbuilds stdout=%q stderr=%q\ntestflight stdout=%q stderr=%q", buildsStdout, buildsStderr, testflightStdout, testflightStderr)
	}
	if strings.Join(buildsRequests, "\n") != strings.Join(testflightRequests, "\n") {
		t.Fatalf("HTTP behavior differs:\nbuilds=%v\ntestflight=%v", buildsRequests, testflightRequests)
	}
}

func TestBuildsGroupsListPreservesLookupAPIErrors(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"),
		asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","title":"Temporary failure"}]}`))

	stdout, stderr, runErr := runCommand(t, []string{"builds", "groups", "list", "--build-id", "build-1"})

	if runErr == nil || !strings.Contains(runErr.Error(), "builds groups list: failed to resolve app for build") {
		t.Fatalf("unexpected error: %v", runErr)
	}
	if stdout != "" || stderr != "" {
		t.Fatalf("expected empty streams, got stdout=%q stderr=%q", stdout, stderr)
	}
}

func TestTestFlightGroupsListBuildMembershipUsesOfficialFilterAndPaginates(t *testing.T) {
	for _, extra := range [][]string{nil, {"--paginate"}} {
		t.Run(strings.Join(append([]string{"build-id"}, extra...), "_"), func(t *testing.T) {
			testFlightGroupsListBuildMembershipUsesOfficialFilterAndPaginates(t, extra)
		})
	}
}

func testFlightGroupsListBuildMembershipUsesOfficialFilterAndPaginates(t *testing.T, extra []string) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "ambient-app-must-not-be-an-assertion")

	const appNext = "https://api.appstoreconnect.apple.com/v1/betaGroups?cursor=app-next"
	const buildNext = "https://api.appstoreconnect.apple.com/v1/betaGroups?cursor=build-next"
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[app]=app-1", "limit=200"),
		asctest.JSON(http.StatusOK, `{
				"data":[
					{"type":"betaGroups","id":"group-explicit","attributes":{"name":"External QA","isInternalGroup":false}},
					{"type":"betaGroups","id":"group-all","attributes":{"name":"Internal All Builds","isInternalGroup":true,"hasAccessToAllBuilds":true}}
				],
				"links":{"next":"`+appNext+`"}
			}`))
	reg.Register(asctest.GET("/v1/betaGroups", "cursor=app-next"),
		asctest.JSON(http.StatusOK, `{
				"data":[
					{"type":"betaGroups","id":"group-explicit","attributes":{"name":"External QA duplicate","isInternalGroup":false}},
					{"type":"betaGroups","id":"group-both","attributes":{"name":"Partner Preview","isInternalGroup":false,"hasAccessToAllBuilds":true}},
					{"type":"betaGroups","id":"group-none","attributes":{"name":"Old Group","isInternalGroup":false}}
				]
			}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[builds]=build-1", "limit=200"),
		asctest.JSON(http.StatusOK, `{
				"data":[
					{"type":"betaGroups","id":"group-explicit","attributes":{"name":"External QA","isInternalGroup":false}}
				],
				"links":{"next":"`+buildNext+`"}
			}`))
	reg.Register(asctest.GET("/v1/betaGroups", "cursor=build-next"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-explicit","attributes":{"name":"duplicate"}}]}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-all/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-both/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-1"}]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/ciProduct"),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not found"}]}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), append([]string{"testflight", "groups", "list", "--build-id", "build-1"}, extra...)...)

	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount := len(reg.Requests()); requestCount != 8 {
		t.Fatalf("expected eight requests, got %d", requestCount)
	}

	var got buildGroupMembershipOutput
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("decode output: %v\n%s", err, stdout)
	}
	if got.BuildID != "build-1" || got.AppID != "app-1" || !got.Complete || got.LookupMethod != "server_filter_with_inverse_all_builds" {
		t.Fatalf("unexpected lookup context: %#v", got)
	}
	if got.GroupCount != 3 || len(got.Groups) != 3 {
		t.Fatalf("expected three deduplicated groups, got %#v", got.Groups)
	}
	want := []buildGroupMembershipRecord{
		{ID: "group-explicit", Name: "External QA", Type: "external", Membership: "explicit", HasAccessToAllBuilds: false},
		{ID: "group-all", Name: "Internal All Builds", Type: "internal", Membership: "all-builds", HasAccessToAllBuilds: true},
		{ID: "group-both", Name: "Partner Preview", Type: "external", Membership: "explicit-and-all-builds", HasAccessToAllBuilds: true},
	}
	for i := range want {
		if got.Groups[i] != want[i] {
			t.Fatalf("group %d = %#v, want %#v", i, got.Groups[i], want[i])
		}
	}
	if len(got.Data) != len(want) {
		t.Fatalf("data = %#v, want the listed groups", got.Data)
	}
	for i, group := range want {
		data := got.Data[i]
		if data.Type != asc.ResourceTypeBetaGroups || data.ID != group.ID || data.Attributes.Name != group.Name ||
			data.Attributes.IsInternalGroup != (group.Type == "internal") || data.Attributes.HasAccessToAllBuilds != group.HasAccessToAllBuilds {
			t.Fatalf("data %d = %#v, want group %#v", i, data, group)
		}
	}
}

func TestTestFlightGroupsListBuildMembershipRejectsExplicitBlankIDs(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)

	tests := []struct {
		name       string
		args       []string
		diagnostic string
	}{
		{name: "build ID", args: []string{"--app", "app-1", "--build-id", " "}, diagnostic: "--build-id cannot be empty"},
		{name: "app assertion", args: []string{"--build-id", "build-1", "--app", " "}, diagnostic: "--app must not be empty"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string{"testflight", "groups", "list"}, test.args...)
			stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), args...)
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected usage error, got %v", runErr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.diagnostic) {
				t.Fatalf("expected %q diagnostic, got %q", test.diagnostic, stderr)
			}
		})
	}
}

func TestTestFlightGroupsListBuildMembershipEmptyIsSuccessful(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[app]=app-1", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-none","attributes":{"name":"No Access"}}]}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[builds]=build-1", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "testflight", "groups", "list", "--build-id", "build-1")
	if runErr != nil {
		t.Fatalf("empty membership must succeed, got %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var got buildGroupMembershipOutput
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if !got.Complete || got.GroupCount != 0 || got.Groups == nil || len(got.Groups) != 0 {
		t.Fatalf("expected complete empty result, got %#v", got)
	}
}

func TestTestFlightGroupsListBuildMembershipRendersTable(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[app]=app-1", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External QA","isInternalGroup":false}}]}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[builds]=build-1", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External QA","isInternalGroup":false}}]}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "testflight", "groups", "list", "--build-id", "build-1", "--output", "table")
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	for _, want := range []string{"Build ID", "Group ID", "Membership", "build-1", "group-1", "explicit", "External QA"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("expected table to contain %q, got %q", want, stdout)
		}
	}
}

func TestTestFlightGroupsListBuildMembershipFallsBackAndFindsLargeGroupMatch(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	const nextURL = "https://api.appstoreconnect.apple.com/v1/betaGroups/group-large/relationships/builds?cursor=next"
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[app]=app-1", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-large","attributes":{"name":"Large External","isInternalGroup":false}}]}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[builds]=build-1", "limit=200"),
		asctest.JSON(http.StatusBadRequest, `{"errors":[{"status":"400","code":"PARAMETER_ERROR","title":"Unsupported filter"}]}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-large/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, buildLinkagesPage(200, "other", nextURL)))
	reg.Register(asctest.GET("/v1/betaGroups/group-large/relationships/builds", "cursor=next"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-1"}]}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "testflight", "groups", "list", "--build-id", "build-1")
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if !strings.Contains(stderr, "falling back to inverse group build relationships") {
		t.Fatalf("expected transparent fallback warning, got %q", stderr)
	}

	var got buildGroupMembershipOutput
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if !got.Complete || got.LookupMethod != "inverse_relationships" || got.GroupCount != 1 || got.Groups[0].ID != "group-large" {
		t.Fatalf("unexpected fallback result: %#v", got)
	}
}

func TestTestFlightGroupsListBuildMembershipPreservesPartialResultAndFails(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[app]=app-1", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[
				{"type":"betaGroups","id":"group-all","attributes":{"name":"All Builds","isInternalGroup":true,"hasAccessToAllBuilds":true}},
				{"type":"betaGroups","id":"group-explicit","attributes":{"name":"Explicit","isInternalGroup":false}},
				{"type":"betaGroups","id":"group-failed","attributes":{"name":"Failed","isInternalGroup":false}}
			]}`))
	reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[builds]=build-1", "limit=200"),
		asctest.JSON(http.StatusBadRequest, `{"errors":[{"status":"400","code":"PARAMETER_ERROR","title":"Unsupported filter"}]}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-all/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-explicit/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-1"}]}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-failed/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","title":"Temporary failure"}]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/ciProduct"),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not found"}]}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "testflight", "groups", "list", "--build-id", "build-1")
	if runErr == nil {
		t.Fatal("expected incomplete lookup to fail")
	}
	if !strings.Contains(runErr.Error(), "membership lookup incomplete") {
		t.Fatalf("unexpected error: %v", runErr)
	}
	if !strings.Contains(stderr, "1 group membership lookup failed") {
		t.Fatalf("expected partial failure diagnostic, got %q", stderr)
	}

	var got buildGroupMembershipOutput
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("decode output: %v\n%s", err, stdout)
	}
	if got.Complete || got.GroupCount != 2 || len(got.Failures) != 1 || got.Failures[0].GroupID != "group-failed" {
		t.Fatalf("unexpected partial result: %#v", got)
	}
	if got.Groups[0].ID != "group-all" || got.Groups[0].Membership != "all-builds" || got.Groups[1].ID != "group-explicit" {
		t.Fatalf("unexpected partial memberships: %#v", got.Groups)
	}
}

func TestTestFlightGroupsListBuildMembershipRejectsPageControlsAndGlobal(t *testing.T) {
	tests := [][]string{
		{"--global"},
		{"--global=false"},
		{"--limit", "20"},
		{"--limit", "0"},
		{"--next", "https://api.appstoreconnect.apple.com/v1/betaGroups?cursor=next"},
		{"--next", ""},
		{"--paginate=false"},
	}

	for _, extra := range tests {
		t.Run(strings.TrimPrefix(strings.Join(extra, "_"), "--"), func(t *testing.T) {
			args := append([]string{"testflight", "groups", "list", "--build-id", "build-1"}, extra...)
			stdout, stderr, runErr := runRootWithDeps(t, nil, args...)
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected usage error, got %v", runErr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, "cannot be used with --build-id") {
				t.Fatalf("expected incompatibility diagnostic, got %q", stderr)
			}
		})
	}
}

func buildLinkagesPage(count int, prefix, next string) string {
	data := make([]map[string]string, 0, count)
	for i := 0; i < count; i++ {
		data = append(data, map[string]string{
			"type": "builds",
			"id":   fmt.Sprintf("%s-%03d", prefix, i),
		})
	}
	payload := struct {
		Data  []map[string]string `json:"data"`
		Links map[string]string   `json:"links,omitempty"`
	}{Data: data}
	if next != "" {
		payload.Links = map[string]string{"next": next}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// A bundle ID in --app is compared with the build's app by app ID.
func TestTestFlightGroupsListBuildMembershipLooksUpBundleID(t *testing.T) {
	for _, appID := range []string{"1001", "1002"} {
		t.Run(appID, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"`+appID+`"}}`))
			reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=com.example.app", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"apps","id":"1001","attributes":{"bundleId":"com.example.app"}}]}`))
			if appID == "1001" {
				for _, filter := range []string{"filter[app]=1001", "filter[builds]=build-1"} {
					reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", filter, "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
				}
			}
			_, _, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "groups", "list", "--build-id", "build-1", "--app", "com.example.app")
			if appID == "1001" && err != nil {
				t.Fatal(err)
			}
			if appID == "1002" && (err == nil || !strings.Contains(err.Error(), `belongs to app "1002", not requested app "1001"`)) {
				t.Fatalf("error = %v, want the app mismatch", err)
			}
		})
	}
}

func TestTestFlightGroupsListBuildMembershipOfXcodeCloudBuildNeedsAssignment(t *testing.T) {
	for _, tc := range []struct {
		name, runs string
		runsStatus int
		groups     int
		failure    string
	}{
		{name: "Xcode Cloud build", runs: `{"data":[{"type":"ciBuildRuns","id":"run-1"}]}`, runsStatus: http.StatusOK},
		{name: "uploaded build", runs: `{"data":[]}`, runsStatus: http.StatusOK, groups: 1},
		{name: "unknown origin", runs: `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden"}]}`, runsStatus: http.StatusForbidden, failure: "could not check whether this build comes from Xcode Cloud"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const allBuilds = `{"data":[{"type":"betaGroups","id":"group-all","attributes":{"name":"Staff","isInternalGroup":true,"hasAccessToAllBuilds":true}}]}`
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
			reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[app]=app-1", "limit=200"), asctest.JSON(http.StatusOK, allBuilds))
			reg.Register(asctest.GET("/v1/betaGroups", "fields[betaGroups]=name,isInternalGroup,hasAccessToAllBuilds", "filter[builds]=build-1", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
			reg.Register(asctest.GET("/v1/betaGroups/group-all/relationships/builds", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
			reg.Register(asctest.GET("/v1/apps/app-1/ciProduct"), asctest.JSON(http.StatusOK, `{"data":{"type":"ciProducts","id":"product-1"}}`))
			reg.Register(asctest.GET("/v1/ciProducts/product-1/buildRuns", "filter[builds]=build-1", "limit=1"), asctest.JSON(tc.runsStatus, tc.runs))
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "groups", "list", "--build-id", "build-1")
			var got buildGroupMembershipOutput
			if json.Unmarshal([]byte(stdout), &got) != nil || got.GroupCount != tc.groups {
				t.Fatalf("stdout=%s stderr=%s err=%v", stdout, stderr, err)
			}
			if tc.failure == "" {
				if err != nil || !got.Complete || len(got.Failures) != 0 {
					t.Fatalf("stdout=%s stderr=%s err=%v", stdout, stderr, err)
				}
				return
			}
			if err == nil || got.Complete || len(got.Failures) != 1 || got.Failures[0].GroupID != "group-all" || !strings.Contains(got.Failures[0].Error, tc.failure) || !strings.Contains(stderr, "1 group membership lookup failed") {
				t.Fatalf("stdout=%s stderr=%s err=%v", stdout, stderr, err)
			}
		})
	}
}
