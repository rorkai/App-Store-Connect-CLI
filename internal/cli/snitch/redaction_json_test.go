package snitch

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRedactSensitiveTextJSONPatterns(t *testing.T) {
	assertRedactionCases(t, []redactionCase{
		{
			name:  "outgoing HTTP trace API key header",
			input: "> X-API-Key: opaqueTraceSecret\n> Content-Type: application/json",
			want:  "> X-API-Key: [REDACTED]\n> Content-Type: application/json",
		},
		{
			name:  "incoming HTTP trace auth token header",
			input: "< X-Auth-Token: opaqueTraceSecret\n< Content-Type: application/json",
			want:  "< X-Auth-Token: [REDACTED]\n< Content-Type: application/json",
		},
		{
			name:  "Netscape cookie jar credentials",
			input: ".example.test\tTRUE\t/\tTRUE\t2147483647\tJSESSIONID\topaque-java-session\n#HttpOnly_.example.test\tFALSE\t/\tTRUE\t0\tcsrftoken\topaque-csrf-token\n.example.test\tFALSE\t/\tFALSE\t0\tlocale\ten-US",
			want:  ".example.test\tTRUE\t/\tTRUE\t2147483647\tJSESSIONID\t[REDACTED]\n#HttpOnly_.example.test\tFALSE\t/\tTRUE\t0\tcsrftoken\t[REDACTED]\n.example.test\tFALSE\t/\tFALSE\t0\tlocale\t[REDACTED]",
		},
		{
			name:  "upload operation request header values",
			input: `{"uploadOperations":[{"method":"PUT","requestHeaders":[{"name":"Authorization","value":"opaque-upload-secret"},{"name":"x-amz-checksum-sha256","value":"checksum-capability"}],"length":12}],"status":"pending"}`,
			want:  `{"uploadOperations":[{"method":"PUT","requestHeaders":[{"name":"Authorization","value":"[REDACTED]"},{"name":"x-amz-checksum-sha256","value":"[REDACTED]"}],"length":12}],"status":"pending"}`,
		},
		{
			name:  "escaped upload operation request header value",
			input: `response {\"requestHeaders\":[{\"name\":\"x-upload-token\",\"value\":\"escaped-upload-secret\"}],\"method\":\"PUT\"}`,
			want:  `response {\"requestHeaders\":[{\"name\":\"x-upload-token\",\"value\":\"[REDACTED]\"}],\"method\":\"PUT\"}`,
		},
		{
			name:  "truncated upload operation request header value",
			input: `{"requestHeaders":[{"name":"Authorization","value":"opaque-upload-secret`,
			want:  `{"requestHeaders":[{"name":"Authorization","value":"[REDACTED]`,
		},
		{
			name:  "escaped truncated upload operation request header value",
			input: `response {\"requestHeaders\":[{\"name\":\"Authorization\",\"value\":\"escaped-upload-secret`,
			want:  `response {\"requestHeaders\":[{\"name\":\"Authorization\",\"value\":\"[REDACTED]`,
		},
		{
			name:  "go formatted credential header map",
			input: `request headers: map[Cookie:[myacinfo=opaque-lowercase-secret] Content-Type:[application/json]]`,
			want:  `request headers: map[Cookie:[REDACTED] Content-Type:[application/json]]`,
		},
		{
			name:  "go formatted custom credential header map",
			input: `request headers: map[X-API-Key:[opaqueAlphabeticSecret] X-Auth-Token:[firstToken secondToken] Content-Type:[application/json]]`,
			want:  `request headers: map[X-API-Key:[REDACTED] X-Auth-Token:[REDACTED] Content-Type:[application/json]]`,
		},
		{
			name:  "attached short credentials beginning with hyphens",
			input: `security unlock-keychain -p--security-secret build.keychain && docker login -p=--docker-secret registry.example && zip -P---zip-secret archive.zip file.txt`,
			want:  `security unlock-keychain -p[REDACTED] build.keychain && docker login -p=[REDACTED] registry.example && zip -P[REDACTED] archive.zip file.txt`,
		},
		{
			name:  "attached short credential concatenated from shell fragments",
			input: `docker login -pfoo"bar-secret" registry.example`,
			want:  `docker login -p[REDACTED] registry.example`,
		},
		{
			name:  "attached short credential with embedded command substitution",
			input: `docker login -pfoo$(printf opaque-short-secret)bar registry.example`,
			want:  `docker login -p[REDACTED] registry.example`,
		},
		{
			name:  "attached short credential with deeply nested command substitution",
			input: `docker login -pfoo$(printf $(printf $(printf opaque-short-secret)))bar registry.example`,
			want:  `docker login -p[REDACTED] registry.example`,
		},
		{
			name:  "attached Docker and archive passwords",
			input: `docker login -popaque-docker registry.example && zip -Popaque-zip archive.zip file.txt && unzip -Popaque-unzip archive.zip`,
			want:  `docker login -p[REDACTED] registry.example && zip -P[REDACTED] archive.zip file.txt && unzip -P[REDACTED] archive.zip`,
		},
		{
			name:  "Docker login short password",
			input: `docker login -u build -p opaque-docker-secret registry.example`,
			want:  `docker login -u build -p [REDACTED] registry.example`,
		},
		{
			name:  "Docker login short password with global option and wrapper",
			input: `sudo -u build docker --config /tmp/docker login --username build -p=opaque-docker-secret registry.example`,
			want:  `sudo -u build docker --config /tmp/docker login --username build -p=[REDACTED] registry.example`,
		},
		{
			name:  "Docker password after similarly named wrapper option",
			input: `sudo -p public-prompt docker login -p opaque-docker-secret registry.example`,
			want:  `sudo -p public-prompt docker login -p [REDACTED] registry.example`,
		},
		{
			name:  "Docker password after unindented continuation",
			input: "docker login \\\n-popaque-docker-secret registry.example",
			want:  "docker login \\\n-p[REDACTED] registry.example",
		},
		{
			name:  "Docker password through continued command wrapper",
			input: "command \\\n-p docker login -p opaque-docker-secret registry.example",
			want:  "command \\\n-p docker login -p [REDACTED] registry.example",
		},
		{
			name:  "Windows Docker login short password",
			input: `C:\Docker\docker.exe login -p "opaque docker secret" registry.example`,
			want:  `C:\Docker\docker.exe login -p [REDACTED] registry.example`,
		},
		{
			name:  "leading underscore token assignment",
			input: `//registry.npmjs.org/:_authToken=npm-secret`,
			want:  `//registry.npmjs.org/:_authToken=[REDACTED]`,
		},
		{
			name:  "registry base64 auth assignment",
			input: `//registry.npmjs.org/:_auth=b3BhcXVlLXNlY3JldA==`,
			want:  `//registry.npmjs.org/:_auth=[REDACTED]`,
		},
		{
			name:  "registry configuration auth value",
			input: `{"auths":{"registry.example":{"auth":"YWxpY2U6b3BhcXVlLXNlY3JldA=="}},"credsStore":"desktop"}`,
			want:  `{"auths":{"registry.example":{"auth":"[REDACTED]"}},"credsStore":"desktop"}`,
		},
		{
			name:  "escaped registry configuration auth value",
			input: `trace {\"auths\":{\"registry.example\":{\"auth\":\"YWxpY2U6b3BhcXVlLXNlY3JldA==\"}},\"status\":\"failed\"}`,
			want:  `trace {\"auths\":{\"registry.example\":{\"auth\":\"[REDACTED]\"}},\"status\":\"failed\"}`,
		},
		{
			name:  "JSON assignment",
			input: `response {"refresh_token":"refresh-value","status":"failed"}`,
			want:  `response {"refresh_token":"[REDACTED]","status":"failed"}`,
		},
		{
			name:  "JSON unicode escape in credential key",
			input: `response {"pass\u0077ord":"opaque-unicode-secret","status":"failed"}`,
			want:  `response {"pass\u0077ord":"[REDACTED]","status":"failed"}`,
		},
		{
			name:  "escaped JSON unicode escape in credential key",
			input: `trace {\"pass\\u0077ord\":\"opaque-escaped-unicode-secret\",\"status\":\"failed\"}`,
			want:  `trace {\"pass\\u0077ord\":\"[REDACTED]\",\"status\":\"failed\"}`,
		},
		{
			name:  "double escaped JSON unicode escape in credential key",
			input: `trace {\\\"pass\\\\u0077ord\\\":\\\"opaque-double-escaped-secret\\\",\\\"status\\\":\\\"failed\\\"}`,
			want:  `trace {\\\"pass\\\\u0077ord\\\":\\\"[REDACTED]\\\",\\\"status\\\":\\\"failed\\\"}`,
		},
		{
			name:  "prefixed JSON assignments",
			input: `response {"AWS_SECRET_ACCESS_KEY":"cloud-secret-value","MY_CLIENT_SECRET":"client secret value"}`,
			want:  `response {"AWS_SECRET_ACCESS_KEY":"[REDACTED]","MY_CLIENT_SECRET":"[REDACTED]"}`,
		},
		{
			name:  "secret key JSON assignments",
			input: `response {"secret_key":"opaque-json-secret","secret_key_base":"opaque-base-secret","status":"failed"}`,
			want:  `response {"secret_key":"[REDACTED]","secret_key_base":"[REDACTED]","status":"failed"}`,
		},
		{
			name:  "pretty-printed JSON assignment",
			input: "response {\n  \"client_secret\":\n    \"arbitrary secret\",\n  \"status\": \"failed\"\n}",
			want:  "response {\n  \"client_secret\":\n    \"[REDACTED]\",\n  \"status\": \"failed\"\n}",
		},
		{
			name:  "camel case JSON assignments",
			input: `response {"demoAccountPassword":"review-secret","awsSecretAccessKey":"cloud-secret"}`,
			want:  `response {"demoAccountPassword":"[REDACTED]","awsSecretAccessKey":"[REDACTED]"}`,
		},
		{
			name:  "escaped JSON assignment",
			input: `response {\"client_secret\":\"super\\\"sensitive\",\"status\":\"failed\"}`,
			want:  `response {\"client_secret\":\"[REDACTED]\",\"status\":\"failed\"}`,
		},
		{
			name:  "CloudKit token receipt",
			input: `{"container":"iCloud.com.example.app","token":{"id":"t1","type":"API_TOKEN"},"value":"DEMO_VALUE"}`,
			want:  `{"container":"iCloud.com.example.app","token":"[REDACTED]","value":"[REDACTED]"}`,
		},
		{
			name:  "escaped CloudKit token receipt",
			input: `log {\"token\":{\"id\":\"t1\",\"type\":\"API_TOKEN\"},\"value\":\"DEMO_VALUE\"}`,
			want:  `log {\"token\":\"[REDACTED]\",\"value\":\"[REDACTED]\"}`,
		},
		{
			name:  "Xcode Cloud variable batch",
			input: `[{"name":"FLAG","value":"DEMO_VALUE","secret":true},{"name":"MODE","value":"fast","secret":false}]`,
			want:  `[{"name":"FLAG","value":"[REDACTED]","secret":"[REDACTED]"},{"name":"MODE","value":"fast","secret":"[REDACTED]"}]`,
		},
		{
			name:  "CloudKit token receipt table",
			input: "│ Container │ Token ID │ Name │ Value │\n├───┼───┼───┼───┤\n│ c │ t1 │ Web │ DEMO_VALUE │\n└───┴───┴───┴───┘\n│ Metric │ Value │\n│ Users │ 12 │",
			want:  "│ Container │ Token ID │ Name │ Value │\n├───┼───┼───┼───┤\n│ c │ t1 │ Web │ [REDACTED] │\n└───┴───┴───┴───┘\n│ Metric │ Value │\n│ Users │ 12 │",
		},
		{
			name:  "CloudKit token receipt in Markdown",
			input: "| Container | Token ID | Name | Value |\n|:--|:--|:--|:--|\n| c | t1 | Web | DEMO_VALUE |",
			want:  "| Container | Token ID | Name | Value |\n|:--|:--|:--|:--|\n| c | t1 | Web | [REDACTED] |",
		},
	})
}

func TestRedactSensitiveTextRedactsDeeplyEscapedJSONCredential(t *testing.T) {
	const secret = "opaque-deeply-escaped-secret"
	encoded := `{"password":"` + secret + `","status":"failed"}`
	for range 6 {
		encodedJSON, err := json.Marshal(encoded)
		if err != nil {
			t.Fatalf("encode JSON layer: %v", err)
		}
		encoded = string(encodedJSON)
	}

	got, changed := redactSensitiveText(encoded)
	if !changed {
		t.Fatalf("redactSensitiveText() did not report a change for deeply escaped JSON")
	}
	if strings.Contains(got, secret) {
		t.Fatalf("redactSensitiveText() leaked deeply escaped credential: %q", got)
	}
	if !strings.Contains(got, redactionMarker) || !strings.Contains(got, "status") {
		t.Fatalf("redactSensitiveText() = %q, want redaction marker and surrounding context", got)
	}
}

func TestRedactSensitiveTextHandlesLargeNestedBenignJSON(t *testing.T) {
	var input strings.Builder
	input.WriteString(`{"root":`)
	for index := 0; index < 6000; index++ {
		input.WriteString(`{"level":`)
	}
	input.WriteString(`"public"`)
	for index := 0; index < 6000; index++ {
		input.WriteByte('}')
	}

	start := time.Now()
	got, changed := redactSensitiveText(input.String())
	if changed || got != input.String() {
		t.Fatalf("redactSensitiveText changed benign nested JSON: changed=%t", changed)
	}
	t.Logf("redactSensitiveText handled %d-byte benign nested JSON in %s", input.Len(), time.Since(start))
}

func TestRedactSensitiveTextRedactsDeeplyEscapedKubernetesSecretJSON(t *testing.T) {
	const secret = "opaque-deep-kubernetes-secret"
	encoded := `{"kind":"Secret","data":{"config":"` + secret + `"}}`
	for range 3 {
		encodedJSON, err := json.Marshal(encoded)
		if err != nil {
			t.Fatalf("encode JSON layer: %v", err)
		}
		encoded = string(encodedJSON)
	}

	got, changed := redactSensitiveText(encoded)
	if !changed || strings.Contains(got, secret) {
		t.Fatalf("redactSensitiveText() leaked deeply escaped Kubernetes Secret: changed=%t output=%q", changed, got)
	}
}

func TestRedactSensitiveTextRedactsDeeplyEscapedContextualJSONCredentials(t *testing.T) {
	tests := []struct {
		name   string
		secret string
		raw    string
	}{
		{
			name:   "cookie jar",
			secret: "opaque-deep-cookie-secret",
			raw:    `{"cookies":[{"name":"session","value":"opaque-deep-cookie-secret"}],"diagnostic":{"value":"preserve contextual diagnostics"},"status":"failed"}`,
		},
		{
			name:   "registry authentication map",
			secret: "opaque-deep-registry-secret",
			raw:    `{"auths":{"registry.example":{"auth":"opaque-deep-registry-secret"}},"diagnostic":{"value":"preserve contextual diagnostics"},"status":"failed"}`,
		},
		{
			name:   "upload request headers",
			secret: "opaque-deep-header-secret",
			raw:    `{"requestHeaders":[{"name":"Authorization","value":"opaque-deep-header-secret"}],"diagnostic":{"value":"preserve contextual diagnostics"},"status":"failed"}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			encoded := test.raw
			for range 3 {
				encodedJSON, err := json.Marshal(encoded)
				if err != nil {
					t.Fatalf("encode JSON layer: %v", err)
				}
				encoded = string(encodedJSON)
			}

			got, changed := redactSensitiveText(encoded)
			if !changed {
				t.Fatalf("redactSensitiveText() did not report a change for deeply escaped %s", test.name)
			}
			if strings.Contains(got, test.secret) {
				t.Fatalf("redactSensitiveText() leaked deeply escaped %s: %q", test.name, got)
			}
			if !strings.Contains(got, redactionMarker) || !strings.Contains(got, "status") || !strings.Contains(got, "preserve contextual diagnostics") {
				t.Fatalf("redactSensitiveText() = %q, want redaction marker and surrounding context", got)
			}
		})
	}
}

func TestRedactSensitiveTextPreservesNameValuePairOutsideCookieJar(t *testing.T) {
	assertRedactSensitiveTextUnchanged(t,
		`{"cookies":{},"diagnostic":{"name":"failure","value":"preserve this explanation"}}`,
		"env:\n  - name: |-\n      DB_PASSWORD\n      value: diagnostic text\n    value: preserve-public-value",
	)
}
