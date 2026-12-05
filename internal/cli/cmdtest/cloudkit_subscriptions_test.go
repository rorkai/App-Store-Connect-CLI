package cmdtest

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
)

// Bodies below are Apple's, captured from api.apple-cloudkit.com (Web
// Services) and api.icloud.apple.com (user token) on a development container.
const (
	ckSubWebSubscription = `{"subscriptionID":"new-notes","subscriptionType":"query","zoneID":{"zoneName":"_zoneWide","zoneType":"ZONE_WIDE"},"zoneWide":true,"query":{"recordType":"Note","filterBy":[]},"firesOn":["create"],"firesOnce":false}`
	ckSubWebList         = `{"subscriptions":[` + ckSubWebSubscription + `]}`
	ckSubWebMissing      = `{"subscriptions":[{"subscriptionID":"new-notes","reason":"subscription not found","serverErrorCode":"NOT_FOUND"}]}`
	ckSubWebDeleted      = `{"subscriptions":[{"subscriptionID":"new-notes","deleted":true}]}`
	ckSubWebNoType       = `{"uuid":"2117f79b","serverErrorCode":"NOT_FOUND","reason":"ObjectNotFoundException: could not find record_type with name 'Nope'"}`
	ckSubWebBadKey       = `{"uuid":"9f1c","serverErrorCode":"AUTHENTICATION_FAILED","reason":"Authentication failed"}`
	ckSubUserView        = `{"subscription":{"type":"query","firesOn":["CREATE"],"firesOnce":false,"query":{"filters":[],"recordType":"Note"},"subscriptionId":"new-notes","zone":{"canonicalName":"_zoneWide","zoneName":"_zoneWide"}}}`
	ckSubUserMissing     = `{"code":404,"message":"not-found","reason":"subscription not found","requestUuid":"185d126a"}`
)

const ckSubWebPrefix = "/database/1/iCloud.com.example.app/development/public/subscriptions/"

type ckSubRequest struct {
	method, host, path, body string
}

// ckSubServer records requests and answers each from responses by
// "METHOD path", in order when a key repeats.
func ckSubServer(t *testing.T, key *ecdsa.PrivateKey, responses map[string][]*http.Response) (http.RoundTripper, *[]ckSubRequest) {
	t.Helper()
	var got []ckSubRequest
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := ""
		if req.Body != nil {
			data, _ := io.ReadAll(req.Body)
			body = string(data)
		}
		got = append(got, ckSubRequest{req.Method, req.URL.Host, req.URL.EscapedPath(), body})
		if req.URL.Host == "api.apple-cloudkit.com" {
			verifyCloudKitSignature(t, key, req, body)
		} else if token := req.Header.Get("X-Apple-CloudKit-User-Token"); token != "ck-user-secret" {
			t.Fatalf("user token header = %q", token)
		}
		k := req.Method + " " + req.URL.EscapedPath()
		queue := responses[k]
		if len(queue) == 0 {
			t.Fatalf("unexpected request %s", k)
		}
		responses[k] = queue[1:]
		return queue[0], nil
	}), &got
}

func verifyCloudKitSignature(t *testing.T, key *ecdsa.PrivateKey, req *http.Request, body string) {
	t.Helper()
	signature, err := base64.StdEncoding.DecodeString(req.Header.Get("X-Apple-CloudKit-Request-SignatureV1"))
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	bodyHash := sha256.Sum256([]byte(body))
	message := req.Header.Get("X-Apple-CloudKit-Request-ISO8601Date") + ":" + base64.StdEncoding.EncodeToString(bodyHash[:]) + ":" + req.URL.EscapedPath()
	digest := sha256.Sum256([]byte(message))
	if req.Header.Get("X-Apple-CloudKit-Request-KeyID") != "KEY123" || !ecdsa.VerifyASN1(&key.PublicKey, digest[:], signature) {
		t.Fatalf("%s %s is not signed with KEY123 over its date, body and path", req.Method, req.URL.Path)
	}
}

// ckSubEnv isolates CloudKit credentials and returns a server-to-server key
// written to disk, with ASC_CLOUDKIT_* pointing at it when withKey is set.
func ckSubEnv(t *testing.T, withKey bool) *ecdsa.PrivateKey {
	t.Helper()
	isolateCloudKitEnv(t)
	path := filepath.Join(t.TempDir(), "s2s.pem")
	writeECDSAPEM(t, path)
	key, err := auth.LoadPrivateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASC_CLOUDKIT_KEY_ID", "")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_PATH", "")
	if withKey {
		t.Setenv("ASC_CLOUDKIT_KEY_ID", "KEY123")
		t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_PATH", path)
	}
	t.Setenv("CLOUDKIT_USER_TOKEN", "ck-user-secret")
	return key
}

func TestCloudKitSubscriptionsRequestWiring(t *testing.T) {
	ok := func(body string) *http.Response { return cloudKitJSONResponse(http.StatusOK, body) }
	userBase := "/v1/database/containers/iCloud.com.example.app/environments/DEVELOPMENT/databases/"
	scope := []string{"--container", "iCloud.com.example.app", "--environment", "development", "--output", "json"}
	for _, tc := range []struct {
		name       string
		withKey    bool
		args       []string
		responses  map[string][]*http.Response
		want       []ckSubRequest
		wantStdout string
	}{
		{
			name:       "list with a server key is a signed GET",
			withKey:    true,
			args:       []string{"list"},
			responses:  map[string][]*http.Response{"GET " + ckSubWebPrefix + "list": {ok(ckSubWebList)}},
			want:       []ckSubRequest{{"GET", "api.apple-cloudkit.com", ckSubWebPrefix + "list", ""}},
			wantStdout: ckSubWebList,
		},
		{
			name:       "list of the private database uses the user token",
			withKey:    true,
			args:       []string{"list", "--database", "private"},
			responses:  map[string][]*http.Response{"GET " + userBase + "PRIVATE/subscriptions": {ok(`{"subscriptions":[]}`)}},
			want:       []ckSubRequest{{"GET", "api.icloud.apple.com", userBase + "PRIVATE/subscriptions", ""}},
			wantStdout: `{"subscriptions":[]}`,
		},
		{
			name:       "view with a user token",
			args:       []string{"view", "--id", "new-notes"},
			responses:  map[string][]*http.Response{"GET " + userBase + "PUBLIC/subscriptions/new-notes": {ok(ckSubUserView)}},
			want:       []ckSubRequest{{"GET", "api.icloud.apple.com", userBase + "PUBLIC/subscriptions/new-notes", ""}},
			wantStdout: ckSubUserView,
		},
		{
			name:    "create checks the ID is free, then creates",
			withKey: true,
			args:    []string{"create", "--type", "Note", "--filter", "priority > 0", "--fires-on", "update,create", "--alert-body", "New note", "--content-available", "--id", "new-notes"},
			responses: map[string][]*http.Response{
				"POST " + ckSubWebPrefix + "lookup": {ok(ckSubWebMissing)},
				"POST " + ckSubWebPrefix + "modify": {ok(`{"subscriptions":[` + ckSubWebSubscription + `]}`)},
			},
			want: []ckSubRequest{
				{"POST", "api.apple-cloudkit.com", ckSubWebPrefix + "lookup", `{"subscriptions":[{"subscriptionID":"new-notes"}]}`},
				{"POST", "api.apple-cloudkit.com", ckSubWebPrefix + "modify", `{"operations":[{"operationType":"create","subscription":{"firesOn":["create","update"],"firesOnce":false,"notificationInfo":{"alertBody":"New note","shouldSendContentAvailable":true},"query":{"filterBy":[{"fieldName":"priority","comparator":"GREATER_THAN","fieldValue":{"value":0}}],"recordType":"Note"},"subscriptionID":"new-notes","subscriptionType":"query"}}]}`},
			},
			wantStdout: `{"backend":"webServices","container":"iCloud.com.example.app","environment":"development","database":"public","subscriptionId":"new-notes","dryRun":false,"subscription":` + ckSubWebSubscription + `}`,
		},
		{
			name:    "delete with a server key looks up, then deletes",
			withKey: true,
			args:    []string{"delete", "--id", "new-notes", "--confirm"},
			responses: map[string][]*http.Response{
				"POST " + ckSubWebPrefix + "lookup": {ok(ckSubWebList)},
				"POST " + ckSubWebPrefix + "modify": {ok(ckSubWebDeleted)},
			},
			want: []ckSubRequest{
				{"POST", "api.apple-cloudkit.com", ckSubWebPrefix + "lookup", `{"subscriptions":[{"subscriptionID":"new-notes"}]}`},
				{"POST", "api.apple-cloudkit.com", ckSubWebPrefix + "modify", `{"operations":[{"operationType":"delete","subscription":{"subscriptionID":"new-notes"}}]}`},
			},
			wantStdout: `{"backend":"webServices","container":"iCloud.com.example.app","environment":"development","database":"public","subscriptionId":"new-notes","dryRun":false,"deleted":true}`,
		},
		{
			name: "delete with a user token views, then deletes",
			args: []string{"delete", "--id", "new-notes", "--database", "shared", "--confirm"},
			responses: map[string][]*http.Response{
				"GET " + userBase + "SHARED/subscriptions/new-notes":    {ok(ckSubUserView)},
				"DELETE " + userBase + "SHARED/subscriptions/new-notes": {{StatusCode: http.StatusNoContent, Body: http.NoBody}},
			},
			want: []ckSubRequest{
				{"GET", "api.icloud.apple.com", userBase + "SHARED/subscriptions/new-notes", ""},
				{"DELETE", "api.icloud.apple.com", userBase + "SHARED/subscriptions/new-notes", ""},
			},
			wantStdout: `{"backend":"userToken","container":"iCloud.com.example.app","environment":"development","database":"shared","subscriptionId":"new-notes","dryRun":false,"deleted":true}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := ckSubEnv(t, tc.withKey)
			transport, got := ckSubServer(t, key, tc.responses)
			args := append([]string{"cloudkit", "subscriptions"}, tc.args...)
			stdout, stderr, code := runCloudKit(t, transport, "", append(args, scope...)...)
			if code != rootcmd.ExitSuccess {
				t.Fatalf("exit code = %d, stderr = %q", code, stderr)
			}
			if !slices.Equal(*got, tc.want) {
				t.Fatalf("requests = %q\nwant %q", *got, tc.want)
			}
			if strings.TrimSpace(stdout) != tc.wantStdout {
				t.Fatalf("stdout = %s\nwant %s", stdout, tc.wantStdout)
			}
		})
	}
}

func TestCloudKitSubscriptionsErrors(t *testing.T) {
	ok := func(body string) *http.Response { return cloudKitJSONResponse(http.StatusOK, body) }
	scope := []string{"--container", "iCloud.com.example.app", "--environment", "development"}
	for _, tc := range []struct {
		name       string
		withKey    bool
		args       []string
		responses  map[string][]*http.Response
		wantCode   int
		wantStderr string
		wantSent   int
	}{
		{
			name:       "create refuses an existing ID that CloudKit would replace",
			withKey:    true,
			args:       []string{"create", "--type", "Note", "--fires-on", "create", "--id", "new-notes"},
			responses:  map[string][]*http.Response{"POST " + ckSubWebPrefix + "lookup": {ok(ckSubWebList)}},
			wantCode:   rootcmd.ExitConflict,
			wantStderr: `subscription "new-notes" already exists and CloudKit would replace it`,
			wantSent:   1,
		},
		{
			name:       "delete of a missing ID exits 4 without deleting",
			withKey:    true,
			args:       []string{"delete", "--id", "new-notes", "--confirm"},
			responses:  map[string][]*http.Response{"POST " + ckSubWebPrefix + "lookup": {ok(ckSubWebMissing)}},
			wantCode:   rootcmd.ExitNotFound,
			wantStderr: "Hint: List subscription IDs with `asc cloudkit subscriptions list --container iCloud.com.example.app --environment development --database public`.",
			wantSent:   1,
		},
		{
			name:       "user-token view of a missing ID exits 4",
			args:       []string{"view", "--id", "new-notes"},
			responses:  map[string][]*http.Response{"GET /v1/database/containers/iCloud.com.example.app/environments/DEVELOPMENT/databases/PUBLIC/subscriptions/new-notes": {cloudKitJSONResponse(http.StatusNotFound, ckSubUserMissing)}},
			wantCode:   rootcmd.ExitNotFound,
			wantStderr: "Hint: List subscription IDs with",
			wantSent:   1,
		},
		{
			name:    "a filter Apple rejects exits 10 like other HTTP 400s",
			withKey: true,
			args:    []string{"create", "--type", "Note", "--fires-on", "create", "--id", "new-notes", "--filter", "title BEGINS_WITH abcdef"},
			responses: map[string][]*http.Response{
				"POST " + ckSubWebPrefix + "lookup": {ok(ckSubWebMissing)},
				"POST " + ckSubWebPrefix + "modify": {ok(`{"subscriptions":[{"subscriptionID":"new-notes","reason":"filters using BEGINS_WITH must use values less than 5 characters","serverErrorCode":"BAD_REQUEST"}]}`)},
			},
			wantCode:   rootcmd.ExitHTTPBadRequest,
			wantStderr: "BAD_REQUEST: filters using BEGINS_WITH must use values less than 5 characters",
			wantSent:   2,
		},
		{
			name:       "an unknown record type names --type",
			withKey:    true,
			args:       []string{"create", "--type", "Nope", "--fires-on", "create"},
			responses:  map[string][]*http.Response{"POST " + ckSubWebPrefix + "modify": {cloudKitJSONResponse(http.StatusNotFound, ckSubWebNoType)}},
			wantCode:   rootcmd.ExitNotFound,
			wantStderr: "Hint: Check that the record type exists in this environment's schema",
			wantSent:   1,
		},
		{
			name:       "a rejected server key names the key flags",
			withKey:    true,
			args:       []string{"list"},
			responses:  map[string][]*http.Response{"GET " + ckSubWebPrefix + "list": {cloudKitJSONResponse(http.StatusUnauthorized, ckSubWebBadKey)}},
			wantCode:   rootcmd.ExitAuth,
			wantStderr: "Hint: Check the server-to-server key: --key-id (or ASC_CLOUDKIT_KEY_ID)",
			wantSent:   1,
		},
		{
			name:       "create without a server key",
			args:       []string{"create", "--type", "Note", "--fires-on", "create"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: creating a subscription needs a server-to-server key",
		},
		{
			name:       "create with the user token",
			withKey:    true,
			args:       []string{"create", "--type", "Note", "--fires-on", "create", "--auth", "user"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: --auth user: the CloudKit user token cannot create subscriptions",
		},
		{
			name:       "create in the private database",
			withKey:    true,
			args:       []string{"create", "--type", "Note", "--fires-on", "create", "--database", "private"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: --database private: asc's supported credentials can't create subscriptions in the private or shared database",
		},
		{
			name:       "delete without --confirm checks the subscription and stops",
			withKey:    true,
			args:       []string{"delete", "--id", "new-notes"},
			responses:  map[string][]*http.Response{"POST " + ckSubWebPrefix + "lookup": {cloudKitJSONResponse(http.StatusOK, ckSubWebList)}},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: --confirm is required to delete the subscription",
			wantSent:   1,
		},
		{
			name:       "create in production without --confirm prints the subscription and stops",
			withKey:    true,
			args:       []string{"create", "--type", "Note", "--fires-on", "create", "--environment", "production"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: --confirm is required to create a subscription in production",
		},
		{
			name:       "server key flags on the private database",
			args:       []string{"list", "--database", "private", "--key-id", "KEY123"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: --key-id and --private-key reach only the public database",
		},
		{
			name:       "unknown --fires-on event",
			withKey:    true,
			args:       []string{"create", "--type", "Note", "--fires-on", "create,save"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: `Error: --fires-on: "save" is not create, update or delete`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := ckSubEnv(t, tc.withKey)
			if tc.responses == nil {
				tc.responses = map[string][]*http.Response{}
			}
			transport, got := ckSubServer(t, key, tc.responses)
			args := append(append([]string{"cloudkit", "subscriptions"}, tc.args[0]), scope...)
			_, stderr, code := runCloudKit(t, transport, "", append(args, tc.args[1:]...)...)
			if code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d; stderr = %q", code, tc.wantCode, stderr)
			}
			if !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, tc.wantStderr)
			}
			if len(*got) != tc.wantSent {
				t.Fatalf("sent %d requests, want %d: %q", len(*got), tc.wantSent, *got)
			}
		})
	}
}
