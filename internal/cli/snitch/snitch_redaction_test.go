package snitch

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// assertSnitchDryRunRedacts runs a dry-run report and requires the preview on
// stderr to omit every forbidden value and keep every preserved fragment.
func assertSnitchDryRunRedacts(t *testing.T, args, forbidden, preserved []string) string {
	t.Helper()
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")

	stdout, stderr, err := runSnitchCommand(t, "9.9.9", append([]string{"--dry-run"}, args...)...)
	if err != nil {
		t.Fatalf("run snitch: %v", err)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want dry-run diagnostics on stderr only", stdout)
	}
	for _, value := range forbidden {
		if strings.Contains(stderr, value) {
			t.Fatalf("dry run leaked %q: %q", value, stderr)
		}
	}
	for _, want := range preserved {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want preserved context %q", stderr, want)
		}
	}
	return stderr
}

func TestSnitchDryRunRedacts(t *testing.T) {
	tests := []struct {
		name  string
		build func() (args, forbidden, preserved []string)
	}{
		{
			name: "RedactsURLUserinfoCredentials",
			build: func() (args, forbidden, preserved []string) {
				const userinfo = "user:p%40ss%2Fword"
				const usernameOnly = "access-token"
				return []string{
					"--actual", "requests to https://" + userinfo + "@example.test/private/path and sftp://" + usernameOnly + "@files.example.test/upload failed",
					"userinfo redaction probe",
				}, []string{userinfo, usernameOnly}, []string{"https://[REDACTED]@example.test/private/path", "sftp://[REDACTED]@files.example.test/upload", "sensitive values were redacted"}
			},
		},
		{
			name: "RedactsRegistryBase64AuthCredential",
			build: func() (args, forbidden, preserved []string) {
				const secret = "b3BhcXVlLXNlY3JldA=="
				return []string{
					"--actual", `//registry.npmjs.org/:_auth=` + secret,
					"registry credential redaction probe",
				}, []string{secret}, []string{`//registry.npmjs.org/:_auth=[REDACTED]`}
			},
		},
		{
			name: "RedactsKubernetesSecretData",
			build: func() (args, forbidden, preserved []string) {
				const privateKey = "b3BhcXVlLXByaXZhdGUta2V5"
				const registryConfig = "eyJhdXRocyI6eyJyZWdpc3RyeS5leGFtcGxlIjp7ImF1dGgiOiJvcGFxdWUifX19"
				actual := "apiVersion: v1\nkind: Secret\ndata:\n  tls.key: " + privateKey + "\n  .dockerconfigjson: " + registryConfig + "\nstatus: failed"
				return []string{
					"--actual", actual,
					"Kubernetes Secret redaction probe",
				}, []string{privateKey, registryConfig}, []string{"tls.key: [REDACTED]", ".dockerconfigjson: [REDACTED]", "sensitive values were redacted"}
			},
		},
		{
			name: "RedactsCurlMultipartCredentialAndPreservesDiagnosticProse",
			build: func() (args, forbidden, preserved []string) {
				const secret = "opaque multipart secret tail"
				const diagnostic = "ads auth token: token request failed: dial tcp: connection refused"
				return []string{
					"--actual", `curl --form-string 'password=` + secret + `' https://example.test`,
					"--repro", diagnostic,
					"curl multipart redaction probe",
				}, []string{secret}, []string{`curl --form-string 'password=[REDACTED]' https://example.test`, diagnostic}
			},
		},
		{
			name: "RedactsStructuredCredentialAssignments",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"opaque-here-string-tail",
					"opaque-array-secret",
					"opaque-hashtable-secret",
					"opaque-toml-parent-secret",
				}
				repro := "$password = @'\nopaque-head\n" + secrets[0] + "\n'@\n" +
					`$password = @("` + secrets[1] + `", "second")` + "\n" +
					`$client_secret = @{ primary = "` + secrets[2] + `"; status = "failed" }`
				return []string{
					"--repro", repro,
					"--actual", `password.value = "` + secrets[3] + `"` + "\nstatus = \"failed\"",
					"structured credential assignment redaction probe",
				}, secrets, []string{
					"$password = [REDACTED]",
					"$client_secret = [REDACTED]",
					`password.value = [REDACTED]`,
					`status = "failed"`,
				}
			},
		},
		{
			name: "RedactsScopedPowerShellAndPasswordFileCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"opaque-scoped-here-string-tail",
					"opaque-scoped-collection-secret",
					`opaque\:password\\tail`,
				}
				repro := "$env:PASSWORD = @'\nopaque-head\n" + secrets[0] + "\n'@\n" +
					`${global:client_secret} = @("` + secrets[1] + `", "second")`
				return []string{
					"--repro", repro,
					"--actual", `db\:primary.example.com:5432:app:alice:` + secrets[2] + "\nstatus: failed",
					"scoped shell and password file redaction probe",
				}, secrets, []string{
					"$env:PASSWORD = [REDACTED]",
					"${global:client_secret} = [REDACTED]",
					`db\:primary.example.com:5432:app:alice:[REDACTED]`,
					"status: failed",
				}
			},
		},
		{
			name: "RedactsRegistryConfigurationAuthCredential",
			build: func() (args, forbidden, preserved []string) {
				const secret = "YWxpY2U6b3BhcXVlLXNlY3JldA=="
				return []string{
					"--actual", `{"auths":{"registry.example":{"auth":"` + secret + `"}},"status":"failed"}`,
					"registry configuration redaction probe",
				}, []string{secret}, []string{`{"auths":{"registry.example":{"auth":"[REDACTED]"}},"status":"failed"}`}
			},
		},
		{
			name: "PreservesLoneSingleQuote",
			build: func() (args, forbidden, preserved []string) {
				return []string{"'"}, nil, []string{"Title: '"}
			},
		},
		{
			name: "RedactsKubeconfigClientKeyData",
			build: func() (args, forbidden, preserved []string) {
				const secret = "b3BhcXVlLXByaXZhdGUta2V5"
				return []string{
					"--actual", "client-key-data: " + secret + "\nclient-certificate-data: public-certificate",
					"kubeconfig credential redaction probe",
				}, []string{secret}, []string{
					"client-key-data: [REDACTED]",
					"client-certificate-data: public-certificate",
				}
			},
		},
		{
			name: "RedactsMalformedAndCompoundCLISecrets",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"app-specific-password",
					"xcode-cloud-value",
					"unterminated secret value",
					"Password1,remaining-secret",
					"credential-value",
					"single-dash-password",
					"ANSI-C quoted password",
					"ANSI-C assigned password",
					"escaped-flag-tail",
					"escaped-assignment-tail",
					"reordered-cloud-value",
					"--DoubleDashPassword",
					"curl-password-tail",
					"curl-oauth-bearer-tail",
					"curl-attached-user-tail",
					"curl-attached-proxy-tail",
					"curl-private-key-passphrase-tail",
					"curl-tls-password-tail",
					"curl-proxy-tls-password-tail",
					"continued-flag-tail",
					"continued-assignment-tail",
				}
				repro := strings.Join([]string{
					`asc review details-create --demo-account-password "` + secrets[0] + `" --notes ready`,
					`asc web xcode-cloud env-vars set --name MY_SECRET --value ` + secrets[1] + ` --secret --apple-id 123456789`,
					`asc web xcode-cloud env-vars set --value ` + secrets[10] + ` --name MY_SECRET --secret --apple-id 123456789`,
					`asc web sandbox create -password "` + secrets[5] + `" -territory USA`,
					`asc deploy --password $'` + secrets[6] + `' --verbose`,
					`asc deploy --password prefix\ ` + secrets[8] + ` --verbose`,
					`asc web sandbox create --password ` + secrets[11] + ` --territory USA`,
					`curl -u alice:` + secrets[12] + ` https://example.test`,
					`curl --oauth2-bearer ` + secrets[13] + ` https://example.test`,
					`curl -ualice:` + secrets[14] + ` https://example.test`,
					`curl -Ualice:` + secrets[15] + ` https://example.test`,
					`curl --pass ` + secrets[16] + ` --key client.pem https://example.test`,
					`curl --tlspassword ` + secrets[17] + ` https://example.test`,
					`curl --proxy-tlspassword ` + secrets[18] + ` https://example.test`,
					"asc deploy --password prefix\\\n" + secrets[19] + " --verbose",
					`asc deploy --password "` + secrets[2],
				}, "\n")
				actual := "PASSWORD=" + secrets[3] + "\n" +
					`PASSWORD=$'` + secrets[7] + "'\n" +
					`PASSWORD=prefix\ ` + secrets[9] + "\n" +
					"PASSWORD=prefix\\\n" + secrets[20] + " asc builds list\n" +
					`Authorization: Signature keyId="my-key",algorithm="rsa-sha256",signature="` + secrets[4] + `"`
				return []string{
					"--repro", repro,
					"--actual", actual,
					"compound redaction probe",
				}, secrets, []string{
					"--demo-account-password [REDACTED] --notes ready",
					"--name MY_SECRET --value [REDACTED] --secret --apple-id 123456789",
					"--value [REDACTED] --name MY_SECRET --secret --apple-id 123456789",
					"--password [REDACTED]",
					"-password [REDACTED] -territory USA",
					"--password [REDACTED] --territory USA",
					"--password [REDACTED] --verbose",
					"curl -u [REDACTED] https://example.test",
					"curl --oauth2-bearer [REDACTED] https://example.test",
					"curl -u[REDACTED] https://example.test",
					"curl -U[REDACTED] https://example.test",
					"curl --pass [REDACTED] --key client.pem https://example.test",
					"curl --tlspassword [REDACTED] https://example.test",
					"curl --proxy-tlspassword [REDACTED] https://example.test",
					"asc deploy --password [REDACTED] --verbose",
					"PASSWORD=[REDACTED]",
					"Authorization: [REDACTED]",
				}
			},
		},
		{
			name: "RedactsCompoundHeaderAndPlistCredentials",
			build: func() (args, forbidden, preserved []string) {
				const headerSecret = "compound-header-secret"
				const plistSecret = "plist-credential-value"
				const xmlElementSecret = "xml-element-credential-value"
				const yamlSecret = "yaml-indentless-secret"
				const tomlSecret = "toml-dotted-secret"
				const netrcSecret = "netrc-password-secret"
				return []string{
					"--repro", "curl -H 'Authorization: Bearer '" + headerSecret + " https://example.test",
					"--actual", `<plist><dict><key>pass&#x77;ord</key><!-- context --><data>` + plistSecret + `</data><key>status</key><string>failed</string></dict></plist>` + "\n" +
						`<settings><server><password>` + xmlElementSecret + `</password><status>failed</status></server></settings>` + "\n" +
						`credentials."pass\u0077ord" = "` + tomlSecret + `"` + "\n" +
						"machine api.example.test login alice password " + netrcSecret,
					"--expected", "password:\n- " + yamlSecret + "\nstatus: failed",
					"compound header and property list credential redaction probe",
				}, []string{headerSecret, plistSecret, xmlElementSecret, yamlSecret, tomlSecret, netrcSecret}, []string{
					`curl -H "Authorization: [REDACTED]" https://example.test`,
					`<key>pass&#x77;ord</key><!-- context --><data>[REDACTED]</data><key>status</key><string>failed</string>`,
					`<settings><server><password>[REDACTED]</password><status>failed</status></server></settings>`,
					"password: [REDACTED]\nstatus: failed",
					`credentials."pass\u0077ord" = [REDACTED]`,
					"machine api.example.test login alice password [REDACTED]",
				}
			},
		},
		{
			name: "PreservesBearerProtocolProse",
			build: func() (args, forbidden, preserved []string) {
				const description = "Bearer OAuth2 authentication fails"
				const actual = "Bearer HTTP2 authentication fails; Bearer RFC6750 flow fails"
				return []string{
					"--actual", actual,
					description,
				}, []string{"Bearer [REDACTED]"}, []string{description, actual}
			},
		},
		{
			name: "RedactsStandaloneWebhookAndTaggedExplicitYAML",
			build: func() (args, forbidden, preserved []string) {
				const webhookSecret = "standalone-webhook-secret"
				const yamlSecret = "tagged-explicit-yaml-secret"
				const flowSecret = "quoted-first-flow-secret"
				return []string{
					"--repro", "failed webhook https://hooks.slack-gov.com/services/T012/B034/" + webhookSecret + " after retry",
					"--actual", "? !!str password\n: " + yamlSecret + "\nstatus: failed",
					"--expected", "password: [\n  \"" + flowSecret + "\",\n  \"second-secret\"\n]\nstatus: failed",
					"standalone webhook and tagged explicit YAML credential redaction probe",
				}, []string{webhookSecret, yamlSecret, flowSecret, "second-secret"}, []string{
					"failed webhook https://hooks.slack-gov.com/services/[REDACTED] after retry",
					"? !!str password\n: [REDACTED]\nstatus: failed",
					"password: [REDACTED]\nstatus: failed",
				}
			},
		},
		{
			name: "RedactsContinuedFlagAndCurlConfigCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"continued-flag-secret", "curl-user-secret", "curl-bearer-secret", "curl-cookie-secret", "curl-colon-user-secret", "curl-config-cert-secret", "curl-config-proxy-cert-secret"}
				return []string{
					"--repro", "asc deploy --password \\\n  " + secrets[0] + " --verbose",
					"--actual", "user = \"alice:" + secrets[1] + "\"\noauth2-bearer \"" + secrets[2] + "\"\ncookie: \"myacinfo=" + secrets[3] + "\"\nproxy-user: \"alice:" + secrets[4] + "\"\ncert \"client.p12:" + secrets[5] + "\"\nproxy-cert = client.p12:" + secrets[6] + "\nurl = \"https://example.test\"",
					"continued flag and curl config credential redaction probe",
				}, secrets, []string{
					"asc deploy --password \\\n  [REDACTED] --verbose",
					"user = [REDACTED]",
					"oauth2-bearer [REDACTED]",
					"cookie: [REDACTED]",
					"proxy-user: [REDACTED]",
					`cert "client.p12:[REDACTED]"`,
					"proxy-cert = client.p12:[REDACTED]",
					"url = \"https://example.test\"",
				}
			},
		},
		{
			name: "RedactsPowerShellAndPlistStringCredentials",
			build: func() (args, forbidden, preserved []string) {
				const powerShellSecret = "powershell-secret-suffix"
				const quotedPowerShellSecret = "powershell-quoted-secret-suffix"
				const hereStringSecret = "powershell-here-string-secret"
				const commandPromptSecret = "command-prompt-set-secret"
				const unquotedCommandPromptSecret = "unquoted-command-prompt-set-secret"
				const secureStringSecret = "powershell-secure-string-secret"
				const plistSecret = "plist-string-credential-value"
				return []string{
					"--repro", "asc signing sync --password opaque` " + powerShellSecret + " --verbose\n" +
						"asc signing sync --password \"opaque`\"" + quotedPowerShellSecret + "\" --verbose\n" +
						"asc signing sync --password @'\nopaque-head\n" + hereStringSecret + "\n'@ --verbose\n" +
						`$password = ConvertTo-SecureString "opaque ` + secureStringSecret + `" -AsPlainText -Force` + "\n" +
						`set "PASSWORD=opaque ` + commandPromptSecret + `" & echo done` + "\n" +
						`set PASSWORD=opaque ` + unquotedCommandPromptSecret + ` value & echo done`,
					"--actual", `<plist><dict><key>password</key><string>` + plistSecret + `</string><key>status</key><string>failed</string></dict></plist>`,
					"shell and property list string credential redaction probe",
				}, []string{powerShellSecret, quotedPowerShellSecret, hereStringSecret, secureStringSecret, commandPromptSecret, unquotedCommandPromptSecret, plistSecret}, []string{
					"asc signing sync --password [REDACTED] --verbose",
					`$password = [REDACTED] -AsPlainText -Force`,
					`set "PASSWORD=[REDACTED]" & echo done`,
					`set PASSWORD=[REDACTED] & echo done`,
					`<key>password</key><string>[REDACTED]</string><key>status</key><string>failed</string>`,
				}
			},
		},
		{
			name: "RedactsCustomCurlHeadersAndSecureStringSwitches",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"opaque-curl-api-key-secret",
					"opaque-curl-auth-token-secret",
					"opaque-secure-string-explicit-secret",
					"opaque-secure-string-positional-secret",
				}
				repro := `curl -H "X-API-Key: ` + secrets[0] + `" https://example.test` + "\n" +
					`curl --header 'X-Auth-Token: ` + secrets[1] + `' https://example.test` + "\n" +
					`$password = ConvertTo-SecureString -AsPlainText -String "` + secrets[2] + `" -Force` + "\n" +
					`$client_secret = ConvertTo-SecureString -Force "` + secrets[3] + `" -AsPlainText`
				return []string{
					"--repro", repro,
					"custom header and SecureString switch redaction probe",
				}, secrets, []string{
					`curl -H "X-API-Key: [REDACTED]" https://example.test`,
					`curl --header "X-Auth-Token: [REDACTED]" https://example.test`,
					`$password = [REDACTED] -Force`,
					`$client_secret = [REDACTED] -AsPlainText`,
				}
			},
		},
		{
			name: "RedactsPrefixedFlagsAndSessionEnvironmentCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"opaque-database-password",
					"opaque-service-token",
					"opaque-automation-session",
				}
				repro := `tool --database-password ` + secrets[0] + ` --github-token=` + secrets[1] + ` --password-file ./password.txt` + "\n" +
					`AUTOMATION_SESSION=` + secrets[2]
				return []string{
					"--repro", repro,
					"prefixed flag and session environment redaction probe",
				}, secrets, []string{
					`tool --database-password [REDACTED] --github-token=[REDACTED] --password-file ./password.txt`,
					`AUTOMATION_SESSION=[REDACTED]`,
				}
			},
		},
		{
			name: "RedactsXMLCredentialsAndPreservesDiagnosticContext",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"opaque-xml-attribute-secret",
					"opaque-truncated-xml-secret",
					"opaque-truncated-plist-secret",
				}
				repro := `<configuration><add key="ClearTextPassword" value="` + secrets[0] + `" /><add key="status" value="failed" /></configuration>`
				actual := "Authorization: request failed because proxy unavailable\ntool --no-token output.txt\n<settings><password>" + secrets[1]
				expected := `<plist><dict><key>password</key><string>` + secrets[2]
				return []string{
					"--repro", repro,
					"--actual", actual,
					"--expected", expected,
					"XML credential redaction and diagnostic preservation probe",
				}, secrets, []string{
					`<add key="ClearTextPassword" value="[REDACTED]" />`,
					`<settings><password>[REDACTED]`,
					`<plist><dict><key>password</key><string>[REDACTED]`,
					"Authorization: request failed because proxy unavailable",
					"tool --no-token output.txt",
				}
			},
		},
		{
			name: "RedactsPrefixedCredentialHeaders",
			build: func() (args, forbidden, preserved []string) {
				const cookieSecret = "prefixed-cookie-secret"
				const continuationSecret = "prefixed-continuation-secret"
				return []string{
					"--actual", "request failed with Cookie: myacinfo=" + cookieSecret + " after retry\n" +
						"request failed with scnt: " + continuationSecret + " after retry",
					"prefixed credential header redaction probe",
				}, []string{cookieSecret, continuationSecret}, []string{
					"request failed with Cookie: [REDACTED] after retry",
					"request failed with scnt: [REDACTED] after retry",
				}
			},
		},
		{
			name: "RedactsCookieJarAndFoldedHeaderValues",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"cookie-jar-secret",
					"folded-authorization-head-secret",
					"folded-authorization-tail-secret",
					"folded-cookie-tail-secret",
					"folded-session-head-secret",
					"folded-session-tail-secret",
				}
				return []string{
					"--actual", ".appstoreconnect.apple.com\tTRUE\t/\tTRUE\t2147483647\tmyacinfo\t" + secrets[0] + "\n" +
						"Authorization: Bearer " + secrets[1] + "\r\n " + secrets[2] + "\r\nstatus: failed\r\n" +
						"< Cookie: dslang=US-EN;\r\n myacinfo=" + secrets[3] + "\r\ncookie status: failed\r\n" +
						"request failed with scnt: " + secrets[4] + "\r\n " + secrets[5] + "\r\nsession status: failed",
					"cookie jar and folded header redaction probe",
				}, secrets, []string{
					".appstoreconnect.apple.com TRUE / TRUE 2147483647 myacinfo [REDACTED]",
					"Authorization: [REDACTED]",
					"status: failed",
					"< Cookie: [REDACTED]",
					"cookie status: failed",
					"request failed with scnt: [REDACTED]",
					"session status: failed",
				}
			},
		},
		{
			name: "RedactsSecretAnswerAndEveryCookieJarValue",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"quoted-recovery-answer",
					"equals-recovery-answer",
					"java-session-cookie",
					"csrf-cookie-value",
					"locale-cookie-value",
				}
				return []string{
					"--repro", `tool --secret-answer "` + secrets[0] + `" --verbose` + "\n" +
						`tool --secret-answer=` + secrets[1] + ` --verbose`,
					"--actual", ".example.test\tTRUE\t/\tTRUE\t2147483647\tJSESSIONID\t" + secrets[2] + "\n" +
						"#HttpOnly_.example.test\tFALSE\t/\tTRUE\t0\tcsrftoken\t" + secrets[3] + "\n" +
						".example.test\tFALSE\t/\tFALSE\t0\tlocale\t" + secrets[4],
					"secret answer and cookie jar redaction probe",
				}, secrets, []string{
					"--secret-answer [REDACTED] --verbose",
					"--secret-answer=[REDACTED] --verbose",
					".example.test TRUE / TRUE 2147483647 JSESSIONID [REDACTED]",
					"#HttpOnly_.example.test FALSE / TRUE 0 csrftoken [REDACTED]",
					".example.test FALSE / FALSE 0 locale [REDACTED]",
				}
			},
		},
		{
			name: "RedactsEnvironmentDumpAndKnownServiceTokens",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"opaque secret tail",
					"xoxb-123456789012-123456789012-abcdefghijklmnopqrstuvwx",
					"npm_abcdefghijklmnopqrstuvwxyz0123456789",
					"glpat-abcdefghijklmnopqrstuvwxyz",
				}
				return []string{
					"--actual", "PASSWORD=" + secrets[0] + "\ncredential " + secrets[1] + "\ncredential " + secrets[2] + "\ncredential " + secrets[3] + "\nstatus: failed",
					"environment dump and service token redaction probe",
				}, secrets, []string{
					"PASSWORD=[REDACTED]",
					"credential [REDACTED]",
					"status: failed",
				}
			},
		},
		{
			name: "RedactsCommandPromptContinuedCredentials",
			build: func() (args, forbidden, preserved []string) {
				const secret = "command-prompt-secret-suffix"
				return []string{
					"--repro", "asc signing sync --password opaque^\r\n" + secret + " --verbose",
					"Command Prompt credential redaction probe",
				}, []string{secret}, []string{"asc signing sync --password [REDACTED] --verbose"}
			},
		},
		{
			name: "RedactsTruncatedPrivateKeyAndProxyCredentials",
			build: func() (args, forbidden, preserved []string) {
				const keyMaterial = "truncated-key-material"
				const proxyPassword = "proxy-password-tail"
				return []string{
					"--repro", "curl --proxy-user alice:" + proxyPassword + " https://example.test",
					"--actual", "failed to load\n-----BEGIN PRIVATE KEY-----\n" + keyMaterial,
					"malformed credential redaction probe",
				}, []string{keyMaterial, proxyPassword}, []string{
					"curl --proxy-user [REDACTED] https://example.test",
					"failed to load\n[REDACTED PRIVATE KEY]",
				}
			},
		},
		{
			name: "RedactsExplicitMarkersAuthorizationAndStructuredKeys",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"marked-value", "authorization-credential", "structured-secret", "continued-secret", "pretty-structured-secret", "camel-structured-secret", "escaped-structured-secret", "fish-assignment-secret"}
				return []string{
					"--repro", "asc web xcode-cloud env-vars set --value " + secrets[0] + " --secret=true\n" +
						"asc web xcode-cloud env-vars set --value " + secrets[3] + " \\\n  --secret\n" +
						"set --global --export ASC_SIGNING_SYNC_PASSWORD " + secrets[7] + "; asc signing sync pull",
					"--actual", `Authorization: ApiKey ` + secrets[1] + "\n" + `{"MY_CLIENT_SECRET":"` + secrets[2] + `"}` + "\n" +
						"{\n  \"client_secret\":\n    \"" + secrets[4] + "\"\n}\n" +
						`{"demoAccountPassword":"` + secrets[5] + `"}` + "\n" +
						`response {\"client_secret\":\"` + secrets[6] + `\"}`,
					"explicit credential redaction probe",
				}, secrets, []string{
					"--value [REDACTED] --secret=true",
					"--value [REDACTED] \\\n  --secret",
					"set --global --export ASC_SIGNING_SYNC_PASSWORD [REDACTED]; asc signing sync pull",
					"Authorization: [REDACTED]",
					`{"MY_CLIENT_SECRET":"[REDACTED]"}`,
					"\"client_secret\":\n    \"[REDACTED]\"",
					`{"demoAccountPassword":"[REDACTED]"}`,
					`response {\"client_secret\":\"[REDACTED]\"}`,
				}
			},
		},
		{
			name: "RedactsMultilineSecretMarkedValueAndPreservesFalseMarker",
			build: func() (args, forbidden, preserved []string) {
				const secret = "literal-newline-secret"
				const publicValue = "public-value"
				repro := "asc web xcode-cloud env-vars set --value \"credential-head\n" + secret + "\" --secret=T\n" +
					"asc web xcode-cloud env-vars set --value " + publicValue + " --secret=0"
				return []string{
					"--repro", repro,
					"multiline secret marker redaction probe",
				}, []string{secret}, []string{
					"--value [REDACTED] --secret=T",
					"--value " + publicValue + " --secret=0",
				}
			},
		},
		{
			name: "RedactsShellTerminatedMarkersProxyCertificatesAndNestedSubstitutions",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"terminated-marker-secret", "proxy-cert-secret", "nested-substitution-secret", "fish-substitution-secret", "quoted-executable-secret", "quoted-flag-secret", "nested-fish-secret", "yaml-continuation-secret", "multiline-backtick-secret"}
				repro := "asc web xcode-cloud env-vars set --value " + secrets[0] + " --secret=true&& echo done\n" +
					"curl --proxy-cert client.p12:" + secrets[1] + " https://example.test\n" +
					"asc deploy --password $(printf %s $(printf prefix) " + secrets[2] + ") --verbose\n" +
					"asc signing sync --password (printf " + secrets[3] + ") --verbose\n" +
					"asc webhooks create --url https://example.test/hook --secret=true\n" +
					`"asc" web xcode-cloud env-vars set --value ` + secrets[4] + " --secret=true\n" +
					`asc signing sync push "--password" ` + secrets[5] + "\n" +
					"asc signing sync --password (printf %s (printf prefix) " + secrets[6] + ") --verbose\n" +
					"password: opaque-first\n  " + secrets[7] + "\nstatus: failed\n" +
					"asc signing sync push --password `printf '%s' 'opaque-head\n" + secrets[8] + "'` --verbose"
				return []string{
					"--repro", repro,
					"shell credential redaction probe",
				}, secrets, []string{
					"--value [REDACTED] --secret=true&& echo done",
					"curl --proxy-cert client.p12:[REDACTED] https://example.test",
					"asc deploy --password [REDACTED] --verbose",
					"asc signing sync --password [REDACTED] --verbose",
					"asc webhooks create --url https://example.test/hook --secret=[REDACTED]",
					`"asc" web xcode-cloud env-vars set --value [REDACTED] --secret=true`,
					`asc signing sync push "--password" [REDACTED]`,
					`asc signing sync --password [REDACTED] --verbose`,
					"password: [REDACTED]\nstatus: failed",
					`asc signing sync push --password [REDACTED] --verbose`,
				}
			},
		},
		{
			name: "RedactsTOMLAndEscapedJSONCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"toml-multiline-secret", "json-unicode-key-secret", "escaped-json-unicode-key-secret", "toml-inline-sensitive", "toml-array-sensitive", "toml-key-sensitive", "yaml-key-sensitive", "double-escaped-json-secret"}
				repro := "password = \"\"\"opaque-head\n" + secrets[0] + "\"\"\"\nstatus = \"failed\"\n" +
					`{"pass\u0077ord":"` + secrets[1] + `","status":"failed"}` + "\n" +
					`trace {\"pass\\u0077ord\":\"` + secrets[2] + `\",\"status\":\"failed\"}` + "\n" +
					`password = { value = "` + secrets[3] + `", nested = { label = "]" } }` + "\n" +
					"password = [\n  \"" + secrets[4] + "\",\n  { value = \"nested\" },\n]\n" +
					`"pass\u0077ord" = "` + secrets[5] + `"` + "\n" +
					`"pass\u0077ord": |` + "\n  " + secrets[6] + "\nstatus: failed\n" +
					`trace {\\\"pass\\\\u0077ord\\\":\\\"` + secrets[7] + `\\\",\\\"status\\\":\\\"failed\\\"}`
				return []string{
					"--repro", repro,
					"structured credential redaction probe",
				}, secrets, []string{
					"password = [REDACTED]\nstatus = \"failed\"",
					`{"pass\u0077ord":"[REDACTED]","status":"failed"}`,
					`trace {\"pass\\u0077ord\":\"[REDACTED]\",\"status\":\"failed\"}`,
					`trace {\\\"pass\\\\u0077ord\\\":\\\"[REDACTED]\\\",\\\"status\\\":\\\"failed\\\"}`,
					`password = [REDACTED]`,
					`"pass\u0077ord" = [REDACTED]`,
					`"pass\u0077ord": [REDACTED]`,
				}
			},
		},
		{
			name: "RedactsQuotedTOMLAndSplitCurlCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"quoted-toml-scalar-secret", "quoted-toml-multiline-secret", "split-cert-secret", "split-user-secret"}
				repro := `"asc_private_key_b64" = "` + secrets[0] + `"` + "\n" +
					"'password' = '''opaque-head\n" + secrets[1] + "'''\n" +
					`curl --cert "client cert.p12":` + secrets[2] + " https://example.test\n" +
					`curl --user 'alice':` + secrets[3] + " https://example.test"
				return []string{
					"--repro", repro,
					"quoted credential redaction probe",
				}, secrets, []string{
					`"asc_private_key_b64" = [REDACTED]`,
					`'password' = [REDACTED]`,
					`curl --cert "client cert.p12":[REDACTED] https://example.test`,
					`curl --user [REDACTED] https://example.test`,
				}
			},
		},
		{
			name: "RedactsHeterogeneousCredentialArrayAndPreservesCurlUseASCII",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"heterogeneous-first-secret", "heterogeneous-second-secret"}
				const publicURL = "https://example.test/?name=value"
				repro := `{"password":["` + secrets[0] + `",{"value":"` + secrets[1] + `"}],"status":"failed"}` + "\n" +
					`curl -B '` + publicURL + `'`
				return []string{
					"--repro", repro,
					"structured array redaction probe",
				}, secrets, []string{
					`{"password":["[REDACTED]"],"status":"failed"}`,
					`curl -B '` + publicURL + `'`,
				}
			},
		},
		{
			name: "RedactsCookieHeadersAndScopedPrivateKeys",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"web-session-secret",
					"response-session-secret",
					"c3RvcmVraXQtcHJpdmF0ZS1rZXk=",
					"YWRzLXByaXZhdGUta2V5",
				}
				return []string{
					"--repro", `curl -H "Cookie: myacinfo=` + secrets[0] + `; dslang=US-EN" https://example.test`,
					"--actual", "< Set-Cookie: myacinfo=" + secrets[1] + "; Path=/; Secure\n" +
						"ASC_STOREKIT_PRIVATE_KEY_B64=" + secrets[2] + "\n" +
						"ASC_ADS_PRIVATE_KEY_B64=" + secrets[3],
					"session credential redaction probe",
				}, secrets, []string{
					`curl -H "Cookie: [REDACTED]" https://example.test`,
					"< Set-Cookie: [REDACTED]",
					"ASC_STOREKIT_PRIVATE_KEY_B64=[REDACTED]",
					"ASC_ADS_PRIVATE_KEY_B64=[REDACTED]",
				}
			},
		},
		{
			name: "RedactsStructuredHeadersAndYAMLSecretBlocks",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"structured-authorization-secret",
					"structured-cookie-secret",
					"yaml-literal-secret",
					"yaml-folded-secret",
				}
				return []string{
					"--repro", "{\"Authorization\":\"Basic " + secrets[0] + "\",\"Cookie\":\"myacinfo=" + secrets[1] + "\",\"status\":\"failed\"}",
					"--actual", `{"Authorization":"Basic ` + secrets[0] + `","Cookie":"myacinfo=` + secrets[1] + `","status":"failed"}` + "\n" +
						"client_secret: |\n  " + secrets[2] + "\nstatus: failed\n" +
						"private_key_b64: >-\n  " + secrets[3] + "\nnext: preserved",
					"structured credential redaction probe",
				}, secrets, []string{
					"{\"Authorization\":\"[REDACTED]\",\"Cookie\":\"[REDACTED]\",\"status\":\"failed\"}",
					`{"Authorization":"[REDACTED]","Cookie":"[REDACTED]","status":"failed"}`,
					"client_secret: [REDACTED]\nstatus: failed",
					"private_key_b64: [REDACTED]\nnext: preserved",
				}
			},
		},
		{
			name: "RedactsYAMLSingleQuotedScalarWithDoubledQuote",
			build: func() (args, forbidden, preserved []string) {
				const secret = "super''sensitive"
				return []string{
					"--repro", "password: '" + secret + "'\nstatus: failed",
					"YAML quoted credential redaction probe",
				}, []string{secret}, []string{"password: [REDACTED]\nstatus: failed"}
			},
		},
		{
			name: "RedactsUploadOperationHeaderValues",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"authorization-upload-secret", "custom-upload-secret"}
				want := `{"uploadOperations":[{"method":"PUT","requestHeaders":[{"name":"Authorization","value":"[REDACTED]"},{"name":"x-upload-token","value":"[REDACTED]"}],"length":12}],"diagnostic":{"name":"failure","value":"preserve this explanation"}}`
				return []string{
					"--actual", `{"uploadOperations":[{"method":"PUT","requestHeaders":[{"name":"Authorization","value":"` + secrets[0] + `"},{"name":"x-upload-token","value":"` + secrets[1] + `"}],"length":12}],"diagnostic":{"name":"failure","value":"preserve this explanation"}}`,
					"upload operation credential redaction probe",
				}, secrets, []string{want}
			},
		},
		{
			name: "RedactsTruncatedUploadOperationHeaderValue",
			build: func() (args, forbidden, preserved []string) {
				const secret = "truncated-upload-secret"
				return []string{
					"--actual", `{"requestHeaders":[{"name":"Authorization","value":"` + secret,
					"truncated upload credential redaction probe",
				}, []string{secret}, []string{`{"requestHeaders":[{"name":"Authorization","value":"[REDACTED]`}
			},
		},
		{
			name: "RedactsYAMLCredentialAliasMappingKey",
			build: func() (args, forbidden, preserved []string) {
				const aliasSecret = "yaml-alias-key-secret"
				const explicitSecret = "yaml-explicit-comment-secret"
				const implicitSecret = "yaml-implicit-comment-secret"
				return []string{
					"--actual", "key: &s api_key\n*s: " + aliasSecret + "\n? password\n# context\n\n: " + explicitSecret + "\npassword:\n# context\n  " + implicitSecret + "\nstatus: failed",
					"YAML alias credential key redaction probe",
				}, []string{aliasSecret, explicitSecret, implicitSecret}, []string{"key: &s api_key", "*s: [REDACTED]", "? password\n# context\n\n: [REDACTED]", "password: [REDACTED]", "status: failed"}
			},
		},
		{
			name: "RedactsNestedYAMLAndCommandSubstitutionCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"yaml-sequence-secret", "backtick-substitution-secret", "dollar-substitution-secret", "certificate-suffix-secret", "unquoted-flow-credential", "quoted-flow-credential", "yaml-block-mapping-secret"}
				return []string{
					"--repro", "items:\n  - password: |\n      " + secrets[0] + "\nstatus: failed\nasc deploy --password `printf " + secrets[1] + "` --verbose\nasc deploy --password $(printf " + secrets[2] + ") --verbose\ncurl --cert client.p12:'" + secrets[3] + " password' https://example.test\npassword: [first-value, " + secrets[4] + "]\n\"password\": [first-value, " + secrets[5] + "]\nresponse:\n  token:\n    type: bearer\n    value: " + secrets[6] + "\n  status: failed\nnext: preserved",
					"nested credential redaction probe",
				}, secrets, []string{
					"items:\n  - password: [REDACTED]\nstatus: failed",
					"asc deploy --password [REDACTED] --verbose",
					"curl --cert client.p12:[REDACTED] https://example.test",
					"password: [REDACTED]",
					"\"password\": [REDACTED]",
					"response:\n  token: [REDACTED]\n  status: failed\nnext: preserved",
				}
			},
		},
		{
			name: "RedactsMultilineCurlAndYAMLCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"multiline-user-secret", "multiline-cert-secret", "quoted-yaml-secret", "sequence-yaml-secret", "anchored-yaml-secret", "multiline-flow-secret", "quoted-block-secret", "property-block-secret", "explicit-yaml-secret", "alias-definition-secret", "nested-single-line-flow-secret", "quoted-first-nested-flow-secret"}
				repro := "curl --user \"alice:first\n" + secrets[0] + "\" https://example.test\n" +
					"curl --cert \"client.p12:first\n" + secrets[1] + "\" https://example.test\n" +
					"response:\n  \"password\":\n    value: " + secrets[2] + "\n  status: failed\n" +
					"items:\n  - token:\n      value: " + secrets[3] + "\n    status: failed\n" +
					"auth:\n  token: &credentials\n    value: " + secrets[4] + "\n  status: failed\n" +
					"config:\n  password: [first-value,\n    " + secrets[5] + "]\n  status: failed\n" +
					"quoted-block:\n  \"password\": |\n    \"" + secrets[6] + "\"\n  status: failed\n" +
					"property-block:\n  password: &credential |\n    " + secrets[7] + "\n  status: failed\n" +
					"explicit-key:\n  ? password\n  : " + secrets[8] + "\n  status: failed\n" +
					"alias-key:\n  shared: &credential " + secrets[9] + "\n  password: *credential\n  status: failed\n" +
					"nested-flow:\n  password: [first-secret, [" + secrets[10] + "], third-secret]\n  status: failed\n" +
					"quoted-first-flow:\n  'password': [\"first-secret\", [" + secrets[11] + "], third-secret]\n  status: failed"
				return []string{
					"--repro", repro,
					"multiline credential redaction probe",
				}, secrets, []string{
					"curl --user [REDACTED] https://example.test",
					"curl --cert \"client.p12:[REDACTED]\" https://example.test",
					"response:\n  \"password\": [REDACTED]\n  status: failed",
					"items:\n  - token: [REDACTED]\n    status: failed",
					"auth:\n  token: [REDACTED]\n  status: failed",
					"config:\n  password: [REDACTED]\n  status: failed",
					"quoted-block:\n  \"password\": [REDACTED]\n  status: failed",
					"property-block:\n  password: [REDACTED]\n  status: failed",
					"explicit-key:\n  ? password\n  : [REDACTED]\n  status: failed",
					"alias-key:\n  shared: &credential [REDACTED]\n  password: [REDACTED]\n  status: failed",
					"nested-flow:\n  password: [REDACTED]\n  status: failed",
					"quoted-first-flow:\n  'password': [REDACTED]\n  status: failed",
				}
			},
		},
		{
			name: "RedactsWebAuthenticationPayloads",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"array-authorization-secret",
					"header-service-secret",
					"auth-service-secret",
					"response-service-secret",
					"123456",
				}
				return []string{
					"--repro", `{"Authorization":["Bearer ` + secrets[0] + `"],"X-Apple-Widget-Key":["` + secrets[1] + `"],"status":"failed"}`,
					"--actual", `{"authServiceKey":"` + secrets[2] + `","serviceKey":"` + secrets[3] + `","securityCode":{"code":"` + secrets[4] + `"},"mode":"sms"}`,
					"web authentication payload redaction probe",
				}, secrets, []string{
					`{"Authorization":["[REDACTED]"],"X-Apple-Widget-Key":["[REDACTED]"],"status":"failed"}`,
					`{"authServiceKey":"[REDACTED]","serviceKey":"[REDACTED]","securityCode":{"code":"[REDACTED]"},"mode":"sms"}`,
				}
			},
		},
		{
			name: "RedactsCurlCertificatePasswords",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"space-secret", "equals-secret", "attached-secret"}
				want := "curl --cert client.p12:[REDACTED] --cert=client.pem:[REDACTED] -Eclient.pfx:[REDACTED] https://example.test"
				return []string{
					"--repro", "curl --cert client.p12:" + secrets[0] + " --cert=client.pem:" + secrets[1] + " -Eclient.pfx:" + secrets[2] + " https://example.test",
					"certificate password redaction probe",
				}, secrets, []string{want}
			},
		},
		{
			name: "RedactsAttachedCurlCredentialHeaders",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"cookie-session-secret", "widget-service-secret", "separated-cookie-secret", "long-cookie-secret"}
				want := "curl -HCookie:[REDACTED] -HX-Apple-Widget-Key:[REDACTED] -H Cookie:[REDACTED] --header=Cookie:[REDACTED] -HAccept:application/json https://example.test"
				return []string{
					"--repro", "curl -HCookie:myacinfo=" + secrets[0] + " -HX-Apple-Widget-Key:" + secrets[1] + " -H Cookie:myacinfo=" + secrets[2] + " --header=Cookie:myacinfo=" + secrets[3] + " -HAccept:application/json https://example.test",
					"attached credential header redaction probe",
				}, secrets, []string{want}
			},
		},
		{
			name: "RedactsQuotedAuthorizationAndSCPRemoteCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"quoted-authorization-secret", "remote-password-secret"}
				return []string{
					"--repro", "curl -H 'Authorization: Bearer " + secrets[0] + "' https://example.test",
					"--actual", "asc signing sync --repo user:" + secrets[1] + "@github.com:team/certs.git",
					"quoted authorization and remote credential redaction probe",
				}, secrets, []string{
					"curl -H 'Authorization: [REDACTED]' https://example.test",
					"asc signing sync --repo [REDACTED]@github.com:team/certs.git",
				}
			},
		},
		{
			name: "RedactsCompositeYAMLAndProxyHeaderCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"yaml secret tail", "nested-object-secret", "proxy-header-secret", "webhook-secret", "truncated-object-secret"}
				return []string{
					"--repro", "curl --proxy-header Cookie:myacinfo=" + secrets[2] + " https://example.test\nasc notify slack --webhook https://hooks.slack.com/services/T/B/" + secrets[3] + " --message ready",
					"--expected", "password: [REDACTED]",
					"--actual", "password: " + secrets[0] + "\nresponse: {\"token\":{\"type\":\"bearer\",\"value\":\"" + secrets[1] + "\"},\"status\":\"failed\"}\ntruncated: {\"token\":{\"value\":\"" + secrets[4] + "\"",
					"composite credential redaction probe",
				}, secrets, []string{
					"curl --proxy-header Cookie:[REDACTED] https://example.test",
					"asc notify slack --webhook [REDACTED] --message ready",
					"password: [REDACTED]",
					`response: {"token":"[REDACTED]","status":"failed"}`,
					`truncated: {"token":"[REDACTED]"`,
				}
			},
		},
		{
			name: "RedactsGoHeaderMapsAndContinuedCurlCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"continued-user-secret", "go-header-secret", "proxy-authorization-secret", "split-user-secret"}
				return []string{
					"--repro", "curl --user alice:" + secrets[0] + "\\\n-tail https://example.test\n" +
						"curl --user alice:'" + secrets[3] + " password' https://example.test/split",
					"--actual", "request headers: map[Cookie:[myacinfo=" + secrets[1] + "] Content-Type:[application/json]]\n{\"Proxy-Authorization\":[\"Basic " + secrets[2] + "\"],\"status\":\"failed\"}",
					"header map and continued credential redaction probe",
				}, secrets, []string{
					"curl --user [REDACTED] https://example.test",
					"curl --user [REDACTED] https://example.test/split",
					"request headers: map[Cookie:[REDACTED] Content-Type:[application/json]]",
					`{"Proxy-Authorization":["[REDACTED]"],"status":"failed"}`,
				}
			},
		},
		{
			name: "PreservesOperatorsAroundContinuedHeaderCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{"continued-header-secret", "boundary-assignment-credential", "operator-flag-credential", "fragmented-flag-credential", "fragmented-env-credential", "environment-webhook-secret", "custom-header-secret"}
				return []string{
					"--repro", "curl -H \"Cookie: myacinfo=" + secrets[0] + "\\\n-tail\" https://example.test\nPASSWORD=" + secrets[1] + "; echo next\nasc deploy --password " + secrets[2] + " && echo done\nasc deploy --password 'adjacent-'\"" + secrets[3] + "\" --verbose\nPASSWORD='adjacent-'\"" + secrets[4] + "\" asc builds list\nASC_SLACK_WEBHOOK=https://hooks.slack.com/services/T/B/" + secrets[5] + " asc notify slack --message ready\nasc web xcode-cloud usage alert --webhook-header \"X-API-Key: " + secrets[6] + "\" --webhook https://example.test",
					"continued header and operator preservation probe",
				}, secrets, []string{
					`curl -H "Cookie: [REDACTED]" https://example.test`,
					"PASSWORD=[REDACTED]; echo next",
					"asc deploy --password [REDACTED] && echo done",
					"asc deploy --password [REDACTED] --verbose",
					"PASSWORD=[REDACTED] asc builds list",
					"ASC_SLACK_WEBHOOK=[REDACTED] asc notify slack --message ready",
					`asc web xcode-cloud usage alert --webhook-header [REDACTED] --webhook [REDACTED]`,
				}
			},
		},
		{
			name: "RedactsMultilineQuotedAndSecretAnswerValues",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"multiline-head",
					"multiline-tail-secret",
					"recovery-answer-secret",
				}
				return []string{
					"--repro", "asc deploy --password \"" + secrets[0] + "\n" + secrets[1] + " with space\" --verbose",
					"--actual", `{"secretQuestion":"Public question","secretAnswer":"` + secrets[2] + `","status":"active"}`,
					"multiline and recovery credential redaction probe",
				}, secrets, []string{
					"asc deploy --password [REDACTED] --verbose",
					`{"secretQuestion":"Public question","secretAnswer":"[REDACTED]","status":"active"}`,
				}
			},
		},
		{
			name: "RedactsTwoFactorContinuationCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"123456",
					"opaque-lowercase-continuation",
					"opaque-lowercase-session",
				}
				return []string{
					"--repro", "asc web auth login --two-factor-code " + secrets[0] + " --apple-id user@example.test",
					"--actual", "< scnt: " + secrets[1] + "\n< X-Apple-ID-Session-Id: " + secrets[2],
					"two factor continuation credential redaction probe",
				}, secrets, []string{
					"asc web auth login --two-factor-code [REDACTED] --apple-id user@example.test",
					"< scnt: [REDACTED]",
					"< X-Apple-ID-Session-Id: [REDACTED]",
				}
			},
		},
		{
			name: "RedactsPortalCSRFCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"opaque-lowercase-csrf",
					"opaque-lowercase-csrf-timestamp",
					"structured-csrf-secret",
					"structured-csrf-timestamp-secret",
				}
				return []string{
					"--repro", "< csrf: " + secrets[0] + "\n< csrf_ts: " + secrets[1],
					"--actual", `{"csrf":"` + secrets[2] + `","csrf_ts":"` + secrets[3] + `","status":"failed"}`,
					"portal csrf credential redaction probe",
				}, secrets, []string{
					"< csrf: [REDACTED]",
					"< csrf_ts: [REDACTED]",
					`{"csrf":"[REDACTED]","csrf_ts":"[REDACTED]","status":"failed"}`,
				}
			},
		},
		{
			name: "RedactsCGICredentialHeaderVariables",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"opaque-bearer-secret",
					"dXNlcjpwYXNz",
					"opaque-session-secret",
				}
				return []string{
					"--actual", "HTTP_AUTHORIZATION=Bearer " + secrets[0] + "\n" +
						"REDIRECT_HTTP_AUTHORIZATION=Basic " + secrets[1] + "\n" +
						"HTTP_COOKIE=sessionid=" + secrets[2] + "; locale=en-US\n" +
						"REQUEST_METHOD=GET",
					"CGI credential header redaction probe",
				}, secrets, []string{
					"HTTP_AUTHORIZATION=[REDACTED]",
					"REDIRECT_HTTP_AUTHORIZATION=[REDACTED]",
					"HTTP_COOKIE=[REDACTED]",
					"REQUEST_METHOD=GET",
				}
			},
		},
		{
			name: "RedactsQuotedFormAndUnterminatedMultilineCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"form-password-secret",
					"form-password-tail-secret",
					"urlencoded-client-secret",
					"urlencoded-client-tail-secret",
					"opaque-head",
					"opaque-tail-secret",
				}
				return []string{
					"--repro", `curl --data 'password=` + secrets[0] + ` ` + secrets[1] + `' https://example.test` + "\n" +
						`curl --data-urlencode "client_secret=` + secrets[2] + ` ` + secrets[3] + `" https://example.test`,
					"--actual", "PASSWORD=\"" + secrets[4] + "\n" + secrets[5],
					"quoted form and multiline credential redaction probe",
				}, secrets, []string{
					`curl --data 'password=[REDACTED]' https://example.test`,
					`curl --data-urlencode "client_secret=[REDACTED]" https://example.test`,
					"PASSWORD=[REDACTED]",
				}
			},
		},
		{
			name: "RedactsWebAuthQueryCredentials",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"widget-query-secret",
					"123456",
					"continuation-query-secret",
					"encoded-name-query-secret",
				}
				return []string{
					"--repro", "curl 'https://example.test/auth?widgetKey=" + secrets[0] + "&code=" + secrets[1] + "&scnt=" + secrets[2] + "&flow=login'",
					"--actual", "callback https://example.test/path?pass%77ord=" + secrets[3] + "&state=ready",
					"web auth query credential redaction probe",
				}, secrets, []string{
					"curl 'https://example.test/auth?widgetKey=[REDACTED]&code=[REDACTED]&scnt=[REDACTED]&flow=login'",
					"callback https://example.test/path?pass%77ord=[REDACTED]&state=ready",
				}
			},
		},
		{
			name: "RedactsCurlCookieDataAndSessionCacheValues",
			build: func() (args, forbidden, preserved []string) {
				secrets := []string{
					"curl-cookie-secret",
					"cached-cookie-secret",
					"second-cached-cookie-secret",
					"reordered-cached-cookie-secret",
					"browser-cookie-secret",
				}
				return []string{
					"--repro", `curl --cookie 'myacinfo=` + secrets[0] + `' --cookie ./cookies.txt https://example.test`,
					"--actual", `{"cookies":{"https://appstoreconnect.apple.com":[{"name":"myacinfo","value":"` + secrets[1] + `","path":"/"},{"name":"dqsid","value":"` + secrets[2] + `"},{"value":"` + secrets[3] + `","name":"itctx"}]},"diagnostic":{"name":"failure","value":"preserve this explanation"},"version":1}` + "\n" +
						`{"cookies":[{"name":"sessionid","value":"` + secrets[4] + `","domain":"example.test"}],"version":1}`,
					"session cookie redaction probe",
				}, secrets, []string{
					`curl --cookie [REDACTED] --cookie ./cookies.txt https://example.test`,
					`{"cookies":{"https://appstoreconnect.apple.com":[{"name":"myacinfo","value":"[REDACTED]","path":"/"},{"name":"dqsid","value":"[REDACTED]"},{"value":"[REDACTED]","name":"itctx"}]},"diagnostic":{"name":"failure","value":"preserve this explanation"},"version":1}`,
					`{"cookies":[{"name":"sessionid","value":"[REDACTED]","domain":"example.test"}],"version":1}`,
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args, forbidden, preserved := tt.build()
			assertSnitchDryRunRedacts(t, args, forbidden, preserved)
		})
	}
}

func TestSnitchDryRunRedactsDeeplyEscapedJSONCredential(t *testing.T) {
	const secret = "opaque-deeply-escaped-dry-run-secret"
	encoded := `{"password":"` + secret + `","status":"failed"}`
	for range 6 {
		encodedJSON, err := json.Marshal(encoded)
		if err != nil {
			t.Fatalf("encode JSON layer: %v", err)
		}
		encoded = string(encodedJSON)
	}
	assertSnitchDryRunRedacts(t,
		[]string{
			"--actual", encoded,
			"deeply escaped JSON redaction probe",
		},
		[]string{secret},
		[]string{redactionMarker, "status"},
	)
}

func TestSnitchDryRunRedactsDeeplyEscapedContextualJSONCredentials(t *testing.T) {
	secrets := []string{
		"opaque-deep-cookie-dry-run-secret",
		"opaque-deep-registry-dry-run-secret",
		"opaque-deep-header-dry-run-secret",
	}
	rawValues := []string{
		`{"cookies":[{"name":"session","value":"` + secrets[0] + `"}],"status":"failed"}`,
		`{"auths":{"registry.example":{"auth":"` + secrets[1] + `"}},"status":"failed"}`,
		`{"requestHeaders":[{"name":"Authorization","value":"` + secrets[2] + `"}],"status":"failed"}`,
	}
	for index, value := range rawValues {
		for range 3 {
			encodedJSON, err := json.Marshal(value)
			if err != nil {
				t.Fatalf("encode JSON layer: %v", err)
			}
			value = string(encodedJSON)
		}
		rawValues[index] = value
	}
	stderr := assertSnitchDryRunRedacts(t,
		[]string{
			"--actual", strings.Join(rawValues, "\n"),
			"deeply escaped contextual JSON redaction probe",
		},
		secrets,
		[]string{"status"},
	)
	if count := strings.Count(stderr, redactionMarker); count < len(secrets) {
		t.Fatalf("stderr = %q, want at least %d redaction markers, got %d", stderr, len(secrets), count)
	}
}

func TestSnitchDryRunBoundsOversizedReportFieldBeforePreview(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")

	const (
		multilineTailSecret = "retained-dry-run-multiline-secret"
		discardedTailSecret = "discarded-dry-run-tail-secret"
	)
	actual := "PASSWORD=\"opaque-head\n" + multilineTailSecret + "\n" +
		strings.Repeat("captured diagnostic line\n", 3500) + "\"\npassword=" + discardedTailSecret
	stdout, stderr, err := runSnitchCommand(
		t, "9.9.9",
		"--dry-run",
		"--actual", actual,
		"oversized diagnostic redaction probe",
	)
	if err != nil {
		t.Fatalf("run snitch: %v", err)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want dry-run diagnostics on stderr only", stdout)
	}
	for _, secret := range []string{multilineTailSecret, discardedTailSecret} {
		if strings.Contains(stderr, secret) {
			t.Fatalf("dry run leaked oversized credential %q: %q", secret, stderr)
		}
	}
	if !strings.Contains(stderr, "oversized report field omitted") {
		t.Fatalf("stderr = %q, want an explicit truncation marker", stderr)
	}
	if len(stderr) > 70*1024 {
		t.Fatalf("stderr returned %d bytes, want bounded dry-run preview", len(stderr))
	}
}

func TestSnitchDryRunRedactsEveryReportField(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")

	secrets := []string{
		"eyJhbGciOiJFUzI1NiJ9.fake.signature",
		"0123456789abcdef0123456789abcdef",
		"private-key-payload",
		"client-secret-value",
		"Passwordtest1",
		"remaining-secret",
		"prefixed-secret",
		"flag-passphrase-secret",
		"assignment-passphrase-secret",
	}
	privateKey := "-----BEGIN PRIVATE KEY-----\n" + secrets[2] + "\n-----END PRIVATE KEY-----"

	stdout, stderr, err := runSnitchCommand(
		t, "9.9.9",
		"--dry-run",
		"--repro", `curl "https://uploads.example.test/file?X-Amz-Signature=`+secrets[1]+`&part=2"`+"\n"+`asc web sandbox create --password "`+secrets[4]+`"`+"\n"+`asc deploy --password "pa\"`+secrets[5]+`"`+"\n"+`asc signing sync --passphrase "`+secrets[7]+`"`,
		"--expected", "load this key\n"+privateKey+"\nthen retry",
		"--actual", `client_secret="`+secrets[3]+`" MY_CLIENT_SECRET="`+secrets[6]+`" passphrase = "`+secrets[8]+`"`,
		"Authorization: Bearer "+secrets[0]+" failed",
	)
	if err != nil {
		t.Fatalf("run snitch: %v", err)
	}

	for _, secret := range secrets {
		if strings.Contains(stderr, secret) {
			t.Fatalf("stderr leaked %q: %q", secret, stderr)
		}
		if strings.Contains(stdout, secret) {
			t.Fatalf("stdout leaked %q: %q", secret, stdout)
		}
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want dry-run diagnostics on stderr only", stdout)
	}
	for _, want := range []string{
		"Authorization: [REDACTED] failed",
		"X-Amz-Signature=[REDACTED]&part=2",
		"asc web sandbox create --password [REDACTED]",
		"asc deploy --password [REDACTED]",
		"asc signing sync --passphrase [REDACTED]",
		"load this key\n[REDACTED PRIVATE KEY]\nthen retry",
		"client_secret=[REDACTED] MY_CLIENT_SECRET=[REDACTED] passphrase = [REDACTED]",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want preserved context %q", stderr, want)
		}
	}
	if got := strings.Count(stderr, "sensitive values were redacted"); got != 1 {
		t.Fatalf("stderr = %q, want exactly one redaction notice, got %d", stderr, got)
	}
}

func TestWriteLocalLogRedactsEveryStringField(t *testing.T) {
	tmpDir := t.TempDir()
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd() error: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(origDir); err != nil {
			t.Fatalf("os.Chdir restore error: %v", err)
		}
	})
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("os.Chdir temp dir error: %v", err)
	}

	secrets := []string{
		"description-secret",
		"reproduction-secret",
		"expected-secret",
		"actual-secret",
		"label-secret",
		"version-secret",
		"os-secret",
	}
	entry := LogEntry{
		Description: "token=" + secrets[0],
		Repro:       "api_key=" + secrets[1],
		Expected:    "password=" + secrets[2],
		Actual:      "refresh_token=" + secrets[3],
		Labels:      []string{"client_secret=" + secrets[4]},
		Severity:    "bug",
		ASCVersion:  "access_token=" + secrets[5],
		OS:          "webhook_secret=" + secrets[6],
	}

	if err := writeLocalLog(newSnitchTestDeps(), entry); err != nil {
		t.Fatalf("writeLocalLog() error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(".asc", "snitch.log"))
	if err != nil {
		t.Fatalf("os.ReadFile() error: %v", err)
	}
	for _, secret := range secrets {
		if strings.Contains(string(data), secret) {
			t.Fatalf("local log leaked %q: %s", secret, data)
		}
	}
	if got := strings.Count(string(data), "[REDACTED]"); got != len(secrets) {
		t.Fatalf("local log = %s, want %d redaction markers, got %d", data, len(secrets), got)
	}
}

func TestSearchIssuesRedactsCredentialInQuery(t *testing.T) {
	const secret = "query-bearer-secret"
	var searchQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		searchQuery = r.URL.Query().Get("q")
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"items":[]}`)); err != nil {
			t.Fatalf("w.Write() error: %v", err)
		}
	}))
	defer server.Close()

	origBase := githubAPIBase
	defer func() { setGitHubAPIBase(origBase) }()
	setGitHubAPIBase(server.URL)

	if _, err := searchIssues(t.Context(), newSnitchTestDeps(), "test-token", "Authorization: Bearer "+secret); err != nil {
		t.Fatalf("searchIssues() error: %v", err)
	}
	if strings.Contains(searchQuery, secret) {
		t.Fatalf("duplicate-search query leaked the credential: %q", searchQuery)
	}
	if !strings.Contains(searchQuery, "Authorization: [REDACTED]") {
		t.Fatalf("duplicate-search query = %q, want redacted context", searchQuery)
	}
}

func TestCreateIssueRedactsCredentialPayload(t *testing.T) {
	const secret = "issue-payload-secret-123"
	var payload map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("json.Decode() error: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		if _, err := w.Write([]byte(`{"number":42,"title":"redacted","html_url":"https://example.test/issues/42"}`)); err != nil {
			t.Fatalf("w.Write() error: %v", err)
		}
	}))
	defer server.Close()

	origBase := githubAPIBase
	defer func() { setGitHubAPIBase(origBase) }()
	setGitHubAPIBase(server.URL)

	entry := LogEntry{
		Description: "token=" + secret,
		Actual:      "Bearer " + secret,
		Severity:    "bug",
	}
	if _, err := createIssue(t.Context(), newSnitchTestDeps(), "test-token", entry); err != nil {
		t.Fatalf("createIssue() error: %v", err)
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal() error: %v", err)
	}
	if strings.Contains(string(encoded), secret) {
		t.Fatalf("issue request leaked the credential: %s", encoded)
	}
	if got := strings.Count(string(encoded), "[REDACTED]"); got < 2 {
		t.Fatalf("issue request = %s, want redacted title and body", encoded)
	}
}

func TestAddIssueLabelsRedactsSensitiveValues(t *testing.T) {
	const secret = "label-payload-secret"
	var payload map[string][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("json.Decode() error: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte(`{"labels":[]}`)); err != nil {
			t.Fatalf("w.Write() error: %v", err)
		}
	}))
	defer server.Close()

	origBase := githubAPIBase
	defer func() { setGitHubAPIBase(origBase) }()
	setGitHubAPIBase(server.URL)

	if err := addIssueLabels(t.Context(), newSnitchTestDeps(), "test-token", 42, []string{"token=" + secret}); err != nil {
		t.Fatalf("addIssueLabels() error: %v", err)
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal() error: %v", err)
	}
	if strings.Contains(string(encoded), secret) {
		t.Fatalf("label request leaked the credential: %s", encoded)
	}
	if !strings.Contains(string(encoded), "[REDACTED]") {
		t.Fatalf("label request = %s, want a redaction marker", encoded)
	}
}

func TestFormatLocalEntriesRedactsLegacyCredentials(t *testing.T) {
	const secret = "legacy-log-secret"
	formatted := formatLocalEntries([]LogEntry{{
		Description: "old entry",
		Actual:      "Authorization: Bearer " + secret,
		Severity:    "bug",
	}})

	if strings.Contains(formatted, secret) {
		t.Fatalf("formatted log leaked the credential: %q", formatted)
	}
	if !strings.Contains(formatted, "Authorization: [REDACTED]") {
		t.Fatalf("formatted log = %q, want redacted context", formatted)
	}
}

func TestIssueBodyPreservesBenignSecurityVocabulary(t *testing.T) {
	entry := LogEntry{
		Description: "Bearer authentication fails behind proxy",
		Repro:       "asc builds list --filter-key token\nasc signing sync pull --password-file /tmp/sync-password\nasc auth login --private-key /path/to/AuthKey.p8\nasc auth login --private-key=/path/to/AuthKey.p8\nasc xcode validate --api-key KEY123ABC\ncurl --user alice https://example.test\ncurl --proxy-user alice https://example.test\ngit clone https://example.test/repo",
		Expected:    "secret scanning documentation remains visible",
		Actual:      `request to https://example.test/path?signature_state=missing returned 401 with {"passwordPolicy":"strict","tokenCount":0}`,
		Severity:    "bug",
	}
	body := issueBody(entry)
	if title := issueTitle(entry); title != entry.Description {
		t.Fatalf("issueTitle() = %q, want benign description %q preserved", title, entry.Description)
	}

	for _, want := range []string{entry.Description, entry.Repro, entry.Expected, entry.Actual} {
		if !strings.Contains(body, want) {
			t.Fatalf("issue body = %q, want benign text %q preserved", body, want)
		}
	}
	if strings.Contains(body, "[REDACTED]") {
		t.Fatalf("issue body unexpectedly redacted benign diagnostics: %q", body)
	}
}
