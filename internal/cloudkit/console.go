package cloudkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

const consoleBaseURL = "https://api.icloud.apple.com"

// ConsoleClient calls the cookie-authenticated API behind CloudKit Console.
// It reaches what the management API does not: production schema deploys,
// schema history, telemetry, logs and container settings.
type ConsoleClient struct {
	httpClient *http.Client
	baseURL    string
}

// NewConsoleClient returns a client that sends the cookies in jar through
// transport. It never follows redirects: Apple redirects an expired session
// to its sign-in page.
func NewConsoleClient(jar http.CookieJar, transport http.RoundTripper) *ConsoleClient {
	return &ConsoleClient{
		httpClient: &http.Client{
			Jar:       jar,
			Transport: transport,
			Timeout:   asc.ResolveTimeout(),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		baseURL: consoleBaseURL,
	}
}

// ContainerPath is /v1/database/teams/{team}/containers/{container}.
func ContainerPath(teamID, containerID string) (string, error) {
	team, err := PathSegment("team-id", teamID)
	if err != nil {
		return "", err
	}
	container, err := PathSegment("container", containerID)
	if err != nil {
		return "", err
	}
	return "/v1/database/teams/" + team + "/containers/" + container, nil
}

// Get sends GET path?query and returns the 2xx body.
func (c *ConsoleClient) Get(ctx context.Context, path string, query url.Values) (json.RawMessage, error) {
	return c.do(ctx, http.MethodGet, path, query, nil, "application/json")
}

// Export sends GET path and returns the 2xx body as is, such as an
// environment's .ckdb schema.
func (c *ConsoleClient) Export(ctx context.Context, path string) ([]byte, error) {
	return c.do(ctx, http.MethodGet, path, nil, nil, "text/plain, application/json")
}

// Query sends a POST that only reads, such as a telemetry or log query, and
// returns the 2xx body. Read-only mode lets it through.
func (c *ConsoleClient) Query(ctx context.Context, path string, query url.Values, body any) (json.RawMessage, error) {
	return c.do(readonly.WithReadIntent(ctx), http.MethodPost, path, query, body, "application/json")
}

// Post sends a POST that changes CloudKit and returns the 2xx body.
func (c *ConsoleClient) Post(ctx context.Context, path string, query url.Values, body any) (json.RawMessage, error) {
	return c.do(ctx, http.MethodPost, path, query, body, "application/json")
}

func (c *ConsoleClient) do(ctx context.Context, method, path string, query url.Values, body any, accept string) (json.RawMessage, error) {
	requestURL := c.baseURL + path
	if len(query) > 0 {
		requestURL += "?" + query.Encode()
	}
	if err := readonly.Check(ctx, method, readonly.Target(requestURL)); err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode CloudKit request: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, reader)
	if err != nil {
		return nil, fmt.Errorf("create CloudKit request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Origin", "https://icloud.developer.apple.com")
	req.Header.Set("Referer", "https://icloud.developer.apple.com/dashboard/")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("CloudKit Console request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxManagementResponse+1))
	if err != nil {
		return nil, fmt.Errorf("read CloudKit response: %w", err)
	}
	if len(data) > maxManagementResponse {
		return nil, fmt.Errorf("CloudKit response exceeds %d bytes", maxManagementResponse)
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		// Apple sends an expired session to its sign-in page.
		return nil, &APIError{StatusCode: http.StatusUnauthorized, Message: consoleRedirectMessage, Reason: "CloudKit Console redirected the request to Apple sign-in"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAPIError(resp.StatusCode, resp.Header, data)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return json.RawMessage(`{}`), nil
	}
	return data, nil
}

const consoleRedirectMessage = "session-redirected"

// IsConsoleRedirect reports whether err is a Console request Apple answered
// with a redirect, which it sends an expired session to sign-in with. Unlike
// a 401, a redirect does not prove the request was not applied.
func IsConsoleRedirect(err error) bool {
	apiErr, ok := errors.AsType[*APIError](err)
	return ok && apiErr.Message == consoleRedirectMessage
}

// SchemaDiff is the body of GET .../schema/diff: the changes a deploy would
// make to the production schema.
type SchemaDiff struct {
	DevelopmentSchemaUUID string                `json:"developmentSchemaUUID"`
	ProductionSchemaUUID  string                `json:"productionSchemaUUID"`
	IsDeployedToProd      bool                  `json:"isDeployedToProd"`
	RecordTypeOperations  []RecordTypeOperation `json:"recordTypeOperations"`
	RoleOperations        []RoleOperation       `json:"roleOperations"`
	// OtherOperations counts the entries of the diff's other non-empty
	// arrays, which asc does not model.
	OtherOperations map[string]int `json:"-"`
}

// UnmarshalJSON decodes the diff and counts the arrays it does not model. A
// diff that names no development schema, or whose operations are not
// arrays, is an error: read as empty, it would look up to date.
func (d *SchemaDiff) UnmarshalJSON(data []byte) error {
	type plain SchemaDiff
	if err := json.Unmarshal(data, (*plain)(d)); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if strings.TrimSpace(d.DevelopmentSchemaUUID) == "" {
		return errors.New("the schema diff names no development schema")
	}
	d.OtherOperations = nil
	for key, value := range raw {
		var items []json.RawMessage
		isArray := bytes.HasPrefix(bytes.TrimSpace(value), []byte("[")) && json.Unmarshal(value, &items) == nil
		if strings.HasSuffix(key, "Operations") && !isArray {
			return fmt.Errorf("the schema diff's %s is not an array", key)
		}
		if key == "recordTypeOperations" || key == "roleOperations" {
			continue
		}
		if isArray && len(items) > 0 {
			if d.OtherOperations == nil {
				d.OtherOperations = map[string]int{}
			}
			d.OtherOperations[key] = len(items)
		}
	}
	return nil
}

// OperationCount is the number of operations in Apple's diff; zero means
// production matches development.
func (d SchemaDiff) OperationCount() int {
	n := len(d.RecordTypeOperations) + len(d.RoleOperations)
	for _, count := range d.OtherOperations {
		n += count
	}
	return n
}

// Each operation below keeps, in UnknownKeys, the keys of Apple's object it
// does not model; Plan reports them as unknown changes.

// RecordTypeOperation is one record type change in a SchemaDiff.
type RecordTypeOperation struct {
	RecordTypeName string                `json:"recordTypeName"`
	OperationType  string                `json:"operationType"`
	Fields         []FieldOperation      `json:"fields"`
	Indexes        []IndexOperation      `json:"indexes"`
	Roles          []PermissionOperation `json:"roles"`
	UnknownKeys    []string              `json:"-"`
}

func (o *RecordTypeOperation) UnmarshalJSON(data []byte) error {
	type plain RecordTypeOperation
	return decodeOperation(data, (*plain)(o), &o.UnknownKeys, "recordTypeName", "operationType", "fields", "indexes", "roles", "recordIdType")
}

// FieldOperation is one field change of a record type.
type FieldOperation struct {
	Name          string                 `json:"name"`
	OperationType string                 `json:"operationType"`
	Type          string                 `json:"type"`
	SimpleIndexes []SimpleIndexOperation `json:"simpleIndexes"`
	UnknownKeys   []string               `json:"-"`
}

func (o *FieldOperation) UnmarshalJSON(data []byte) error {
	type plain FieldOperation
	return decodeOperation(data, (*plain)(o), &o.UnknownKeys, "name", "operationType", "type", "simpleIndexes", "isUserCreated", "isQueryable", "isSearchable", "isSortable")
}

// SimpleIndexOperation is one index change of a field, such as
// QUERYABLE added.
type SimpleIndexOperation struct {
	Index         string   `json:"index"`
	OperationType string   `json:"operationType"`
	UnknownKeys   []string `json:"-"`
}

func (o *SimpleIndexOperation) UnmarshalJSON(data []byte) error {
	type plain SimpleIndexOperation
	return decodeOperation(data, (*plain)(o), &o.UnknownKeys, "index", "operationType")
}

// IndexOperation is one index change of a record type.
type IndexOperation struct {
	Name          string          `json:"name"`
	OperationType string          `json:"operationType"`
	Index         IndexDefinition `json:"index"`
	UnknownKeys   []string        `json:"-"`
}

func (o *IndexOperation) UnmarshalJSON(data []byte) error {
	type plain IndexOperation
	return decodeOperation(data, (*plain)(o), &o.UnknownKeys, "name", "operationType", "index")
}

// IndexDefinition is the index an IndexOperation changes.
type IndexDefinition struct {
	FieldName   string   `json:"fieldName"`
	IndexType   string   `json:"indexType"`
	UnknownKeys []string `json:"-"`
}

func (o *IndexDefinition) UnmarshalJSON(data []byte) error {
	type plain IndexDefinition
	return decodeOperation(data, (*plain)(o), &o.UnknownKeys, "fieldName", "indexType", "name", "type")
}

// PermissionOperation is one role permission change of a record type.
type PermissionOperation struct {
	RoleName      string   `json:"roleName"`
	Permission    string   `json:"permission"`
	OperationType string   `json:"operationType"`
	UnknownKeys   []string `json:"-"`
}

func (o *PermissionOperation) UnmarshalJSON(data []byte) error {
	type plain PermissionOperation
	return decodeOperation(data, (*plain)(o), &o.UnknownKeys, "roleName", "permission", "operationType", "roleId")
}

// RoleOperation is one security role change in a SchemaDiff.
type RoleOperation struct {
	Name          string   `json:"name"`
	RoleName      string   `json:"roleName"`
	OperationType string   `json:"operationType"`
	UnknownKeys   []string `json:"-"`
}

func (o *RoleOperation) UnmarshalJSON(data []byte) error {
	type plain RoleOperation
	return decodeOperation(data, (*plain)(o), &o.UnknownKeys, "name", "roleName", "operationType", "roleId")
}

// decodeOperation decodes data into v and lists in unknown the keys of data
// that are not in known.
func decodeOperation(data []byte, v any, unknown *[]string, known ...string) error {
	if err := json.Unmarshal(data, v); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*unknown = nil
	for _, key := range sortedKeys(raw) {
		if !slices.Contains(known, key) {
			*unknown = append(*unknown, key)
		}
	}
	return nil
}

func consoleOp(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// Plan describes deploying development to production in the shape of
// asc cloudkit schema diff --from development --to production. A new record
// type is one recordTypeAdded change, as in a .ckdb diff. development and
// production are the environments' .ckdb exports; Plan reads them only to
// compare the types of updated fields. Every operation becomes a change:
// one asc cannot read is an unknown, breaking change.
func (d SchemaDiff) Plan(development, production string) asc.CloudKitSchemaDiffResult {
	result := asc.CloudKitSchemaDiffResult{
		From:            "development",
		To:              "production",
		Changes:         []asc.CloudKitSchemaChange{},
		BreakingChanges: []asc.CloudKitSchemaChange{},
		Warnings:        []asc.CloudKitSchemaWarning{},
	}
	add := func(recordType, field, kind, detail string, breaking bool) {
		severity := SeverityNonBreaking
		if breaking || kind == ChangeUnknown {
			severity = SeverityBreaking
		}
		result.Changes = append(result.Changes, asc.CloudKitSchemaChange{RecordType: recordType, Field: field, Kind: kind, Severity: severity, Detail: detail})
	}
	unknown := func(recordType, field, what, operation string) {
		add(recordType, field, ChangeUnknown, fmt.Sprintf("Apple's diff has %s operation %q", what, operation), true)
	}
	unreadKeys := func(recordType, field, what string, keys []string) {
		for _, key := range keys {
			add(recordType, field, ChangeUnknown, fmt.Sprintf("Apple's diff has %s key %q asc cannot read", what, key), true)
		}
	}
	devSchema, prodSchema := parseSchema(development), parseSchema(production)
	for _, rt := range d.RecordTypeOperations {
		before := len(result.Changes)
		unreadKeys(rt.RecordTypeName, "", "a record type", rt.UnknownKeys)
		switch consoleOp(rt.OperationType) {
		case "CREATE":
			add(rt.RecordTypeName, "", ChangeRecordTypeAdded, "record type only in development", false)
			continue
		case "DELETE":
			add(rt.RecordTypeName, "", ChangeRecordTypeRemoved, "record type only in production", true)
			continue
		case "UPDATE":
		default:
			unknown(rt.RecordTypeName, "", "a record type", rt.OperationType)
			continue
		}
		seen := map[string]bool{}
		index := func(field, kind, operation string) {
			kind = strings.ToUpper(strings.TrimSpace(kind))
			key := field + "\x00" + kind + "\x00" + consoleOp(operation)
			if seen[key] {
				return
			}
			seen[key] = true
			switch consoleOp(operation) {
			case "CREATE":
				add(rt.RecordTypeName, field, ChangeIndexAdded, kind, false)
			case "DELETE":
				add(rt.RecordTypeName, field, ChangeIndexRemoved, kind, true)
			default:
				unknown(rt.RecordTypeName, field, "a "+kind+" index", operation)
			}
		}
		for _, f := range rt.Fields {
			unreadKeys(rt.RecordTypeName, f.Name, "a field", f.UnknownKeys)
			for _, i := range f.SimpleIndexes {
				unreadKeys(rt.RecordTypeName, f.Name, "an index", i.UnknownKeys)
			}
			switch consoleOp(f.OperationType) {
			case "CREATE":
				add(rt.RecordTypeName, f.Name, ChangeFieldAdded, f.Type, false)
			case "DELETE":
				add(rt.RecordTypeName, f.Name, ChangeFieldRemoved, "field only in production", true)
			case "UPDATE":
				devField, inDev := devSchema.recordTypes[rt.RecordTypeName][f.Name]
				prodField, inProd := prodSchema.recordTypes[rt.RecordTypeName][f.Name]
				switch {
				case !inDev || !inProd:
					add(rt.RecordTypeName, f.Name, ChangeUnknown, "Apple's diff updates the field, and asc could not compare its types in the two environments", true)
				case devField.typ != prodField.typ:
					add(rt.RecordTypeName, f.Name, ChangeFieldTypeChanged, prodField.typ+" -> "+devField.typ, true)
				case len(f.SimpleIndexes) == 0:
					add(rt.RecordTypeName, f.Name, ChangeUnknown, "Apple's diff updates the field without a type or index change", true)
				}
				for _, i := range f.SimpleIndexes {
					index(f.Name, i.Index, i.OperationType)
				}
			default:
				unknown(rt.RecordTypeName, f.Name, "a field", f.OperationType)
			}
		}
		for _, i := range rt.Indexes {
			unreadKeys(rt.RecordTypeName, i.Index.FieldName, "an index", append(i.UnknownKeys, i.Index.UnknownKeys...))
			field, kind := i.Index.FieldName, i.Index.IndexType
			if name, ok := strings.CutPrefix(i.Name, "_basicIndex_"); ok {
				nameField, nameKind, _ := strings.Cut(name, ":")
				if field == "" {
					field = nameField
				}
				if kind == "" {
					kind = nameKind
				}
			}
			if kind == "" {
				kind = i.Name
			}
			index(field, kind, i.OperationType)
		}
		for _, p := range rt.Roles {
			unreadKeys(rt.RecordTypeName, "", "a permission", p.UnknownKeys)
			switch o := consoleOp(p.OperationType); o {
			case "CREATE", "DELETE", "UPDATE":
				add(rt.RecordTypeName, "", ChangePermissionsChanged, fmt.Sprintf("%s: %s %s", p.RoleName, strings.ToLower(o), p.Permission), false)
			default:
				unknown(rt.RecordTypeName, "", "a permission", p.OperationType)
			}
		}
		if len(result.Changes) == before {
			add(rt.RecordTypeName, "", ChangeUnknown, "Apple's diff updates the record type without a field, index or permission change", true)
		}
	}
	for _, r := range d.RoleOperations {
		name := r.RoleName
		if name == "" {
			name = r.Name
		}
		unreadKeys("", "", "role "+name, r.UnknownKeys)
		switch consoleOp(r.OperationType) {
		case "CREATE":
			add("", "", ChangeRoleAdded, name, false)
		case "DELETE":
			add("", "", ChangeRoleRemoved, name, false)
		default:
			unknown("", "", "role "+name, r.OperationType)
		}
	}
	for _, key := range sortedKeys(d.OtherOperations) {
		add("", "", ChangeUnknown, fmt.Sprintf("Apple's diff has %d %s", d.OtherOperations[key], key), true)
	}
	changed := map[string]bool{}
	for _, c := range result.Changes {
		switch {
		case c.Kind == ChangeRecordTypeAdded:
			result.RecordTypesAdded = append(result.RecordTypesAdded, c.RecordType)
		case c.Kind == ChangeRecordTypeRemoved:
			result.RecordTypesRemoved = append(result.RecordTypesRemoved, c.RecordType)
		case c.RecordType != "" && !changed[c.RecordType]:
			changed[c.RecordType] = true
			result.RecordTypesChanged = append(result.RecordTypesChanged, c.RecordType)
		}
		if c.Severity == SeverityBreaking {
			result.BreakingChanges = append(result.BreakingChanges, c)
		}
	}
	result.HasChanges = d.OperationCount() > 0
	result.Summary = summarize(result, true)
	return result
}

// TelemetryWindow is the body of a telemetry or log query.
type TelemetryWindow struct {
	StartTime string            `json:"startTime"`
	EndTime   string            `json:"endTime"`
	Filters   []json.RawMessage `json:"filters"`
}

// NewTelemetryWindow formats start and end the way CloudKit Console does.
func NewTelemetryWindow(start, end time.Time) TelemetryWindow {
	return TelemetryWindow{
		StartTime: start.UTC().Format("2006-01-02T15:04:05.000Z"),
		EndTime:   end.UTC().Format("2006-01-02T15:04:05.000Z"),
		Filters:   []json.RawMessage{},
	}
}

// LogsWindow is the body of a logs2 query. Apple ignores startTime and
// endTime here; earliestTime is inclusive and latestTime exclusive.
type LogsWindow struct {
	EarliestTime string      `json:"earliestTime"`
	LatestTime   string      `json:"latestTime"`
	Query        *LogsFilter `json:"query,omitempty"`
}

// LogsFilter narrows a logs2 query with the keys CloudKit Console sends.
type LogsFilter struct {
	OperationType []string `json:"operationType,omitempty"`
	OverallStatus []string `json:"overallStatus,omitempty"`
	Error         []string `json:"error,omitempty"`
	Platform      []string `json:"platform,omitempty"`
	Database      string   `json:"database,omitempty"`
	Zone          string   `json:"zone,omitempty"`
	UserIDs       []string `json:"userIds,omitempty"`
	RequestIDs    []string `json:"requestIds,omitempty"`
}

// NewLogsWindow formats a logs2 body for [start, end) with filter.
func NewLogsWindow(start, end time.Time, filter LogsFilter) LogsWindow {
	window := NewTelemetryWindow(start, end)
	body := LogsWindow{EarliestTime: window.StartTime, LatestTime: window.EndTime}
	if len(filter.OperationType)+len(filter.OverallStatus)+len(filter.Error)+len(filter.Platform)+len(filter.UserIDs)+len(filter.RequestIDs) > 0 || filter.Database != "" || filter.Zone != "" {
		body.Query = &filter
	}
	return body
}

// LogsQuery returns the query of a logs2 request.
func LogsQuery(limit int) url.Values {
	query := url.Values{}
	query.Set("limit", strconv.Itoa(limit))
	return query
}
