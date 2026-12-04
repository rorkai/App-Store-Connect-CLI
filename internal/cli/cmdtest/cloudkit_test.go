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
	exportArgs := []string{"export", "--environment", "development"}

	// Messages captured from cktool 1.0.23001 with no saved token and with a revoked token;
	// the validation message is a string in the cktool 1.0.23001 binary.
	for _, tc := range []struct {
		name     string
		command  []string
		stdout   string
		stderr   string
		runErr   error
		wantExit int
		wantHint string
	}{
		{
			name:     "no token",
			command:  exportArgs,
			stderr:   "Error: No management token found in arguments, CLOUDKIT_MANAGEMENT_TOKEN environment variable, or built-in methods. (See: save-token)\nUsage: cktool export-schema [--token <token>] --team-id <team-id> --container-id <container-id> --environment <environment> [--output-file <output-file>]\n",
			runErr:   errors.New("exit status 1"),
			wantExit: rootcmd.ExitAuth,
			wantHint: "xcrun cktool save-token --type management",
		},
		{
			name:     "rejected token",
			command:  exportArgs,
			stderr:   "An error occurred while performing the command.\nOperation: export\nSession has expired or is invalid. A new management token may be required.\n",
			runErr:   errors.New("exit status 1"),
			wantExit: rootcmd.ExitAuth,
			wantHint: "xcrun cktool save-token --type management",
		},
		{
			name:     "schema validation failed with exit 0",
			command:  []string{"validate", "--file", schemaFile},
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
				exitCode = rootcmd.Run(append([]string{
					"--error-format", "json",
					"cloudkit", "schema", tc.command[0],
					"--team-id", "TEAM123",
					"--container", "iCloud.com.example.app",
				}, tc.command[1:]...), "1.2.3")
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
		})
	}
}

func TestCloudKitSchemaExportStdoutAndFlagValidation(t *testing.T) {
	isolateCloudKitEnv(t)

	// The comment carries cktool's validation-failure text; an export must still pass it through.
	const sampleSchema = "DEFINE SCHEMA\n// Schema validation failed here before title was added.\nRECORD TYPE Article (\n  title STRING\n);\n"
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
