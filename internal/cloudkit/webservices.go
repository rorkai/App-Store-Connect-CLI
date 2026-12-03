package cloudkit

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

const (
	// DefaultWebServicesBaseURL is Apple's CloudKit Web Services host.
	DefaultWebServicesBaseURL = "https://api.apple-cloudkit.com"
	// MaxBatchSize is CloudKit's per-request operation cap for lookup and modify.
	MaxBatchSize = 200
	// DefaultMaxRetries is the default retry budget for transient 429/503 responses.
	DefaultMaxRetries = 3
)

// ClientOption configures a CloudKit Web Services Client.
type ClientOption func(*Client)

// Client communicates with CloudKit Web Services using a Server-to-Server ECDSA key.
type Client struct {
	httpClient  *http.Client
	baseURL     string
	credentials ServerKeyCredentials
	now         func() time.Time
	sleep       func(context.Context, time.Duration) error
	maxRetries  int
	retryBase   time.Duration

	keyMu      sync.Mutex
	privateKey *ecdsa.PrivateKey
}

// NewClient constructs a CloudKit Web Services client.
func NewClient(creds ServerKeyCredentials, opts ...ClientOption) (*Client, error) {
	creds = normalizeServerKeyCredentials(creds)
	if creds.KeyID == "" {
		return nil, fmt.Errorf("%w: key ID is required", ErrMissingCredentials)
	}
	if creds.PrivateKeyPath == "" && creds.PrivateKeyPEM == "" {
		return nil, fmt.Errorf("%w: private key is required", ErrMissingCredentials)
	}
	client := &Client{
		httpClient:  &http.Client{Timeout: asc.ResolveTimeout()},
		baseURL:     DefaultWebServicesBaseURL,
		credentials: creds,
		now:         time.Now,
		sleep:       sleepWithContext,
		maxRetries:  DefaultMaxRetries,
		retryBase:   500 * time.Millisecond,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(client)
		}
	}
	if client.httpClient == nil {
		client.httpClient = &http.Client{Timeout: asc.ResolveTimeout()}
	}
	client.baseURL = strings.TrimRight(strings.TrimSpace(client.baseURL), "/")
	if client.baseURL == "" {
		return nil, fmt.Errorf("CloudKit base URL is required")
	}
	if client.now == nil {
		client.now = time.Now
	}
	if client.sleep == nil {
		client.sleep = sleepWithContext
	}
	if client.maxRetries < 0 {
		client.maxRetries = 0
	}
	return client, nil
}

// WithTransport overrides the HTTP transport while keeping the default timeout.
func WithTransport(transport http.RoundTripper) ClientOption {
	return func(c *Client) {
		timeout := asc.ResolveTimeout()
		if c.httpClient != nil {
			timeout = c.httpClient.Timeout
		}
		c.httpClient = &http.Client{Timeout: timeout, Transport: transport}
	}
}

// WithBaseURL overrides the CloudKit Web Services base URL.
func WithBaseURL(baseURL string) ClientOption {
	return func(c *Client) { c.baseURL = baseURL }
}

// WithNow overrides the clock used for request signatures.
func WithNow(now func() time.Time) ClientOption {
	return func(c *Client) { c.now = now }
}

// WithSleep overrides the backoff wait function.
func WithSleep(sleep func(context.Context, time.Duration) error) ClientOption {
	return func(c *Client) { c.sleep = sleep }
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) loadKey() (*ecdsa.PrivateKey, error) {
	c.keyMu.Lock()
	defer c.keyMu.Unlock()
	if c.privateKey != nil {
		return c.privateKey, nil
	}
	key, err := LoadECDSAPrivateKey(c.credentials)
	if err != nil {
		return nil, err
	}
	c.privateKey = key
	return key, nil
}

// Record represents a CloudKit record returned by Web Services or cktool.
type Record struct {
	RecordName      string         `json:"recordName"`
	RecordType      string         `json:"recordType"`
	RecordChangeTag string         `json:"recordChangeTag,omitempty"`
	Fields          map[string]any `json:"fields,omitempty"`
	ServerErrorCode string         `json:"serverErrorCode,omitempty"`
	Reason          string         `json:"reason,omitempty"`
	Created         any            `json:"created,omitempty"`
	Modified        any            `json:"modified,omitempty"`
}

// QueryFilter is a CloudKit Web Services query filter clause.
type QueryFilter struct {
	FieldName  string         `json:"fieldName"`
	Comparator string         `json:"comparator"`
	FieldValue map[string]any `json:"fieldValue"`
}

// SortDescriptor is a CloudKit Web Services query sort descriptor.
type SortDescriptor struct {
	FieldName string `json:"fieldName"`
	Ascending bool   `json:"ascending"`
}

// QueryRecordsRequest configures a CloudKit records query.
type QueryRecordsRequest struct {
	Container   string
	Environment string
	Database    string
	Zone        string
	RecordType  string
	Filters     []string
	SortBy      []string
	DesiredKeys []string
	Limit       int
	Paginate    bool
}

// QueryRecordsResult holds records returned from a query.
type QueryRecordsResult struct {
	Container          string   `json:"container"`
	Environment        string   `json:"environment"`
	Database           string   `json:"database"`
	Zone               string   `json:"zone,omitempty"`
	RecordType         string   `json:"recordType,omitempty"`
	Records            []Record `json:"records"`
	Count              int      `json:"count"`
	PagesFetched       int      `json:"pagesFetched"`
	HasMore            bool     `json:"hasMore"`
	ContinuationMarker string   `json:"continuationMarker,omitempty"`
}

// InputRecord defines a record to create or update via UpsertRecords.
type InputRecord struct {
	RecordName      string         `json:"recordName"`
	RecordType      string         `json:"recordType,omitempty"`
	RecordChangeTag string         `json:"recordChangeTag,omitempty"`
	Fields          map[string]any `json:"fields"`
}

// UpsertRecordsRequest configures a batched record upsert operation.
type UpsertRecordsRequest struct {
	Container   string
	Environment string
	Database    string
	Zone        string
	Records     []InputRecord
	DryRun      bool
	Force       bool
	BatchSize   int
}

// UpsertOperationPreview describes one planned or executed record operation.
type UpsertOperationPreview struct {
	OperationType   string `json:"operationType"`
	RecordName      string `json:"recordName"`
	RecordType      string `json:"recordType"`
	RecordChangeTag string `json:"recordChangeTag,omitempty"`
}

// UpsertFailure describes a per-record failure from CloudKit modify.
type UpsertFailure struct {
	RecordName      string `json:"recordName"`
	RecordType      string `json:"recordType,omitempty"`
	OperationType   string `json:"operationType,omitempty"`
	ServerErrorCode string `json:"serverErrorCode"`
	Reason          string `json:"reason"`
}

// UpsertRecordsResult summarizes an upsert run (or dry-run plan).
type UpsertRecordsResult struct {
	Container   string                   `json:"container"`
	Environment string                   `json:"environment"`
	Database    string                   `json:"database"`
	Zone        string                   `json:"zone"`
	DryRun      bool                     `json:"dryRun"`
	Force       bool                     `json:"force"`
	BatchSize   int                      `json:"batchSize"`
	Total       int                      `json:"total"`
	Created     int                      `json:"created"`
	Updated     int                      `json:"updated"`
	Failed      int                      `json:"failed"`
	Batches     int                      `json:"batches"`
	Operations  []UpsertOperationPreview `json:"operations,omitempty"`
	Records     []Record                 `json:"records,omitempty"`
	Failures    []UpsertFailure          `json:"failures,omitempty"`
}

type queryEnvelope struct {
	Records            []Record `json:"records"`
	ContinuationMarker string   `json:"continuationMarker"`
}

type lookupRequest struct {
	Records []map[string]string `json:"records"`
	ZoneID  map[string]string   `json:"zoneID,omitempty"`
}

type modifyOperation struct {
	OperationType string       `json:"operationType"`
	Record        modifyRecord `json:"record"`
}

type modifyRecord struct {
	RecordName      string         `json:"recordName"`
	RecordType      string         `json:"recordType"`
	RecordChangeTag string         `json:"recordChangeTag,omitempty"`
	Fields          map[string]any `json:"fields"`
}

type modifyRequest struct {
	Operations []modifyOperation `json:"operations"`
	ZoneID     map[string]string `json:"zoneID,omitempty"`
	Atomic     bool              `json:"atomic"`
}

type modifyEnvelope struct {
	Records []Record `json:"records"`
}

// ParseInputRecords decodes either a JSON array of records or {"records": [...]}.
func ParseInputRecords(data []byte, defaultRecordType string) ([]InputRecord, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("records file is empty")
	}

	var records []InputRecord
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &records); err != nil {
			return nil, fmt.Errorf("parse records JSON array: %w", err)
		}
	case '{':
		var wrapper struct {
			Records []InputRecord `json:"records"`
		}
		if err := json.Unmarshal(trimmed, &wrapper); err != nil {
			return nil, fmt.Errorf("parse records JSON object: %w", err)
		}
		if wrapper.Records == nil {
			return nil, fmt.Errorf("records JSON object must contain a \"records\" array")
		}
		records = wrapper.Records
	default:
		return nil, fmt.Errorf("records file must contain a JSON array or object with \"records\"")
	}

	defaultRecordType = strings.TrimSpace(defaultRecordType)
	seen := make(map[string]struct{}, len(records))
	normalized := make([]InputRecord, 0, len(records))
	for i, r := range records {
		name := strings.TrimSpace(r.RecordName)
		if name == "" {
			return nil, fmt.Errorf("record[%d]: recordName is required", i)
		}
		if _, exists := seen[name]; exists {
			return nil, fmt.Errorf("duplicate recordName %q in input file", name)
		}
		seen[name] = struct{}{}

		recType := strings.TrimSpace(r.RecordType)
		if recType == "" {
			recType = defaultRecordType
		}
		if recType == "" {
			return nil, fmt.Errorf("record[%d] (%q): recordType is required (set recordType in JSON or pass --type)", i, name)
		}
		if len(r.Fields) == 0 {
			return nil, fmt.Errorf("record[%d] (%q): fields must not be empty", i, name)
		}

		fields := make(map[string]any, len(r.Fields))
		for k, v := range r.Fields {
			fields[k] = normalizeFieldValue(v)
		}
		normalized = append(normalized, InputRecord{
			RecordName:      name,
			RecordType:      recType,
			RecordChangeTag: strings.TrimSpace(r.RecordChangeTag),
			Fields:          fields,
		})
	}
	return normalized, nil
}

func normalizeFieldValue(v any) any {
	if m, ok := v.(map[string]any); ok {
		if _, hasValue := m["value"]; hasValue {
			return m
		}
	}
	return map[string]any{"value": v}
}

// QueryRecords queries CloudKit Web Services with optional pagination.
func (c *Client) QueryRecords(ctx context.Context, req QueryRecordsRequest) (*QueryRecordsResult, error) {
	zone := normalizeZone(req.Zone)
	limit := req.Limit
	if limit <= 0 || limit > MaxBatchSize {
		limit = MaxBatchSize
	}
	filters, err := parseQueryFilters(req.Filters)
	if err != nil {
		return nil, err
	}
	sorts, err := parseSortDescriptors(req.SortBy)
	if err != nil {
		return nil, err
	}

	subpath := fmt.Sprintf("/database/1/%s/%s/%s/records/query",
		url.PathEscape(strings.TrimSpace(req.Container)),
		url.PathEscape(strings.TrimSpace(req.Environment)),
		url.PathEscape(strings.TrimSpace(req.Database)),
	)

	all := make([]Record, 0)
	marker := ""
	pages := 0
	hasMore := false

	for {
		queryObj := map[string]any{
			"recordType": strings.TrimSpace(req.RecordType),
		}
		if len(filters) > 0 {
			queryObj["filterBy"] = filters
		}
		if len(sorts) > 0 {
			queryObj["sortBy"] = sorts
		}
		body := map[string]any{
			"query":        queryObj,
			"resultsLimit": limit,
		}
		if zone != "" && zone != "_defaultZone" {
			body["zoneID"] = map[string]string{"zoneName": zone}
		}
		if len(req.DesiredKeys) > 0 {
			body["desiredKeys"] = req.DesiredKeys
		}
		if marker != "" {
			body["continuationMarker"] = marker
		}

		var env queryEnvelope
		if err := c.doSignedJSON(readonly.WithReadIntent(ctx), http.MethodPost, subpath, body, &env); err != nil {
			return nil, err
		}
		pages++
		all = append(all, env.Records...)
		marker = strings.TrimSpace(env.ContinuationMarker)
		hasMore = marker != ""
		if !req.Paginate || !hasMore {
			break
		}
	}

	return &QueryRecordsResult{
		Container:          strings.TrimSpace(req.Container),
		Environment:        strings.TrimSpace(req.Environment),
		Database:           strings.TrimSpace(req.Database),
		Zone:               zone,
		RecordType:         strings.TrimSpace(req.RecordType),
		Records:            all,
		Count:              len(all),
		PagesFetched:       pages,
		HasMore:            hasMore,
		ContinuationMarker: marker,
	}, nil
}

// LookupRecords fetches existing record metadata (including recordChangeTag) in batches of 200.
func (c *Client) LookupRecords(ctx context.Context, container, environment, database, zone string, recordNames []string) (map[string]Record, error) {
	existing := make(map[string]Record, len(recordNames))
	if len(recordNames) == 0 {
		return existing, nil
	}
	zone = normalizeZone(zone)
	subpath := fmt.Sprintf("/database/1/%s/%s/%s/records/lookup",
		url.PathEscape(strings.TrimSpace(container)),
		url.PathEscape(strings.TrimSpace(environment)),
		url.PathEscape(strings.TrimSpace(database)),
	)

	for start := 0; start < len(recordNames); start += MaxBatchSize {
		end := min(start+MaxBatchSize, len(recordNames))
		refs := make([]map[string]string, 0, end-start)
		for _, name := range recordNames[start:end] {
			refs = append(refs, map[string]string{"recordName": name})
		}
		reqBody := lookupRequest{Records: refs}
		if zone != "" && zone != "_defaultZone" {
			reqBody.ZoneID = map[string]string{"zoneName": zone}
		}
		var env modifyEnvelope
		if err := c.doSignedJSON(readonly.WithReadIntent(ctx), http.MethodPost, subpath, reqBody, &env); err != nil {
			return nil, err
		}
		for _, rec := range env.Records {
			if rec.ServerErrorCode != "" {
				continue
			}
			if rec.RecordName != "" {
				existing[rec.RecordName] = rec
			}
		}
	}
	return existing, nil
}

// UpsertRecords looks up existing records to choose create vs update (or forceUpdate)
// and applies modifications in batches of up to 200 operations.
func (c *Client) UpsertRecords(ctx context.Context, req UpsertRecordsRequest) (*UpsertRecordsResult, error) {
	zone := normalizeZone(req.Zone)
	batchSize := req.BatchSize
	if batchSize <= 0 {
		batchSize = MaxBatchSize
	}
	if batchSize > MaxBatchSize {
		return nil, fmt.Errorf("batch size %d exceeds CloudKit maximum %d", batchSize, MaxBatchSize)
	}

	result := &UpsertRecordsResult{
		Container:   strings.TrimSpace(req.Container),
		Environment: strings.TrimSpace(req.Environment),
		Database:    strings.TrimSpace(req.Database),
		Zone:        zone,
		DryRun:      req.DryRun,
		Force:       req.Force,
		BatchSize:   batchSize,
		Total:       len(req.Records),
	}
	if len(req.Records) == 0 {
		return result, nil
	}

	names := make([]string, len(req.Records))
	for i, r := range req.Records {
		names[i] = r.RecordName
	}
	existing, err := c.LookupRecords(ctx, result.Container, result.Environment, result.Database, zone, names)
	if err != nil {
		return nil, err
	}

	ops := make([]modifyOperation, 0, len(req.Records))
	previews := make([]UpsertOperationPreview, 0, len(req.Records))
	plannedCreated := 0
	plannedUpdated := 0

	for _, r := range req.Records {
		opType := "create"
		changeTag := ""
		if cur, found := existing[r.RecordName]; found {
			plannedUpdated++
			if req.Force {
				opType = "forceUpdate"
			} else {
				opType = "update"
				changeTag = r.RecordChangeTag
				if changeTag == "" {
					changeTag = cur.RecordChangeTag
				}
			}
		} else {
			plannedCreated++
		}

		ops = append(ops, modifyOperation{
			OperationType: opType,
			Record: modifyRecord{
				RecordName:      r.RecordName,
				RecordType:      r.RecordType,
				RecordChangeTag: changeTag,
				Fields:          r.Fields,
			},
		})
		previews = append(previews, UpsertOperationPreview{
			OperationType:   opType,
			RecordName:      r.RecordName,
			RecordType:      r.RecordType,
			RecordChangeTag: changeTag,
		})
	}

	result.Operations = previews
	if req.DryRun {
		result.Created = plannedCreated
		result.Updated = plannedUpdated
		result.Batches = (len(ops) + batchSize - 1) / batchSize
		return result, nil
	}

	subpath := fmt.Sprintf("/database/1/%s/%s/%s/records/modify",
		url.PathEscape(result.Container),
		url.PathEscape(result.Environment),
		url.PathEscape(result.Database),
	)

	for start := 0; start < len(ops); start += batchSize {
		end := min(start+batchSize, len(ops))
		chunk := ops[start:end]
		reqBody := modifyRequest{
			Operations: chunk,
			Atomic:     false,
		}
		if zone != "" && zone != "_defaultZone" {
			reqBody.ZoneID = map[string]string{"zoneName": zone}
		}
		var env modifyEnvelope
		if err := c.doSignedJSON(ctx, http.MethodPost, subpath, reqBody, &env); err != nil {
			return nil, err
		}
		result.Batches++

		for idx, rec := range env.Records {
			opType := ""
			fallbackType := ""
			if idx < len(chunk) {
				opType = chunk[idx].OperationType
				fallbackType = chunk[idx].Record.RecordType
			}
			if rec.ServerErrorCode != "" {
				result.Failed++
				recName := rec.RecordName
				if recName == "" && idx < len(chunk) {
					recName = chunk[idx].Record.RecordName
				}
				result.Failures = append(result.Failures, UpsertFailure{
					RecordName:      recName,
					RecordType:      fallbackType,
					OperationType:   opType,
					ServerErrorCode: rec.ServerErrorCode,
					Reason:          rec.Reason,
				})
				continue
			}
			result.Records = append(result.Records, rec)
			if opType == "create" {
				result.Created++
			} else {
				result.Updated++
			}
		}
	}

	return result, nil
}

func (c *Client) doSignedJSON(ctx context.Context, method, subpath string, payload any, out any) error {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal CloudKit request: %w", err)
	}
	requestURL, err := url.Parse(c.baseURL + subpath)
	if err != nil {
		return fmt.Errorf("build CloudKit URL: %w", err)
	}
	if err := readonly.Check(ctx, method, readonly.Target(requestURL.String())); err != nil {
		return err
	}
	key, err := c.loadKey()
	if err != nil {
		return err
	}

	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		sigHeaders, err := SignRequest(key, c.credentials.KeyID, c.now(), requestURL.EscapedPath(), bodyBytes)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, method, requestURL.String(), bytes.NewReader(bodyBytes))
		if err != nil {
			return fmt.Errorf("create CloudKit request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		for k, vals := range sigHeaders {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return fmt.Errorf("CloudKit request failed: %w", err)
		}
		respBody, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("read CloudKit response: %w", readErr)
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil && len(bytes.TrimSpace(respBody)) > 0 {
				if err := json.Unmarshal(respBody, out); err != nil {
					return fmt.Errorf("decode CloudKit response: %w", err)
				}
			}
			return nil
		}

		apiErr := parseAPIError(respBody, resp.StatusCode, resp.Header.Get("Retry-After"), c.now())
		var typedErr *APIError
		shouldRetry := (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable) && attempt < c.maxRetries
		if shouldRetry {
			delay := c.retryBase * time.Duration(1<<attempt)
			if errors.As(apiErr, &typedErr) && typedErr.RetryAfter > 0 {
				delay = typedErr.RetryAfter
			}
			if sleepErr := c.sleep(ctx, delay); sleepErr != nil {
				return sleepErr
			}
			continue
		}
		return apiErr
	}
}

func normalizeZone(zone string) string {
	zone = strings.TrimSpace(zone)
	if zone == "" {
		return "_defaultZone"
	}
	return zone
}

var filterComparatorMap = map[string]string{
	"==":                     "EQUALS",
	"=":                      "EQUALS",
	"EQUALS":                 "EQUALS",
	"!=":                     "NOT_EQUALS",
	"NOT_EQUALS":             "NOT_EQUALS",
	"<":                      "LESS_THAN",
	"LESS_THAN":              "LESS_THAN",
	"<=":                     "LESS_THAN_OR_EQUALS",
	"LESS_THAN_OR_EQUALS":    "LESS_THAN_OR_EQUALS",
	">":                      "GREATER_THAN",
	"GREATER_THAN":           "GREATER_THAN",
	">=":                     "GREATER_THAN_OR_EQUALS",
	"GREATER_THAN_OR_EQUALS": "GREATER_THAN_OR_EQUALS",
	"BEGINS_WITH":            "BEGINS_WITH",
	"NOT_BEGINS_WITH":        "NOT_BEGINS_WITH",
	"CONTAINS":               "LIST_CONTAINS",
	"LIST_CONTAINS":          "LIST_CONTAINS",
	"NOT_LIST_CONTAINS":      "NOT_LIST_CONTAINS",
	"IN":                     "IN",
	"NOT_IN":                 "NOT_IN",
}

func parseQueryFilters(raw []string) ([]QueryFilter, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	filters := make([]QueryFilter, 0, len(raw))
	for _, expr := range raw {
		expr = strings.TrimSpace(expr)
		if expr == "" {
			continue
		}
		parts := strings.Fields(expr)
		if len(parts) < 3 {
			return nil, fmt.Errorf("invalid --filter %q: expected \"field <op> value\"", expr)
		}
		field := parts[0]
		opRaw := strings.ToUpper(parts[1])
		comp, ok := filterComparatorMap[opRaw]
		if !ok {
			return nil, fmt.Errorf("invalid --filter %q: unsupported comparator %q", expr, parts[1])
		}
		afterField := strings.TrimSpace(strings.TrimPrefix(expr, parts[0]))
		valToken := strings.TrimSpace(afterField[len(parts[1]):])
		val := parseScalarOrList(valToken)
		filters = append(filters, QueryFilter{
			FieldName:  field,
			Comparator: comp,
			FieldValue: map[string]any{"value": val},
		})
	}
	return filters, nil
}

func parseSortDescriptors(raw []string) ([]SortDescriptor, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	sorts := make([]SortDescriptor, 0, len(raw))
	for _, entry := range raw {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		var field, dir string
		if strings.Contains(entry, ":") {
			parts := strings.SplitN(entry, ":", 2)
			field = strings.TrimSpace(parts[0])
			dir = strings.ToLower(strings.TrimSpace(parts[1]))
		} else {
			parts := strings.Fields(entry)
			field = parts[0]
			if len(parts) > 1 {
				dir = strings.ToLower(parts[1])
			}
		}
		if field == "" {
			return nil, fmt.Errorf("invalid --sort %q: field name is required", entry)
		}
		var ascending bool
		switch dir {
		case "", "asc", "ascending":
			ascending = true
		case "desc", "descending":
			ascending = false
		default:
			return nil, fmt.Errorf("invalid --sort %q: direction must be asc or desc", entry)
		}
		sorts = append(sorts, SortDescriptor{
			FieldName: field,
			Ascending: ascending,
		})
	}
	return sorts, nil
}

func parseScalarOrList(raw string) any {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && ((raw[0] == '"' && raw[len(raw)-1] == '"') || (raw[0] == '\'' && raw[len(raw)-1] == '\'')) {
		return raw[1 : len(raw)-1]
	}
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		var list []any
		if err := json.Unmarshal([]byte(raw), &list); err == nil {
			return list
		}
		inner := strings.TrimSpace(raw[1 : len(raw)-1])
		if inner == "" {
			return []any{}
		}
		items := strings.Split(inner, ",")
		out := make([]any, 0, len(items))
		for _, item := range items {
			out = append(out, parseScalarOrList(item))
		}
		return out
	}
	if strings.EqualFold(raw, "true") {
		return true
	}
	if strings.EqualFold(raw, "false") {
		return false
	}
	if i, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return i
	}
	if f, err := strconv.ParseFloat(raw, 64); err == nil {
		return f
	}
	return raw
}
