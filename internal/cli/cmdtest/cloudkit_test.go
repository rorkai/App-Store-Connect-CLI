package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/99designs/keyring"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

func isolateCloudKitEnv(t *testing.T) {
	t.Helper()
	setCmdtestHome(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CLOUDKIT_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "")
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "")
}

func runRootWithStdin(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	d, stdout, stderr := newTestDeps(t, nil)
	d.IO.In = strings.NewReader(stdin)
	root := rootcmd.RootCommandForArgs("1.2.3", d, args)
	if err := root.Parse(args); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	err := root.Run(context.Background())
	return stdout.String(), stderr.String(), err
}

func TestCloudKitMissingCredentialsExitAuthAndJSONHint(t *testing.T) {
	isolateCloudKitEnv(t)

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
	if !strings.Contains(envelope.Error.Hint, "asc cloudkit auth status") {
		t.Fatalf("hint = %q, want cloudkit auth status guidance", envelope.Error.Hint)
	}
}

func TestCloudKitAuthLoginFallbackWarningStatusAndLogout(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")

	restoreKeyring := cloudkit.SetKeyringOpenerForTesting(func() (keyring.Keyring, error) {
		return nil, keyring.ErrNoAvailImpl
	})
	t.Cleanup(restoreKeyring)

	stdout, stderr, err := runRootWithStdin(t, "secret-token-a\n",
		"cloudkit", "auth", "login", "--name", "team-a", "--token-stdin", "--output", "json",
	)
	if err != nil {
		t.Fatalf("auth login error = %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(stderr, "Warning: system keychain is unavailable") {
		t.Fatalf("expected keychain fallback warning on stderr, got %q", stderr)
	}
	var loginRes struct {
		Name   string `json:"name"`
		Type   string `json:"type"`
		Stored string `json:"stored"`
	}
	if err := json.Unmarshal([]byte(stdout), &loginRes); err != nil {
		t.Fatalf("unmarshal login result %q: %v", stdout, err)
	}
	if loginRes.Name != "team-a" || loginRes.Type != "management" || loginRes.Stored != "config" {
		t.Fatalf("login result = %+v, want Name=team-a Type=management Stored=config", loginRes)
	}

	if _, _, err := runRootWithStdin(t, "secret-token-b\n",
		"cloudkit", "auth", "login", "--name", "team-b", "--token-stdin", "--bypass-keychain", "--output", "json",
	); err != nil {
		t.Fatalf("second auth login error = %v", err)
	}

	statusOut, _, err := runRootWithDeps(t, nil, "cloudkit", "auth", "status", "--output", "json")
	if err != nil {
		t.Fatalf("auth status error = %v", err)
	}
	if strings.Contains(statusOut, "secret-token-a") || strings.Contains(statusOut, "secret-token-b") {
		t.Fatalf("auth status leaked secret token: %s", statusOut)
	}

	logoutOut, _, err := runRootWithDeps(t, nil, "cloudkit", "auth", "logout", "--type", "management", "--confirm", "--output", "json")
	if err != nil {
		t.Fatalf("auth logout --type management error = %v", err)
	}
	var logoutRes struct {
		Type         string `json:"type"`
		RemovedCount int    `json:"removedCount"`
		Removed      bool   `json:"removed"`
	}
	if err := json.Unmarshal([]byte(logoutOut), &logoutRes); err != nil {
		t.Fatalf("unmarshal logout result %q: %v", logoutOut, err)
	}
	if logoutRes.Type != "management" || logoutRes.RemovedCount != 2 || !logoutRes.Removed {
		t.Fatalf("logout result = %+v, want Type=management RemovedCount=2 Removed=true", logoutRes)
	}
}

func TestCloudKitSchemaExportStdoutAndFlagValidation(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "mgmt-tok")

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
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "mgmt-tok")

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
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "mgmt-tok")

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
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "mgmt-tok")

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
