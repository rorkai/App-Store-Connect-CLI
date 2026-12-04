package cloudkit

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

const (
	// DefaultWebServicesBaseURL is Apple's CloudKit Web Services host.
	DefaultWebServicesBaseURL = "https://api.apple-cloudkit.com"
	// MaxBatchSize is CloudKit's per-request cap for query results, lookups,
	// and modify operations.
	MaxBatchSize = 200
	// MaxRetryAfter caps how long a throttled read waits before retrying.
	MaxRetryAfter = 60 * time.Second

	defaultMaxRetries = 3
	defaultRetryBase  = 500 * time.Millisecond
)

// ClientOption configures a CloudKit Web Services Client.
type ClientOption func(*Client)

// Client calls CloudKit Web Services on a container's public database with a
// server-to-server key.
type Client struct {
	httpClient *http.Client
	baseURL    string
	keyID      string
	key        *ecdsa.PrivateKey
	now        func() time.Time
	sleep      func(context.Context, time.Duration) error
	retryBase  time.Duration
	maxRetries int
}

// LoadServerKey reads a server-to-server ECDSA P-256 private key PEM from path.
func LoadServerKey(path string) (*ecdsa.PrivateKey, error) {
	key, err := auth.LoadPrivateKey(path)
	if err != nil {
		return nil, fmt.Errorf("load CloudKit server-to-server private key: %w", err)
	}
	return key, nil
}

// NewClient returns a client that signs requests with keyID and key.
func NewClient(keyID string, key *ecdsa.PrivateKey, opts ...ClientOption) (*Client, error) {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" || key == nil {
		return nil, fmt.Errorf("%w: key ID and private key are required", ErrServerKey)
	}
	c := &Client{
		httpClient: &http.Client{Timeout: asc.ResolveTimeout(), CheckRedirect: refuseRedirect},
		baseURL:    DefaultWebServicesBaseURL,
		keyID:      keyID,
		key:        key,
		now:        time.Now,
		sleep:      sleepWithContext,
		retryBase:  defaultRetryBase,
		maxRetries: defaultMaxRetries,
	}
	for _, opt := range opts {
		opt(c)
	}
	c.baseURL = strings.TrimRight(c.baseURL, "/")
	return c, nil
}

// WithTransport sets the HTTP transport.
func WithTransport(transport http.RoundTripper) ClientOption {
	return func(c *Client) {
		c.httpClient = &http.Client{Timeout: c.httpClient.Timeout, Transport: transport, CheckRedirect: refuseRedirect}
	}
}

// refuseRedirect keeps a redirect from resending the signature headers and
// the request body to another host; the 3xx is returned as an API error.
func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// WithBaseURL overrides the CloudKit Web Services host.
func WithBaseURL(baseURL string) ClientOption {
	return func(c *Client) { c.baseURL = baseURL }
}

// WithNow overrides the clock used for request signatures.
func WithNow(now func() time.Time) ClientOption {
	return func(c *Client) { c.now = now }
}

// WithSleep overrides how the client waits between retries of throttled reads.
func WithSleep(sleep func(context.Context, time.Duration) error) ClientOption {
	return func(c *Client) { c.sleep = sleep }
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// SignRequest returns the server-to-server authentication headers for a
// request: an ECDSA signature over "[date]:[base64 SHA-256 of body]:[subpath]".
func SignRequest(key *ecdsa.PrivateKey, keyID string, now time.Time, subpath string, body []byte) (http.Header, error) {
	date := now.UTC().Format("2006-01-02T15:04:05Z")
	bodyHash := sha256.Sum256(body)
	message := date + ":" + base64.StdEncoding.EncodeToString(bodyHash[:]) + ":" + subpath
	digest := sha256.Sum256([]byte(message))
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return nil, fmt.Errorf("sign CloudKit request: %w", err)
	}
	headers := http.Header{}
	headers.Set("X-Apple-CloudKit-Request-KeyID", keyID)
	headers.Set("X-Apple-CloudKit-Request-ISO8601Date", date)
	headers.Set("X-Apple-CloudKit-Request-SignatureV1", base64.StdEncoding.EncodeToString(signature))
	return headers, nil
}

// Target names the container, environment, and zone of a request. The
// database is always public: server-to-server keys only reach it.
type Target struct {
	Container   string
	Environment string
	Zone        string
}

func (t Target) subpath(operation string) string {
	return fmt.Sprintf("/database/1/%s/%s/public/records/%s", url.PathEscape(t.Container), url.PathEscape(t.Environment), operation)
}

func (t Target) zoneID() map[string]string {
	if t.Zone == "" || t.Zone == "_defaultZone" {
		return nil
	}
	return map[string]string{"zoneName": t.Zone}
}

// RecordSummary is the part of a record or record fetch error dictionary this
// package reads. Records themselves pass through as raw JSON so field values,
// including INT64 numbers beyond 2^53, keep their exact text.
type RecordSummary struct {
	RecordName      string `json:"recordName"`
	RecordType      string `json:"recordType,omitempty"`
	RecordChangeTag string `json:"recordChangeTag,omitempty"`
	ServerErrorCode string `json:"serverErrorCode,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// SummarizeRecord decodes the identifying keys of a raw record dictionary.
func SummarizeRecord(raw json.RawMessage) (RecordSummary, error) {
	var summary RecordSummary
	if err := json.Unmarshal(raw, &summary); err != nil {
		return RecordSummary{}, fmt.Errorf("decode CloudKit record: %w", err)
	}
	return summary, nil
}

// QueryRequest configures records/query.
type QueryRequest struct {
	Target
	RecordType  string
	Filters     []Filter
	Sorts       []Sort
	DesiredKeys []string
	Limit       int
	Paginate    bool
}

// QueryResult is CloudKit's records/query response, with records from every
// fetched page.
type QueryResult struct {
	Records            []json.RawMessage `json:"records"`
	ContinuationMarker string            `json:"continuationMarker,omitempty"`
}

// QueryRecords runs records/query, following continuation markers when
// req.Paginate is set.
func (c *Client) QueryRecords(ctx context.Context, req QueryRequest) (*QueryResult, error) {
	query := map[string]any{"recordType": req.RecordType}
	if len(req.Filters) > 0 {
		query["filterBy"] = req.Filters
	}
	if len(req.Sorts) > 0 {
		query["sortBy"] = req.Sorts
	}
	body := map[string]any{"query": query}
	if req.Limit > 0 {
		body["resultsLimit"] = req.Limit
	}
	if zone := req.zoneID(); zone != nil {
		body["zoneID"] = zone
	}
	if len(req.DesiredKeys) > 0 {
		body["desiredKeys"] = req.DesiredKeys
	}

	result := &QueryResult{Records: []json.RawMessage{}}
	for {
		var page QueryResult
		if err := c.do(readonly.WithReadIntent(ctx), req.subpath("query"), body, &page); err != nil {
			return nil, err
		}
		result.Records = append(result.Records, page.Records...)
		result.ContinuationMarker = page.ContinuationMarker
		if !req.Paginate || page.ContinuationMarker == "" {
			return result, nil
		}
		body["continuationMarker"] = page.ContinuationMarker
	}
}

// InputRecord is one record to upsert. Fields hold CloudKit field value
// dictionaries as raw JSON.
type InputRecord struct {
	RecordName      string                     `json:"recordName"`
	RecordType      string                     `json:"recordType,omitempty"`
	RecordChangeTag string                     `json:"recordChangeTag,omitempty"`
	Fields          map[string]json.RawMessage `json:"fields"`
}

// ParseInputRecords decodes a JSON array of records, or {"records": [...]}.
// A field given as a bare value is wrapped as {"value": ...}; a field that is
// already an object with a "value" key is sent as is.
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
			return nil, fmt.Errorf("record[%d]: recordName is required", i)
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
			return nil, fmt.Errorf("record %q: recordType is required (set it in the file or pass --type)", r.RecordName)
		}
		if len(r.Fields) == 0 {
			return nil, fmt.Errorf("record %q: fields must not be empty", r.RecordName)
		}
		for name, value := range r.Fields {
			var dict map[string]json.RawMessage
			if json.Unmarshal(value, &dict) == nil {
				if _, ok := dict["value"]; ok {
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
	Target
	Records   []InputRecord
	Force     bool
	DryRun    bool
	BatchSize int
}

// PlannedOperation is one records/modify operation chosen for an input record.
type PlannedOperation struct {
	OperationType   string `json:"operationType"`
	RecordName      string `json:"recordName"`
	RecordType      string `json:"recordType"`
	RecordChangeTag string `json:"recordChangeTag,omitempty"`
}

// UpsertFailure is a record whose operation did not succeed.
type UpsertFailure struct {
	RecordName      string `json:"recordName"`
	OperationType   string `json:"operationType"`
	ServerErrorCode string `json:"serverErrorCode,omitempty"`
	Reason          string `json:"reason"`
}

// UpsertResult is the receipt of an upsert or the plan of a dry run.
// Created and Updated count planned operations on a dry run and succeeded
// operations otherwise. When a batch request fails, CloudKit applied none of
// its operations if it rejected the request with a 4xx status, so each one is
// a failure; otherwise (a transport error, timeout or 5xx) their outcome is
// unknown and NotConfirmed counts them. NotSent counts the operations in later
// batches, which were never sent.
type UpsertResult struct {
	Container        string             `json:"container"`
	Environment      string             `json:"environment"`
	Zone             string             `json:"zone"`
	DryRun           bool               `json:"dryRun"`
	Force            bool               `json:"force"`
	Total            int                `json:"total"`
	Created          int                `json:"created"`
	Updated          int                `json:"updated"`
	Failed           int                `json:"failed"`
	NotConfirmed     int                `json:"notConfirmed"`
	NotSent          int                `json:"notSent"`
	Batches          int                `json:"batches"`
	BatchesCompleted int                `json:"batchesCompleted"`
	Operations       []PlannedOperation `json:"operations"`
	Records          []json.RawMessage  `json:"records,omitempty"`
	Failures         []UpsertFailure    `json:"failures,omitempty"`
	Error            string             `json:"error,omitempty"`
}

type modifyOperation struct {
	OperationType string       `json:"operationType"`
	Record        modifyRecord `json:"record"`
}

type modifyRecord struct {
	RecordName      string                     `json:"recordName"`
	RecordType      string                     `json:"recordType"`
	RecordChangeTag string                     `json:"recordChangeTag,omitempty"`
	Fields          map[string]json.RawMessage `json:"fields"`
}

type recordsEnvelope struct {
	Records []json.RawMessage `json:"records"`
}

// LookupRecords fetches the named records with records/lookup and returns the
// existing ones by name. A NOT_FOUND entry means the record is absent; any
// other per-record error fails the lookup.
func (c *Client) LookupRecords(ctx context.Context, target Target, names []string) (map[string]RecordSummary, error) {
	existing := make(map[string]RecordSummary, len(names))
	for start := 0; start < len(names); start += MaxBatchSize {
		batch := names[start:min(start+MaxBatchSize, len(names))]
		refs := make([]map[string]string, len(batch))
		for i, name := range batch {
			refs[i] = map[string]string{"recordName": name}
		}
		body := map[string]any{"records": refs}
		if zone := target.zoneID(); zone != nil {
			body["zoneID"] = zone
		}
		var env recordsEnvelope
		if err := c.do(readonly.WithReadIntent(ctx), target.subpath("lookup"), body, &env); err != nil {
			return nil, err
		}
		if len(env.Records) != len(batch) {
			return nil, fmt.Errorf("CloudKit records/lookup returned %d results for %d records", len(env.Records), len(batch))
		}
		for i, raw := range env.Records {
			rec, err := SummarizeRecord(raw)
			if err != nil {
				return nil, err
			}
			name := rec.RecordName
			if name == "" {
				name = batch[i]
			}
			switch rec.ServerErrorCode {
			case "":
				existing[name] = rec
			case "NOT_FOUND":
			default:
				return nil, &RecordError{RecordName: name, ServerErrorCode: rec.ServerErrorCode, Reason: rec.Reason}
			}
		}
	}
	return existing, nil
}

// UpsertRecords creates absent records and updates existing ones. It looks
// records up first: an existing record is updated with its current change tag
// (or forceUpdate with req.Force), an absent one is created. Operations are
// sent in batches. When a batch request fails, the returned result reports
// the batches that completed before it, alongside the error.
func (c *Client) UpsertRecords(ctx context.Context, req UpsertRequest) (*UpsertResult, error) {
	if !req.DryRun {
		if err := readonly.Check(ctx, http.MethodPost, readonly.Target(c.baseURL+req.subpath("modify"))); err != nil {
			return nil, err
		}
	}
	batchSize := req.BatchSize
	if batchSize <= 0 || batchSize > MaxBatchSize {
		batchSize = MaxBatchSize
	}
	names := make([]string, len(req.Records))
	for i, r := range req.Records {
		names[i] = r.RecordName
	}
	existing, err := c.LookupRecords(ctx, req.Target, names)
	if err != nil {
		return nil, err
	}

	result := &UpsertResult{
		Container:   req.Container,
		Environment: req.Environment,
		Zone:        req.Zone,
		DryRun:      req.DryRun,
		Force:       req.Force,
		Total:       len(req.Records),
		Batches:     (len(req.Records) + batchSize - 1) / batchSize,
		Operations:  make([]PlannedOperation, 0, len(req.Records)),
	}
	ops := make([]modifyOperation, 0, len(req.Records))
	for _, r := range req.Records {
		op := modifyOperation{OperationType: "create", Record: modifyRecord{RecordName: r.RecordName, RecordType: r.RecordType, Fields: r.Fields}}
		if current, found := existing[r.RecordName]; found {
			switch {
			case req.Force:
				op.OperationType = "forceUpdate"
			default:
				op.OperationType = "update"
				op.Record.RecordChangeTag = r.RecordChangeTag
				if op.Record.RecordChangeTag == "" {
					op.Record.RecordChangeTag = current.RecordChangeTag
				}
			}
		}
		ops = append(ops, op)
		result.Operations = append(result.Operations, PlannedOperation{
			OperationType:   op.OperationType,
			RecordName:      op.Record.RecordName,
			RecordType:      op.Record.RecordType,
			RecordChangeTag: op.Record.RecordChangeTag,
		})
	}
	if req.DryRun {
		for _, op := range ops {
			if op.OperationType == "create" {
				result.Created++
			} else {
				result.Updated++
			}
		}
		return result, nil
	}

	for start := 0; start < len(ops); start += batchSize {
		batch := ops[start:min(start+batchSize, len(ops))]
		body := map[string]any{"operations": batch, "atomic": false}
		if zone := req.zoneID(); zone != nil {
			body["zoneID"] = zone
		}
		var env recordsEnvelope
		if err := c.do(ctx, req.subpath("modify"), body, &env); err != nil {
			if apiErr, ok := errors.AsType[*APIError](err); ok && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
				for _, op := range batch {
					result.Failures = append(result.Failures, UpsertFailure{
						RecordName:      op.Record.RecordName,
						OperationType:   op.OperationType,
						ServerErrorCode: apiErr.ServerErrorCode,
						Reason:          apiErr.Error(),
					})
				}
			} else {
				result.NotConfirmed = len(batch)
			}
			result.NotSent = len(ops) - start - len(batch)
			result.Failed = len(result.Failures)
			result.Error = err.Error()
			return result, fmt.Errorf("CloudKit records/modify batch %d of %d failed after %d completed batch(es); %d operation(s) failed, %d not confirmed, %d not sent: %w",
				result.BatchesCompleted+1, result.Batches, result.BatchesCompleted, result.Failed, result.NotConfirmed, result.NotSent, err)
		}
		result.BatchesCompleted++
		for i, op := range batch {
			failure := UpsertFailure{RecordName: op.Record.RecordName, OperationType: op.OperationType}
			if i >= len(env.Records) {
				failure.Reason = "CloudKit returned no result for this operation"
				result.Failures = append(result.Failures, failure)
				continue
			}
			rec, err := SummarizeRecord(env.Records[i])
			if err != nil {
				failure.Reason = err.Error()
				result.Failures = append(result.Failures, failure)
				continue
			}
			if rec.RecordName != "" && rec.RecordName != op.Record.RecordName {
				failure.Reason = fmt.Sprintf("CloudKit returned the result for record %q in this operation's position", asc.SanitizeTerminalText(rec.RecordName))
				result.Failures = append(result.Failures, failure)
				continue
			}
			if rec.ServerErrorCode != "" {
				failure.ServerErrorCode = asc.SanitizeTerminalText(rec.ServerErrorCode)
				failure.Reason = asc.SanitizeTerminalText(rec.Reason)
				result.Failures = append(result.Failures, failure)
				continue
			}
			result.Records = append(result.Records, env.Records[i])
			if op.OperationType == "create" {
				result.Created++
			} else {
				result.Updated++
			}
		}
	}
	result.Failed = len(result.Failures)
	return result, nil
}

// do sends a signed POST. Requests marked with readonly.WithReadIntent are
// retried on 429 and 503; records/modify is never retried, because a create
// or update whose response was lost may already have been applied.
func (c *Client) do(ctx context.Context, subpath string, payload, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode CloudKit request: %w", err)
	}
	requestURL := c.baseURL + subpath
	if err := readonly.Check(ctx, http.MethodPost, readonly.Target(requestURL)); err != nil {
		return err
	}
	retryable := readonly.HasReadIntent(ctx)
	for attempt := 0; ; attempt++ {
		headers, err := SignRequest(c.key, c.keyID, c.now(), subpath, body)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("create CloudKit request: %w", err)
		}
		req.Header = headers
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return fmt.Errorf("CloudKit request failed: %w", err)
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("read CloudKit response: %w", readErr)
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if err := json.Unmarshal(respBody, out); err != nil {
				return fmt.Errorf("decode CloudKit response: %w", err)
			}
			return nil
		}
		apiErr := parseAPIError(resp.StatusCode, respBody, resp.Header.Get("Retry-After"))
		throttled := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable
		if !retryable || !throttled || attempt >= c.maxRetries {
			return apiErr
		}
		delay := c.retryBase << attempt
		if apiErr.RetryAfter > 0 {
			delay = apiErr.RetryAfter
		}
		if err := c.sleep(ctx, min(delay, MaxRetryAfter)); err != nil {
			return err
		}
	}
}

func parseAPIError(status int, body []byte, retryAfterHeader string) *APIError {
	var payload struct {
		ServerErrorCode string  `json:"serverErrorCode"`
		Reason          string  `json:"reason"`
		RetryAfter      float64 `json:"retryAfter"`
	}
	_ = json.Unmarshal(body, &payload)
	apiErr := &APIError{
		StatusCode:      status,
		ServerErrorCode: asc.SanitizeTerminalText(strings.TrimSpace(payload.ServerErrorCode)),
		Reason:          asc.SanitizeTerminalText(strings.TrimSpace(payload.Reason)),
	}
	if seconds, err := strconv.ParseFloat(strings.TrimSpace(retryAfterHeader), 64); err == nil && seconds > 0 {
		apiErr.RetryAfter = time.Duration(seconds * float64(time.Second))
	} else if payload.RetryAfter > 0 {
		apiErr.RetryAfter = time.Duration(payload.RetryAfter * float64(time.Second))
	}
	return apiErr
}

// Filter is a CloudKit query filter dictionary.
type Filter struct {
	FieldName  string         `json:"fieldName"`
	Comparator string         `json:"comparator"`
	FieldValue map[string]any `json:"fieldValue"`
}

// Sort is a CloudKit query sort descriptor.
type Sort struct {
	FieldName string `json:"fieldName"`
	Ascending bool   `json:"ascending"`
}

var comparatorAliases = map[string]string{
	"==": "EQUALS", "=": "EQUALS", "!=": "NOT_EQUALS",
	"<": "LESS_THAN", "<=": "LESS_THAN_OR_EQUALS",
	">": "GREATER_THAN", ">=": "GREATER_THAN_OR_EQUALS",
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
	return Filter{FieldName: parts[0], Comparator: comparator, FieldValue: map[string]any{"value": value}}, nil
}

func parseFilterValue(raw string) (any, error) {
	if len(raw) >= 2 && (raw[0] == '"' || raw[0] == '\'') && raw[len(raw)-1] == raw[0] {
		return raw[1 : len(raw)-1], nil
	}
	if strings.HasPrefix(raw, "[") {
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		var list []any
		if err := decoder.Decode(&list); err != nil {
			return nil, fmt.Errorf("list value must be a JSON array: %w", err)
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

var jsonNumberPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

func boolAsInt64(b bool) json.Number {
	if b {
		return "1"
	}
	return "0"
}

// ParseSort parses "field", "field:asc", or "field:desc".
func ParseSort(raw string) (Sort, error) {
	field, direction, _ := strings.Cut(strings.TrimSpace(raw), ":")
	field = strings.TrimSpace(field)
	if field == "" {
		return Sort{}, fmt.Errorf("invalid sort %q: field name is required", raw)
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

// RecordError is a per-record error from records/lookup that is not NOT_FOUND.
type RecordError struct {
	RecordName      string
	ServerErrorCode string
	Reason          string
}

func (e *RecordError) Error() string {
	return fmt.Sprintf("CloudKit could not look up record %q: %s: %s",
		asc.SanitizeTerminalText(e.RecordName), asc.SanitizeTerminalText(e.ServerErrorCode), asc.SanitizeTerminalText(e.Reason))
}

// Unwrap classifies authentication errors as ErrServerKey.
func (e *RecordError) Unwrap() error {
	return classifyServerErrorCode(e.ServerErrorCode)
}

// APIError is a CloudKit Web Services error response.
type APIError struct {
	StatusCode      int
	ServerErrorCode string
	Reason          string
	RetryAfter      time.Duration
}

func (e *APIError) Error() string {
	parts := []string{fmt.Sprintf("CloudKit HTTP %d", e.StatusCode)}
	if e.ServerErrorCode != "" {
		parts = append(parts, e.ServerErrorCode)
	}
	if e.Reason != "" {
		parts = append(parts, e.Reason)
	} else {
		parts = append(parts, http.StatusText(e.StatusCode))
	}
	return strings.Join(parts, ": ")
}

// HTTPStatusCode reports the response status for exit codes and telemetry.
func (e *APIError) HTTPStatusCode() int {
	return e.StatusCode
}

// Unwrap classifies a rejected server-to-server key as ErrServerKey.
func (e *APIError) Unwrap() error {
	if e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusMisdirectedRequest {
		return ErrServerKey
	}
	return classifyServerErrorCode(e.ServerErrorCode)
}

func classifyServerErrorCode(code string) error {
	switch code {
	case "AUTHENTICATION_FAILED", "AUTHENTICATION_REQUIRED":
		return ErrServerKey
	}
	return nil
}
