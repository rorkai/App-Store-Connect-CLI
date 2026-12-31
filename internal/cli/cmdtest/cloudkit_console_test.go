package cmdtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	webcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// Bodies below follow responses captured from CloudKit Console's API
// (api.icloud.apple.com) for a test container.
const (
	consoleTestAppleID   = "dev@example.com"
	consoleTestCookie    = "console-cookie-secret"
	consoleContainerPath = "/v1/database/teams/TEAM123/containers/iCloud.com.example.app"

	consoleEmptyDiff       = `{"developmentSchemaUUID":"dev-uuid-1","isDeployedToProd":true,"productionSchemaUUID":"prod-uuid-1","recordTypeOperations":[],"roleOperations":[]}`
	consoleCreateDiff      = `{"developmentSchemaUUID":"dev-uuid-1","isDeployedToProd":false,"productionSchemaUUID":"prod-uuid-0","recordTypeOperations":[{"fields":[{"isUserCreated":true,"name":"title","operationType":"CREATE","simpleIndexes":[{"index":"QUERYABLE","operationType":"CREATE"}],"type":"stringType"}],"indexes":[{"index":{"fieldName":"title","indexType":"QUERYABLE","name":"_basicIndex_title:QUERYABLE","type":"QUERYABLE"},"name":"_basicIndex_title:QUERYABLE","operationType":"CREATE"}],"operationType":"CREATE","recordIdType":"stringType","recordTypeName":"Note","roles":[{"operationType":"CREATE","permission":"READ","roleId":0,"roleName":"_world"}]}],"roleOperations":[]}`
	consoleDeleteFieldDiff = `{"developmentSchemaUUID":"dev-uuid-2","isDeployedToProd":true,"productionSchemaUUID":"prod-uuid-1","recordTypeOperations":[{"fields":[{"isUserCreated":true,"name":"body","operationType":"DELETE","simpleIndexes":[],"type":"stringType"}],"indexes":[],"operationType":"UPDATE","recordIdType":"stringType","recordTypeName":"Note","roles":[]}],"roleOperations":[]}`
	consoleDeleteIndexDiff = `{"developmentSchemaUUID":"dev-uuid-2","isDeployedToProd":true,"productionSchemaUUID":"prod-uuid-1","recordTypeOperations":[{"fields":[],"indexes":[{"name":"_basicIndex_title:SORTABLE","operationType":"DELETE"}],"operationType":"UPDATE","recordIdType":"stringType","recordTypeName":"Note","roles":[]}],"roleOperations":[]}`
	consoleIndexAddDiff    = `{"developmentSchemaUUID":"dev-uuid-1","isDeployedToProd":false,"productionSchemaUUID":"prod-uuid-1","recordTypeOperations":[{"fields":[{"isQueryable":true,"isSearchable":false,"isSortable":false,"isUserCreated":true,"name":"body","operationType":"UPDATE","simpleIndexes":[{"index":"QUERYABLE","operationType":"CREATE"}],"type":"stringType"}],"indexes":[{"index":{"type":"basic","fieldName":"body","indexType":"QUERYABLE","name":"_basicIndex_body:QUERYABLE"},"name":"_basicIndex_body:QUERYABLE","operationType":"CREATE"}],"operationType":"UPDATE","recordIdType":"stringType","recordTypeName":"Note","roles":[]}],"roleOperations":[]}`
	consoleTypeChangeDiff  = `{"developmentSchemaUUID":"dev-uuid-1","isDeployedToProd":false,"productionSchemaUUID":"prod-uuid-1","recordTypeOperations":[{"fields":[{"isUserCreated":true,"name":"body","operationType":"UPDATE","simpleIndexes":[{"index":"QUERYABLE","operationType":"CREATE"}],"type":"int64Type"}],"indexes":[{"name":"_basicIndex_body:QUERYABLE","operationType":"CREATE"}],"operationType":"UPDATE","recordIdType":"stringType","recordTypeName":"Note","roles":[]}],"roleOperations":[]}`
	consoleUnknownOpDiff   = `{"developmentSchemaUUID":"dev-uuid-1","isDeployedToProd":false,"productionSchemaUUID":"prod-uuid-1","recordTypeOperations":[],"roleOperations":[],"zoneOperations":[{"operationType":"CREATE","zoneName":"Shared"}]}`
	consoleDeployedDiff    = `{"developmentSchemaUUID":"dev-uuid-1","isDeployedToProd":true,"productionSchemaUUID":"prod-uuid-2","recordTypeOperations":[],"roleOperations":[]}`
	consoleNoteSchema      = "DEFINE SCHEMA\n\n    RECORD TYPE Note (\n        \"___recordID\"   REFERENCE QUERYABLE,\n        body            %s,\n        GRANT READ TO \"_world\"\n    );\n"
	consoleUnauthenticated = `{"code":401,"message":"authentication-failed","reason":"There was a problem with your request.","requestUuid":"0b4f3c2a-9a51-4d7e-8c2e-3c1d2f4e5a6b"}`
)

// seedConsoleSession caches the asc web session of consoleTestAppleID with
// the Apple sign-in cookie on the IdMSA origin, where a web sign-in keeps it.
func seedConsoleSession(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "web")
	t.Setenv("ASC_WEB_SESSION_CACHE_DIR", dir)
	t.Setenv("ASC_WEB_SESSION_CACHE_BACKEND", "file")
	t.Setenv("ASC_WEB_APPLE_ID", "")
	t.Setenv(webPasswordEnvNameForTest(), "")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(consoleTestAppleID))
	body, err := json.Marshal(map[string]any{
		"version":     1,
		"updated_at":  time.Now().UTC(),
		"user_email":  consoleTestAppleID,
		"provider_id": 111,
		"cookies": map[string]any{
			"https://idmsa.apple.com/": []map[string]string{{"name": "myacinfo", "value": consoleTestCookie}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session-"+hex.EncodeToString(sum[:])+".json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

type consoleRequest struct {
	method string
	path   string
	query  string
	body   string
}

// consoleFake answers Console API requests from routes keyed by "METHOD path"
// and records each request. Every route value is a list of bodies served in
// turn; the last one repeats. The session check, GET /users/current/setup,
// answers 204 unless routed and is not recorded. It serves both the CloudKit
// clients and the web session code.
func consoleFake(t *testing.T, routes map[string][]string, status map[string]int) (http.RoundTripper, *[]consoleRequest) {
	t.Helper()
	var got []consoleRequest
	served := map[string]int{}
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "api.icloud.apple.com" {
			if cookie, err := req.Cookie("myacinfo"); err != nil || cookie.Value != consoleTestCookie || len(req.Cookies()) != 1 {
				t.Fatalf("%s %s sent cookies %v, want only the Apple sign-in cookie", req.Method, req.URL.Path, req.Cookies())
			}
		}
		key := req.Method + " " + req.URL.Path
		bodies, ok := routes[key]
		if !ok && key == "GET /users/current/setup" {
			return cloudKitJSONResponse(http.StatusNoContent, ""), nil
		}
		var body string
		if req.Body != nil {
			data, _ := io.ReadAll(req.Body)
			body = string(data)
		}
		got = append(got, consoleRequest{req.Method, req.URL.Path, req.URL.RawQuery, body})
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
	})
	swapConsoleDefaultTransport(t, rt)
	return rt, &got
}

// consoleDefaultTransport is the default transport of one test, so a test can
// call consoleFake again without waiting on its own SwapDefaultTransport lock.
type consoleDefaultTransport struct{ rt http.RoundTripper }

func (c *consoleDefaultTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return c.rt.RoundTrip(req)
}

var (
	consoleDefaultTransportsMu sync.Mutex
	consoleDefaultTransports   = map[*testing.T]*consoleDefaultTransport{}
)

func swapConsoleDefaultTransport(t *testing.T, rt http.RoundTripper) {
	t.Helper()
	consoleDefaultTransportsMu.Lock()
	if current, ok := consoleDefaultTransports[t]; ok {
		current.rt = rt
		consoleDefaultTransportsMu.Unlock()
		return
	}
	current := &consoleDefaultTransport{rt: rt}
	consoleDefaultTransports[t] = current
	consoleDefaultTransportsMu.Unlock()
	t.Cleanup(func() {
		consoleDefaultTransportsMu.Lock()
		delete(consoleDefaultTransports, t)
		consoleDefaultTransportsMu.Unlock()
	})
	asctest.SwapDefaultTransport(t, current)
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
	devExport := "GET " + consoleContainerPath + "/environments/DEVELOPMENT/schema/export"
	prodExport := "GET " + consoleContainerPath + "/environments/PRODUCTION/schema/export"
	for _, tc := range []struct {
		name         string
		args         []string
		diffs        []string
		devType      string
		wantRequests []string
		wantCode     int
		wantStdout   []string
		wantStderr   string
	}{
		{
			name:         "neither dry run nor confirm prints the plan and requires confirm",
			diffs:        []string{consoleCreateDiff},
			wantRequests: []string{diffPath, devExport, prodExport},
			wantCode:     rootcmd.ExitUsage,
			wantStdout:   []string{`"dryRun":true`, `"deployed":false`, `"kind":"recordTypeAdded"`},
			wantStderr:   "--confirm is required",
		},
		{
			name:         "dry run wins over confirm",
			args:         []string{"--dry-run", "--confirm"},
			diffs:        []string{consoleCreateDiff},
			wantRequests: []string{diffPath, devExport, prodExport},
			wantCode:     rootcmd.ExitSuccess,
			wantStdout:   []string{`"dryRun":true`, `"deployed":false`, `"from":"development","to":"production"`, `"changes":[{"recordType":"Note","kind":"recordTypeAdded","severity":"nonBreaking","detail":"record type only in development"}]`, `"breakingChanges":[]`},
			wantStderr:   "Dry run: pass --confirm to deploy 1 change(s) to production.",
		},
		{
			name:         "up to date without flags exits 0",
			diffs:        []string{consoleEmptyDiff},
			wantRequests: []string{diffPath},
			wantCode:     rootcmd.ExitSuccess,
			wantStdout:   []string{`"hasChanges":false`},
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
			wantRequests: []string{diffPath, devExport, prodExport, promotePath, diffPath},
			wantCode:     rootcmd.ExitSuccess,
			wantStdout:   []string{`"deployed":true`, `"verified":true`, `"dryRun":false`},
		},
		{
			name:         "confirm fails when production still differs",
			args:         []string{"--confirm"},
			diffs:        []string{consoleCreateDiff, consoleCreateDiff},
			wantRequests: []string{diffPath, devExport, prodExport, promotePath, diffPath},
			wantCode:     rootcmd.ExitError,
			wantStdout:   []string{`"deployed":true`, `"verified":false`},
			wantStderr:   "CloudKit does not show development schema dev-uuid-1 in production (production schema prod-uuid-0, 1 operation(s) left); run asc cloudkit schema deploy --team-id TEAM123 --container iCloud.com.example.app",
		},
		{
			name:         "a deleted field is refused even with confirm",
			args:         []string{"--confirm"},
			diffs:        []string{consoleDeleteFieldDiff},
			wantRequests: []string{diffPath, devExport, prodExport},
			wantCode:     rootcmd.ExitError,
			wantStdout:   []string{`"breakingChanges":[{"recordType":"Note","field":"body","kind":"fieldRemoved","severity":"breaking"`},
			wantStderr:   "refusing to deploy to production: Apple does not allow fieldRemoved Note.body in production",
		},
		{
			name:         "fail-on-breaking refuses a deleted index in a dry run",
			args:         []string{"--fail-on-breaking"},
			diffs:        []string{consoleDeleteIndexDiff},
			wantRequests: []string{diffPath, devExport, prodExport},
			wantCode:     rootcmd.ExitError,
			wantStderr:   "--fail-on-breaking and 1 breaking change(s): indexRemoved Note.title",
		},
		{
			name:         "an index added to an existing field deploys",
			args:         []string{"--confirm"},
			diffs:        []string{consoleIndexAddDiff, consoleDeployedDiff},
			devType:      "STRING QUERYABLE",
			wantRequests: []string{diffPath, devExport, prodExport, promotePath, diffPath},
			wantCode:     rootcmd.ExitSuccess,
			wantStdout:   []string{`"changes":[{"recordType":"Note","field":"body","kind":"indexAdded","severity":"nonBreaking","detail":"QUERYABLE"}]`, `"breakingChanges":[]`, `"deployed":true`, `"verified":true`},
		},
		{
			name:         "a field type change is refused",
			args:         []string{"--confirm"},
			diffs:        []string{consoleTypeChangeDiff},
			devType:      "INT64 QUERYABLE",
			wantRequests: []string{diffPath, devExport, prodExport},
			wantCode:     rootcmd.ExitError,
			wantStdout:   []string{`{"recordType":"Note","field":"body","kind":"fieldTypeChanged","severity":"breaking","detail":"STRING -\u003e INT64"}`},
			wantStderr:   "Apple does not allow fieldTypeChanged Note.body in production",
		},
		{
			name:         "an operation asc cannot read is refused, not up to date",
			args:         []string{"--confirm"},
			diffs:        []string{consoleUnknownOpDiff},
			wantRequests: []string{diffPath, devExport, prodExport},
			wantCode:     rootcmd.ExitError,
			wantStdout:   []string{`"hasChanges":true`, `"kind":"unknown","severity":"breaking","detail":"Apple's diff has 1 zoneOperations"`},
			wantStderr:   "asc cannot read 1 change(s) in Apple's diff",
		},
		{
			name:         "a deleted index is only reported without fail-on-breaking",
			args:         []string{"--dry-run"},
			diffs:        []string{consoleDeleteIndexDiff},
			wantRequests: []string{diffPath, devExport, prodExport},
			wantCode:     rootcmd.ExitSuccess,
			wantStdout:   []string{`{"recordType":"Note","field":"title","kind":"indexRemoved","severity":"breaking","detail":"SORTABLE"}`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			devType := tc.devType
			if devType == "" {
				devType = "STRING"
			}
			routes := map[string][]string{
				diffPath: tc.diffs, promotePath: {`{}`},
				devExport: {fmt.Sprintf(consoleNoteSchema, devType)}, prodExport: {fmt.Sprintf(consoleNoteSchema, "STRING")},
			}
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

func TestCloudKitSchemaDeployPlanShowsTheSchemaDiff(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	diffPath := "GET " + consoleContainerPath + "/schema/diff"
	devExport := "GET " + consoleContainerPath + "/environments/DEVELOPMENT/schema/export"
	prodExport := "GET " + consoleContainerPath + "/environments/PRODUCTION/schema/export"
	development := "DEFINE SCHEMA\n\n    RECORD TYPE Note (\n        \"___recordID\"   REFERENCE,\n        body            STRING QUERYABLE,\n        GRANT READ TO \"_world\"\n    );\n"
	production := fmt.Sprintf(consoleNoteSchema, "STRING")
	transport, _ := consoleFake(t, map[string][]string{diffPath: {consoleIndexAddDiff}, devExport: {development}, prodExport: {production}}, nil)
	stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "schema", "deploy", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--dry-run", "--output", "json")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d; stderr = %q", code, stderr)
	}
	var got asc.CloudKitSchemaDiffResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout = %q: %v", stdout, err)
	}
	want, err := cloudkitcore.DiffSchemas(t.Context(), "development", "production", development, production, true)
	if err != nil {
		t.Fatal(err)
	}
	if want.AddedLines == 0 || len(want.Warnings) == 0 {
		t.Fatalf("fixture has no line changes or warnings: %+v", want)
	}
	if got.AddedLines != want.AddedLines || got.RemovedLines != want.RemovedLines || got.UnifiedDiff != want.UnifiedDiff || !slices.Equal(got.Warnings, want.Warnings) {
		t.Fatalf("deploy plan = +%d/-%d %q %v, schema diff = +%d/-%d %q %v", got.AddedLines, got.RemovedLines, got.UnifiedDiff, got.Warnings, want.AddedLines, want.RemovedLines, want.UnifiedDiff, want.Warnings)
	}
}

func TestCloudKitSchemaDeployPromotesOnceWhenVerifyIsRejected(t *testing.T) {
	diffPath := consoleContainerPath + "/schema/diff"
	promotePath := consoleContainerPath + "/schema/dev-uuid-1/promote"
	for _, tc := range []struct {
		name       string
		renewed    bool
		wantCode   int
		wantStdout []string
	}{
		{"renewed session verifies without promoting again", true, rootcmd.ExitSuccess, []string{`"deployed":true`, `"verified":true`}},
		{"expired session still prints the receipt", false, rootcmd.ExitAuth, []string{`"deployed":true`, `"verified":false`, `"error":"deployed, but could not verify production: CloudKit Console session for ` + consoleTestAppleID + ` expired"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			diffs, promotes := 0, 0
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Host + " " + req.URL.Path {
				case "api.icloud.apple.com " + diffPath:
					diffs++
					switch {
					case diffs == 1:
						return cloudKitJSONResponse(http.StatusOK, consoleCreateDiff), nil
					case diffs == 2 || !tc.renewed:
						return cloudKitJSONResponse(http.StatusUnauthorized, consoleUnauthenticated), nil
					}
					return cloudKitJSONResponse(http.StatusOK, consoleDeployedDiff), nil
				case "api.icloud.apple.com " + promotePath:
					promotes++
					return cloudKitJSONResponse(http.StatusOK, `{}`), nil
				case "api.icloud.apple.com " + consoleContainerPath + "/environments/DEVELOPMENT/schema/export", "api.icloud.apple.com " + consoleContainerPath + "/environments/PRODUCTION/schema/export":
					return cloudKitJSONResponse(http.StatusOK, fmt.Sprintf(consoleNoteSchema, "STRING")), nil
				case "api.icloud.apple.com /users/current/setup":
					if diffs >= 2 && !tc.renewed {
						return cloudKitJSONResponse(421, `{"code":421,"message":"user-authentication-required"}`), nil
					}
					return cloudKitJSONResponse(http.StatusNoContent, ""), nil
				}
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			})
			swapConsoleDefaultTransport(t, transport)
			stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "schema", "deploy", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--confirm", "--output", "json")
			if code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d; stderr = %q", code, tc.wantCode, stderr)
			}
			if promotes != 1 {
				t.Fatalf("promote sent %d times, want exactly once", promotes)
			}
			for _, want := range tc.wantStdout {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout = %q, want %q", stdout, want)
				}
			}
		})
	}
}

func TestCloudKitSchemaDeployPromoteOutcomes(t *testing.T) {
	diffPath := consoleContainerPath + "/schema/diff"
	promotePath := consoleContainerPath + "/schema/dev-uuid-1/promote"
	for _, tc := range []struct {
		name         string
		promote      []int
		wantPromotes int
		wantCode     int
		wantStdout   []string
		wantStderr   string
	}{
		{"a 401 renews the session and promotes once more", []int{http.StatusUnauthorized, http.StatusOK}, 2, rootcmd.ExitSuccess, []string{`"deployed":true`, `"verified":true`}, ""},
		{"a redirect is an unknown outcome and is not retried", []int{http.StatusFound}, 1, rootcmd.ExitError, []string{`"deployed":false`, `"deployOutcome":"unknown"`}, "asc cloudkit schema diff --team-id TEAM123 --container iCloud.com.example.app --from development --to production"},
		{"a 5xx is an unknown outcome", []int{http.StatusBadGateway}, 1, rootcmd.ExitError, []string{`"deployed":false`, `"deployOutcome":"unknown"`}, "may or may not have reached production"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			diffs, promotes := 0, 0
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Host + " " + req.URL.Path {
				case "api.icloud.apple.com " + diffPath:
					diffs++
					if diffs == 1 {
						return cloudKitJSONResponse(http.StatusOK, consoleCreateDiff), nil
					}
					return cloudKitJSONResponse(http.StatusOK, consoleDeployedDiff), nil
				case "api.icloud.apple.com " + promotePath:
					status := tc.promote[min(promotes, len(tc.promote)-1)]
					promotes++
					switch status {
					case http.StatusOK:
						return cloudKitJSONResponse(status, `{}`), nil
					case http.StatusUnauthorized:
						return cloudKitJSONResponse(status, consoleUnauthenticated), nil
					}
					resp := cloudKitJSONResponse(status, "")
					resp.Header.Set("Location", "https://idmsa.apple.com/IDMSWebAuth/signin")
					return resp, nil
				case "api.icloud.apple.com " + consoleContainerPath + "/environments/DEVELOPMENT/schema/export", "api.icloud.apple.com " + consoleContainerPath + "/environments/PRODUCTION/schema/export":
					return cloudKitJSONResponse(http.StatusOK, fmt.Sprintf(consoleNoteSchema, "STRING")), nil
				case "api.icloud.apple.com /users/current/setup":
					return cloudKitJSONResponse(http.StatusNoContent, ""), nil
				}
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			})
			swapConsoleDefaultTransport(t, transport)
			stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "schema", "deploy", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--confirm", "--output", "json")
			if code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d; stderr = %q", code, tc.wantCode, stderr)
			}
			if promotes != tc.wantPromotes {
				t.Fatalf("promote sent %d times, want %d", promotes, tc.wantPromotes)
			}
			for _, want := range tc.wantStdout {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout = %q, want %q", stdout, want)
				}
			}
			if !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, tc.wantStderr)
			}
		})
	}
}

func TestCloudKitSchemaDeployRefusedUnderReadOnly(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	diffPath := "GET " + consoleContainerPath + "/schema/diff"
	devExport := "GET " + consoleContainerPath + "/environments/DEVELOPMENT/schema/export"
	prodExport := "GET " + consoleContainerPath + "/environments/PRODUCTION/schema/export"
	export := []string{fmt.Sprintf(consoleNoteSchema, "STRING")}
	transport, got := consoleFake(t, map[string][]string{diffPath: {consoleCreateDiff}, devExport: export, prodExport: export}, nil)
	_, stderr, code := runCloudKit(t, transport, "", "--read-only", "cloudkit", "schema", "deploy", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--confirm")
	if code != rootcmd.ExitReadOnly {
		t.Fatalf("exit code = %d, want %d; stderr = %q", code, rootcmd.ExitReadOnly, stderr)
	}
	if lines := requestLines(*got); !slices.Equal(lines, []string{diffPath, devExport, prodExport}) {
		t.Fatalf("requests = %q, want only reads", lines)
	}
}

func TestCloudKitConsoleSessionErrors(t *testing.T) {
	diffPath := "GET " + consoleContainerPath + "/schema/diff"
	deployArgs := []string{"cloudkit", "schema", "deploy", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID}

	t.Run("no cached session exits 3 with the login hint", func(t *testing.T) {
		isolateCloudKitEnv(t)
		seedConsoleSession(t)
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

	t.Run("a session the Console rejects exits 3 after one renewal", func(t *testing.T) {
		setupPath := "GET /users/current/setup"
		expired := `{"code":421,"message":"user-authentication-required"}`
		for name, tc := range map[string]struct {
			routes map[string][]string
			want   []string
		}{
			"at the session check":                      {map[string][]string{setupPath: {expired}}, []string{setupPath}},
			"mid-command, renewed by the session check": {map[string][]string{diffPath: {consoleUnauthenticated}}, []string{diffPath, diffPath}},
		} {
			t.Run(name, func(t *testing.T) {
				isolateCloudKitEnv(t)
				seedConsoleSession(t)
				status := map[string]int{diffPath: http.StatusUnauthorized}
				if bodies := tc.routes[setupPath]; len(bodies) > 0 {
					status[setupPath] = 421
				}
				transport, got := consoleFake(t, tc.routes, status)
				_, stderr, code := runCloudKit(t, transport, "", deployArgs...)
				if code != rootcmd.ExitAuth {
					t.Fatalf("exit code = %d, want %d; stderr = %q", code, rootcmd.ExitAuth, stderr)
				}
				if lines := requestLines(*got); !slices.Equal(lines, tc.want) {
					t.Fatalf("requests = %q, want %q", lines, tc.want)
				}
				if !strings.Contains(stderr, "CloudKit Console session for "+consoleTestAppleID+" expired") || !strings.Contains(stderr, "asc cloudkit console login") {
					t.Fatalf("stderr = %q", stderr)
				}
			})
		}
	})

	t.Run("a session that expires mid-command exits 3 without a second try", func(t *testing.T) {
		isolateCloudKitEnv(t)
		seedConsoleSession(t)
		var got []string
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			got = append(got, req.Method+" "+req.URL.Path)
			switch {
			case req.URL.Path == "/users/current/setup" && len(got) == 1:
				return cloudKitJSONResponse(http.StatusNoContent, ""), nil
			case req.URL.Path == "/users/current/setup":
				return cloudKitJSONResponse(421, `{"code":421,"message":"user-authentication-required"}`), nil
			}
			return cloudKitJSONResponse(http.StatusUnauthorized, consoleUnauthenticated), nil
		})
		swapConsoleDefaultTransport(t, transport)
		_, stderr, code := runCloudKit(t, transport, "", deployArgs...)
		want := []string{"GET /users/current/setup", diffPath, "GET /users/current/setup"}
		if code != rootcmd.ExitAuth || !slices.Equal(got, want) || !strings.Contains(stderr, "CloudKit Console session for "+consoleTestAppleID+" expired") {
			t.Fatalf("exit code = %d, requests = %q (want %q), stderr = %q", code, got, want, stderr)
		}
	})

	t.Run("another account's session is never used", func(t *testing.T) {
		isolateCloudKitEnv(t)
		seedConsoleSession(t)
		transport, got := consoleFake(t, map[string][]string{}, nil)
		args := append(slices.Clone(deployArgs[:len(deployArgs)-1]), "other@example.com")
		_, stderr, code := runCloudKit(t, transport, "", args...)
		if code != rootcmd.ExitAuth || len(*got) != 0 || !strings.Contains(stderr, "no CloudKit Console session for other@example.com") {
			t.Fatalf("exit code = %d, requests = %v, stderr = %q", code, *got, stderr)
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

const consoleLogsRoute = "POST /v1/logs/database/teams/TEAM123/containers/iCloud.com.example.app/environments/PRODUCTION/logs2"

func consoleLogEntry(id, at string) string {
	return `{"database":"PUBLIC","executionTimeMs":"12","interfaceType":"WEB","operationType":"RecordQuery","overallStatus":"SUCCESS","platform":"Other","requestId":"` + id + `","time":"` + at + `","userId":"_u","zone":"_defaultZone"}`
}

type timeoutTag struct{}

func TestCloudKitLogsPaginateMovesTheWindowBack(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	pages := []string{
		`{"logs":[` + consoleLogEntry("r1", "2026-12-05T15:56:11.812Z") + `,` + consoleLogEntry("r2", "2026-12-05T15:53:14.807Z") + `],"totalCount":2}`,
		`{"logs":[` + consoleLogEntry("r2", "2026-12-05T15:53:14.807Z") + `,` + consoleLogEntry("r3", "2026-12-05T15:50:00.000Z") + `],"totalCount":2}`,
		`{"logs":[` + consoleLogEntry("r4", "2026-12-05T15:40:00.000Z") + `],"totalCount":1}`,
	}
	transport, got := consoleFake(t, map[string][]string{consoleLogsRoute: pages}, nil)
	var timeouts []any
	tagging := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		timeouts = append(timeouts, req.Context().Value(timeoutTag{}))
		return transport.RoundTrip(req)
	})
	d, stdout, stderr := newTestDeps(t, nil)
	d.HTTPTransport = func() http.RoundTripper { return tagging }
	calls := 0
	d.Timeout = func(ctx context.Context) (context.Context, context.CancelFunc) {
		calls++
		return context.WithCancel(context.WithValue(ctx, timeoutTag{}, calls))
	}
	code := rootcmd.RunWithDeps([]string{
		"cloudkit", "logs", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID,
		"--environment", "production", "--start", "2026-12-05T15:00:00Z", "--end", "2026-12-05T16:00:00Z", "--limit", "2", "--paginate", "--output", "json",
	}, "1.2.3", d)
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	var out struct {
		Logs []struct {
			RequestID string `json:"requestId"`
		} `json:"logs"`
		TotalCount int  `json:"totalCount"`
		Truncated  bool `json:"truncated"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("stdout = %q: %v", stdout, err)
	}
	var ids []string
	for _, l := range out.Logs {
		ids = append(ids, l.RequestID)
	}
	if !slices.Equal(ids, []string{"r1", "r2", "r3", "r4"}) || out.TotalCount != 4 || out.Truncated {
		t.Fatalf("logs = %v (total %d, truncated %v), want r1..r4 once each, complete", ids, out.TotalCount, out.Truncated)
	}
	wantEnds := []string{"2026-12-05T16:00:00.000Z", "2026-12-05T15:53:14.808Z", "2026-12-05T15:50:00.001Z"}
	for i, req := range *got {
		want := `{"earliestTime":"2026-12-05T15:00:00.000Z","latestTime":"` + wantEnds[i] + `"}`
		if !strings.Contains(req.query, "limit=2") || req.body != want {
			t.Fatalf("request %d = %+v, want limit=2 and body %s", i, req, want)
		}
	}
	if len(timeouts) != 3 || timeouts[0] == timeouts[1] || timeouts[1] == timeouts[2] {
		t.Fatalf("request timeouts = %v, want a fresh timeout per page", timeouts)
	}
}

func TestCloudKitLogsKeepsEntriesThatDifferOnlyOutsideTheKeyFields(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	notes := strings.Replace(consoleLogEntry("r2", "2026-12-05T15:53:14.807Z"), "_defaultZone", "Notes", 1)
	pages := []string{
		`{"logs":[` + consoleLogEntry("r1", "2026-12-05T15:56:11.812Z") + `,` + consoleLogEntry("r2", "2026-12-05T15:53:14.807Z") + `,` + notes + `],"totalCount":3}`,
		`{"logs":[` + notes + `,` + consoleLogEntry("r3", "2026-12-05T15:50:00.000Z") + `],"totalCount":2}`,
	}
	transport, _ := consoleFake(t, map[string][]string{consoleLogsRoute: pages}, nil)
	stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "logs", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID,
		"--environment", "production", "--start", "2026-12-05T15:00:00Z", "--end", "2026-12-05T16:00:00Z", "--limit", "3", "--paginate", "--output", "json")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	var out struct {
		Logs []struct {
			RequestID string `json:"requestId"`
			Zone      string `json:"zone"`
		} `json:"logs"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout = %q: %v", stdout, err)
	}
	var got []string
	for _, l := range out.Logs {
		got = append(got, l.RequestID+"/"+l.Zone)
	}
	want := []string{"r1/_defaultZone", "r2/_defaultZone", "r2/Notes", "r3/_defaultZone"}
	if !slices.Equal(got, want) {
		t.Fatalf("logs = %v, want %v", got, want)
	}
}

func TestCloudKitLogsReportsTruncationAndSendsFilters(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	page := `{"logs":[` + consoleLogEntry("r1", "2026-12-05T15:56:11.812Z") + `,` + consoleLogEntry("r2", "2026-12-05T15:53:14.807Z") + `],"totalCount":2}`
	base := []string{
		"cloudkit", "logs", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID,
		"--environment", "production", "--start", "2026-12-05T15:00:00Z", "--end", "2026-12-05T16:00:00Z", "--limit", "2",
		"--operation", "recordquery,RecordModify", "--status", "user_error", "--error", "not_found", "--platform", "iphone", "--database", "private", "--zone", "Notes", "--user", "_u1,_u2", "--request-id", "r9",
	}

	transport, got := consoleFake(t, map[string][]string{consoleLogsRoute: {page}}, nil)
	stdout, stderr, code := runCloudKit(t, transport, "", append(base, "--output", "json")...)
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	wantBody := `{"earliestTime":"2026-12-05T15:00:00.000Z","latestTime":"2026-12-05T16:00:00.000Z","query":{"operationType":["RecordQuery","RecordModify"],"overallStatus":["USER_ERROR"],"error":["NOT_FOUND"],"platform":["iPhone"],"database":"PRIVATE","zone":"Notes","userIds":["_u1","_u2"],"requestIds":["r9"]}}`
	if len(*got) != 1 || (*got)[0].body != wantBody {
		t.Fatalf("requests = %+v, want one with body %s", *got, wantBody)
	}
	var out struct {
		Logs       []json.RawMessage `json:"logs"`
		TotalCount int               `json:"totalCount"`
		Truncated  bool              `json:"truncated"`
		NextStart  string            `json:"nextStart"`
		NextEnd    string            `json:"nextEnd"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout = %q: %v", stdout, err)
	}
	if len(out.Logs) != 2 || out.TotalCount != 2 || !out.Truncated || out.NextStart != "2026-12-05T15:00:00.000Z" || out.NextEnd != "2026-12-05T15:53:14.808Z" {
		t.Fatalf("output = %+v, want 2 logs, truncated, nextStart 2026-12-05T15:00:00.000Z, nextEnd 2026-12-05T15:53:14.808Z", out)
	}

	transport, _ = consoleFake(t, map[string][]string{consoleLogsRoute: {page}}, nil)
	_, stderr, code = runCloudKit(t, transport, "", append(base, "--output", "table")...)
	if code != rootcmd.ExitSuccess || !strings.Contains(stderr, "--start 2026-12-05T15:00:00.000Z --end 2026-12-05T15:53:14.808Z for") {
		t.Fatalf("exit code = %d, stderr = %q, want a note naming the next window", code, stderr)
	}
}

// The next page must keep the start that --since stood for in this run.
func TestCloudKitLogsNextPageKeepsTheStartOfSince(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	page := `{"logs":[` + consoleLogEntry("r1", "2026-12-05T15:30:00.000Z") + `],"totalCount":1}`
	transport, _ := consoleFake(t, map[string][]string{consoleLogsRoute: {page}}, nil)
	_, stderr, code := runCloudKit(t, transport, "", "cloudkit", "logs", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID,
		"--environment", "production", "--since", "1h", "--end", "2026-12-05T16:00:00Z", "--limit", "1", "--output", "table")
	if code != rootcmd.ExitSuccess || !strings.Contains(stderr, "--start 2026-12-05T15:00:00.000Z --end 2026-12-05T15:30:00.001Z instead of --since") {
		t.Fatalf("exit code = %d, stderr = %q, want a note that keeps the start of the window", code, stderr)
	}
}

func TestCloudKitLogsPaginateWithLimitOneReadsEveryPage(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	newest, middle, oldest := consoleLogEntry("r3", "2026-12-05T15:52:00.000Z"), consoleLogEntry("r2", "2026-12-05T15:51:00.000Z"), consoleLogEntry("r1", "2026-12-05T15:50:00.000Z")
	transport, got := consoleFake(t, map[string][]string{consoleLogsRoute: {
		`{"logs":[` + newest + `,` + middle + `],"totalCount":3}`,
		`{"logs":[` + middle + `,` + oldest + `],"totalCount":2}`,
		`{"logs":[` + oldest + `],"totalCount":1}`,
	}}, nil)
	stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "logs", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID,
		"--environment", "production", "--start", "2026-12-05T15:00:00Z", "--end", "2026-12-05T16:00:00Z", "--limit", "1", "--paginate", "--output", "json")
	if code != rootcmd.ExitSuccess || !strings.Contains(stdout, `"totalCount":3`) || len(*got) != 3 {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %q, requests = %d, want three entries from three pages", code, stdout, stderr, len(*got))
	}
	for _, request := range *got {
		if request.query != "limit=2" {
			t.Fatalf("query = %q, want limit=2", request.query)
		}
	}
}

func TestCloudKitLogsPaginateFailsWhenAPageCannotAdvance(t *testing.T) {
	for _, at := range []string{"2026-12-05T15:50:00Z", "2026-12-05T15:00:00Z"} { // inside the window and at its start
		t.Run(at, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			page := `{"logs":[` + consoleLogEntry("r1", at) + `,` + consoleLogEntry("r2", at) + `],"totalCount":2}`
			transport, got := consoleFake(t, map[string][]string{consoleLogsRoute: {page}}, nil)
			stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "logs", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID,
				"--environment", "production", "--start", "2026-12-05T15:00:00Z", "--end", "2026-12-05T16:00:00Z", "--limit", "2", "--paginate", "--output", "json")
			if code == rootcmd.ExitSuccess || stdout != "" || !strings.Contains(stderr, "more than 2 log entries share "+at) {
				t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want an error instead of a partial result", code, stdout, stderr)
			}
			if len(*got) != 2 {
				t.Fatalf("requests = %d, want 2", len(*got))
			}
		})
	}
}

// --end cannot move past entries that share the window's only millisecond, also
// when --end is more precise than the window that is sent.
func TestCloudKitLogsAdviceWhenNoPageCanFollow(t *testing.T) {
	const at = "2026-12-05T15:00:00.000Z"
	for _, tc := range []struct {
		limit, count int
		end, want    string
	}{
		{limit: 1, count: 1, end: "2026-12-05T15:00:00.0015Z", want: "larger --limit"},
		{limit: 1000, count: 1000, end: "2026-12-05T15:00:00.001Z", want: "narrow the logs with filters"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			entries := make([]string, tc.count)
			for i := range entries {
				entries[i] = consoleLogEntry(fmt.Sprintf("r%d", i), at)
			}
			transport, _ := consoleFake(t, map[string][]string{consoleLogsRoute: {`{"logs":[` + strings.Join(entries, ",") + `]}`}}, nil)
			_, stderr, code := runCloudKit(t, transport, "", "cloudkit", "logs", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID,
				"--environment", "production", "--start", at, "--end", tc.end, "--limit", fmt.Sprint(tc.limit), "--output", "table")
			if code != rootcmd.ExitSuccess || !strings.Contains(stderr, tc.want) || strings.Contains(stderr, "--end") {
				t.Fatalf("exit code = %d, stderr = %q, want %q and no --end", code, stderr, tc.want)
			}
		})
	}
}

func TestCloudKitTelemetryTableListsEverySeriesPoint(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	// A TOTAL_ERRORS response captured from a development container.
	body := `{"charts":[{"type":"timeSeriesChart","endTime":"2026-12-05T17:22:30.333Z","scale":1,"series":[{"data":[{"time":"2026-12-05T15:00:00Z","value":9},{"time":"2026-12-05T16:00:00Z","value":0}],"description":"","name":"OTHER"},{"data":[{"time":"2026-12-05T15:00:00Z","value":12},{"time":"2026-12-05T16:00:00Z","value":1}],"description":"","name":"BAD_REQUEST"}],"startTime":"2026-12-04T17:22:30.333Z","style":"STACKED_BAR","timeGrain":"PT1H","title":"Errors","valueFormat":"NUMBER"}]}`
	route := "POST /v1/chart/telemetry/database/operation/teams/TEAM123/containers/iCloud.com.example.app/environments/DEVELOPMENT"
	transport, _ := consoleFake(t, map[string][]string{route: {body}}, nil)
	stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "telemetry", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID,
		"--environment", "development", "--metric", "errors", "--output", "markdown")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	table := strings.Join(strings.Fields(stdout), " ")
	for _, want := range []string{
		"| 2026-12-05T15:00:00Z | Errors | OTHER | 9 | NUMBER |",
		"| 2026-12-05T16:00:00Z | Errors | OTHER | 0 | NUMBER |",
		"| 2026-12-05T15:00:00Z | Errors | BAD_REQUEST | 12 | NUMBER |",
		"| 2026-12-05T16:00:00Z | Errors | BAD_REQUEST | 1 | NUMBER |",
	} {
		if !strings.Contains(table, want) {
			t.Fatalf("stdout = %q, want row %q", stdout, want)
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
		{"history needs an environment", []string{"schema", "history", "--container", "C"}, "--environment is required"},
		{"unknown environment", []string{"admin", "roles", "--container", "C", "--environment", "staging"}, "--environment must be development or production"},
		{"unknown metric", []string{"telemetry", "--container", "C", "--environment", "production", "--metric", "cpu"}, "--metric must be one of:"},
		{"fixed granularity takes no window", []string{"telemetry", "--container", "C", "--environment", "production", "--granularity", "week", "--since", "2h"}, "--granularity week returns Apple's fixed window"},
		{"since and start conflict", []string{"logs", "--container", "C", "--environment", "production", "--since", "1h", "--start", "2026-12-05T00:00:00Z"}, "--since and --start are mutually exclusive"},
		{"logs limit bound", []string{"logs", "--container", "C", "--environment", "production", "--limit", "1001"}, "--limit must be between 1 and 1000"},
		{"unknown log operation", []string{"logs", "--container", "C", "--environment", "production", "--operation", "RecordQuery,RecordScan"}, "--operation must be one of:"},
		{"unknown log database", []string{"logs", "--container", "C", "--environment", "production", "--database", "cloud"}, "--database must be one of: public, private, shared"},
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

func TestCloudKitConsoleWorksWithoutAppStoreConnect(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	route := "GET " + consoleContainerPath + "/teamMembers"
	transport, got := consoleFake(t,
		map[string][]string{route: {`{"members":[]}`}, "GET /olympus/v1/session": {`{"errors":[{"status":"401"}]}`}},
		map[string]int{"GET /olympus/v1/session": http.StatusUnauthorized})
	_, stderr, code := runCloudKit(t, transport, "", "cloudkit", "admin", "team-members", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID)
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if lines := requestLines(*got); !slices.Equal(lines, []string{route}) {
		t.Fatalf("requests = %q, want only %q", lines, route)
	}
}

func TestCloudKitConsoleStatus(t *testing.T) {
	teams := `{"teams":[{"teamId":"TEAM123","teamName":"Example"}]}`

	t.Run("lists the teams of the cached web session", func(t *testing.T) {
		isolateCloudKitEnv(t)
		dir := seedConsoleSession(t)
		transport, _ := consoleFake(t, map[string][]string{"GET /users/current/teams": {teams}}, nil)
		stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "console", "status", "--output", "json")
		if code != rootcmd.ExitSuccess {
			t.Fatalf("exit code = %d, stderr = %q", code, stderr)
		}
		want := `{"appleId":"` + consoleTestAppleID + `","authenticated":true,"source":"cache","teams":[{"teamId":"TEAM123","teamName":"Example"}]}`
		if strings.TrimSpace(stdout) != want {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
		assertNoConsoleStore(t, dir)
	})

	t.Run("an expired session prints expired and exits 3", func(t *testing.T) {
		isolateCloudKitEnv(t)
		seedConsoleSession(t)
		transport, _ := consoleFake(t,
			map[string][]string{"GET /users/current/setup": {`{"code":421,"message":"user-authentication-required"}`}},
			map[string]int{"GET /users/current/setup": 421})
		stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "console", "status", "--output", "json")
		if code != rootcmd.ExitAuth {
			t.Fatalf("exit code = %d, want %d; stderr = %q", code, rootcmd.ExitAuth, stderr)
		}
		want := `{"appleId":"` + consoleTestAppleID + `","authenticated":false,"expired":true}`
		if strings.TrimSpace(stdout) != want || !strings.Contains(stderr, "asc cloudkit console login") {
			t.Fatalf("stdout = %q, stderr = %q", stdout, stderr)
		}
	})

	t.Run("a session renewed during teams fetch reports the renewed source", func(t *testing.T) {
		isolateCloudKitEnv(t)
		seedConsoleSession(t)
		fake, got := consoleFake(t, map[string][]string{"GET /users/current/teams": {teams}}, nil)
		var teamFetches int
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method+" "+req.URL.Path == "GET /users/current/teams" {
				teamFetches++
				if teamFetches == 1 {
					return cloudKitJSONResponse(421, `{"code":421,"message":"user-authentication-required"}`), nil
				}
			}
			return fake.RoundTrip(req)
		})
		sources := []string{"cache", "fresh"}
		var resolves int
		t.Cleanup(webcli.SetResolveWebSession(func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
			source := sources[min(resolves, len(sources)-1)]
			resolves++
			jar, _ := cookiejar.New(nil)
			jar.SetCookies(&url.URL{Scheme: "https", Host: "idmsa.apple.com", Path: "/"}, []*http.Cookie{{Name: "myacinfo", Value: consoleTestCookie, Domain: "apple.com", Path: "/"}})
			return &webcore.AuthSession{Client: &http.Client{Jar: jar, Transport: transport}, UserEmail: consoleTestAppleID}, source, nil
		}))
		stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "console", "status", "--output", "table")
		if code != rootcmd.ExitSuccess {
			t.Fatalf("exit code = %d, stderr = %q", code, stderr)
		}
		if !strings.Contains(stdout, "authenticated (fresh)") || strings.Contains(stdout, "authenticated (cache)") || !strings.Contains(stdout, "TEAM123") || resolves != 2 || teamFetches != 2 {
			t.Fatalf("stdout = %q, want the TEAM123 row with status authenticated (fresh); resolves = %d, team fetches = %d, requests = %q", stdout, resolves, teamFetches, requestLines(*got))
		}
	})

	t.Run("a session rejected during teams fetch prints expired and exits 3", func(t *testing.T) {
		isolateCloudKitEnv(t)
		seedConsoleSession(t)
		transport, _ := consoleFake(t,
			map[string][]string{"GET /users/current/teams": {`{"code":421,"message":"user-authentication-required"}`}},
			map[string]int{"GET /users/current/teams": 421})
		stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "console", "status", "--output", "json")
		if code != rootcmd.ExitAuth {
			t.Fatalf("exit code = %d, want %d; stderr = %q", code, rootcmd.ExitAuth, stderr)
		}
		want := `{"appleId":"` + consoleTestAppleID + `","authenticated":false,"expired":true}`
		if strings.TrimSpace(stdout) != want || !strings.Contains(stderr, "asc cloudkit console login") {
			t.Fatalf("stdout = %q, stderr = %q", stdout, stderr)
		}
	})
}

func TestCloudKitConsoleSchemaHistoryCurrentColumn(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	body := `{"developmentSchemaUuid":"shared-uuid","productionSchemaUuid":"shared-uuid","schemas":[` +
		`{"schema":{"uuid":"shared-uuid","createdAt":"2026-01-01T00:00:00Z","recordTypes":[{}]},"recordTypeOperations":[{}]},` +
		`{"schema":{"uuid":"","createdAt":"2026-01-02T00:00:00Z","recordTypes":[]},"recordTypeOperations":[]}` +
		`]}`
	transport, _ := consoleFake(t, map[string][]string{
		"GET /users/current/teams": {cloudKitOneTeamBody},
		"GET " + consoleContainerPath + "/environments/PRODUCTION/schema/history": {body},
	}, nil)
	stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "schema", "history", "--container", "iCloud.com.example.app", "--environment", "production", "--output", "table")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "development, production") {
		t.Fatalf("table output = %q, want both environments for shared UUID", stdout)
	}

	emptyBody := `{"developmentSchemaUuid":"","productionSchemaUuid":"","schemas":[{"schema":{"uuid":"","createdAt":"2026-01-02T00:00:00Z","recordTypes":[]},"recordTypeOperations":[]}]}`
	transport, _ = consoleFake(t, map[string][]string{
		"GET /users/current/teams": {cloudKitOneTeamBody},
		"GET " + consoleContainerPath + "/environments/PRODUCTION/schema/history": {emptyBody},
	}, nil)
	stdout, stderr, code = runCloudKit(t, transport, "", "cloudkit", "schema", "history", "--container", "iCloud.com.example.app", "--environment", "production", "--output", "table")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if strings.Contains(stdout, "development") || strings.Contains(stdout, "production") {
		t.Fatalf("table output = %q, want empty Current column for empty schema UUID", stdout)
	}
}

func TestCloudKitConsoleLoginSignsInLikeWebAuthLogin(t *testing.T) {
	isolateCloudKitEnv(t)
	dir := seedConsoleSession(t)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv(webPasswordEnvNameForTest(), "app-password")
	transport, got := consoleFake(t, map[string][]string{"GET /users/current/teams": {`{"teams":[]}`}}, nil)
	var signIns int
	t.Cleanup(webcli.SetWebLogin(func(ctx context.Context, creds webcore.LoginCredentials) (*webcore.AuthSession, error) {
		signIns++
		if !webcore.ChecksCloudKitConsoleSession(ctx) || creds.Username != consoleTestAppleID {
			t.Fatalf("sign-in for %q, Console check %v", creds.Username, webcore.ChecksCloudKitConsoleSession(ctx))
		}
		jar, _ := cookiejar.New(nil)
		jar.SetCookies(&url.URL{Scheme: "https", Host: "idmsa.apple.com", Path: "/"}, []*http.Cookie{{Name: "myacinfo", Value: consoleTestCookie, Domain: "apple.com", Path: "/"}})
		return &webcore.AuthSession{Client: &http.Client{Jar: jar, Transport: transport}, UserEmail: consoleTestAppleID}, nil
	}))
	stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "console", "login", "--apple-id", consoleTestAppleID, "--no-prompt", "--two-factor-code-command", "false", "--output", "json")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if signIns != 1 || !strings.Contains(stdout, `"authenticated":true,"source":"fresh"`) || len(*got) != 1 {
		t.Fatalf("sign-ins = %d, requests = %q, stdout = %q", signIns, requestLines(*got), stdout)
	}
	sum := sha256.Sum256([]byte(consoleTestAppleID))
	if _, err := os.Stat(filepath.Join(dir, "session-"+hex.EncodeToString(sum[:])+".json")); err != nil {
		t.Fatalf("web session not saved: %v", err)
	}
	assertNoConsoleStore(t, dir)
	if strings.Contains(stdout+stderr, consoleTestCookie) {
		t.Fatal("output leaked the session cookie")
	}
}

func assertNoConsoleStore(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "cloudkit-console-") {
			t.Fatalf("cache dir holds %s, want only the web session", entry.Name())
		}
	}
}
