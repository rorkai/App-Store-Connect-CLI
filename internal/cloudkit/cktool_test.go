package cloudkit

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

func TestCKToolSchemaCommandsPassTokenOnlyViaSanitizedEnv(t *testing.T) {
	t.Setenv("ASC_PRIVATE_KEY", "should-be-stripped")
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "should-be-stripped-asc")
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "should-be-stripped-ck")

	var gotArgs []string
	var gotEnv []string
	restore := SetRunCKToolForTesting(func(ctx context.Context, args, environment []string, stdin io.Reader, stdout, stderr io.Writer) error {
		gotArgs = slices.Clone(args)
		gotEnv = slices.Clone(environment)
		_, _ = io.WriteString(stdout, "DEFINE SCHEMA\nRECORD TYPE Article (\n  title STRING\n);\n")
		return nil
	})
	t.Cleanup(restore)

	out, err := ExportSchema(context.Background(), "TEAM123", "iCloud.com.example.app", "development", "secret-mgmt-tok")
	if err != nil {
		t.Fatalf("ExportSchema() error = %v", err)
	}
	if !strings.Contains(string(out), "RECORD TYPE Article") {
		t.Fatalf("ExportSchema() = %q", string(out))
	}
	wantArgs := []string{"export-schema", "--team-id", "TEAM123", "--container-id", "iCloud.com.example.app", "--environment", "development"}
	if !slices.Equal(gotArgs, wantArgs) {
		t.Fatalf("args = %v, want %v", gotArgs, wantArgs)
	}
	for _, a := range gotArgs {
		if strings.Contains(a, "secret-mgmt-tok") {
			t.Fatalf("token leaked into argv: %v", gotArgs)
		}
	}
	hasToken := false
	for _, e := range gotEnv {
		if strings.HasPrefix(e, "ASC_PRIVATE_KEY=") || strings.HasPrefix(e, "ASC_CLOUDKIT_MANAGEMENT_TOKEN=") {
			t.Fatalf("sensitive env var was not stripped: %s", e)
		}
		if e == "CLOUDKIT_MANAGEMENT_TOKEN=secret-mgmt-tok" {
			hasToken = true
		}
	}
	if !hasToken {
		t.Fatalf("CLOUDKIT_MANAGEMENT_TOKEN missing from cktool env")
	}

	msg, err := ValidateSchema(context.Background(), "TEAM123", "iCloud.com.example.app", "production", "/tmp/schema.ckdb", "secret-mgmt-tok")
	if err != nil {
		t.Fatalf("ValidateSchema() error = %v", err)
	}
	if msg == "" {
		t.Fatalf("ValidateSchema() returned empty message")
	}
	wantValidate := []string{"validate-schema", "--team-id", "TEAM123", "--container-id", "iCloud.com.example.app", "--environment", "production", "--file", "/tmp/schema.ckdb"}
	if !slices.Equal(gotArgs, wantValidate) {
		t.Fatalf("validate args = %v, want %v", gotArgs, wantValidate)
	}

	if _, err := ImportSchema(context.Background(), "TEAM123", "iCloud.com.example.app", "development", "/tmp/schema.ckdb", true, "secret-mgmt-tok"); err != nil {
		t.Fatalf("ImportSchema() error = %v", err)
	}
	wantImport := []string{"import-schema", "--team-id", "TEAM123", "--container-id", "iCloud.com.example.app", "--environment", "development", "--file", "/tmp/schema.ckdb", "--validate"}
	if !slices.Equal(gotArgs, wantImport) {
		t.Fatalf("import args = %v, want %v", gotArgs, wantImport)
	}
}

func TestImportSchemaGuardsProductionAndReadOnly(t *testing.T) {
	called := false
	restore := SetRunCKToolForTesting(func(ctx context.Context, args, environment []string, stdin io.Reader, stdout, stderr io.Writer) error {
		called = true
		return nil
	})
	t.Cleanup(restore)

	if _, err := ImportSchema(context.Background(), "TEAM123", "iCloud.com.example.app", "production", "/tmp/schema.ckdb", false, "tok"); err == nil || !strings.Contains(err.Error(), "development") {
		t.Fatalf("ImportSchema(production) error = %v, want development-only error", err)
	}
	if called {
		t.Fatal("cktool must not be invoked for production import")
	}

	t.Setenv("ASC_READ_ONLY", "1")
	if _, err := ImportSchema(context.Background(), "TEAM123", "iCloud.com.example.app", "development", "/tmp/schema.ckdb", false, "tok"); !errors.Is(err, readonly.ErrRefused) {
		t.Fatalf("ImportSchema() under read-only mode error = %v, want ErrRefused", err)
	}
	if called {
		t.Fatal("cktool must not be invoked under read-only mode")
	}
}
