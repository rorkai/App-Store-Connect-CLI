package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

func isolateCloudKitEnv(t *testing.T) {
	t.Helper()
	setCmdtestHome(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "")
}

func TestCloudKitCKToolFailuresExitNonZeroWithJSONError(t *testing.T) {
	isolateCloudKitEnv(t)

	schemaFile := filepath.Join(t.TempDir(), "schema.ckdb")
	if err := os.WriteFile(schemaFile, []byte("DEFINE SCHEMA\nRECORD TYPE Note ( title STRING );\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	schemaArgs := func(command string, args ...string) []string {
		return append([]string{"cloudkit", "schema", command, "--team-id", "TEAM123", "--container", "iCloud.com.example.app"}, args...)
	}
	cktoolHint := "xcrun cktool save-token --type management"
	exportArgs := schemaArgs("export", "--environment", "development")

	// Messages captured from cktool 1.0.23001 with no saved token and with a revoked token;
	// the validation message is a string in the cktool 1.0.23001 binary.
	for _, tc := range []struct {
		name     string
		args     []string
		stdout   string
		stderr   string
		runErr   error
		wantExit int
		wantHint string
	}{
		{
			name:     "management API without token",
			args:     []string{"cloudkit", "teams", "list"},
			wantExit: rootcmd.ExitAuth,
			wantHint: "Set CLOUDKIT_MANAGEMENT_TOKEN to a CloudKit management token.",
		},
		{
			name:     "no token",
			args:     exportArgs,
			stderr:   "Error: No management token found in arguments, CLOUDKIT_MANAGEMENT_TOKEN environment variable, or built-in methods. (See: save-token)\nUsage: cktool export-schema [--token <token>] --team-id <team-id> --container-id <container-id> --environment <environment> [--output-file <output-file>]\n",
			runErr:   errors.New("exit status 1"),
			wantExit: rootcmd.ExitAuth,
			wantHint: cktoolHint,
		},
		{
			name:     "rejected token",
			args:     exportArgs,
			stderr:   "An error occurred while performing the command.\nOperation: export\nSession has expired or is invalid. A new management token may be required.\n",
			runErr:   errors.New("exit status 1"),
			wantExit: rootcmd.ExitAuth,
			wantHint: cktoolHint,
		},
		{
			name:     "schema validation failed with exit 0",
			args:     schemaArgs("validate", "--file", schemaFile),
			stdout:   "Schema validation failed without an error message.\n",
			wantExit: rootcmd.ExitError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := cloudkit.SetRunCKToolForTesting(func(_ context.Context, _ []string, _ []string, _ io.Reader, stdout io.Writer, stderr io.Writer) error {
				_, _ = io.WriteString(stdout, tc.stdout)
				_, _ = io.WriteString(stderr, tc.stderr)
				return tc.runErr
			})
			t.Cleanup(restore)

			var exitCode int
			stdout, stderr := captureOutput(t, func() {
				exitCode = rootcmd.Run(append([]string{"--error-format", "json"}, tc.args...), "1.2.3")
			})
			if exitCode != tc.wantExit {
				t.Fatalf("exit code = %d, want %d (stdout=%q stderr=%q)", exitCode, tc.wantExit, stdout, stderr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout on JSON error, got %q", stdout)
			}
			idx := strings.Index(stderr, "{")
			if idx < 0 {
				t.Fatalf("expected JSON error in stderr, got %q", stderr)
			}
			var envelope struct {
				Error struct {
					ExitCode int    `json:"exit_code"`
					Hint     string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr[idx:]), &envelope); err != nil {
				t.Fatalf("unmarshal JSON error %q: %v", stderr[idx:], err)
			}
			if envelope.Error.ExitCode != tc.wantExit {
				t.Fatalf("envelope exit_code = %d, want %d", envelope.Error.ExitCode, tc.wantExit)
			}
			if !strings.Contains(envelope.Error.Hint, tc.wantHint) {
				t.Fatalf("hint = %q, want %q", envelope.Error.Hint, tc.wantHint)
			}
			if tc.args[1] != "schema" && strings.Contains(envelope.Error.Hint, "save-token") {
				t.Fatalf("hint = %q, management API commands cannot use a cktool-saved token", envelope.Error.Hint)
			}
		})
	}
}

func TestCloudKitSchemaExportStdoutAndFlagValidation(t *testing.T) {
	isolateCloudKitEnv(t)

	const sampleSchema = "DEFINE SCHEMA\nRECORD TYPE Article (\n  title STRING\n);\n"
	called := false
	restore := cloudkit.SetRunCKToolForTesting(func(_ context.Context, _ []string, _ []string, _ io.Reader, stdout, _ io.Writer) error {
		called = true
		_, _ = io.WriteString(stdout, sampleSchema)
		return nil
	})
	t.Cleanup(restore)

	for _, tc := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "rejects --output without --out",
			args:    []string{"cloudkit", "schema", "export", "--team-id", "TEAM1", "--container", "iCloud.com.example.app", "--environment", "development", "--output", "json"},
			wantErr: "--output and --pretty require --out",
		},
		{
			name:    "rejects --overwrite without --out",
			args:    []string{"cloudkit", "schema", "export", "--team-id", "TEAM1", "--container", "iCloud.com.example.app", "--environment", "development", "--overwrite"},
			wantErr: "--overwrite requires --out",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, err := runRootWithDeps(t, nil, tc.args...)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("err = %v, want flag.ErrHelp", err)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Fatalf("stderr = %q, want %q", stderr, tc.wantErr)
			}
		})
	}
	if called {
		t.Fatal("cktool must not run on invalid export flag combinations")
	}

	stdout, stderr, err := runRootWithDeps(t, nil,
		"cloudkit", "schema", "export",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--environment", "development",
	)
	if err != nil {
		t.Fatalf("schema export stdout error = %v (stderr=%q)", err, stderr)
	}
	if stdout != sampleSchema {
		t.Fatalf("stdout = %q, want %q", stdout, sampleSchema)
	}
}

func TestCloudKitSchemaExportOutOverwriteProtection(t *testing.T) {
	isolateCloudKitEnv(t)

	const firstSchema = "DEFINE SCHEMA\nRECORD TYPE V1 ( a STRING );\n"
	const secondSchema = "DEFINE SCHEMA\nRECORD TYPE V2 ( b STRING );\n"
	current := firstSchema
	calls := 0
	restore := cloudkit.SetRunCKToolForTesting(func(_ context.Context, _ []string, _ []string, _ io.Reader, stdout, _ io.Writer) error {
		calls++
		_, _ = io.WriteString(stdout, current)
		return nil
	})
	t.Cleanup(restore)

	outFile := filepath.Join(t.TempDir(), "schema.ckdb")
	stdout, _, err := runRootWithDeps(t, nil,
		"cloudkit", "schema", "export",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--environment", "development",
		"--out", outFile,
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("initial schema export --out error = %v", err)
	}
	if !strings.Contains(stdout, `"bytes":`) {
		t.Fatalf("expected JSON receipt, got %q", stdout)
	}

	current = secondSchema
	callsBefore := calls
	_, _, err = runRootWithDeps(t, nil,
		"cloudkit", "schema", "export",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--environment", "development",
		"--out", outFile,
	)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("export without --overwrite error = %v, want already exists", err)
	}
	if calls != callsBefore {
		t.Fatal("cktool must not run when destination already exists without --overwrite")
	}

	if _, _, err := runRootWithDeps(t, nil,
		"cloudkit", "schema", "export",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--environment", "development",
		"--out", outFile,
		"--overwrite",
		"--output", "json",
	); err != nil {
		t.Fatalf("export with --overwrite error = %v", err)
	}
	gotBytes, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if string(gotBytes) != secondSchema {
		t.Fatalf("overwritten file = %q, want %q", string(gotBytes), secondSchema)
	}
}

func TestCloudKitSchemaValidateAndImport(t *testing.T) {
	isolateCloudKitEnv(t)

	var gotArgs []string
	restore := cloudkit.SetRunCKToolForTesting(func(_ context.Context, args, _ []string, _ io.Reader, stdout, _ io.Writer) error {
		gotArgs = slices.Clone(args)
		_, _ = io.WriteString(stdout, "OK\n")
		return nil
	})
	t.Cleanup(restore)

	dir := t.TempDir()
	schemaFile := filepath.Join(dir, "schema.ckdb")
	if err := os.WriteFile(schemaFile, []byte("DEFINE SCHEMA\nRECORD TYPE Note ( title STRING );\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	stdout, _, err := runRootWithDeps(t, nil,
		"cloudkit", "schema", "validate",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--file", schemaFile,
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("schema validate error = %v", err)
	}
	if !strings.Contains(stdout, `"valid":true`) {
		t.Fatalf("schema validate output = %q", stdout)
	}

	stdout, _, err = runRootWithDeps(t, nil,
		"cloudkit", "schema", "import",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--file", schemaFile,
		"--validate",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("schema import error = %v", err)
	}
	if !strings.Contains(stdout, `"imported":true`) || !slices.Contains(gotArgs, "--validate") {
		t.Fatalf("schema import output = %q args = %v", stdout, gotArgs)
	}

	_, stderr, err := runRootWithDeps(t, nil,
		"cloudkit", "schema", "import",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--environment", "production",
		"--file", schemaFile,
	)
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "--environment must be development") {
		t.Fatalf("production import = (%v, %q), want development-only usage error", err, stderr)
	}

	symlinkFile := filepath.Join(dir, "link.ckdb")
	if err := os.Symlink(schemaFile, symlinkFile); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}
	if _, _, err := runRootWithDeps(t, nil,
		"cloudkit", "schema", "validate",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--file", symlinkFile,
	); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink validate error = %v, want symlink rejection", err)
	}
}

func TestCloudKitSchemaDiffEnvAndFile(t *testing.T) {
	isolateCloudKitEnv(t)

	const devSchema = "DEFINE SCHEMA\nRECORD TYPE Article (\n  title STRING,\n  body STRING\n);\n"
	const prodSchema = "DEFINE SCHEMA\nRECORD TYPE Article (\n  title STRING\n);\n"

	restore := cloudkit.SetRunCKToolForTesting(func(_ context.Context, args, _ []string, _ io.Reader, stdout, _ io.Writer) error {
		if slices.Contains(args, "production") {
			_, _ = io.WriteString(stdout, prodSchema)
		} else {
			_, _ = io.WriteString(stdout, devSchema)
		}
		return nil
	})
	t.Cleanup(restore)

	stdout, _, err := runRootWithDeps(t, nil,
		"cloudkit", "schema", "diff",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--from", "development",
		"--to", "production",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("schema diff error = %v", err)
	}
	var diffRes cloudkit.SchemaDiffResult
	if err := json.Unmarshal([]byte(stdout), &diffRes); err != nil {
		t.Fatalf("unmarshal diff %q: %v", stdout, err)
	}
	if !diffRes.HasChanges || !slices.Equal(diffRes.RecordTypesChanged, []string{"Article"}) {
		t.Fatalf("diffRes = %+v", diffRes)
	}

	stdout, _, err = runRootWithDeps(t, nil,
		"cloudkit", "schema", "diff",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--fail-on-changes",
		"--output", "json",
	)
	if err == nil || !strings.Contains(err.Error(), "schemas differ") {
		t.Fatalf("diff --fail-on-changes error = %v, want schemas differ", err)
	}
	if !strings.Contains(stdout, `"hasChanges":true`) {
		t.Fatalf("diff --fail-on-changes must still print the diff, got %q", stdout)
	}

	localFile := filepath.Join(t.TempDir(), "local.ckdb")
	if err := os.WriteFile(localFile, []byte(devSchema), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	stdout, _, err = runRootWithDeps(t, nil,
		"cloudkit", "schema", "diff",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--file", localFile,
		"--to", "production",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("schema diff --file error = %v", err)
	}
	if !strings.Contains(stdout, `"hasChanges":true`) {
		t.Fatalf("diff --file output = %q", stdout)
	}

	_, stderr, err := runRootWithDeps(t, nil,
		"cloudkit", "schema", "diff",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--file", localFile,
		"--from", "development",
		"--to", "production",
	)
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "--file cannot be combined with --from") {
		t.Fatalf("diff --file+--from = (%v, %q), want usage error", err, stderr)
	}

	oversized := filepath.Join(t.TempDir(), "huge.ckdb")
	f, err := os.Create(oversized)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := f.Truncate(cloudkit.MaxSchemaFileBytes + 1); err != nil {
		_ = f.Close()
		t.Fatalf("Truncate() error = %v", err)
	}
	_ = f.Close()
	if _, _, err := runRootWithDeps(t, nil,
		"cloudkit", "schema", "diff",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--file", oversized,
		"--to", "production",
	); err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
		t.Fatalf("oversized diff error = %v, want size limit error", err)
	}
}

func cloudKitJSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// Response bodies follow the TeamsResponse and ContainersResponse types of
// Apple's CKTool JS client (@apple/cktool.api.base 1.3.2).
func TestCloudKitManagementListRequestWiring(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")

	for _, tc := range []struct {
		name      string
		args      []string
		wantPath  string
		wantQuery string
		body      string
	}{
		{
			name:     "teams list",
			args:     []string{"cloudkit", "teams", "list", "--output", "json"},
			wantPath: "/users/current/teams",
			body:     `{"teams":[{"teamId":"TEAM123","teamName":"Example Team"}],"recentTeamId":"TEAM123"}`,
		},
		{
			name:      "containers list",
			args:      []string{"cloudkit", "containers", "list", "--team-id", "TEAM123", "--limit", "5", "--output", "json"},
			wantPath:  "/teams/TEAM123/containers",
			wantQuery: "limit=5",
			body:      `{"containers":[{"id":"iCloud.com.example.app","teamId":"TEAM123","name":"Example","isHidden":false}],"nextKey":"k1"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.Host != "api.icloud.apple.com" || req.URL.Path != tc.wantPath || req.URL.RawQuery != tc.wantQuery {
					t.Fatalf("request = %s %s, want GET https://api.icloud.apple.com%s?%s", req.Method, req.URL, tc.wantPath, tc.wantQuery)
				}
				if got := req.Header.Get("X-Apple-CloudKit-Management-Token"); got != "ck-mgmt-secret" {
					t.Fatalf("management token header = %q", got)
				}
				if strings.Contains(req.URL.String(), "ck-mgmt-secret") {
					t.Fatalf("token leaked into URL %q", req.URL)
				}
				return cloudKitJSONResponse(http.StatusOK, tc.body), nil
			})
			stdout, _, err := runRootWithHTTPTransport(t, nil, transport, tc.args...)
			if err != nil {
				t.Fatalf("run error = %v", err)
			}
			if requests != 1 {
				t.Fatalf("requests = %d, want 1", requests)
			}
			if strings.TrimSpace(stdout) != tc.body {
				t.Fatalf("stdout = %q, want Apple's body %q", stdout, tc.body)
			}
		})
	}
}

func TestCloudKitContainersListRejectsDotTeamIDBeforeRequest(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")

	for _, teamID := range []string{"..", " . "} {
		t.Run(teamID, func(t *testing.T) {
			requests := 0
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				requests++
				return cloudKitJSONResponse(http.StatusOK, `{"containers":[]}`), nil
			})
			_, stderr, err := runRootWithHTTPTransport(t, nil, transport, "cloudkit", "containers", "list", "--team-id", teamID, "--output", "json")
			if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitUsage, err)
			}
			if want := "Error: --team-id must not be \".\" or \"..\"\n"; !strings.HasPrefix(stderr, want) {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
			if requests != 0 {
				t.Fatalf("requests = %d, want 0", requests)
			}
		})
	}
}

func TestCloudKitContainersListPaginateFollowsNextKey(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")

	var queries []string
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		queries = append(queries, req.URL.RawQuery)
		if req.URL.Query().Get("startingAfterKey") == "" {
			return cloudKitJSONResponse(http.StatusOK, `{"containers":[{"id":"iCloud.com.example.a","teamId":"TEAM123","name":"A"}],"recentContainers":[],"nextKey":"k1"}`), nil
		}
		return cloudKitJSONResponse(http.StatusOK, `{"containers":[{"id":"iCloud.com.example.b","teamId":"TEAM123","name":"B"}],"previousKey":"k0"}`), nil
	})
	stdout, _, err := runRootWithHTTPTransport(t, nil, transport, "cloudkit", "containers", "list", "--team-id", "TEAM123", "--paginate", "--output", "json")
	if err != nil {
		t.Fatalf("run error = %v", err)
	}
	if !slices.Equal(queries, []string{"", "startingAfterKey=k1"}) {
		t.Fatalf("queries = %q", queries)
	}
	want := `{"containers":[{"id":"iCloud.com.example.a","teamId":"TEAM123","name":"A"},{"id":"iCloud.com.example.b","teamId":"TEAM123","name":"B"}],"recentContainers":[]}`
	if strings.TrimSpace(stdout) != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}

	nullBody := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return cloudKitJSONResponse(http.StatusOK, `null`), nil
	})
	_, _, err = runRootWithHTTPTransport(t, nil, nullBody, "cloudkit", "containers", "list", "--team-id", "TEAM123", "--paginate", "--output", "json")
	if err == nil || !strings.Contains(err.Error(), "decode CloudKit response") {
		t.Fatalf("null page error = %v, want decode error", err)
	}
}

func TestCloudKitManagementClientDoesNotFollowRedirects(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")

	var leaked []string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = append(leaked, r.Header.Get("X-Apple-CloudKit-Management-Token"))
		_, _ = io.WriteString(w, `{"teams":[]}`)
	}))
	t.Cleanup(target.Close)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(origin.Close)
	originURL, err := url.Parse(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "api.icloud.apple.com" {
			req = req.Clone(req.Context())
			req.URL.Scheme, req.URL.Host = originURL.Scheme, originURL.Host
		}
		return http.DefaultTransport.RoundTrip(req)
	})

	_, _, err = runRootWithHTTPTransport(t, nil, transport, "cloudkit", "teams", "list", "--output", "json")
	if err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Fatalf("err = %v, want the unfollowed HTTP 307", err)
	}
	if len(leaked) != 0 {
		t.Fatalf("redirect target received %d request(s) with token headers %q", len(leaked), leaked)
	}
}

func TestCloudKitManagementTokenMissingOrRejectedExitsAuth(t *testing.T) {
	for _, tc := range []struct {
		name    string
		token   string
		status  int
		wantErr string
	}{
		{name: "missing token", wantErr: "set CLOUDKIT_MANAGEMENT_TOKEN"},
		{name: "rejected token", token: "ck-mgmt-revoked", status: http.StatusUnauthorized, wantErr: "CloudKit management API HTTP 401: AUTHENTICATION_FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", tc.token)
			requests := 0
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				requests++
				return cloudKitJSONResponse(tc.status, `{"code":401,"reason":"AUTHENTICATION_FAILED","message":"Authentication failed"}`), nil
			})
			_, _, err := runRootWithHTTPTransport(t, nil, transport, "cloudkit", "teams", "list", "--output", "json")
			if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitAuth {
				t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitAuth, err)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if !errors.Is(err, cloudkit.ErrManagementAPIAuth) || errors.Is(err, cloudkit.ErrManagementToken) {
				t.Fatalf("err = %v, want ErrManagementAPIAuth without the cktool ErrManagementToken", err)
			}
			if tc.token == "" && requests != 0 {
				t.Fatalf("requests = %d without a token, want 0", requests)
			}
		})
	}
}

func TestCloudKitSchemaResetReadOnlyAndCKToolArgs(t *testing.T) {
	isolateCloudKitEnv(t)

	var calls [][]string
	restore := cloudkit.SetRunCKToolForTesting(func(_ context.Context, args, _ []string, _ io.Reader, _, _ io.Writer) error {
		calls = append(calls, slices.Clone(args))
		return nil
	})
	t.Cleanup(restore)
	args := []string{"cloudkit", "schema", "reset", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--confirm", "--output", "json"}

	t.Setenv("ASC_READ_ONLY", "1")
	_, _, err := runRootWithDeps(t, nil, args...)
	if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitReadOnly {
		t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitReadOnly, err)
	}
	if len(calls) != 0 {
		t.Fatalf("cktool ran under ASC_READ_ONLY: %v", calls)
	}

	t.Setenv("ASC_READ_ONLY", "")
	stdout, _, err := runRootWithDeps(t, nil, args...)
	if err != nil {
		t.Fatalf("reset error = %v", err)
	}
	want := []string{"reset-schema", "--team-id", "TEAM123", "--container-id", "iCloud.com.example.app"}
	if len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Fatalf("cktool calls = %v, want %v", calls, want)
	}
	if !strings.Contains(stdout, `"reset":true`) {
		t.Fatalf("stdout = %q", stdout)
	}
}

// Diff bodies use field names from cktool's CKDBSchemaDiffResponse,
// CKDBRecordTypeOperation, and CKDBFieldOperation types. The uppercase
// operationType values follow the CREATE/UPDATE/UNRECOGNIZED raw-value strings
// in the cktool binary; they are not confirmed against a live response.
func TestCloudKitSchemaPromoteUsesDiffSchemaUUID(t *testing.T) {
	const changed = `{"developmentSchemaUUID":"dev-uuid-1","productionSchemaUUID":"prod-uuid-0","recordTypeOperations":[{"recordTypeName":"Note","operationType":"CREATE","fields":[{"operationType":"CREATE","name":"title"}]}],"roleOperations":[]}`
	const unchanged = `{"developmentSchemaUUID":"dev-uuid-1","productionSchemaUUID":"prod-uuid-1","recordTypeOperations":[],"roleOperations":[]}`
	const base = "/v1/database/teams/TEAM123/containers/iCloud.com.example.app/schema"
	promote := []string{"cloudkit", "schema", "promote", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--output", "json"}
	remoteDiff := []string{"cloudkit", "schema", "diff", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--remote"}
	withUUID := func(uuid string) string {
		return strings.Replace(changed, `"dev-uuid-1"`, uuid, 1)
	}

	for _, tc := range []struct {
		name         string
		args         []string
		readOnly     bool
		diffBody     string
		promoteBody  string
		wantRequests []string
		wantStdout   string
		wantStderr   string
		wantErr      string
		wantExit     int
	}{
		{
			name:         "confirm promotes the pinned development schema",
			args:         append(slices.Clone(promote), "--confirm", "--development-schema", "dev-uuid-1"),
			diffBody:     changed,
			wantRequests: []string{"GET " + base + "/diff", "POST " + base + "/dev-uuid-1/promote"},
			wantStdout:   `{"container":"iCloud.com.example.app","developmentSchemaUUID":"dev-uuid-1","productionSchemaUUID":"prod-uuid-0","recordTypeOperations":1,"roleOperations":0,"requested":true,"response":{}}`,
			wantStderr:   "Note",
		},
		{
			name:         "dry run prints Apple's diff and the schema to pin without promoting",
			args:         append(slices.Clone(promote), "--dry-run"),
			diffBody:     changed,
			wantRequests: []string{"GET " + base + "/diff"},
			wantStdout:   changed,
			wantStderr:   "--confirm --development-schema dev-uuid-1",
		},
		{
			name:       "confirm without a pinned development schema refuses before any request",
			args:       append(slices.Clone(promote), "--confirm"),
			diffBody:   changed,
			wantStderr: "--development-schema is required with --confirm; run with --dry-run",
			wantExit:   rootcmd.ExitUsage,
		},
		{
			name:         "pinned development schema that changed refuses before promoting",
			args:         append(slices.Clone(promote), "--confirm", "--development-schema", "dev-uuid-0"),
			diffBody:     changed,
			wantRequests: []string{"GET " + base + "/diff"},
			wantErr:      `the diff names development schema "dev-uuid-1", not --development-schema "dev-uuid-0"`,
		},
		{
			name:         "blank development schema UUID refuses before promoting",
			args:         append(slices.Clone(promote), "--confirm", "--development-schema", "dev-uuid-1"),
			diffBody:     withUUID(`" "`),
			wantRequests: []string{"GET " + base + "/diff"},
			wantErr:      `the diff names development schema "", not --development-schema "dev-uuid-1"`,
		},
		{
			name:         "dot-dot development schema UUID refuses before promoting",
			args:         append(slices.Clone(promote), "--confirm", "--development-schema", "dev-uuid-1"),
			diffBody:     withUUID(`".."`),
			wantRequests: []string{"GET " + base + "/diff"},
			wantErr:      `the diff names development schema "..", not --development-schema "dev-uuid-1"`,
		},
		{
			name:       "dot-dot container refuses before any request",
			args:       []string{"cloudkit", "schema", "promote", "--team-id", "TEAM123", "--container", "..", "--confirm", "--development-schema", "dev-uuid-1"},
			wantStderr: `--container must not be "." or ".."`,
			wantExit:   rootcmd.ExitUsage,
		},
		{
			name:       "dot-dot team ID refuses before any request",
			args:       []string{"cloudkit", "schema", "promote", "--team-id", "..", "--container", "iCloud.com.example.app", "--dry-run"},
			wantStderr: `--team-id must not be "." or ".."`,
			wantExit:   rootcmd.ExitUsage,
		},
		{
			name:       "dot-dot pinned development schema refuses before any request",
			args:       append(slices.Clone(promote), "--confirm", "--development-schema", ".."),
			wantStderr: `--development-schema must not be "." or ".."`,
			wantExit:   rootcmd.ExitUsage,
		},
		{
			name:       "remote diff refuses a dot-dot container before any request",
			args:       []string{"cloudkit", "schema", "diff", "--team-id", "TEAM123", "--container", "..", "--remote"},
			wantStderr: `--container must not be "." or ".."`,
			wantExit:   rootcmd.ExitUsage,
		},
		{
			name:         "non-JSON promote response is not reported as requested",
			args:         append(slices.Clone(promote), "--confirm", "--development-schema", "dev-uuid-1"),
			diffBody:     changed,
			promoteBody:  "<html>ok</html>",
			wantRequests: []string{"GET " + base + "/diff", "POST " + base + "/dev-uuid-1/promote"},
			wantErr:      "the promote request for dev-uuid-1 may have been applied; check with asc cloudkit schema promote --dry-run: decode CloudKit response",
		},
		{
			name:         "read-only refuses before promoting",
			args:         append(slices.Clone(promote), "--confirm", "--development-schema", "dev-uuid-1"),
			readOnly:     true,
			diffBody:     changed,
			wantRequests: []string{"GET " + base + "/diff"},
			wantExit:     rootcmd.ExitReadOnly,
		},
		{
			name:         "matching schemas succeed without promoting",
			args:         append(slices.Clone(promote), "--confirm", "--development-schema", "dev-uuid-1"),
			diffBody:     unchanged,
			wantRequests: []string{"GET " + base + "/diff"},
			wantStdout:   `{"container":"iCloud.com.example.app","developmentSchemaUUID":"dev-uuid-1","productionSchemaUUID":"prod-uuid-1","recordTypeOperations":0,"roleOperations":0,"requested":false}`,
			wantStderr:   "nothing to promote",
		},
		{
			name:         "remote diff fails on changes after printing Apple's body",
			args:         append(slices.Clone(remoteDiff), "--fail-on-changes", "--output", "json"),
			diffBody:     changed,
			wantRequests: []string{"GET " + base + "/diff"},
			wantStdout:   changed,
			wantErr:      "1 record type and 0 role operations",
		},
		{
			name:         "remote diff refuses a response that names neither schema",
			args:         append(slices.Clone(remoteDiff), "--fail-on-changes", "--output", "json"),
			diffBody:     `{"schemaDiff":` + changed + `}`,
			wantRequests: []string{"GET " + base + "/diff"},
			wantErr:      "unrecognized CloudKit schema diff response",
		},
		{
			name:         "dry run refuses a response that names neither schema",
			args:         append(slices.Clone(promote), "--dry-run"),
			diffBody:     `{"data":` + changed + `}`,
			wantRequests: []string{"GET " + base + "/diff"},
			wantErr:      "unrecognized CloudKit schema diff response",
		},
		{
			name:       "remote diff rejects --from",
			args:       append(slices.Clone(remoteDiff), "--from", "development"),
			wantStderr: "--remote cannot be combined with --from",
			wantExit:   rootcmd.ExitUsage,
		},
		{
			name:       "remote diff rejects --to",
			args:       append(slices.Clone(remoteDiff), "--to", "production"),
			wantStderr: "--remote cannot be combined with --to",
			wantExit:   rootcmd.ExitUsage,
		},
		{
			name:       "remote diff rejects --file",
			args:       append(slices.Clone(remoteDiff), "--file", "schema.ckdb"),
			wantStderr: "--remote cannot be combined with --file",
			wantExit:   rootcmd.ExitUsage,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			if tc.readOnly {
				t.Setenv("ASC_READ_ONLY", "1")
			}
			var requests []string
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests = append(requests, req.Method+" "+req.URL.Path)
				if req.URL.Host != "api.icloud.apple.com" || req.URL.RawQuery != "" {
					t.Fatalf("unexpected request URL %s", req.URL)
				}
				if req.Method == http.MethodPost {
					if req.Body != nil && req.Body != http.NoBody {
						body, _ := io.ReadAll(req.Body)
						if len(body) > 0 {
							t.Fatalf("promote sent body %q, want none", body)
						}
					}
					if tc.promoteBody != "" {
						return cloudKitJSONResponse(http.StatusOK, tc.promoteBody), nil
					}
					return cloudKitJSONResponse(http.StatusOK, `{}`), nil
				}
				return cloudKitJSONResponse(http.StatusOK, tc.diffBody), nil
			})
			stdout, stderr, err := runRootWithHTTPTransport(t, nil, transport, tc.args...)
			if !slices.Equal(requests, tc.wantRequests) {
				t.Fatalf("requests = %q, want %q", requests, tc.wantRequests)
			}
			if tc.wantStdout != "" && strings.TrimSpace(stdout) != tc.wantStdout {
				t.Fatalf("stdout = %q, want %q", stdout, tc.wantStdout)
			}
			if !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, tc.wantStderr)
			}
			switch {
			case tc.wantExit != 0:
				if got := rootcmd.ExitCodeFromError(err); got != tc.wantExit {
					t.Fatalf("exit code = %d, want %d (err=%v)", got, tc.wantExit, err)
				}
			case tc.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
			case err != nil:
				t.Fatalf("run error = %v", err)
			}
		})
	}
}
