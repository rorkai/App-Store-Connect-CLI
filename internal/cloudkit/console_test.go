package cloudkit

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Operations follow the live body of GET .../schema/diff for a QUERYABLE
// index added to an existing field.
const consoleTestSchema = "DEFINE SCHEMA\n\n    RECORD TYPE Note (\n        body            STRING,\n        GRANT READ TO \"_world\"\n    );\n"

func TestSchemaDiffPlanReportsEveryOperation(t *testing.T) {
	update := func(rest string) string {
		return `{"developmentSchemaUUID":"dev","productionSchemaUUID":"prod","isDeployedToProd":true,"roleOperations":[],"recordTypeOperations":[{"operationType":"UPDATE","recordIdType":"stringType","recordTypeName":"Note",` + rest + `}]}`
	}
	indexAdd := `{"isQueryable":true,"isSearchable":false,"isSortable":false,"isUserCreated":true,"name":"body","operationType":"UPDATE","simpleIndexes":[{"index":"QUERYABLE","operationType":"CREATE"}],"type":"stringType"`
	for _, tc := range []struct {
		name string
		body string
		want []string
	}{
		{
			name: "index added to an existing field",
			body: update(`"fields":[` + indexAdd + `}],"indexes":[{"index":{"type":"basic","fieldName":"body","indexType":"QUERYABLE","name":"_basicIndex_body:QUERYABLE"},"name":"_basicIndex_body:QUERYABLE","operationType":"CREATE"}],"roles":[]`),
			want: []string{"indexAdded Note.body nonBreaking"},
		},
		{
			name: "unknown record type operation",
			body: `{"developmentSchemaUUID":"dev","recordTypeOperations":[{"operationType":"RENAME","recordTypeName":"Note"}],"roleOperations":[]}`,
			want: []string{"unknown Note breaking"},
		},
		{
			name: "update with no children",
			body: update(`"fields":[],"indexes":[],"roles":[]`),
			want: []string{"unknown Note breaking"},
		},
		{
			name: "unread key beside a recognised field change",
			body: update(`"fields":[{"name":"x","operationType":"CREATE","type":"stringType","simpleIndexes":[]}],"indexes":[],"roles":[],"someNewOps":[{}]`),
			want: []string{"unknown Note breaking", "fieldAdded Note.x nonBreaking"},
		},
		{
			name: "unread key on an index-only field update",
			body: update(`"fields":[` + indexAdd + `,"isEncrypted":true}],"indexes":[],"roles":[]`),
			want: []string{"unknown Note.body breaking", "indexAdded Note.body nonBreaking"},
		},
		{
			name: "other operation arrays",
			body: `{"developmentSchemaUUID":"dev","recordTypeOperations":[],"roleOperations":[],"zoneOperations":[{}]}`,
			want: []string{"unknown breaking"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var diff SchemaDiff
			if err := json.Unmarshal([]byte(tc.body), &diff); err != nil {
				t.Fatal(err)
			}
			plan := diff.Plan(consoleTestSchema, consoleTestSchema)
			var got []string
			for _, c := range plan.Changes {
				got = append(got, strings.Join(strings.Fields(c.Kind+" "+strings.Trim(c.RecordType+"."+c.Field, ".")+" "+c.Severity), " "))
			}
			if !slices.Equal(got, tc.want) || !plan.HasChanges {
				t.Fatalf("changes = %q (hasChanges %v), want %q", got, plan.HasChanges, tc.want)
			}
		})
	}
}

func TestSchemaDiffRejectsBodiesThatWouldReadAsUpToDate(t *testing.T) {
	for _, body := range []string{
		`{}`,
		`{"diff":{"developmentSchemaUUID":"dev","recordTypeOperations":[{"operationType":"CREATE","recordTypeName":"Note"}]}}`,
		`{"developmentSchemaUUID":"dev","recordTypeOperations":{"Note":{"operationType":"CREATE"}},"roleOperations":[]}`,
		`{"developmentSchemaUUID":"dev","recordTypeOperations":[],"roleOperations":[],"zoneOperations":{"Shared":{}}}`,
	} {
		var diff SchemaDiff
		if err := json.Unmarshal([]byte(body), &diff); err == nil {
			t.Errorf("Unmarshal(%s) = %+v, want an error", body, diff)
		}
	}
}
