package snitch

import (
	"testing"
)

func TestRedactSensitiveTextXMLAndTOMLPatterns(t *testing.T) {
	assertRedactionCases(t, []redactionCase{
		{
			name:  "XML property list credential string",
			input: `<plist><dict><key>password</key><string>opaque-plist-secret</string><key>status</key><string>failed</string></dict></plist>`,
			want:  `<plist><dict><key>password</key><string>[REDACTED]</string><key>status</key><string>failed</string></dict></plist>`,
		},
		{
			name:  "XML property list credential data",
			input: `<plist><dict><key>password</key><data>b3BhcXVlLXNlY3JldA==</data><key>status</key><string>failed</string></dict></plist>`,
			want:  `<plist><dict><key>password</key><data>[REDACTED]</data><key>status</key><string>failed</string></dict></plist>`,
		},
		{
			name:  "XML entity encoded property list credential key",
			input: `<plist><dict><key>pass&#x77;ord</key><string>opaque-entity-secret</string><key>status</key><string>failed</string></dict></plist>`,
			want:  `<plist><dict><key>pass&#x77;ord</key><string>[REDACTED]</string><key>status</key><string>failed</string></dict></plist>`,
		},
		{
			name:  "XML comment before property list credential value",
			input: `<plist><dict><key>password</key><!-- diagnostic context --><data>b3BhcXVlLXNlY3JldA==</data><key>status</key><string>failed</string></dict></plist>`,
			want:  `<plist><dict><key>password</key><!-- diagnostic context --><data>[REDACTED]</data><key>status</key><string>failed</string></dict></plist>`,
		},
		{
			name:  "XML property list credential container",
			input: `<plist><dict><key>token</key><array><string>first-secret</string><dict><key>value</key><string>second-secret</string></dict></array><key>status</key><string>failed</string></dict></plist>`,
			want:  `<plist><dict><key>token</key><array>[REDACTED]</array><key>status</key><string>failed</string></dict></plist>`,
		},
		{
			name:  "XML credential element",
			input: `<settings><servers><server><password>opaque-xml-secret</password><status>failed</status></server></servers></settings>`,
			want:  `<settings><servers><server><password>[REDACTED]</password><status>failed</status></server></servers></settings>`,
		},
		{
			name:  "XML credential element value attribute",
			input: `<settings><password value="opaque-element-attribute-secret"/><token value='opaque-token-attribute-secret'></token><status value="public"/></settings>`,
			want:  `<settings><password value="[REDACTED]"/><token value='[REDACTED]'></token><status value="public"/></settings>`,
		},
		{
			name:  "XML credential key value attributes",
			input: `<configuration><add key="ClearTextPassword" value="opaque-attribute-secret" /><add key="status" value="failed" /></configuration>`,
			want:  `<configuration><add key="ClearTextPassword" value="[REDACTED]" /><add key="status" value="failed" /></configuration>`,
		},
		{
			name:  "XML credential name and entity encoded attributes",
			input: `<configuration><entry name='pass&#x77;ord' value='opaque-entity-attribute-secret' /><entry name='status' value='failed' /></configuration>`,
			want:  `<configuration><entry name='pass&#x77;ord' value='[REDACTED]' /><entry name='status' value='failed' /></configuration>`,
		},
		{
			name:  "XML credential name attribute with text content",
			input: `<configuration><variable name="DB_PASSWORD">opaqueXmlSecret</variable><variable name="status">failed</variable></configuration>`,
			want:  `<configuration><variable name="DB_PASSWORD">[REDACTED]</variable><variable name="status">failed</variable></configuration>`,
		},
		{
			name:  "XML credential key attribute with text content",
			input: `<configuration><property key='pass&#x77;ord'>opaqueEntitySecret</property><property key='status'>failed</property></configuration>`,
			want:  `<configuration><property key='pass&#x77;ord'>[REDACTED]</property><property key='status'>failed</property></configuration>`,
		},
		{
			name:  "truncated XML credential element",
			input: `<settings><password>opaque-truncated-secret`,
			want:  `<settings><password>[REDACTED]`,
		},
		{
			name:  "truncated XML property list credential value",
			input: `<plist><dict><key>password</key><string>opaque-truncated-plist-secret`,
			want:  `<plist><dict><key>password</key><string>[REDACTED]`,
		},
		{
			name:  "TOML multiline basic string",
			input: "password = \"\"\"opaque-head\nopaque-tail\"\"\"\nstatus = \"failed\"",
			want:  "password = [REDACTED]\nstatus = \"failed\"",
		},
		{
			name:  "TOML multiline literal string",
			input: "password = '''opaque-head\nopaque-tail'''\nstatus = \"failed\"",
			want:  "password = [REDACTED]\nstatus = \"failed\"",
		},
		{
			name:  "TOML basic quoted credential key",
			input: `"asc_private_key_b64" = "opaque-private-key-material"`,
			want:  `"asc_private_key_b64" = [REDACTED]`,
		},
		{
			name:  "TOML literal quoted credential key with multiline value",
			input: "'password' = '''opaque-head\nopaque-tail'''\nstatus = \"failed\"",
			want:  "'password' = [REDACTED]\nstatus = \"failed\"",
		},
		{
			name: "TOML credential inline table",
			input: `password = { value = "opaque-inline-secret", nested = { label = "]" } }
status = "failed"`,
			want: `password = [REDACTED]
status = "failed"`,
		},
		{
			name: "TOML credential multiline array",
			input: `password = [
  "opaque-array-secret",
  { value = "opaque-nested-secret" },
]
status = "failed"`,
			want: `password = [REDACTED]
status = "failed"`,
		},
		{
			name:  "TOML escaped basic quoted credential key",
			input: `"pass\u0077ord" = "opaque-escaped-key-secret"`,
			want:  `"pass\u0077ord" = [REDACTED]`,
		},
		{
			name:  "TOML dotted escaped credential key",
			input: `credentials."pass\u0077ord" = "opaque-dotted-key-secret"`,
			want:  `credentials."pass\u0077ord" = [REDACTED]`,
		},
		{
			name:  "TOML sensitive parent dotted key",
			input: `password.value = "opaque-parent-secret"`,
			want:  `password.value = [REDACTED]`,
		},
		{
			name:  "TOML sensitive middle dotted key",
			input: `credentials.client_secret.value = "opaque-middle-secret"`,
			want:  `credentials.client_secret.value = [REDACTED]`,
		},
		{
			name:  "TOML quoted sensitive parent dotted key",
			input: `"pass\u0077ord".value = "opaque-quoted-parent-secret"`,
			want:  `"pass\u0077ord".value = [REDACTED]`,
		},
		{
			name:  "TOML sensitive table path",
			input: "[password]\nvalue = \"opaque-table-secret\"\n[metadata]\nvalue = \"public-context\"",
			want:  "[password]\nvalue = [REDACTED]\n[metadata]\nvalue = \"public-context\"",
		},
		{
			name:  "TOML sensitive array table path",
			input: "[[token]]\nvalue = \"opaque-array-table-secret\"",
			want:  "[[token]]\nvalue = [REDACTED]",
		},
	})
}

func TestRedactSensitiveTextPreservesUnterminatedTOMLLiteralKey(t *testing.T) {
	for _, input := range []string{"'", "'unterminated"} {
		got, changed := redactSensitiveText(input)
		if changed || got != input {
			t.Errorf("redactSensitiveText(%q) = %q, changed=%t; want unchanged", input, got, changed)
		}
	}
}
