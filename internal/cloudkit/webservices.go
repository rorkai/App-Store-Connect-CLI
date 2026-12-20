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
	"math"
	"net/http"
	"net/url"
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
	// MaxRetryAfter caps how long a throttled read waits before retrying.
	MaxRetryAfter = 60 * time.Second

	defaultMaxRetries = 3
	defaultRetryBase  = 500 * time.Millisecond
	maxWebResponse    = 64 << 20
)

// ClientOption configures a WebServicesClient.
type ClientOption func(*WebServicesClient)

// WebServicesClient calls CloudKit Web Services on a container's public
// database with a server-to-server key.
type WebServicesClient struct {
	httpClient *http.Client
	baseURL    string
	keyID      string
	key        *ecdsa.PrivateKey
	now        func() time.Time
	sleep      func(context.Context, time.Duration) error
	retryBase  time.Duration
	maxRetries int
}

var _ RecordsBackend = (*WebServicesClient)(nil)

// LoadServerKey reads a server-to-server ECDSA P-256 private key PEM from path.
func LoadServerKey(path string) (*ecdsa.PrivateKey, error) {
	key, err := auth.LoadPrivateKey(path)
	if err != nil {
		return nil, fmt.Errorf("load CloudKit server-to-server private key: %w", err)
	}
	return key, nil
}

// NewWebServicesClient returns a client that signs requests with keyID and
// key. Each request gets its own ASC_TIMEOUT.
func NewWebServicesClient(keyID string, key *ecdsa.PrivateKey, opts ...ClientOption) *WebServicesClient {
	c := &WebServicesClient{
		httpClient: &http.Client{Timeout: asc.ResolveTimeout(), CheckRedirect: refuseRedirect},
		baseURL:    DefaultWebServicesBaseURL,
		keyID:      strings.TrimSpace(keyID),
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
	return c
}

// WithTransport sets the HTTP transport.
func WithTransport(transport http.RoundTripper) ClientOption {
	return func(c *WebServicesClient) {
		c.httpClient = &http.Client{Timeout: c.httpClient.Timeout, Transport: transport, CheckRedirect: refuseRedirect}
	}
}

// refuseRedirect keeps a redirect from resending credentials and the request
// body to another host; the 3xx is returned as an API error.
func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// WithBaseURL overrides the CloudKit Web Services host.
func WithBaseURL(baseURL string) ClientOption {
	return func(c *WebServicesClient) { c.baseURL = baseURL }
}

// WithSleep overrides how the client waits between retries of throttled reads.
func WithSleep(sleep func(context.Context, time.Duration) error) ClientOption {
	return func(c *WebServicesClient) { c.sleep = sleep }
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

// Name reports the backend.
func (c *WebServicesClient) Name() string { return asc.CloudKitBackendWebServices }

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

func webSubpath(scope Scope, operation string) string {
	return fmt.Sprintf("/database/1/%s/%s/public/records/%s", url.PathEscape(scope.Container), url.PathEscape(scope.Environment), operation)
}

func webZoneID(scope Scope) map[string]string {
	if scope.Zone == "" || scope.Zone == DefaultZone {
		return nil
	}
	return map[string]string{"zoneName": scope.Zone}
}

type webFilter struct {
	FieldName  string         `json:"fieldName"`
	Comparator string         `json:"comparator"`
	FieldValue map[string]any `json:"fieldValue"`
}

func webQuery(req QueryRequest) map[string]any {
	query := map[string]any{"recordType": req.RecordType}
	if len(req.Filters) > 0 {
		filters := make([]webFilter, len(req.Filters))
		for i, f := range req.Filters {
			filters[i] = webFilter{FieldName: f.FieldName, Comparator: f.Comparator, FieldValue: map[string]any{"value": f.Value}}
		}
		query["filterBy"] = filters
	}
	if len(req.Sorts) > 0 {
		query["sortBy"] = req.Sorts
	}
	return query
}

// QueryRecords runs records/query, following continuation markers when
// req.Paginate is set.
func (c *WebServicesClient) QueryRecords(ctx context.Context, scope Scope, req QueryRequest) (*QueryResult, error) {
	body := map[string]any{"query": webQuery(req)}
	if req.Limit > 0 {
		body["resultsLimit"] = req.Limit
	}
	if zone := webZoneID(scope); zone != nil {
		body["zoneID"] = zone
	}
	if len(req.Fields) > 0 {
		body["desiredKeys"] = req.Fields
	}
	if req.Continuation != "" {
		body["continuationMarker"] = req.Continuation
	}
	result := &QueryResult{Records: []json.RawMessage{}, ContinuationKey: "continuationMarker"}
	seen := map[string]bool{}
	for {
		var page struct {
			Records            []json.RawMessage `json:"records"`
			ContinuationMarker string            `json:"continuationMarker"`
		}
		if err := c.do(readonly.WithReadIntent(ctx), webSubpath(scope, "query"), body, &page); err != nil {
			return nil, err
		}
		result.Records = append(result.Records, page.Records...)
		result.Continuation = page.ContinuationMarker
		if !req.Paginate || page.ContinuationMarker == "" {
			return result, nil
		}
		if seen[page.ContinuationMarker] {
			result.Continuation = ""
			return result, nil
		}
		seen[page.ContinuationMarker] = true
		body["continuationMarker"] = page.ContinuationMarker
	}
}

type recordsEnvelope struct {
	Records []json.RawMessage `json:"records"`
}

// LookupRecords runs records/lookup for names, at most MaxBatchSize of them.
func (c *WebServicesClient) LookupRecords(ctx context.Context, scope Scope, names []string) (json.RawMessage, []string, error) {
	refs := make([]map[string]string, len(names))
	for i, name := range names {
		refs[i] = map[string]string{"recordName": name}
	}
	body := map[string]any{"records": refs}
	if zone := webZoneID(scope); zone != nil {
		body["zoneID"] = zone
	}
	var raw json.RawMessage
	if err := c.do(readonly.WithReadIntent(ctx), webSubpath(scope, "lookup"), body, &raw); err != nil {
		return nil, nil, err
	}
	var env recordsEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, nil, fmt.Errorf("decode CloudKit response: %w", err)
	}
	existing, err := webLookupResults(env, names)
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

// webLookupResults maps lookup results to the records that exist. A
// NOT_FOUND entry means the record is absent; any other per-record error
// fails the lookup.
func webLookupResults(env recordsEnvelope, batch []string) (map[string]RecordSummary, error) {
	if len(env.Records) != len(batch) {
		return nil, fmt.Errorf("CloudKit records/lookup returned %d results for %d records", len(env.Records), len(batch))
	}
	existing := make(map[string]RecordSummary, len(batch))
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
	return existing, nil
}

func (c *WebServicesClient) lookupExisting(ctx context.Context, scope Scope, names []string) (map[string]RecordSummary, error) {
	existing := make(map[string]RecordSummary, len(names))
	for start := 0; start < len(names); start += MaxBatchSize {
		batch := names[start:min(start+MaxBatchSize, len(names))]
		refs := make([]map[string]string, len(batch))
		for i, name := range batch {
			refs[i] = map[string]string{"recordName": name}
		}
		body := map[string]any{"records": refs}
		if zone := webZoneID(scope); zone != nil {
			body["zoneID"] = zone
		}
		var env recordsEnvelope
		if err := c.do(readonly.WithReadIntent(ctx), webSubpath(scope, "lookup"), body, &env); err != nil {
			return nil, err
		}
		found, err := webLookupResults(env, batch)
		if err != nil {
			return nil, err
		}
		for name, rec := range found {
			existing[name] = rec
		}
	}
	return existing, nil
}

type modifyOperation struct {
	OperationType string       `json:"operationType"`
	Record        modifyRecord `json:"record"`
}

type modifyRecord struct {
	RecordName      string                     `json:"recordName"`
	RecordType      string                     `json:"recordType,omitempty"`
	RecordChangeTag string                     `json:"recordChangeTag,omitempty"`
	Fields          map[string]json.RawMessage `json:"fields,omitempty"`
}

// UpsertRecords creates absent records, updates existing ones whose fields
// differ from the file, and skips the rest. An update sends the record's
// current change tag, or forceUpdate with req.Force. Operations are sent in
// batches; when a batch request fails, the result reports the batches that
// completed before it, alongside the error.
func (c *WebServicesClient) UpsertRecords(ctx context.Context, scope Scope, req UpsertRequest) (*asc.CloudKitRecordsUpsertResult, error) {
	if !req.DryRun {
		if err := readonly.Check(ctx, http.MethodPost, readonly.Target(c.baseURL+webSubpath(scope, "modify"))); err != nil {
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
	existing, err := c.lookupExisting(ctx, scope, names)
	if err != nil {
		return nil, err
	}
	result, plan := planUpsert(scope, c.Name(), req, existing)
	result.Batches = (len(plan) + batchSize - 1) / batchSize
	if req.DryRun {
		return result, nil
	}
	ops := make([]modifyOperation, 0, len(plan))
	for _, p := range plan {
		fields, err := uploadAssetFields(ctx, p.record.Fields, req.OpenAsset, "ASSETID", c.assetUploader(scope, p.op.RecordType, p.op.RecordName))
		if err == nil {
			fields, err = convertFieldTypes(fields, databaseToWebServicesType, nil)
		}
		if err != nil {
			result.Failures = append(result.Failures, asc.CloudKitRecordFailure{RecordName: p.op.RecordName, OperationType: p.op.OperationType, Reason: err.Error()})
			continue
		}
		op := modifyOperation{OperationType: p.op.OperationType, Record: modifyRecord{
			RecordName: p.op.RecordName, RecordType: p.op.RecordType, Fields: fields,
		}}
		if p.op.OperationType == OperationUpdate {
			op.Record.RecordChangeTag = p.op.RecordChangeTag
		}
		ops = append(ops, op)
	}
	result.Batches = (len(ops) + batchSize - 1) / batchSize
	err = c.modify(ctx, scope, ops, batchSize, &modifyTally{
		batches:   &result.BatchesCompleted,
		failures:  &result.Failures,
		unsure:    &result.NotConfirmed,
		notSent:   &result.NotSent,
		errorText: &result.Error,
		succeeded: func(op modifyOperation, raw json.RawMessage) {
			result.Records = append(result.Records, raw)
			if op.OperationType == OperationCreate {
				result.Created++
			} else {
				result.Updated++
			}
		},
	})
	result.Failed = len(result.Failures)
	return result, err
}

// assetUploader returns the upload of one asset field of a record: Web
// Services assets/upload hands out a URL, and the bytes go there.
func (c *WebServicesClient) assetUploader(scope Scope, recordType, recordName string) func(context.Context, string, io.Reader, int64) (json.RawMessage, error) {
	return func(ctx context.Context, field string, body io.Reader, size int64) (json.RawMessage, error) {
		subpath := fmt.Sprintf("/database/1/%s/%s/public/assets/upload", url.PathEscape(scope.Container), url.PathEscape(scope.Environment))
		request := map[string]any{"tokens": []map[string]string{{"recordName": recordName, "recordType": recordType, "fieldName": field}}}
		if zone := webZoneID(scope); zone != nil {
			request["zoneID"] = zone
		}
		var resp struct {
			Tokens []struct {
				URL string `json:"url"`
			} `json:"tokens"`
		}
		if err := c.do(ctx, subpath, request, &resp); err != nil {
			return nil, err
		}
		if len(resp.Tokens) != 1 {
			return nil, fmt.Errorf("CloudKit assets/upload returned %d upload URLs for 1 asset", len(resp.Tokens))
		}
		return putAssetBytes(ctx, c.uploadClient(), resp.Tokens[0].URL, body, size)
	}
}

func (c *WebServicesClient) uploadClient() *http.Client {
	return &http.Client{Transport: c.httpClient.Transport, Timeout: asc.ResolveUploadTimeout(), CheckRedirect: refuseRedirect}
}

// DeleteRecords looks the named records up and deletes the ones that exist
// with forceDelete operations; Apple reports a forceDelete of an absent
// record as a success, so absent records are reported as NOT_FOUND failures
// from the lookup. With dryRun it only looks them up.
func (c *WebServicesClient) DeleteRecords(ctx context.Context, scope Scope, names []string, dryRun bool) (*asc.CloudKitRecordsDeleteResult, error) {
	result := newDeleteResult(c.Name(), scope, "", dryRun)
	existing, err := c.lookupExisting(ctx, scope, names)
	if err != nil {
		return nil, err
	}
	found := matchExisting(result, names, existing)
	if dryRun || len(found) == 0 {
		result.RecordNames = found
		return result, nil
	}
	return result, c.deleteNames(ctx, scope, found, result)
}

// matchExisting records the names that do not exist as NOT_FOUND failures and
// returns the ones that do.
func matchExisting(result *asc.CloudKitRecordsDeleteResult, names []string, existing map[string]RecordSummary) []string {
	var found []string
	for _, name := range names {
		if _, ok := existing[name]; ok {
			found = append(found, name)
		} else {
			result.Failures = append(result.Failures, asc.CloudKitRecordFailure{RecordName: name, OperationType: OperationDelete, ServerErrorCode: "NOT_FOUND", Reason: "Record not found"})
		}
	}
	result.Matched = len(found)
	result.Failed = len(result.Failures)
	return found
}

// DeleteRecordsByQuery queries every record that matches req and deletes
// them with forceDelete operations. With dryRun it only counts them.
func (c *WebServicesClient) DeleteRecordsByQuery(ctx context.Context, scope Scope, req QueryRequest, dryRun bool) (*asc.CloudKitRecordsDeleteResult, error) {
	req.Paginate, req.Limit, req.Sorts = true, MaxBatchSize, nil
	page, err := c.QueryRecords(ctx, scope, req)
	if err != nil {
		return nil, err
	}
	result := newDeleteResult(c.Name(), scope, req.RecordType, dryRun)
	names := make([]string, 0, len(page.Records))
	for _, raw := range page.Records {
		rec, err := SummarizeRecord(raw)
		if err != nil {
			return nil, err
		}
		names = append(names, rec.RecordName)
	}
	result.Matched = len(names)
	if dryRun {
		result.RecordNames = names
		return result, nil
	}
	if len(names) == 0 {
		return result, nil
	}
	return result, c.deleteNames(ctx, scope, names, result)
}

func (c *WebServicesClient) deleteNames(ctx context.Context, scope Scope, names []string, result *asc.CloudKitRecordsDeleteResult) error {
	if err := readonly.Check(ctx, http.MethodPost, readonly.Target(c.baseURL+webSubpath(scope, "modify"))); err != nil {
		return err
	}
	ops := make([]modifyOperation, len(names))
	for i, name := range names {
		ops[i] = modifyOperation{OperationType: "forceDelete", Record: modifyRecord{RecordName: name}}
	}
	batches := 0
	err := c.modify(ctx, scope, ops, MaxBatchSize, &modifyTally{
		batches:   &batches,
		failures:  &result.Failures,
		unsure:    &result.NotConfirmed,
		notSent:   &result.NotSent,
		errorText: &result.Error,
		succeeded: func(op modifyOperation, _ json.RawMessage) {
			result.Deleted++
			result.RecordNames = append(result.RecordNames, op.Record.RecordName)
		},
	})
	result.Failed = len(result.Failures)
	return err
}

func newDeleteResult(backend string, scope Scope, recordType string, dryRun bool) *asc.CloudKitRecordsDeleteResult {
	return &asc.CloudKitRecordsDeleteResult{
		Backend:     backend,
		Container:   scope.Container,
		Environment: scope.Environment,
		Database:    scope.Database,
		Zone:        scope.Zone,
		RecordType:  recordType,
		DryRun:      dryRun,
	}
}

// modifyTally collects the outcome of modify batches into a receipt.
type modifyTally struct {
	batches   *int
	failures  *[]asc.CloudKitRecordFailure
	unsure    *int
	notSent   *int
	errorText *string
	succeeded func(op modifyOperation, raw json.RawMessage)
}

// modify sends ops in records/modify batches. A batch CloudKit rejects with a
// 4xx status applied none of its operations, so each one fails; after any
// other error the batch's outcome is unknown. Later batches are not sent.
func (c *WebServicesClient) modify(ctx context.Context, scope Scope, ops []modifyOperation, batchSize int, tally *modifyTally) error {
	total := (len(ops) + batchSize - 1) / batchSize
	for start := 0; start < len(ops); start += batchSize {
		batch := ops[start:min(start+batchSize, len(ops))]
		body := map[string]any{"operations": batch, "atomic": false}
		if zone := webZoneID(scope); zone != nil {
			body["zoneID"] = zone
		}
		var env recordsEnvelope
		if err := c.do(ctx, webSubpath(scope, "modify"), body, &env); err != nil {
			if apiErr, ok := errors.AsType[*WebServicesError](err); ok && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
				for _, op := range batch {
					*tally.failures = append(*tally.failures, asc.CloudKitRecordFailure{
						RecordName:      op.Record.RecordName,
						OperationType:   op.OperationType,
						ServerErrorCode: apiErr.ServerErrorCode,
						Reason:          apiErr.Error(),
					})
				}
			} else {
				*tally.unsure = len(batch)
			}
			*tally.notSent = len(ops) - start - len(batch)
			*tally.errorText = err.Error()
			return fmt.Errorf("CloudKit records/modify batch %d of %d failed after %d completed batch(es); %d operation(s) failed, %d not confirmed, %d not sent: %w",
				*tally.batches+1, total, *tally.batches, len(*tally.failures), *tally.unsure, *tally.notSent, err)
		}
		*tally.batches++
		for i, op := range batch {
			failure := asc.CloudKitRecordFailure{RecordName: op.Record.RecordName, OperationType: op.OperationType}
			if i >= len(env.Records) {
				failure.Reason = "CloudKit returned no result for this operation"
				*tally.failures = append(*tally.failures, failure)
				continue
			}
			rec, err := SummarizeRecord(env.Records[i])
			if err != nil {
				failure.Reason = err.Error()
				*tally.failures = append(*tally.failures, failure)
				continue
			}
			if rec.RecordName != "" && rec.RecordName != op.Record.RecordName {
				failure.Reason = fmt.Sprintf("CloudKit returned the result for record %q in this operation's position", sanitize(rec.RecordName))
				*tally.failures = append(*tally.failures, failure)
				continue
			}
			if rec.ServerErrorCode != "" {
				failure.ServerErrorCode = sanitize(rec.ServerErrorCode)
				failure.Reason = sanitize(rec.Reason)
				*tally.failures = append(*tally.failures, failure)
				continue
			}
			tally.succeeded(op, env.Records[i])
		}
	}
	return nil
}

// do sends a signed POST. Requests marked with readonly.WithReadIntent are
// retried on 429 and 503; records/modify is never retried, because a write
// whose response was lost may already have been applied.
func (c *WebServicesClient) do(ctx context.Context, subpath string, payload, out any) error {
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
		respBody, readErr := readWebResponse(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if err := json.Unmarshal(respBody, out); err != nil {
				return fmt.Errorf("decode CloudKit response: %w", err)
			}
			return nil
		}
		apiErr := parseWebServicesError(resp.StatusCode, respBody, resp.Header.Get("Retry-After"))
		throttled := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable
		if !retryable || !throttled || attempt >= c.maxRetries {
			return apiErr
		}
		if err := c.waitForRetry(ctx, attempt, apiErr); err != nil {
			return err
		}
	}
}

// doGet sends a signed GET and retries 429 and 503 responses.
func (c *WebServicesClient) doGet(ctx context.Context, subpath string) ([]byte, error) {
	requestURL := c.baseURL + subpath
	if err := readonly.Check(ctx, http.MethodGet, readonly.Target(requestURL)); err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		headers, err := SignRequest(c.key, c.keyID, c.now(), subpath, nil)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, http.NoBody)
		if err != nil {
			return nil, fmt.Errorf("create CloudKit request: %w", err)
		}
		req.Header = headers
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("CloudKit request failed: %w", err)
		}
		respBody, readErr := readWebResponse(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return respBody, nil
		}
		apiErr := parseWebServicesError(resp.StatusCode, respBody, resp.Header.Get("Retry-After"))
		throttled := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable
		if !throttled || attempt >= c.maxRetries {
			return nil, apiErr
		}
		if err := c.waitForRetry(ctx, attempt, apiErr); err != nil {
			return nil, err
		}
	}
}

func (c *WebServicesClient) waitForRetry(ctx context.Context, attempt int, apiErr *WebServicesError) error {
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return apiErr
		}
		return err
	}
	delay := c.retryBase << attempt
	if apiErr.RetryAfter > 0 {
		delay = apiErr.RetryAfter
	}
	if deadline, ok := ctx.Deadline(); ok && deadline.Sub(c.now()) <= delay {
		return apiErr
	}
	wait := min(delay, MaxRetryAfter)
	if err := c.sleep(ctx, wait); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return apiErr
		}
		return err
	}
	return nil
}

// readWebResponse reads a response body of at most maxWebResponse bytes.
func readWebResponse(body io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxWebResponse+1))
	if err != nil {
		return nil, fmt.Errorf("read CloudKit response: %w", err)
	}
	if len(data) > maxWebResponse {
		return nil, fmt.Errorf("CloudKit response exceeds %d bytes", maxWebResponse)
	}
	return data, nil
}

func parseWebServicesError(status int, body []byte, retryAfterHeader string) *WebServicesError {
	var payload struct {
		ServerErrorCode string  `json:"serverErrorCode"`
		Reason          string  `json:"reason"`
		RetryAfter      float64 `json:"retryAfter"`
	}
	_ = json.Unmarshal(body, &payload)
	apiErr := &WebServicesError{
		StatusCode:      status,
		ServerErrorCode: sanitize(payload.ServerErrorCode),
		Reason:          sanitize(payload.Reason),
	}
	if seconds, err := strconv.ParseFloat(strings.TrimSpace(retryAfterHeader), 64); err == nil && seconds > 0 {
		apiErr.RetryAfter = secondsToDuration(seconds)
	} else if delay := asc.ParseRetryAfter(retryAfterHeader); delay > 0 {
		apiErr.RetryAfter = delay
	} else if payload.RetryAfter > 0 {
		apiErr.RetryAfter = secondsToDuration(payload.RetryAfter)
	}
	return apiErr
}

// secondsToDuration saturates a wait too long for time.Duration instead of
// letting the float conversion wrap.
func secondsToDuration(seconds float64) time.Duration {
	if seconds >= float64(math.MaxInt64)/float64(time.Second) {
		return math.MaxInt64
	}
	return time.Duration(seconds * float64(time.Second))
}

// RecordError is a per-record lookup error other than NOT_FOUND.
type RecordError struct {
	RecordName      string
	ServerErrorCode string
	Reason          string
}

func (e *RecordError) Error() string {
	return fmt.Sprintf("CloudKit could not look up record %q: %s: %s", sanitize(e.RecordName), sanitize(e.ServerErrorCode), sanitize(e.Reason))
}

// Is reports a rejected key or token as ErrAuth.
func (e *RecordError) Is(target error) bool {
	return target == ErrAuth && isAuthServerErrorCode(e.ServerErrorCode)
}

// WebServicesError is a CloudKit Web Services error response.
type WebServicesError struct {
	StatusCode      int
	ServerErrorCode string
	Reason          string
	RetryAfter      time.Duration
}

func (e *WebServicesError) Error() string {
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

// HTTPStatusCode reports the response status for exit codes.
func (e *WebServicesError) HTTPStatusCode() int { return e.StatusCode }

// RetryAfterDelay reports how long Apple asked the caller to wait, or zero.
func (e *WebServicesError) RetryAfterDelay() time.Duration { return max(e.RetryAfter, 0) }

// Is reports a rejected server-to-server key as ErrAuth and a missing
// container, zone or record as asc.ErrNotFound. Apple answers some calls on a
// container it does not know with 400 "Invalid container to get datastore".
func (e *WebServicesError) Is(target error) bool {
	switch target {
	case ErrAuth:
		return e.StatusCode == http.StatusUnauthorized || e.StatusCode == statusAuthenticationRequired || isAuthServerErrorCode(e.ServerErrorCode)
	case asc.ErrNotFound:
		return e.StatusCode == http.StatusNotFound ||
			(e.StatusCode == http.StatusBadRequest && strings.HasPrefix(e.Reason, "Invalid container"))
	}
	return false
}

func isAuthServerErrorCode(code string) bool {
	return code == "AUTHENTICATION_FAILED" || code == "AUTHENTICATION_REQUIRED"
}
