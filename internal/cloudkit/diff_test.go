package cloudkit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestDiffSchemasMatchesAppleExportOfTheSameSchema(t *testing.T) {
	// What a developer writes, and what Apple's schema/export returns for it:
	// system fields filled in, fields and record types sorted, layout changed.
	file := `DEFINE SCHEMA
    // users
    RECORD TYPE Users (
        roles           LIST < INT64 >,
        GRANT READ, WRITE TO "_creator",
        GRANT READ TO "_world"
    );
    RECORD TYPE Note (
        "___recordID"   REFERENCE QUERYABLE,
        title           STRING SORTABLE QUERYABLE,
        GRANT READ TO "_world"
    );
`
	export := `DEFINE SCHEMA

    RECORD TYPE Note (
        "___createTime" TIMESTAMP,
        "___createdBy"  REFERENCE,
        "___etag"       STRING,
        "___modTime"    TIMESTAMP,
        "___modifiedBy" REFERENCE,
        "___recordID"   REFERENCE QUERYABLE,
        title           STRING QUERYABLE SORTABLE,
        GRANT READ TO "_world"
    );

    RECORD TYPE Users (
        "___createTime" TIMESTAMP,
        "___createdBy"  REFERENCE,
        "___etag"       STRING,
        "___modTime"    TIMESTAMP,
        "___modifiedBy" REFERENCE,
        "___recordID"   REFERENCE,
        roles           LIST<INT64>,
        GRANT WRITE, READ TO "_creator",
        GRANT READ TO "_world"
    );
`
	res, err := DiffSchemas(context.Background(), "schema.ckdb", "development", file, export, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.HasChanges || len(res.Changes) != 0 || res.UnifiedDiff != "" || res.Summary != "schema.ckdb and development schemas match" {
		t.Fatalf("diff = %+v, want no changes", res)
	}
}

func TestDiffSchemasListsEveryChangeWithSeverity(t *testing.T) {
	const production = `RECORD TYPE Users (
    roles LIST<INT64>,
    name STRING QUERYABLE,
    GRANT READ TO "_world"
);
RECORD TYPE Legacy ( note STRING );
`
	const development = `RECORD TYPE Users (
    roles LIST<STRING>,
    name STRING SEARCHABLE,
    email STRING,
    GRANT READ, WRITE TO "_world"
);
RECORD TYPE Note ( title STRING );
`
	want := []asc.CloudKitSchemaChange{
		{RecordType: "Legacy", Kind: ChangeRecordTypeRemoved, Detail: "record type only in the target schema"},
		{RecordType: "Note", Kind: ChangeRecordTypeAdded, Detail: "record type only in the source schema"},
		{RecordType: "Users", Field: "email", Kind: ChangeFieldAdded, Detail: "STRING"},
		{RecordType: "Users", Field: "name", Kind: ChangeIndexRemoved, Detail: "QUERYABLE"},
		{RecordType: "Users", Field: "name", Kind: ChangeIndexAdded, Detail: "SEARCHABLE"},
		{RecordType: "Users", Field: "roles", Kind: ChangeFieldTypeChanged, Detail: "LIST<INT64> -> LIST<STRING>"},
		{RecordType: "Users", Kind: ChangePermissionsChanged, Detail: "_world: READ -> READ, WRITE"},
	}
	breaking := map[string]bool{ChangeRecordTypeRemoved: true, ChangeIndexRemoved: true, ChangeFieldTypeChanged: true}
	for _, production2 := range []bool{false, true} {
		res, err := DiffSchemas(context.Background(), "development", "production", development, production, production2)
		if err != nil {
			t.Fatal(err)
		}
		for i := range want {
			want[i].Severity = SeverityNonBreaking
			if production2 && breaking[want[i].Kind] {
				want[i].Severity = SeverityBreaking
			}
		}
		if !slices.Equal(res.Changes, want) {
			t.Fatalf("production=%t changes = %+v, want %+v", production2, res.Changes, want)
		}
		if got := len(res.BreakingChanges); production2 && got != 3 || !production2 && res.BreakingChanges != nil {
			t.Fatalf("production=%t breakingChanges = %+v", production2, res.BreakingChanges)
		}
		wantSummary := "production is missing 1 record type, 1 field and 1 index; development lacks 1 record type and 1 index that production has; 1 field type change; 1 permission change"
		if production2 {
			wantSummary += "; 3 breaking"
		}
		if res.Summary != wantSummary {
			t.Fatalf("summary = %q, want %q", res.Summary, wantSummary)
		}
		if !slices.Equal(res.RecordTypesAdded, []string{"Note"}) || !slices.Equal(res.RecordTypesRemoved, []string{"Legacy"}) || !slices.Equal(res.RecordTypesChanged, []string{"Users"}) {
			t.Fatalf("record types added %v removed %v changed %v", res.RecordTypesAdded, res.RecordTypesRemoved, res.RecordTypesChanged)
		}
		if !strings.Contains(res.UnifiedDiff, "--- production\n+++ development\n") || !strings.Contains(res.UnifiedDiff, "+    RECORD TYPE Note (\n") || !strings.Contains(res.UnifiedDiff, "-    RECORD TYPE Legacy (\n") {
			t.Fatalf("unified diff:\n%s", res.UnifiedDiff)
		}
	}
}

func TestLintSchema(t *testing.T) {
	var many strings.Builder
	for i := range 201 {
		prefix := "T"
		if i < 150 {
			prefix = "CD_T"
		}
		fmt.Fprintf(&many, "RECORD TYPE %s%d ( \"___recordID\" REFERENCE QUERYABLE );\n", prefix, i)
	}
	for _, tc := range []struct {
		name   string
		schema string
		want   []asc.CloudKitSchemaWarning
	}{
		{
			name:   "queryable record IDs and references",
			schema: `RECORD TYPE Note ( "___recordID" REFERENCE QUERYABLE, owner REFERENCE QUERYABLE );`,
			want:   []asc.CloudKitSchemaWarning{},
		},
		{
			name:   "record ID and reference without QUERYABLE",
			schema: `RECORD TYPE Note ( owner REFERENCE, title STRING );`,
			want: []asc.CloudKitSchemaWarning{
				{RecordType: "Note", Field: "___recordID", Code: WarningRecordIDNotQueryable, Message: `queries without a filter fail; add "___recordID" REFERENCE QUERYABLE`},
				{RecordType: "Note", Field: "owner", Code: WarningReferenceNotQueryable, Message: "records can't be queried by this reference; add QUERYABLE if you look up children by parent"},
			},
		},
		{
			name:   "near the record type limit",
			schema: many.String(),
			want:   []asc.CloudKitSchemaWarning{{Code: WarningRecordTypeLimit, Message: "201 of 250 record types used, 150 of them Core Data (CD_) types; remove unused record types before reaching the limit"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := LintSchema(tc.schema); !slices.Equal(got, tc.want) {
				t.Fatalf("LintSchema() = %+v, want %+v", got, tc.want)
			}
		})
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
			from:        "RECORD TYPE \"My Type\" ( a INT64 );",
			to:          "RECORD TYPE \"My Type\" ( a STRING );\nRECORD TYPE \"My Other\" ( a STRING );",
			wantChanged: []string{"My Type"},
			wantRemoved: []string{"My Other"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := DiffSchemas(context.Background(), "from", "to", tc.from, tc.to, false)
			if err != nil {
				t.Fatalf("DiffSchemas() error = %v", err)
			}
			if !slices.Equal(res.RecordTypesChanged, tc.wantChanged) || !slices.Equal(res.RecordTypesRemoved, tc.wantRemoved) || len(res.RecordTypesAdded) != 0 {
				t.Fatalf("added=%v removed=%v changed=%v, want removed=%v changed=%v", res.RecordTypesAdded, res.RecordTypesRemoved, res.RecordTypesChanged, tc.wantRemoved, tc.wantChanged)
			}
		})
	}
}

func TestDiffSchemasIgnoresCommentedOutRoles(t *testing.T) {
	const exported = "CREATE ROLE Editor;\nCREATE ROLE \"A--B\";\nRECORD TYPE A (\n  a STRING\n);"
	for _, tc := range []struct {
		name, from string
		want       []string
	}{
		{name: "added in a comment", from: "/*\nCREATE ROLE Archived;\n*/\n// CREATE ROLE Old;\n" + exported},
		{name: "existing role commented out", from: strings.Replace(exported, "CREATE ROLE Editor;", "/*\nCREATE ROLE Editor;\n*/", 1), want: []string{ChangeRoleRemoved + " Editor"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := DiffSchemas(context.Background(), "from", "to", tc.from, exported, false)
			if err != nil {
				t.Fatalf("DiffSchemas() error = %v", err)
			}
			var got []string
			for _, change := range res.Changes {
				got = append(got, change.Kind+" "+change.Detail)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("changes = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDiffSchemasEmptySideHunkHeader(t *testing.T) {
	res, err := DiffSchemas(context.Background(), "from", "to", `RECORD TYPE A ( "___recordID" REFERENCE QUERYABLE )`, "", false)
	if err != nil {
		t.Fatalf("DiffSchemas() error = %v", err)
	}
	if !strings.HasPrefix(res.UnifiedDiff, "--- to\n+++ from\n@@ -0,0 +1,10 @@\n+DEFINE SCHEMA\n") {
		t.Fatalf("UnifiedDiff = %q", res.UnifiedDiff)
	}
}

func TestDiffSchemasStopsWhenContextIsCanceled(t *testing.T) {
	var from, to strings.Builder
	for i := range 20000 {
		fmt.Fprintf(&from, "RECORD TYPE A%05d ( a STRING );\n", i)
		fmt.Fprintf(&to, "RECORD TYPE B%05d ( b INT64 );\n", i)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := DiffSchemas(ctx, "from", "to", from.String(), to.String(), false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("DiffSchemas() error = %v, want context.Canceled", err)
	}
}

func TestBreakingChangesAgainstProduction(t *testing.T) {
	const production = `DEFINE SCHEMA
RECORD TYPE Article (
    "___createTime" TIMESTAMP SORTABLE,
    title           STRING QUERYABLE SEARCHABLE,
    views           INT64,
    tags            LIST<STRING>,
    GRANT READ, CREATE, WRITE TO "_creator",
    GRANT READ TO "_world"
);
RECORD TYPE Legacy (
    note STRING
);
`
	for _, tc := range []struct {
		name      string
		candidate string
		deployed  string
		want      []asc.CloudKitSchemaChange
	}{
		{
			name:      "additive changes and omitted system field are not breaking",
			candidate: "RECORD TYPE Article (\n \"___createTime\" TIMESTAMP SORTABLE,\n title STRING QUERYABLE SEARCHABLE SORTABLE,\n views INT64,\n tags LIST<STRING>,\n extra STRING,\n GRANT WRITE TO \"_creator\"\n);\nRECORD TYPE Legacy ( note STRING );\nRECORD TYPE New ( a STRING );",
		},
		{
			name:      "removed record type",
			candidate: "RECORD TYPE Article (\n \"___createTime\" TIMESTAMP SORTABLE,\n title STRING QUERYABLE SEARCHABLE,\n views INT64,\n tags LIST<STRING>\n);",
			want:      []asc.CloudKitSchemaChange{{RecordType: "Legacy", Kind: ChangeRecordTypeRemoved, Severity: SeverityBreaking, Detail: "record type only in the target schema"}},
		},
		{
			name:      "removed field",
			candidate: "RECORD TYPE Article (\n \"___createTime\" TIMESTAMP SORTABLE,\n title STRING QUERYABLE SEARCHABLE,\n tags LIST<STRING>\n);\nRECORD TYPE Legacy ( note STRING );",
			want:      []asc.CloudKitSchemaChange{{RecordType: "Article", Field: "views", Kind: ChangeFieldRemoved, Severity: SeverityBreaking, Detail: "field only in the target schema"}},
		},
		{
			name:      "changed field type",
			candidate: "RECORD TYPE Article (\n \"___createTime\" TIMESTAMP SORTABLE,\n title STRING QUERYABLE SEARCHABLE,\n views INT64,\n tags LIST<INT64>\n);\nRECORD TYPE Legacy ( note STRING );",
			want:      []asc.CloudKitSchemaChange{{RecordType: "Article", Field: "tags", Kind: ChangeFieldTypeChanged, Severity: SeverityBreaking, Detail: "LIST<STRING> -> LIST<INT64>"}},
		},
		{
			name:      "dropped indexes on user and system fields",
			candidate: "RECORD TYPE Article (\n title STRING QUERYABLE,\n views INT64,\n tags LIST<STRING>\n);\nRECORD TYPE Legacy ( note STRING );",
			want: []asc.CloudKitSchemaChange{
				{RecordType: "Article", Field: "___createTime", Kind: ChangeIndexRemoved, Severity: SeverityBreaking, Detail: "SORTABLE"},
				{RecordType: "Article", Field: "title", Kind: ChangeIndexRemoved, Severity: SeverityBreaking, Detail: "SEARCHABLE"},
			},
		},
		{
			name:      "comments around fields and a commented-out record type are not fields",
			candidate: "RECORD TYPE Article (\n \"___createTime\" TIMESTAMP SORTABLE,\n -- the headline\n title STRING QUERYABLE SEARCHABLE,\n /* c */ views INT64,\n tags LIST<STRING>\n);\nRECORD TYPE Legacy ( note STRING );\n/* RECORD TYPE Legacy ( other STRING ); */\n-- RECORD TYPE Article ( other STRING );",
		},
		{
			name:      "whitespace inside LIST angle brackets is not a type change",
			candidate: "RECORD TYPE Article (\n \"___createTime\" TIMESTAMP SORTABLE,\n title STRING QUERYABLE SEARCHABLE,\n views INT64,\n tags LIST < STRING >\n);\nRECORD TYPE Legacy ( note STRING );",
		},
		{
			name:      "bare NUMBER may gain PREFERRED AS but a set PREFERRED AS cannot change",
			deployed:  "RECORD TYPE Metric (\n n NUMBER,\n p NUMBER PREFERRED AS INT64\n);",
			candidate: "RECORD TYPE Metric (\n n NUMBER PREFERRED AS DOUBLE,\n p NUMBER PREFERRED AS DOUBLE\n);",
			want:      []asc.CloudKitSchemaChange{{RecordType: "Metric", Field: "p", Kind: ChangeFieldTypeChanged, Severity: SeverityBreaking, Detail: "NUMBER PREFERRED AS INT64 -> NUMBER PREFERRED AS DOUBLE"}},
		},
		{
			name:      "index dropped while NUMBER gains PREFERRED AS",
			deployed:  "RECORD TYPE Metric (\n n NUMBER QUERYABLE\n);",
			candidate: "RECORD TYPE Metric (\n n NUMBER PREFERRED AS DOUBLE\n);",
			want:      []asc.CloudKitSchemaChange{{RecordType: "Metric", Field: "n", Kind: ChangeIndexRemoved, Severity: SeverityBreaking, Detail: "QUERYABLE"}},
		},
		{
			name:      "system field retyped while production omits it",
			candidate: "RECORD TYPE Article (\n \"___createTime\" TIMESTAMP SORTABLE,\n \"___modTime\" STRING,\n title STRING QUERYABLE SEARCHABLE,\n views INT64,\n tags LIST<STRING>\n);\nRECORD TYPE Legacy ( note STRING );",
			want:      []asc.CloudKitSchemaChange{{RecordType: "Article", Field: "___modTime", Kind: ChangeFieldTypeChanged, Severity: SeverityBreaking, Detail: "TIMESTAMP -> STRING"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deployed := tc.deployed
			if deployed == "" {
				deployed = production
			}
			if got := BreakingChanges(tc.candidate, deployed); !slices.Equal(got, tc.want) {
				t.Fatalf("BreakingChanges() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
