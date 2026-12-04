package cloudkit

import (
	"context"
	"errors"
	"fmt"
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

	res, err := DiffSchemas(context.Background(), "development", "production", from, to)
	if err != nil {
		t.Fatalf("DiffSchemas() error = %v", err)
	}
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

	identical, err := DiffSchemas(context.Background(), "development", "production", to, to)
	if err != nil {
		t.Fatalf("DiffSchemas(identical) error = %v", err)
	}
	if identical.HasChanges || identical.AddedLines != 0 || identical.RemovedLines != 0 || identical.UnifiedDiff != "" {
		t.Fatalf("identical diff = %+v, want empty diff", identical)
	}
}

func TestDiffSchemasRecordTypeSummaryIgnoresCommentsAndQuotes(t *testing.T) {
	for _, tc := range []struct {
		name        string
		from, to    string
		wantChanged []string
		wantRemoved []string
	}{
		{
			name:        "open paren in comment",
			from:        "RECORD TYPE A (\n  // legacy (see notes\n  a STRING\n);\nRECORD TYPE B (\n  b STRING\n);",
			to:          "RECORD TYPE A (\n  // legacy (see notes\n  a STRING\n);\nRECORD TYPE B (\n  b INT64\n);",
			wantChanged: []string{"B"},
		},
		{
			name:        "close paren in comment",
			from:        "RECORD TYPE A (\n  // ) done\n  name STRING\n);",
			to:          "RECORD TYPE A (\n  // ) done\n  name INT64\n);",
			wantChanged: []string{"A"},
		},
		{
			name:        "dash comments",
			from:        "RECORD TYPE A (\n  -- see (notes\n  a STRING\n);\nRECORD TYPE B (\n  b STRING\n);",
			to:          "RECORD TYPE A (\n  -- ) other note\n  a STRING\n);\nRECORD TYPE B (\n  b INT64\n);",
			wantChanged: []string{"B"},
		},
		{
			name: "block comments",
			from: "/* RECORD TYPE Old ( x STRING ); */\nRECORD TYPE A (\n  /* name ( */ a STRING\n);",
			to:   "RECORD TYPE A (\n  a STRING /* ) */\n);",
		},
		{
			name:        "quoted names",
			from:        "RECORD TYPE \"My Type\" ( a STRING );\nRECORD TYPE \"My Other\" ( a STRING );",
			to:          "RECORD TYPE \"My Type\" ( a INT64 );",
			wantChanged: []string{"My Type"},
			wantRemoved: []string{"My Other"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := DiffSchemas(context.Background(), "from", "to", tc.from, tc.to)
			if err != nil {
				t.Fatalf("DiffSchemas() error = %v", err)
			}
			if !slices.Equal(res.RecordTypesChanged, tc.wantChanged) || !slices.Equal(res.RecordTypesRemoved, tc.wantRemoved) || len(res.RecordTypesAdded) != 0 {
				t.Fatalf("added=%v removed=%v changed=%v, want removed=%v changed=%v", res.RecordTypesAdded, res.RecordTypesRemoved, res.RecordTypesChanged, tc.wantRemoved, tc.wantChanged)
			}
		})
	}
}

func TestDiffSchemasEmptySideHunkHeader(t *testing.T) {
	res, err := DiffSchemas(context.Background(), "from", "to", "", "a\nb\n")
	if err != nil {
		t.Fatalf("DiffSchemas() error = %v", err)
	}
	if want := "--- from\n+++ to\n@@ -0,0 +1,2 @@\n+a\n+b\n"; res.UnifiedDiff != want {
		t.Fatalf("UnifiedDiff = %q, want %q", res.UnifiedDiff, want)
	}
}

func TestDiffSchemasStopsWhenContextIsCanceled(t *testing.T) {
	const totalLines = 20000
	fromLines := make([]string, totalLines)
	toLines := make([]string, totalLines)
	for i := range fromLines {
		fromLines[i] = fmt.Sprintf("  field_%05d STRING,", i)
		toLines[i] = fmt.Sprintf("  other_%05d INT64,", i)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := DiffSchemas(ctx, "from", "to", strings.Join(fromLines, "\n"), strings.Join(toLines, "\n"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("DiffSchemas() error = %v, want context.Canceled", err)
	}
}
