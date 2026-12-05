package cloudkit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

const maxCellRunes = 40

// recordTable lays records out for table and markdown output: name, type and
// change tag, then one column per field (fields, or every field the records
// carry, sorted), then Error when a record or a missing name has one.
func recordTable(records []json.RawMessage, fields []string, missing []string) ([]string, [][]string, error) {
	summaries := make([]cloudkitcore.RecordSummary, 0, len(records))
	seen := map[string]bool{}
	for _, raw := range records {
		rec, err := cloudkitcore.SummarizeRecord(raw)
		if err != nil {
			return nil, nil, err
		}
		summaries = append(summaries, rec)
		for name := range rec.Fields {
			seen[name] = true
		}
	}
	columns := fields
	if len(columns) == 0 {
		for name := range seen {
			columns = append(columns, name)
		}
		slices.Sort(columns)
	}
	withError := len(missing) > 0
	for _, rec := range summaries {
		withError = withError || rec.ServerErrorCode != ""
	}
	headers := append([]string{"Record Name", "Record Type", "Change Tag"}, columns...)
	if withError {
		headers = append(headers, "Error")
	}
	rows := make([][]string, 0, len(summaries)+len(missing))
	for _, rec := range summaries {
		row := []string{rec.RecordName, rec.RecordType, rec.RecordChangeTag}
		for _, name := range columns {
			row = append(row, fieldCell(rec.Fields[name]))
		}
		if withError {
			row = append(row, rec.ServerErrorCode)
		}
		rows = append(rows, row)
	}
	for _, name := range missing {
		row := make([]string, len(headers))
		row[0], row[len(row)-1] = name, "NOT_FOUND"
		rows = append(rows, row)
	}
	return headers, rows, nil
}

// fieldCell renders a field value dictionary for a table cell: lists joined,
// assets as their size, references as the record name, and long values cut.
func fieldCell(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var field struct {
		Type  string          `json:"type"`
		Value json.RawMessage `json:"value"`
	}
	if json.Unmarshal(raw, &field) != nil {
		return truncateCell(string(raw))
	}
	return truncateCell(valueCell(strings.ToLower(field.Type), field.Value))
}

func valueCell(fieldType string, raw json.RawMessage) string {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		cells := make([]string, len(list))
		for i, item := range list {
			cells[i] = valueCell(strings.TrimSuffix(strings.TrimSuffix(fieldType, "listtype"), "_list"), item)
		}
		return strings.Join(cells, ", ")
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) == nil {
		switch {
		case object["recordName"] != nil:
			var name string
			_ = json.Unmarshal(object["recordName"], &name)
			return name
		case object["fileChecksum"] != nil || object["downloadURL"] != nil || object["downloadUrl"] != nil || strings.Contains(fieldType, "asset"):
			var size int64
			if json.Unmarshal(object["size"], &size) == nil && size > 0 {
				return "asset (" + byteSize(size) + ")"
			}
			return "asset"
		case object["latitude"] != nil && object["longitude"] != nil:
			return string(object["latitude"]) + "," + string(object["longitude"])
		}
		return string(compactJSON(raw))
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	if strings.Contains(fieldType, "timestamp") {
		var ms int64
		if json.Unmarshal(raw, &ms) == nil {
			return time.UnixMilli(ms).UTC().Format(time.RFC3339)
		}
	}
	return string(compactJSON(raw))
}

func compactJSON(raw json.RawMessage) []byte {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return raw
	}
	return buf.Bytes()
}

func byteSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func truncateCell(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if runes := []rune(s); len(runes) > maxCellRunes {
		return string(runes[:maxCellRunes-1]) + "…"
	}
	return s
}
