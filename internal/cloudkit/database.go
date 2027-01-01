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
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

const userTokenHeader = "X-Apple-CloudKit-User-Token"

// DatabaseClient calls Apple's CloudKit database API on api.icloud.apple.com
// with a CloudKit user token. It reaches the public, private and shared
// databases. Paths, bodies and responses follow Apple's CKTool JS 1.3.2.
type DatabaseClient struct {
	token      string
	baseURL    string
	httpClient *http.Client
	after      func(time.Duration) <-chan time.Time
}

var _ RecordsBackend = (*DatabaseClient)(nil)

// NewDatabaseClient returns a client that sends token through transport,
// gives each request its own ASC_TIMEOUT, and waits on after between retries
// of throttled reads.
func NewDatabaseClient(token string, transport http.RoundTripper, after func(time.Duration) <-chan time.Time) *DatabaseClient {
	return &DatabaseClient{
		token:   token,
		baseURL: managementBaseURL,
		httpClient: &http.Client{
			Transport:     transport,
			Timeout:       asc.ResolveTimeout(),
			CheckRedirect: refuseRedirect,
		},
		after: after,
	}
}

// Name reports the backend.
func (c *DatabaseClient) Name() string { return asc.CloudKitBackendUserToken }

// databasePath returns the path of the database of scope followed by suffix.
// The environment and database go uppercase, as Apple requires.
func databasePath(scope Scope, suffix string) (string, error) {
	env, err := ParseEnvironment(scope.Environment)
	if err != nil {
		return "", err
	}
	return "/v1/database/containers/" + url.PathEscape(scope.Container) + "/environments/" + env +
		"/databases/" + strings.ToUpper(scope.Database) + suffix, nil
}

// zonePath addresses a zone of another owner by its canonical name,
// _zoneName:ownerRecordName, which Apple reads as zoneID.ownerRecordName.
func zonePath(scope Scope, suffix string) (string, error) {
	zone := scope.Zone
	if scope.ZoneOwner != "" {
		zone = "_" + zone + ":" + scope.ZoneOwner
	}
	return databasePath(scope, "/zones/"+url.PathEscape(zone)+suffix)
}

type databaseFilter struct {
	FieldName  string         `json:"fieldName"`
	Type       string         `json:"type"`
	FieldValue map[string]any `json:"fieldValue"`
}

type databaseSort struct {
	FieldName string `json:"fieldName"`
	Order     string `json:"order"`
}

var databaseComparators = map[string]string{
	"NOT_LIST_CONTAINS": "LIST_NOT_CONTAINS", "NOT_LIST_CONTAINS_ANY": "LIST_NOT_CONTAINS_ANY",
}

func databaseFilters(filters []Filter) ([]databaseFilter, error) {
	out := make([]databaseFilter, 0, len(filters))
	for _, f := range filters {
		valueType, err := databaseValueType(f.Value)
		if err != nil {
			return nil, fmt.Errorf("filter on %q: %w", f.FieldName, err)
		}
		comparator := f.Comparator
		if renamed, ok := databaseComparators[comparator]; ok {
			comparator = renamed
		}
		out = append(out, databaseFilter{FieldName: f.FieldName, Type: comparator, FieldValue: map[string]any{"type": valueType, "value": f.Value}})
	}
	return out, nil
}

func databaseQuery(req QueryRequest) (map[string]any, error) {
	query := map[string]any{"recordType": req.RecordType}
	if len(req.Filters) > 0 {
		filters, err := databaseFilters(req.Filters)
		if err != nil {
			return nil, err
		}
		query["filters"] = filters
	}
	if len(req.Sorts) > 0 {
		sorts := make([]databaseSort, len(req.Sorts))
		for i, s := range req.Sorts {
			sorts[i] = databaseSort{FieldName: s.FieldName, Order: "ASC"}
			if !s.Ascending {
				sorts[i].Order = "DESC"
			}
		}
		query["sorts"] = sorts
	}
	return query, nil
}

// QueryRecords runs queryRecords, following continuation tokens when
// req.Paginate is set.
func (c *DatabaseClient) QueryRecords(ctx context.Context, scope Scope, req QueryRequest) (*QueryResult, error) {
	path, err := zonePath(scope, "/query")
	if err != nil {
		return nil, err
	}
	query, err := databaseQuery(req)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"query": query}
	if req.Limit > 0 {
		body["resultsLimit"] = req.Limit
	}
	if len(req.Fields) > 0 {
		body["requestedFields"] = req.Fields
	}
	if req.Continuation != "" {
		body["continuationToken"] = req.Continuation
	}
	result := &QueryResult{Records: []json.RawMessage{}, ContinuationKey: "continuationToken"}
	seen := map[string]bool{}
	for {
		var page struct {
			Records           []json.RawMessage `json:"records"`
			ContinuationToken string            `json:"continuationToken"`
		}
		if err := c.do(readonly.WithReadIntent(ctx), http.MethodPost, path, nil, body, &page); err != nil {
			return nil, err
		}
		result.Records = append(result.Records, page.Records...)
		result.Continuation = page.ContinuationToken
		if !req.Paginate || page.ContinuationToken == "" {
			return result, nil
		}
		// Apple can hand back a token after the last record; a repeated token
		// ends the query.
		if seen[page.ContinuationToken] {
			result.Continuation = ""
			return result, nil
		}
		seen[page.ContinuationToken] = true
		body["continuationToken"] = page.ContinuationToken
	}
}

type recordResult struct {
	Type       string          `json:"type"`
	RecordName string          `json:"recordName"`
	Record     json.RawMessage `json:"record"`
	ErrorCode  string          `json:"errorCode"`
	Message    string          `json:"message"`
}

func (c *DatabaseClient) lookup(ctx context.Context, scope Scope, names []string, fields []string) (json.RawMessage, []recordResult, error) {
	path, err := zonePath(scope, "/records/lookup")
	if err != nil {
		return nil, nil, err
	}
	body := map[string]any{"recordNames": names}
	if fields != nil {
		body["requestedFields"] = fields
	}
	var raw json.RawMessage
	if err := c.do(readonly.WithReadIntent(ctx), http.MethodPost, path, nil, body, &raw); err != nil {
		return nil, nil, err
	}
	var resp struct {
		RecordResults []recordResult `json:"recordResults"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, nil, fmt.Errorf("decode CloudKit response: %w", err)
	}
	if len(resp.RecordResults) != len(names) {
		return nil, nil, fmt.Errorf("CloudKit records/lookup returned %d results for %d records", len(resp.RecordResults), len(names))
	}
	return raw, resp.RecordResults, nil
}

// LookupRecords runs lookupRecords for names, at most MaxBatchSize of them.
func (c *DatabaseClient) LookupRecords(ctx context.Context, scope Scope, names []string) (json.RawMessage, []string, error) {
	raw, results, err := c.lookup(ctx, scope, names, nil)
	if err != nil {
		return nil, nil, err
	}
	existing, err := existingResults(names, results, nil)
	if err != nil {
		return nil, nil, err
	}
	var missing []string
	for _, name := range names {
		if _, ok := existing[name]; !ok {
			missing = append(missing, name)
		}
	}
	return raw, missing, nil
}

// lookupExisting returns the records among names that exist.
func (c *DatabaseClient) lookupExisting(ctx context.Context, scope Scope, names []string) (map[string]RecordSummary, error) {
	existing := make(map[string]RecordSummary, len(names))
	for start := 0; start < len(names); start += MaxBatchSize {
		batch := names[start:min(start+MaxBatchSize, len(names))]
		_, results, err := c.lookup(ctx, scope, batch, nil)
		if err != nil {
			return nil, err
		}
		if _, err := existingResults(batch, results, existing); err != nil {
			return nil, err
		}
	}
	return existing, nil
}

// existingResults adds the records among names that exist to existing,
// allocating it when nil. A NOT_FOUND error or a deleted result means the
// record is absent; any other error fails the lookup.
func existingResults(names []string, results []recordResult, existing map[string]RecordSummary) (map[string]RecordSummary, error) {
	if existing == nil {
		existing = make(map[string]RecordSummary, len(names))
	}
	for i, r := range results {
		switch {
		case r.Type == "existing":
			rec, err := SummarizeRecord(r.Record)
			if err != nil {
				return nil, err
			}
			existing[names[i]] = rec
		case r.Type == "deleted", r.ErrorCode == "NOT_FOUND":
		default:
			return nil, &RecordError{RecordName: names[i], ServerErrorCode: r.ErrorCode, Reason: r.Message}
		}
	}
	return existing, nil
}

// UpsertRecords creates absent records with createRecord and updates
// existing ones whose fields differ from the file with updateRecord, sending
// the current change tag or force=true with req.Force. It skips records whose
// fields already hold the file's values. A 4xx answer fails that record and
// the next one is sent; a rejected token or any other error stops the run.
func (c *DatabaseClient) UpsertRecords(ctx context.Context, scope Scope, req UpsertRequest) (*asc.CloudKitRecordsUpsertResult, error) {
	recordsPath, err := zonePath(scope, "/records")
	if err != nil {
		return nil, err
	}
	if !req.DryRun {
		if err := readonly.Check(ctx, http.MethodPost, readonly.Target(c.baseURL+recordsPath)); err != nil {
			return nil, err
		}
	}
	names := make([]string, len(req.Records))
	for i, r := range req.Records {
		names[i] = r.RecordName
	}
	existing, err := c.lookupExisting(ctx, scope, names)
	if err != nil {
		return nil, err
	}
	result, plan := planUpsert(scope, c.Name(), req, existing)
	result.Batches = len(plan)
	if req.DryRun {
		return result, nil
	}
	for i, p := range plan {
		fields, err := uploadAssetFields(ctx, p.record.Fields, req.OpenAsset, "assetType", c.assetUploader(scope, p.op.RecordType))
		if err == nil {
			fields, err = convertFieldTypes(fields, webServicesToDatabaseType, databaseValueType)
		}
		if err != nil {
			result.Failures = append(result.Failures, asc.CloudKitRecordFailure{RecordName: p.op.RecordName, OperationType: p.op.OperationType, Reason: err.Error()})
			continue
		}
		method, path, query := http.MethodPost, recordsPath, url.Values(nil)
		body := map[string]any{"recordType": p.op.RecordType, "fields": fields}
		if p.op.OperationType == OperationCreate {
			body["recordName"] = p.op.RecordName
		} else {
			method, path = http.MethodPut, recordsPath+"/"+url.PathEscape(p.op.RecordName)
			if p.op.OperationType == OperationForceUpdate {
				query = url.Values{"force": {"true"}}
			} else {
				body["recordChangeTag"] = p.op.RecordChangeTag
			}
		}
		var resp struct {
			Record json.RawMessage `json:"record"`
		}
		err = c.do(ctx, method, path, query, body, &resp)
		if err == nil {
			result.BatchesCompleted++
			result.Records = append(result.Records, resp.Record)
			if p.op.OperationType == OperationCreate {
				result.Created++
			} else {
				result.Updated++
			}
			continue
		}
		stop := c.recordFailure(err, p.op.RecordName, p.op.OperationType, &result.Failures, &result.NotConfirmed)
		if stop {
			result.NotSent = len(plan) - i - 1
			result.Error = err.Error()
			result.Failed = len(result.Failures)
			return result, fmt.Errorf("CloudKit %s of record %q failed; %d record(s) failed, %d not confirmed, %d not sent: %w",
				p.op.OperationType, p.op.RecordName, result.Failed, result.NotConfirmed, result.NotSent, err)
		}
	}
	result.Failed = len(result.Failures)
	return result, nil
}

// assetUploader returns the upload of one asset field of a record:
// createAssetUploadUrl hands out a URL, and the bytes go there.
func (c *DatabaseClient) assetUploader(scope Scope, recordType string) func(context.Context, string, io.Reader, int64) (json.RawMessage, error) {
	return func(ctx context.Context, field string, body io.Reader, size int64) (json.RawMessage, error) {
		path, err := zonePath(scope, "/assetUploadUrls")
		if err != nil {
			return nil, err
		}
		var resp struct {
			URL string `json:"url"`
		}
		if err := c.do(ctx, http.MethodPost, path, nil, map[string]any{"recordType": recordType, "fieldName": field, "size": size}, &resp); err != nil {
			return nil, err
		}
		client := &http.Client{Transport: c.httpClient.Transport, Timeout: asc.ResolveUploadTimeout(), CheckRedirect: refuseRedirect}
		return putAssetBytes(ctx, client, resp.URL, body, size)
	}
}

// recordFailure records err for one record operation and reports whether the
// run must stop: after a rejected token, or when the outcome is unknown.
func (c *DatabaseClient) recordFailure(err error, name, operation string, failures *[]asc.CloudKitRecordFailure, unsure *int) bool {
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok || apiErr.StatusCode < 400 || apiErr.StatusCode >= 500 {
		*unsure++
		return true
	}
	*failures = append(*failures, asc.CloudKitRecordFailure{RecordName: name, OperationType: operation, ServerErrorCode: apiErr.Message, Reason: apiErr.Error()})
	return errors.Is(err, ErrAuth)
}

// DeleteRecords looks the named records up and deletes the ones that exist,
// one deleteRecord call each; Apple answers 204 for an absent record, so
// absent records are reported as NOT_FOUND failures from the lookup. With
// dryRun it only looks them up.
func (c *DatabaseClient) DeleteRecords(ctx context.Context, scope Scope, names []string, dryRun bool) (*asc.CloudKitRecordsDeleteResult, error) {
	recordsPath, err := zonePath(scope, "/records/")
	if err != nil {
		return nil, err
	}
	result := newDeleteResult(c.Name(), scope, "", dryRun)
	existing, err := c.lookupExisting(ctx, scope, names)
	if err != nil {
		return nil, err
	}
	found := matchExisting(result, names, existing)
	if dryRun {
		result.RecordNames = found
		return result, nil
	}
	for i, name := range found {
		err := c.do(ctx, http.MethodDelete, recordsPath+url.PathEscape(name), nil, nil, nil)
		if err == nil {
			result.Deleted++
			result.RecordNames = append(result.RecordNames, name)
			continue
		}
		if c.recordFailure(err, name, OperationDelete, &result.Failures, &result.NotConfirmed) {
			result.NotSent = len(found) - i - 1
			result.Error = err.Error()
			result.Failed = len(result.Failures)
			return result, fmt.Errorf("CloudKit delete of record %q failed; %d record(s) failed, %d not confirmed, %d not sent: %w",
				name, result.Failed, result.NotConfirmed, result.NotSent, err)
		}
	}
	result.Failed = len(result.Failures)
	return result, nil
}

// DeleteRecordsByQuery runs Apple's deleteRecordsByQuery page by page. With
// dryRun Apple deletes nothing and counts the records it would delete.
func (c *DatabaseClient) DeleteRecordsByQuery(ctx context.Context, scope Scope, req QueryRequest, dryRun bool) (*asc.CloudKitRecordsDeleteResult, error) {
	path, err := zonePath(scope, "/deletionQuery")
	if err != nil {
		return nil, err
	}
	body := map[string]any{"recordType": req.RecordType, "resultsLimit": MaxBatchSize}
	if len(req.Filters) > 0 {
		filters, err := databaseFilters(req.Filters)
		if err != nil {
			return nil, err
		}
		body["filters"] = filters
	}
	if dryRun {
		body["dryRun"] = true
		ctx = readonly.WithReadIntent(ctx)
	}
	result := newDeleteResult(c.Name(), scope, req.RecordType, dryRun)
	seen := map[string]bool{}
	for {
		var page struct {
			ContinuationToken string `json:"continuationToken"`
			DeletedCount      *int   `json:"deletedCount"`
			Errors            []struct {
				ID      string `json:"id"`
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"errors"`
		}
		err := c.do(ctx, http.MethodPost, path, nil, body, &page)
		if err == nil && page.DeletedCount == nil {
			if len(page.Errors) == 0 {
				err = errors.New("CloudKit answered without a deleted count, so the outcome is unknown")
			}
			page.DeletedCount = new(int)
		}
		if err != nil {
			if dryRun {
				return nil, err
			}
			result.Error = err.Error()
			result.Failed = len(result.Failures)
			return result, fmt.Errorf("CloudKit deletion query failed after deleting %d record(s): %w", result.Deleted, err)
		}
		result.Matched += *page.DeletedCount + len(page.Errors)
		if !dryRun {
			result.Deleted += *page.DeletedCount
		}
		for _, e := range page.Errors {
			result.Failures = append(result.Failures, asc.CloudKitRecordFailure{RecordName: sanitize(e.ID), OperationType: OperationDelete, ServerErrorCode: sanitize(e.Code), Reason: sanitize(e.Message)})
		}
		if page.ContinuationToken == "" || seen[page.ContinuationToken] {
			break
		}
		seen[page.ContinuationToken] = true
		body["continuationToken"] = page.ContinuationToken
	}
	result.Failed = len(result.Failures)
	return result, nil
}

// ListZones returns Apple's getZones body. With paginate it follows
// continuationToken and returns every zone in one body without the token.
func (c *DatabaseClient) ListZones(ctx context.Context, scope Scope, paginate bool) (json.RawMessage, error) {
	path, err := databasePath(scope, "/zones")
	if err != nil {
		return nil, err
	}
	var zones []json.RawMessage
	var first map[string]json.RawMessage
	query := url.Values{}
	for {
		var raw json.RawMessage
		if err := c.do(ctx, http.MethodGet, path, query, nil, &raw); err != nil {
			return nil, err
		}
		if !paginate {
			return raw, nil
		}
		var page struct {
			ContinuationToken string            `json:"continuationToken"`
			Zones             []json.RawMessage `json:"zones"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("decode CloudKit response: %w", err)
		}
		if first == nil {
			if err := json.Unmarshal(raw, &first); err != nil || first == nil {
				return nil, fmt.Errorf("decode CloudKit response: zones page is not an object")
			}
		}
		zones = append(zones, page.Zones...)
		if page.ContinuationToken == "" || page.ContinuationToken == query.Get("continuationToken") {
			break
		}
		query.Set("continuationToken", page.ContinuationToken)
	}
	if zones == nil {
		zones = []json.RawMessage{}
	}
	encoded, err := json.Marshal(zones)
	if err != nil {
		return nil, err
	}
	first["zones"] = encoded
	delete(first, "continuationToken")
	return json.Marshal(first)
}

// DeleteZone deletes a zone and every record in it.
func (c *DatabaseClient) DeleteZone(ctx context.Context, scope Scope) error {
	path, err := zonePath(scope, "")
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil, nil)
}

// RecordChanges runs queryRecordChanges on a custom zone from changeToken
// (empty for the start of the zone's history). With paginate it follows
// changeToken while Apple reports moreComing and returns every result in one
// body holding the last changeToken.
func (c *DatabaseClient) RecordChanges(ctx context.Context, scope Scope, changeToken string, limit int, paginate bool) (json.RawMessage, error) {
	path, err := zonePath(scope, "/changes")
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if limit > 0 {
		body["resultsLimit"] = limit
	}
	var results []json.RawMessage
	seen := map[string]bool{"": true, changeToken: true}
	for {
		if changeToken != "" {
			body["changeToken"] = changeToken
		}
		var raw json.RawMessage
		if err := c.do(readonly.WithReadIntent(ctx), http.MethodPost, path, nil, body, &raw); err != nil {
			return nil, err
		}
		if !paginate {
			return raw, nil
		}
		var page struct {
			RecordResults []json.RawMessage `json:"recordResults"`
			MoreComing    bool              `json:"moreComing"`
			ChangeToken   string            `json:"changeToken"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("decode CloudKit response: %w", err)
		}
		results = append(results, page.RecordResults...)
		if page.MoreComing {
			if seen[page.ChangeToken] {
				return nil, errChangesStuck
			}
			seen[page.ChangeToken] = true
			changeToken = page.ChangeToken
			continue
		}
		if results == nil {
			results = []json.RawMessage{}
		}
		if page.ChangeToken != "" {
			changeToken = page.ChangeToken
		}
		return json.Marshal(map[string]any{"recordResults": results, "moreComing": false, "changeToken": changeToken})
	}
}

// CheckToken lists the zones of container's private database in environment:
// the cheapest read that proves Apple accepts the user token. It returns the
// token's user record name, which owns those zones. Apple answers 401 for
// getSessionUser with a user token.
func (c *DatabaseClient) CheckToken(ctx context.Context, container, environment string) (string, error) {
	path, err := databasePath(Scope{Container: container, Environment: environment, Database: DatabasePrivate}, "/zones")
	if err != nil {
		return "", err
	}
	var body struct {
		Zones []struct {
			OwnerRecordName string `json:"ownerRecordName"`
		} `json:"zones"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, nil, &body); err != nil {
		return "", err
	}
	for _, zone := range body.Zones {
		if zone.OwnerRecordName != "" {
			return sanitize(zone.OwnerRecordName), nil
		}
	}
	return "", nil
}

// do sends method path?query with body as JSON and decodes a 2xx body into
// out unless out is nil; an empty body is then an error. It refuses a write in read-only mode before sending.
// GETs and requests marked with readonly.WithReadIntent are retried on 429
// and 503; writes are never retried, because a write whose response was lost
// may already have been applied.
func (c *DatabaseClient) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	requestURL := c.baseURL + path
	if len(query) > 0 {
		requestURL += "?" + query.Encode()
	}
	if err := readonly.Check(ctx, method, readonly.Target(requestURL)); err != nil {
		return err
	}
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode CloudKit request: %w", err)
		}
		payload = encoded
	}
	retryable := method == http.MethodGet || readonly.HasReadIntent(ctx)
	for attempt := 0; ; attempt++ {
		data, err := c.send(ctx, method, requestURL, payload)
		if err == nil {
			if out == nil {
				return nil
			}
			if len(bytes.TrimSpace(data)) == 0 {
				return errors.New("CloudKit answered without a body, so the outcome is unknown")
			}
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("decode CloudKit response: %w", err)
			}
			return nil
		}
		apiErr, ok := errors.AsType[*APIError](err)
		if !retryable || !ok || (apiErr.StatusCode != http.StatusTooManyRequests && apiErr.StatusCode != http.StatusServiceUnavailable) || attempt == maxRetries {
			return err
		}
		delay := apiErr.RetryAfterDelay()
		if delay <= 0 {
			delay = fallbackBackoff << attempt
		}
		if delay > maxRetryDelay {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.after(delay):
		}
	}
}

func (c *DatabaseClient) send(ctx context.Context, method, requestURL string, payload []byte) ([]byte, error) {
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, reader)
	if err != nil {
		return nil, fmt.Errorf("create CloudKit request: %w", err)
	}
	req.Header.Set(userTokenHeader, c.token)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("CloudKit request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxManagementResponse+1))
	if err != nil {
		return nil, fmt.Errorf("read CloudKit response: %w", err)
	}
	if len(data) > maxManagementResponse {
		return nil, fmt.Errorf("CloudKit response exceeds %d bytes", maxManagementResponse)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAPIError(resp.StatusCode, resp.Header, data)
	}
	return data, nil
}
