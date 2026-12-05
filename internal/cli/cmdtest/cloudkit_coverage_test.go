package cmdtest

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// Key bodies follow CKDBSecretsResponse and CKDBSecretResponse of Apple's
// cktool (ACPAPIKit) for GET and POST .../environments/{E}/secrets.
const (
	consoleSecretsPath = consoleContainerPath + "/environments/DEVELOPMENT/secrets"
	consoleSecretsBody = `{"secrets":[{"secretId":"key-1","type":"publicKey","name":"CI","value":"MFkw","active":true},{"secretId":"token-1","type":"apiToken","name":"Web","value":"t","active":true}]}`
)

func keysArgs(args ...string) []string {
	args = append([]string{"cloudkit", "keys"}, args...)
	return append(args, "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--environment", "development", "--output", "json")
}

func publicKeyValue(t *testing.T, pub *ecdsa.PublicKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

func TestCloudKitKeysRequestShape(t *testing.T) {
	pub := setupCloudKitServerKey(t)
	seedConsoleSession(t)
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pubPath := filepath.Join(t.TempDir(), "public.pem")
	if err := os.WriteFile(pubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	created := `{"secret":{"secretId":"key-2","type":"publicKey","name":"CI","value":"MFkw","active":true}}`
	for _, tc := range []struct {
		name         string
		args         []string
		wantRequests []string
		wantBody     string
		wantStdout   string
	}{
		{
			name:         "list prints Apple's body",
			args:         keysArgs("list"),
			wantRequests: []string{"GET " + consoleSecretsPath},
			wantStdout:   consoleSecretsBody,
		},
		{
			name:         "create registers the public key",
			args:         keysArgs("create", "--name", "CI", "--public-key", pubPath),
			wantRequests: []string{"POST " + consoleSecretsPath},
			wantBody:     `{"name":"CI","type":"publicKey","value":"` + publicKeyValue(t, pub) + `"}`,
			wantStdout:   `{"container":"iCloud.com.example.app","environment":"development","keyId":"key-2","name":"CI"}`,
		},
		{
			name:         "revoke looks the key up and deletes it",
			args:         keysArgs("revoke", "--key-id", "key-1", "--confirm"),
			wantRequests: []string{"GET " + consoleSecretsPath, "DELETE " + consoleSecretsPath + "/key-1"},
			wantStdout:   `{"container":"iCloud.com.example.app","environment":"development","keyId":"key-1","name":"CI","dryRun":false,"revoked":true}`,
		},
		{
			name:         "revoke dry run only looks",
			args:         keysArgs("revoke", "--key-id", "key-1", "--dry-run"),
			wantRequests: []string{"GET " + consoleSecretsPath},
			wantStdout:   `{"container":"iCloud.com.example.app","environment":"development","keyId":"key-1","name":"CI","dryRun":true,"revoked":false}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport, got := consoleFake(t, map[string][]string{
				"GET " + consoleSecretsPath:               {consoleSecretsBody},
				"POST " + consoleSecretsPath:              {created},
				"DELETE " + consoleSecretsPath + "/key-1": {""},
			}, nil)
			stdout, stderr, code := runCloudKit(t, transport, "", tc.args...)
			if code != rootcmd.ExitSuccess {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			if lines := requestLines(*got); !slices.Equal(lines, tc.wantRequests) {
				t.Fatalf("requests = %q, want %q", lines, tc.wantRequests)
			}
			if tc.wantBody != "" && (*got)[0].body != tc.wantBody {
				t.Fatalf("body = %s, want %s", (*got)[0].body, tc.wantBody)
			}
			if strings.TrimSpace(stdout) != tc.wantStdout {
				t.Fatalf("stdout = %s, want %s", stdout, tc.wantStdout)
			}
		})
	}
}

func TestCloudKitKeysCreateGeneratesThePrivateKey(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	out := filepath.Join(t.TempDir(), "ci-key.pem")
	transport, got := consoleFake(t, map[string][]string{
		"POST " + consoleSecretsPath: {`{"secret":{"secretId":"key-2","type":"publicKey","name":"CI","value":"MFkw","active":true}}`},
	}, nil)
	_, stderr, code := runCloudKit(t, transport, "", keysArgs("create", "--name", "CI", "--out", out)...)
	if code != rootcmd.ExitSuccess || len(*got) != 1 {
		t.Fatalf("exit %d, requests %q, stderr %q", code, requestLines(*got), stderr)
	}
	info, err := os.Stat(out)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private key file = %v (err %v), want mode 0600", info, err)
	}
	data, _ := os.ReadFile(out)
	block, _ := pem.Decode(data)
	if block == nil {
		t.Fatalf("private key file holds no PEM")
	}
	key, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte((*got)[0].body), &body); err != nil || body.Value != publicKeyValue(t, &key.PublicKey) {
		t.Fatalf("sent value does not match the written private key: %s", (*got)[0].body)
	}

	_, stderr, code = runCloudKit(t, transport, "", keysArgs("create", "--name", "CI", "--out", out)...)
	if code != rootcmd.ExitUsage || !strings.Contains(stderr, "already exists; pass --overwrite") || len(*got) != 1 {
		t.Fatalf("second create: exit %d, requests %d, stderr %q, want a usage error before any request", code, len(*got), stderr)
	}
}

func TestCloudKitKeysErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		status     int
		wantCode   int
		wantStderr string
		wantNoFile bool
	}{
		{name: "create needs a key source", args: keysArgs("create", "--name", "CI"), wantCode: rootcmd.ExitUsage, wantStderr: "--public-key or --out is required"},
		{name: "revoke needs confirm", args: keysArgs("revoke", "--key-id", "key-1"), wantCode: rootcmd.ExitUsage, wantStderr: "--confirm"},
		{name: "revoke refuses an unknown key", args: keysArgs("revoke", "--key-id", "nope", "--confirm"), wantCode: rootcmd.ExitUsage, wantStderr: "no server-to-server key nope"},
		{name: "a rejected create removes the generated key", args: keysArgs("create", "--name", "CI", "--out", "KEYFILE"), status: http.StatusBadRequest, wantCode: rootcmd.ExitHTTPBadRequest, wantStderr: "bad-request", wantNoFile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			keyFile := filepath.Join(t.TempDir(), "key.pem")
			for i, a := range tc.args {
				if a == "KEYFILE" {
					tc.args[i] = keyFile
				}
			}
			status := map[string]int{}
			if tc.status != 0 {
				status["POST "+consoleSecretsPath] = tc.status
			}
			transport, got := consoleFake(t, map[string][]string{
				"GET " + consoleSecretsPath:  {consoleSecretsBody},
				"POST " + consoleSecretsPath: {`{"code":400,"message":"bad-request","reason":"invalid key"}`},
			}, status)
			_, stderr, code := runCloudKit(t, transport, "", tc.args...)
			if code != tc.wantCode || !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("exit %d, stderr %q, want %d and %q", code, stderr, tc.wantCode, tc.wantStderr)
			}
			for _, line := range requestLines(*got) {
				if strings.HasPrefix(line, "DELETE") {
					t.Fatalf("sent %s", line)
				}
			}
			if _, err := os.Stat(keyFile); tc.wantNoFile && !os.IsNotExist(err) {
				t.Fatalf("generated key file left behind (stat err %v)", err)
			}
		})
	}
}

func TestCloudKitZonesChangesFollowsTheChangeToken(t *testing.T) {
	setupCloudKitUserToken(t)
	fake := &ckUserFake{respond: func(c ckCall, n int) (int, string) {
		if c.method != http.MethodPost || c.path != ckUserDBPath+"PRIVATE/changes" {
			t.Errorf("request %s %s, want POST %sPRIVATE/changes", c.method, c.path, ckUserDBPath)
		}
		if n == 0 {
			if c.body != `{"resultsLimit":1}` {
				t.Errorf("first page body = %s, want no change token", c.body)
			}
			return http.StatusOK, `{"changeToken":"T1","moreComing":true,"zones":[{"type":"deleted","zoneName":"Old"}]}`
		}
		if c.body != `{"changeToken":"T1","resultsLimit":1}` {
			t.Errorf("second page body = %s, want change token T1", c.body)
		}
		return http.StatusOK, `{"changeToken":"T2","moreComing":false,"zones":[{"type":"existing","zoneName":"Notes","zone":{"atomic":false,"canonicalName":"_Notes:_owner:REGULAR_CUSTOM_ZONE","isDefaultZone":false,"ownerRecordName":"_owner","zoneName":"Notes","zoneType":"REGULAR_CUSTOM_ZONE"}}]}`
	}}
	stdout, stderr, code := runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "zones", "changes", "--limit", "1", "--paginate")...)
	if code != rootcmd.ExitSuccess || len(fake.calls) != 2 {
		t.Fatalf("exit %d, calls %+v, stderr %q", code, fake.calls, stderr)
	}
	var got struct {
		ChangeToken string `json:"changeToken"`
		Zones       []struct {
			Type     string `json:"type"`
			ZoneName string `json:"zoneName"`
		} `json:"zones"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("unmarshal %q: %v", stdout, err)
	}
	if got.ChangeToken != "T2" || len(got.Zones) != 2 || got.Zones[0].ZoneName != "Old" || got.Zones[1].Type != "existing" {
		t.Fatalf("output = %+v, want both pages and the last token T2", got)
	}

	_, stderr, code = runCloudKitRecords(t, fake, ckDevArgs("cloudkit", "zones", "changes", "--database", "public")...)
	if code != rootcmd.ExitUsage || !strings.Contains(stderr, "--database must be private or shared") {
		t.Fatalf("public database: exit %d, stderr %q", code, stderr)
	}
}

func TestCloudKitAuthStatusReportsKeyAndConsoleSession(t *testing.T) {
	setupCloudKitServerKey(t)
	t.Setenv("CLOUDKIT_USER_TOKEN", "ck-user-secret")
	seedConsoleSession(t)
	t.Setenv("ASC_WEB_APPLE_ID", consoleTestAppleID)
	fake := &ckUserFake{respond: func(c ckCall, _ int) (int, string) {
		switch c.method + " " + c.path {
		case "GET api.apple-cloudkit.com/database/1/iCloud.com.example.app/development/public/users/caller":
			if c.header.Get("X-Apple-CloudKit-Request-KeyID") != "ck-key-1" || c.header.Get("X-Apple-CloudKit-Request-SignatureV1") == "" {
				t.Errorf("users/caller was not signed with the key")
			}
			return http.StatusOK, `{"userRecordName":"_key_owner"}`
		case "GET " + ckUserDBPath + "PRIVATE/zones":
			return http.StatusOK, ckUserZonesBody
		case "GET /users/current/teams":
			return http.StatusOK, cloudKitOneTeamBody
		case "GET " + consoleContainerPath + "/environments/DEVELOPMENT/settings":
			return http.StatusUnauthorized, consoleUnauthenticated
		}
		t.Errorf("unexpected request %s %s", c.method, c.path)
		return http.StatusNotFound, `{}`
	}}
	stdout, stderr, code := runCloudKitRecords(t, fake, "cloudkit", "auth", "status", "--container", "iCloud.com.example.app", "--output", "json")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if strings.Contains(stdout, "ck-user-secret") || strings.Contains(stdout, consoleTestCookie) {
		t.Fatalf("status printed a secret: %s", stdout)
	}
	var out struct {
		Credentials []struct {
			Type           string   `json:"type"`
			Accepted       *bool    `json:"accepted"`
			UserRecordName string   `json:"userRecordName"`
			AppleID        string   `json:"appleId"`
			Teams          []string `json:"teams"`
			Error          string   `json:"error"`
		} `json:"credentials"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil || len(out.Credentials) != 4 {
		t.Fatalf("status = %s (err %v), want four credentials", stdout, err)
	}
	user, key, session := out.Credentials[1], out.Credentials[2], out.Credentials[3]
	if user.UserRecordName != "_owner" || key.Type != "serverKey" || key.Accepted == nil || !*key.Accepted || key.UserRecordName != "_key_owner" {
		t.Fatalf("user = %+v, key = %+v, want both accepted with their user records", user, key)
	}
	if session.Type != "consoleSession" || session.AppleID != consoleTestAppleID || !slices.Equal(session.Teams, []string{"TEAM123"}) || session.Accepted == nil || *session.Accepted || !strings.Contains(session.Error, "console status") {
		t.Fatalf("session = %+v, want the account's teams and a rejected container read", session)
	}
}
