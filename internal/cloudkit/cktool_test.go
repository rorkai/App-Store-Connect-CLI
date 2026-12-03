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

func TestCKToolTokensPassedViaEnvOnlyAndGuardsEnforced(t *testing.T) {
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ambient-should-be-replaced")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY", "should-be-stripped")
	t.Setenv("ASC_PRIVATE_KEY_B64", "asc-secret-should-be-stripped")

	var seenArgs [][]string
	var seenEnvs [][]string
	restore := SetRunCKToolForTesting(func(_ context.Context, args, environment []string, _ io.Reader, stdout, _ io.Writer) error {
		seenArgs = append(seenArgs, append([]string(nil), args...))
		seenEnvs = append(seenEnvs, append([]string(nil), environment...))
		switch args[0] {
		case "export-schema":
			_, _ = io.WriteString(stdout, "DEFINE SCHEMA\nRECORD TYPE Item (\n  title STRING,\n);\n")
		case "query-records":
			if slices.Contains(args, "--continuation-token") {
				_, _ = io.WriteString(stdout, `{"records":[{"recordName":"r2","recordType":"Item"}]}`)
			} else {
				_, _ = io.WriteString(stdout, `{"records":[{"recordName":"r1","recordType":"Item"}],"continuationToken":"next-2"}`)
			}
		}
		return nil
	})
	defer restore()

	out, err := ExportSchema(context.Background(), "TEAM1", "iCloud.com.example.app", "development", "mgmt-secret-123")
	if err != nil {
		t.Fatalf("ExportSchema() error: %v", err)
	}
	if !strings.Contains(string(out), "RECORD TYPE Item") {
		t.Fatalf("unexpected ExportSchema output: %q", string(out))
	}
	if slices.Contains(seenArgs[0], "--token") || slices.Contains(seenArgs[0], "mgmt-secret-123") {
		t.Fatalf("token leaked into cktool argv: %v", seenArgs[0])
	}
	if !slices.Contains(seenEnvs[0], "CLOUDKIT_MANAGEMENT_TOKEN=mgmt-secret-123") {
		t.Fatalf("missing CLOUDKIT_MANAGEMENT_TOKEN in child env")
	}
	if slices.Contains(seenEnvs[0], "CLOUDKIT_MANAGEMENT_TOKEN=ambient-should-be-replaced") ||
		slices.Contains(seenEnvs[0], "ASC_CLOUDKIT_PRIVATE_KEY=should-be-stripped") ||
		slices.Contains(seenEnvs[0], "ASC_PRIVATE_KEY_B64=asc-secret-should-be-stripped") {
		t.Fatalf("sensitive credentials were not scrubbed from child env")
	}

	if _, err := ImportSchema(context.Background(), "TEAM1", "iCloud.com.example.app", "production", "schema.ckdb", false, "mgmt"); err == nil || !strings.Contains(err.Error(), "development") {
		t.Fatalf("expected production rejection, got %v", err)
	}

	t.Setenv(readonly.EnvVar, "1")
	if _, err := ImportSchema(context.Background(), "TEAM1", "iCloud.com.example.app", "development", "schema.ckdb", false, "mgmt"); !errors.Is(err, readonly.ErrRefused) {
		t.Fatalf("expected readonly.ErrRefused, got %v", err)
	}
	t.Setenv(readonly.EnvVar, "")

	res, err := QueryRecordsCKTool(context.Background(), CKToolQueryRequest{
		TeamID:      "TEAM1",
		Container:   "iCloud.com.example.app",
		Environment: "development",
		Database:    "private",
		RecordType:  "Item",
		Paginate:    true,
	}, "user-secret-456")
	if err != nil {
		t.Fatalf("QueryRecordsCKTool() error: %v", err)
	}
	if res.Count != 2 || res.PagesFetched != 2 || res.HasMore {
		t.Fatalf("unexpected QueryRecordsCKTool result: %+v", res)
	}
}

func TestDiffSchemasSummaryAndDeterministicUnifiedDiff(t *testing.T) {
	from := "DEFINE SCHEMA\nRECORD TYPE Existing (\n  name STRING,\n);\nRECORD TYPE Removed (\n  id STRING,\n);\n"
	to := "DEFINE SCHEMA\nRECORD TYPE Existing (\n  name STRING,\n  count INT64,\n);\nRECORD TYPE Added (\n  title STRING,\n);\n"

	diff := DiffSchemas("development", "production", from, to)
	if !diff.HasChanges || diff.AddedLines == 0 || diff.RemovedLines == 0 {
		t.Fatalf("expected changes in diff: %+v", diff)
	}
	if !slices.Equal(diff.RecordTypesAdded, []string{"Added"}) ||
		!slices.Equal(diff.RecordTypesRemoved, []string{"Removed"}) ||
		!slices.Equal(diff.RecordTypesChanged, []string{"Existing"}) {
		t.Fatalf("unexpected record type summary: %+v", diff)
	}
	if !strings.Contains(diff.UnifiedDiff, "--- development\n+++ production\n") {
		t.Fatalf("missing unified diff header: %q", diff.UnifiedDiff)
	}

	identical := DiffSchemas("development", "production", from, strings.ReplaceAll(from, "\n", "\r\n"))
	if identical.HasChanges || identical.UnifiedDiff != "" {
		t.Fatalf("expected CRLF-only difference to report no changes: %+v", identical)
	}
}
