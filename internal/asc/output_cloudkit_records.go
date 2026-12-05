package asc

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// CloudKit record backends reported in receipts.
const (
	// CloudKitBackendWebServices is CloudKit Web Services signed with a
	// server-to-server key. It reaches only the public database.
	CloudKitBackendWebServices = "webServices"
	// CloudKitBackendUserToken is Apple's CloudKit database API on
	// api.icloud.apple.com with a CloudKit user token.
	CloudKitBackendUserToken = "userToken"
)

// CloudKitRecordOperation is one write chosen for a record.
type CloudKitRecordOperation struct {
	OperationType   string `json:"operationType"`
	RecordName      string `json:"recordName"`
	RecordType      string `json:"recordType,omitempty"`
	RecordChangeTag string `json:"recordChangeTag,omitempty"`
}

// CloudKitRecordFailure is a record whose operation did not succeed.
type CloudKitRecordFailure struct {
	RecordName      string `json:"recordName"`
	OperationType   string `json:"operationType"`
	ServerErrorCode string `json:"serverErrorCode,omitempty"`
	Reason          string `json:"reason"`
}

// CloudKitRecordsUpsertResult is the receipt of asc cloudkit records upsert,
// or its plan with --dry-run. Created and Updated count planned operations on
// a dry run and succeeded operations otherwise. Skipped counts records whose
// fields already hold the file's values; asc sends nothing for them. A request CloudKit rejected
// with a 4xx status applied none of its operations, so each one is a failure;
// after a transport error, timeout or 5xx their outcome is unknown and
// NotConfirmed counts them. NotSent counts operations never sent. Batches
// counts write requests: up to 200 records each on Web Services, one record
// each with a user token.
type CloudKitRecordsUpsertResult struct {
	Backend          string                    `json:"backend"`
	Container        string                    `json:"container"`
	Environment      string                    `json:"environment"`
	Database         string                    `json:"database"`
	Zone             string                    `json:"zone"`
	DryRun           bool                      `json:"dryRun"`
	Force            bool                      `json:"force"`
	Total            int                       `json:"total"`
	Created          int                       `json:"created"`
	Updated          int                       `json:"updated"`
	Skipped          int                       `json:"skipped"`
	Failed           int                       `json:"failed"`
	NotConfirmed     int                       `json:"notConfirmed"`
	NotSent          int                       `json:"notSent"`
	Batches          int                       `json:"batches"`
	BatchesCompleted int                       `json:"batchesCompleted"`
	Operations       []CloudKitRecordOperation `json:"operations"`
	Records          []json.RawMessage         `json:"records,omitempty"`
	Failures         []CloudKitRecordFailure   `json:"failures,omitempty"`
	Error            string                    `json:"error,omitempty"`
}

// CloudKitRecordsDeleteResult is the receipt of asc cloudkit records delete,
// or its plan with --dry-run. Matched counts the records that exist or match
// the query; on a dry run nothing is deleted. RecordNames lists the matched
// records when the backend reports their names: Apple's deletion query with a
// user token reports only counts.
type CloudKitRecordsDeleteResult struct {
	Backend      string                  `json:"backend"`
	Container    string                  `json:"container"`
	Environment  string                  `json:"environment"`
	Database     string                  `json:"database"`
	Zone         string                  `json:"zone"`
	RecordType   string                  `json:"recordType,omitempty"`
	DryRun       bool                    `json:"dryRun"`
	Matched      int                     `json:"matched"`
	Deleted      int                     `json:"deleted"`
	Failed       int                     `json:"failed"`
	NotConfirmed int                     `json:"notConfirmed"`
	NotSent      int                     `json:"notSent"`
	RecordNames  []string                `json:"recordNames,omitempty"`
	Failures     []CloudKitRecordFailure `json:"failures,omitempty"`
	Error        string                  `json:"error,omitempty"`
}

// CloudKitZoneDeleteResult is the receipt of asc cloudkit zones delete.
type CloudKitZoneDeleteResult struct {
	Container   string `json:"container"`
	Environment string `json:"environment"`
	Database    string `json:"database"`
	Zone        string `json:"zone"`
	Deleted     bool   `json:"deleted"`
}

func cloudKitFailureRows(failures []CloudKitRecordFailure) ([]string, [][]string) {
	rows := make([][]string, 0, len(failures))
	for _, f := range failures {
		rows = append(rows, []string{f.RecordName, f.OperationType, f.ServerErrorCode, f.Reason})
	}
	return []string{"Record Name", "Operation", "Code", "Reason"}, rows
}

func cloudKitRecordsUpsertTables(r *CloudKitRecordsUpsertResult, render func([]string, [][]string)) error {
	render([]string{"Backend", "Container", "Environment", "Database", "Zone", "Dry Run", "Total", "Created", "Updated", "Skipped", "Failed", "Not Confirmed", "Not Sent", "Batches Completed"},
		[][]string{{
			r.Backend, r.Container, r.Environment, r.Database, r.Zone, strconv.FormatBool(r.DryRun),
			strconv.Itoa(r.Total), strconv.Itoa(r.Created), strconv.Itoa(r.Updated), strconv.Itoa(r.Skipped), strconv.Itoa(r.Failed),
			strconv.Itoa(r.NotConfirmed), strconv.Itoa(r.NotSent), fmt.Sprintf("%d/%d", r.BatchesCompleted, r.Batches),
		}})
	if len(r.Operations) > 0 {
		written := make(map[string]string, len(r.Records))
		for _, raw := range r.Records {
			var record struct {
				RecordName      string `json:"recordName"`
				RecordChangeTag string `json:"recordChangeTag"`
			}
			if json.Unmarshal(raw, &record) == nil && record.RecordChangeTag != "" {
				written[record.RecordName] = record.RecordChangeTag
			}
		}
		rows := make([][]string, 0, len(r.Operations))
		for _, op := range r.Operations {
			tag := op.RecordChangeTag
			if after, ok := written[op.RecordName]; ok {
				tag = after
			}
			rows = append(rows, []string{op.RecordName, op.RecordType, op.OperationType, tag})
		}
		render([]string{"Record Name", "Record Type", "Operation", "Change Tag"}, rows)
	}
	if len(r.Failures) > 0 {
		render(cloudKitFailureRows(r.Failures))
	}
	return nil
}

func cloudKitRecordsDeleteTables(r *CloudKitRecordsDeleteResult, render func([]string, [][]string)) error {
	render([]string{"Backend", "Container", "Environment", "Database", "Zone", "Dry Run", "Matched", "Deleted", "Failed", "Not Confirmed", "Not Sent"},
		[][]string{{
			r.Backend, r.Container, r.Environment, r.Database, r.Zone, strconv.FormatBool(r.DryRun),
			strconv.Itoa(r.Matched), strconv.Itoa(r.Deleted), strconv.Itoa(r.Failed),
			strconv.Itoa(r.NotConfirmed), strconv.Itoa(r.NotSent),
		}})
	if len(r.Failures) > 0 {
		render(cloudKitFailureRows(r.Failures))
	}
	return nil
}

func cloudKitZoneDeleteRows(r *CloudKitZoneDeleteResult) ([]string, [][]string) {
	return []string{"Container", "Environment", "Database", "Zone", "Deleted"},
		[][]string{{r.Container, r.Environment, r.Database, r.Zone, strconv.FormatBool(r.Deleted)}}
}
