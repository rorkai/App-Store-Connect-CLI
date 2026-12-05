package cloudkit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// Lint warning codes.
const (
	WarningRecordIDNotQueryable  = "recordIdNotQueryable"
	WarningReferenceNotQueryable = "referenceNotQueryable"
	WarningRecordTypeLimit       = "recordTypeLimit"
)

// MaxRecordTypes is the number of record types a container can hold.
const MaxRecordTypes = 250

const recordTypeWarnAt = 200

// LintSchema lists problems Apple accepts but that break common use of the
// schema: record types whose ___recordID is not QUERYABLE, which fail
// queries without a filter; REFERENCE fields that are not QUERYABLE, which
// can't be used to find the records that point at a parent; and containers
// near the record type limit.
func LintSchema(content string) []asc.CloudKitSchemaWarning {
	m := parseSchema(content)
	warnings := []asc.CloudKitSchemaWarning{}
	for _, name := range sortedKeys(m.recordTypes) {
		fields := m.recordTypes[name]
		// Every container has the system Users type, and apps rarely list it.
		if name != "Users" && !slices.Contains(fields["___recordID"].options, "QUERYABLE") {
			warnings = append(warnings, asc.CloudKitSchemaWarning{
				RecordType: name, Field: "___recordID", Code: WarningRecordIDNotQueryable,
				Message: `queries without a filter fail; add "___recordID" REFERENCE QUERYABLE`,
			})
		}
		for _, field := range sortedKeys(fields) {
			f := fields[field]
			if !strings.HasPrefix(field, "___") && f.typ == "REFERENCE" && !slices.Contains(f.options, "QUERYABLE") {
				warnings = append(warnings, asc.CloudKitSchemaWarning{
					RecordType: name, Field: field, Code: WarningReferenceNotQueryable,
					Message: "records can't be queried by this reference; add QUERYABLE if you look up children by parent",
				})
			}
		}
	}
	if count := len(m.recordTypes); count >= recordTypeWarnAt {
		coreData := 0
		for name := range m.recordTypes {
			if strings.HasPrefix(name, "CD_") {
				coreData++
			}
		}
		warnings = append(warnings, asc.CloudKitSchemaWarning{
			Code:    WarningRecordTypeLimit,
			Message: fmt.Sprintf("%d of %d record types used, %d of them Core Data (CD_) types; remove unused record types before reaching the limit", count, MaxRecordTypes, coreData),
		})
	}
	return warnings
}

// summarize describes result's changes in one line, in terms of what the
// target lacks or has extra.
func summarize(result asc.CloudKitSchemaDiffResult, toIsProduction bool) string {
	if !result.HasChanges {
		return fmt.Sprintf("%s and %s schemas match", result.From, result.To)
	}
	counts := map[string]int{}
	for _, c := range result.Changes {
		counts[c.Kind]++
	}
	list := func(kinds ...string) string {
		nouns := map[string][2]string{
			ChangeRecordTypeAdded: {"record type", "record types"}, ChangeRecordTypeRemoved: {"record type", "record types"},
			ChangeFieldAdded: {"field", "fields"}, ChangeFieldRemoved: {"field", "fields"},
			ChangeIndexAdded: {"index", "indexes"}, ChangeIndexRemoved: {"index", "indexes"},
			ChangeRoleAdded: {"role", "roles"}, ChangeRoleRemoved: {"role", "roles"},
		}
		var parts []string
		for _, kind := range kinds {
			if n := counts[kind]; n > 0 {
				parts = append(parts, plural(n, nouns[kind][0], nouns[kind][1]))
			}
		}
		switch len(parts) {
		case 0:
			return ""
		case 1:
			return parts[0]
		}
		return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
	}
	var clauses []string
	if missing := list(ChangeRecordTypeAdded, ChangeFieldAdded, ChangeIndexAdded, ChangeRoleAdded); missing != "" {
		clauses = append(clauses, fmt.Sprintf("%s is missing %s", result.To, missing))
	}
	if extra := list(ChangeRecordTypeRemoved, ChangeFieldRemoved, ChangeIndexRemoved, ChangeRoleRemoved); extra != "" {
		clauses = append(clauses, fmt.Sprintf("%s lacks %s that %s has", result.From, extra, result.To))
	}
	if n := counts[ChangeFieldTypeChanged]; n > 0 {
		clauses = append(clauses, plural(n, "field type change", "field type changes"))
	}
	if n := counts[ChangePermissionsChanged]; n > 0 {
		clauses = append(clauses, plural(n, "permission change", "permission changes"))
	}
	if n := counts[ChangeUnknown]; n > 0 {
		clauses = append(clauses, plural(n, "change asc cannot read", "changes asc cannot read"))
	}
	summary := strings.Join(clauses, "; ")
	if toIsProduction {
		summary += fmt.Sprintf("; %d breaking", len(result.BreakingChanges))
	}
	return summary
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
