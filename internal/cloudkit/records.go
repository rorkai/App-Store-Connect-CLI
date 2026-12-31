package cloudkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// CloudKit databases.
const (
	DatabasePublic  = "public"
	DatabasePrivate = "private"
	DatabaseShared  = "shared"
)

const (
	// DefaultZone is the zone every database has.
	DefaultZone = "_defaultZone"
	// MaxBatchSize is CloudKit's per-request cap for query results, lookups,
	// and modify operations.
	MaxBatchSize = 200
)

// ParseDatabase parses the --database value.
func ParseDatabase(value string) (string, error) {
	switch v := strings.TrimSpace(value); v {
	case DatabasePublic, DatabasePrivate, DatabaseShared:
		return v, nil
	}
	return "", fmt.Errorf("--database must be public, private or shared")
}

// Scope names the container, environment (development or production),
// database and zone of a records request. ZoneOwner is the user record name
// of the zone's owner, which the shared database needs.
type Scope struct {
	Container   string
	Environment string
	Database    string
	Zone        string
	ZoneOwner   string
}

// RecordsBackend reads and writes records in one CloudKit database.
type RecordsBackend interface {
	// Name is asc.CloudKitBackendWebServices or asc.CloudKitBackendUserToken.
	Name() string
	QueryRecords(ctx context.Context, scope Scope, req QueryRequest) (*QueryResult, error)
	// LookupRecords returns Apple's lookup response body and the requested
	// names Apple did not find.
	LookupRecords(ctx context.Context, scope Scope, names []string) (json.RawMessage, []string, error)
	UpsertRecords(ctx context.Context, scope Scope, req UpsertRequest) (*asc.CloudKitRecordsUpsertResult, error)
	DeleteRecords(ctx context.Context, scope Scope, names []string, dryRun bool) (*asc.CloudKitRecordsDeleteResult, error)
	DeleteRecordsByQuery(ctx context.Context, scope Scope, req QueryRequest, dryRun bool) (*asc.CloudKitRecordsDeleteResult, error)
}

// QueryRequest is a record query.
type QueryRequest struct {
	RecordType string
	Filters    []Filter
	Sorts      []Sort
	Fields     []string
	Limit      int
	Paginate   bool
	// Continuation resumes a query at the marker an earlier page returned.
	Continuation string
}

// QueryResult is Apple's query response with the records of every fetched
// page. ContinuationKey is Apple's name for the marker of the next page:
// continuationMarker on Web Services, continuationToken with a user token.
type QueryResult struct {
	Records         []json.RawMessage
	ContinuationKey string
	Continuation    string
}

// MarshalJSON writes {"records": [...]} and the continuation under Apple's key.
func (r *QueryResult) MarshalJSON() ([]byte, error) {
	out := map[string]any{"records": r.Records}
	if r.Records == nil {
		out["records"] = []json.RawMessage{}
	}
	if r.Continuation != "" {
		out[r.ContinuationKey] = r.Continuation
	}
	return json.Marshal(out)
}

// RecordSummary is the part of a record this package reads. Records pass
// through as raw JSON so field values, including INT64 numbers beyond 2^53,
// keep their exact text.
type RecordSummary struct {
	RecordName      string                     `json:"recordName"`
	RecordType      string                     `json:"recordType,omitempty"`
	RecordChangeTag string                     `json:"recordChangeTag,omitempty"`
	Fields          map[string]json.RawMessage `json:"fields,omitempty"`
	ServerErrorCode string                     `json:"serverErrorCode,omitempty"`
	Reason          string                     `json:"reason,omitempty"`
}

// SummarizeRecord decodes the identifying keys of a raw record dictionary.
func SummarizeRecord(raw json.RawMessage) (RecordSummary, error) {
	var summary RecordSummary
	if err := json.Unmarshal(raw, &summary); err != nil {
		return RecordSummary{}, fmt.Errorf("decode CloudKit record: %w", err)
	}
	return summary, nil
}

// Filter is a query filter: a field, a comparator and a value.
type Filter struct {
	FieldName  string
	Comparator string
	Value      any
}

// Sort is a query sort descriptor.
type Sort struct {
	FieldName string `json:"fieldName"`
	Ascending bool   `json:"ascending"`
}

var comparatorAliases = map[string]string{
	"==": "EQUALS", "=": "EQUALS", "!=": "NOT_EQUALS",
	"<": "LESS_THAN", "<=": "LESS_THAN_OR_EQUALS",
	">": "GREATER_THAN", ">=": "GREATER_THAN_OR_EQUALS",
	// Apple's database API spells these two differently from Web Services.
	"LIST_NOT_CONTAINS": "NOT_LIST_CONTAINS", "LIST_NOT_CONTAINS_ANY": "NOT_LIST_CONTAINS_ANY",
}

var comparators = map[string]bool{
	"EQUALS": true, "NOT_EQUALS": true, "LESS_THAN": true, "LESS_THAN_OR_EQUALS": true,
	"GREATER_THAN": true, "GREATER_THAN_OR_EQUALS": true, "IN": true, "NOT_IN": true,
	"BEGINS_WITH": true, "NOT_BEGINS_WITH": true, "CONTAINS_ALL_TOKENS": true, "CONTAINS_ANY_TOKENS": true,
	"LIST_CONTAINS": true, "NOT_LIST_CONTAINS": true, "NOT_LIST_CONTAINS_ANY": true,
	"LIST_CONTAINS_ALL": true, "NOT_LIST_CONTAINS_ALL": true,
	"LIST_MEMBER_BEGINS_WITH": true, "NOT_LIST_MEMBER_BEGINS_WITH": true,
}

// ParseFilter parses "field <comparator> value". Comparators are CloudKit
// names or ==, !=, <, <=, >, >=. A value is a quoted string, a JSON list, a
// number, true or false, or a bare string. CloudKit has no Boolean field
// type, so true and false are sent as the INT64 values 1 and 0.
func ParseFilter(expr string) (Filter, error) {
	parts := strings.Fields(expr)
	if len(parts) < 3 {
		return Filter{}, fmt.Errorf("invalid filter %q: expected \"field <comparator> value\"", expr)
	}
	comparator := strings.ToUpper(parts[1])
	if alias, ok := comparatorAliases[comparator]; ok {
		comparator = alias
	}
	if !comparators[comparator] {
		return Filter{}, fmt.Errorf("invalid filter %q: unsupported comparator %q", expr, parts[1])
	}
	raw := strings.TrimSpace(expr)
	raw = strings.TrimSpace(strings.TrimPrefix(raw, parts[0]))
	raw = strings.TrimSpace(strings.TrimPrefix(raw, parts[1]))
	value, err := parseFilterValue(raw)
	if err != nil {
		return Filter{}, fmt.Errorf("invalid filter %q: %w", expr, err)
	}
	return Filter{FieldName: parts[0], Comparator: comparator, Value: value}, nil
}

var errCompoundFilter = errors.New("a filter takes one condition; repeat --filter for conditions that must all hold, use IN for several values of one field, and quote a value that contains AND or OR")

var (
	// conditionJoiner matches what leads from a value to a second condition, as
	// in ` AND region == US`, ` AND(region == US)` or `&&region==US`.
	conditionJoiner = &lazyregexp.Regexp{Expr: `^(?:["'\s)]+(?i:AND|OR)\b|["'\s)]*(?:&&|\|\|))`}
	// listJoiner matches a closing quote and the comma or semicolon behind it.
	// Unquoted values such as "text/html; charset=utf-8" may hold one.
	listJoiner = &lazyregexp.Regexp{Expr: `^["'][\s)]*[,;]`}
	// nextCondition matches a further condition: an optional NOT or ANY, a field
	// and an operator, as in `region == US` or `NOT (region == US)`. IN counts
	// only with a list and Apple's predicate words only in capitals before
	// a value or in any case before a quoted one, so "Jack and Jill in Paris" stays a plain value.
	nextCondition = &lazyregexp.Regexp{Expr: `^[\s(!]*(?i:(?:NOT|ANY|ALL|SOME|NONE)[\s(!]+)*["'\x60]?[A-Za-z_][\w.]*["'\x60]?(?:\s*(?:[=<>]|!=)|\s+(?i:(?:NOT[_\s]+)?IN\s*[\[({])|\s+(?i:EQUALS|NOT_EQUALS|\w+_THAN(?:_OR_EQUALS)?|\w*BEGINS_?WITH(?:\[\w+\])?|CONTAINS_\w+|\w+_CONTAINS(?:_\w+)?)[\s"']|\s+(?:(?:CONTAINS|ENDSWITH|LIKE|MATCHES|BETWEEN)\s+\S|(?i:CONTAINS|ENDSWITH|LIKE|MATCHES|BETWEEN)(?:\[\w+\])?\s*(?:"[^"]*"|'[^']*'|\{)))`}
)

// hasSecondCondition looks for a second condition anywhere after a bare value,
// and only behind a closing quote after a quoted one.
func hasSecondCondition(raw string, quoted bool) bool {
	follows := func(joiner *lazyregexp.Regexp, text string) bool {
		end := joiner.FindStringIndex(text)
		return end != nil && nextCondition.MatchString(text[end[1]:])
	}
	startsQuoted := raw != "" && (raw[0] == '"' || raw[0] == '\'')
	for i := 1; i < len(raw); i++ {
		if startsQuoted && raw[i] == raw[0] && follows(listJoiner, raw[i:]) {
			return true
		}
		if (!quoted || raw[i] == raw[0]) && follows(conditionJoiner, raw[i:]) {
			return true
		}
	}
	return false
}

func parseFilterValue(raw string) (any, error) {
	quoted := len(raw) >= 2 && (raw[0] == '"' || raw[0] == '\'') && raw[len(raw)-1] == raw[0]
	if !strings.HasPrefix(raw, "[") && hasSecondCondition(raw, quoted) {
		return nil, errCompoundFilter
	}
	if quoted {
		return raw[1 : len(raw)-1], nil
	}
	if strings.HasPrefix(raw, "[") {
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		var list []any
		if err := decoder.Decode(&list); err != nil {
			return nil, fmt.Errorf("list value must be a JSON array: %w", err)
		}
		if strings.TrimSpace(raw[decoder.InputOffset():]) != "" {
			return nil, errCompoundFilter
		}
		for i, item := range list {
			if b, ok := item.(bool); ok {
				list[i] = boolAsInt64(b)
			}
		}
		return list, nil
	}
	switch strings.ToLower(raw) {
	case "true":
		return boolAsInt64(true), nil
	case "false":
		return boolAsInt64(false), nil
	}
	if jsonNumberPattern.MatchString(raw) {
		return json.Number(raw), nil
	}
	return raw, nil
}

var (
	jsonNumberPattern = &lazyregexp.Regexp{Expr: `^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`}
	integerPattern    = &lazyregexp.Regexp{Expr: `^-?(0|[1-9][0-9]*)$`}
)

func boolAsInt64(b bool) json.Number {
	if b {
		return "1"
	}
	return "0"
}

// boolsAsInt64 replaces a Boolean, or the Booleans of a list, with the INT64
// values CloudKit stores for them.
func boolsAsInt64(value any) any {
	switch v := value.(type) {
	case bool:
		return boolAsInt64(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = boolsAsInt64(item)
		}
		return out
	}
	return value
}

// ParseSort parses "field", "field:asc", or "field:desc".
func ParseSort(raw string) (Sort, error) {
	field, direction, _ := strings.Cut(strings.TrimSpace(raw), ":")
	field = strings.TrimSpace(field)
	if field == "" {
		return Sort{}, fmt.Errorf("invalid sort %q: field name is %w", raw, inputerror.ErrRequired)
	}
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case "", "asc":
		return Sort{FieldName: field, Ascending: true}, nil
	case "desc":
		return Sort{FieldName: field, Ascending: false}, nil
	default:
		return Sort{}, fmt.Errorf("invalid sort %q: direction must be asc or desc", raw)
	}
}

// InputRecord is one record to upsert. Fields hold field value dictionaries
// ({"value": ...} with an optional "type") as raw JSON.
type InputRecord struct {
	RecordName      string                     `json:"recordName"`
	RecordType      string                     `json:"recordType,omitempty"`
	RecordChangeTag string                     `json:"recordChangeTag,omitempty"`
	Fields          map[string]json.RawMessage `json:"fields"`
}

// ParseInputRecords decodes a JSON array of records, or {"records": [...]}.
// A field given as a bare value is wrapped as {"value": ...}; a field that is
// already an object with a "value" key, or an asset file given as
// {"type": "ASSETID", "file": PATH}, is kept as is.
func ParseInputRecords(data []byte, defaultRecordType string) ([]InputRecord, error) {
	trimmed := bytes.TrimSpace(data)
	var records []InputRecord
	switch {
	case len(trimmed) > 0 && trimmed[0] == '[':
		if err := json.Unmarshal(trimmed, &records); err != nil {
			return nil, fmt.Errorf("parse records JSON array: %w", err)
		}
	case len(trimmed) > 0 && trimmed[0] == '{':
		var wrapper struct {
			Records []InputRecord `json:"records"`
		}
		if err := json.Unmarshal(trimmed, &wrapper); err != nil {
			return nil, fmt.Errorf("parse records JSON object: %w", err)
		}
		records = wrapper.Records
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("records file must contain a non-empty JSON array or an object with a non-empty \"records\" array")
	}

	seen := make(map[string]struct{}, len(records))
	for i := range records {
		r := &records[i]
		r.RecordName = strings.TrimSpace(r.RecordName)
		if r.RecordName == "" {
			return nil, fmt.Errorf("record[%d]: recordName is %w", i, inputerror.ErrRequired)
		}
		if r.RecordName == "." || r.RecordName == ".." {
			return nil, fmt.Errorf("record[%d]: recordName must not be %q or %q", i, ".", "..")
		}
		if _, dup := seen[r.RecordName]; dup {
			return nil, fmt.Errorf("duplicate recordName %q", r.RecordName)
		}
		seen[r.RecordName] = struct{}{}
		r.RecordType = strings.TrimSpace(r.RecordType)
		if r.RecordType == "" {
			r.RecordType = strings.TrimSpace(defaultRecordType)
		}
		if r.RecordType == "" {
			return nil, fmt.Errorf("record %q: recordType is %w (set it in the file or pass --type)", r.RecordName, inputerror.ErrRequired)
		}
		if len(r.Fields) == 0 {
			return nil, fmt.Errorf("record %q: fields must not be empty", r.RecordName)
		}
		for name, value := range r.Fields {
			var dict map[string]json.RawMessage
			if json.Unmarshal(value, &dict) == nil {
				_, hasValue := dict["value"]
				_, hasFile := dict["file"]
				if _, isAsset := AssetFilePath(value); hasFile && !isAsset {
					return nil, fmt.Errorf(`record %q field %q: only an asset field, {"type": "ASSETID", "file": PATH}, can name a file`, r.RecordName, name)
				}
				if hasValue || hasFile {
					continue
				}
			}
			wrapped, err := json.Marshal(map[string]json.RawMessage{"value": value})
			if err != nil {
				return nil, fmt.Errorf("record %q field %q: %w", r.RecordName, name, err)
			}
			r.Fields[name] = wrapped
		}
	}
	return records, nil
}

// UpsertRequest configures UpsertRecords.
type UpsertRequest struct {
	Records []InputRecord
	// OpenAsset opens the asset files the records name; nil when they name
	// none.
	OpenAsset AssetOpener
	Force     bool
	DryRun    bool
	BatchSize int
}

// Upsert operation types. Skip marks a record whose fields already hold the
// file's values: asc sends nothing for it, so its change tag stays.
const (
	OperationCreate      = "create"
	OperationUpdate      = "update"
	OperationForceUpdate = "forceUpdate"
	OperationSkip        = "skip"
	OperationDelete      = "delete"
)

type plannedUpsert struct {
	record InputRecord
	op     asc.CloudKitRecordOperation
}

// planUpsert chooses each record's operation from the records that exist.
func planUpsert(scope Scope, backend string, req UpsertRequest, existing map[string]RecordSummary) (*asc.CloudKitRecordsUpsertResult, []plannedUpsert) {
	result := &asc.CloudKitRecordsUpsertResult{
		Backend:     backend,
		Container:   scope.Container,
		Environment: scope.Environment,
		Database:    scope.Database,
		Zone:        scope.Zone,
		DryRun:      req.DryRun,
		Force:       req.Force,
		Total:       len(req.Records),
		Operations:  make([]asc.CloudKitRecordOperation, 0, len(req.Records)),
	}
	var plan []plannedUpsert
	for _, r := range req.Records {
		op := asc.CloudKitRecordOperation{OperationType: OperationCreate, RecordName: r.RecordName, RecordType: r.RecordType}
		if current, found := existing[r.RecordName]; found {
			op.RecordChangeTag = r.RecordChangeTag
			if op.RecordChangeTag == "" {
				op.RecordChangeTag = current.RecordChangeTag
			}
			if current.RecordType != "" && current.RecordType != r.RecordType {
				op.OperationType = OperationUpdate
				result.Operations = append(result.Operations, op)
				result.Failures = append(result.Failures, asc.CloudKitRecordFailure{
					RecordName: r.RecordName, OperationType: OperationUpdate,
					Reason: fmt.Sprintf("the record's type is %s, not %s; CloudKit can't change a record's type", current.RecordType, r.RecordType),
				})
				result.Failed++
				continue
			}
			switch {
			case fieldsUnchanged(r.Fields, current.Fields):
				op.OperationType = OperationSkip
			case req.Force:
				op.OperationType = OperationForceUpdate
			default:
				op.OperationType = OperationUpdate
			}
		}
		result.Operations = append(result.Operations, op)
		switch op.OperationType {
		case OperationSkip:
			result.Skipped++
		case OperationCreate:
			if req.DryRun {
				result.Created++
			}
			plan = append(plan, plannedUpsert{record: r, op: op})
		default:
			if req.DryRun {
				result.Updated++
			}
			plan = append(plan, plannedUpsert{record: r, op: op})
		}
	}
	return result, plan
}

// fieldsUnchanged reports whether every input field's value equals the value
// the record holds. Fields the file leaves out are not compared, because an
// update leaves them as they are. An asset file always counts as a change.
func fieldsUnchanged(input, current map[string]json.RawMessage) bool {
	for name, raw := range input {
		if _, isAsset := AssetFilePath(raw); isAsset {
			return false
		}
		want, ok := fieldValue(raw)
		if !ok {
			return false
		}
		have, ok := fieldValue(current[name])
		if !ok || !reflect.DeepEqual(want, have) {
			return false
		}
	}
	return true
}

// fieldValue decodes the "value" of a field value dictionary with numbers in
// canonical form, so 2 and 2.0 compare equal, and so do true and 1.
func fieldValue(raw json.RawMessage) (any, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var dict map[string]any
	if decoder.Decode(&dict) != nil {
		return nil, false
	}
	value, ok := dict["value"]
	if !ok {
		return nil, false
	}
	return canonicalNumbers(boolsAsInt64(value)), true
}

func canonicalNumbers(v any) any {
	switch t := v.(type) {
	case json.Number:
		if f, ok := new(big.Float).SetPrec(200).SetString(string(t)); ok {
			return json.Number(f.Text('g', -1))
		}
		return t
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = canonicalNumbers(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = canonicalNumbers(item)
		}
		return out
	}
	return v
}

// Field types whose value has the same JSON shape on both backends, by their
// Web Services name and their database API name.
var webServicesToDatabaseType = map[string]string{
	"STRING": "stringType", "INT64": "int64Type", "DOUBLE": "doubleType", "BYTES": "bytesType",
	"STRING_LIST": "stringListType", "INT64_LIST": "int64ListType", "DOUBLE_LIST": "doubleListType", "BYTES_LIST": "bytesListType",
}

var databaseToWebServicesType = func() map[string]string {
	out := make(map[string]string, len(webServicesToDatabaseType))
	for ws, db := range webServicesToDatabaseType {
		out[db] = ws
	}
	return out
}()

// convertFieldTypes rewrites each field's "type" with mapping and fills a
// missing type with infer, when infer is non-nil.
func convertFieldTypes(fields map[string]json.RawMessage, mapping map[string]string, infer func(any) (string, error)) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(fields))
	for name, raw := range fields {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var dict map[string]any
		if err := decoder.Decode(&dict); err != nil {
			return nil, fmt.Errorf("field %q: %w", name, err)
		}
		typeName, _ := dict["type"].(string)
		switch {
		case typeName == "" && infer != nil:
			dict["value"] = boolsAsInt64(dict["value"])
			inferred, err := infer(dict["value"])
			if err != nil {
				return nil, fmt.Errorf("field %q: %w", name, err)
			}
			dict["type"] = inferred
		case mapping[typeName] != "":
			dict["type"] = mapping[typeName]
		default:
			out[name] = raw
			continue
		}
		encoded, err := json.Marshal(dict)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", name, err)
		}
		out[name] = encoded
	}
	return out, nil
}

// databaseValueType returns the database API type of a JSON value: strings
// are stringType, integers int64Type, other numbers doubleType, and lists of
// one of those their list type.
func databaseValueType(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return "stringType", nil
	case json.Number:
		if integerPattern.MatchString(string(v)) {
			return "int64Type", nil
		}
		return "doubleType", nil
	case []any:
		if len(v) == 0 {
			return "emptyListType", nil
		}
		element := ""
		for _, item := range v {
			t, err := databaseValueType(item)
			if err != nil || strings.HasSuffix(t, "ListType") {
				return "", fmt.Errorf("list values must be strings or numbers")
			}
			switch {
			case element == "" || element == t:
				element = t
			case element == "int64Type" && t == "doubleType", element == "doubleType" && t == "int64Type":
				element = "doubleType"
			default:
				return "", fmt.Errorf("list values must all be strings or all numbers")
			}
		}
		return strings.TrimSuffix(element, "Type") + "ListType", nil
	}
	return "", fmt.Errorf("cannot infer the CloudKit type of %v; set \"type\" in the field, for example {\"type\": \"timestampType\", \"value\": ...}", value)
}

// FailureClass returns asc.ErrConflict, asc.ErrNotFound or ErrAuth when every
// per-record failure is a conflict, a missing record or a rejected
// credential, so the command exits as it would for that whole-request error,
// and nil otherwise. ATOMIC_ERROR marks a record that failed only because
// another in its atomic batch did, so it is skipped. The database API reports
// a stale change tag as invalid-parameters with an "oplock error" reason, and
// spells codes in lowercase with hyphens, such as not-found.
func FailureClass(failures []asc.CloudKitRecordFailure) error {
	var class error
	for _, f := range failures {
		var c error
		code := strings.ToUpper(strings.ReplaceAll(f.ServerErrorCode, "-", "_"))
		switch {
		case code == "ATOMIC_ERROR":
			continue
		case code == "CONFLICT", strings.Contains(f.Reason, "oplock error"):
			c = asc.ErrConflict
		case code == "NOT_FOUND":
			c = asc.ErrNotFound
		case isAuthServerErrorCode(code):
			c = ErrAuth
		default:
			return nil
		}
		if class != nil && !errors.Is(class, c) {
			return nil
		}
		class = c
	}
	return class
}

func sanitize(s string) string { return asc.SanitizeTerminalText(strings.TrimSpace(s)) }
