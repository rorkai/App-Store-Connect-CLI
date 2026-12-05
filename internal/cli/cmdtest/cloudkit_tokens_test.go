package cmdtest

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// Token bodies follow CloudKit Console's GET and POST
// .../environments/{E}/secrets responses, captured for a test container.
const (
	consoleTokenValue   = "0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"
	consoleTokensBody   = `{"secrets":[{"active":true,"appDiscoverable":false,"createdBy":{"timestamp":"2026-12-05T18:41:48.184Z","userRecordName":"_owner"},"domainRestrictions":["https://example.com"],"name":"Web","secretId":"tok-1","type":"API_TOKEN","value":"` + consoleTokenValue + `"},{"active":true,"name":"CI","secretId":"key-1","type":"PUBLIC_KEY","value":"MFkw"}]}`
	consoleTokenCreated = `{"secret":{"active":true,"callbackUrl":"https://example.com/cb","createdBy":{"timestamp":"2026-12-05T18:41:48.184Z","userRecordName":"_owner"},"domainRestrictions":["https://example.com"],"name":"Web","secretId":"tok-2","type":"API_TOKEN","value":"` + consoleTokenValue + `"}}`
)

func tokensArgs(args ...string) []string {
	args = append([]string{"cloudkit", "tokens"}, args...)
	return append(args, "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--environment", "development", "--output", "json")
}

func TestCloudKitTokensRequestShape(t *testing.T) {
	for _, tc := range []struct {
		name         string
		args         []string
		wantRequests []string
		wantBody     string
		wantStdout   string
	}{
		{
			name:         "list shows tokens without their values",
			args:         tokensArgs("list"),
			wantRequests: []string{"GET " + consoleSecretsPath},
			wantStdout:   `{"tokens":[{"id":"tok-1","name":"Web","type":"API_TOKEN","active":true,"createdAt":"2026-12-05T18:41:48.184Z","allowedOrigins":["https://example.com"]}]}`,
		},
		{
			name:         "create sends the origins and callback and prints the value once",
			args:         tokensArgs("create", "--name", "Web", "--allowed-origin", "https://example.com", "--callback-url", "https://example.com/cb"),
			wantRequests: []string{"POST " + consoleSecretsPath},
			wantBody:     `{"type":"API_TOKEN","name":"Web","callbackUrl":"https://example.com/cb","domainRestrictions":["https://example.com"]}`,
			wantStdout:   `{"container":"iCloud.com.example.app","environment":"development","token":{"id":"tok-2","name":"Web","type":"API_TOKEN","active":true,"createdAt":"2026-12-05T18:41:48.184Z","callbackUrl":"https://example.com/cb","allowedOrigins":["https://example.com"]},"value":"` + consoleTokenValue + `"}`,
		},
		{
			name:         "revoke looks the token up and deletes it",
			args:         tokensArgs("revoke", "--token-id", "tok-1", "--confirm"),
			wantRequests: []string{"GET " + consoleSecretsPath, "DELETE " + consoleSecretsPath + "/tok-1"},
			wantStdout:   `{"container":"iCloud.com.example.app","environment":"development","tokenId":"tok-1","name":"Web","dryRun":false,"revoked":true}`,
		},
		{
			name:         "revoke dry run only looks",
			args:         tokensArgs("revoke", "--token-id", "tok-1", "--dry-run"),
			wantRequests: []string{"GET " + consoleSecretsPath},
			wantStdout:   `{"container":"iCloud.com.example.app","environment":"development","tokenId":"tok-1","name":"Web","dryRun":true,"revoked":false}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			transport, got := consoleFake(t, map[string][]string{
				"GET " + consoleSecretsPath:               {consoleTokensBody},
				"POST " + consoleSecretsPath:              {consoleTokenCreated},
				"DELETE " + consoleSecretsPath + "/tok-1": {""},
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
			if strings.Contains(stderr, consoleTokenValue) {
				t.Fatalf("stderr holds the token value")
			}
		})
	}
}

func TestCloudKitTokensErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		status     int
		wantCode   int
		wantStderr string
	}{
		{name: "a redirected create is not sent again", args: tokensArgs("create", "--name", "Web"), status: http.StatusFound, wantCode: rootcmd.ExitError, wantStderr: "did not confirm the token was created; check with `asc cloudkit tokens list`"},
		{name: "create refuses a relative origin", args: tokensArgs("create", "--name", "Web", "--allowed-origin", "example.com"), wantCode: rootcmd.ExitUsage, wantStderr: "not an absolute URL"},
		{name: "revoke without confirm prints the plan and fails", args: tokensArgs("revoke", "--token-id", "tok-1"), wantCode: rootcmd.ExitUsage, wantStderr: "--confirm is required to revoke the token"},
		{name: "revoke refuses an unknown token", args: tokensArgs("revoke", "--token-id", "nope", "--confirm"), wantCode: rootcmd.ExitNotFound, wantStderr: "no API token nope"},
		{name: "revoke refuses a server-to-server key id", args: tokensArgs("revoke", "--token-id", "key-1", "--confirm"), wantCode: rootcmd.ExitNotFound, wantStderr: "no API token key-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			seedConsoleSession(t)
			transport, got := consoleFake(t, map[string][]string{"GET " + consoleSecretsPath: {consoleTokensBody}, "POST " + consoleSecretsPath: {""}}, map[string]int{"POST " + consoleSecretsPath: tc.status})
			_, stderr, code := runCloudKit(t, transport, "", tc.args...)
			if code != tc.wantCode || !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("exit %d, stderr %q, want %d and %q", code, stderr, tc.wantCode, tc.wantStderr)
			}
			writes := 0
			for _, line := range requestLines(*got) {
				if !strings.HasPrefix(line, "GET ") {
					writes++
				}
			}
			if writes > 0 && tc.status == 0 || writes > 1 {
				t.Fatalf("sent %q", requestLines(*got))
			}
		})
	}
}
