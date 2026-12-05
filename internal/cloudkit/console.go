package cloudkit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
		return nil, &APIError{StatusCode: http.StatusUnauthorized, Message: "session-redirected", Reason: "CloudKit Console redirected the request to Apple sign-in"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAPIError(resp.StatusCode, data)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return json.RawMessage(`{}`), nil
	}
	return data, nil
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

// UnmarshalJSON decodes the diff and counts the arrays it does not model.
func (d *SchemaDiff) UnmarshalJSON(data []byte) error {
	type plain SchemaDiff
	if err := json.Unmarshal(data, (*plain)(d)); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	d.OtherOperations = nil
	for key, value := range raw {
		if key == "recordTypeOperations" || key == "roleOperations" {
			continue
		}
		var items []json.RawMessage
		if json.Unmarshal(value, &items) == nil && len(items) > 0 {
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

// ModifiesFields reports whether the diff modifies a field of a record type
// both environments have. Apple's operation names only the development type,
// so Plan needs both schemas to tell a type change from an index change.
func (d SchemaDiff) ModifiesFields() bool {
	for _, rt := range d.RecordTypeOperations {
		if consoleOp(rt.OperationType) != "MODIFY" {
			continue
		}
		for _, f := range rt.Fields {
			if consoleOp(f.OperationType) == "MODIFY" {
				return true
			}
		}
	}
	return false
}

// RecordTypeOperation is one record type change in a SchemaDiff.
type RecordTypeOperation struct {
	RecordTypeName string                `json:"recordTypeName"`
	OperationType  string                `json:"operationType"`
	Fields         []FieldOperation      `json:"fields"`
	Indexes        []IndexOperation      `json:"indexes"`
	Roles          []PermissionOperation `json:"roles"`
}

// FieldOperation is one field change of a record type.
type FieldOperation struct {
	Name          string                 `json:"name"`
	OperationType string                 `json:"operationType"`
	Type          string                 `json:"type"`
	IsUserCreated bool                   `json:"isUserCreated"`
	SimpleIndexes []SimpleIndexOperation `json:"simpleIndexes"`
}

// SimpleIndexOperation is one index change of a field, such as
// QUERYABLE added.
type SimpleIndexOperation struct {
	Index         string `json:"index"`
	OperationType string `json:"operationType"`
}

// IndexOperation is one index change of a record type.
type IndexOperation struct {
	Name          string `json:"name"`
	OperationType string `json:"operationType"`
	Index         struct {
		FieldName string `json:"fieldName"`
		Type      string `json:"type"`
		IndexType string `json:"indexType"`
	} `json:"index"`
}

// PermissionOperation is one role permission change of a record type.
type PermissionOperation struct {
	RoleName      string `json:"roleName"`
	Permission    string `json:"permission"`
	OperationType string `json:"operationType"`
}

// RoleOperation is one security role change in a SchemaDiff.
type RoleOperation struct {
	Name          string `json:"name"`
	RoleName      string `json:"roleName"`
	OperationType string `json:"operationType"`
}

func consoleOp(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// Plan describes deploying development to production in the shape of
// asc cloudkit schema diff --from development --to production. A new record
// type is one recordTypeAdded change, as in a .ckdb diff. development and
// production are the environments' .ckdb exports; Plan reads them only to
// compare the types of modified fields. Every operation becomes a change:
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
	devSchema, prodSchema := parseSchema(development), parseSchema(production)
	for _, rt := range d.RecordTypeOperations {
		before := len(result.Changes)
		switch consoleOp(rt.OperationType) {
		case "CREATE":
			add(rt.RecordTypeName, "", ChangeRecordTypeAdded, "record type only in development", false)
			continue
		case "DELETE":
			add(rt.RecordTypeName, "", ChangeRecordTypeRemoved, "record type only in production", true)
			continue
		case "MODIFY":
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
			switch consoleOp(f.OperationType) {
			case "CREATE":
				add(rt.RecordTypeName, f.Name, ChangeFieldAdded, f.Type, false)
			case "DELETE":
				add(rt.RecordTypeName, f.Name, ChangeFieldRemoved, "field only in production", true)
			case "MODIFY":
				devField, inDev := devSchema.recordTypes[rt.RecordTypeName][f.Name]
				prodField, inProd := prodSchema.recordTypes[rt.RecordTypeName][f.Name]
				switch {
				case !inDev || !inProd:
					add(rt.RecordTypeName, f.Name, ChangeUnknown, "Apple's diff modifies the field, and asc could not compare its types in the two environments", true)
				case devField.typ != prodField.typ:
					add(rt.RecordTypeName, f.Name, ChangeFieldTypeChanged, prodField.typ+" -> "+devField.typ, true)
				case len(f.SimpleIndexes) == 0:
					add(rt.RecordTypeName, f.Name, ChangeUnknown, "Apple's diff modifies the field without a type or index change", true)
				}
				for _, i := range f.SimpleIndexes {
					index(f.Name, i.Index, i.OperationType)
				}
			default:
				unknown(rt.RecordTypeName, f.Name, "a field", f.OperationType)
			}
		}
		for _, i := range rt.Indexes {
			field, kind := i.Index.FieldName, i.Index.Type
			if kind == "" {
				kind = i.Index.IndexType
			}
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
			switch o := consoleOp(p.OperationType); o {
			case "CREATE", "DELETE", "MODIFY":
				add(rt.RecordTypeName, "", ChangePermissionsChanged, fmt.Sprintf("%s: %s %s", p.RoleName, strings.ToLower(o), p.Permission), false)
			default:
				unknown(rt.RecordTypeName, "", "a permission", p.OperationType)
			}
		}
		if len(result.Changes) == before {
			add(rt.RecordTypeName, "", ChangeUnknown, "Apple's diff modifies the record type without a field, index or permission change", true)
		}
	}
	for _, r := range d.RoleOperations {
		name := r.RoleName
		if name == "" {
			name = r.Name
		}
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

// LogsQuery returns the query of a logs2 request.
func LogsQuery(limit int) url.Values {
	query := url.Values{}
	query.Set("limit", strconv.Itoa(limit))
	return query
}
