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
		{name: "no server key", setup: isolateCloudKitEnv, wantExit: rootcmd.ExitAuth},
		{name: "dot-dot container", setup: isolateCloudKitEnv, extra: []string{"--container", ".."}, wantExit: rootcmd.ExitUsage, wantErr: `--container must not be "." or ".."`},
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
