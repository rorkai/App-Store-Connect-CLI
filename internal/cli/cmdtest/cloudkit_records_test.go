package cmdtest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

const ckRecordsPath = "/database/1/iCloud.com.example.app/production/public/records/"

type ckRequest struct {
	operation string
	header    http.Header
	body      []byte
}

// ckFake serves CloudKit Web Services requests from respond, keyed by the
// records operation (query, lookup, modify), and records every request.
type ckFake struct {
	t        *testing.T
	requests []ckRequest
	respond  func(operation string, call int, body []byte) (int, string)
}

func (f *ckFake) RoundTrip(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	operation, ok := strings.CutPrefix(req.URL.Path, ckRecordsPath)
	if req.Method != http.MethodPost || req.URL.Host != "api.apple-cloudkit.com" || !ok {
		f.t.Errorf("unexpected request %s %s", req.Method, req.URL)
		return jsonResponse(http.StatusNotFound, `{}`)
	}
	call := 0
	for _, r := range f.requests {
		if r.operation == operation {
			call++
		}
	}
	f.requests = append(f.requests, ckRequest{operation: operation, header: req.Header.Clone(), body: body})
	status, resp := f.respond(operation, call, body)
	return jsonResponse(status, resp)
}

func (f *ckFake) count(operation string) int {
	n := 0
	for _, r := range f.requests {
		if r.operation == operation {
			n++
		}
	}
	return n
}

func setupCloudKitServerKey(t *testing.T) *ecdsa.PublicKey {
	t.Helper()
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_USER_TOKEN", "")
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error: %v", err)
	}
	path := filepath.Join(t.TempDir(), "ck.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	t.Setenv("ASC_CLOUDKIT_KEY_ID", "ck-key-1")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_PATH", path)
	return &key.PublicKey
}

func setupCloudKitNoCredentials(t *testing.T) {
	t.Helper()
	isolateCloudKitEnv(t)
	t.Setenv("ASC_CLOUDKIT_KEY_ID", "")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_PATH", "")
}

func writeCloudKitRecordsFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "records.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	return path
}

func upsertArgs(file string, extra ...string) []string {
	return append([]string{
		"cloudkit", "records", "upsert",
		"--container", "iCloud.com.example.app",
		"--environment", "production",
		"--type", "Article",
		"--file", file,
		"--output", "json",
	}, extra...)
}

// Lookup and modify fixtures follow the record and record fetch error
// dictionaries in Apple's CloudKit Web Services Reference.
func notFoundLookup(body []byte) string {
	var req struct {
		Records []struct {
			RecordName string `json:"recordName"`
		} `json:"records"`
	}
	_ = json.Unmarshal(body, &req)
	out := make([]string, len(req.Records))
	for i, r := range req.Records {
		out[i] = `{"recordName":"` + r.RecordName + `","reason":"Record not found","serverErrorCode":"NOT_FOUND"}`
	}
	return `{"records":[` + strings.Join(out, ",") + `]}`
}

func createdRecords(body []byte) string {
	var req struct {
		Operations []struct {
			Record struct {
				RecordName string `json:"recordName"`
			} `json:"record"`
		} `json:"operations"`
	}
	_ = json.Unmarshal(body, &req)
	out := make([]string, len(req.Operations))
	for i, op := range req.Operations {
		out[i] = `{"recordName":"` + op.Record.RecordName + `","recordType":"Article","recordChangeTag":"t1","fields":{},"created":{"timestamp":1764800000000,"userRecordName":"_owner","deviceID":"2"}}`
	}
	return `{"records":[` + strings.Join(out, ",") + `]}`
}

func TestCloudKitRecordsQuerySendsSignedQuery(t *testing.T) {
	pub := setupCloudKitServerKey(t)
	fake := &ckFake{t: t, respond: func(string, int, []byte) (int, string) {
		return http.StatusOK, `{"records":[{"recordName":"a1","recordType":"Article","recordChangeTag":"t1","fields":{"title":{"value":"Hi","type":"STRING"}}}]}`
	}}

	stdout, stderr, err := runRootWithHTTPTransport(t, nil, fake,
		"cloudkit", "records", "query",
		"--container", "iCloud.com.example.app",
		"--environment", "production",
		"--type", "Article",
		"--filter", "published == true",
		"--filter", `region IN ["US","CA"]`,
		"--sort", "title:desc",
		"--fields", "title,region",
		"--limit", "50",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("err = %v (stderr=%q)", err, stderr)
	}
	if len(fake.requests) != 1 || fake.requests[0].operation != "query" {
		t.Fatalf("requests = %+v, want one records/query", fake.requests)
	}
	req := fake.requests[0]

	date := req.header.Get("X-Apple-CloudKit-Request-ISO8601Date")
	if req.header.Get("X-Apple-CloudKit-Request-KeyID") != "ck-key-1" || date == "" {
		t.Fatalf("signature headers = %v", req.header)
	}
	sig, err := base64.StdEncoding.DecodeString(req.header.Get("X-Apple-CloudKit-Request-SignatureV1"))
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	bodyHash := sha256.Sum256(req.body)
	message := date + ":" + base64.StdEncoding.EncodeToString(bodyHash[:]) + ":" + ckRecordsPath + "query"
	digest := sha256.Sum256([]byte(message))
	if !ecdsa.VerifyASN1(pub, digest[:], sig) {
		t.Fatalf("signature does not verify for message %q", message)
	}

	want := `{"desiredKeys":["title","region"],"query":{"filterBy":[{"fieldName":"published","comparator":"EQUALS","fieldValue":{"value":1}},{"fieldName":"region","comparator":"IN","fieldValue":{"value":["US","CA"]}}],"recordType":"Article","sortBy":[{"fieldName":"title","ascending":false}]},"resultsLimit":50}`
	if string(req.body) != want {
		t.Fatalf("body = %s\nwant   %s", req.body, want)
	}
	if !strings.Contains(stdout, `"recordName":"a1"`) {
		t.Fatalf("stdout = %q, want the queried record", stdout)
	}
}

func TestCloudKitRecordsQueryMapsHTTPStatusToExitCode(t *testing.T) {
	setupCloudKitServerKey(t)
	fake := &ckFake{t: t, respond: func(string, int, []byte) (int, string) {
		return http.StatusNotFound, `{"uuid":"u1","serverErrorCode":"NOT_FOUND","reason":"Container not found"}`
	}}

	_, _, err := runRootWithHTTPTransport(t, nil, fake,
		"cloudkit", "records", "query",
		"--container", "iCloud.com.example.app",
		"--environment", "production",
		"--type", "Article",
		"--output", "json",
	)
	if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitNotFound {
		t.Fatalf("exit = %d, want %d (err=%v)", got, rootcmd.ExitNotFound, err)
	}
}

// A redirect would resend the signature headers and the body to another host.
func TestCloudKitRecordsQueryRefusesRedirects(t *testing.T) {
	setupCloudKitServerKey(t)
	var otherHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		otherHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.apple-cloudkit.com" {
			return http.DefaultTransport.RoundTrip(req)
		}
		resp, err := jsonResponse(http.StatusTemporaryRedirect, `{}`)
		resp.Header.Set("Location", other.URL+"/database/1/x")
		return resp, err
	})

	_, _, err := runRootWithHTTPTransport(t, nil, transport,
		"cloudkit", "records", "query",
		"--container", "iCloud.com.example.app",
		"--environment", "production",
		"--type", "Article",
		"--output", "json",
	)
	if rootcmd.ExitCodeFromError(err) == rootcmd.ExitSuccess {
		t.Fatalf("exit = 0, want non-zero on a redirect (err=%v)", err)
	}
	if n := otherHits.Load(); n != 0 {
		t.Fatalf("redirect target received %d request(s), want 0", n)
	}
}

func TestCloudKitRecordsQueryPaginatesAndKeepsInt64Exact(t *testing.T) {
	setupCloudKitServerKey(t)
	fake := &ckFake{t: t, respond: func(_ string, call int, body []byte) (int, string) {
		if call == 0 {
			return http.StatusOK, `{"records":[{"recordName":"a1","recordType":"Article","fields":{"views":{"value":9007199254740993,"type":"INT64"}}}],"continuationMarker":"m2"}`
		}
		if !strings.Contains(string(body), `"continuationMarker":"m2"`) {
			t.Errorf("second page body = %s, want continuationMarker m2", body)
		}
		return http.StatusOK, `{"records":[{"recordName":"a2","recordType":"Article","fields":{}}]}`
	}}

	stdout, stderr, err := runRootWithHTTPTransport(t, nil, fake,
		"cloudkit", "records", "query",
		"--container", "iCloud.com.example.app",
		"--environment", "production",
		"--type", "Article",
		"--paginate",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("err = %v (stderr=%q)", err, stderr)
	}
	if fake.count("query") != 2 {
		t.Fatalf("query calls = %d, want 2", fake.count("query"))
	}
	if !strings.Contains(stdout, `"value":9007199254740993`) {
		t.Fatalf("stdout = %s, want the exact INT64 9007199254740993", stdout)
	}
	if !strings.Contains(stdout, `"recordName":"a2"`) || strings.Contains(stdout, "continuationMarker") {
		t.Fatalf("stdout = %s, want both pages and no continuation marker", stdout)
	}
}

func TestCloudKitRecordsUpsertSendsInt64Exact(t *testing.T) {
	setupCloudKitServerKey(t)
	file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"views":9007199254740993,"rank":{"value":9007199254740995,"type":"INT64"}}}]`)
	fake := &ckFake{t: t, respond: func(operation string, _ int, body []byte) (int, string) {
		if operation == "lookup" {
			return http.StatusOK, notFoundLookup(body)
		}
		return http.StatusOK, createdRecords(body)
	}}

	_, stderr, err := runRootWithHTTPTransport(t, nil, fake, upsertArgs(file, "--confirm")...)
	if err != nil {
		t.Fatalf("err = %v (stderr=%q)", err, stderr)
	}
	if fake.count("modify") != 1 {
		t.Fatalf("modify calls = %d, want 1", fake.count("modify"))
	}
	body := string(fake.requests[len(fake.requests)-1].body)
	for _, want := range []string{`"views":{"value":9007199254740993}`, `"rank":{"value":9007199254740995,"type":"INT64"}`, `"operationType":"create"`} {
		if !strings.Contains(body, want) {
			t.Errorf("modify body = %s, want %s", body, want)
		}
	}
}

func TestCloudKitRecordsUpsertTableShowsChangeTagAfterWrite(t *testing.T) {
	setupCloudKitServerKey(t)
	file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"title":"First"}}]`)
	fake := &ckFake{t: t, respond: func(operation string, _ int, body []byte) (int, string) {
		if operation == "lookup" {
			return http.StatusOK, notFoundLookup(body)
		}
		return http.StatusOK, createdRecords(body)
	}}

	stdout, stderr, err := runRootWithHTTPTransport(t, nil, fake, upsertArgs(file, "--confirm", "--output", "table")...)
	if err != nil {
		t.Fatalf("err = %v (stderr=%q)", err, stderr)
	}
	for _, line := range strings.Split(stdout, "\n") {
		if strings.Contains(line, " create ") {
			if cells := strings.Split(line, "│"); len(cells) < 5 || strings.TrimSpace(cells[4]) != "t1" {
				t.Fatalf("create row = %q, want change tag t1", line)
			}
			return
		}
	}
	t.Fatalf("stdout = %s, want a create row", stdout)
}

func TestCloudKitRecordsUpsertReportsCommittedBatchesWhenLaterBatchFails(t *testing.T) {
	for _, tc := range []struct {
		name             string
		status           int
		body             string
		wantCode         string
		wantFailed       []string
		wantNotConfirmed int
	}{
		{
			name:             "server error leaves the batch unconfirmed",
			status:           http.StatusServiceUnavailable,
			body:             `{"uuid":"u1","serverErrorCode":"TRY_AGAIN_LATER","reason":"Try again later"}`,
			wantCode:         "TRY_AGAIN_LATER",
			wantFailed:       []string{"a2"},
			wantNotConfirmed: 2,
		},
		{
			name:       "rejected batch fails each of its records",
			status:     http.StatusBadRequest,
			body:       `{"uuid":"u1","serverErrorCode":"BAD_REQUEST","reason":"Invalid value"}`,
			wantCode:   "BAD_REQUEST",
			wantFailed: []string{"a2", "a3", "a4"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupCloudKitServerKey(t)
			file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"n":1}},{"recordName":"a2","fields":{"n":2}},{"recordName":"a3","fields":{"n":3}},{"recordName":"a4","fields":{"n":4}},{"recordName":"a5","fields":{"n":5}}]`)
			fake := &ckFake{t: t, respond: func(operation string, call int, body []byte) (int, string) {
				if operation == "lookup" {
					return http.StatusOK, notFoundLookup(body)
				}
				if call == 1 {
					return tc.status, tc.body
				}
				return http.StatusOK, `{"records":[{"recordName":"a1","recordType":"Article","recordChangeTag":"t1","fields":{}},{"recordName":"a2","reason":"Record already exists","serverErrorCode":"EXISTS"}]}`
			}}

			stdout, _, err := runRootWithHTTPTransport(t, nil, fake, upsertArgs(file, "--confirm", "--batch-size", "2")...)
			if err == nil || !strings.Contains(err.Error(), tc.wantCode) {
				t.Fatalf("err = %v, want the failed batch's %s error", err, tc.wantCode)
			}
			if rootcmd.ExitCodeFromError(err) == rootcmd.ExitSuccess {
				t.Fatal("exit code = 0, want non-zero")
			}
			if fake.count("modify") != 2 {
				t.Fatalf("modify calls = %d, want 2 (no retry of records/modify, nothing after the failed batch)", fake.count("modify"))
			}
			var receipt struct {
				Created          int               `json:"created"`
				Failed           int               `json:"failed"`
				NotConfirmed     int               `json:"notConfirmed"`
				NotSent          int               `json:"notSent"`
				BatchesCompleted int               `json:"batchesCompleted"`
				Records          []json.RawMessage `json:"records"`
				Failures         []struct {
					RecordName      string `json:"recordName"`
					ServerErrorCode string `json:"serverErrorCode"`
				} `json:"failures"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
				t.Fatalf("unmarshal stdout %q: %v", stdout, err)
			}
			var failed []string
			for _, f := range receipt.Failures {
				failed = append(failed, f.RecordName)
			}
			if receipt.Created != 1 || receipt.Failed != len(tc.wantFailed) || !slices.Equal(failed, tc.wantFailed) ||
				receipt.NotConfirmed != tc.wantNotConfirmed || receipt.NotSent != 1 ||
				receipt.BatchesCompleted != 1 || len(receipt.Records) != 1 || receipt.Error == "" {
				t.Fatalf("receipt = %+v, want a1 created, %v failed, %d unconfirmed and a5 not sent", receipt, tc.wantFailed, tc.wantNotConfirmed)
			}
			if last := receipt.Failures[len(receipt.Failures)-1]; tc.status == http.StatusBadRequest && last.ServerErrorCode != "BAD_REQUEST" {
				t.Fatalf("failure %+v, want the batch's BAD_REQUEST code", last)
			}
		})
	}
}

func TestCloudKitRecordsUpsertFailsOnLookupErrorsOtherThanNotFound(t *testing.T) {
	setupCloudKitServerKey(t)
	file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"n":1}},{"recordName":"a2","fields":{"n":2}}]`)
	fake := &ckFake{t: t, respond: func(string, int, []byte) (int, string) {
		return http.StatusOK, `{"records":[{"recordName":"a1","reason":"Record not found","serverErrorCode":"NOT_FOUND"},{"recordName":"a2","reason":"Throttled","serverErrorCode":"THROTTLED","retryAfter":3}]}`
	}}

	stdout, _, err := runRootWithHTTPTransport(t, nil, fake, upsertArgs(file, "--confirm")...)
	if err == nil || !strings.Contains(err.Error(), `"a2"`) || !strings.Contains(err.Error(), "THROTTLED") {
		t.Fatalf("err = %v, want the THROTTLED lookup of a2", err)
	}
	if fake.count("modify") != 0 || stdout != "" {
		t.Fatalf("modify calls = %d, stdout = %q; want no write and no receipt", fake.count("modify"), stdout)
	}
}

func TestCloudKitRecordsUpsertCountsMissingModifyResultsAsFailures(t *testing.T) {
	for _, tc := range []struct {
		name        string
		response    string
		wantCreated int
		wantFailed  []string
	}{
		{
			name:        "missing result",
			response:    `{"records":[{"recordName":"a1","recordType":"Article","recordChangeTag":"t1","fields":{}}]}`,
			wantCreated: 1,
			wantFailed:  []string{"a2"},
		},
		{
			name:       "results for other records",
			response:   `{"records":[{"recordName":"a2","recordType":"Article","recordChangeTag":"t1","fields":{}},{"recordName":"a1","recordType":"Article","recordChangeTag":"t1","fields":{}}]}`,
			wantFailed: []string{"a1", "a2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupCloudKitServerKey(t)
			file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"n":1}},{"recordName":"a2","fields":{"n":2}}]`)
			fake := &ckFake{t: t, respond: func(operation string, _ int, body []byte) (int, string) {
				if operation == "lookup" {
					return http.StatusOK, notFoundLookup(body)
				}
				return http.StatusOK, tc.response
			}}

			stdout, _, err := runRootWithHTTPTransport(t, nil, fake, upsertArgs(file, "--confirm")...)
			if rootcmd.ExitCodeFromError(err) == rootcmd.ExitSuccess {
				t.Fatalf("err = %v, want a non-zero exit", err)
			}
			var receipt struct {
				Created  int `json:"created"`
				Failed   int `json:"failed"`
				Failures []struct {
					RecordName string `json:"recordName"`
				} `json:"failures"`
			}
			if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
				t.Fatalf("unmarshal stdout %q: %v", stdout, err)
			}
			var failed []string
			for _, f := range receipt.Failures {
				failed = append(failed, f.RecordName)
			}
			if receipt.Created != tc.wantCreated || receipt.Failed != len(tc.wantFailed) || !slices.Equal(failed, tc.wantFailed) {
				t.Fatalf("receipt = %+v, want %d created and %v failed", receipt, tc.wantCreated, tc.wantFailed)
			}
		})
	}
}

// Each request is charged a simulated 400ms against its context deadline, so a
// single ASC_TIMEOUT budget shared by the lookup and every modify batch runs out
// after two requests, while a fresh budget per request never does.
func TestCloudKitRecordsUpsertGivesEachRequestItsOwnTimeout(t *testing.T) {
	setupCloudKitServerKey(t)
	t.Setenv("ASC_TIMEOUT", "1s")
	file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"n":1}},{"recordName":"a2","fields":{"n":2}},{"recordName":"a3","fields":{"n":3}},{"recordName":"a4","fields":{"n":4}},{"recordName":"a5","fields":{"n":5}}]`)
	fake := &ckFake{t: t, respond: func(operation string, _ int, body []byte) (int, string) {
		if operation == "lookup" {
			return http.StatusOK, notFoundLookup(body)
		}
		return http.StatusOK, createdRecords(body)
	}}
	spent := map[time.Time]time.Duration{}
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		deadline, ok := req.Context().Deadline()
		if !ok {
			t.Fatalf("request %s has no deadline", req.URL.Path)
		}
		spent[deadline] += 400 * time.Millisecond
		if spent[deadline] > time.Second {
			return nil, context.DeadlineExceeded
		}
		return fake.RoundTrip(req)
	})

	stdout, stderr, err := runRootWithHTTPTransport(t, nil, transport, upsertArgs(file, "--confirm", "--batch-size", "1")...)
	if err != nil {
		t.Fatalf("err = %v (stderr=%q)", err, stderr)
	}
	if fake.count("modify") != 5 {
		t.Fatalf("modify calls = %d, want 5", fake.count("modify"))
	}
	var receipt struct {
		Created          int `json:"created"`
		NotConfirmed     int `json:"notConfirmed"`
		NotSent          int `json:"notSent"`
		BatchesCompleted int `json:"batchesCompleted"`
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("unmarshal stdout %q: %v", stdout, err)
	}
	if receipt.Created != 5 || receipt.NotConfirmed != 0 || receipt.NotSent != 0 || receipt.BatchesCompleted != 5 {
		t.Fatalf("receipt = %+v, want all 5 records created in 5 batches", receipt)
	}
}

func TestCloudKitRecordsUpsertDryRunPlansWithoutWriting(t *testing.T) {
	setupCloudKitServerKey(t)
	file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"n":1}},{"recordName":"a2","fields":{"n":2}}]`)
	fake := &ckFake{t: t, respond: func(string, int, []byte) (int, string) {
		return http.StatusOK, `{"records":[{"recordName":"a1","recordType":"Article","recordChangeTag":"tag-7","fields":{}},{"recordName":"a2","reason":"Record not found","serverErrorCode":"NOT_FOUND"}]}`
	}}

	stdout, stderr, err := runRootWithHTTPTransport(t, nil, fake, upsertArgs(file, "--dry-run")...)
	if err != nil {
		t.Fatalf("err = %v (stderr=%q)", err, stderr)
	}
	if fake.count("modify") != 0 {
		t.Fatalf("modify calls = %d, want 0 on --dry-run", fake.count("modify"))
	}
	var receipt struct {
		DryRun     bool `json:"dryRun"`
		Operations []struct {
			OperationType   string `json:"operationType"`
			RecordName      string `json:"recordName"`
			RecordChangeTag string `json:"recordChangeTag"`
		} `json:"operations"`
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("unmarshal stdout %q: %v", stdout, err)
	}
	if !receipt.DryRun || len(receipt.Operations) != 2 ||
		receipt.Operations[0].OperationType != "update" || receipt.Operations[0].RecordChangeTag != "tag-7" ||
		receipt.Operations[1].OperationType != "create" {
		t.Fatalf("receipt = %+v, want update a1 with tag-7 and create a2", receipt)
	}
}

func TestCloudKitRecordsUpsertFailsOnRecordTypeMismatch(t *testing.T) {
	for _, extra := range [][]string{{"--dry-run"}, {"--confirm"}} {
		t.Run(strings.Join(append([]string{"args"}, extra...), " "), func(t *testing.T) {
			setupCloudKitServerKey(t)
			file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"n":1}}]`)
			fake := &ckFake{t: t, respond: func(string, int, []byte) (int, string) {
				return http.StatusOK, `{"records":[{"recordName":"a1","recordType":"Note","recordChangeTag":"tag-7","fields":{}}]}`
			}}
			stdout, stderr, err := runRootWithHTTPTransport(t, nil, fake, upsertArgs(file, extra...)...)
			if err == nil || fake.count("modify") != 0 || !strings.Contains(stdout, `"failed":1`) || !strings.Contains(stdout, "the record's type is Note, not Article") {
				t.Fatalf("err = %v, modify calls = %d, stdout %q, stderr %q; want a type mismatch failure and no write", err, fake.count("modify"), stdout, stderr)
			}
		})
	}
}

func TestCloudKitRecordsUpsertRefusesBeforeAnyRequest(t *testing.T) {
	for _, tc := range []struct {
		name     string
		setup    func(t *testing.T)
		extra    []string
		wantExit int
		wantErr  string
	}{
		{name: "read-only", setup: func(t *testing.T) {
			setupCloudKitServerKey(t)
			t.Setenv("ASC_READ_ONLY", "1")
		}, wantExit: rootcmd.ExitReadOnly},
		{name: "no credentials", setup: setupCloudKitNoCredentials, wantExit: rootcmd.ExitAuth},
		{name: "dot-dot container", setup: setupCloudKitNoCredentials, extra: []string{"--container", ".."}, wantExit: rootcmd.ExitUsage, wantErr: `--container must not be "." or ".."`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)
			file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"n":1}}]`)
			fake := &ckFake{t: t, respond: func(string, int, []byte) (int, string) { return http.StatusOK, `{"records":[]}` }}
			_, _, err := runRootWithHTTPTransport(t, nil, fake, upsertArgs(file, append([]string{"--confirm"}, tc.extra...)...)...)
			if got := rootcmd.ExitCodeFromError(err); got != tc.wantExit {
				t.Fatalf("exit = %d, want %d (err=%v)", got, tc.wantExit, err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if len(fake.requests) != 0 {
				t.Fatalf("requests = %d, want none", len(fake.requests))
			}
		})
	}
}

// User-token responses below were captured from api.icloud.apple.com on a
// development container (owner record names replaced) and follow the
// CKDBRecordsResponse, CKDBLookupRecordsResponse, CKDBPagedBatchDeleteResponse,
// CKDBZonesResponse and CKDBAssetUploadUrlResponse types of Apple's CKTool JS
// client (@apple/cktool.api.database 1.3.2).
const (
	ckUserDBPath       = "/v1/database/containers/iCloud.com.example.app/environments/DEVELOPMENT/databases/"
	ckUserNote1        = `{"created":{"deviceId":"2","timestamp":"2026-12-05T15:07:30.241Z","userRecordName":"_owner"},"fields":{"priority":{"type":"int64Type","value":1},"title":{"type":"stringType","value":"First"}},"modified":{"deviceId":"2","timestamp":"2026-12-05T15:07:31.474Z","userRecordName":"_owner"},"otherSystemFields":{},"recordChangeTag":"mxajqrcw","recordName":"note-1","recordType":"Note"}`
	ckUserZonesBody    = `{"zones":[{"atomic":false,"canonicalName":"_defaultZone","isDefaultZone":true,"isSharable":false,"ownerRecordName":"_owner","zoneName":"_defaultZone","zoneType":"DEFAULT_ZONE"}]}`
	ckUserNotFoundBody = `{"code":404,"message":"zone-not-found","reason":"Zone does not exist","requestUuid":"37ff70fc-6f4f-4144-a106-8bfff31df2d1"}`
)

type ckCall struct {
	method string
	path   string
	query  string
	header http.Header
	body   string
}

// ckUserFake records every request and answers it with respond.
type ckUserFake struct {
	calls   []ckCall
	respond func(c ckCall, n int) (int, string)
}

func (f *ckUserFake) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}
	c := ckCall{method: req.Method, path: req.URL.Path, query: req.URL.RawQuery, header: req.Header.Clone(), body: string(body)}
	if req.URL.Host != "api.icloud.apple.com" {
		c.path = req.URL.Host + req.URL.Path
	}
	n := 0
	for _, prev := range f.calls {
		if prev.method == c.method && prev.path == c.path {
			n++
		}
	}
	f.calls = append(f.calls, c)
	status, resp := f.respond(c, n)
	return cloudKitJSONResponse(status, resp), nil
}

// runCloudKitRecords runs args with rt as the CloudKit transport and retry
// waits that return at once.
func runCloudKitRecords(t *testing.T, rt http.RoundTripper, args ...string) (string, string, int) {
	t.Helper()
	d, stdout, stderr := newTestDeps(t, nil)
	d.HTTPTransport = func() http.RoundTripper { return rt }
	d.After = func(time.Duration) <-chan time.Time {
		ch := make(chan time.Time, 1)
		ch <- time.Time{}
		return ch
	}
	code := rootcmd.RunWithDeps(args, "1.2.3", d)
	return stdout.String(), stderr.String(), code
}

func setupCloudKitUserToken(t *testing.T) {
	t.Helper()
	isolateCloudKitEnv(t)
	t.Setenv("ASC_CLOUDKIT_KEY_ID", "")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_PATH", "")
	t.Setenv("CLOUDKIT_USER_TOKEN", "ck-user-secret")
}

func ckDevArgs(args ...string) []string {
	return append(args, "--container", "iCloud.com.example.app", "--environment", "development", "--output", "json")
}

func TestCloudKitUserTokenRequestWiring(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		response string
		want     ckCall
	}{
		{
			name:     "query with typed filters and sorts",
			args:     ckDevArgs("cloudkit", "records", "query", "--database", "private", "--zone", "Notes", "--type", "Note", "--filter", "priority >= 1", "--filter", `tags LIST_CONTAINS "work"`, "--filter", `title IN ["a","b"]`, "--sort", "priority:desc", "--fields", "title,priority", "--limit", "10"),
			response: `{"records":[]}`,
			want: ckCall{
				method: http.MethodPost, path: ckUserDBPath + "PRIVATE/zones/Notes/query",
				body: `{"query":{"filters":[{"fieldName":"priority","type":"GREATER_THAN_OR_EQUALS","fieldValue":{"type":"int64Type","value":1}},{"fieldName":"tags","type":"LIST_CONTAINS","fieldValue":{"type":"stringType","value":"work"}},{"fieldName":"title","type":"IN","fieldValue":{"type":"stringListType","value":["a","b"]}}],"recordType":"Note","sorts":[{"fieldName":"priority","order":"DESC"}]},"requestedFields":["title","priority"],"resultsLimit":10}`,
			},
		},
		{
			name:     "query resumes at --continuation-token",
			args:     ckDevArgs("cloudkit", "records", "query", "--type", "Note", "--limit", "1", "--continuation-token", "QW9F"),
			response: `{"records":[]}`,
			want: ckCall{
				method: http.MethodPost, path: ckUserDBPath + "PUBLIC/zones/_defaultZone/query",
				body: `{"continuationToken":"QW9F","query":{"recordType":"Note"},"resultsLimit":1}`,
			},
		},
		{
			name:     "shared view names the zone owner and looks names up in one request",
			args:     ckDevArgs("cloudkit", "records", "view", "--database", "shared", "--zone", "Notes", "--zone-owner", "_owner1", "--name", "note-1", "--name", "note-2"),
			response: `{"recordResults":[{"type":"existing","recordName":"note-1","record":` + ckUserNote1 + `},{"type":"error","errorCode":"NOT_FOUND","message":"Record not found","recordName":"note-2"}]}`,
			want:     ckCall{method: http.MethodPost, path: ckUserDBPath + "SHARED/zones/_Notes:_owner1/records/lookup", body: `{"recordNames":["note-1","note-2"]}`},
		},
		{
			name:     "delete by query dry run uses Apple's dry run",
			args:     ckDevArgs("cloudkit", "records", "delete", "--type", "Note", "--filter", "priority >= 4", "--dry-run"),
			response: `{"deletedCount":0,"errors":[]}`,
			want: ckCall{
				method: http.MethodPost, path: ckUserDBPath + "PUBLIC/zones/_defaultZone/deletionQuery",
				body: `{"dryRun":true,"filters":[{"fieldName":"priority","type":"GREATER_THAN_OR_EQUALS","fieldValue":{"type":"int64Type","value":4}}],"recordType":"Note","resultsLimit":200}`,
			},
		},
		{
			name:     "zones list",
			args:     ckDevArgs("cloudkit", "zones", "list"),
			response: ckUserZonesBody,
			want:     ckCall{method: http.MethodGet, path: ckUserDBPath + "PRIVATE/zones"},
		},
		{
			name:     "environment is case-insensitive",
			args:     []string{"cloudkit", "zones", "list", "--container", "iCloud.com.example.app", "--environment", "Development", "--output", "json"},
			response: ckUserZonesBody,
			want:     ckCall{method: http.MethodGet, path: ckUserDBPath + "PRIVATE/zones"},
		},
		{
			name: "zones delete",
			args: ckDevArgs("cloudkit", "zones", "delete", "--database", "shared", "--zone-owner", "_owner1", "--name", "Notes", "--confirm"),
			want: ckCall{method: http.MethodDelete, path: ckUserDBPath + "SHARED/zones/_Notes:_owner1"},
		},
		{
			name:     "auth status checks the user token on the container",
			args:     []string{"cloudkit", "auth", "status", "--container", "iCloud.com.example.app", "--output", "json"},
			response: ckUserZonesBody,
			want:     ckCall{method: http.MethodGet, path: ckUserDBPath + "PRIVATE/zones"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupCloudKitUserToken(t)
			fake := &ckUserFake{respond: func(c ckCall, _ int) (int, string) {
				if c.method == http.MethodDelete {
					return http.StatusNoContent, ""
				}
				return http.StatusOK, tc.response
			}}
			_, stderr, code := runCloudKitRecords(t, fake, tc.args...)
			if code != rootcmd.ExitSuccess {
				t.Fatalf("exit = %d, stderr = %q", code, stderr)
			}
			if len(fake.calls) != 1 {
				t.Fatalf("calls = %+v, want one", fake.calls)
			}
			got := fake.calls[0]
			if got.method != tc.want.method || got.path != tc.want.path || got.body != tc.want.body {
				t.Fatalf("request = %s %s %s\nwant      %s %s %s", got.method, got.path, got.body, tc.want.method, tc.want.path, tc.want.body)
			}
			if token := got.header.Get("X-Apple-CloudKit-User-Token"); token != "ck-user-secret" {
				t.Fatalf("user token header = %q", token)
			}
		})
	}
}

func TestCloudKitRecordsChooseBackendFromDatabaseAndCredentials(t *testing.T) {
	for _, tc := range []struct {
		name      string
		serverKey bool
		userToken bool
		args      []string
		wantHost  string
		wantExit  int
		wantErr   string
	}{
		{name: "public with a server key uses Web Services", serverKey: true, userToken: true, args: ckDevArgs("cloudkit", "records", "query", "--type", "Note"), wantHost: "api.apple-cloudkit.com"},
		{name: "public with only a user token", userToken: true, args: ckDevArgs("cloudkit", "records", "query", "--type", "Note"), wantHost: "api.icloud.apple.com"},
		{name: "private ignores the server key from the environment", serverKey: true, userToken: true, args: ckDevArgs("cloudkit", "records", "query", "--database", "private", "--type", "Note"), wantHost: "api.icloud.apple.com"},
		{name: "server key flags on private", userToken: true, args: ckDevArgs("cloudkit", "records", "query", "--database", "private", "--type", "Note", "--key-id", "k"), wantExit: rootcmd.ExitUsage, wantErr: "--key-id and --private-key reach only the public database"},
		{name: "--auth user on public skips the server key", serverKey: true, userToken: true, args: ckDevArgs("cloudkit", "records", "query", "--type", "Note", "--auth", "user"), wantHost: "api.icloud.apple.com"},
		{name: "--auth server on private", serverKey: true, userToken: true, args: ckDevArgs("cloudkit", "records", "query", "--database", "private", "--type", "Note", "--auth", "server"), wantExit: rootcmd.ExitUsage, wantErr: "--auth server reaches only the public database"},
		{name: "--auth server without a key", userToken: true, args: ckDevArgs("cloudkit", "records", "query", "--type", "Note", "--auth", "server"), wantExit: rootcmd.ExitUsage, wantErr: "--auth server needs --key-id and --private-key"},
		{name: "shared without --zone-owner", userToken: true, args: ckDevArgs("cloudkit", "records", "query", "--database", "shared", "--zone", "Notes", "--type", "Note"), wantExit: rootcmd.ExitUsage, wantErr: "--database shared needs --zone-owner"},
		{name: "unknown --auth", userToken: true, args: ckDevArgs("cloudkit", "records", "query", "--type", "Note", "--auth", "token"), wantExit: rootcmd.ExitUsage, wantErr: "--auth must be server or user"},
		{name: "no credentials for public", args: ckDevArgs("cloudkit", "records", "query", "--type", "Note"), wantExit: rootcmd.ExitAuth, wantErr: "Hint: Pass --key-id and --private-key (or set ASC_CLOUDKIT_KEY_ID and ASC_CLOUDKIT_PRIVATE_KEY_PATH) with a server-to-server key, or set CLOUDKIT_USER_TOKEN"},
		{name: "no user token for private", args: ckDevArgs("cloudkit", "records", "query", "--database", "private", "--type", "Note"), wantExit: rootcmd.ExitAuth, wantErr: "Hint: Set CLOUDKIT_USER_TOKEN, or save a token with `asc cloudkit auth login --type user --token-stdin`."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("ASC_CLOUDKIT_KEY_ID", "")
			t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_PATH", "")
			if tc.serverKey {
				setupCloudKitServerKey(t)
			}
			if tc.userToken {
				t.Setenv("CLOUDKIT_USER_TOKEN", "ck-user-secret")
			}
			var hosts []string
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				hosts = append(hosts, req.URL.Host)
				return cloudKitJSONResponse(http.StatusOK, `{"records":[]}`), nil
			})
			_, stderr, code := runCloudKitRecords(t, transport, tc.args...)
			if tc.wantExit != 0 {
				if code != tc.wantExit || !strings.Contains(stderr, tc.wantErr) || len(hosts) != 0 {
					t.Fatalf("exit %d, stderr %q, requests to %v; want exit %d with %q and no request", code, stderr, hosts, tc.wantExit, tc.wantErr)
				}
				return
			}
			if code != rootcmd.ExitSuccess || !slices.Equal(hosts, []string{tc.wantHost}) {
				t.Fatalf("exit %d, stderr %q, hosts %v; want one request to %s", code, stderr, hosts, tc.wantHost)
			}
		})
	}
}

// An upsert that would not change a record sends nothing for it, so its
// change tag stays.
func TestCloudKitRecordsUpsertSkipsUnchangedRecords(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields string
		setup  func(t *testing.T)
		lookup string
	}{
		{
			name: "web services", setup: func(t *testing.T) { setupCloudKitServerKey(t) },
			fields: `{"title":"First","priority":{"value":1.0,"type":"INT64"}}`,
			lookup: `{"records":[{"recordName":"note-1","recordType":"Note","fields":{"title":{"value":"First","type":"STRING"},"priority":{"value":1,"type":"INT64"}},"recordChangeTag":"mxajqrcw"}]}`,
		},
		{
			name: "user token", setup: setupCloudKitUserToken,
			fields: `{"title":"First","priority":{"value":1.0,"type":"INT64"}}`,
			lookup: `{"recordResults":[{"type":"existing","recordName":"note-1","record":` + ckUserNote1 + `}]}`,
		},
		{
			name: "user token true is stored as 1", setup: setupCloudKitUserToken,
			fields: `{"priority":true}`,
			lookup: `{"recordResults":[{"type":"existing","recordName":"note-1","record":` + ckUserNote1 + `}]}`,
		},
		{
			name: "user token Boolean list is stored as numbers", setup: setupCloudKitUserToken,
			fields: `{"flags":[true,false]}`,
			lookup: `{"recordResults":[{"type":"existing","recordName":"note-1","record":{"recordName":"note-1","recordType":"Note","recordChangeTag":"mxajqrcw","fields":{"flags":{"type":"int64ListType","value":[1,0]}}}}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)
			path := writeCloudKitRecordsFile(t, `[{"recordName":"note-1","recordType":"Note","fields":`+tc.fields+`}]`)
			fake := &ckUserFake{respond: func(ckCall, int) (int, string) { return http.StatusOK, tc.lookup }}
			stdout, stderr, code := runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "records", "upsert", "--file", path)...)
			if code != rootcmd.ExitSuccess {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			if len(fake.calls) != 1 {
				t.Fatalf("calls = %d, want only the lookup", len(fake.calls))
			}
			var receipt struct {
				Skipped    int `json:"skipped"`
				Operations []struct {
					OperationType   string `json:"operationType"`
					RecordChangeTag string `json:"recordChangeTag"`
				} `json:"operations"`
			}
			if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
				t.Fatalf("unmarshal %q: %v", stdout, err)
			}
			if receipt.Skipped != 1 || len(receipt.Operations) != 1 || receipt.Operations[0].OperationType != "skip" || receipt.Operations[0].RecordChangeTag != "mxajqrcw" {
				t.Fatalf("receipt = %+v, want note-1 skipped at mxajqrcw", receipt)
			}
		})
	}
}

// The skip of an unchanged record must not hide a needed write, and Booleans
// are sent as the numbers CloudKit stores.
func TestCloudKitRecordsUpsertUserTokenSendsTypedFields(t *testing.T) {
	for _, tc := range []struct {
		name, fields, lookup, want string
	}{
		{
			name: "Boolean list of a new record", fields: `{"flags":[true,false]}`,
			lookup: `{"recordResults":[{"type":"error","errorCode":"NOT_FOUND","message":"Record not found","recordName":"note-1"}]}`,
			want:   `"flags":{"type":"int64ListType","value":[1,0]}`,
		},
		{
			name: "number over the same text", fields: `{"title":1}`,
			lookup: `{"recordResults":[{"type":"existing","recordName":"note-1","record":{"recordName":"note-1","recordType":"Note","recordChangeTag":"mxajqrcw","fields":{"title":{"type":"stringType","value":"1"}}}}]}`,
			want:   `"title":{"type":"int64Type","value":1}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupCloudKitUserToken(t)
			path := writeCloudKitRecordsFile(t, `[{"recordName":"note-1","recordType":"Note","fields":`+tc.fields+`}]`)
			fake := &ckUserFake{respond: func(c ckCall, _ int) (int, string) {
				if strings.HasSuffix(c.path, "/records/lookup") {
					return http.StatusOK, tc.lookup
				}
				return http.StatusOK, `{"record":` + ckUserNote1 + `}`
			}}
			_, stderr, code := runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "records", "upsert", "--file", path)...)
			if code != rootcmd.ExitSuccess || len(fake.calls) != 2 || !strings.Contains(fake.calls[1].body, tc.want) {
				t.Fatalf("exit %d, stderr %q, calls %+v, want a write with %s", code, stderr, fake.calls, tc.want)
			}
		})
	}
}

// With a user token each record is its own request: a rejected record fails
// alone, and an answer whose outcome is unknown stops the run.
func TestCloudKitRecordsUpsertUserTokenReportsEachRecord(t *testing.T) {
	setupCloudKitUserToken(t)
	path := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"n":1}},{"recordName":"a2","fields":{"n":2}},{"recordName":"a3","fields":{"n":3}},{"recordName":"a4","fields":{"n":4}}]`)
	fake := &ckUserFake{respond: func(c ckCall, n int) (int, string) {
		if strings.HasSuffix(c.path, "/records/lookup") {
			return http.StatusOK, `{"recordResults":[{"type":"error","errorCode":"NOT_FOUND","message":"Record not found","recordName":"a1"},{"type":"error","errorCode":"NOT_FOUND","message":"Record not found","recordName":"a2"},{"type":"deleted","recordName":"a3"},{"type":"error","errorCode":"NOT_FOUND","message":"Record not found","recordName":"a4"}]}`
		}
		switch n {
		case 0:
			return http.StatusCreated, `{"record":{"recordName":"a1","recordType":"Note","recordChangeTag":"t1","fields":{}}}`
		case 1:
			return http.StatusBadRequest, `{"code":400,"message":"bad-request","reason":"invalid field","requestUuid":"u1"}`
		}
		return http.StatusServiceUnavailable, `{"code":503,"message":"service-unavailable","reason":"try again","requestUuid":"u2"}`
	}}
	stdout, _, code := runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "records", "upsert", "--type", "Note", "--file", path)...)
	if code == rootcmd.ExitSuccess {
		t.Fatal("exit = 0, want non-zero")
	}
	creates := 0
	for _, c := range fake.calls {
		if c.method == http.MethodPost && strings.HasSuffix(c.path, "/records") {
			creates++
		}
	}
	if creates != 3 {
		t.Fatalf("creates = %d, want 3 (no retry of a write, nothing after the unknown outcome)", creates)
	}
	var receipt struct {
		Created      int `json:"created"`
		Failed       int `json:"failed"`
		NotConfirmed int `json:"notConfirmed"`
		NotSent      int `json:"notSent"`
		Failures     []struct {
			RecordName string `json:"recordName"`
		} `json:"failures"`
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("unmarshal %q: %v", stdout, err)
	}
	if receipt.Created != 1 || receipt.Failed != 1 || receipt.Failures[0].RecordName != "a2" || receipt.NotConfirmed != 1 || receipt.NotSent != 1 {
		t.Fatalf("receipt = %+v, want a1 created, a2 failed, a3 unconfirmed, a4 not sent", receipt)
	}
}

func TestCloudKitRecordsDeleteByQueryCountsEveryPage(t *testing.T) {
	setupCloudKitUserToken(t)
	fake := &ckUserFake{respond: func(c ckCall, n int) (int, string) {
		if n == 0 {
			return http.StatusOK, `{"continuationToken":"QW9F","deletedCount":2,"errors":[]}`
		}
		if !strings.Contains(c.body, `"continuationToken":"QW9F"`) {
			t.Errorf("second page body = %s, want the continuation token", c.body)
		}
		return http.StatusOK, `{"deletedCount":1,"errors":[]}`
	}}
	stdout, stderr, code := runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "records", "delete", "--database", "private", "--type", "Note", "--dry-run")...)
	if code != rootcmd.ExitSuccess || len(fake.calls) != 2 {
		t.Fatalf("exit %d, calls %d, stderr %q", code, len(fake.calls), stderr)
	}
	if !strings.Contains(stdout, `"dryRun":true,"matched":3,"deleted":0`) || !strings.Contains(stderr, "every Note record: 3 would be deleted") {
		t.Fatalf("stdout %q stderr %q, want 3 matched and the delete-everything warning", stdout, stderr)
	}
}

// An answer that does not count what it deleted leaves the outcome unknown. The
// receipt keeps the pages that were confirmed.
func TestCloudKitRecordsDeleteByQueryReportsUnknownOutcome(t *testing.T) {
	for _, answer := range []string{"", "{}"} {
		t.Run(answer, func(t *testing.T) {
			setupCloudKitUserToken(t)
			fake := &ckUserFake{respond: func(_ ckCall, n int) (int, string) {
				if n == 0 {
					return http.StatusOK, `{"continuationToken":"QW9F","deletedCount":2,"errors":[]}`
				}
				return http.StatusOK, answer
			}}
			stdout, stderr, code := runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "records", "delete", "--database", "private", "--type", "Note", "--confirm")...)
			if code == rootcmd.ExitSuccess || !strings.Contains(stdout, `"matched":2,"deleted":2`) || !strings.Contains(stderr, "outcome is unknown") {
				t.Fatalf("exit %d, stdout %q, stderr %q; want two confirmed deletions and an unknown outcome", code, stdout, stderr)
			}
		})
	}
}

func TestCloudKitRecordsWritesRefusedBeforeAnyRequest(t *testing.T) {
	path := ""
	for _, tc := range []struct {
		name     string
		readOnly bool
		args     func() []string
		wantExit int
		wantErr  string
	}{
		{name: "upsert read-only", readOnly: true, args: func() []string { return ckDevArgs("cloudkit", "records", "upsert", "--file", path) }, wantExit: rootcmd.ExitReadOnly},
		{name: "delete read-only", readOnly: true, args: func() []string {
			return ckDevArgs("cloudkit", "records", "delete", "--type", "Note", "--confirm")
		}, wantExit: rootcmd.ExitReadOnly},
		{name: "zones delete read-only", readOnly: true, args: func() []string { return ckDevArgs("cloudkit", "zones", "delete", "--name", "Notes", "--confirm") }, wantExit: rootcmd.ExitReadOnly},
		{name: "delete with name and type", args: func() []string {
			return ckDevArgs("cloudkit", "records", "delete", "--name", "a", "--type", "Note", "--confirm")
		}, wantExit: rootcmd.ExitUsage, wantErr: "--name and --type are mutually exclusive"},
		{name: "filter without type", args: func() []string {
			return ckDevArgs("cloudkit", "records", "delete", "--name", "a", "--filter", "n == 1", "--confirm")
		}, wantExit: rootcmd.ExitUsage, wantErr: "--filter needs --type"},
		{name: "delete with two conditions in one filter", args: func() []string {
			return ckDevArgs("cloudkit", "records", "delete", "--type", "Note", "--filter", `region IN ["US","CA"] AND status == draft`, "--confirm")
		}, wantExit: rootcmd.ExitUsage, wantErr: "repeat --filter"},
		{name: "zones on the public database", args: func() []string {
			return ckDevArgs("cloudkit", "zones", "list", "--database", "public")
		}, wantExit: rootcmd.ExitUsage, wantErr: "--database must be private or shared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupCloudKitUserToken(t)
			if tc.readOnly {
				t.Setenv("ASC_READ_ONLY", "1")
			}
			path = writeCloudKitRecordsFile(t, `[{"recordName":"a1","recordType":"Note","fields":{"n":1}}]`)
			fake := &ckUserFake{respond: func(ckCall, int) (int, string) { return http.StatusOK, `{}` }}
			_, stderr, code := runCloudKitRecords(t, fake, tc.args()...)
			if code != tc.wantExit || !strings.Contains(stderr, tc.wantErr) || len(fake.calls) != 0 {
				t.Fatalf("exit %d, stderr %q, calls %d; want exit %d with %q and no request", code, stderr, len(fake.calls), tc.wantExit, tc.wantErr)
			}
		})
	}
}

func TestCloudKitWritesWithoutConfirmPrintThePlan(t *testing.T) {
	const zones = `{"zones":[{"atomic":true,"zoneName":"Notes","zoneType":"REGULAR_CUSTOM_ZONE"}]}`
	path := ""
	for _, tc := range []struct {
		name       string
		args       func() []string
		wantExit   int
		wantStdout string
		wantStderr string
	}{
		{name: "production upsert", args: func() []string {
			return []string{"cloudkit", "records", "upsert", "--container", "iCloud.com.example.app", "--environment", "production", "--type", "Note", "--file", path, "--output", "json"}
		}, wantExit: rootcmd.ExitUsage, wantStdout: `"dryRun":true,"force":false,"total":1,"created":1`, wantStderr: "Error: --confirm is required to write records to production"},
		{
			name: "records delete", args: func() []string { return ckDevArgs("cloudkit", "records", "delete", "--name", "note-1") },
			wantExit: rootcmd.ExitUsage, wantStdout: `"dryRun":true,"matched":1,"deleted":0`, wantStderr: "Error: --confirm is required to delete records",
		},
		{
			name: "zones delete", args: func() []string { return ckDevArgs("cloudkit", "zones", "delete", "--name", "Notes") },
			wantExit: rootcmd.ExitUsage, wantStdout: `"zone":"Notes","deleted":false`, wantStderr: "Error: --confirm is required to delete the zone",
		},
		{
			name: "zones delete dry run", args: func() []string { return ckDevArgs("cloudkit", "zones", "delete", "--name", "Notes", "--dry-run") },
			wantExit: rootcmd.ExitSuccess, wantStdout: `"zone":"Notes","deleted":false`,
		},
		{
			name: "zones delete dry run of a missing zone", args: func() []string { return ckDevArgs("cloudkit", "zones", "delete", "--name", "Gone", "--dry-run") },
			wantExit: rootcmd.ExitNotFound, wantStderr: `zone "Gone" does not exist`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupCloudKitUserToken(t)
			path = writeCloudKitRecordsFile(t, `[{"recordName":"note-2","fields":{"n":1}}]`)
			fake := &ckUserFake{respond: func(c ckCall, _ int) (int, string) {
				switch {
				case strings.HasSuffix(c.path, "/zones"):
					return http.StatusOK, zones
				case strings.Contains(c.body, "note-2"):
					return http.StatusOK, `{"recordResults":[{"type":"error","errorCode":"NOT_FOUND","message":"Record not found","recordName":"note-2"}]}`
				}
				return http.StatusOK, `{"recordResults":[{"type":"existing","recordName":"note-1","record":` + ckUserNote1 + `}]}`
			}}
			stdout, stderr, code := runCloudKitRecords(t, fake, tc.args()...)
			if code != tc.wantExit || !strings.Contains(stdout, tc.wantStdout) || !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d with %q and %q", code, stdout, stderr, tc.wantExit, tc.wantStdout, tc.wantStderr)
			}
			for _, c := range fake.calls {
				if c.method == http.MethodDelete || strings.HasSuffix(c.path, "/records") {
					t.Fatalf("sent the write %s %s", c.method, c.path)
				}
			}
		})
	}
}

func TestCloudKitRecordFailuresExitLikeRequestErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		setup      func(t *testing.T)
		failure    func(c ckCall) (int, string)
		wantExit   int
		wantFailed int
	}{
		{
			name: "web services conflict", setup: func(t *testing.T) { setupCloudKitServerKey(t) },
			failure: func(ckCall) (int, string) {
				return http.StatusOK, `{"records":[{"recordName":"note-1","reason":"client oplock error updating record","serverErrorCode":"CONFLICT"}]}`
			},
			wantExit: rootcmd.ExitConflict,
		},
		{
			name: "user token stale change tag", setup: setupCloudKitUserToken,
			failure: func(ckCall) (int, string) {
				return http.StatusBadRequest, `{"code":400,"message":"invalid-parameters","reason":"client oplock error updating record","requestUuid":"799aaf22"}`
			},
			wantExit: rootcmd.ExitConflict,
		},
		{
			name: "missing record beside atomic errors", setup: func(t *testing.T) { setupCloudKitServerKey(t) },
			failure: func(ckCall) (int, string) {
				return http.StatusOK, `{"records":[{"recordName":"note-1","reason":"Record not found","serverErrorCode":"NOT_FOUND"},{"recordName":"note-2","reason":"Atomic failure","serverErrorCode":"ATOMIC_ERROR"}]}`
			},
			wantExit: rootcmd.ExitNotFound, wantFailed: 2,
		},
		{
			name: "conflict beside an atomic error", setup: func(t *testing.T) { setupCloudKitServerKey(t) },
			failure: func(ckCall) (int, string) {
				return http.StatusOK, `{"records":[{"recordName":"note-1","reason":"client oplock error updating record","serverErrorCode":"CONFLICT"},{"recordName":"note-2","reason":"Atomic failure","serverErrorCode":"ATOMIC_ERROR"}]}`
			},
			wantExit: rootcmd.ExitConflict, wantFailed: 2,
		},
		{
			name: "only atomic errors", setup: func(t *testing.T) { setupCloudKitServerKey(t) },
			failure: func(ckCall) (int, string) {
				return http.StatusOK, `{"records":[{"recordName":"note-1","reason":"Atomic failure","serverErrorCode":"ATOMIC_ERROR"},{"recordName":"note-2","reason":"Atomic failure","serverErrorCode":"ATOMIC_ERROR"}]}`
			},
			wantExit: rootcmd.ExitError, wantFailed: 2,
		},
		{
			name: "user token missing record type", setup: setupCloudKitUserToken,
			failure: func(ckCall) (int, string) {
				return http.StatusNotFound, `{"code":404,"message":"not-found","reason":"could not find record_type with name 'Note'","requestUuid":"u2"}`
			},
			wantExit: rootcmd.ExitNotFound,
		},
		{
			name: "user token other bad request", setup: setupCloudKitUserToken,
			failure: func(ckCall) (int, string) {
				return http.StatusBadRequest, `{"code":400,"message":"bad-request","reason":"invalid field","requestUuid":"u1"}`
			},
			wantExit: rootcmd.ExitError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)
			records := `{"recordName":"note-1","recordType":"Note","recordChangeTag":"stale","fields":{"title":"Changed"}}`
			if tc.wantFailed == 0 {
				tc.wantFailed = 1
			} else {
				records += `,{"recordName":"note-2","recordType":"Note","fields":{"title":"New"}}`
			}
			path := writeCloudKitRecordsFile(t, "["+records+"]")
			fake := &ckUserFake{respond: func(c ckCall, _ int) (int, string) {
				if strings.HasSuffix(c.path, "/lookup") {
					if tc.wantFailed == 2 {
						return http.StatusOK, `{"records":[{"recordName":"note-1","recordType":"Note","recordChangeTag":"mxajqrcw","fields":{"title":{"value":"First","type":"STRING"}}},{"recordName":"note-2","reason":"Record not found","serverErrorCode":"NOT_FOUND"}]}`
					}
					if strings.Contains(c.path, "apple-cloudkit") {
						return http.StatusOK, `{"records":[{"recordName":"note-1","recordType":"Note","recordChangeTag":"mxajqrcw","fields":{"title":{"value":"First","type":"STRING"}}}]}`
					}
					return http.StatusOK, `{"recordResults":[{"type":"existing","recordName":"note-1","record":` + ckUserNote1 + `}]}`
				}
				return tc.failure(c)
			}}
			stdout, stderr, code := runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "records", "upsert", "--file", path)...)
			if code != tc.wantExit || !strings.Contains(stdout, fmt.Sprintf(`"failed":%d`, tc.wantFailed)) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d and %d failure(s)", code, stdout, stderr, tc.wantExit, tc.wantFailed)
			}
		})
	}
}

func TestCloudKitRecordsViewFailsOnLookupErrorsOtherThanNotFound(t *testing.T) {
	setupCloudKitUserToken(t)
	fake := &ckUserFake{respond: func(ckCall, int) (int, string) {
		return http.StatusOK, `{"recordResults":[{"type":"error","errorCode":"AUTHENTICATION_FAILED","message":"Authentication failed","recordName":"note-1"}]}`
	}}
	_, stderr, code := runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "records", "view", "--database", "private", "--name", "note-1")...)
	if code != rootcmd.ExitAuth || strings.Contains(stderr, "Not found") {
		t.Fatalf("exit %d, stderr %q; want the auth exit code, not a not-found report", code, stderr)
	}
}

func TestCloudKitRecordsErrorsNameTheFix(t *testing.T) {
	for _, tc := range []struct {
		name      string
		serverKey bool
		status    int
		body      string
		wantExit  int
		wantHint  string
	}{
		{name: "missing index", status: http.StatusBadRequest, body: `{"code":400,"message":"bad-request","reason":"Field 'body' is not marked queryable","requestUuid":"u1"}`, wantExit: rootcmd.ExitHTTPBadRequest, wantHint: "Hint: Mark body QUERYABLE"},
		{name: "record type missing from the environment", status: http.StatusNotFound, body: `{"code":404,"message":"not-found","reason":"ObjectNotFoundException: could not find record_type with name 'Note'","requestUuid":"u5"}`, wantExit: rootcmd.ExitNotFound, wantHint: "asc cloudkit schema deploy --container ID --dry-run"},
		{name: "missing zone", status: http.StatusNotFound, body: ckUserNotFoundBody, wantExit: rootcmd.ExitNotFound, wantHint: "asc cloudkit zones list"},
		{name: "rejected token", status: http.StatusUnauthorized, body: `{"code":401,"message":"authentication-failed","reason":"There was a problem with your request.","requestUuid":"u3"}`, wantExit: rootcmd.ExitAuth, wantHint: "Hint: Set CLOUDKIT_USER_TOKEN"},
		{name: "unreadable user token", status: http.StatusInternalServerError, body: `{"code":500,"message":"internal-error","reason":"There was a problem with your request.","requestUuid":"u4"}`, wantExit: rootcmd.ExitHTTPInternalServer, wantHint: "asc cloudkit auth status --container ID"},
		{name: "web services unknown container", serverKey: true, status: http.StatusBadRequest, body: `{"uuid":"u6","serverErrorCode":"BAD_REQUEST","reason":"Invalid container to get datastore"}`, wantExit: rootcmd.ExitNotFound, wantHint: "asc cloudkit containers list"},
		{name: "web services internal error", serverKey: true, status: http.StatusInternalServerError, body: `{"uuid":"u7","serverErrorCode":"INTERNAL_ERROR","reason":"Internal Server Error"}`, wantExit: rootcmd.ExitHTTPInternalServer, wantHint: "a container it does not know"},
		{name: "web services record type missing", serverKey: true, status: http.StatusNotFound, body: `{"uuid":"u8","serverErrorCode":"NOT_FOUND","reason":"Did not find record type: Note"}`, wantExit: rootcmd.ExitNotFound, wantHint: "The record type is not in this environment's schema"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := ckDevArgs("cloudkit", "records", "query", "--database", "private", "--type", "Note", "--filter", "body == x")
			setupCloudKitUserToken(t)
			if tc.serverKey {
				setupCloudKitServerKey(t)
				args = ckDevArgs("cloudkit", "records", "query", "--type", "Note", "--filter", "body == x")
			}
			fake := &ckUserFake{respond: func(ckCall, int) (int, string) { return tc.status, tc.body }}
			_, stderr, code := runCloudKitRecords(t, fake, args...)
			if code != tc.wantExit || !strings.Contains(stderr, tc.wantHint) {
				t.Fatalf("exit %d, stderr %q; want exit %d with %q", code, stderr, tc.wantExit, tc.wantHint)
			}
		})
	}
}

// Apple answers 204 to a delete of an absent record, so asc looks the names
// up first and reports the absent ones instead of counting them as deleted.
func TestCloudKitRecordsDeleteByNameReportsAbsentRecords(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T)
		lookup string
		delete string
	}{
		{
			name: "web services", setup: func(t *testing.T) { setupCloudKitServerKey(t) },
			lookup: `{"records":[{"recordName":"note-1","recordType":"Note","recordChangeTag":"mxajqrcw","fields":{}},{"recordName":"gone","reason":"Record not found","serverErrorCode":"NOT_FOUND"}]}`,
			delete: "api.apple-cloudkit.com/database/1/iCloud.com.example.app/development/public/records/modify",
		},
		{
			name: "user token", setup: setupCloudKitUserToken,
			lookup: `{"recordResults":[{"type":"existing","recordName":"note-1","record":` + ckUserNote1 + `},{"type":"error","errorCode":"NOT_FOUND","message":"Record not found","recordName":"gone"}]}`,
			delete: ckUserDBPath + "PUBLIC/zones/_defaultZone/records/note-1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)
			fake := &ckUserFake{respond: func(c ckCall, _ int) (int, string) {
				if strings.HasSuffix(c.path, "/lookup") {
					return http.StatusOK, tc.lookup
				}
				if c.method == http.MethodDelete {
					return http.StatusNoContent, ""
				}
				return http.StatusOK, `{"records":[{"recordName":"note-1","deleted":true}]}`
			}}
			stdout, _, code := runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "records", "delete", "--name", "note-1", "--name", "gone", "--confirm")...)
			if code == rootcmd.ExitSuccess || len(fake.calls) != 2 || fake.calls[1].path != tc.delete || strings.Contains(fake.calls[1].body, "gone") {
				t.Fatalf("exit %d, calls %+v; want a lookup, then a delete of note-1 only, and a failure", code, fake.calls)
			}
			if !strings.Contains(stdout, `"matched":1,"deleted":1,"failed":1`) || !strings.Contains(stdout, `"recordName":"gone","operationType":"delete","serverErrorCode":"NOT_FOUND"`) {
				t.Fatalf("stdout = %s, want note-1 deleted and gone reported NOT_FOUND", stdout)
			}
		})
	}
}

func TestCloudKitRecordsChangesFollowsTheChangeToken(t *testing.T) {
	setupCloudKitUserToken(t)
	fake := &ckUserFake{respond: func(c ckCall, n int) (int, string) {
		if n == 0 {
			if c.body != `{"resultsLimit":1}` {
				t.Errorf("first page body = %s, want no change token", c.body)
			}
			return http.StatusOK, `{"changeToken":"T1","moreComing":true,"recordResults":[{"type":"existing","recordName":"note-1","record":` + ckUserNote1 + `}]}`
		}
		if c.body != `{"changeToken":"T1","resultsLimit":1}` {
			t.Errorf("second page body = %s, want change token T1", c.body)
		}
		return http.StatusOK, `{"changeToken":"T2","moreComing":false,"recordResults":[{"type":"deleted","recordName":"note-2"}]}`
	}}
	stdout, stderr, code := runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "records", "changes", "--zone", "Notes", "--limit", "1", "--paginate")...)
	if code != rootcmd.ExitSuccess || len(fake.calls) != 2 || fake.calls[0].path != ckUserDBPath+"PRIVATE/zones/Notes/changes" {
		t.Fatalf("exit %d, calls %+v, stderr %q", code, fake.calls, stderr)
	}
	var got struct {
		ChangeToken   string `json:"changeToken"`
		MoreComing    bool   `json:"moreComing"`
		RecordResults []struct {
			Type       string `json:"type"`
			RecordName string `json:"recordName"`
		} `json:"recordResults"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("unmarshal %q: %v", stdout, err)
	}
	if got.ChangeToken != "T2" || got.MoreComing || len(got.RecordResults) != 2 || got.RecordResults[1].Type != "deleted" {
		t.Fatalf("output = %+v, want both pages and the last token T2", got)
	}
}

func TestCloudKitRecordsChangesPrintsTheSyncTokenAndRefusesDefaultZone(t *testing.T) {
	setupCloudKitUserToken(t)
	fake := &ckUserFake{respond: func(ckCall, int) (int, string) {
		return http.StatusOK, `{"changeToken":"T9","moreComing":true,"recordResults":[]}`
	}}
	_, stderr, code := runCloudKitRecords(t, fake, "cloudkit", "records", "changes", "--container", "iCloud.com.example.app", "--environment", "development", "--zone", "Notes", "--sync-token", "T8", "--output", "table")
	if code != rootcmd.ExitSuccess || !strings.Contains(stderr, "Sync token: T9") || !strings.Contains(stderr, "More changes are available") {
		t.Fatalf("exit %d, stderr %q; want the next sync token", code, stderr)
	}
	if !strings.Contains(fake.calls[0].body, `"changeToken":"T8"`) {
		t.Fatalf("body = %s, want --sync-token sent", fake.calls[0].body)
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{args: ckDevArgs("cloudkit", "records", "changes"), want: "Error: --zone is required"},
		{args: ckDevArgs("cloudkit", "records", "changes", "--zone", "_defaultZone"), want: "no change history for _defaultZone"},
	} {
		args, want := tc.args, tc.want
		fake = &ckUserFake{respond: func(ckCall, int) (int, string) { return http.StatusOK, `{}` }}
		_, stderr, code = runCloudKitRecords(t, fake, args...)
		if code != rootcmd.ExitUsage || !strings.Contains(stderr, want) || len(fake.calls) != 0 {
			t.Fatalf("%q: exit %d, stderr %q, calls %d; want %q before any request", args, code, stderr, len(fake.calls), want)
		}
	}
}

// Tokens come from Apple; the stderr lines that show them must not pass
// terminal escape sequences through.
func TestCloudKitTokenLinesStripTerminalControls(t *testing.T) {
	const token = `T9\u001b]0;PWNED\u0007`
	for _, tc := range []struct {
		name   string
		args   []string
		answer string
		want   string
	}{
		{name: "records changes", args: []string{"cloudkit", "records", "changes", "--zone", "Notes"}, answer: `{"changeToken":"` + token + `","moreComing":false,"recordResults":[]}`, want: "Sync token: T9]0;PWNED\n"},
		{name: "zones changes", args: []string{"cloudkit", "zones", "changes"}, answer: `{"changeToken":"` + token + `","moreComing":false,"zones":[]}`, want: "Sync token: T9]0;PWNED\n"},
		{name: "records query", args: []string{"cloudkit", "records", "query", "--database", "private", "--type", "Note"}, answer: `{"records":[],"continuationToken":"` + token + `"}`, want: "pass --continuation-token T9]0;PWNED for the next page"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupCloudKitUserToken(t)
			fake := &ckUserFake{respond: func(ckCall, int) (int, string) { return http.StatusOK, tc.answer }}
			args := append(tc.args, "--container", "iCloud.com.example.app", "--environment", "development", "--output", "table")
			_, stderr, code := runCloudKitRecords(t, fake, args...)
			if code != rootcmd.ExitSuccess || !strings.Contains(stderr, tc.want) || strings.ContainsAny(stderr, "\x1b\x07") {
				t.Fatalf("exit %d, stderr %q; want %q with no control characters", code, stderr, tc.want)
			}
		})
	}
}

const ckAssetHost = "cvws.icloud-content.com"

// The upload fixtures follow Web Services assets/upload and the database
// API's createAssetUploadUrl: a URL on Apple's content host that takes the raw
// bytes and answers with a singleFile receipt.
func TestCloudKitRecordsUpsertUploadsAssetFiles(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nasset-bytes")
	receipt := `{"singleFile":{"fileChecksum":"AQ","receipt":"r1","referenceChecksum":"AR","size":19,"wrappingKey":"wk"}}`
	for _, tc := range []struct {
		name        string
		setup       func(t *testing.T)
		viaFlag     bool
		assetValue  string // the asset field's "value" beside its "file"
		lookup      string
		uploadURL   string
		wantWrite   string
		wantAsset   string
		writeAnswer string
	}{
		{
			name: "web services from the records file", setup: func(t *testing.T) { setupCloudKitServerKey(t) },
			lookup:      `{"records":[{"recordName":"n1","reason":"Record not found","serverErrorCode":"NOT_FOUND"}]}`,
			uploadURL:   `{"tokens":[{"recordName":"n1","fieldName":"cover","url":"https://` + ckAssetHost + `/upload/1"}]}`,
			wantWrite:   "api.apple-cloudkit.com/database/1/iCloud.com.example.app/development/public/records/modify",
			wantAsset:   `"cover":{"type":"ASSETID","value":{"fileChecksum":"AQ","receipt":"r1"`,
			writeAnswer: `{"records":[{"recordName":"n1","recordType":"Note","recordChangeTag":"t1","fields":{}}]}`,
		},
		{
			name: "user token from --asset", setup: setupCloudKitUserToken, viaFlag: true,
			lookup:      `{"recordResults":[{"type":"error","errorCode":"NOT_FOUND","message":"Record not found","recordName":"n1"}]}`,
			uploadURL:   `{"url":"https://` + ckAssetHost + `/upload/1"}`,
			wantWrite:   ckUserDBPath + "PUBLIC/zones/_defaultZone/records",
			wantAsset:   `"cover":{"type":"assetType","value":{"fileChecksum":"AQ","receipt":"r1"`,
			writeAnswer: `{"record":{"recordName":"n1","recordType":"Note","recordChangeTag":"t1","fields":{}}}`,
		},
		{
			name: "replacement beside the asset an export holds", setup: func(t *testing.T) { setupCloudKitServerKey(t) },
			assetValue:  `"value":{"fileChecksum":"OLD","size":5},`,
			lookup:      `{"records":[{"recordName":"n1","recordType":"Note","recordChangeTag":"t0","fields":{"title":{"value":"x"},"cover":{"type":"ASSETID","value":{"fileChecksum":"OLD","size":5}}}}]}`,
			uploadURL:   `{"tokens":[{"recordName":"n1","fieldName":"cover","url":"https://` + ckAssetHost + `/upload/1"}]}`,
			wantWrite:   "api.apple-cloudkit.com/database/1/iCloud.com.example.app/development/public/records/modify",
			wantAsset:   `"cover":{"type":"ASSETID","value":{"fileChecksum":"AQ","receipt":"r1"`,
			writeAnswer: `{"records":[{"recordName":"n1","recordType":"Note","recordChangeTag":"t1","fields":{}}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "cover.png"), png, 0o600); err != nil {
				t.Fatal(err)
			}
			record := `[{"recordName":"n1","recordType":"Note","fields":{"title":"x","cover":{"type":"ASSETID",` + tc.assetValue + `"file":"cover.png"}}}]`
			args := []string{}
			if tc.viaFlag {
				record = `[{"recordName":"n1","recordType":"Note","fields":{"title":"x"}}]`
				args = []string{"--asset", "cover=" + filepath.Join(dir, "cover.png")}
			}
			path := filepath.Join(dir, "records.json")
			if err := os.WriteFile(path, []byte(record), 0o600); err != nil {
				t.Fatal(err)
			}
			fake := &ckUserFake{respond: func(c ckCall, _ int) (int, string) {
				switch {
				case strings.HasSuffix(c.path, "/lookup"):
					return http.StatusOK, tc.lookup
				case strings.HasSuffix(c.path, "/assets/upload"), strings.HasSuffix(c.path, "/assetUploadUrls"):
					return http.StatusOK, tc.uploadURL
				case c.path == ckAssetHost+"/upload/1":
					return http.StatusOK, receipt
				}
				return http.StatusCreated, tc.writeAnswer
			}}

			_, stderr, code := runCloudKitRecords(t, fake, ckDevArgs(append([]string{"cloudkit", "records", "upsert", "--file", path}, args...)...)...)
			if code != rootcmd.ExitSuccess {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			var upload, write *ckCall
			for i, c := range fake.calls {
				switch c.path {
				case ckAssetHost + "/upload/1":
					upload = &fake.calls[i]
				case tc.wantWrite:
					write = &fake.calls[i]
				}
			}
			if upload == nil || write == nil {
				t.Fatalf("calls = %+v, want an upload and a write", fake.calls)
			}
			if upload.method != http.MethodPost || upload.body != string(png) {
				t.Fatalf("upload = %s %q, want the file's bytes posted", upload.method, upload.body)
			}
			for name := range upload.header {
				if strings.HasPrefix(name, "X-Apple-Cloudkit") {
					t.Fatalf("upload carried %s; the content host must get no CloudKit credentials", name)
				}
			}
			if !strings.Contains(write.body, tc.wantAsset) || strings.Contains(write.body, "cover.png") {
				t.Fatalf("write body = %s, want the receipt %s in place of the file", write.body, tc.wantAsset)
			}
		})
	}
}

func TestCloudKitRecordsUpsertChecksAssetFilesBeforeAnyRequest(t *testing.T) {
	const outsideFile = `{"recordName":"n1","recordType":"Note","fields":{"cover":{"type":"ASSETID","file":"OUTSIDE"}}}`
	for _, tc := range []struct {
		name    string
		size    int64
		record  string
		extra   []string
		wantErr string
	}{
		{name: "dry run uploads nothing", size: 4, extra: []string{"--dry-run"}},
		{name: "missing file", size: -1, wantErr: "cover.png: no such file\n"},
		{name: "over the size limit", size: 250<<20 + 1, wantErr: "limited to 262144000 bytes"},
		{name: "private database", size: 4, extra: []string{"--database", "private"}, wantErr: "asc uploads assets only to the public database"},
		{name: "absolute path", size: 4, record: outsideFile, wantErr: "must stay inside the records file's directory; pass a file elsewhere with --asset cover=PATH"},
		{name: "parent path", size: 4, record: strings.Replace(outsideFile, "OUTSIDE", "../OUTSIDE", 1), wantErr: "must stay inside the records file's directory"},
		{name: "file on a field without an asset type", size: 4, record: `{"recordName":"n1","recordType":"Note","fields":{"title":{"value":"hello","file":"cover.png"}}}`, wantErr: `field "title": only an asset field`},
		{name: "dot-dot record name", size: 4, record: `{"recordName":"..","recordType":"Note","fields":{"title":"x"}}`, wantErr: `recordName must not be "." or ".."`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupCloudKitUserToken(t)
			dir := t.TempDir()
			secret := filepath.Join(t.TempDir(), "id_ed25519")
			if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
				t.Fatal(err)
			}
			record := `{"recordName":"n1","recordType":"Note","fields":{"cover":{"type":"ASSETID","file":"cover.png"}}}`
			if tc.record != "" {
				record = strings.Replace(tc.record, "../OUTSIDE", filepath.Join("..", filepath.Base(filepath.Dir(secret)), "id_ed25519"), 1)
				record = strings.Replace(record, "OUTSIDE", secret, 1)
			}
			if tc.size >= 0 {
				f, err := os.Create(filepath.Join(dir, "cover.png"))
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(tc.size); err != nil {
					t.Fatal(err)
				}
				_ = f.Close()
			}
			path := filepath.Join(dir, "records.json")
			if err := os.WriteFile(path, []byte("["+record+"]"), 0o600); err != nil {
				t.Fatal(err)
			}
			fake := &ckUserFake{respond: func(ckCall, int) (int, string) {
				return http.StatusOK, `{"recordResults":[{"type":"error","errorCode":"NOT_FOUND","message":"Record not found","recordName":"n1"}]}`
			}}
			stdout, stderr, code := runCloudKitRecords(t, fake, ckDevArgs(append([]string{"cloudkit", "records", "upsert", "--file", path}, tc.extra...)...)...)
			if tc.wantErr == "" {
				if code != rootcmd.ExitSuccess || len(fake.calls) != 1 || !strings.Contains(stdout, `"operationType":"create"`) {
					t.Fatalf("exit %d, calls %+v, stdout %q; want only the lookup and a planned create", code, fake.calls, stdout)
				}
				return
			}
			if code != rootcmd.ExitUsage || !strings.Contains(stderr, tc.wantErr) || len(fake.calls) != 0 {
				t.Fatalf("exit %d, stderr %q, calls %d; want %q before any request", code, stderr, len(fake.calls), tc.wantErr)
			}
		})
	}
}

func TestCloudKitRecordsViewDownloadsAssets(t *testing.T) {
	setupCloudKitUserToken(t)
	png := "\x89PNG\r\n\x1a\nasset-bytes"
	lookup := `{"recordResults":[{"type":"existing","recordName":"note-1","record":{"recordName":"note-1","recordType":"Note","recordChangeTag":"t1","fields":{"cover":{"type":"assetType","value":{"downloadUrl":"https://` + ckAssetHost + `/B/abc/${f}?o=1","fileChecksum":"AQ","size":19}}}}}]}`
	api := &ckUserFake{respond: func(ckCall, int) (int, string) { return http.StatusOK, lookup }}
	var downloads []*http.Request
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != ckAssetHost {
			return api.RoundTrip(req)
		}
		downloads = append(downloads, req)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/octet-stream"}}, Body: io.NopCloser(strings.NewReader(png))}, nil
	})
	dir := t.TempDir()
	args := ckDevArgs("cloudkit", "records", "view", "--database", "private", "--name", "note-1", "--download-assets", dir)
	want := filepath.Join(dir, "note-1", "cover.png")

	_, stderr, code := runCloudKitRecords(t, transport, args...)
	if code != rootcmd.ExitSuccess || !strings.Contains(stderr, "Saved "+want) {
		t.Fatalf("exit %d, stderr %q; want %s saved", code, stderr, want)
	}
	if len(downloads) != 1 || downloads[0].URL.Path != "/B/abc/cover" || downloads[0].Header.Get("X-Apple-CloudKit-User-Token") != "" {
		t.Fatalf("downloads = %+v, want one credential-free GET of the cover URL", downloads)
	}
	if got, err := os.ReadFile(want); err != nil || string(got) != png {
		t.Fatalf("saved %q (%v), want the asset bytes", got, err)
	}

	if err := os.WriteFile(want, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr, code = runCloudKitRecords(t, transport, args...)
	if code == rootcmd.ExitSuccess || !strings.Contains(stderr, "already exists; pass --overwrite") {
		t.Fatalf("exit %d, stderr %q; want a refusal to overwrite", code, stderr)
	}
	if got, _ := os.ReadFile(want); string(got) != "keep" {
		t.Fatalf("file = %q, want it kept", got)
	}
	_, stderr, code = runCloudKitRecords(t, transport, append(args, "--overwrite")...)
	if got, _ := os.ReadFile(want); code != rootcmd.ExitSuccess || string(got) != png {
		t.Fatalf("exit %d, stderr %q, file %q; want it replaced with --overwrite", code, stderr, got)
	}
}

// Records whose names differ only in case share a file on most Mac volumes.
// The second download must not replace the first and report both as saved.
func TestCloudKitRecordsViewKeepsAssetsOfRecordsThatShareAFile(t *testing.T) {
	setupCloudKitUserToken(t)
	dir := t.TempDir()
	record := func(name string) string {
		return `{"type":"existing","recordName":"` + name + `","record":{"recordName":"` + name + `","recordType":"Note","recordChangeTag":"t1","fields":{"cover":{"type":"assetType","value":{"downloadUrl":"https://` + ckAssetHost + `/` + name + `/${f}","fileChecksum":"AQ","size":4}}}}}`
	}
	api := &ckUserFake{respond: func(ckCall, int) (int, string) {
		return http.StatusOK, `{"recordResults":[` + record("Note") + `,` + record("note") + `]}`
	}}
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != ckAssetHost {
			return api.RoundTrip(req)
		}
		if req.URL.Path == "/note/cover" {
			// A hard link gives both names one file on a volume that tells case apart.
			err := errors.Join(os.MkdirAll(filepath.Join(dir, "note"), 0o755), os.Link(filepath.Join(dir, "Note", "cover.png"), filepath.Join(dir, "note", "cover.png")))
			if err != nil && !errors.Is(err, os.ErrExist) {
				t.Error(err)
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(strings.NewReader(req.URL.Path))}, nil
	})
	_, stderr, code := runCloudKitRecords(t, transport, ckDevArgs("cloudkit", "records", "view", "--database", "private", "--name", "Note", "--name", "note", "--download-assets", dir, "--overwrite")...)
	if code == rootcmd.ExitSuccess || strings.Count(stderr, "Saved ") != 1 || !strings.Contains(stderr, "is the same file as") {
		t.Fatalf("exit %d, stderr %q; want one saved file and the other refused", code, stderr)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "Note", "cover.png")); err != nil || string(got) != "/Note/cover" {
		t.Fatalf("saved %q (%v), want the first record's asset", got, err)
	}
}

// A record name is Apple-supplied; one with control characters must not
// become a directory name or reach the terminal.
func TestCloudKitRecordsViewRefusesControlCharactersInAssetPaths(t *testing.T) {
	setupCloudKitUserToken(t)
	lookup := `{"recordResults":[{"type":"existing","recordName":"note-1","record":{"recordName":"\u001b]0;PWNED\u0007note","recordType":"Note","recordChangeTag":"t1","fields":{"cover":{"type":"assetType","value":{"downloadUrl":"https://` + ckAssetHost + `/B/${f}","size":3}}}}}]}`
	api := &ckUserFake{respond: func(ckCall, int) (int, string) { return http.StatusOK, lookup }}
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != ckAssetHost {
			return api.RoundTrip(req)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(strings.NewReader("abc"))}, nil
	})
	dir := t.TempDir()
	_, stderr, code := runCloudKitRecords(t, transport, ckDevArgs("cloudkit", "records", "view", "--database", "private", "--name", "note-1", "--download-assets", dir)...)
	entries, _ := os.ReadDir(dir)
	if code == rootcmd.ExitSuccess || !strings.Contains(stderr, "cannot save to a file named") || strings.ContainsAny(stderr, "\x1b\x07") || len(entries) != 0 {
		t.Fatalf("exit %d, stderr %q, %d entries; want the asset refused with nothing written", code, stderr, len(entries))
	}
}

// A development-only server key is rejected in production; when a user token
// is configured too, the hint names --auth user.
func TestCloudKitRecordsRejectedServerKeyHintNamesAuthUser(t *testing.T) {
	for _, tc := range []struct {
		name      string
		userToken string
		want      bool
	}{
		{name: "user token configured", userToken: "ck-user-secret", want: true},
		{name: "no user token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupCloudKitServerKey(t)
			t.Setenv("CLOUDKIT_USER_TOKEN", tc.userToken)
			fake := &ckUserFake{respond: func(ckCall, int) (int, string) {
				return http.StatusUnauthorized, `{"uuid":"u1","serverErrorCode":"AUTHENTICATION_FAILED","reason":"no auth method found"}`
			}}
			_, stderr, code := runCloudKitRecords(t, fake, "cloudkit", "records", "query", "--container", "iCloud.com.example.app", "--environment", "production", "--type", "Note")
			if code != rootcmd.ExitAuth || !strings.Contains(stderr, "Check the server-to-server key") || strings.Contains(stderr, "--auth user") != tc.want {
				t.Fatalf("exit %d, stderr %q; want the server key hint, naming --auth user: %v", code, stderr, tc.want)
			}
		})
	}
}

func TestCloudKitRecordsTableShowsFields(t *testing.T) {
	setupCloudKitUserToken(t)
	record := `{"recordName":"note-1","recordType":"Note","recordChangeTag":"t1","fields":{` +
		`"title":{"type":"stringType","value":"A title that runs well past the forty character cell limit"},` +
		`"priority":{"type":"int64Type","value":3},` +
		`"tags":{"type":"stringListType","value":["work","home"]},` +
		`"cover":{"type":"assetType","value":{"downloadUrl":"https://cvws.icloud-content.com/B/x","fileChecksum":"AQ","size":2048}},` +
		`"owner":{"type":"referenceType","value":{"recordName":"user-9","action":"NONE"}}}}`
	for _, tc := range []struct {
		name  string
		args  []string
		reply string
		want  []string
		skip  []string
	}{
		{
			name:  "query shows every field, sorted",
			args:  []string{"cloudkit", "records", "query", "--database", "private", "--type", "Note"},
			reply: `{"records":[` + record + `]}`,
			want:  []string{"cover", "owner", "priority", "tags", "title", "asset (2.0 KB)", "user-9", "work, home", "A title that runs well past the forty c…"},
			skip:  []string{"Error"},
		},
		{
			name:  "query shows only --fields",
			args:  []string{"cloudkit", "records", "query", "--database", "private", "--type", "Note", "--fields", "priority,tags"},
			reply: `{"records":[` + record + `]}`,
			want:  []string{"priority", "tags", "work, home"},
			skip:  []string{"cover", "user-9"},
		},
		{
			name:  "view marks missing names",
			args:  []string{"cloudkit", "records", "view", "--database", "private", "--name", "note-1", "--name", "gone"},
			reply: `{"recordResults":[{"type":"existing","recordName":"note-1","record":` + record + `},{"type":"error","errorCode":"NOT_FOUND","message":"Record not found","recordName":"gone"}]}`,
			want:  []string{"title", "Error", "gone", "NOT_FOUND"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &ckUserFake{respond: func(ckCall, int) (int, string) { return http.StatusOK, tc.reply }}
			stdout, stderr, code := runCloudKitRecords(t, fake, append(tc.args, "--container", "iCloud.com.example.app", "--environment", "development", "--output", "table")...)
			if code != rootcmd.ExitSuccess {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(stdout, want) {
					t.Errorf("table missing %q:\n%s", want, stdout)
				}
			}
			for _, skip := range tc.skip {
				if strings.Contains(stdout, skip) {
					t.Errorf("table has %q:\n%s", skip, stdout)
				}
			}
		})
	}
}
