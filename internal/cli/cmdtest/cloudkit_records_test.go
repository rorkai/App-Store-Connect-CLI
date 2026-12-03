package cmdtest

import (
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
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	setupCloudKitServerKey(t)
	file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"n":1}},{"recordName":"a2","fields":{"n":2}},{"recordName":"a3","fields":{"n":3}}]`)
	fake := &ckFake{t: t, respond: func(operation string, call int, body []byte) (int, string) {
		if operation == "lookup" {
			return http.StatusOK, notFoundLookup(body)
		}
		if call == 1 {
			return http.StatusServiceUnavailable, `{"uuid":"u1","serverErrorCode":"TRY_AGAIN_LATER","reason":"Try again later"}`
		}
		return http.StatusOK, createdRecords(body)
	}}

	stdout, _, err := runRootWithHTTPTransport(t, nil, fake, upsertArgs(file, "--confirm", "--batch-size", "1")...)
	if err == nil || !strings.Contains(err.Error(), "TRY_AGAIN_LATER") {
		t.Fatalf("err = %v, want the failed batch's TRY_AGAIN_LATER error", err)
	}
	if rootcmd.ExitCodeFromError(err) == rootcmd.ExitSuccess {
		t.Fatal("exit code = 0, want non-zero")
	}
	if fake.count("modify") != 2 {
		t.Fatalf("modify calls = %d, want 2 (no retry of records/modify, nothing after the failed batch)", fake.count("modify"))
	}
	var receipt struct {
		Created          int               `json:"created"`
		NotConfirmed     int               `json:"notConfirmed"`
		BatchesCompleted int               `json:"batchesCompleted"`
		Records          []json.RawMessage `json:"records"`
		Error            string            `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("unmarshal stdout %q: %v", stdout, err)
	}
	if receipt.Created != 1 || receipt.BatchesCompleted != 1 || receipt.NotConfirmed != 2 || len(receipt.Records) != 1 || receipt.Error == "" {
		t.Fatalf("receipt = %+v, want 1 committed batch and 2 unconfirmed operations", receipt)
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
	setupCloudKitServerKey(t)
	file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"n":1}},{"recordName":"a2","fields":{"n":2}}]`)
	fake := &ckFake{t: t, respond: func(operation string, _ int, body []byte) (int, string) {
		if operation == "lookup" {
			return http.StatusOK, notFoundLookup(body)
		}
		return http.StatusOK, `{"records":[{"recordName":"a1","recordType":"Article","recordChangeTag":"t1","fields":{}}]}`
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
	if receipt.Created != 1 || receipt.Failed != 1 || len(receipt.Failures) != 1 || receipt.Failures[0].RecordName != "a2" {
		t.Fatalf("receipt = %+v, want a2 reported as failed", receipt)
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
		wantExit int
	}{
		{name: "read-only", setup: func(t *testing.T) {
			setupCloudKitServerKey(t)
			t.Setenv("ASC_READ_ONLY", "1")
		}, wantExit: rootcmd.ExitReadOnly},
		{name: "no server key", setup: isolateCloudKitEnv, wantExit: rootcmd.ExitAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)
			file := writeCloudKitRecordsFile(t, `[{"recordName":"a1","fields":{"n":1}}]`)
			fake := &ckFake{t: t, respond: func(string, int, []byte) (int, string) { return http.StatusOK, `{"records":[]}` }}
			_, _, err := runRootWithHTTPTransport(t, nil, fake, upsertArgs(file, "--confirm")...)
			if got := rootcmd.ExitCodeFromError(err); got != tc.wantExit {
				t.Fatalf("exit = %d, want %d (err=%v)", got, tc.wantExit, err)
			}
			if len(fake.requests) != 0 {
				t.Fatalf("requests = %d, want none", len(fake.requests))
			}
		})
	}
}
