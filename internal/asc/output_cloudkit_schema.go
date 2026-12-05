package asc

import (
	"fmt"
	"io"
	"strconv"
)

// CloudKitSchemaExportResult is the receipt of asc cloudkit schema export --out.
type CloudKitSchemaExportResult struct {
	Container   string `json:"container"`
	Environment string `json:"environment"`
	Out         string `json:"out"`
	Bytes       int    `json:"bytes"`
}

// CloudKitSchemaValidateResult is the result of asc cloudkit schema validate
// for a schema Apple accepted.
type CloudKitSchemaValidateResult struct {
	Container   string `json:"container"`
	Environment string `json:"environment"`
	File        string `json:"file"`
	Valid       bool   `json:"valid"`
	// Warnings lint the file.
	Warnings []CloudKitSchemaWarning `json:"warnings"`
}

// CloudKitSchemaImportResult is the receipt, or with --dry-run the plan, of
// asc cloudkit schema import. Removed lists what development has that the
// file removes or redefines.
type CloudKitSchemaImportResult struct {
	Container   string                  `json:"container"`
	Environment string                  `json:"environment"`
	File        string                  `json:"file"`
	DryRun      bool                    `json:"dryRun,omitempty"`
	Imported    bool                    `json:"imported"`
	Removed     []CloudKitSchemaChange  `json:"removed"`
	Warnings    []CloudKitSchemaWarning `json:"warnings"`
}

// CloudKitSchemaResetResult is the plan, and with --confirm the receipt, of
// asc cloudkit schema reset. SchemaChanges lists what replacing the
// development schema with production's changes in development.
type CloudKitSchemaResetResult struct {
	Container     string                 `json:"container"`
	Environment   string                 `json:"environment"`
	Deletes       string                 `json:"deletes"`
	SchemaChanges []CloudKitSchemaChange `json:"schemaChanges"`
	Reset         bool                   `json:"reset"`
}

// CloudKitSchemaDiffResult lists what applying the From schema to the To
// schema would change. Changes lists every difference; BreakingChanges, set
// only when To is production, lists those Apple refuses or that drop data or
// indexes.
type CloudKitSchemaDiffResult struct {
	Container          string                 `json:"container"`
	From               string                 `json:"from"`
	To                 string                 `json:"to"`
	Summary            string                 `json:"summary"`
	HasChanges         bool                   `json:"hasChanges"`
	AddedLines         int                    `json:"addedLines"`
	RemovedLines       int                    `json:"removedLines"`
	RecordTypesAdded   []string               `json:"recordTypesAdded,omitempty"`
	RecordTypesRemoved []string               `json:"recordTypesRemoved,omitempty"`
	RecordTypesChanged []string               `json:"recordTypesChanged,omitempty"`
	Changes            []CloudKitSchemaChange `json:"changes"`
	BreakingChanges    []CloudKitSchemaChange `json:"breakingChanges,omitzero"`
	// Warnings lint the From schema.
	Warnings    []CloudKitSchemaWarning `json:"warnings"`
	UnifiedDiff string                  `json:"unifiedDiff"`
}

// CloudKitSchemaWarning is a lint finding Apple accepts but that breaks
// common use of the schema.
type CloudKitSchemaWarning struct {
	RecordType string `json:"recordType,omitempty"`
	Field      string `json:"field,omitempty"`
	Code       string `json:"code"`
	Message    string `json:"message"`
}

// CloudKitSchemaChange is one difference between two schemas. Severity is
// "breaking" or "nonBreaking".
type CloudKitSchemaChange struct {
	RecordType string `json:"recordType,omitempty"`
	Field      string `json:"field,omitempty"`
	Kind       string `json:"kind"`
	Severity   string `json:"severity"`
	Detail     string `json:"detail"`
}

func cloudKitSchemaExportRows(r *CloudKitSchemaExportResult) ([]string, [][]string) {
	return []string{"Container", "Environment", "Out", "Bytes"},
		[][]string{{r.Container, r.Environment, r.Out, strconv.Itoa(r.Bytes)}}
}

func cloudKitSchemaValidateRows(r *CloudKitSchemaValidateResult) ([]string, [][]string) {
	return []string{"Container", "Environment", "File", "Valid", "Warnings"},
		[][]string{{r.Container, r.Environment, r.File, strconv.FormatBool(r.Valid), strconv.Itoa(len(r.Warnings))}}
}

func cloudKitSchemaImportTables(w io.Writer, r *CloudKitSchemaImportResult, render func([]string, [][]string)) error {
	render([]string{"Container", "Environment", "File", "Dry Run", "Imported", "Removed"},
		[][]string{{r.Container, r.Environment, r.File, strconv.FormatBool(r.DryRun), strconv.FormatBool(r.Imported), strconv.Itoa(len(r.Removed))}})
	return renderCloudKitSchemaChanges(w, r.Removed, render)
}

func cloudKitSchemaResetTables(w io.Writer, r *CloudKitSchemaResetResult, render func([]string, [][]string)) error {
	render([]string{"Container", "Environment", "Deletes", "Reset"},
		[][]string{{r.Container, r.Environment, r.Deletes, strconv.FormatBool(r.Reset)}})
	return renderCloudKitSchemaChanges(w, r.SchemaChanges, render)
}

func renderCloudKitSchemaChanges(w io.Writer, changes []CloudKitSchemaChange, render func([]string, [][]string)) error {
	if len(changes) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	rows := make([][]string, 0, len(changes))
	for _, c := range changes {
		rows = append(rows, []string{c.RecordType, c.Field, c.Kind, c.Severity, c.Detail})
	}
	render([]string{"Record Type", "Field", "Change", "Severity", "Detail"}, rows)
	return nil
}

func cloudKitSchemaDiffTables(w io.Writer, r *CloudKitSchemaDiffResult, render func([]string, [][]string)) error {
	if _, err := fmt.Fprintf(w, "%s\n\n", r.Summary); err != nil {
		return err
	}
	render([]string{"Container", "From", "To", "Changes", "Breaking Changes", "Warnings"},
		[][]string{{r.Container, r.From, r.To, strconv.Itoa(len(r.Changes)), strconv.Itoa(len(r.BreakingChanges)), strconv.Itoa(len(r.Warnings))}})
	if err := renderCloudKitSchemaChanges(w, r.Changes, render); err != nil {
		return err
	}
	if r.UnifiedDiff != "" {
		if _, err := fmt.Fprintf(w, "\n%s", SanitizeTerminalTextPreservingNewlines(r.UnifiedDiff)); err != nil {
			return err
		}
	}
	return nil
}
