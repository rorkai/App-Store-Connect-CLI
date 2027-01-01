package cmdtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestTestFlightBetaTestersViewPreservesEmptyAppDevices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/betaTesters/tester-1" {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com","appDevices":[]}}}`)
	}))
	t.Cleanup(server.Close)

	stdout, stderr, err := runRootWithDeps(t, stubServerClient(t, server), "testflight", "testers", "view", "--id", "tester-1", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var response struct {
		Data struct {
			Attributes map[string]json.RawMessage `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &response); err != nil {
		t.Fatalf("decode stdout: %v (stdout=%q)", err, stdout)
	}
	appDevices, present := response.Data.Attributes["appDevices"]
	if !present || string(appDevices) != `[]` {
		t.Fatalf("expected explicit empty appDevices array, got %s", stdout)
	}
}

func TestTestFlightBetaTestersAddOutput(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaTesters", "filter[email]=tester@example.com", "filter[apps]=app-1", "fields[betaTesters]=email,firstName,lastName,inviteType,state", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"Beta"}}]}`))
	reg.Register(asctest.POST("/v1/betaTesters").JSONBody(`{"data":{"type":"betaTesters","attributes":{"email":"tester@example.com"},"relationships":{"betaGroups":{"data":[{"type":"betaGroups","id":"group-1"}]}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com"}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "testers", "add", "--app", "app-1", "--email", "tester@example.com", "--group", "Beta")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"tester-1"`) {
		t.Fatalf("expected tester id in output, got %q", stdout)
	}
}

func TestTestFlightBetaTestersAddCreateRelationships(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "100ms")
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	const groups = `"betaGroups":{"data":[{"type":"betaGroups","id":"group-1"}]}`
	const builds = `"builds":{"data":[{"type":"builds","id":"build-1"},{"type":"builds","id":"build-2"}]}`
	tests := []struct {
		name         string
		args         []string
		wantRequests []string
		want         string
	}{
		{
			name:         "omitted --build-id sends only groups",
			args:         []string{"--app", "app-1", "--group", "Beta"},
			wantRequests: []string{"GET /v1/apps/app-1/betaGroups", "GET /v1/betaTesters", "POST /v1/betaTesters"},
			want:         `{` + groups + `}`,
		},
		{
			name:         "group name and ID resolve to one relationship",
			args:         []string{"--app", "app-1", "--group", "Beta,group-1"},
			wantRequests: []string{"GET /v1/apps/app-1/betaGroups", "GET /v1/betaTesters", "POST /v1/betaTesters"},
			want:         `{` + groups + `}`,
		},
		{
			name:         "groups and builds create with groups, then attach builds",
			args:         []string{"--app", "app-1", "--group", "Beta", "--build-id", "build-1, build-2,build-1"},
			wantRequests: []string{"GET /v1/builds/build-1/relationships/app", "GET /v1/builds/build-2/relationships/app", "GET /v1/apps/app-1/betaGroups", "GET /v1/apps/app-1/betaGroups", "GET /v1/betaTesters", "POST /v1/betaTesters", "POST /v1/betaTesters/tester-1/relationships/builds"},
			want:         `{` + groups + `}`,
		},
		{
			name:         "builds alone need neither a group nor an app",
			args:         []string{"--build-id", "build-1,build-2"},
			wantRequests: []string{"GET /v1/builds/build-1/relationships/app", "GET /v1/builds/build-2/relationships/app", "GET /v1/betaTesters", "POST /v1/betaTesters"},
			want:         `{` + builds + `}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			if slices.Contains(test.args, "--build-id") {
				for _, id := range []string{"build-1", "build-2"} {
					reg.Register(asctest.GET("/v1/builds/"+id+"/relationships/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
				}
			}
			fields := "email,state"
			if slices.Contains(test.args, "--group") {
				fields = "email,firstName,lastName,inviteType,state"
			}
			reg.Register(asctest.GET("/v1/betaTesters", "filter[email]=tester@example.com", "filter[apps]=app-1", "fields[betaTesters]="+fields, "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
			if slices.Contains(test.args, "--group") {
				page := asctest.GET("/v1/apps/app-1/betaGroups", "limit=200")
				if slices.Contains(test.args, "--build-id") {
					reg.Register(page, asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":"/v1/apps/app-1/betaGroups?cursor=two"}}`))
					page = asctest.GET("/v1/apps/app-1/betaGroups", "cursor=two")
				}
				reg.Register(page, asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"Beta"}}]}`))
			}
			reg.Register(asctest.POST("/v1/betaTesters").JSONBody(`{"data":{"type":"betaTesters","attributes":{"email":"tester@example.com"},"relationships":`+test.want+`}}`),
				asctest.JSON(http.StatusCreated, `{"data":{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com"}}}`))
			if slices.Contains(test.args, "--group") && slices.Contains(test.args, "--build-id") {
				reg.Register(asctest.POST("/v1/betaTesters/tester-1/relationships/builds").JSONBody(`{"data":[{"type":"builds","id":"build-1"},{"type":"builds","id":"build-2"}]}`), asctest.JSON(http.StatusNoContent, ""))
			}

			args := append([]string{"testflight", "testers", "add", "--email", "tester@example.com"}, test.args...)
			// Each response fits ASC_TIMEOUT while the complete add takes longer.
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(60 * time.Millisecond):
					return reg.RoundTrip(req)
				}
			}))
			d, _, stderr := newTestDeps(t, client)
			if code := runWithDepsOnFakeClock(t, d, "1.2.3", args...); code != 0 {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			var requests []string
			for _, req := range reg.Requests() {
				requests = append(requests, req.Method+" "+req.URL.Path)
				if req.Method == http.MethodPost && req.URL.Path == "/v1/betaTesters" {
					if got := createRequestRelationships(t, req.Body); got != test.want {
						t.Fatalf("relationships = %s, want %s", got, test.want)
					}
				}
			}
			if !slices.Equal(requests, test.wantRequests) {
				t.Fatalf("requests = %v, want %v", requests, test.wantRequests)
			}
		})
	}
}

// Apple rejects a POST /v1/betaTesters that carries more than one
// relationship, so a new tester with --group and --build-id is created in its
// groups first and the builds are attached afterwards. When that attach fails,
// rerunning the same command must finish the job.
func TestTestFlightBetaTestersAddGroupAndBuildRerunAfterFailedBuildAttach(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	var requests []string
	groupCreated, testerCreated, inGroup, onBuild, failAttach := false, false, false, false, true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests = append(requests, req.Method+" "+req.URL.Path)
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Error(err)
		}
		status, response := http.StatusOK, ""
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/builds/build-1/relationships/app":
			response = `{"data":{"type":"apps","id":"app-1"}}`
		case "GET /v1/apps/app-1/betaGroups":
			response = `{"data":[]}`
			if groupCreated {
				response = `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"Friends & testers","isInternalGroup":false}}]}`
			}
		case "POST /v1/betaGroups":
			groupCreated = true
			status, response = http.StatusCreated, `{"data":{"type":"betaGroups","id":"group-1","attributes":{"name":"Friends & testers","isInternalGroup":false}}}`
		case "GET /v1/betaTesters":
			response = `{"data":[]}`
			if testerCreated {
				response = `{"data":[{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com"}}]}`
			}
		case "POST /v1/betaTesters":
			var relationships map[string]json.RawMessage
			if err := json.Unmarshal([]byte(createRequestRelationships(t, body)), &relationships); err != nil {
				t.Error(err)
			}
			if len(relationships) > 1 {
				status, response = http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"There is a problem with the request entity","detail":"Only one relationship should be included when creating betaTesters"}]}`
				break
			}
			_, inGroup = relationships["betaGroups"]
			testerCreated = true
			status, response = http.StatusCreated, `{"data":{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com"}}}`
		case "POST /v1/betaTesters/tester-1/relationships/builds":
			if failAttach {
				failAttach = false
				status, response = http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_ERROR","title":"Build cannot be assigned","detail":"Build cannot be assigned"}]}`
				break
			}
			onBuild = true
			status = http.StatusNoContent
		case "GET /v1/betaTesters/tester-1/relationships/betaGroups":
			response = `{"data":[]}`
			if inGroup {
				response = `{"data":[{"type":"betaGroups","id":"group-1"}]}`
			}
		case "GET /v1/builds/build-1/relationships/individualTesters":
			response = `{"data":[]}`
			if onBuild {
				response = `{"data":[{"type":"betaTesters","id":"tester-1"}]}`
			}
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL)
			status = http.StatusBadRequest
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(server.Close)

	args := []string{"testflight", "testers", "add", "--app", "app-1", "--email", "tester@example.com", "--first-name", "Tester", "--create-missing-groups", "--group", "Friends & testers", "--build-id", "build-1", "--output", "json"}

	stdout, stderr, code := runWithDeps(t, stubServerClient(t, server), args...)
	wantRequests := []string{"GET /v1/builds/build-1/relationships/app", "GET /v1/apps/app-1/betaGroups", "GET /v1/betaTesters", "POST /v1/betaGroups", "POST /v1/betaTesters", "POST /v1/betaTesters/tester-1/relationships/builds"}
	if code == 0 || stdout != "" || !slices.Equal(requests, wantRequests) {
		t.Fatalf("first run: code=%d stdout=%q stderr=%q requests=%v", code, stdout, stderr, requests)
	}
	for _, want := range []string{"tester tester-1 was created, but attaching build(s) build-1 failed", "Rerun the same command"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("first run stderr = %q, want it to contain %q", stderr, want)
		}
	}

	requests = nil
	stdout, stderr, code = runWithDeps(t, stubServerClient(t, server), args...)
	wantRequests = []string{"GET /v1/builds/build-1/relationships/app", "GET /v1/apps/app-1/betaGroups", "GET /v1/betaTesters", "GET /v1/betaTesters/tester-1/relationships/betaGroups", "GET /v1/builds/build-1/relationships/individualTesters", "POST /v1/betaTesters/tester-1/relationships/builds"}
	if code != 0 || !strings.Contains(stdout, `"id":"tester-1"`) || !slices.Equal(requests, wantRequests) {
		t.Fatalf("rerun: code=%d stdout=%q stderr=%q requests=%v", code, stdout, stderr, requests)
	}
	if want := "testers add: tester@example.com is already tester tester-1; added it to build(s) build-1\n"; stderr != want {
		t.Fatalf("rerun stderr = %q, want %q", stderr, want)
	}
	if !inGroup || !onBuild {
		t.Fatalf("tester must end in the group and on the build: inGroup=%v onBuild=%v", inGroup, onBuild)
	}

	groupCreated, testerCreated, inGroup, onBuild, failAttach = false, false, false, false, true
	requests = nil
	stdout, stderr, code = runWithDeps(t, stubServerClient(t, server), append([]string{"--error-format", "json"}, args...)...)
	if code == 0 || !testerCreated {
		t.Fatalf("JSON first run: code=%d stdout=%q stderr=%q requests=%v", code, stdout, stderr, requests)
	}
	checkCatalogCommandHint(t, stdout, stderr, code, http.StatusUnprocessableEntity,
		"The tester was created, but attaching the build(s) failed. Rerun the same command",
		[]string{"tester-1", "build-1", "tester@example.com"})
}

func TestBetaCreateRejectsEmptyRelationshipFlagsBeforeRequest(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "tester add group without app",
			args:    []string{"testflight", "testers", "add", "--email", "tester@example.com", "--group", "Beta", "--build-id", "build-1"},
			wantErr: "--app is required",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExitWithDeps(t, nil, test.args, test.wantErr)
		})
	}
}

func TestBetaTestersRemoveByIDChecksTheApp(t *testing.T) {
	for _, tc := range []struct {
		name, testers, wantOut string
	}{
		{name: "tester without an email", testers: `{"data":[{"type":"betaTesters","id":"tester-1","attributes":{"firstName":"Anonymous","inviteType":"PUBLIC_LINK"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/betaTesters"}}`, wantOut: `{"id":"tester-1","deleted":true}`},
		{name: "tester of another app", testers: `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v1/betaTesters"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[id]=tester-1"), asctest.JSON(http.StatusOK, tc.testers))
			if tc.wantOut != "" {
				reg.Register(asctest.DELETE("/v1/betaTesters/tester-1"), asctest.JSON(http.StatusNoContent, ""))
			}
			stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "testers", "remove", "--app", "app-1", "--id", "tester-1", "--confirm")
			if strings.TrimSpace(stdout) != tc.wantOut || (err == nil) != (tc.wantOut != "") {
				t.Fatalf("stdout=%q err=%v", stdout, err)
			}
			if err != nil && !strings.Contains(err.Error(), "nothing was removed") {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestTestFlightBetaTestersRemoveOutput(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]=tester@example.com"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaTesters","id":"tester-2","attributes":{"email":"tester@example.com"}}]}`))
	reg.Register(asctest.DELETE("/v1/betaTesters/tester-2"),
		asctest.JSON(http.StatusNoContent, ""))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "testers", "remove", "--app", "app-1", "--email", "tester@example.com", "--confirm")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"deleted":true`) {
		t.Fatalf("expected deleted true in output, got %q", stdout)
	}
}

func TestTestFlightBetaTestersListWithGroupUsesOnlyGroupFilter(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-1/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"Beta"}}]}`))
	reg.Register(asctest.GET("/v1/betaTesters", "filter[betaGroups]=group-1"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com"}}]}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "testers", "list", "--app", "app-1", "--group", "Beta")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"tester-1"`) {
		t.Fatalf("expected tester id in output, got %q", stdout)
	}
}

func TestTestFlightBetaTestersSelectorUsageErrors(t *testing.T) {
	runUsageExitCases(t, []usageExitCase{
		{
			name:    "AddRejectsEmailListBeforeAccountLookup",
			args:    []string{"testflight", "testers", "add", "--email", "one@example.com,two@example.com", "--build-id", "build-1"},
			deps:    true,
			wantErr: "Error: invalid email format",
		},
		{
			name:    "RemoveRejectsTesterIDList",
			args:    []string{"testflight", "testers", "remove", "--app", "app-1", "--id", "tester-1,tester-2", "--confirm"},
			deps:    true,
			wantErr: "Error: --id takes one tester ID, not a comma-separated list",
		},
		{
			name:    "RemoveRejectsSecondTesterID",
			args:    []string{"testflight", "testers", "remove", "--app", "app-1", "--id", "tester-1", "--id", "tester-2", "--confirm"},
			deps:    true,
			wantErr: "--id takes one tester ID, but it was given more than once",
		},
		{
			name:    "RemoveRejectsSecondAppWithTesterID",
			args:    []string{"testflight", "testers", "remove", "--app", "app-1", "--app", "app-2", "--id", "tester-1", "--confirm"},
			deps:    true,
			wantErr: "--app takes one app, but it was given more than once",
		},
		{
			name:    "RemoveRejectsSecondEmail",
			args:    []string{"testflight", "testers", "remove", "--app", "app-1", "--email", "a@example.com", "--email", "b@example.com", "--confirm"},
			deps:    true,
			wantErr: "--email takes one address, but it was given more than once",
		},
		{
			name:    "RemoveRejectsAppList",
			args:    []string{"testflight", "testers", "remove", "--app", "1,2", "--id", "tester-1", "--confirm"},
			deps:    true,
			wantErr: "Error: --app must name one app",
		},
		{
			name:    "RemoveRejectsEmailList",
			args:    []string{"testflight", "testers", "remove", "--app", "app-1", "--email", "a@example.com,b@example.com", "--confirm"},
			deps:    true,
			wantErr: "Error: --email takes one address, not a comma-separated list",
		},
		{
			name:    "InviteRejectsEmailList",
			args:    []string{"testflight", "testers", "invite", "--app", "app-1", "--email", "a@example.com,b@example.com"},
			deps:    true,
			wantErr: "Error: --email takes one address, not a comma-separated list",
		},
		{
			name:    "ListRejectsGroupAndBuildID",
			args:    []string{"testflight", "testers", "list", "--app", "app-1", "--group", "group-1", "--build-id", "build-1"},
			deps:    true,
			wantErr: "Error: --group cannot be combined with --build-id",
		},
		{
			name:    "ExportRejectsGroupAndBuildID",
			args:    []string{"testflight", "testers", "export", "--app", "app-1", "--group", "group-1", "--build-id", "build-1", "--output", "/tmp/testers.csv"},
			deps:    true,
			wantErr: "Error: --group cannot be combined with --build-id",
		},
	})
}

// An empty name in --group is wrong input, so it exits like other usage errors.
func TestTestFlightBetaTestersEmptyGroupNameExitsUsage(t *testing.T) {
	for _, command := range []string{"add", "invite"} {
		t.Run(command, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			if command == "invite" {
				reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]=new@example.com"), asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
			}
			reg.Register(asctest.GET("/v1/apps/app-1/betaGroups", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"Beta"}}],"links":{}}`))
			_, stderr, code := runWithDeps(t, stubClient(t, reg), "testflight", "testers", command, "--app", "app-1", "--email", "new@example.com", "--group", "Beta,,")
			if code != cmd.ExitUsage || !strings.Contains(stderr, `Error: empty group name in --group value "Beta,,"`) {
				t.Fatalf("exit = %d, stderr = %q", code, stderr)
			}
		})
	}
}

func TestTestFlightBetaTestersInviteOutput(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]=tester@example.com"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-9","attributes":{"name":"Beta"}}]}`))
	reg.Register(asctest.POST("/v1/betaTesters").JSONBody(`{"data":{"type":"betaTesters","attributes":{"email":"tester@example.com"},"relationships":{"betaGroups":{"data":[{"type":"betaGroups","id":"group-9"}]}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"betaTesters","id":"tester-9","attributes":{"email":"tester@example.com"}}}`))
	reg.Register(asctest.POST("/v1/betaTesterInvitations").JSONBody(`{"data":{"type":"betaTesterInvitations","relationships":{"app":{"data":{"type":"apps","id":"app-1"}},"betaTester":{"data":{"type":"betaTesters","id":"tester-9"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"betaTesterInvitations","id":"invite-1"}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "testers", "invite", "--app", "app-1", "--email", "tester@example.com", "--group", "Beta")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"invitationId":"invite-1"`) {
		t.Fatalf("expected invitation id in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"testerId":"tester-9"`) {
		t.Fatalf("expected tester id in output, got %q", stdout)
	}
}

// Only an empty data array says that there is no such tester. A response without
// one must not lead to a new tester.
func TestTestFlightTestersNotCreatedAfterUnclearLookup(t *testing.T) {
	csv := filepath.Join(t.TempDir(), "testers.csv")
	if err := os.WriteFile(csv, []byte("email\ntester@example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"invite": {"testflight", "testers", "invite", "--app", "app-1", "--email", "tester@example.com", "--group", "Beta"},
		"import": {"testflight", "testers", "import", "--app", "app-1", "--input", csv, "--confirm"},
	} {
		for _, body := range []string{`{}`, `{"data":null}`} {
			t.Run(name+" "+body, func(t *testing.T) {
				_, _, err := runRootWithDeps(t, stubClient(t, roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodGet {
						t.Errorf("sent %s %s after an unclear lookup", r.Method, r.URL.Path)
					}
					if r.URL.Path == "/v1/apps/app-1/betaGroups" {
						return jsonResponse(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-9","attributes":{"name":"Beta"}}]}`)
					}
					return jsonResponse(http.StatusOK, body)
				})), args...)
				if err == nil || !strings.Contains(err.Error(), "does not say which testers exist") {
					t.Fatalf("error = %v, want the lookup refused", err)
				}
			})
		}
	}
}

// A removed tester stays listed as REVOKED, and Apple refuses to invite it
// with 409 STATE_ERROR.TESTER_INVITE.REVOKED until it is back in a group.
func TestTestFlightTestersInviteRemovedTester(t *testing.T) {
	const invite = `{"data":{"type":"betaTesterInvitations","relationships":{"app":{"data":{"type":"apps","id":"app-1"}},"betaTester":{"data":{"type":"betaTesters","id":"%s"}}}}}`
	for _, tt := range []struct {
		name       string
		group      string
		addStatus  int
		wantTester string
		wantErr    string
	}{
		{name: "re-added to the group", group: "Beta", addStatus: http.StatusNoContent, wantTester: "tester-1"},
		{name: "record deleted", group: "Beta", addStatus: http.StatusNotFound, wantTester: "tester-new"},
		{name: "no group", wantErr: `testers invite: tester@example.com (tester-1) was removed from this app's testers; pass --group to add it back to a group and invite it`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]=tester@example.com"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com","state":"REVOKED"}}]}`))
			args := []string{"testflight", "testers", "invite", "--app", "app-1", "--email", "tester@example.com"}
			if tt.group != "" {
				args = append(args, "--group", tt.group)
				reg.Register(asctest.GET("/v1/apps/app-1/betaGroups", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-9","attributes":{"name":"Beta"}}]}`))
				add := asctest.JSON(tt.addStatus, "")
				if tt.addStatus == http.StatusNotFound {
					add = asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'betaTesters' with id 'tester-1'"}]}`)
					reg.Register(asctest.POST("/v1/betaTesters").JSONBody(`{"data":{"type":"betaTesters","attributes":{"email":"tester@example.com"},"relationships":{"betaGroups":{"data":[{"type":"betaGroups","id":"group-9"}]}}}}`),
						asctest.JSON(http.StatusCreated, `{"data":{"type":"betaTesters","id":"tester-new","attributes":{"email":"tester@example.com"}}}`))
				}
				reg.Register(asctest.POST("/v1/betaTesters/tester-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-9"}]}`), add)
				reg.Register(asctest.POST("/v1/betaTesterInvitations").JSONBody(fmt.Sprintf(invite, tt.wantTester)),
					asctest.JSON(http.StatusCreated, `{"data":{"type":"betaTesterInvitations","id":"invite-1"}}`))
			}

			stdout, _, err := runRootWithDeps(t, stubClient(t, reg), args...)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr || stdout != "" {
					t.Fatalf("err = %v, stdout = %q; want %q", err, stdout, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if !strings.Contains(stdout, `"testerId":"`+tt.wantTester+`"`) {
				t.Fatalf("expected tester %s in output, got %q", tt.wantTester, stdout)
			}
		})
	}
}

// Apple answers POST /v1/betaTesters with this 409 both when the email is
// already a tester in a requested group and when it cannot join the group at
// all (an internal group and an email outside the team). Captured live on
// 2026-11-22; the two cases return the same body.
const testersAddCannotAssignBody = `{"errors":[{"id":"76f5639e-74a9-425b-ba54-ebc8ba7b6dc8","status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Tester(s) cannot be assigned","meta":{"associatedErrors":{}}}]}`

func TestTestFlightTestersAddConflictReadsTheTesterBack(t *testing.T) {
	const (
		testerList = `{"data":[{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com","state":"INVITED"}}],"links":{"self":"/v1/betaTesters"}}`
		noTesters  = `{"data":[],"links":{"self":"/v1/betaTesters"}}`
		groups     = `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"Internal Testing","isInternalGroup":true}},{"type":"betaGroups","id":"group-2","attributes":{"name":"Beta"}}]}`
	)
	tests := []struct {
		name       string
		group      string
		testers    string
		memberOf   string
		addGroups  string
		refuseAdd  string
		groupRead  string
		invites    string
		buildID    string
		buildsOf   string
		wantCode   int
		wantStdout string
		wantStderr string
		notStderr  []string
		wantJSON   string
	}{
		{
			name:       "already in every group",
			group:      "Beta",
			testers:    testerList,
			memberOf:   `{"data":[{"type":"betaGroups","id":"group-2"}],"links":{}}`,
			wantCode:   0,
			wantStdout: `"id":"tester-1"`,
			wantStderr: "testers add: tester@example.com is already tester tester-1 in every requested group and build; left unchanged\n",
		},
		{
			name:       "in one group, missing the other",
			group:      "Internal Testing,Beta",
			testers:    testerList,
			memberOf:   `{"data":[{"type":"betaGroups","id":"group-2"}],"links":{}}`,
			addGroups:  `{"data":[{"type":"betaGroups","id":"group-1"}]}`,
			wantCode:   0,
			wantStdout: `"id":"tester-1"`,
			wantStderr: "testers add: tester@example.com is already tester tester-1; added it to group(s) group-1\n",
		},
		{
			// A rerun adds only what is still missing, but the caller must
			// learn that the group add went through.
			name:       "group added, build add fails",
			group:      "Internal Testing,Beta",
			testers:    testerList,
			memberOf:   `{"data":[{"type":"betaGroups","id":"group-2"}],"links":{}}`,
			addGroups:  `{"data":[{"type":"betaGroups","id":"group-1"}]}`,
			buildID:    "build-1",
			buildsOf:   `{"data":[],"links":{}}`,
			wantCode:   cmd.ExitConflict,
			wantStderr: "tester tester-1 exists; added it to group(s) group-1, but adding build(s) build-1 failed: ",
		},
		{
			name:       "not a tester, internal group",
			wantJSON:   "asc testflight groups list --app APP_ID",
			group:      "Internal Testing",
			testers:    noTesters,
			groupRead:  `{"data":{"type":"betaGroups","id":"group-1","attributes":{"name":"Internal Testing","isInternalGroup":true}}}`,
			invites:    `{"data":[{"type":"userInvitations","id":"invite-1","attributes":{"email":"other@example.com","roles":["DEVELOPER"]}}],"links":{}}`,
			wantCode:   cmd.ExitConflict,
			wantStderr: "Tester(s) cannot be assigned\nHint: tester@example.com is not a tester of app app-1, and \"Internal Testing\" (group-1) is an internal group: internal groups take only users of your App Store Connect team who can see this app. To let the person test without joining the team, add them to an external group. Inviting them to the team (asc users invite) is a different, bigger action that gives them a team role; the Account Holder or an Admin decides it.\n",
			// The hint must not hand over a runnable team invite: an agent
			// asked to add a tester would grant a team role by following it.
			notStderr: []string{"asc users invite --", "--roles", "DEVELOPER"},
		},
		{
			// Inviting the person to the team does not let them join an
			// internal group until they accept, so the general hint, which
			// mentions the invite, would send the caller in a circle.
			name:       "invited to the team but not accepted, internal group",
			group:      "Internal Testing",
			testers:    noTesters,
			groupRead:  `{"data":{"type":"betaGroups","id":"group-1","attributes":{"name":"Internal Testing","isInternalGroup":true}}}`,
			invites:    `{"data":[{"type":"userInvitations","id":"invite-1","attributes":{"email":"Tester@example.com","roles":["DEVELOPER"],"expirationDate":"2026-12-21T18:45:44.000-08:00"}}],"links":{}}`,
			wantCode:   cmd.ExitConflict,
			wantStderr: "Tester(s) cannot be assigned\nHint: tester@example.com has not accepted App Store Connect team invitation invite-1 yet (it expires 2026-12-21T18:45:44.000-08:00), and \"Internal Testing\" (group-1) is an internal group: internal groups take only team users, so the person joins once they accept it. Run this command again after they accept; check the invitation with asc users invites view --id \"invite-1\".\n",
		},
		{
			name:       "invited to the team without an expiration date, internal group",
			group:      "Internal Testing",
			testers:    noTesters,
			groupRead:  `{"data":{"type":"betaGroups","id":"group-1","attributes":{"name":"Internal Testing","isInternalGroup":true}}}`,
			invites:    `{"data":[{"type":"userInvitations","id":"invite-1","attributes":{"email":"tester@example.com","roles":["DEVELOPER"]}}],"links":{}}`,
			wantCode:   cmd.ExitConflict,
			wantStderr: "Hint: tester@example.com has not accepted App Store Connect team invitation invite-1 yet, and \"Internal Testing\" (group-1) is an internal group:",
		},
		{
			// The read-back finds the tester, so the refusal comes from the
			// group add, where the open team invitation is the same cause.
			name:       "existing tester invited to the team but not accepted, internal group",
			group:      "Internal Testing",
			testers:    testerList,
			memberOf:   `{"data":[],"links":{}}`,
			refuseAdd:  `{"data":[{"type":"betaGroups","id":"group-1"}]}`,
			groupRead:  `{"data":{"type":"betaGroups","id":"group-1","attributes":{"name":"Internal Testing","isInternalGroup":true}}}`,
			invites:    `{"data":[{"type":"userInvitations","id":"invite-1","attributes":{"email":"tester@example.com","roles":["DEVELOPER"]}}],"links":{}}`,
			wantCode:   cmd.ExitConflict,
			wantStderr: "tester tester-1 exists; adding it to group(s) group-1 failed: The request cannot be fulfilled because of the state of another resource.: Tester(s) cannot be assigned)\nHint: tester@example.com has not accepted App Store Connect team invitation invite-1 yet, and \"Internal Testing\" (group-1) is an internal group:",
		},
		{
			name:       "existing tester refused by an external group keeps Apple's error",
			group:      "Beta",
			testers:    testerList,
			memberOf:   `{"data":[],"links":{}}`,
			refuseAdd:  `{"data":[{"type":"betaGroups","id":"group-2"}]}`,
			groupRead:  `{"data":{"type":"betaGroups","id":"group-2","attributes":{"name":"Beta","isInternalGroup":false}}}`,
			wantCode:   cmd.ExitConflict,
			wantStderr: "tester tester-1 exists; adding it to group(s) group-2 failed: The request cannot be fulfilled because of the state of another resource.: Tester(s) cannot be assigned (tester tester-1 has state REVOKED))\nHint: Check the tester's current state",
			notStderr:  []string{"team invitation"},
		},
		{
			name:       "not a tester, external group keeps Apple's error",
			group:      "Beta",
			testers:    noTesters,
			groupRead:  `{"data":{"type":"betaGroups","id":"group-2","attributes":{"name":"Beta","isInternalGroup":false}}}`,
			wantCode:   cmd.ExitConflict,
			wantStderr: "Error: testers add: failed to create: The request cannot be fulfilled because of the state of another resource.: Tester(s) cannot be assigned\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			runs := 1
			if test.wantJSON != "" {
				runs++
			}
			for range runs {
				reg.Register(asctest.GET("/v1/apps/app-1/betaGroups", "limit=200"), asctest.JSON(http.StatusOK, groups))
				reg.Register(asctest.GET("/v1/betaTesters", "filter[email]=tester@example.com", "filter[apps]=app-1", "fields[betaTesters]=email,firstName,lastName,inviteType,state", "limit=200"), asctest.JSON(http.StatusOK, noTesters))
				reg.Register(asctest.POST("/v1/betaTesters"), asctest.JSON(http.StatusConflict, testersAddCannotAssignBody))
				reg.Register(asctest.GET("/v1/betaTesters", "filter[email]=tester@example.com", "filter[apps]=app-1", "fields[betaTesters]=email,firstName,lastName,inviteType,state", "limit=200"), asctest.JSON(http.StatusOK, test.testers))
				if test.memberOf != "" {
					reg.Register(asctest.GET("/v1/betaTesters/tester-1/relationships/betaGroups", "limit=200"), asctest.JSON(http.StatusOK, test.memberOf))
				}
				if test.addGroups != "" {
					reg.Register(asctest.POST("/v1/betaTesters/tester-1/relationships/betaGroups").JSONBody(test.addGroups), asctest.JSON(http.StatusNoContent, ""))
				}
				if test.refuseAdd != "" && test.group == "Beta" {
					reg.Register(asctest.GET("/v1/betaTesters/tester-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"betaTesters","id":"tester-1","attributes":{"state":"REVOKED"}}}`))
				}
				if test.refuseAdd != "" {
					reg.Register(asctest.POST("/v1/betaTesters/tester-1/relationships/betaGroups").JSONBody(test.refuseAdd), asctest.JSON(http.StatusConflict, testersAddCannotAssignBody))
				}
				if test.buildsOf != "" {
					reg.Register(asctest.GET("/v1/builds/"+test.buildID+"/relationships/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
					reg.Register(asctest.GET("/v1/builds/"+test.buildID+"/relationships/individualTesters", "limit=200"), asctest.JSON(http.StatusOK, test.buildsOf))
					reg.Register(asctest.POST("/v1/betaTesters/tester-1/relationships/builds"), asctest.JSON(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_ERROR","title":"Build cannot be assigned","detail":"Build cannot be assigned"}]}`))
				}
				if test.groupRead != "" {
					var group struct {
						Data struct {
							ID string `json:"id"`
						} `json:"data"`
					}
					if err := json.Unmarshal([]byte(test.groupRead), &group); err != nil {
						t.Fatal(err)
					}
					reg.Register(asctest.GET("/v1/betaGroups/"+group.Data.ID), asctest.JSON(http.StatusOK, test.groupRead))
				}
				if test.invites != "" {
					reg.Register(asctest.GET("/v1/userInvitations", "limit=200"), asctest.JSON(http.StatusOK, test.invites))
				}
			}

			args := []string{"testflight", "testers", "add", "--app", "app-1", "--email", "tester@example.com", "--group", test.group, "--output", "json"}
			if test.buildID != "" {
				args = append(args, "--build-id", test.buildID)
			}
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)

			if code != test.wantCode {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, test.wantCode, stderr)
			}
			if test.wantStdout == "" && stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stdout, test.wantStdout) {
				t.Fatalf("stdout = %q, want it to contain %q", stdout, test.wantStdout)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, test.wantStderr)
			}
			for _, unwanted := range test.notStderr {
				if strings.Contains(stderr, unwanted) {
					t.Fatalf("stderr = %q, must not contain %q", stderr, unwanted)
				}
			}
			if strings.Count(stderr, "Hint:") > 1 {
				t.Fatalf("stderr has more than one hint:\n%s", stderr)
			}
			if test.wantJSON != "" {
				requests := len(reg.Requests())
				stdout, stderr, code := runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", "json"}, args...)...)
				if code != cmd.ExitConflict || stdout != "" || len(reg.Requests()) != 2*requests {
					t.Fatalf("exit %d, stdout %q, stderr %q, requests %v", code, stdout, stderr, reg.Requests())
				}
				checkStateRecoveryHint(t, stderr, cmd.ExitConflict, http.StatusConflict,
					[]string{test.wantJSON, "external group", "app access"},
					[]string{"tester@example.com", "group-1", "app-1", "asc users invite", "Tester(s) cannot be assigned"})
			}
		})
	}
}

func TestTestFlightTestersExplainInternalGroupRefusals(t *testing.T) {
	const (
		tester      = `{"data":[{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com","state":"%s"}}]}`
		noTesters   = `{"data":[]}`
		notOnTeam   = `Hint: "Internal Testing" (group-1) is an internal group, and internal groups take only users of your App Store Connect team. No team user has the email tester@example.com`
		onTeam      = `Hint: "Internal Testing" (group-1) is an internal group. tester@example.com is a user of your App Store Connect team, but internal groups take only users who can see this app.`
		unknown     = `who can see this app. Look the person up with asc users list --email`
		noBuildFlag = `has access to all builds, so --build-id is not needed`
	)
	invite := []string{"testflight", "testers", "invite", "--app", "app-1", "--email", "tester@example.com", "--group", "Internal Testing"}
	add := []string{"testflight", "testers", "add", "--app", "app-1", "--email", "tester@example.com", "--group", "Internal Testing", "--build-id", "build-1"}
	refused := asctest.JSON(http.StatusConflict, testersAddCannotAssignBody)
	for _, test := range []struct {
		name, testers, want string
		args                []string
		register            func(*asctest.Registry)
	}{
		{"invite creates the tester", noTesters, notOnTeam, invite, func(reg *asctest.Registry) {
			reg.Register(asctest.POST("/v1/betaTesters"), refused)
		}},
		{"invite with unreadable team invitations", noTesters, unknown, invite, func(reg *asctest.Registry) {
			reg.Register(asctest.POST("/v1/betaTesters"), refused)
		}},
		{"invite adds a removed tester back", fmt.Sprintf(tester, "REVOKED"), onTeam, invite, func(reg *asctest.Registry) {
			reg.Register(asctest.POST("/v1/betaTesters/tester-1/relationships/betaGroups"), refused)
		}},
		{"add a build to an existing tester", fmt.Sprintf(tester, "INSTALLED"), noBuildFlag, add, func(reg *asctest.Registry) {
			reg.Register(asctest.GET("/v1/betaTesters/tester-1/relationships/betaGroups", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1"}]}`))
			reg.Register(asctest.GET("/v1/builds/build-1/relationships/individualTesters", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
			reg.Register(asctest.POST("/v1/betaTesters/tester-1/relationships/builds"), refused)
		}},
		{"add a build to a new tester", noTesters, noBuildFlag, add, func(reg *asctest.Registry) {
			reg.Register(asctest.POST("/v1/betaTesters"), asctest.JSON(http.StatusCreated, `{"data":{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com"}}}`))
			reg.Register(asctest.POST("/v1/betaTesters/tester-1/relationships/builds"), refused)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			const group = `{"type":"betaGroups","id":"group-1","attributes":{"name":"Internal Testing","isInternalGroup":true,"hasAccessToAllBuilds":true}}`
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/app-1/betaGroups", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+group+`]}`))
			testerQuery := []string{"filter[email]=tester@example.com", "filter[apps]=app-1", "fields[betaTesters]=email,firstName,lastName,inviteType,state", "limit=200"}
			if test.args[2] == "invite" {
				testerQuery = []string{"filter[email]=tester@example.com", "filter[apps]=app-1"}
			}
			reg.Register(asctest.GET("/v1/betaTesters", testerQuery...), asctest.JSON(http.StatusOK, test.testers))
			reg.Register(asctest.GET("/v1/betaGroups/group-1"), asctest.JSON(http.StatusOK, `{"data":`+group+`}`))
			if test.args[2] == "invite" {
				invitations := asctest.JSON(http.StatusOK, `{"data":[]}`)
				if test.want == unknown {
					invitations = asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`)
				}
				reg.Register(asctest.GET("/v1/userInvitations", "limit=200"), invitations)
				users := `{"data":[]}`
				if test.want == onTeam {
					users = `{"data":[{"type":"users","id":"user-1","attributes":{"username":"tester@example.com"}}]}`
				}
				reg.Register(asctest.GET("/v1/users", "filter[username]=tester@example.com"), asctest.JSON(http.StatusOK, users))
			} else {
				reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
			}
			test.register(reg)

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), test.args...)
			if code != cmd.ExitConflict || stdout != "" || !strings.Contains(stderr, test.want) || strings.Count(stderr, "Hint:") != 1 {
				t.Fatalf("exit %d, stdout %q, stderr %q, want %q", code, stdout, stderr, test.want)
			}
		})
	}
}

func TestTestFlightBetaTestersRejectsBuildFromAnotherApp(t *testing.T) {
	addArgs := []string{"testflight", "testers", "add", "--app", "app-1", "--email", "tester@example.com", "--group", "New Group", "--create-missing-groups", "--build-id", "other-build"}
	listArgs := []string{"testflight", "testers", "list", "--build-id", "other-build"}
	for _, test := range []struct {
		name, owner, message, envAppID string
		code                           int
		args                           []string
	}{
		{"other app", `{"data":{"type":"apps","id":"other-app"}}`, "does not belong", "", 2, addArgs},
		{"missing app", `{"data":null}`, "no verified owning app", "", 1, addArgs},
		{"wrong resource", `{"data":{"type":"builds","id":"app-1"}}`, "no verified owning app", "", 1, addArgs},
		{"list other app", `{"data":{"type":"apps","id":"other-app"}}`, `--build-id "other-build" does not belong to --app "app-1"`, "", 2, []string{"testflight", "testers", "list", "--app", "app-1", "--build-id", "other-build"}},
		{"add other app from ASC_APP_ID", `{"data":{"type":"apps","id":"other-app"}}`, `--build-id "other-build" belongs to app "other-app", not to app "app-1" from ASC_APP_ID or config; pass --app other-app`, "app-1", 2, []string{"testflight", "testers", "add", "--email", "tester@example.com", "--build-id", "other-build"}},
		{"list ignores app from ASC_APP_ID", "", "", "app-1", 0, listArgs},
		{"list without any app", "", "", "", 0, listArgs},
		{"export other app", `{"data":{"type":"apps","id":"other-app"}}`, `--build-id "other-build" does not belong to --app "app-1"`, "", 2, []string{"testflight", "testers", "export", "--app", "app-1", "--build-id", "other-build", "--output", "testers.csv"}},
		{"export ignores app from ASC_APP_ID", "", "", "app-1", 0, []string{"testflight", "testers", "export", "--build-id", "other-build", "--output", filepath.Join(t.TempDir(), "testers.csv")}},
		{"list missing app", `{"data":null}`, "no verified owning app", "", 1, []string{"testflight", "testers", "list", "--app", "app-1", "--build-id", "other-build"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", test.envAppID)
			reg := asctest.NewRegistry(t)
			if test.owner == "" {
				query := []string{"filter[builds]=other-build"}
				if test.args[2] == "export" {
					query = append(query, "limit=200")
				}
				reg.Register(asctest.GET("/v1/betaTesters", query...), asctest.JSON(http.StatusOK, `{"data":[]}`))
			} else {
				reg.Register(asctest.GET("/v1/builds/other-build/relationships/app"), asctest.JSON(http.StatusOK, test.owner))
			}
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), test.args...)
			if code != test.code || (code != 0 && stdout != "") || !strings.Contains(stderr, test.message) {
				t.Fatalf("stdout=%q stderr=%q code=%d", stdout, stderr, code)
			}
			if len(reg.Requests()) != 1 {
				t.Fatalf("expected one request, got %v", reg.Requests())
			}
		})
	}
}

func TestTestFlightTestersAddBuildOnlyReconcilesExistingAndConcurrentTester(t *testing.T) {
	for _, scenario := range []string{"existing", "concurrent", "new", "removed", "foreign", "duplicate"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
			visible := scenario == "existing" || scenario == "duplicate"
			creates, relationshipWrites := 0, 0
			builds := map[string]bool{"build-1": true}
			tester := map[string]any{"type": "betaTesters", "id": "tester-1", "attributes": map[string]any{
				"email": "Tester@Example.com", "firstName": "Private profile", "appDevices": []any{}, "futureAttribute": "private-value",
			}}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var data any
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/builds/build-1/relationships/app":
					data = map[string]string{"type": "apps", "id": "app-1"}
				case "GET /v1/builds/build-2/relationships/app":
					data = map[string]string{"type": "apps", "id": "app-2"}
				case "GET /v1/betaTesters":
					query := req.URL.Query()
					if query.Get("filter[email]") != "tester@example.com" || !slices.Contains([]string{"app-1", "app-2"}, query.Get("filter[apps]")) || query.Get("fields[betaTesters]") != "email,state" {
						t.Errorf("unexpected tester scope: %s", req.URL.RawQuery)
					}
					data = []any{}
					if visible {
						data = []any{tester}
					}
					if scenario == "duplicate" {
						data = []any{tester, map[string]any{"type": "betaTesters", "id": "tester-2", "attributes": map[string]string{"email": "tester@example.com"}}}
					}
					if scenario == "removed" {
						attributes := map[string]string{"email": "tester@example.com"}
						if slices.Contains(strings.Split(query.Get("fields[betaTesters]"), ","), "state") {
							attributes["state"] = "REVOKED"
						}
						stale := map[string]any{"type": "betaTesters", "id": "tester-gone", "attributes": attributes}
						data = []any{stale}
						if visible {
							data = []any{stale, tester}
						}
					}
				case "POST /v1/betaTesters":
					creates++
					if scenario == "concurrent" || scenario == "new" || scenario == "removed" {
						visible = true
					}
					if scenario == "new" || scenario == "removed" {
						builds["build-2"] = true
						w.WriteHeader(http.StatusCreated)
						data = tester
					} else {
						w.WriteHeader(http.StatusConflict)
						if _, err := io.WriteString(w, testersAddCannotAssignBody); err != nil {
							t.Error(err)
						}
						return
					}
				case "GET /v1/builds/build-1/relationships/individualTesters", "GET /v1/builds/build-2/relationships/individualTesters":
					if !visible || scenario == "duplicate" {
						t.Error("read membership without a unique in-scope tester")
					}
					data = []map[string]string{}
					if builds[strings.Split(req.URL.Path, "/")[3]] {
						data = []map[string]string{{"type": "betaTesters", "id": "tester-1"}}
					}
				case "GET /v1/betaTesters/tester-gone", "POST /v1/betaTesters/tester-gone/relationships/builds":
					w.WriteHeader(http.StatusNotFound)
					if _, err := io.WriteString(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'betaTesters' with id 'tester-gone'"}]}`); err != nil {
						t.Error(err)
					}
					return
				case "POST /v1/betaTesters/tester-1/relationships/builds":
					relationshipWrites++
					var body struct{ Data []struct{ ID, Type string } }
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if len(body.Data) != 1 || body.Data[0].ID != "build-2" || body.Data[0].Type != "builds" {
						t.Errorf("must add only the missing named build: %+v", body.Data)
					}
					builds["build-2"] = true
					w.WriteHeader(http.StatusNoContent)
					return
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					http.Error(w, "unexpected request", http.StatusBadRequest)
					return
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"data": data}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			for attempt := 0; attempt < 2; attempt++ {
				stdout, stderr, err := runRootWithDeps(t, stubServerClient(t, server), "testflight", "testers", "add",
					"--email", "tester@example.com", "--build-id", "build-1,build-2", "--first-name", "Do not overwrite", "--output", "json")
				if scenario == "foreign" || scenario == "duplicate" {
					wantCreates := 1
					if scenario == "duplicate" {
						wantCreates = 0
					}
					if err == nil || stdout != "" || creates != wantCreates || relationshipWrites != 0 {
						t.Fatalf("unsafe refusal: creates=%d writes=%d stdout=%q stderr=%q err=%v", creates, relationshipWrites, stdout, stderr, err)
					}
					break
				}
				if err != nil {
					t.Fatalf("stdout=%q stderr=%q err=%v", stdout, stderr, err)
				}
				var response struct{ Data json.RawMessage }
				if err := json.Unmarshal([]byte(stdout), &response); err != nil {
					t.Fatal(err)
				}
				var actual, expected any
				if err := json.Unmarshal(response.Data, &actual); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal([]byte(`{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com"}}`), &expected); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(actual, expected) {
					t.Fatalf("build-only response must project only scoped identity: %s", response.Data)
				}
				wantCreates, wantWrites := 0, 1
				if scenario == "concurrent" || scenario == "new" || scenario == "removed" {
					wantCreates = 1
				}
				if scenario == "new" || scenario == "removed" {
					wantWrites = 0
				}
				if creates != wantCreates || relationshipWrites != wantWrites {
					t.Fatalf("attempt %d: creates=%d relationship writes=%d", attempt, creates, relationshipWrites)
				}
			}
		})
	}
}
