package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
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

func TestCloudKitManagementTokenFailuresExitAuthWithHint(t *testing.T) {
	isolateCloudKitEnv(t)

	// Messages captured from cktool 1.0.23001 with no saved token and with a revoked token.
	for _, tc := range []struct {
		name   string
		stderr string
	}{
		{
			name:   "no token",
			stderr: "Error: No management token found in arguments, CLOUDKIT_MANAGEMENT_TOKEN environment variable, or built-in methods. (See: save-token)\nUsage: cktool export-schema [--token <token>] --team-id <team-id> --container-id <container-id> --environment <environment> [--output-file <output-file>]\n",
		},
		{
			name:   "rejected token",
			stderr: "An error occurred while performing the command.\nOperation: export\nSession has expired or is invalid. A new management token may be required.\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := cloudkit.SetRunCKToolForTesting(func(_ context.Context, _ []string, _ []string, _ io.Reader, _ io.Writer, stderr io.Writer) error {
				_, _ = io.WriteString(stderr, tc.stderr)
				return errors.New("exit status 1")
			})
			t.Cleanup(restore)

			var exitCode int
			stdout, stderr := captureOutput(t, func() {
				exitCode = rootcmd.Run([]string{
					"--error-format", "json",
					"cloudkit", "schema", "export",
					"--team-id", "TEAM123",
					"--container", "iCloud.com.example.app",
					"--environment", "development",
				}, "1.2.3")
			})
			if exitCode != rootcmd.ExitAuth {
				t.Fatalf("exit code = %d, want %d (stdout=%q stderr=%q)", exitCode, rootcmd.ExitAuth, stdout, stderr)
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
			if envelope.Error.ExitCode != rootcmd.ExitAuth {
				t.Fatalf("envelope exit_code = %d, want %d", envelope.Error.ExitCode, rootcmd.ExitAuth)
			}
			if !strings.Contains(envelope.Error.Hint, "xcrun cktool save-token --type management") {
				t.Fatalf("hint = %q, want cktool save-token guidance", envelope.Error.Hint)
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

// Teams and containers bodies follow the TeamsResponse and ContainersResponse
// types of Apple's CKTool JS client (@apple/cktool.api.base 1.3.2). Container
// resource bodies use only the member names of the CKDB* response types in
// Xcode's cktool.
func TestCloudKitManagementReadRequestWiring(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")

	for _, tc := range []struct {
		name      string
		args      []string
		wantPath  string
		wantQuery string
		body      string
		// wantStdout defaults to body.
		wantStdout string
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
		{
			name:     "roles list",
			args:     []string{"cloudkit", "roles", "list", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--environment", "development", "--output", "json"},
			wantPath: "/v1/database/teams/TEAM123/containers/iCloud.com.example.app/environments/development/roles",
			body:     `{"roles":[{"id":1,"name":"Editor","type":"customRole"}]}`,
		},
		{
			name:     "roles view",
			args:     []string{"cloudkit", "roles", "view", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--environment", "production", "--id", "1", "--output", "json"},
			wantPath: "/v1/database/teams/TEAM123/containers/iCloud.com.example.app/environments/production/roles/1",
			body:     `{"role":{"id":1,"name":"Editor","type":"customRole","recordTypePermissions":[{"recordTypeName":"Post","permissions":["read","write"]}]}}`,
		},
		{
			name:     "record-types list",
			args:     []string{"cloudkit", "record-types", "list", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--environment", "development", "--output", "json"},
			wantPath: "/v1/database/teams/TEAM123/containers/iCloud.com.example.app/environments/development/recordTypes",
			body:     `{"recordTypes":[{"recordTypeName":"Post","fields":[{"name":"title","type":"STRING","isUserCreated":true,"isQueryable":true,"isSearchable":false,"isSortable":true}],"roles":[]}]}`,
		},
		{
			name:     "record-types view",
			args:     []string{"cloudkit", "record-types", "view", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--environment", "production", "--name", "Post", "--output", "json"},
			wantPath: "/v1/database/teams/TEAM123/containers/iCloud.com.example.app/environments/production/recordTypes/Post",
			body:     `{"recordType":{"recordTypeName":"Post","fields":[{"name":"title","type":"STRING","isUserCreated":true,"isQueryable":true,"isSearchable":false,"isSortable":true}],"roles":[]}}`,
		},
		{
			name:     "settings view",
			args:     []string{"cloudkit", "settings", "view", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--environment", "production", "--output", "json"},
			wantPath: "/v1/database/teams/TEAM123/containers/iCloud.com.example.app/environments/production/settings",
			body:     `{"settings":{"fallbackUrl":"https://example.com/fallback"}}`,
		},
		{
			name:     "members list",
			args:     []string{"cloudkit", "members", "list", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--output", "json"},
			wantPath: "/v1/database/teams/TEAM123/containers/iCloud.com.example.app/teamMembers",
			body:     `{"members":[{"dsid":"1","firstName":"Ada","lastName":"Lovelace","appleId":"ada@example.com","programAdmin":true,"permissions":["editProd","admin"]}]}`,
		},
		{
			name:       "tokens list",
			args:       []string{"cloudkit", "tokens", "list", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--environment", "development", "--output", "json"},
			wantPath:   "/v1/database/teams/TEAM123/containers/iCloud.com.example.app/environments/development/secrets",
			body:       `{"secrets":[{"secretId":"s1","type":"apiToken","name":"Web","value":"ck-api-token-secret","active":true}]}`,
			wantStdout: `{"secrets":[{"secretId":"s1","type":"apiToken","name":"Web","value":"[REDACTED]","active":true}]}`,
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
			want := tc.wantStdout
			if want == "" {
				want = tc.body
			}
			if strings.TrimSpace(stdout) != want {
				t.Fatalf("stdout = %q, want %q", stdout, want)
			}
		})
	}
}

func TestCloudKitTokensListNeverPrintsTokenValues(t *testing.T) {
	const secret = "ck-api-token-secret"
	listed := `{"secrets":[{"secretId":"s1","type":"apiToken","name":"Web","value":"` + secret + `","active":true,"comment":"c"}]}`
	for _, tc := range []struct {
		name    string
		format  string
		body    string
		wantErr bool
	}{
		{name: "json", format: "json", body: listed},
		{name: "table", format: "table", body: listed},
		{name: "markdown", format: "markdown", body: listed},
		{name: "unexpected member type", format: "json", body: `{"secrets":[{"secretId":"s1","type":"apiToken","name":"Web","value":"` + secret + `","active":"yes"}]}`},
		{name: "truncated body rejected before redaction", format: "json", body: `{"secrets":[{"value":"` + secret + `"`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return cloudKitJSONResponse(http.StatusOK, tc.body), nil
			})
			stdout, stderr, err := runRootWithHTTPTransport(t, nil, transport,
				"cloudkit", "tokens", "list", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--environment", "development", "--output", tc.format)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			errText := ""
			if err != nil {
				errText = err.Error()
			}
			for _, text := range []string{stdout, stderr, errText} {
				if strings.Contains(text, secret) {
					t.Fatalf("token value printed: stdout=%q stderr=%q err=%q", stdout, stderr, errText)
				}
			}
			if !tc.wantErr && !strings.Contains(stdout, "Web") {
				t.Fatalf("stdout = %q, want the token's name", stdout)
			}
		})
	}
}

func TestCloudKitContainerReadTableOutput(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
	for _, tc := range []struct {
		name string
		args []string
		body string
		want string
	}{
		{
			name: "members list permissions array",
			args: []string{"cloudkit", "members", "list", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--output", "table"},
			body: `{"members":[{"dsid":"1","firstName":"Ada","lastName":"Lovelace","appleId":"ada@example.com","programAdmin":true,"permissions":["editProd","admin"]}]}`,
			want: "editProd, admin",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return cloudKitJSONResponse(http.StatusOK, tc.body), nil
			})
			stdout, _, err := runRootWithHTTPTransport(t, nil, transport, tc.args...)
			if err != nil {
				t.Fatalf("run error = %v", err)
			}
			if !strings.Contains(stdout, tc.want) {
				t.Fatalf("stdout = %q, want it to contain %q", stdout, tc.want)
			}
		})
	}
}

func TestCloudKitContainerReadsRejectInvalidFlagsBeforeRequest(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
	for _, tc := range []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{
			name:       "missing environment",
			args:       []string{"cloudkit", "tokens", "list", "--team-id", "TEAM123", "--container", "iCloud.com.example.app"},
			wantStderr: "Error: --environment is required",
		},
		{
			name:       "dot-dot team",
			args:       []string{"cloudkit", "members", "list", "--team-id", "..", "--container", "iCloud.com.example.app"},
			wantStderr: `Error: --team-id must not be "." or ".."`,
		},
		{
			name:       "dot container",
			args:       []string{"cloudkit", "settings", "view", "--team-id", "TEAM123", "--container", ".", "--environment", "development"},
			wantStderr: `Error: --container must not be "." or ".."`,
		},
		{
			name:       "dot-dot role ID",
			args:       []string{"cloudkit", "roles", "view", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--environment", "development", "--id", ".."},
			wantStderr: `Error: --id must not be "." or ".."`,
		},
		{
			name:       "dot record type name",
			args:       []string{"cloudkit", "record-types", "view", "--team-id", "TEAM123", "--container", "iCloud.com.example.app", "--environment", "development", "--name", "."},
			wantStderr: `Error: --name must not be "." or ".."`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Fatalf("unexpected request %s", req.URL)
				return nil, nil
			})
			_, stderr, err := runRootWithHTTPTransport(t, nil, transport, tc.args...)
			if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitUsage, err)
			}
			if !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, tc.wantStderr)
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
