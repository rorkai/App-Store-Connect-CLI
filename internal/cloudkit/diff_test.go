package cloudkit

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestDiffSchemasRecordTypesAndUnifiedHunks(t *testing.T) {
	from := strings.Join([]string{
		"DEFINE SCHEMA",
		"RECORD TYPE Article (",
		"  title STRING,",
		"  body STRING",
		");",
		"RECORD TYPE Legacy (",
		"  oldField INT64",
		");",
	}, "\r\n") + "\r\n"

	to := strings.Join([]string{
		"DEFINE SCHEMA",
		"RECORD TYPE Article (",
		"  title STRING,",
		"  body STRING,",
		"  published INT64",
		");",
		"RECORD TYPE Comment (",
		"  text STRING",
		");",
	}, "\n") + "\n"

	res := DiffSchemas("development", "production", from, to)
	if !res.HasChanges {
		t.Fatal("HasChanges = false, want true")
	}
	if !slices.Equal(res.RecordTypesAdded, []string{"Comment"}) {
		t.Fatalf("RecordTypesAdded = %v, want [Comment]", res.RecordTypesAdded)
	}
	if !slices.Equal(res.RecordTypesRemoved, []string{"Legacy"}) {
		t.Fatalf("RecordTypesRemoved = %v, want [Legacy]", res.RecordTypesRemoved)
	}
	if !slices.Equal(res.RecordTypesChanged, []string{"Article"}) {
		t.Fatalf("RecordTypesChanged = %v, want [Article]", res.RecordTypesChanged)
	}
	if !strings.Contains(res.UnifiedDiff, "--- development\n+++ production\n") {
		t.Fatalf("missing diff header:\n%s", res.UnifiedDiff)
	}
	if !strings.Contains(res.UnifiedDiff, "+  published INT64\n") || !strings.Contains(res.UnifiedDiff, "-RECORD TYPE Legacy (\n") {
		t.Fatalf("unexpected unified diff:\n%s", res.UnifiedDiff)
	}

	identical := DiffSchemas("development", "production", to, to)
	if identical.HasChanges || identical.AddedLines != 0 || identical.RemovedLines != 0 || identical.UnifiedDiff != "" {
		t.Fatalf("identical diff = %+v, want empty diff", identical)
	}
}

func TestDiffSchemasLinearSpaceOnLargeSchemas(t *testing.T) {
	const totalLines = 5000
	fromLines := make([]string, totalLines)
	toLines := make([]string, totalLines)
	for i := 0; i < totalLines; i++ {
		line := fmt.Sprintf("  field_%04d STRING,", i)
		fromLines[i] = line
		toLines[i] = line
	}
	toLines[500] = "  field_0500 INT64,"
	toLines[2500] = "  field_2500 DOUBLE,"
	toLines[4500] = "  field_4500 BYTES,"

	from := strings.Join(fromLines, "\n")
	to := strings.Join(toLines, "\n")

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	res := DiffSchemas("from", "to", from, to)
	runtime.ReadMemStats(&after)

	if !res.HasChanges || res.AddedLines != 3 || res.RemovedLines != 3 {
		t.Fatalf("diff counts = (has=%v, +%d, -%d), want (true, +3, -3)", res.HasChanges, res.AddedLines, res.RemovedLines)
	}
	allocated := after.TotalAlloc - before.TotalAlloc
	const maxExpectedBytes = 32 << 20
	if allocated > maxExpectedBytes {
		t.Fatalf("DiffSchemas allocated %d bytes for %d-line input, want <= %d (linear space)", allocated, totalLines, maxExpectedBytes)
	}
}
