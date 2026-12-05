package cmdtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// Bodies below follow responses captured from CloudKit Console's API
// (api.icloud.apple.com) for a test container.
const (
	consoleTestAppleID   = "dev@example.com"
	consoleTestCookie    = "console-cookie-secret"
	consoleContainerPath = "/v1/database/teams/TEAM123/containers/iCloud.com.example.app"

	consoleEmptyDiff       = `{"developmentSchemaUUID":"dev-uuid-1","isDeployedToProd":true,"productionSchemaUUID":"prod-uuid-1","recordTypeOperations":[],"roleOperations":[]}`
	consoleCreateDiff      = `{"developmentSchemaUUID":"dev-uuid-1","isDeployedToProd":false,"productionSchemaUUID":"prod-uuid-0","recordTypeOperations":[{"fields":[{"isUserCreated":true,"name":"title","operationType":"CREATE","simpleIndexes":[{"index":"QUERYABLE","operationType":"CREATE"}],"type":"stringType"}],"indexes":[{"index":{"fieldName":"title","indexType":"QUERYABLE","name":"_basicIndex_title:QUERYABLE","type":"QUERYABLE"},"name":"_basicIndex_title:QUERYABLE","operationType":"CREATE"}],"operationType":"CREATE","recordIdType":"stringType","recordTypeName":"Note","roles":[{"operationType":"CREATE","permission":"READ","roleId":0,"roleName":"_world"}]}],"roleOperations":[]}`
	consoleDeleteFieldDiff = `{"developmentSchemaUUID":"dev-uuid-2","isDeployedToProd":true,"productionSchemaUUID":"prod-uuid-1","recordTypeOperations":[{"fields":[{"isUserCreated":true,"name":"body","operationType":"DELETE","simpleIndexes":[],"type":"stringType"}],"indexes":[],"operationType":"MODIFY","recordIdType":"stringType","recordTypeName":"Note","roles":[]}],"roleOperations":[]}`
	consoleDeleteIndexDiff = `{"developmentSchemaUUID":"dev-uuid-2","isDeployedToProd":true,"productionSchemaUUID":"prod-uuid-1","recordTypeOperations":[{"fields":[],"indexes":[{"name":"_basicIndex_title:SORTABLE","operationType":"DELETE"}],"operationType":"MODIFY","recordIdType":"stringType","recordTypeName":"Note","roles":[]}],"roleOperations":[]}`
	consoleUnauthenticated = `{"code":401,"message":"authentication-failed","reason":"There was a problem with your request.","requestUuid":"0b4f3c2a-9a51-4d7e-8c2e-3c1d2f4e5a6b"}`
)

// seedConsoleSession writes a cached CloudKit Console session the way
// asc cloudkit console login saves it.
func seedConsoleSession(t *testing.T) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "web")
	t.Setenv("ASC_WEB_SESSION_CACHE_DIR", dir)
	t.Setenv("ASC_WEB_APPLE_ID", "")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(consoleTestAppleID))
	body, err := json.Marshal(map[string]any{
		"version":    1,
		"updated_at": time.Now().UTC(),
		"user_email": consoleTestAppleID,
		"cookies": map[string]any{
			"https://api.icloud.apple.com/": []map[string]string{{"name": "myacinfo", "value": consoleTestCookie}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "cloudkit-console-"+hex.EncodeToString(sum[:])+".json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

type consoleRequest struct {
	method string
	path   string
	query  string
	body   string
}

// consoleFake answers Console API requests from routes keyed by "METHOD path"
// and records each request. Every route value is a list of bodies served in
// turn; the last one repeats.
func consoleFake(t *testing.T, routes map[string][]string, status map[string]int) (http.RoundTripper, *[]consoleRequest) {
	t.Helper()
	var got []consoleRequest
	served := map[string]int{}
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "api.icloud.apple.com" {
			if cookie, err := req.Cookie("myacinfo"); err != nil || cookie.Value != consoleTestCookie {
				t.Fatalf("%s %s sent no Console session cookie", req.Method, req.URL.Path)
			}
		}
		var body string
		if req.Body != nil {
			data, _ := io.ReadAll(req.Body)
			body = string(data)
		}
		got = append(got, consoleRequest{req.Method, req.URL.Path, req.URL.RawQuery, body})
		key := req.Method + " " + req.URL.Path
		bodies, ok := routes[key]
		if !ok {
			t.Fatalf("unexpected request %s %s", req.Method, req.URL)
		}
		i := min(served[key], len(bodies)-1)
		served[key]++
		code := http.StatusOK
		if s, ok := status[key]; ok {
			code = s
		}
		return cloudKitJSONResponse(code, bodies[i]), nil
	}), &got
}

func requestLines(got []consoleRequest) []string {
	lines := make([]string, 0, len(got))
	for _, r := range got {
		lines = append(lines, r.method+" "+r.path)
	}
	return lines
}

func TestCloudKitSchemaDeploy(t *testing.T) {
	diffPath := "GET " + consoleContainerPath + "/schema/diff"
	promotePath := "POST " + consoleContainerPath + "/schema/dev-uuid-1/promote"
	for _, tc := range []struct {
		name         string
		args         []string
		diffs        []string
		wantRequests []string
		wantCode     int
		wantStdout   []string
		wantStderr   string
	}{
		{
			name:         "dry run is the default without confirm",
			diffs:        []string{consoleCreateDiff},
			wantRequests: []string{diffPath},
			wantCode:     rootcmd.ExitSuccess,
			wantStdout:   []string{`"dryRun":true`, `"deployed":false`, `"from":"development","to":"production"`, `"changes":[{"recordType":"Note","kind":"recordTypeAdded","severity":"nonBreaking","detail":"record type only in development"}]`, `"breakingChanges":[]`},
			wantStderr:   "Dry run: pass --confirm to deploy 1 change(s) to production.",
		},
		{
			name:         "up to date never promotes",
			args:         []string{"--confirm"},
			diffs:        []string{consoleEmptyDiff},
			wantRequests: []string{diffPath},
			wantCode:     rootcmd.ExitSuccess,
			wantStdout:   []string{`"hasChanges":false`, `"changes":[]`, `"deployed":false`},
		},
		{
			name:         "confirm promotes the development schema and verifies production",
			args:         []string{"--confirm"},
			diffs:        []string{consoleCreateDiff, consoleEmptyDiff},
			wantRequests: []string{diffPath, promotePath, diffPath},
			wantCode:     rootcmd.ExitSuccess,
			wantStdout:   []string{`"deployed":true`, `"verified":true`, `"dryRun":false`},
		},
		{
			name:         "confirm fails when production still differs",
			args:         []string{"--confirm"},
			diffs:        []string{consoleCreateDiff, consoleCreateDiff},
			wantRequests: []string{diffPath, promotePath, diffPath},
			wantCode:     rootcmd.ExitError,
			wantStdout:   []string{`"deployed":true`, `"verified":false`},
			wantStderr:   "production still differs from development by 1 change(s)",
		},
		{
			name:         "a deleted field is refused even with confirm",
			args:         []string{"--confirm"},
			diffs:        []string{consoleDeleteFieldDiff},
			wantRequests: []string{diffPath},
			wantCode:     rootcmd.ExitError,
			wantStdout:   []string{`"breakingChanges":[{"recordType":"Note","field":"body","kind":"fieldRemoved","severity":"breaking"`},
			wantStderr:   "refusing to deploy to production: Apple does not allow fieldRemoved Note.body in production",
		},
		{
			name:         "fail-on-breaking refuses a deleted index in a dry run",
			args:         []string{"--fail-on-breaking"},
			diffs:        []string{consoleDeleteIndexDiff},
			wantRequests: []string{diffPath},
			wantCode:     rootcmd.ExitError,
			wantStderr:   "--fail-on-breaking and 1 breaking change(s): indexRemoved Note.title",
		},
		{
			name:         "a deleted index is only reported without fail-on-breaking",
			diffs:        []string{consoleDeleteIndexDiff},
			wantRequests: []string{diffPath},
			wantCode:     rootcmd.ExitSuccess,
			wantStdout:   []string{`{"recordType":"Note","field":"title","kind":"indexRemoved","severity":"breaking","detail":"SORTABLE"}`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			routes := map[string][]string{diffPath: tc.diffs, promotePath: {`{}`}}
			transport, got := consoleFake(t, routes, nil)
			args := append([]string{"cloudkit", "schema", "deploy", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--output", "json"}, tc.args...)
			stdout, stderr, code := runCloudKit(t, transport, "", args...)
			if code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d; stderr = %q", code, tc.wantCode, stderr)
			}
			if lines := requestLines(*got); !slices.Equal(lines, tc.wantRequests) {
				t.Fatalf("requests = %q, want %q", lines, tc.wantRequests)
			}
			for _, want := range tc.wantStdout {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout = %q, want %q", stdout, want)
				}
			}
			if tc.wantStderr != "" && !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, tc.wantStderr)
			}
			if strings.Contains(stdout+stderr, consoleTestCookie) {
				t.Fatal("output leaked the session cookie")
			}
		})
	}
}

func TestCloudKitSchemaDeployRefusedUnderReadOnly(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	diffPath := "GET " + consoleContainerPath + "/schema/diff"
	transport, got := consoleFake(t, map[string][]string{diffPath: {consoleCreateDiff}}, nil)
	_, stderr, code := runCloudKit(t, transport, "", "--read-only", "cloudkit", "schema", "deploy", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--confirm")
	if code != rootcmd.ExitReadOnly {
		t.Fatalf("exit code = %d, want %d; stderr = %q", code, rootcmd.ExitReadOnly, stderr)
	}
	if lines := requestLines(*got); !slices.Equal(lines, []string{diffPath}) {
		t.Fatalf("requests = %q, want only the diff", lines)
	}
}

func TestCloudKitConsoleSessionErrors(t *testing.T) {
	diffPath := "GET " + consoleContainerPath + "/schema/diff"
	deployArgs := []string{"cloudkit", "schema", "deploy", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID}

	t.Run("no cached session exits 3 with the login hint", func(t *testing.T) {
		isolateCloudKitEnv(t)
		t.Setenv("ASC_WEB_SESSION_CACHE_DIR", t.TempDir())
		transport, got := consoleFake(t, map[string][]string{}, nil)
		_, stderr, code := runCloudKit(t, transport, "", deployArgs...)
		if code != rootcmd.ExitAuth {
			t.Fatalf("exit code = %d, want %d; stderr = %q", code, rootcmd.ExitAuth, stderr)
		}
		if len(*got) != 0 || !strings.Contains(stderr, "no CloudKit Console session for "+consoleTestAppleID) || !strings.Contains(stderr, "asc cloudkit console login") {
			t.Fatalf("requests = %v, stderr = %q", *got, stderr)
		}
	})

	t.Run("an expired Apple sign-in exits 3 after one renewal attempt", func(t *testing.T) {
		isolateCloudKitEnv(t)
		seedConsoleSession(t)
		var got []string
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			got = append(got, req.Method+" "+req.URL.Host+req.URL.Path)
			switch req.URL.Host {
			case "api.icloud.apple.com":
				return cloudKitJSONResponse(http.StatusUnauthorized, consoleUnauthenticated), nil
			case "icloud.developer.apple.com":
				resp := cloudKitJSONResponse(http.StatusFound, "")
				resp.Header.Set("Location", "https://idmsa.apple.com/IDMSWebAuth/signin?appIdKey=k&path=%2Fdashboard%2F&rv=4")
				return resp, nil
			}
			return cloudKitJSONResponse(http.StatusOK, "<html>sign in</html>"), nil
		})
		_, stderr, code := runCloudKit(t, transport, "", deployArgs...)
		if code != rootcmd.ExitAuth {
			t.Fatalf("exit code = %d, want %d; stderr = %q", code, rootcmd.ExitAuth, stderr)
		}
		want := []string{"GET api.icloud.apple.com" + consoleContainerPath + "/schema/diff", "GET icloud.developer.apple.com/dashboard/", "GET idmsa.apple.com/IDMSWebAuth/signin"}
		if !slices.Equal(got, want) {
			t.Fatalf("requests = %q, want %q", got, want)
		}
		if !strings.Contains(stderr, "CloudKit Console session for "+consoleTestAppleID+" expired") || !strings.Contains(stderr, "asc cloudkit console login") {
			t.Fatalf("stderr = %q", stderr)
		}
	})

	t.Run("an unknown container names the container", func(t *testing.T) {
		isolateCloudKitEnv(t)
		seedConsoleSession(t)
		transport, _ := consoleFake(t,
			map[string][]string{diffPath: {`{"code":403,"message":"authorization-failed","reason":"User doesn't have access to container or container does not exist","requestUuid":"1d2c3b4a-0000-4000-8000-000000000000"}`}},
			map[string]int{diffPath: http.StatusForbidden})
		_, stderr, code := runCloudKit(t, transport, "", deployArgs...)
		if code != rootcmd.ExitNotFound {
			t.Fatalf("exit code = %d, want %d; stderr = %q", code, rootcmd.ExitNotFound, stderr)
		}
		if !strings.Contains(stderr, "container iCloud.com.example.app in team TEAM123") {
			t.Fatalf("stderr = %q", stderr)
		}
	})
}

func TestCloudKitAdminTeamMembersAndSubscriptionTypes(t *testing.T) {
	t.Run("team members drop Apple's account identifiers", func(t *testing.T) {
		isolateCloudKitEnv(t)
		seedConsoleSession(t)
		route := "GET " + consoleContainerPath + "/teamMembers"
		body := `{"members":[{"appleId":"dev@example.com","containerUserId":"_c0ffee","dsid":"1234567890","firstName":"Ada","lastName":"Lovelace","permissions":["READ","WRITE"],"programAdmin":true}]}`
		for _, format := range []string{"json", "table", "markdown"} {
			transport, _ := consoleFake(t, map[string][]string{route: {body}}, nil)
			stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "admin", "team-members", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--output", format)
			if code != rootcmd.ExitSuccess || strings.Contains(stdout, "1234567890") || strings.Contains(stdout, "_c0ffee") || !strings.Contains(stdout, "dev@example.com") {
				t.Fatalf("%s: exit %d, stdout %q, stderr %q; want the member without dsid or containerUserId", format, code, stdout, stderr)
			}
		}
	})
	t.Run("subscription types take no --database", func(t *testing.T) {
		isolateCloudKitEnv(t)
		seedConsoleSession(t)
		transport, got := consoleFake(t, map[string][]string{}, nil)
		_, _, code := runCloudKit(t, transport, "", "cloudkit", "admin", "subscription-types", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--environment", "production", "--database", "private")
		if code != rootcmd.ExitUsage || len(*got) != 0 {
			t.Fatalf("exit %d after %d request(s); want a usage error before any request", code, len(*got))
		}
	})
}

func TestCloudKitConsoleReadRequestShape(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		route     string
		wantQuery []string
		body      string
	}{
		{
			name:  "schema history",
			args:  []string{"schema", "history", "--environment", "production"},
			route: "GET " + consoleContainerPath + "/environments/PRODUCTION/schema/history",
			body:  `{"developmentSchemaUuid":"dev-uuid-1","productionSchemaUuid":"prod-uuid-1","schemas":[]}`,
		},
		{
			name:  "record types",
			args:  []string{"admin", "record-types", "--environment", "development"},
			route: "GET " + consoleContainerPath + "/environments/DEVELOPMENT/recordTypes",
			body:  `{"recordTypes":[]}`,
		},
		{
			name:  "team members take no environment",
			args:  []string{"admin", "team-members"},
			route: "GET " + consoleContainerPath + "/teamMembers",
			body:  `{"members":[]}`,
		},
		{
			name:  "subscription types of the public database",
			args:  []string{"admin", "subscription-types", "--environment", "production"},
			route: "GET " + consoleContainerPath + "/environments/PRODUCTION/databases/PUBLIC/subscriptionTypes",
			body:  `{"subscriptionTypes":[]}`,
		},
		{
			name:      "telemetry",
			args:      []string{"telemetry", "--environment", "production", "--metric", "errors", "--since", "2h"},
			route:     "POST /v1/chart/telemetry/database/operation/teams/TEAM123/containers/iCloud.com.example.app/environments/PRODUCTION",
			wantQuery: []string{"chartId=TOTAL_ERRORS", "granularity=CUSTOM"},
			body:      `{"charts":[{"type":"timeSeriesChart","series":[{"data":[{"time":"2026-12-05T14:00:00Z","value":9}],"name":"Errors"}],"title":"Errors","valueFormat":"NUMBER"}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			transport, got := consoleFake(t, map[string][]string{tc.route: {tc.body}}, nil)
			args := append([]string{"cloudkit"}, tc.args...)
			args = append(args, "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--output", "json")
			stdout, stderr, code := runCloudKit(t, transport, "", args...)
			if code != rootcmd.ExitSuccess {
				t.Fatalf("exit code = %d, stderr = %q", code, stderr)
			}
			if lines := requestLines(*got); !slices.Equal(lines, []string{tc.route}) {
				t.Fatalf("requests = %q, want %q", lines, tc.route)
			}
			if strings.TrimSpace(stdout) != tc.body {
				t.Fatalf("stdout = %q, want Apple's body", stdout)
			}
			for _, want := range tc.wantQuery {
				if !strings.Contains((*got)[0].query, want) {
					t.Fatalf("query = %q, want %q", (*got)[0].query, want)
				}
			}
			if strings.HasPrefix(tc.route, "POST") {
				var window struct {
					StartTime string            `json:"startTime"`
					EndTime   string            `json:"endTime"`
					Filters   []json.RawMessage `json:"filters"`
				}
				if err := json.Unmarshal([]byte((*got)[0].body), &window); err != nil || window.Filters == nil {
					t.Fatalf("body = %q, want a time window with filters", (*got)[0].body)
				}
				start, err1 := time.Parse(time.RFC3339, window.StartTime)
				end, err2 := time.Parse(time.RFC3339, window.EndTime)
				if err1 != nil || err2 != nil || end.Sub(start) != 2*time.Hour {
					t.Fatalf("window = %s..%s, want 2h", window.StartTime, window.EndTime)
				}
			}
		})
	}
}

func TestCloudKitLogsPaginateMovesTheWindowBack(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	logsPath := "POST /v1/logs/database/teams/TEAM123/containers/iCloud.com.example.app/environments/PRODUCTION/logs2"
	entry := func(id, at string) string {
		return `{"database":"PUBLIC","executionTimeMs":"12","interfaceType":"WEB","operationType":"RecordQuery","overallStatus":"SUCCESS","platform":"Other","requestId":"` + id + `","time":"` + at + `","userId":"_u"}`
	}
	pages := []string{
		`{"logs":[` + entry("r1", "2026-12-05T15:56:11.812Z") + `,` + entry("r2", "2026-12-05T15:53:14.807Z") + `],"totalCount":2}`,
		`{"logs":[` + entry("r2", "2026-12-05T15:53:14.807Z") + `,` + entry("r3", "2026-12-05T15:50:00.000Z") + `],"totalCount":2}`,
		`{"logs":[` + entry("r4", "2026-12-05T15:40:00.000Z") + `],"totalCount":1}`,
	}
	transport, got := consoleFake(t, map[string][]string{logsPath: pages}, nil)
	stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "logs", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID,
		"--environment", "production", "--start", "2026-12-05T15:00:00Z", "--end", "2026-12-05T16:00:00Z", "--limit", "2", "--paginate", "--output", "json")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	var out struct {
		Logs []struct {
			RequestID string `json:"requestId"`
		} `json:"logs"`
		TotalCount int `json:"totalCount"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout = %q: %v", stdout, err)
	}
	var ids []string
	for _, l := range out.Logs {
		ids = append(ids, l.RequestID)
	}
	if !slices.Equal(ids, []string{"r1", "r2", "r3", "r4"}) || out.TotalCount != 4 {
		t.Fatalf("logs = %v (total %d), want r1..r4 once each", ids, out.TotalCount)
	}
	wantEnds := []string{"2026-12-05T16:00:00.000Z", "2026-12-05T15:53:14.808Z", "2026-12-05T15:50:00.001Z"}
	for i, req := range *got {
		if !strings.Contains(req.query, "limit=2") || !strings.Contains(req.body, `"startTime":"2026-12-05T15:00:00.000Z"`) || !strings.Contains(req.body, `"endTime":"`+wantEnds[i]+`"`) {
			t.Fatalf("request %d = %+v, want limit=2 and window ending %s", i, req, wantEnds[i])
		}
	}
}

func TestCloudKitConsoleUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"deploy needs a container", []string{"schema", "deploy"}, "--container is required"},
		{"dry run and confirm conflict", []string{"schema", "deploy", "--container", "C", "--dry-run", "--confirm"}, "--dry-run and --confirm are mutually exclusive"},
		{"history needs an environment", []string{"schema", "history", "--container", "C"}, "--environment is required"},
		{"unknown environment", []string{"admin", "roles", "--container", "C", "--environment", "staging"}, "--environment must be development or production"},
		{"unknown metric", []string{"telemetry", "--container", "C", "--environment", "production", "--metric", "cpu"}, "--metric must be one of:"},
		{"since and start conflict", []string{"logs", "--container", "C", "--environment", "production", "--since", "1h", "--start", "2026-12-05T00:00:00Z"}, "--since and --start are mutually exclusive"},
		{"logs limit bound", []string{"logs", "--container", "C", "--environment", "production", "--limit", "1001"}, "--limit must be between 1 and 1000"},
		{"logout needs confirm", []string{"console", "logout"}, "--confirm is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			transport, got := consoleFake(t, map[string][]string{}, nil)
			_, stderr, code := runCloudKit(t, transport, "", append([]string{"cloudkit"}, tc.args...)...)
			if code != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d; stderr = %q", code, rootcmd.ExitUsage, stderr)
			}
			if len(*got) != 0 || !strings.Contains(stderr, tc.want) {
				t.Fatalf("requests = %v, stderr = %q, want %q", *got, stderr, tc.want)
			}
		})
	}
}
