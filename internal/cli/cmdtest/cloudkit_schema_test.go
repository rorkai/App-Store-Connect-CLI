package cmdtest

import (
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// Bodies below are Apple's, captured from api.icloud.apple.com: the .ckdb
// text of schema/export, and the JSON of schema/validate and of a 400.
const (
	cloudKitSchemaPrefix    = "/v1/database/teams/TEAM123/containers/iCloud.com.example.app/environments/"
	cloudKitProductionCKDB  = "DEFINE SCHEMA\n\n    RECORD TYPE Users (\n        \"___recordID\"   REFERENCE,\n        roles           LIST<INT64>,\n        GRANT WRITE TO \"_creator\",\n        GRANT READ TO \"_world\"\n    );\n"
	cloudKitDevelopmentCKDB = cloudKitProductionCKDB + "\n    RECORD TYPE Note (\n        title           STRING QUERYABLE,\n        GRANT READ TO \"_world\"\n    );\n"
	cloudKitCleanCKDB       = "DEFINE SCHEMA\n    RECORD TYPE Note (\n        \"___recordID\" REFERENCE QUERYABLE,\n        title STRING\n    );\n"
	cloudKitValidBody       = `{"errorMessage":"","isValid":true}`
	cloudKitInvalidBody     = `{"errorMessage":"Encountered \" <IDENTIFIER> \"NOTATYPE \"\" at line 2, column 27.\nWas expecting: ...","isValid":false}`
	cloudKitImportParseBody = `{"code":400,"message":"bad-request","reason":"Encountered \" <IDENTIFIER> \"NOTATYPE \"\" at line 2, column 27.","requestUuid":"5b1f6f43-6a4b-4f43-9d1b-0c1f9a3c7a11"}`
)

type cloudKitSchemaRequest struct {
	method string
	path   string
	file   string
}

// cloudKitSchemaFake answers like Apple's schema endpoints and records each
// request with the multipart "file" field it carried.
func cloudKitSchemaFake(t *testing.T, got *[]cloudKitSchemaRequest, respond func(req cloudKitSchemaRequest) *http.Response) http.RoundTripper {
	t.Helper()
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.icloud.apple.com" || req.Header.Get("X-Apple-CloudKit-Management-Token") != "ck-mgmt-secret" {
			t.Fatalf("request to %s with token %q", req.URL, req.Header.Get("X-Apple-CloudKit-Management-Token"))
		}
		r := cloudKitSchemaRequest{method: req.Method, path: req.URL.Path}
		if mediaType, params, err := mime.ParseMediaType(req.Header.Get("Content-Type")); err == nil && mediaType == "multipart/form-data" {
			form, err := multipart.NewReader(req.Body, params["boundary"]).ReadForm(1 << 20)
			if err != nil {
				t.Fatalf("read multipart body: %v", err)
			}
			files := form.File["file"]
			if len(files) != 1 || len(form.Value) != 0 {
				t.Fatalf("multipart form = %v values, %d file parts, want one \"file\" part", form.Value, len(files))
			}
			f, err := files[0].Open()
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(f)
			r.file = string(data)
		}
		*got = append(*got, r)
		if req.URL.Path == "/users/current/teams" {
			return cloudKitJSONResponse(http.StatusOK, cloudKitOneTeamBody), nil
		}
		return respond(r), nil
	})
}

func cloudKitSchemaApple(req cloudKitSchemaRequest) *http.Response {
	switch {
	case strings.HasSuffix(req.path, "/DEVELOPMENT/schema/export"):
		return cloudKitTextResponse(cloudKitDevelopmentCKDB)
	case strings.HasSuffix(req.path, "/PRODUCTION/schema/export"):
		return cloudKitTextResponse(cloudKitProductionCKDB)
	case strings.HasSuffix(req.path, "/schema/validate"):
		if strings.Contains(req.file, "NOTATYPE") {
			return cloudKitJSONResponse(http.StatusOK, cloudKitInvalidBody)
		}
		return cloudKitJSONResponse(http.StatusOK, cloudKitValidBody)
	case strings.HasSuffix(req.path, "/schema") && strings.Contains(req.file, "BADIMPORT"):
		return cloudKitJSONResponse(http.StatusBadRequest, cloudKitImportParseBody)
	}
	return &http.Response{StatusCode: http.StatusAccepted, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}
}

func cloudKitTextResponse(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/plain"}}, Body: io.NopCloser(strings.NewReader(body))}
}

// cloudKitSupersetCKDB adds QUERYABLE record IDs to the development schema,
// so importing it removes nothing and has no lint warnings.
var cloudKitSupersetCKDB = strings.Replace(
	strings.Replace(cloudKitDevelopmentCKDB, "\"___recordID\"   REFERENCE,", "\"___recordID\"   REFERENCE QUERYABLE,", 1),
	"        title           STRING QUERYABLE,", "        \"___recordID\" REFERENCE QUERYABLE,\n        title           STRING QUERYABLE,", 1)

func writeCloudKitSchema(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "schema.ckdb")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCloudKitSchemaRequestWiring(t *testing.T) {
	good := writeCloudKitSchema(t, cloudKitCleanCKDB)
	superset := writeCloudKitSchema(t, cloudKitSupersetCKDB)
	importRequests := []cloudKitSchemaRequest{
		{method: http.MethodPost, path: cloudKitSchemaPrefix + "DEVELOPMENT/schema/validate", file: cloudKitSupersetCKDB},
		{method: http.MethodGet, path: cloudKitSchemaPrefix + "DEVELOPMENT/schema/export"},
	}
	target := []string{"--team-id", "TEAM123", "--container", "iCloud.com.example.app"}
	for _, tc := range []struct {
		name       string
		args       []string
		want       []cloudKitSchemaRequest
		wantStdout string
	}{
		{
			name:       "export writes Apple's text to stdout",
			args:       []string{"cloudkit", "schema", "export", "--environment", "production"},
			want:       []cloudKitSchemaRequest{{method: http.MethodGet, path: cloudKitSchemaPrefix + "PRODUCTION/schema/export"}},
			wantStdout: cloudKitProductionCKDB,
		},
		{
			name:       "validate posts the file to development",
			args:       []string{"cloudkit", "schema", "validate", "--file", good, "--output", "json"},
			want:       []cloudKitSchemaRequest{{method: http.MethodPost, path: cloudKitSchemaPrefix + "DEVELOPMENT/schema/validate", file: cloudKitCleanCKDB}},
			wantStdout: `{"container":"iCloud.com.example.app","environment":"development","file":"` + good + `","valid":true,"warnings":[]}`,
		},
		{
			name:       "import dry run validates and compares without importing",
			args:       []string{"cloudkit", "schema", "import", "--file", superset, "--dry-run", "--output", "json"},
			want:       importRequests,
			wantStdout: `{"container":"iCloud.com.example.app","environment":"development","file":"` + superset + `","dryRun":true,"imported":false,"removed":[],"warnings":[]}`,
		},
		{
			name:       "import puts the file into development",
			args:       []string{"cloudkit", "schema", "import", "--file", superset, "--output", "json"},
			want:       append(slices.Clone(importRequests), cloudKitSchemaRequest{method: http.MethodPut, path: cloudKitSchemaPrefix + "DEVELOPMENT/schema", file: cloudKitSupersetCKDB}),
			wantStdout: `{"container":"iCloud.com.example.app","environment":"development","file":"` + superset + `","imported":true,"removed":[],"warnings":[]}`,
		},
		{
			name: "reset plans from both schemas then posts to development",
			args: []string{"cloudkit", "schema", "reset", "--confirm", "--output", "json"},
			want: []cloudKitSchemaRequest{
				{method: http.MethodGet, path: cloudKitSchemaPrefix + "DEVELOPMENT/schema/export"},
				{method: http.MethodGet, path: cloudKitSchemaPrefix + "PRODUCTION/schema/export"},
				{method: http.MethodPost, path: cloudKitSchemaPrefix + "DEVELOPMENT/reset"},
			},
			wantStdout: cloudKitResetPlan(true),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			var got []cloudKitSchemaRequest
			args := slices.Concat(tc.args[:3], target, tc.args[3:])
			stdout, stderr, code := runCloudKit(t, cloudKitSchemaFake(t, &got, cloudKitSchemaApple), "", args...)
			if code != rootcmd.ExitSuccess {
				t.Fatalf("exit code = %d, stderr = %q", code, stderr)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("requests = %+v, want %+v", got, tc.want)
			}
			if strings.TrimSuffix(stdout, "\n") != strings.TrimSuffix(tc.wantStdout, "\n") {
				t.Fatalf("stdout = %q, want %q", stdout, tc.wantStdout)
			}
		})
	}
}

func TestCloudKitSchemaRejectedByApple(t *testing.T) {
	bad := writeCloudKitSchema(t, "DEFINE SCHEMA\n  RECORD TYPE Users ( a NOTATYPE );\n")
	putFails := writeCloudKitSchema(t, cloudKitSupersetCKDB+"// BADIMPORT\n")
	for _, tc := range []struct {
		name     string
		args     []string
		wantExit int
		wantErr  string
	}{
		{name: "validate", args: []string{"validate", "--file", bad}, wantExit: rootcmd.ExitError, wantErr: "cloudkit schema validate: Apple rejected " + bad + `: Encountered " <IDENTIFIER> "NOTATYPE "" at line 2, column 27.`},
		{name: "import dry run", args: []string{"import", "--dry-run", "--file", bad}, wantExit: rootcmd.ExitError, wantErr: "cloudkit schema import: Apple rejected " + bad},
		{name: "import validates first", args: []string{"import", "--file", bad}, wantExit: rootcmd.ExitError, wantErr: "cloudkit schema import: Apple rejected " + bad},
		{name: "import refused by Apple", args: []string{"import", "--file", putFails}, wantExit: rootcmd.ExitHTTPBadRequest, wantErr: `CloudKit API HTTP 400: bad-request: Encountered " <IDENTIFIER> "NOTATYPE "" at line 2, column 27.`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			var got []cloudKitSchemaRequest
			args := slices.Concat([]string{"cloudkit", "schema"}, tc.args, []string{"--team-id", "TEAM123", "--container", "iCloud.com.example.app"})
			stdout, stderr, code := runCloudKit(t, cloudKitSchemaFake(t, &got, cloudKitSchemaApple), "", args...)
			if code != tc.wantExit || stdout != "" || !strings.Contains(stderr, tc.wantErr) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d, no stdout and %q", code, stdout, stderr, tc.wantExit, tc.wantErr)
			}
		})
	}
}

func TestCloudKitSchemaUsageErrorsBeforeRequests(t *testing.T) {
	good := writeCloudKitSchema(t, cloudKitDevelopmentCKDB)
	existing := writeCloudKitSchema(t, "keep me")
	target := []string{"--team-id", "TEAM123", "--container", "iCloud.com.example.app"}
	for _, tc := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "export without environment", args: []string{"export"}, wantErr: "--environment is required"},
		{name: "export lowercase only", args: []string{"export", "--environment", "staging"}, wantErr: "--environment must be development or production"},
		{name: "export output without out", args: []string{"export", "--environment", "development", "--output", "json"}, wantErr: "--output and --pretty require --out"},
		{name: "export refuses an existing file", args: []string{"export", "--environment", "development", "--out", existing}, wantErr: "already exists; pass --overwrite to replace it"},
		{name: "import has no environment", args: []string{"import", "--file", good, "--environment", "production"}, wantErr: "unknown flag `--environment`"},
		{name: "validate has no environment", args: []string{"validate", "--file", good, "--environment", "production"}, wantErr: "unknown flag `--environment`"},
		{name: "validate missing file", args: []string{"validate", "--file", filepath.Join(t.TempDir(), "missing.ckdb")}, wantErr: "missing.ckdb: no such file\n"},
		{name: "diff mixes modes", args: []string{"diff", "--file", good, "--to", "production"}, wantErr: "use either --file with --environment, or --from with --to"},
		{name: "diff same environments", args: []string{"diff", "--from", "production", "--to", "production"}, wantErr: "--from and --to must be different environments"},
		{name: "diff breaking needs production", args: []string{"diff", "--file", good, "--environment", "development", "--fail-on-breaking"}, wantErr: "--fail-on-breaking requires --environment production"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			args := slices.Concat([]string{"cloudkit", "schema"}, tc.args[:1], target, tc.args[1:])
			stdout, stderr, code := runCloudKit(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
				return nil, nil
			}), "", args...)
			if code != rootcmd.ExitUsage || stdout != "" || !strings.Contains(stderr, tc.wantErr) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want usage exit and %q", code, stdout, stderr, tc.wantErr)
			}
		})
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != "keep me" {
		t.Fatalf("existing --out file = %q (%v), want it untouched", data, err)
	}
}

func TestCloudKitSchemaReadOnlyRefusesWrites(t *testing.T) {
	good := writeCloudKitSchema(t, cloudKitDevelopmentCKDB)
	for _, tc := range []struct {
		name     string
		args     []string
		wantExit int
		want     []string
	}{
		{name: "import", args: []string{"import", "--file", good}, wantExit: rootcmd.ExitReadOnly, want: []string{http.MethodPost + " " + cloudKitSchemaPrefix + "DEVELOPMENT/schema/validate", http.MethodGet + " " + cloudKitSchemaPrefix + "DEVELOPMENT/schema/export"}},
		{name: "reset", args: []string{"reset", "--confirm"}, wantExit: rootcmd.ExitReadOnly, want: []string{http.MethodGet + " " + cloudKitSchemaPrefix + "DEVELOPMENT/schema/export", http.MethodGet + " " + cloudKitSchemaPrefix + "PRODUCTION/schema/export"}},
		{name: "validate still runs", args: []string{"validate", "--file", good}, wantExit: rootcmd.ExitSuccess, want: []string{http.MethodPost + " " + cloudKitSchemaPrefix + "DEVELOPMENT/schema/validate"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			t.Setenv("ASC_READ_ONLY", "1")
			var got []cloudKitSchemaRequest
			args := slices.Concat([]string{"cloudkit", "schema"}, tc.args[:1], []string{"--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--output", "json"}, tc.args[1:])
			_, stderr, code := runCloudKit(t, cloudKitSchemaFake(t, &got, cloudKitSchemaApple), "", args...)
			var sent []string
			for _, r := range got {
				sent = append(sent, r.method+" "+r.path)
			}
			if code != tc.wantExit || !slices.Equal(sent, tc.want) {
				t.Fatalf("exit %d (stderr %q), requests %q; want exit %d and %q", code, stderr, sent, tc.wantExit, tc.want)
			}
		})
	}
}

func TestCloudKitSchemaExportOut(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
	out := writeCloudKitSchema(t, "old")
	var got []cloudKitSchemaRequest
	stdout, stderr, code := runCloudKit(t, cloudKitSchemaFake(t, &got, cloudKitSchemaApple), "",
		"cloudkit", "schema", "export", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--environment", "development", "--out", out, "--overwrite", "--output", "json")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if data, err := os.ReadFile(out); err != nil || string(data) != cloudKitDevelopmentCKDB {
		t.Fatalf("--out file = %q (%v), want the exported schema", data, err)
	}
	var receipt struct {
		Environment string `json:"environment"`
		Out         string `json:"out"`
		Bytes       int    `json:"bytes"`
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil || receipt.Environment != "development" || receipt.Out != out || receipt.Bytes != len(cloudKitDevelopmentCKDB) {
		t.Fatalf("receipt = %q (%v)", stdout, err)
	}
}

// A .ckdb or Apple's export can name a record type with terminal escape
// sequences; table output must print the diff and lint warnings without them.
func TestCloudKitSchemaDiffTableStripsTerminalControls(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
	evil := writeCloudKitSchema(t, "DEFINE SCHEMA\n\n    RECORD TYPE \"\x1b]0;PWNED\x07Evil\" (\n        \"___recordID\" REFERENCE,\n        title STRING\n    );\n")
	var got []cloudKitSchemaRequest
	stdout, stderr, code := runCloudKit(t, cloudKitSchemaFake(t, &got, cloudKitSchemaApple), "", "cloudkit", "schema", "diff", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--file", evil, "--environment", "development", "--output", "table")
	if code != rootcmd.ExitSuccess || !strings.Contains(stdout, "+    RECORD TYPE \"]0;PWNEDEvil\"") || !strings.Contains(stderr, "Warning: ]0;PWNEDEvil.___recordID:") || strings.ContainsAny(stdout+stderr, "\x1b\x07") {
		t.Fatalf("exit %d, stdout %q, stderr %q; want the diff and warning with no control characters", code, stdout, stderr)
	}
}

func TestCloudKitSchemaDiff(t *testing.T) {
	devCopy := writeCloudKitSchema(t, cloudKitDevelopmentCKDB)
	dropsRoles := writeCloudKitSchema(t, strings.Replace(cloudKitDevelopmentCKDB, "        roles           LIST<INT64>,\n", "", 1))
	target := []string{"--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--output", "json"}
	type breaking struct {
		RecordType string `json:"recordType"`
		Field      string `json:"field"`
		Kind       string `json:"kind"`
	}
	for _, tc := range []struct {
		name         string
		args         []string
		wantExit     int
		wantExports  []string
		wantAdded    []string
		wantBreaking []breaking
		wantSummary  string
		wantErr      string
	}{
		{
			name:         "development to production adds Note without breaking",
			args:         []string{"--from", "development", "--to", "production", "--fail-on-breaking"},
			wantExports:  []string{"DEVELOPMENT", "PRODUCTION"},
			wantAdded:    []string{"Note"},
			wantBreaking: []breaking{},
		},
		{
			name:         "no mode compares development with production",
			wantExports:  []string{"DEVELOPMENT", "PRODUCTION"},
			wantAdded:    []string{"Note"},
			wantSummary:  "production is missing 1 record type; 0 breaking",
			wantBreaking: []breaking{},
		},
		{
			name:         "strict fails on lint warnings",
			args:         []string{"--strict"},
			wantExit:     rootcmd.ExitError,
			wantExports:  []string{"DEVELOPMENT", "PRODUCTION"},
			wantAdded:    []string{"Note"},
			wantBreaking: []breaking{},
			wantErr:      "cloudkit schema diff: 1 lint warning(s) with --strict",
		},
		{
			name:        "identical file passes fail-on-changes",
			args:        []string{"--file", devCopy, "--environment", "development", "--fail-on-changes"},
			wantExports: []string{"DEVELOPMENT"},
		},
		{
			name:         "dropped production field fails fail-on-breaking",
			args:         []string{"--file", dropsRoles, "--environment", "production", "--fail-on-breaking"},
			wantExit:     rootcmd.ExitError,
			wantExports:  []string{"PRODUCTION"},
			wantAdded:    []string{"Note"},
			wantBreaking: []breaking{{RecordType: "Users", Field: "roles", Kind: "fieldRemoved"}},
			wantErr:      "cloudkit schema diff: " + dropsRoles + " has 1 breaking change(s) against production",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			var got []cloudKitSchemaRequest
			args := slices.Concat([]string{"cloudkit", "schema", "diff"}, target, tc.args)
			stdout, stderr, code := runCloudKit(t, cloudKitSchemaFake(t, &got, cloudKitSchemaApple), "", args...)
			if code != tc.wantExit || !strings.Contains(stderr, tc.wantErr) {
				t.Fatalf("exit %d, stderr %q; want exit %d and %q", code, stderr, tc.wantExit, tc.wantErr)
			}
			var exports []string
			for _, r := range got {
				exports = append(exports, strings.TrimSuffix(strings.TrimPrefix(r.path, cloudKitSchemaPrefix), "/schema/export"))
			}
			if !slices.Equal(exports, tc.wantExports) {
				t.Fatalf("exports = %q, want %q", exports, tc.wantExports)
			}
			var result struct {
				Summary          string     `json:"summary"`
				HasChanges       bool       `json:"hasChanges"`
				RecordTypesAdded []string   `json:"recordTypesAdded"`
				BreakingChanges  []breaking `json:"breakingChanges"`
			}
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("decode %q: %v", stdout, err)
			}
			if result.HasChanges != (tc.wantAdded != nil) || !slices.Equal(result.RecordTypesAdded, tc.wantAdded) || !slices.Equal(result.BreakingChanges, tc.wantBreaking) {
				t.Fatalf("result = %+v, want added %q, breaking %+v", result, tc.wantAdded, tc.wantBreaking)
			}
			if tc.wantSummary != "" && result.Summary != tc.wantSummary {
				t.Fatalf("summary = %q, want %q", result.Summary, tc.wantSummary)
			}
		})
	}
}

func cloudKitResetPlan(reset bool) string {
	return `{"container":"iCloud.com.example.app","environment":"development","deletes":"all records and zones in development",` +
		`"schemaChanges":[{"recordType":"Note","kind":"recordTypeRemoved","severity":"nonBreaking","detail":"record type only in the target schema"}],` +
		`"reset":` + map[bool]string{true: "true", false: "false"}[reset] + `}`
}

func TestCloudKitSchemaResetWithoutConfirmOnlyPrintsThePlan(t *testing.T) {
	for _, tc := range []struct {
		flag       string
		wantExit   int
		wantStderr string
	}{
		{flag: "--dry-run", wantExit: rootcmd.ExitSuccess},
		{wantExit: rootcmd.ExitUsage, wantStderr: "--confirm is required"},
	} {
		t.Run("flag "+tc.flag, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			var got []cloudKitSchemaRequest
			args := []string{"cloudkit", "schema", "reset", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--output", "json"}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			stdout, stderr, code := runCloudKit(t, cloudKitSchemaFake(t, &got, cloudKitSchemaApple), "", args...)
			if code != tc.wantExit || strings.TrimSpace(stdout) != cloudKitResetPlan(false) || !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want the plan and exit %d", code, stdout, stderr, tc.wantExit)
			}
			for _, r := range got {
				if r.method != http.MethodGet {
					t.Fatalf("sent %s %s without --confirm", r.method, r.path)
				}
			}
		})
	}
}

func TestCloudKitSchemaValidateStrict(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
	file := writeCloudKitSchema(t, cloudKitDevelopmentCKDB)
	var got []cloudKitSchemaRequest
	_, stderr, code := runCloudKit(t, cloudKitSchemaFake(t, &got, cloudKitSchemaApple), "",
		"cloudkit", "schema", "validate", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--file", file, "--strict", "--output", "table")
	if code != rootcmd.ExitError || !strings.Contains(stderr, "Warning: Note.___recordID: queries without a filter fail") || !strings.Contains(stderr, "cloudkit schema validate: 1 lint warning(s) with --strict") || strings.Contains(stderr, "Users.___recordID") {
		t.Fatalf("exit %d, stderr %q; want the Note warning only (system Users type skipped) and a strict failure", code, stderr)
	}
}

func TestCloudKitSchemaImportRefusesDeletions(t *testing.T) {
	// The production schema lacks the Note record type development has.
	file := filepath.Join(t.TempDir(), "Release Schema.ckdb")
	if err := os.Rename(writeCloudKitSchema(t, cloudKitProductionCKDB), file); err != nil {
		t.Fatal(err)
	}
	quotedFile, ok := shared.ShellQuote(file)
	if !ok {
		quotedFile = "FILE"
	}
	removed := `"removed":[{"recordType":"Note","kind":"recordTypeRemoved","severity":"nonBreaking","detail":"record type only in the target schema"}]`
	for _, tc := range []struct {
		name       string
		args       []string
		wantExit   int
		wantPuts   int
		wantStdout string
		wantErr    string
	}{
		{
			name:       "refused without allow-deletions",
			wantExit:   rootcmd.ExitUsage,
			wantStdout: `"imported":false,` + removed,
			wantErr:    "would remove 1 record type(s), field(s) or index(es) development has; add them to the file (see asc cloudkit schema diff --team-id TEAM123 --container iCloud.com.example.app --file " + quotedFile + " --environment development), or pass --allow-deletions --confirm",
		},
		{
			name:       "refused with only confirm",
			args:       []string{"--confirm"},
			wantExit:   rootcmd.ExitUsage,
			wantStdout: `"imported":false,` + removed,
			wantErr:    "or pass --allow-deletions --confirm",
		},
		{
			name:       "allow-deletions without confirm prints the plan",
			args:       []string{"--allow-deletions"},
			wantExit:   rootcmd.ExitUsage,
			wantStdout: `"imported":false,` + removed,
			wantErr:    "--confirm is required to drop the 1 record type(s), field(s) or index(es) listed in removed and their data",
		},
		{
			name:       "dry run with allow-deletions only plans",
			args:       []string{"--allow-deletions", "--dry-run"},
			wantStdout: `"dryRun":true,"imported":false,` + removed,
		},
		{
			name:       "imported with allow-deletions and confirm",
			args:       []string{"--allow-deletions", "--confirm"},
			wantPuts:   1,
			wantStdout: `"imported":true,` + removed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			var got []cloudKitSchemaRequest
			args := slices.Concat([]string{"cloudkit", "schema", "import", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--file", file, "--output", "json"}, tc.args)
			stdout, stderr, code := runCloudKit(t, cloudKitSchemaFake(t, &got, cloudKitSchemaApple), "", args...)
			puts := 0
			for _, r := range got {
				if r.method == http.MethodPut {
					puts++
				}
			}
			if code != tc.wantExit || puts != tc.wantPuts || !strings.Contains(stdout, tc.wantStdout) || !strings.Contains(stderr, tc.wantErr) {
				t.Fatalf("exit %d, %d PUT sent, stdout %q, stderr %q; want exit %d, %d PUT, %q and %q", code, puts, stdout, stderr, tc.wantExit, tc.wantPuts, tc.wantStdout, tc.wantErr)
			}
		})
	}
}
