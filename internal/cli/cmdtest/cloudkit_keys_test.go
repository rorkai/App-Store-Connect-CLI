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
	"runtime"
	"slices"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// Key bodies follow CloudKit Console's GET .../environments/{E}/secrets
// response, captured for a test container, and CKDBSecretResponse of Apple's
// cktool (ACPAPIKit) for POST.
const (
	consoleSecretsPath = consoleContainerPath + "/environments/DEVELOPMENT/secrets"
	consoleSecretValue = "c0ffee5ecret"
	consoleSecretsBody = `{"secrets":[{"secretId":"key-1","type":"PUBLIC_KEY","name":"CI","value":"MFkw","active":true},{"secretId":"tok-1","type":"API_TOKEN","name":"Web","value":"` + consoleSecretValue + `","active":true}]}`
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
	created := `{"secret":{"secretId":"key-2","type":"PUBLIC_KEY","name":"CI","value":"MFkw","active":true}}`
	for _, tc := range []struct {
		name         string
		args         []string
		wantRequests []string
		wantBody     string
		wantStdout   string
	}{
		{
			name:         "list prints only the keys",
			args:         keysArgs("list"),
			wantRequests: []string{"GET " + consoleSecretsPath},
			wantStdout:   `{"keys":[{"secretId":"key-1","type":"PUBLIC_KEY","name":"CI","active":true}]}`,
		},
		{
			name:         "create registers the public key",
			args:         keysArgs("create", "--name", "CI", "--public-key", pubPath),
			wantRequests: []string{"POST " + consoleSecretsPath},
			wantBody:     `{"name":"CI","type":"PUBLIC_KEY","value":"` + publicKeyValue(t, pub) + `"}`,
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

func TestCloudKitKeysListNeverPrintsSecretValues(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	for _, format := range []string{"json", "table", "markdown"} {
		transport, _ := consoleFake(t, map[string][]string{"GET " + consoleSecretsPath: {consoleSecretsBody}}, nil)
		args := keysArgs("list")
		args[len(args)-1] = format
		stdout, stderr, code := runCloudKit(t, transport, "", args...)
		if code != rootcmd.ExitSuccess || !strings.Contains(stdout, "key-1") || strings.Contains(stdout+stderr, consoleSecretValue) {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q, want key-1 without the token value", format, code, stdout, stderr)
		}
	}
}

func TestCloudKitKeysCreateGeneratesThePrivateKey(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	out := filepath.Join(t.TempDir(), "ci-key.pem")
	transport, got := consoleFake(t, map[string][]string{
		"POST " + consoleSecretsPath: {`{"secret":{"secretId":"key-2","type":"PUBLIC_KEY","name":"CI","value":"MFkw","active":true}}`},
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

// The --out file can be removed or replaced while CloudKit creates the key. The
// private key must still end up in a file, and another file must stay.
func TestCloudKitKeysCreateKeepsTheKeyWhenOutChanges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not remove a file that is still open")
	}
	for _, tc := range []struct {
		name     string
		replace  bool
		status   int
		wantCode int
	}{
		{name: "removed", status: http.StatusOK, wantCode: rootcmd.ExitSuccess},
		{name: "replaced", replace: true, status: http.StatusOK, wantCode: rootcmd.ExitError},
		{name: "replaced and refused", replace: true, status: http.StatusBadRequest, wantCode: rootcmd.ExitHTTPBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			dir := t.TempDir()
			out := filepath.Join(dir, "ci-key.pem")
			fake, _ := consoleFake(t, map[string][]string{
				"POST " + consoleSecretsPath: {`{"secret":{"secretId":"key-2","type":"PUBLIC_KEY","name":"CI","value":"MFkw","active":true}}`},
			}, map[string]int{"POST " + consoleSecretsPath: tc.status})
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodPost {
					if err := os.Rename(out, out+".moved"); err != nil {
						t.Error(err)
					}
					if tc.replace {
						if err := os.WriteFile(out, []byte("other"), 0o600); err != nil {
							t.Error(err)
						}
					}
				}
				return fake.RoundTrip(req)
			})
			swapConsoleDefaultTransport(t, transport)
			_, stderr, code := runCloudKit(t, transport, "", keysArgs("create", "--name", "CI", "--out", out)...)
			if code != tc.wantCode {
				t.Fatalf("exit %d, stderr %q, want %d", code, stderr, tc.wantCode)
			}
			if got, err := os.ReadFile(out); tc.replace && (err != nil || string(got) != "other") {
				t.Fatalf("other file = %q (%v), want it kept", got, err)
			}
			var keys []string
			entries, _ := os.ReadDir(dir)
			for _, entry := range entries {
				path := filepath.Join(dir, entry.Name())
				if data, _ := os.ReadFile(path); strings.Contains(string(data), "PRIVATE KEY") {
					keys = append(keys, path)
				}
			}
			switch {
			case tc.status != http.StatusOK:
				if len(keys) != 0 {
					t.Fatalf("kept private keys %v of a refused create", keys)
				}
			case len(keys) != 1:
				t.Fatalf("files with the private key = %v, want one", keys)
			case tc.replace && !strings.Contains(stderr, "the private key is saved at "+keys[0]):
				t.Fatalf("stderr %q does not name %s", stderr, keys[0])
			case !tc.replace && keys[0] != out:
				t.Fatalf("private key saved at %s, want %s", keys[0], out)
			}
		})
	}
}

func TestCloudKitKeysCreateRefusesUnwritableOutBeforeCreating(t *testing.T) {
	isolateCloudKitEnv(t)
	seedConsoleSession(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "ci-key.pem")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "symlink", args: []string{"--out", link, "--overwrite"}, want: "refusing to overwrite symlink"},
		{name: "directory", args: []string{"--out", dir, "--overwrite"}, want: "is a directory"},
		{name: "directory without --overwrite", args: []string{"--out", dir}, want: "is a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport, got := consoleFake(t, map[string][]string{
				"POST " + consoleSecretsPath: {`{"secret":{"secretId":"key-2","type":"PUBLIC_KEY","name":"CI","value":"MFkw","active":true}}`},
			}, nil)
			_, stderr, code := runCloudKit(t, transport, "", keysArgs(append([]string{"create", "--name", "CI"}, tc.args...)...)...)
			for _, req := range *got {
				if req.method == http.MethodPost {
					t.Fatalf("sent %q, want no POST", requestLines(*got))
				}
			}
			if code != rootcmd.ExitUsage || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit %d, stderr %q, want a usage error with %q", code, stderr, tc.want)
			}
		})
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
		wantFile   bool
	}{
		{name: "revoke needs confirm", args: keysArgs("revoke", "--key-id", "key-1"), wantCode: rootcmd.ExitUsage, wantStderr: "--confirm"},
		{name: "revoke refuses an unknown key", args: keysArgs("revoke", "--key-id", "nope", "--confirm"), wantCode: rootcmd.ExitNotFound, wantStderr: "no server-to-server key nope"},
		{name: "a rejected create removes the generated key", args: keysArgs("create", "--name", "CI", "--out", "KEYFILE"), status: http.StatusBadRequest, wantCode: rootcmd.ExitHTTPBadRequest, wantStderr: "bad-request", wantNoFile: true},
		{name: "a redirected create keeps the generated key", args: keysArgs("create", "--name", "CI", "--out", "KEYFILE"), status: http.StatusFound, wantCode: rootcmd.ExitError, wantStderr: "check with `asc cloudkit keys list`; the private key is saved at KEYFILE; revoke the key if you don't keep it", wantFile: true},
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
			tc.wantStderr = strings.ReplaceAll(tc.wantStderr, "KEYFILE", keyFile)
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
			posts := 0
			for _, line := range requestLines(*got) {
				if strings.HasPrefix(line, "DELETE") {
					t.Fatalf("sent %s", line)
				}
				if strings.HasPrefix(line, "POST") {
					posts++
				}
			}
			if posts > 1 {
				t.Fatalf("sent the create %d times", posts)
			}
			if _, err := os.Stat(keyFile); tc.wantNoFile && !os.IsNotExist(err) {
				t.Fatalf("generated key file left behind (stat err %v)", err)
			}
			if info, err := os.Stat(keyFile); tc.wantFile && (err != nil || info.Mode().Perm() != 0o600) {
				t.Fatalf("generated key file = %v (err %v), want mode 0600", info, err)
			}
		})
	}
}

func TestCloudKitSecretsCreateNeedsConfirmInProduction(t *testing.T) {
	pubDER, err := x509.MarshalPKIXPublicKey(setupCloudKitServerKey(t))
	if err != nil {
		t.Fatal(err)
	}
	seedConsoleSession(t)
	pubPath := filepath.Join(t.TempDir(), "public.pem")
	if err := os.WriteFile(pubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	prod := func(args []string) []string {
		out := slices.Clone(args)
		out[slices.Index(out, "development")] = "production"
		return out
	}
	prodSecrets := consoleContainerPath + "/environments/PRODUCTION/secrets"
	created := `{"secret":{"secretId":"key-2","type":"PUBLIC_KEY","name":"CI","value":"MFkw","active":true}}`
	for _, tc := range []struct {
		name       string
		args       []string
		post       string
		body       string
		wantCode   int
		wantPosts  int
		wantStderr string
		wantStdout string
	}{
		{name: "production token without confirm prints the plan", args: prod(tokensArgs("create", "--name", "Web")), post: prodSecrets, body: consoleTokenCreated, wantCode: rootcmd.ExitUsage, wantStderr: "--confirm is required to create a token in production", wantStdout: `{"container":"iCloud.com.example.app","environment":"production","name":"Web","allowedOrigins":[],"dryRun":true}`},
		{name: "production token dry run", args: prod(tokensArgs("create", "--name", "Web", "--allowed-origin", "https://example.com", "--dry-run")), post: prodSecrets, body: consoleTokenCreated, wantCode: rootcmd.ExitSuccess, wantStdout: `{"container":"iCloud.com.example.app","environment":"production","name":"Web","allowedOrigins":["https://example.com"],"dryRun":true}`},
		{name: "production token with confirm", args: prod(tokensArgs("create", "--name", "Web", "--confirm")), post: prodSecrets, body: consoleTokenCreated, wantCode: rootcmd.ExitSuccess, wantPosts: 1},
		{name: "development token needs no flag", args: tokensArgs("create", "--name", "Web"), post: consoleSecretsPath, body: consoleTokenCreated, wantCode: rootcmd.ExitSuccess, wantPosts: 1},
		{name: "production key without confirm prints the plan", args: prod(keysArgs("create", "--name", "CI", "--public-key", pubPath)), post: prodSecrets, body: created, wantCode: rootcmd.ExitUsage, wantStderr: "--confirm is required to create a key in production", wantStdout: `{"container":"iCloud.com.example.app","environment":"production","name":"CI","keySource":"public key ` + pubPath + `","dryRun":true}`},
		{name: "production key dry run", args: prod(keysArgs("create", "--name", "CI", "--out", "KEYFILE", "--dry-run")), post: prodSecrets, body: created, wantCode: rootcmd.ExitSuccess},
		{name: "production generated key without confirm", args: prod(keysArgs("create", "--name", "CI", "--out", "KEYFILE")), post: prodSecrets, body: created, wantCode: rootcmd.ExitUsage, wantStderr: "--confirm is required"},
		{name: "production key with confirm", args: prod(keysArgs("create", "--name", "CI", "--out", "KEYFILE", "--confirm")), post: prodSecrets, body: created, wantCode: rootcmd.ExitSuccess, wantPosts: 1},
		{name: "development key needs no flag", args: keysArgs("create", "--name", "CI", "--out", "KEYFILE"), post: consoleSecretsPath, body: created, wantCode: rootcmd.ExitSuccess, wantPosts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyFile := filepath.Join(t.TempDir(), "key.pem")
			args := slices.Clone(tc.args)
			for i, a := range args {
				if a == "KEYFILE" {
					args[i] = keyFile
				}
			}
			transport, got := consoleFake(t, map[string][]string{"POST " + tc.post: {tc.body}}, nil)
			stdout, stderr, code := runCloudKit(t, transport, "", args...)
			if code != tc.wantCode || !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("exit %d, stderr %q, want %d and %q", code, stderr, tc.wantCode, tc.wantStderr)
			}
			if len(*got) != tc.wantPosts {
				t.Fatalf("requests = %q, want %d POST", requestLines(*got), tc.wantPosts)
			}
			if tc.wantStdout != "" && strings.TrimSpace(stdout) != tc.wantStdout {
				t.Fatalf("stdout = %s, want %s", stdout, tc.wantStdout)
			}
			if _, err := os.Lstat(keyFile); (err == nil) != (tc.wantPosts == 1 && slices.Contains(tc.args, "KEYFILE")) {
				t.Fatalf("private key file exists = %v after %d POSTs", err == nil, tc.wantPosts)
			}
		})
	}
}
