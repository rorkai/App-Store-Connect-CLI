package cloudkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

func TestWebServicesQueryPaginatesAndFilterSubstringOperator(t *testing.T) {
	_, keyPEM := generateTestP256PEM(t, false)
	var pages int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/database/1/iCloud.com.example.app/development/public/records/query" {
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
		if r.Header.Get("X-Apple-CloudKit-Request-KeyID") != "key-1" || r.Header.Get("X-Apple-CloudKit-Request-SignatureV1") == "" {
			t.Fatalf("missing CloudKit signature headers: %+v", r.Header)
		}
		var body struct {
			Query struct {
				RecordType string           `json:"recordType"`
				FilterBy   []QueryFilter    `json:"filterBy"`
				SortBy     []SortDescriptor `json:"sortBy"`
			} `json:"query"`
			ContinuationMarker string `json:"continuationMarker"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode query body: %v", err)
		}
		pages++
		if body.ContinuationMarker == "" {
			if len(body.Query.FilterBy) != 1 || body.Query.FilterBy[0].FieldName != "origin" || body.Query.FilterBy[0].Comparator != "IN" {
				t.Fatalf("unexpected parsed filter: %+v", body.Query.FilterBy)
			}
			if len(body.Query.SortBy) != 1 || body.Query.SortBy[0].FieldName != "title" || body.Query.SortBy[0].Ascending {
				t.Fatalf("unexpected parsed sort: %+v", body.Query.SortBy)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"records":            []map[string]any{{"recordName": "r1", "recordType": "Article", "recordChangeTag": "t1"}},
				"continuationMarker": "cursor-2",
			})
			return
		}
		if body.ContinuationMarker != "cursor-2" {
			t.Fatalf("unexpected continuationMarker %q", body.ContinuationMarker)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"records": []map[string]any{{"recordName": "r2", "recordType": "Article", "recordChangeTag": "t2"}},
		})
	}))
	defer server.Close()

	t.Setenv(readonly.EnvVar, "1")

	client, err := NewClient(
		ServerKeyCredentials{KeyID: "key-1", PrivateKeyPEM: keyPEM},
		WithBaseURL(server.URL),
		WithNow(func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }),
	)
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	res, err := client.QueryRecords(context.Background(), QueryRecordsRequest{
		Container:   "iCloud.com.example.app",
		Environment: "development",
		Database:    "public",
		RecordType:  "Article",
		Filters:     []string{`origin in ["US"]`},
		SortBy:      []string{"title:desc"},
		Paginate:    true,
	})
	if err != nil {
		t.Fatalf("QueryRecords() error: %v", err)
	}
	if pages != 2 || res.Count != 2 || res.HasMore {
		t.Fatalf("unexpected query result: pages=%d res=%+v", pages, res)
	}
}

func TestWebServicesUpsertBatchingDryRunRetryAndReadOnly(t *testing.T) {
	_, keyPEM := generateTestP256PEM(t, false)
	var lookupCalls atomic.Int32
	var modifyCalls atomic.Int32
	var sawRateLimit atomic.Bool
	var recordedModifyOps []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/database/1/iCloud.com.example.app/development/public/records/lookup":
			lookupCalls.Add(1)
			var req lookupRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode lookup: %v", err)
			}
			out := make([]map[string]any, 0, len(req.Records))
			for _, ref := range req.Records {
				if ref["recordName"] == "rec-000" {
					out = append(out, map[string]any{
						"recordName":      "rec-000",
						"recordType":      "Article",
						"recordChangeTag": "tag-000",
					})
				} else {
					out = append(out, map[string]any{
						"recordName":      ref["recordName"],
						"serverErrorCode": "NOT_FOUND",
						"reason":          "Record not found",
					})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"records": out})

		case "/database/1/iCloud.com.example.app/development/public/records/modify":
			callNum := modifyCalls.Add(1)
			if callNum == 1 && !sawRateLimit.Swap(true) {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"serverErrorCode": "REQUEST_RATE_LIMITED",
					"reason":          "slow down",
				})
				return
			}
			var req modifyRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode modify: %v", err)
			}
			out := make([]map[string]any, 0, len(req.Operations))
			for _, op := range req.Operations {
				recordedModifyOps = append(recordedModifyOps, op.OperationType+":"+op.Record.RecordName+":"+op.Record.RecordChangeTag)
				if op.Record.RecordName == "rec-001" {
					out = append(out, map[string]any{
						"recordName":      "rec-001",
						"serverErrorCode": "BAD_REQUEST",
						"reason":          "invalid field",
					})
					continue
				}
				out = append(out, map[string]any{
					"recordName":      op.Record.RecordName,
					"recordType":      op.Record.RecordType,
					"recordChangeTag": "new-tag",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"records": out})
		default:
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
	}))
	defer server.Close()

	var sleepDurations []time.Duration
	client, err := NewClient(
		ServerKeyCredentials{KeyID: "key-1", PrivateKeyPEM: keyPEM},
		WithBaseURL(server.URL),
		WithNow(func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }),
		WithSleep(func(_ context.Context, d time.Duration) error {
			sleepDurations = append(sleepDurations, d)
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	rawJSON := make([]map[string]any, 0, 205)
	for i := range 205 {
		rawJSON = append(rawJSON, map[string]any{
			"recordName": fmt.Sprintf("rec-%03d", i),
			"fields":     map[string]any{"title": fmt.Sprintf("Item %d", i)},
		})
	}
	payload, _ := json.Marshal(rawJSON)
	inputs, err := ParseInputRecords(payload, "Article")
	if err != nil {
		t.Fatalf("ParseInputRecords() error: %v", err)
	}

	dryRes, err := client.UpsertRecords(context.Background(), UpsertRecordsRequest{
		Container:   "iCloud.com.example.app",
		Environment: "development",
		Database:    "public",
		Records:     inputs,
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("UpsertRecords(dryRun) error: %v", err)
	}
	if lookupCalls.Load() != 2 || modifyCalls.Load() != 0 || dryRes.Updated != 1 || dryRes.Created != 204 || dryRes.Batches != 2 {
		t.Fatalf("unexpected dry-run result: lookups=%d modifies=%d res=%+v", lookupCalls.Load(), modifyCalls.Load(), dryRes)
	}

	t.Setenv(readonly.EnvVar, "1")
	if _, err := client.UpsertRecords(context.Background(), UpsertRecordsRequest{
		Container:   "iCloud.com.example.app",
		Environment: "development",
		Database:    "public",
		Records:     inputs[:2],
	}); !errors.Is(err, readonly.ErrRefused) {
		t.Fatalf("expected readonly.ErrRefused, got %v", err)
	}
	if modifyCalls.Load() != 0 {
		t.Fatalf("expected 0 modify calls under ASC_READ_ONLY, got %d", modifyCalls.Load())
	}

	t.Setenv(readonly.EnvVar, "")
	res, err := client.UpsertRecords(context.Background(), UpsertRecordsRequest{
		Container:   "iCloud.com.example.app",
		Environment: "development",
		Database:    "public",
		Records:     inputs,
	})
	if err != nil {
		t.Fatalf("UpsertRecords() error: %v", err)
	}
	if len(sleepDurations) != 1 || sleepDurations[0] != 2*time.Second {
		t.Fatalf("expected 1 retry sleep of 2s, got %v", sleepDurations)
	}
	if res.Batches != 2 || res.Updated != 1 || res.Created != 203 || res.Failed != 1 || len(res.Failures) != 1 {
		t.Fatalf("unexpected upsert result: %+v", res)
	}
	if recordedModifyOps[0] != "update:rec-000:tag-000" {
		t.Fatalf("expected update with change tag for rec-000, got %q", recordedModifyOps[0])
	}

	recordedModifyOps = nil
	forceRes, err := client.UpsertRecords(context.Background(), UpsertRecordsRequest{
		Container:   "iCloud.com.example.app",
		Environment: "development",
		Database:    "public",
		Records:     inputs[:1],
		Force:       true,
	})
	if err != nil {
		t.Fatalf("UpsertRecords(force) error: %v", err)
	}
	if forceRes.Updated != 1 || recordedModifyOps[0] != "forceUpdate:rec-000:" {
		t.Fatalf("expected forceUpdate without change tag, got %v", recordedModifyOps)
	}
}
