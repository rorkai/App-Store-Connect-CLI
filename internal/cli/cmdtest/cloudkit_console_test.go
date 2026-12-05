package cmdtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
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
			wantStderr:   "CloudKit does not show development schema dev-uuid-1 in production (production schema prod-uuid-0, 1 operation(s) left)",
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
				case "api.icloud.apple.com /users/current":
					return cloudKitJSONResponse(http.StatusOK, `{}`), nil
				case "icloud.developer.apple.com /dashboard/":
					if tc.renewed {
						return cloudKitJSONResponse(http.StatusOK, "<html>dashboard</html>"), nil
					}
					resp := cloudKitJSONResponse(http.StatusFound, "")
					resp.Header.Set("Location", "https://idmsa.apple.com/IDMSWebAuth/signin")
					return resp, nil
				case "idmsa.apple.com /IDMSWebAuth/signin":
					return cloudKitJSONResponse(http.StatusOK, "<html>sign in</html>"), nil
				}
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			})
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
		{"a redirect is an unknown outcome and is not retried", []int{http.StatusFound}, 1, rootcmd.ExitError, []string{`"deployed":false`, `"deployOutcome":"unknown"`}, "asc cloudkit schema diff --container iCloud.com.example.app --from development --to production"},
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
				case "api.icloud.apple.com /users/current":
					return cloudKitJSONResponse(http.StatusOK, `{}`), nil
				case "icloud.developer.apple.com /dashboard/":
					return cloudKitJSONResponse(http.StatusOK, "<html>dashboard</html>"), nil
				}
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			})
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
			name:  "subscription types of the private database",
			args:  []string{"admin", "subscription-types", "--environment", "production", "--database", "private"},
			route: "GET " + consoleContainerPath + "/environments/PRODUCTION/databases/PRIVATE/subscriptionTypes",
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
