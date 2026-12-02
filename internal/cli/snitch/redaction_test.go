package snitch

import (
	"strings"
	"testing"
	"unicode/utf8"
)

type redactionCase struct {
	name  string
	input string
	want  string
}

func assertRedactionCases(t *testing.T, cases []redactionCase) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, changed := redactSensitiveText(tt.input)
			if !changed {
				t.Fatalf("redactSensitiveText() did not report a change for %q", tt.input)
			}
			if got != tt.want {
				t.Fatalf("redactSensitiveText() = %q, want %q", got, tt.want)
			}
			gotAgain, changedAgain := redactSensitiveText(got)
			if changedAgain || gotAgain != got {
				t.Fatalf("redaction is not idempotent: second result %q, changed=%t", gotAgain, changedAgain)
			}
		})
	}
}

func assertRedactSensitiveTextUnchanged(t *testing.T, inputs ...string) {
	t.Helper()
	for _, input := range inputs {
		got, changed := redactSensitiveText(input)
		if changed || got != input {
			t.Errorf("redactSensitiveText(%q) = %q, changed=%t; want unchanged", input, got, changed)
		}
	}
}

func TestRedactSensitiveTextPatterns(t *testing.T) {
	assertRedactionCases(t, []redactionCase{
		{
			name:  "authorization header",
			input: "request failed with authorization=Basic dXNlcjpwYXNzd29yZA== after retry",
			want:  "request failed with Authorization: [REDACTED] after retry",
		},
		{
			name:  "parameterized authorization header",
			input: "Authorization: AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/20260819/region/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=abcdef0123456789",
			want:  "Authorization: [REDACTED]",
		},
		{
			name:  "digest authorization header",
			input: `Authorization: Digest username="user", nonce="nonce-value", response="credential-value"`,
			want:  "Authorization: [REDACTED]",
		},
		{
			name:  "signature authorization header with arbitrary first parameter",
			input: `Authorization: Signature keyId="my-key",algorithm="rsa-sha256",signature="credential-value"`,
			want:  "Authorization: [REDACTED]",
		},
		{
			name:  "arbitrary authorization token scheme",
			input: `Authorization: Negotiate dG9rZW4tc2VjcmV0`,
			want:  "Authorization: [REDACTED]",
		},
		{
			name:  "alphabetic arbitrary authorization token scheme",
			input: `Authorization: Negotiate opaqueSecretValue`,
			want:  "Authorization: [REDACTED]",
		},
		{
			name:  "folded authorization header",
			input: "Authorization: Bearer opaque-head\r\n opaque-tail\r\nstatus: failed",
			want:  "Authorization: [REDACTED]\r\nstatus: failed",
		},
		{
			name:  "folded cookie header",
			input: "< Cookie: dslang=US-EN;\r\n myacinfo=opaque-tail-secret\r\nstatus: failed",
			want:  "< Cookie: [REDACTED]\r\nstatus: failed",
		},
		{
			name:  "folded embedded session header",
			input: "request failed with scnt: opaque-head\r\n opaque-tail-secret\r\nstatus: failed",
			want:  "request failed with scnt: [REDACTED]\r\nstatus: failed",
		},
		{
			name:  "cookie request header",
			input: "Cookie: myacinfo=super-session-secret; dslang=US-EN",
			want:  "Cookie: [REDACTED]",
		},
		{
			name:  "CGI authorization environment variable",
			input: "HTTP_AUTHORIZATION=Bearer opaque-bearer-secret",
			want:  "HTTP_AUTHORIZATION=[REDACTED]",
		},
		{
			name:  "redirected CGI authorization environment variable",
			input: "REDIRECT_HTTP_AUTHORIZATION=Basic dXNlcjpwYXNz",
			want:  "REDIRECT_HTTP_AUTHORIZATION=[REDACTED]",
		},
		{
			name:  "CGI cookie environment variable",
			input: "HTTP_COOKIE=sessionid=opaque-session-secret; locale=en-US",
			want:  "HTTP_COOKIE=[REDACTED]",
		},
		{
			name:  "cookie header embedded in diagnostic line",
			input: "request failed with Cookie: myacinfo=opaque-session-secret after retry",
			want:  "request failed with Cookie: [REDACTED] after retry",
		},
		{
			name:  "continuation header embedded in diagnostic line",
			input: "request failed with scnt: opaque-continuation-secret after retry",
			want:  "request failed with scnt: [REDACTED] after retry",
		},
		{
			name:  "parenthesized continuation header embedded in diagnostic line",
			input: "request failed (scnt: opaque-continuation-secret) after retry",
			want:  "request failed (scnt: [REDACTED]) after retry",
		},
		{
			name:  "set cookie response header",
			input: "< Set-Cookie: myacinfo=super-response-secret; Path=/; Secure; HttpOnly",
			want:  "< Set-Cookie: [REDACTED]",
		},
		{
			name:  "two factor continuation header",
			input: "< scnt: opaque-lowercase-continuation",
			want:  "< scnt: [REDACTED]",
		},
		{
			name:  "account session continuation header",
			input: "< X-Apple-ID-Session-Id: opaque-lowercase-session",
			want:  "< X-Apple-ID-Session-Id: [REDACTED]",
		},
		{
			name:  "portal csrf header",
			input: "< csrf: opaque-lowercase-token-value",
			want:  "< csrf: [REDACTED]",
		},
		{
			name:  "portal csrf timestamp header",
			input: "< csrf_ts: opaque-lowercase-timestamp-value",
			want:  "< csrf_ts: [REDACTED]",
		},
		{
			name:  "structured portal csrf headers",
			input: `{"csrf":"opaque-lowercase-token-value","csrf_ts":"opaque-lowercase-timestamp-value","status":"failed"}`,
			want:  `{"csrf":"[REDACTED]","csrf_ts":"[REDACTED]","status":"failed"}`,
		},
		{
			name:  "password file credential row",
			input: `db.example.com:5432:app:alice:opaque-password`,
			want:  `db.example.com:5432:app:alice:[REDACTED]`,
		},
		{
			name:  "password file credential row with escapes",
			input: `db\:primary.example.com:5432:app:alice:opaque\:password\\tail`,
			want:  `db\:primary.example.com:5432:app:alice:[REDACTED]`,
		},
		{
			name:  "secret answer flag",
			input: `tool --secret-answer "opaque recovery answer" --verbose`,
			want:  `tool --secret-answer [REDACTED] --verbose`,
		},
		{
			name:  "secret answer equals flag",
			input: `tool --secret-answer=opaque-recovery-answer --verbose`,
			want:  `tool --secret-answer=[REDACTED] --verbose`,
		},
		{
			name:  "persisted session cookie values",
			input: `{"cookies":{"https://appstoreconnect.apple.com":[{"name":"myacinfo","value":"super-session-secret","path":"/"},{"name":"dqsid","value":"second-session-secret"}]},"version":1}`,
			want:  `{"cookies":{"https://appstoreconnect.apple.com":[{"name":"myacinfo","value":"[REDACTED]","path":"/"},{"name":"dqsid","value":"[REDACTED]"}]},"version":1}`,
		},
		{
			name:  "persisted session cookie value before name",
			input: `{"cookies":{"https://appstoreconnect.apple.com":[{"value":"super-session-secret","name":"myacinfo"}]},"version":1}`,
			want:  `{"cookies":{"https://appstoreconnect.apple.com":[{"value":"[REDACTED]","name":"myacinfo"}]},"version":1}`,
		},
		{
			name:  "escaped persisted session cookie value",
			input: `cache {\"cookies\":{\"https://appstoreconnect.apple.com\":[{\"name\":\"myacinfo\",\"value\":\"super-session-secret\",\"path\":\"/\"}]}}`,
			want:  `cache {\"cookies\":{\"https://appstoreconnect.apple.com\":[{\"name\":\"myacinfo\",\"value\":\"[REDACTED]\",\"path\":\"/\"}]}}`,
		},
		{
			name:  "browser cookie export array",
			input: `{"cookies":[{"name":"sessionid","value":"opaque-session-secret","domain":"example.test"}],"version":1}`,
			want:  `{"cookies":[{"name":"sessionid","value":"[REDACTED]","domain":"example.test"}],"version":1}`,
		},
		{
			name:  "escaped browser cookie export array",
			input: `cache {\"cookies\":[{\"name\":\"sessionid\",\"value\":\"opaque-session-secret\",\"domain\":\"example.test\"}]}`,
			want:  `cache {\"cookies\":[{\"name\":\"sessionid\",\"value\":\"[REDACTED]\",\"domain\":\"example.test\"}]}`,
		},
		{
			name:  "structured credential headers",
			input: `{"Authorization":"Basic c3VwZXJzZWNyZXQ=","Cookie":"myacinfo=super-session-secret","status":"failed"}`,
			want:  `{"Authorization":"[REDACTED]","Cookie":"[REDACTED]","status":"failed"}`,
		},
		{
			name:  "alphabetic API key authorization header",
			input: "Authorization: ApiKey opaqueSecretValue\nstatus: failed",
			want:  "Authorization: [REDACTED]\nstatus: failed",
		},
		{
			name:  "object valued structured credential",
			input: `{"token":{"type":"bearer","value":"opaque-lowercase-secret"},"status":"failed"}`,
			want:  `{"token":"[REDACTED]","status":"failed"}`,
		},
		{
			name:  "escaped object valued structured credential",
			input: `trace {\"token\":{\"type\":\"bearer\",\"value\":\"opaque-lowercase-secret\"},\"status\":\"failed\"}`,
			want:  `trace {\"token\":\"[REDACTED]\",\"status\":\"failed\"}`,
		},
		{
			name:  "truncated object valued structured credential",
			input: `{"token":{"type":"bearer","value":"opaque-lowercase-secret"`,
			want:  `{"token":"[REDACTED]"`,
		},
		{
			name:  "array-valued authorization header",
			input: `{"Authorization":["Bearer opaque-lowercase-secret"],"status":"failed"}`,
			want:  `{"Authorization":["[REDACTED]"],"status":"failed"}`,
		},
		{
			name:  "array-valued proxy authorization header",
			input: `{"Proxy-Authorization":["Basic dXNlcjpzdXBlcnNlY3JldA=="],"status":"failed"}`,
			want:  `{"Proxy-Authorization":["[REDACTED]"],"status":"failed"}`,
		},
		{
			name:  "escaped array-valued authorization header",
			input: `trace {\"Authorization\":[\"Bearer first-secret\",\"Basic second-secret\"],\"status\":\"failed\"}`,
			want:  `trace {\"Authorization\":[\"[REDACTED]\"],\"status\":\"failed\"}`,
		},
		{
			name:  "heterogeneous credential array",
			input: `{"password":["first-secret",{"value":"second-secret"}],"status":"failed"}`,
			want:  `{"password":["[REDACTED]"],"status":"failed"}`,
		},
		{
			name: "web auth service credentials",
			input: `X-Apple-Widget-Key: header-service-secret
{"authServiceKey":"auth-service-secret","serviceKey":"response-service-secret","status":"failed"}`,
			want: `X-Apple-Widget-Key: [REDACTED]
{"authServiceKey":"[REDACTED]","serviceKey":"[REDACTED]","status":"failed"}`,
		},
		{
			name:  "nested two factor request code",
			input: `{"securityCode":{"code":"123456"},"mode":"sms"}`,
			want:  `{"securityCode":{"code":"[REDACTED]"},"mode":"sms"}`,
		},
		{
			name:  "escaped nested two factor request code",
			input: `trace {\"securityCode\":{\"code\":\"654321\"},\"mode\":\"sms\"}`,
			want:  `trace {\"securityCode\":{\"code\":\"[REDACTED]\"},\"mode\":\"sms\"}`,
		},
		{
			name:  "unescaped structured credential headers",
			input: "{\"Authorization\":\"Basic c3VwZXJzZWNyZXQ=\",\"Cookie\":\"myacinfo=super-session-secret\",\"status\":\"failed\"}",
			want:  "{\"Authorization\":\"[REDACTED]\",\"Cookie\":\"[REDACTED]\",\"status\":\"failed\"}",
		},
		{
			name:  "escaped structured credential headers",
			input: `response {\"Authorization\":\"Basic c3VwZXJzZWNyZXQ=\",\"Set-Cookie\":\"myacinfo=super-session-secret\",\"status\":\"failed\"}`,
			want:  `response {\"Authorization\":\"[REDACTED]\",\"Set-Cookie\":\"[REDACTED]\",\"status\":\"failed\"}`,
		},
		{
			name:  "standalone bearer credential",
			input: "server returned Bearer eyJhbGciOiJFUzI1NiJ9.fake.signature",
			want:  "server returned Bearer [REDACTED]",
		},
		{
			name:  "standalone minimum-length bearer credential",
			input: "server returned Bearer abcd1234",
			want:  "server returned Bearer [REDACTED]",
		},
		{
			name:  "standalone Google API key",
			input: "Google request failed for AIza0123456789abcdefghijklmnopqrstuvwxy",
			want:  "Google request failed for [REDACTED]",
		},
		{
			name:  "standalone Google API key ending in hyphen",
			input: "Google request failed for AIzaAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA-",
			want:  "Google request failed for [REDACTED]",
		},
		{
			name:  "standalone SendGrid API key",
			input: "request failed with SG.abcdefghijklmnopqrstuv.ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopq",
			want:  "request failed with [REDACTED]",
		},
		{
			name:  "standalone notification webhook URL",
			input: "failed webhook https://hooks.slack.com/services/T012/B034/opaque-webhook-secret after retry",
			want:  "failed webhook https://hooks.slack.com/services/[REDACTED] after retry",
		},
		{
			name:  "standalone Discord webhook URL",
			input: "failed webhook https://discord.com/api/webhooks/123456789012345678/opaqueDiscordWebhookToken?wait=true after retry",
			want:  "failed webhook https://discord.com/api/webhooks/123456789012345678/[REDACTED]?wait=true after retry",
		},
		{
			name:  "legacy Discord webhook URL",
			input: "failed webhook https://discordapp.com/api/webhooks/123456789012345678/opaqueLegacyWebhookToken after retry",
			want:  "failed webhook https://discordapp.com/api/webhooks/123456789012345678/[REDACTED] after retry",
		},
		{
			name:  "versioned Discord webhook URL",
			input: "failed webhook https://canary.discord.com/api/v10/webhooks/123456789012345678/opaqueCanaryWebhookToken after retry",
			want:  "failed webhook https://canary.discord.com/api/v10/webhooks/123456789012345678/[REDACTED] after retry",
		},
		{
			name:  "signed URL credentials",
			input: "upload https://example.test/file?part=1&X-Amz-Credential=ACCESS%2F20260819&X-Amz-Signature=abcdef0123456789#result",
			want:  "upload https://example.test/file?part=1&X-Amz-Credential=[REDACTED]&X-Amz-Signature=[REDACTED]#result",
		},
		{
			name:  "client secret URL parameter",
			input: "callback https://example.test/path?client_secret=client-value&state=ready",
			want:  "callback https://example.test/path?client_secret=[REDACTED]&state=ready",
		},
		{
			name:  "refresh token URL parameter",
			input: "callback https://example.test/path?refresh_token=refresh-value&state=ready",
			want:  "callback https://example.test/path?refresh_token=[REDACTED]&state=ready",
		},
		{
			name:  "password URL parameter",
			input: "callback https://example.test/path?password=password-value&state=ready",
			want:  "callback https://example.test/path?password=[REDACTED]&state=ready",
		},
		{
			name:  "percent encoded password URL parameter name",
			input: "callback https://example.test/path?pass%77ord=password-value&state=ready",
			want:  "callback https://example.test/path?pass%77ord=[REDACTED]&state=ready",
		},
		{
			name:  "web auth query credentials",
			input: "authenticate https://example.test/auth?widgetKey=widget-secret&code=123456&scnt=continuation-secret&flow=login",
			want:  "authenticate https://example.test/auth?widgetKey=[REDACTED]&code=[REDACTED]&scnt=[REDACTED]&flow=login",
		},
		{
			name:  "OAuth callback code query credential",
			input: "callback https://example.test/oauth/callback?c%6fde=opaque-oauth-code&state=ready",
			want:  "callback https://example.test/oauth/callback?c%6fde=[REDACTED]&state=ready",
		},
		{
			name:  "private key URL parameter",
			input: "callback https://example.test/path?private_key=private-key-value&state=ready",
			want:  "callback https://example.test/path?private_key=[REDACTED]&state=ready",
		},
		{
			name:  "URL userinfo credentials",
			input: "fetch https://user:p%40ss%2Fword@example.test/private/path?part=1",
			want:  "fetch https://[REDACTED]@example.test/private/path?part=1",
		},
		{
			name:  "URL userinfo with encoded separator",
			input: "fetch sftp://user%3Ap%2540ss@example.test/private/path",
			want:  "fetch sftp://[REDACTED]@example.test/private/path",
		},
		{
			name:  "URL username-only credential",
			input: "fetch https://access-token@example.test/private/path",
			want:  "fetch https://[REDACTED]@example.test/private/path",
		},
		{
			name:  "scp style remote credentials",
			input: "asc signing sync --repo user:supersensitive@github.com:team/certs.git",
			want:  "asc signing sync --repo [REDACTED]@github.com:team/certs.git",
		},
		{
			name:  "private key block",
			input: "before\n-----BEGIN OPENSSH PRIVATE KEY-----\nkey-material\n-----END OPENSSH PRIVATE KEY-----\nafter",
			want:  "before\n[REDACTED PRIVATE KEY]\nafter",
		},
		{
			name:  "PGP private key block",
			input: "before\n-----BEGIN PGP PRIVATE KEY BLOCK-----\nkey-material\n-----END PGP PRIVATE KEY BLOCK-----\nafter",
			want:  "before\n[REDACTED PRIVATE KEY]\nafter",
		},
		{
			name:  "unterminated private key block",
			input: "before\n-----BEGIN PRIVATE KEY-----\ntruncated-key-material",
			want:  "before\n[REDACTED PRIVATE KEY]",
		},
		{
			name:  "passphrase assignment",
			input: `passphrase = "opaque private key credential"`,
			want:  "passphrase = [REDACTED]",
		},
		{
			name:  "passphrase flag",
			input: `asc signing sync --passphrase "opaque private key credential" --verbose`,
			want:  "asc signing sync --passphrase [REDACTED] --verbose",
		},
		{
			name:  "unquoted assignment before command separator",
			input: `PASSWORD=supersecret; echo next`,
			want:  `PASSWORD=[REDACTED]; echo next`,
		},
		{
			name:  "bare environment dump value with spaces",
			input: `PASSWORD=opaque secret tail`,
			want:  `PASSWORD=[REDACTED]`,
		},
		{
			name:  "uppercase session environment credential",
			input: `AUTOMATION_SESSION=opaque-session-value`,
			want:  `AUTOMATION_SESSION=[REDACTED]`,
		},
		{
			name:  "uppercase session environment credential with spaces",
			input: `AUTOMATION_SESSION=opaque session tail`,
			want:  `AUTOMATION_SESSION=[REDACTED]`,
		},
		{
			name:  "unquoted secret flag before conditional operator",
			input: `asc deploy --password supersecret && echo next`,
			want:  `asc deploy --password [REDACTED] && echo next`,
		},
		{
			name:  "inline structured credential scalar",
			input: "request failed with {password: opaque-secret, status: failed}",
			want:  "request failed with {password: [REDACTED], status: failed}",
		},
		{
			name:  "space-separated secret flag",
			input: `asc web sandbox create --email "user@example.test" --password "Passwordtest1" --territory "USA"`,
			want:  `asc web sandbox create --email "user@example.test" --password [REDACTED] --territory "USA"`,
		},
		{
			name:  "prefixed credential flags",
			input: `tool --database-password opaque-db-secret --github-token=opaque-token --password-file ./password.txt`,
			want:  `tool --database-password [REDACTED] --github-token=[REDACTED] --password-file ./password.txt`,
		},
		{
			name:  "fully quoted sensitive flag",
			input: `asc signing sync push "--password" opaque-secret`,
			want:  `asc signing sync push "--password" [REDACTED]`,
		},
		{
			name:  "quoted sensitive flag name fragment",
			input: `asc signing sync push --"password" opaque-secret`,
			want:  `asc signing sync push --"password" [REDACTED]`,
		},
		{
			name:  "single quoted sensitive flag equals form",
			input: `asc signing sync push '--password'=opaque-secret`,
			want:  `asc signing sync push '--password'=[REDACTED]`,
		},
		{
			name:  "adjacent quoted fragments in secret flag",
			input: `asc deploy --password 'super''secret' --verbose`,
			want:  `asc deploy --password [REDACTED] --verbose`,
		},
		{
			name:  "mixed adjacent fragments in secret assignment",
			input: `PASSWORD=pre'super'"secret"post asc builds list`,
			want:  `PASSWORD=[REDACTED] asc builds list`,
		},
		{
			name:  "notification webhook flag",
			input: `asc notify slack --webhook https://hooks.slack.com/services/T/B/super-secret --message ready`,
			want:  `asc notify slack --webhook [REDACTED] --message ready`,
		},
		{
			name:  "notification webhook environment assignment",
			input: `ASC_SLACK_WEBHOOK=https://hooks.slack.com/services/T/B/super-secret asc notify slack --message ready`,
			want:  `ASC_SLACK_WEBHOOK=[REDACTED] asc notify slack --message ready`,
		},
		{
			name:  "Fish exported credential assignment",
			input: `set -x ASC_SIGNING_SYNC_PASSWORD opaque-lowercase-secret; asc signing sync pull`,
			want:  `set -x ASC_SIGNING_SYNC_PASSWORD [REDACTED]; asc signing sync pull`,
		},
		{
			name:  "quoted custom secret header",
			input: `asc web xcode-cloud usage alert --webhook-header "X-API-Key: supersecret" --webhook https://example.test`,
			want:  `asc web xcode-cloud usage alert --webhook-header [REDACTED] --webhook [REDACTED]`,
		},
		{
			name:  "arbitrary custom webhook header",
			input: `asc web xcode-cloud usage alert --webhook-header "X-Service-Credential: opaque-lowercase-secret"`,
			want:  `asc web xcode-cloud usage alert --webhook-header [REDACTED]`,
		},
		{
			name:  "xcode cloud slack webhook flag",
			input: `asc web xcode-cloud usage alert --slack-webhook=https://hooks.slack.com/services/T/B/super-secret --threshold 90`,
			want:  `asc web xcode-cloud usage alert --slack-webhook=[REDACTED] --threshold 90`,
		},
		{
			name:  "direct two factor code flag",
			input: `asc web auth login --two-factor-code 123456 --apple-id user@example.test`,
			want:  `asc web auth login --two-factor-code [REDACTED] --apple-id user@example.test`,
		},
		{
			name:  "direct two factor code equals flag",
			input: `asc web auth login --two-factor-code=654321 --apple-id user@example.test`,
			want:  `asc web auth login --two-factor-code=[REDACTED] --apple-id user@example.test`,
		},
		{
			name:  "escaped quote in secret flag",
			input: `asc deploy --password "pa\"ssword" --verbose`,
			want:  `asc deploy --password [REDACTED] --verbose`,
		},
		{
			name:  "multiline double quoted secret flag",
			input: "asc deploy --password \"multiline-head\nmultiline tail secret\" --verbose",
			want:  "asc deploy --password [REDACTED] --verbose",
		},
		{
			name:  "multiline single quoted assignment",
			input: "PASSWORD='multiline-head\nmultiline-tail-secret' asc builds list",
			want:  "PASSWORD=[REDACTED] asc builds list",
		},
		{
			name:  "comma in unquoted secret flag",
			input: `asc web sandbox create --password Password1,remaining-secret --territory USA`,
			want:  `asc web sandbox create --password [REDACTED] --territory USA`,
		},
		{
			name:  "compound password flag",
			input: `asc review details-create --demo-account-password "app-specific-password" --notes ready`,
			want:  `asc review details-create --demo-account-password [REDACTED] --notes ready`,
		},
		{
			name:  "single dash password flag",
			input: `asc web sandbox create -password "Passwordtest1" -territory USA`,
			want:  `asc web sandbox create -password [REDACTED] -territory USA`,
		},
		{
			name:  "password value beginning with double dash",
			input: `asc web sandbox create --password --Passwordtest1 --territory USA`,
			want:  `asc web sandbox create --password [REDACTED] --territory USA`,
		},
		{
			name:  "boolean secret marker with sensitive named value",
			input: `asc web xcode-cloud env-vars set --name MY_SECRET --value s3cret --secret --apple-id 123456789`,
			want:  `asc web xcode-cloud env-vars set --name MY_SECRET --value [REDACTED] --secret --apple-id 123456789`,
		},
		{
			name:  "boolean secret marker before value",
			input: `asc web xcode-cloud env-vars set --name PRIVATE_CONFIG --secret --value s3cret --apple-id 123456789`,
			want:  `asc web xcode-cloud env-vars set --name PRIVATE_CONFIG --secret --value [REDACTED] --apple-id 123456789`,
		},
		{
			name:  "boolean secret marker after intervening flag",
			input: `asc web xcode-cloud env-vars set --value s3cret --name MY_SECRET --secret --apple-id 123456789`,
			want:  `asc web xcode-cloud env-vars set --value [REDACTED] --name MY_SECRET --secret --apple-id 123456789`,
		},
		{
			name:  "boolean secret marker before intervening flag",
			input: `asc web xcode-cloud env-vars set --secret --name MY_SECRET --value s3cret --apple-id 123456789`,
			want:  `asc web xcode-cloud env-vars set --secret --name MY_SECRET --value [REDACTED] --apple-id 123456789`,
		},
		{
			name:  "boolean secret marker redacts duplicate values",
			input: `asc web xcode-cloud env-vars set --value old-secret --value effective-secret --secret`,
			want:  `asc web xcode-cloud env-vars set --value [REDACTED] --value [REDACTED] --secret`,
		},
		{
			name: "boolean secret marker after continued value",
			input: `asc web xcode-cloud env-vars set --value continued-secret \
  --secret`,
			want: `asc web xcode-cloud env-vars set --value [REDACTED] \
  --secret`,
		},
		{
			name: "boolean secret marker before continued value",
			input: `asc web xcode-cloud env-vars set --secret \
  --value continued-secret`,
			want: `asc web xcode-cloud env-vars set --secret \
  --value [REDACTED]`,
		},
		{
			name: "boolean secret marker after continued command path",
			input: `asc web xcode-cloud env-vars \
  set --value continued-path-secret --secret`,
			want: `asc web xcode-cloud env-vars \
  set --value [REDACTED] --secret`,
		},
		{
			name:  "boolean secret marker after literal newline in quoted value",
			input: "asc web xcode-cloud env-vars set --value \"credential-head\ncredential-tail\" --secret",
			want:  "asc web xcode-cloud env-vars set --value [REDACTED] --secret",
		},
		{
			name:  "boolean secret marker with value equals form",
			input: `asc web xcode-cloud env-vars set --value=s3cret --secret`,
			want:  `asc web xcode-cloud env-vars set --value=[REDACTED] --secret`,
		},
		{
			name:  "boolean secret marker with explicit true value",
			input: `asc web xcode-cloud env-vars set --value s3cret --secret=true`,
			want:  `asc web xcode-cloud env-vars set --value [REDACTED] --secret=true`,
		},
		{
			name:  "boolean secret marker with explicit numeric true value",
			input: `asc web xcode-cloud env-vars set --secret=1 --value s3cret`,
			want:  `asc web xcode-cloud env-vars set --secret=1 --value [REDACTED]`,
		},
		{
			name:  "boolean secret marker before command separator",
			input: `asc web xcode-cloud env-vars set --value s3cret --secret; echo done`,
			want:  `asc web xcode-cloud env-vars set --value [REDACTED] --secret; echo done`,
		},
		{
			name:  "true secret marker before conditional operator",
			input: `asc web xcode-cloud env-vars set --value s3cret --secret=true&& echo done`,
			want:  `asc web xcode-cloud env-vars set --value [REDACTED] --secret=true&& echo done`,
		},
		{
			name:  "string valued webhook secret boolean literal",
			input: `asc webhooks create --url https://example.test/hook --secret=true`,
			want:  `asc webhooks create --url https://example.test/hook --secret=[REDACTED]`,
		},
		{
			name:  "boolean secret marker does not affect another line",
			input: "asc unrelated --value public\nasc webhooks create --secret webhook-secret",
			want:  "asc unrelated --value public\nasc webhooks create --secret [REDACTED]",
		},
		{
			name:  "unterminated quoted secret flag",
			input: "asc deploy --password \"super secret value",
			want:  "asc deploy --password [REDACTED]",
		},
		{
			name:  "unterminated multiline quoted assignment",
			input: "PASSWORD=\"opaque-head\nopaque-tail-secret",
			want:  "PASSWORD=[REDACTED]",
		},
		{
			name:  "ANSI-C quoted secret flag",
			input: `asc deploy --password $'super secret value' --verbose`,
			want:  `asc deploy --password [REDACTED] --verbose`,
		},
		{
			name:  "ANSI-C quoted assignment",
			input: `PASSWORD=$'super secret value' asc builds list`,
			want:  `PASSWORD=[REDACTED] asc builds list`,
		},
		{
			name:  "backslash escaped whitespace in secret flag",
			input: `asc deploy --password super\ secret --verbose`,
			want:  `asc deploy --password [REDACTED] --verbose`,
		},
		{
			name:  "backslash escaped whitespace in assignment",
			input: `PASSWORD=super\ secret asc builds list`,
			want:  `PASSWORD=[REDACTED] asc builds list`,
		},
		{
			name:  "backslash continued secret flag",
			input: "asc deploy --password super\\\nremainingcredential --verbose",
			want:  "asc deploy --password [REDACTED] --verbose",
		},
		{
			name:  "backslash continuation between secret flag and value",
			input: "asc deploy --password \\\n  opaque-secret --verbose",
			want:  "asc deploy --password \\\n  [REDACTED] --verbose",
		},
		{
			name:  "backslash continued assignment",
			input: "PASSWORD=super\\\nremainingcredential asc builds list",
			want:  "PASSWORD=[REDACTED] asc builds list",
		},
		{
			name:  "equals form secret flag",
			input: `asc deploy --demo-account-password=super-secret --verbose`,
			want:  `asc deploy --demo-account-password=[REDACTED] --verbose`,
		},
		{
			name:  "comma in unquoted assignment",
			input: `PASSWORD=Password1,remaining-secret asc builds list`,
			want:  `PASSWORD=[REDACTED] asc builds list`,
		},
		{
			name:  "prefixed environment assignment",
			input: `AWS_SECRET_ACCESS_KEY="cloud-secret" MY_CLIENT_SECRET='client-secret'`,
			want:  `AWS_SECRET_ACCESS_KEY=[REDACTED] MY_CLIENT_SECRET=[REDACTED]`,
		},
		{
			name:  "secret key environment assignments",
			input: `SECRET_KEY=framework-secret STRIPE_SECRET_KEY=payment-secret SECRET_KEY_BASE=rails-secret`,
			want:  `SECRET_KEY=[REDACTED] STRIPE_SECRET_KEY=[REDACTED] SECRET_KEY_BASE=[REDACTED]`,
		},
		{
			name:  "prefixed pass assignments and flags",
			input: "DB_PASS=database-credential\ntool --db-pass opaque-cli-credential",
			want:  "DB_PASS=[REDACTED]\ntool --db-pass [REDACTED]",
		},
		{
			name:  "secret key flag",
			input: `tool --secret-key opaque-cli-secret --status failed`,
			want:  `tool --secret-key [REDACTED] --status failed`,
		},
		{
			name:  "scoped base64 private key assignments",
			input: `ASC_STOREKIT_PRIVATE_KEY_B64=c3RvcmVraXQtcHJpdmF0ZS1rZXk= ASC_ADS_PRIVATE_KEY_B64=YWRzLXByaXZhdGUta2V5`,
			want:  `ASC_STOREKIT_PRIVATE_KEY_B64=[REDACTED] ASC_ADS_PRIVATE_KEY_B64=[REDACTED]`,
		},
		{
			name:  "sandbox secret answer preserves question",
			input: `{"secretQuestion":"Public question","secretAnswer":"recovery-answer-secret","status":"active"}`,
			want:  `{"secretQuestion":"Public question","secretAnswer":"[REDACTED]","status":"active"}`,
		},
		{
			name:  "JWT",
			input: "decoded eyJhbGciOiJFUzI1NiJ9.cGF5bG9hZA.c2lnbmF0dXJl failed",
			want:  "decoded [REDACTED] failed",
		},
		{
			name:  "known opaque token",
			input: "credential ghp_abcdefghijklmnopqrstuvwxyz123456",
			want:  "credential [REDACTED]",
		},
		{
			name:  "Slack bot token",
			input: "credential xoxb-123456789012-123456789012-abcdefghijklmnopqrstuvwx",
			want:  "credential [REDACTED]",
		},
		{
			name:  "Slack user token",
			input: "credential xoxp-123456789012-123456789012-abcdefghijklmnopqrstuvwx",
			want:  "credential [REDACTED]",
		},
		{
			name:  "Slack user token documented shape",
			input: "credential xoxp-abcdef-abcdef-abcdef-abcdef",
			want:  "credential [REDACTED]",
		},
		{
			name:  "Slack app token",
			input: "credential xapp-1-123456789012-123456789012-abcdefghijklmnopqrstuvwx",
			want:  "credential [REDACTED]",
		},
		{
			name:  "Slack app token documented shape",
			input: "credential xapp-1-A0123456789-example",
			want:  "credential [REDACTED]",
		},
		{
			name:  "npm access token",
			input: "credential npm_abcdefghijklmnopqrstuvwxyz0123456789",
			want:  "credential [REDACTED]",
		},
		{
			name:  "GitLab personal access token",
			input: "credential glpat-abcdefghijklmnopqrstuvwxyz",
			want:  "credential [REDACTED]",
		},
		{
			name:  "Stripe secret API key",
			input: "request failed for " + "sk_live_" + "51ABCDEFGHIJKLMNOPQRSTUVWXYZ",
			want:  "request failed for [REDACTED]",
		},
		{
			name:  "Stripe restricted test API key",
			input: "request failed for " + "rk_test_" + "51ABCDEFGHIJKLMNOPQRSTUVWXYZ",
			want:  "request failed for [REDACTED]",
		},
		{
			name: "boolean secret protection scoped to env-var set command",
			input: "asc web xcode-cloud env-vars set --value public-value --secret=false; " +
				"asc webhooks create --url https://example.test/hook --secret=true",
			want: "asc web xcode-cloud env-vars set --value public-value --secret=false; " +
				"asc webhooks create --url https://example.test/hook --secret=[REDACTED]",
		},
	})
}

func TestRedactSensitiveTextUnchangedGeneral(t *testing.T) {
	tests := []struct {
		name   string
		inputs []string
	}{
		{
			name: "PreservesBearerProse",
			inputs: []string{
				"Bearer authentication fails behind proxy",
				"Bearer OAuth2 authentication fails",
				"Bearer OAuth2.0 authentication fails",
				"Bearer OAuth2.1 authentication fails",
				"Bearer OAuth2.0-beta authentication fails",
				"Bearer HTTP2 authentication fails",
				"Bearer RFC6750 flow fails",
				"Authorization: request failed because proxy unavailable",
			},
		},
		{
			name: "PreservesEmbeddedSlackTokenLikeText",
			inputs: []string{
				"prefixxoxp-123456789012-123456789012-abcdefghijklmnopqrstuvwx",
				"prefixxapp-1-A0123456789-example",
			},
		},
		{
			name: "PreservesEmbeddedGoogleAPIKeyLikeText",
			inputs: []string{
				"prefixAIza0123456789abcdefghijklmnopqrstuvwxy",
				"AIza0123456789abcdefghijklmnopqrstuvwxyz",
			},
		},
		{
			name: "PreservesURLQueryAndFragmentAtSigns",
			inputs: []string{
				"https://example.test?next=a:b@evil.test",
				"https://example.test/path#value=a:b@evil.test",
			},
		},
		{
			name: "PreservesDiagnosticCodeQueryParameter",
			inputs: []string{
				"request failed: https://example.com/error?code=404&message=not_found",
				"login failed: https://example.com/auth/error?code=404&message=not_found",
			},
		},
		{
			name: "PreservesPasswordFileCommentsAndNonNumericPorts",
			inputs: []string{
				"#db.example.com:5432:app:alice:documentation",
				"db.example.com:postgres:app:alice:diagnostic context",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertRedactSensitiveTextUnchanged(t, tt.inputs...)
		})
	}
}

func TestRedactSensitiveTextPreservesFalseSecretMarkerAndValue(t *testing.T) {
	const publicValue = "public-value"
	for _, literal := range []string{"0", "f", "F", "false", "False", "FALSE"} {
		input := "asc web xcode-cloud env-vars set --value " + publicValue + " --secret=" + literal
		got, changed := redactSensitiveText(input)
		if changed || got != input {
			t.Errorf("redactSensitiveText(%q) = %q, changed=%t; want unchanged", input, got, changed)
		}
	}
}

func TestRedactSensitiveTextRedactsValueForTrueSecretMarkerLiterals(t *testing.T) {
	for _, literal := range []string{"1", "t", "T", "true", "True", "TRUE"} {
		input := "asc web xcode-cloud env-vars set --value credential --secret=" + literal
		want := "asc web xcode-cloud env-vars set --value [REDACTED] --secret=" + literal
		got, changed := redactSensitiveText(input)
		if !changed || got != want {
			t.Errorf("redactSensitiveText(%q) = %q, changed=%t; want %q", input, got, changed, want)
		}
	}
}

func TestRedactSensitiveTextPreservesNonCredentialInputs(t *testing.T) {
	for _, test := range []struct{ name, input string }{
		{name: "PreservesTaggedConfigMapStructuralKeys", input: "!!str kind: ConfigMap\n!!str data:\n  config: public-value"},
		{name: "PreservesTaggedYAMLNonCredentialKey", input: "!!str status: visible-value\n&field name: visible-name"},
		{name: "PreservesDiscordWebhookWithoutToken", input: "request failed for https://discord.com/api/webhooks/123456789012345678"},
		{name: "PreservesKubeconfigCertificateData", input: "client-certificate-data: public-certificate"},
		{name: "PreservesMalformedCookieJarRow", input: ".example.test\tTRUE\t/\tTRUE\tnot-an-expiry\tJSESSIONID\tpublic-diagnostic"},
		{name: "PreservesBenignYAMLAliasMappingKey", input: "key: &s status\n*s: failed"},
		{name: "PreservesEmptyYAMLCredentialMappingBeforeComment", input: "password:\n# context\nstatus: failed"},
		{name: "PreservesCurlUseASCII", input: `curl -B 'https://example.test/?name=value'`},
		{name: "PreservesCurlReferer", input: `curl -e https://example.test/page https://target.test`},
		{name: "DoesNotJoinEscapedBackslashLines", input: `asc unrelated --value public \\
asc web xcode-cloud env-vars set --secret`},
		{name: "PreservesUsernameOnlySCPRemote", input: "asc signing sync --repo git@github.com:team/certs.git"},
		{name: "PreservesOrdinaryCodeFields", input: `{"error":{"code":"ENTITY_ERROR"},"status":400}`},
		{name: "PreservesOrdinaryAuthField", input: `{"auth":"public mode","status":"ready"}`},
		{name: "DoesNotResolveYAMLAliasesAcrossDocuments", input: "credential: &credential DB_PASSWORD\n---\nenv:\n  - name: *credential\n    value: preserve-public-value"},
		{name: "PreservesCredentialCommandWordsInProse", input: "ads auth token: token request failed: dial tcp: connection refused"},
		{name: "PreservesOrdinaryDottedTOMLKey", input: `metadata.value = "public context"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			assertRedactSensitiveTextUnchanged(t, test.input)
		})
	}
}

func TestRedactSensitiveTextBoundsOversizedInputBeforeScanning(t *testing.T) {
	const (
		maxFieldBytes       = 64 * 1024
		multilineTailSecret = "retained-multiline-tail-secret"
		discardedTailSecret = "discarded-oversized-tail-secret"
	)
	input := "diagnostic 🙂 line\nPASSWORD=\"opaque-head\n" + multilineTailSecret + "\n" +
		strings.Repeat("captured line\n", 5000) + "\"\npassword=" + discardedTailSecret

	got, changed := redactSensitiveText(input)
	if !changed {
		t.Fatal("redactSensitiveText() changed = false, want oversized input reported as changed")
	}
	if len(got) > maxFieldBytes {
		t.Fatalf("redactSensitiveText() returned %d bytes, want at most %d", len(got), maxFieldBytes)
	}
	if !utf8.ValidString(got) {
		t.Fatal("redactSensitiveText() returned invalid UTF-8")
	}
	for _, secret := range []string{multilineTailSecret, discardedTailSecret} {
		if strings.Contains(got, secret) {
			t.Fatalf("redactSensitiveText() retained oversized credential %q: %q", secret, got)
		}
	}
	if got != "[REDACTED: oversized report field omitted]" {
		t.Fatalf("redactSensitiveText() = %q, want the fail-closed omission marker", got)
	}

	again, changedAgain := redactSensitiveText(got)
	if changedAgain || again != got {
		t.Fatalf("second redactSensitiveText() = %q, changed=%t; want idempotent %q", again, changedAgain, got)
	}
}

func TestRedactLogEntryBoundsEveryStringField(t *testing.T) {
	const maxFieldBytes = 64 * 1024
	oversized := strings.Repeat("x", maxFieldBytes+1)
	entry := LogEntry{
		Description: oversized,
		Repro:       oversized,
		Expected:    oversized,
		Actual:      oversized,
		Labels:      []string{oversized},
		Severity:    oversized,
		ASCVersion:  oversized,
		OS:          oversized,
	}

	got, changed := redactLogEntry(entry)
	if !changed {
		t.Fatal("redactLogEntry() changed = false, want oversized fields reported as changed")
	}
	fields := append([]string{
		got.Description,
		got.Repro,
		got.Expected,
		got.Actual,
		got.Severity,
		got.ASCVersion,
		got.OS,
	}, got.Labels...)
	for index, field := range fields {
		if len(field) > maxFieldBytes {
			t.Errorf("field %d returned %d bytes, want at most %d", index, len(field), maxFieldBytes)
		}
		if !strings.Contains(field, "oversized report field omitted") {
			t.Errorf("field %d = %q, want an explicit truncation marker", index, field)
		}
	}
}
