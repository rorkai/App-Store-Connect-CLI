package snitch

import (
	"testing"
)

func TestRedactSensitiveTextYAMLPatterns(t *testing.T) {
	assertRedactionCases(t, []redactionCase{
		{
			name:  "Kubernetes environment credential name value pair",
			input: `{"name":"DB_PASSWORD","value":"opaqueAlphabeticSecret","valueFrom":null}`,
			want:  `{"name":"DB_PASSWORD","value":"[REDACTED]","valueFrom":null}`,
		},
		{
			name:  "escaped reversed Kubernetes environment credential name value pair",
			input: `deployment {\"value\":\"escapedAlphabeticSecret\",\"name\":\"API_TOKEN\"}`,
			want:  `deployment {\"value\":\"[REDACTED]\",\"name\":\"API_TOKEN\"}`,
		},
		{
			name:  "nested Kubernetes environment credential preserves diagnostic pair",
			input: `{"env":[{"name":"DB_PASSWORD","value":"nestedAlphabeticSecret"}],"diagnostic":{"name":"failure","value":"preserve this explanation"}}`,
			want:  `{"env":[{"name":"DB_PASSWORD","value":"[REDACTED]"}],"diagnostic":{"name":"failure","value":"preserve this explanation"}}`,
		},
		{
			name: "Kubernetes YAML environment credential name value pair",
			input: `env:
  - name: DB_PASSWORD
    value: opaqueAlphabeticSecret
diagnostic:
  name: failure
  value: preserve this explanation`,
			want: `env:
  - name: DB_PASSWORD
    value: [REDACTED]
diagnostic:
  name: failure
  value: preserve this explanation`,
		},
		{
			name: "reversed Kubernetes YAML environment credential name value pair",
			input: `env:
  - value: reversedAlphabeticSecret
    name: API_TOKEN`,
			want: `env:
  - value: [REDACTED]
    name: API_TOKEN`,
		},
		{
			name: "Kubernetes YAML block scalar environment credential name",
			input: `env:
  - name: |-
      DB_PASSWORD
    value: opaqueBlockNameSecret`,
			want: `env:
  - name: |-
      DB_PASSWORD
    value: [REDACTED]`,
		},
		{
			name: "Kubernetes YAML folded tagged block scalar environment credential name",
			input: `env:
  - name: !!str >-
      API_TOKEN
    value: opaqueFoldedBlockNameSecret`,
			want: `env:
  - name: !!str >-
      API_TOKEN
    value: [REDACTED]`,
		},
		{
			name: "Kubernetes YAML block scalar credential name with blank line",
			input: `env:
  - name: |-

      DB_PASSWORD
    value: opaqueBlankBlockNameSecret`,
			want: `env:
  - name: |-

      DB_PASSWORD
    value: [REDACTED]`,
		},
		{
			name:  "Kubernetes YAML flow environment credential name value pair",
			input: `env: [{value: flowAlphabeticSecret, name: DB_PASSWORD}]`,
			want:  `env: [{value: [REDACTED], name: DB_PASSWORD}]`,
		},
		{
			name: "Kubernetes YAML block environment credential preserves public sibling",
			input: `env:
  - name: DB_PASSWORD
    value: |-
      firstSecretLine
      secondSecretLine
  - name: PUBLIC_CONFIG
    value: keep-public`,
			want: `env:
  - name: DB_PASSWORD
    value: [REDACTED]
  - name: PUBLIC_CONFIG
    value: keep-public`,
		},
		{
			name:  "quoted Kubernetes YAML flow environment credential",
			input: `env: [{name: "API_TOKEN", value: "quotedAlphabeticSecret"}]`,
			want:  `env: [{name: "API_TOKEN", value: "[REDACTED]"}]`,
		},
		{
			name: "aliased Kubernetes YAML environment credential name",
			input: `credential: &credential DB_PASSWORD
env:
  - name: *credential
    value: opaqueAliasSecret`,
			want: `credential: &credential DB_PASSWORD
env:
  - name: *credential
    value: [REDACTED]`,
		},
		{
			name: "aliased Kubernetes YAML flow environment credential name",
			input: `credential: &credential API_TOKEN
env: [{name: *credential, value: opaqueFlowAliasSecret}]`,
			want: `credential: &credential API_TOKEN
env: [{name: *credential, value: [REDACTED]}]`,
		},
		{
			name:  "multiword plain yaml scalar",
			input: "password: correct horse battery staple\nstatus: failed",
			want:  "password: [REDACTED]\nstatus: failed",
		},
		{
			name:  "implicit YAML credential value after comment",
			input: "password:\n# context\n  opaque-secret\nstatus: failed",
			want:  "password: [REDACTED]\nstatus: failed",
		},
		{
			name:  "YAML block scalar hash prefixed content",
			input: "password: |\n  # opaque-secret\nstatus: failed",
			want:  "password: [REDACTED]\nstatus: failed",
		},
		{
			name:  "indentless YAML credential sequence",
			input: "password:\n- opaque-first-secret\n- opaque-second-secret\nstatus: failed",
			want:  "password: [REDACTED]\nstatus: failed",
		},
		{
			name: "Kubernetes Secret data keys",
			input: `apiVersion: v1
kind: Secret
data:
  tls.key: b3BhcXVlLXByaXZhdGUta2V5
  .dockerconfigjson: eyJhdXRocyI6eyJyZWdpc3RyeS5leGFtcGxlIjp7ImF1dGgiOiJvcGFxdWUifX19
status: failed`,
			want: `apiVersion: v1
kind: Secret
data:
  tls.key: [REDACTED]
  .dockerconfigjson: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret arbitrary data and stringData keys",
			input: `apiVersion: v1
kind: Secret
data: {config: b3BhcXVlLWNvbmZpZw==}
stringData:
  settings: opaque-kubernetes-string-data
status: failed`,
			want: `apiVersion: v1
kind: Secret
data: {config: [REDACTED]}
stringData:
  settings: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret block scalar kind",
			input: `apiVersion: v1
kind: |-
  Secret
data:
  config: opaqueBlockKindSecret
status: failed`,
			want: `apiVersion: v1
kind: |-
  Secret
data:
  config: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret folded tagged block scalar kind",
			input: `apiVersion: v1
kind: !!str >-
  Secret
stringData:
  config: opaqueFoldedBlockKindSecret
status: failed`,
			want: `apiVersion: v1
kind: !!str >-
  Secret
stringData:
  config: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret data before anchored block scalar kind",
			input: `apiVersion: v1
data:
  config: opaqueDataBeforeBlockKindSecret
kind: &secret-kind |2-
  Secret`,
			want: `apiVersion: v1
data:
  config: [REDACTED]
kind: &secret-kind |2-
  Secret`,
		},
		{
			name: "Kubernetes Secret aliased block scalar kind",
			input: `secretKind: &secret-kind |-
  Secret
kind: *secret-kind
data:
  config: opaqueAliasedBlockKindSecret`,
			want: `secretKind: &secret-kind |-
  Secret
kind: *secret-kind
data:
  config: [REDACTED]`,
		},
		{
			name: "commented Kubernetes YAML document start resets Secret state",
			input: `kind: Secret
data:
  token: opaque-secret
--- # next document
data:
  count: 42
kind: ConfigMap`,
			want: `kind: Secret
data:
  token: [REDACTED]
--- # next document
data:
  count: 42
kind: ConfigMap`,
		},
		{
			name: "commented Kubernetes YAML document end resets Secret state",
			input: `kind: Secret
data:
  token: opaque-secret
... # end document
data:
  count: 42`,
			want: `kind: Secret
data:
  token: [REDACTED]
... # end document
data:
  count: 42`,
		},
		{
			name: "Kubernetes Secret explicit mapping keys",
			input: `? kind
: Secret
? data
:
  config: opaque-explicit-secret`,
			want: `? kind
: Secret
? data
:
  config: [REDACTED]`,
		},
		{
			name: "Kubernetes Secret explicit flow data value",
			input: `? kind
: Secret
? data
: {config: opaque-explicit-flow-secret}`,
			want: `? kind
: Secret
? data
: {config: [REDACTED]}`,
		},
		{
			name: "Kubernetes Secret multiline explicit block scalar data key",
			input: `kind: Secret
data:
  ? >-
    config
  : opaque-multiline-explicit-secret`,
			want: `kind: Secret
data:
  ? >-
    config
  : [REDACTED]`,
		},
		{
			name: "Kubernetes Secret escaped YAML structural keys",
			input: `"k\u0069nd": Secret
"d\u0061ta":
  config: opaque-escaped-key-secret`,
			want: `"k\u0069nd": Secret
"d\u0061ta":
  config: [REDACTED]`,
		},
		{
			name: "Kubernetes Secret kind from inline YAML merge mapping",
			input: `<<: &defaults
  kind: Secret
data:
  config: opaque-merged-kind-secret`,
			want: `<<: &defaults
  kind: Secret
data:
  config: [REDACTED]`,
		},
		{
			name: "Kubernetes Secret kind from aliased YAML merge mapping",
			input: `defaults: &defaults
  kind: Secret
<<: *defaults
data:
  config: opaque-aliased-merge-secret`,
			want: `defaults: &defaults
  kind: Secret
<<: *defaults
data:
  config: [REDACTED]`,
		},
		{
			name: "Kubernetes Secret kind from flow YAML merge mapping",
			input: `defaults: &defaults {kind: Secret}
<<: [*defaults]
data:
  config: opaque-flow-merge-secret`,
			want: `defaults: &defaults {kind: Secret}
<<: [*defaults]
data:
  config: [REDACTED]`,
		},
		{
			name: "Kubernetes Secret data before YAML merge mapping",
			input: `data:
  config: opaque-merge-lookahead-secret
<<: &defaults
  kind: Secret`,
			want: `data:
  config: [REDACTED]
<<: &defaults
  kind: Secret`,
		},
		{
			name: "Kubernetes Secret list item arbitrary data key",
			input: `items:
- kind: Secret
  data:
    config: opaque-list-secret
- kind: ConfigMap
  data:
    config: public-config`,
			want: `items:
- kind: Secret
  data:
    config: [REDACTED]
- kind: ConfigMap
  data:
    config: public-config`,
		},
		{
			name: "Kubernetes Secret data before kind",
			input: `apiVersion: v1
data:
  config: opaque-order-secret
kind: Secret
status: failed`,
			want: `apiVersion: v1
data:
  config: [REDACTED]
kind: Secret
status: failed`,
		},
		{
			name: "Kubernetes Secret data before aliased kind",
			input: `secretKind: &secretKind Secret
data:
  config: opaque-alias-lookahead-secret
kind: *secretKind
status: failed`,
			want: `secretKind: &secretKind Secret
data:
  config: [REDACTED]
kind: *secretKind
status: failed`,
		},
		{
			name: "Kubernetes Secret tagged kind",
			input: `apiVersion: v1
kind: !!str Secret
data:
  config: opaque-tagged-secret
status: failed`,
			want: `apiVersion: v1
kind: !!str Secret
data:
  config: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret tagged structural keys",
			input: `apiVersion: v1
!!str kind: Secret
!!str data:
  config: opaque-tagged-key-secret
status: failed`,
			want: `apiVersion: v1
!!str kind: Secret
!!str data:
  config: [REDACTED]
status: failed`,
		},
		{
			name:  "Kubernetes Secret tagged flow structural keys",
			input: `{!!str kind: Secret, !!str data: {config: opaque-tagged-flow-key-secret}, status: failed}`,
			want:  `{!!str kind: Secret, !!str data: {config: [REDACTED]}, status: failed}`,
		},
		{
			name:  "Kubernetes Secret flow root",
			input: `{apiVersion: v1, data: {config: opaque-flow-secret}, kind: Secret, status: failed}`,
			want:  `{apiVersion: v1, data: {config: [REDACTED]}, kind: Secret, status: failed}`,
		},
		{
			name:  "Kubernetes Secret multiline flow root",
			input: "{kind: Secret,\ndata: {config: opaque-multiline-flow-secret},\nstatus: failed}",
			want:  "{kind: Secret,\ndata: {config: [REDACTED]},\nstatus: failed}",
		},
		{
			name:  "Kubernetes Secret multiline flow comment",
			input: "{kind: Secret, # public comment\n data: {config: opaque-flow-comment-secret}}",
			want:  "{kind: Secret, # public comment\n data: {config: [REDACTED]}}",
		},
		{
			name: "Kubernetes Secret anchored kind",
			input: `kind: &secret-kind Secret
data:
  config: opaque-anchor-kind-secret`,
			want: `kind: &secret-kind Secret
data:
  config: [REDACTED]`,
		},
		{
			name: "Kubernetes Secret aliased kind",
			input: `secretKind: &secretKind Secret
kind: *secretKind
data:
  config: opaque-aliased-kind-secret
status: failed`,
			want: `secretKind: &secretKind Secret
kind: *secretKind
data:
  config: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret aliased data value",
			input: `kind: Secret
metadata:
  annotations:
    source: &secretValue opaque-anchored-data-secret
data:
  config: *secretValue
status: failed`,
			want: `kind: Secret
metadata:
  annotations:
    source: &secretValue [REDACTED]
data:
  config: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret aliased multiline data value",
			input: `kind: Secret
metadata:
  annotations:
    source: &secretValue "opaque-anchor-head
      opaque-anchor-tail-secret"
data:
  config: *secretValue
status: failed`,
			want: `kind: Secret
metadata:
  annotations:
    source: &secretValue [REDACTED]
data:
  config: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret aliased data mapping",
			input: `secretData: &secretData
  config: opaque-anchored-mapping-secret
kind: Secret
data: *secretData
status: failed`,
			want: `secretData: &secretData [REDACTED]
kind: Secret
data: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret flow data alias",
			input: `kind: Secret
metadata:
  annotations:
    source: &secretValue opaque-flow-alias-secret
data: {config: *secretValue}
status: failed`,
			want: `kind: Secret
metadata:
  annotations:
    source: &secretValue [REDACTED]
data: {config: [REDACTED]}
status: failed`,
		},
		{
			name: "Kubernetes Secret multiline quoted data scalar",
			input: `kind: Secret
data:
  config: "opaque-head
    opaque-tail-secret"
status: failed`,
			want: `kind: Secret
data:
  config: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret multiline single quoted data scalar",
			input: `kind: Secret
data:
  config: 'opaque-head
    opaque-tail-secret'
status: failed`,
			want: `kind: Secret
data:
  config: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret multiline plain data scalar",
			input: `kind: Secret
data:
  config: opaque-head
    opaque-tail-secret
status: failed`,
			want: `kind: Secret
data:
  config: [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret tagged data container",
			input: `kind: Secret
data: !!map
  config: opaque-map-tag-secret`,
			want: `kind: Secret
data: !!map
  config: [REDACTED]`,
		},
		{
			name: "Kubernetes Secret explicit data child",
			input: `kind: Secret
data:
  ? config
  : opaque-explicit-data-secret
status: failed`,
			want: `kind: Secret
data:
  ? config
  : [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret tagged explicit stringData child block scalar",
			input: `kind: Secret
stringData:
  ? !!str config
  : |
    opaque-explicit-head
    opaque-explicit-tail
status: failed`,
			want: `kind: Secret
stringData:
  ? !!str config
  : [REDACTED]
    [REDACTED]
    [REDACTED]
status: failed`,
		},
		{
			name: "Kubernetes Secret multiline data flow map",
			input: `apiVersion: v1
kind: Secret
data: {
  config: opaque-multiline-data-flow-secret
}
status: failed`,
			want: `apiVersion: v1
kind: Secret
data: {
  config: [REDACTED]
}
status: failed`,
		},
		{
			name: "Kubernetes Secret list data before kind",
			input: `items:
- data:
    config: opaque-list-order-secret
  kind: Secret
- kind: ConfigMap
  data:
    config: public-config`,
			want: `items:
- data:
    config: [REDACTED]
  kind: Secret
- kind: ConfigMap
  data:
    config: public-config`,
		},
		{
			name:  "Kubernetes Secret JSON data keys",
			input: `{"apiVersion":"v1","kind":"Secret","data":{"tls.key":"b3BhcXVlLXByaXZhdGUta2V5",".dockerconfigjson":"eyJhdXRocyI6eyJyZWdpc3RyeS5leGFtcGxlIjp7ImF1dGgiOiJvcGFxdWUifX19"},"status":"failed"}`,
			want:  `{"apiVersion":"v1","kind":"Secret","data":{"tls.key":"[REDACTED]",".dockerconfigjson":"[REDACTED]"},"status":"failed"}`,
		},
		{
			name:  "Kubernetes Secret JSON arbitrary data and stringData keys",
			input: `{"apiVersion":"v1","kind":"Secret","data":{"config":"opaque-json-config"},"stringData":{"settings":"opaque-json-string-data"},"status":"failed"}`,
			want:  `{"apiVersion":"v1","kind":"Secret","data":{"config":"[REDACTED]"},"stringData":{"settings":"[REDACTED]"},"status":"failed"}`,
		},
		{
			name:  "Kubernetes Secret escaped JSON arbitrary data key",
			input: `trace {\"kind\":\"Secret\",\"data\":{\"config\":\"opaque-escaped-secret\"}}`,
			want:  `trace {\"kind\":\"Secret\",\"data\":{\"config\":\"[REDACTED]\"}}`,
		},
		{
			name:  "Kubernetes Secret unicode escaped JSON kind key",
			input: `{"\u006b\u0069\u006e\u0064":"Secret","data":{"config":"opaque-unicode-kind-secret"}}`,
			want:  `{"\u006b\u0069\u006e\u0064":"Secret","data":{"config":"[REDACTED]"}}`,
		},
		{
			name:  "Kubernetes Secret unicode escaped JSON data key",
			input: `{"kind":"Secret","\u0064\u0061\u0074\u0061":{"config":"opaque-unicode-data-secret"}}`,
			want:  `{"kind":"Secret","\u0064\u0061\u0074\u0061":{"config":"[REDACTED]"}}`,
		},
		{
			name:  "Kubernetes Secret truncated JSON arbitrary data key",
			input: `{"kind":"Secret","data":{"config":"opaque-truncated-secret"`,
			want:  `{"kind":"Secret","data":{"config":"[REDACTED]"`,
		},
		{
			name:  "Kubernetes Secret truncated escaped JSON arbitrary data key",
			input: `{\"kind\":\"Secret\",\"data\":{\"config\":\"opaque-truncated-escaped-secret\"`,
			want:  `{\"kind\":\"Secret\",\"data\":{\"config\":\"[REDACTED]\"`,
		},
		{
			name:  "Kubernetes Secret unterminated JSON string",
			input: `{"kind":"Secret","data":{"config":"opaque-unterminated-secret`,
			want:  `{"kind":"Secret","data":{"config":"[REDACTED]"`,
		},
		{
			name:  "Kubernetes Secret unterminated escaped JSON string",
			input: `{\"kind\":\"Secret\",\"data\":{\"config\":\"opaque-unterminated-escaped-secret`,
			want:  `{\"kind\":\"Secret\",\"data\":{\"config\":\"[REDACTED]\"`,
		},
		{
			name:  "Kubernetes Secret truncated non-string JSON value",
			input: `{"kind":"Secret","data":{"config":opaque-truncated-nonstring-secret`,
			want:  `{"kind":"Secret","data":{"config":"[REDACTED]"`,
		},
		{
			name: "YAML escaped double quoted credential key block scalar",
			input: `"pass\u0077ord": |
  opaque-yaml-key-secret
status: failed`,
			want: `"pass\u0077ord": [REDACTED]
status: failed`,
		},
		{
			name:  "multiline plain yaml scalar preserves sibling",
			input: "response:\n  password: opaque-first\n    opaque-second\n  status: failed",
			want:  "response:\n  password: [REDACTED]\n  status: failed",
		},
		{
			name:  "YAML single quoted scalar with doubled quote",
			input: "password: 'super''sensitive'\nstatus: failed",
			want:  "password: [REDACTED]\nstatus: failed",
		},
		{
			name:  "YAML explicit credential key",
			input: "? password\n: opaque-explicit-secret\nstatus: failed",
			want:  "? password\n: [REDACTED]\nstatus: failed",
		},
		{
			name:  "YAML explicit credential key with intervening comments",
			input: "? password\n# context\n\n: opaque-explicit-secret\nstatus: failed",
			want:  "? password\n# context\n\n: [REDACTED]\nstatus: failed",
		},
		{
			name:  "tagged YAML explicit credential key",
			input: "? !!str password\n: opaque-tagged-explicit-secret\nstatus: failed",
			want:  "? !!str password\n: [REDACTED]\nstatus: failed",
		},
		{
			name:  "quoted YAML explicit credential block scalar",
			input: "response:\n  ? \"password\"\n  : |\n    opaque-explicit-secret\n  status: failed",
			want:  "response:\n  ? \"password\"\n  : [REDACTED]\n  status: failed",
		},
		{
			name:  "sequence YAML explicit credential flow value",
			input: "items:\n  - ? token\n    : [first-secret,\n      second-secret]\n    status: failed",
			want:  "items:\n  - ? token\n    : [REDACTED]\n    status: failed",
		},
		{
			name:  "YAML credential alias definition",
			input: "shared: &credential opaque-secret\npassword: *credential\nstatus: failed",
			want:  "shared: &credential [REDACTED]\npassword: [REDACTED]\nstatus: failed",
		},
		{
			name:  "YAML credential alias block definition",
			input: "shared: &credential\n  value: opaque-secret\n  type: bearer\npassword: *credential\nstatus: failed",
			want:  "shared: &credential [REDACTED]\npassword: [REDACTED]\nstatus: failed",
		},
		{
			name:  "YAML credential alias mapping key",
			input: "key: &s api_key\n*s: opaque-api-key\nstatus: failed",
			want:  "key: &s api_key\n*s: [REDACTED]\nstatus: failed",
		},
		{
			name:  "YAML credential alias flow mapping key",
			input: "key: &s client_secret\n*s: [first-secret,\n  second-secret]\nstatus: failed",
			want:  "key: &s client_secret\n*s: [REDACTED]\nstatus: failed",
		},
		{
			name:  "YAML explicit credential alias mapping key",
			input: "key: &s token\n? *s\n: opaque-token\nstatus: failed",
			want:  "key: &s token\n? *s\n: [REDACTED]\nstatus: failed",
		},
		{
			name:  "keytool new password through env wrapper",
			input: "env PROFILE=release /usr/bin/keytool -keypasswd -storepass old-store -keypass old-key -new \\\n  new-key -alias signing",
			want:  "env PROFILE=release /usr/bin/keytool -keypasswd -storepass [REDACTED] -keypass [REDACTED] -new \\\n  [REDACTED] -alias signing",
		},
		{
			name:  "jarsigner keystore and key passwords",
			input: `jarsigner -storepass opaque-store-secret -keypass opaque-key-secret signed.jar alias`,
			want:  `jarsigner -storepass [REDACTED] -keypass [REDACTED] signed.jar alias`,
		},
		{
			name:  "Windows jarsigner password sources through wrapper",
			input: `sudo -u build C:\Java\bin\jarsigner.exe -storepass:env STORE_PASSWORD -keypass:file key-password.txt signed.jar alias`,
			want:  `sudo -u build C:\Java\bin\jarsigner.exe -storepass:env [REDACTED] -keypass:file [REDACTED] signed.jar alias`,
		},
		{
			name:  "mixed-separator Windows jarsigner path",
			input: `C:/Java/bin\jarsigner.exe -storepass opaque-store-secret signed.jar alias`,
			want:  `C:/Java/bin\jarsigner.exe -storepass [REDACTED] signed.jar alias`,
		},
		{
			name:  "relative Windows jarsigner path",
			input: `bin\jarsigner.exe -storepass opaque-store-secret signed.jar alias`,
			want:  `bin\jarsigner.exe -storepass [REDACTED] signed.jar alias`,
		},
		{
			name:  "drive-relative Windows jarsigner path",
			input: `C:Java\bin\jarsigner.exe -storepass opaque-store-secret signed.jar alias`,
			want:  `C:Java\bin\jarsigner.exe -storepass [REDACTED] signed.jar alias`,
		},
		{
			name:  "jarsigner passwords through shell command string",
			input: `bash -c 'jarsigner -storepass opaque-store-secret -keypass=opaque-key-secret signed.jar alias'`,
			want:  `bash -c 'jarsigner -storepass [REDACTED] -keypass=[REDACTED] signed.jar alias'`,
		},
		{
			name:  "YAML literal secret block",
			input: "client_secret: |\n  super\n  sensitive\nstatus: failed",
			want:  "client_secret: [REDACTED]\nstatus: failed",
		},
		{
			name:  "tagged YAML credential key",
			input: `!!str password: opaque-tagged-key-secret`,
			want:  `!!str password: [REDACTED]`,
		},
		{
			name:  "anchored YAML credential key",
			input: `&credential password: opaque-anchored-key-secret`,
			want:  `&credential password: [REDACTED]`,
		},
		{
			name: "sequence tagged quoted YAML credential key",
			input: `items:
  - !!str "password": "opaque tagged quoted key secret"`,
			want: `items:
  - !!str "password": "[REDACTED]"`,
		},
		{
			name:  "tagged escaped YAML credential key",
			input: `!!str "pass\u0077ord": opaque-tagged-escaped-key-secret`,
			want:  `!!str "pass\u0077ord": [REDACTED]`,
		},
		{
			name:  "tagged YAML credential key block scalar",
			input: "!!str password: |\n  opaque-tagged-key-head\n  opaque-tagged-key-tail\nstatus: failed",
			want:  "!!str password: [REDACTED]\nstatus: failed",
		},
		{
			name:  "tagged YAML credential key flow value",
			input: `!!str password: {nested: opaque-tagged-key-secret, status: failed}`,
			want:  `!!str password: [REDACTED]`,
		},
		{
			name:  "tagged YAML credential alias",
			input: "source: &credential opaque-tagged-alias-secret\n!!str password: *credential",
			want:  "source: &credential [REDACTED]\n!!str password: [REDACTED]",
		},
		{
			name:  "tagged YAML credential key in flow object",
			input: `{!!str password: opaque-tagged-flow-key-secret, status: failed}`,
			want:  `{!!str password: [REDACTED], status: failed}`,
		},
		{
			name:  "YAML sequence literal secret block",
			input: "items:\n  - password: |\n      super\n      sensitive\nstatus: failed",
			want:  "items:\n  - password: [REDACTED]\nstatus: failed",
		},
		{
			name:  "YAML flow sequence credential",
			input: "password: [first-secret, second-secret]\nstatus: failed",
			want:  "password: [REDACTED]\nstatus: failed",
		},
		{
			name:  "nested single-line YAML flow sequence credential",
			input: "password: [first-secret, [second-secret], third-secret]\nstatus: failed",
			want:  "password: [REDACTED]\nstatus: failed",
		},
		{
			name:  "quoted first nested YAML flow under single quoted key",
			input: "'password': [\"first-secret\", [second-secret], third-secret]\nstatus: failed",
			want:  "'password': [REDACTED]\nstatus: failed",
		},
		{
			name:  "nested single-line YAML flow mapping credential",
			input: "token: {type: bearer, nested: {value: opaque-secret}, tail: preserved}\nstatus: failed",
			want:  "token: [REDACTED]\nstatus: failed",
		},
		{
			name:  "quoted YAML flow sequence credential",
			input: "\"password\": [first-secret, second-secret]\nstatus: failed",
			want:  "\"password\": [REDACTED]\nstatus: failed",
		},
		{
			name:  "multiline YAML flow sequence credential",
			input: "password: [first-secret,\n  second-secret]\nstatus: failed",
			want:  "password: [REDACTED]\nstatus: failed",
		},
		{
			name:  "quoted first multiline YAML flow sequence credential",
			input: "password: [\n  \"opaque-first\",\n  \"opaque-second\"\n]\nstatus: failed",
			want:  "password: [REDACTED]\nstatus: failed",
		},
		{
			name:  "multiline YAML flow mapping credential",
			input: "token: {type: bearer,\n  value: opaque-secret}\nstatus: failed",
			want:  "token: [REDACTED]\nstatus: failed",
		},
		{
			name:  "YAML block mapping credential",
			input: "token:\n  type: bearer\n  value: opaque-secret\nstatus: failed",
			want:  "token: [REDACTED]\nstatus: failed",
		},
		{
			name:  "nested YAML block mapping preserves sibling field",
			input: "response:\n  token:\n    type: bearer\n    value: opaque-secret\n  status: failed",
			want:  "response:\n  token: [REDACTED]\n  status: failed",
		},
		{
			name:  "quoted YAML block mapping credential",
			input: "response:\n  \"password\":\n    value: quoted-map-secret\n  status: failed",
			want:  "response:\n  \"password\": [REDACTED]\n  status: failed",
		},
		{
			name:  "anchored YAML block mapping credential",
			input: "response:\n  token: &auth\n    value: anchored-map-secret\n  status: failed",
			want:  "response:\n  token: [REDACTED]\n  status: failed",
		},
		{
			name:  "tagged YAML block mapping credential",
			input: "response:\n  token: !credential\n    value: tagged-map-secret\n  status: failed",
			want:  "response:\n  token: [REDACTED]\n  status: failed",
		},
		{
			name:  "sequence YAML block mapping preserves sibling field",
			input: "items:\n  - token:\n      value: opaque-secret\n    status: failed",
			want:  "items:\n  - token: [REDACTED]\n    status: failed",
		},
		{
			name:  "nested YAML block scalar preserves sibling field",
			input: "response:\n  client_secret: |\n    opaque-secret\n  status: failed",
			want:  "response:\n  client_secret: [REDACTED]\n  status: failed",
		},
		{
			name:  "quoted YAML block scalar with quoted content",
			input: "response:\n  \"password\": |\n    \"opaque-secret\"\n  status: failed",
			want:  "response:\n  \"password\": [REDACTED]\n  status: failed",
		},
		{
			name:  "anchored YAML block scalar",
			input: "response:\n  password: &credential |\n    opaque-secret\n  status: failed",
			want:  "response:\n  password: [REDACTED]\n  status: failed",
		},
		{
			name:  "tagged YAML block scalar",
			input: "response:\n  password: !!str |\n    opaque-secret\n  status: failed",
			want:  "response:\n  password: [REDACTED]\n  status: failed",
		},
		{
			name:  "YAML folded base64 private key block",
			input: "private_key_b64: >- # encoded key\n  c3VwZXI=\n\n  c2VjcmV0\nnext: preserved",
			want:  "private_key_b64: [REDACTED]\nnext: preserved",
		},
		{
			name:  "kubeconfig client key data",
			input: "client-key-data: b3BhcXVlLXByaXZhdGUta2V5\nclient-certificate-data: public-certificate",
			want:  "client-key-data: [REDACTED]\nclient-certificate-data: public-certificate",
		},
		{
			name:  "aliased value of a named credential",
			input: "source: &shared DEMO_VALUE\nother: &mode fast\nenv:\n  - name: API_TOKEN\n    value: *shared\n  - name: MODE\n    value: *mode",
			want:  "source: &shared [REDACTED]\nother: &mode fast\nenv:\n  - name: API_TOKEN\n    value: [REDACTED]\n  - name: MODE\n    value: *mode",
		},
		{
			name:  "aliased value of a named credential in a flow mapping",
			input: "source: !!str &shared DEMO_VALUE\nenv:\n  - {name: API_TOKEN, value: *shared}",
			want:  "source: !!str &shared [REDACTED]\nenv:\n  - {name: API_TOKEN, value: [REDACTED]}",
		},
		{
			name:  "aliased credentials in a flow mapping",
			input: "a: &a DEMO_VALUE\nb: &b DEMO_VALUE\nenv: {API_TOKEN: *a, PASSWORD: *b}",
			want:  "a: &a [REDACTED]\nb: &b [REDACTED]\nenv: {API_TOKEN: [REDACTED], PASSWORD: [REDACTED]}",
		},
		{
			name:  "value of a named credential on the next line",
			input: "- name: API_TOKEN\n  value:\n    DEMO_VALUE\n  other: plain",
			want:  "- name: API_TOKEN\n  value: [REDACTED]\n  other: plain",
		},
		{
			name:  "Kubernetes Secret block scalar that starts with a number sign",
			input: "kind: Secret\nstringData:\n  config: |\n    #DEMO_VALUE\n  # comment\nstatus: failed",
			want:  "kind: Secret\nstringData:\n  config: [REDACTED]\n    [REDACTED]\n  # comment\nstatus: failed",
		},
		{
			name:  "alias of a named credential on the next line",
			input: "source: &shared DEMO_VALUE\nenv:\n  - name: API_TOKEN\n    value: # shared\n      *shared",
			want:  "source: &shared [REDACTED]\nenv:\n  - name: API_TOKEN\n    value: [REDACTED]\n",
		},
		{
			name:  "comment between a named credential and its value",
			input: "- name: API_TOKEN\n  value:\n  # comment\n    DEMO_VALUE\n  other: plain",
			want:  "- name: API_TOKEN\n  value: [REDACTED]\n  # comment\n  other: plain",
		},
		{
			name:  "comments between Kubernetes Secret keys, aliases and values",
			input: "source: &shared DEMO_VALUE\n---\nkind: Secret\nlabels: &shared DEMO_VALUE\nstringData:\n  config: # generated\n    DEMO_VALUE\n  other:\n    *shared\nstatus: failed",
			want:  "source: &shared DEMO_VALUE\n---\nkind: Secret\nlabels: &shared [REDACTED]\nstringData:\n  config: # generated\n    [REDACTED]\n  other:\n    [REDACTED]\nstatus: failed",
		},
		{
			name:  "aliased credential with its value and anchor on later lines",
			input: "source:\n  &shared\n  # comment\n  DEMO_VALUE\nenv:\n  API_TOKEN:\n    *shared\nstatus: failed",
			want:  "source:\n  &shared [REDACTED]\nenv:\n  API_TOKEN: [REDACTED]\nstatus: failed",
		},
		{
			name:  "anchors in flow collections keep their siblings",
			input: "defaults: {source: &shared DEMO_VALUE, mode: fast, more: [&other \"DEMO_VALUE\", plain]}\nenv:\n  - {name: API_TOKEN, value: *shared}\n  - PASSWORD: *other",
			want:  "defaults: {source: &shared [REDACTED], mode: fast, more: [&other [REDACTED], plain]}\nenv:\n  - {name: API_TOKEN, value: [REDACTED]}\n  - PASSWORD: *other",
		},
		{
			name:  "credential aliases stay within their document",
			input: "source: &shared plain\n---\nsource: &shared DEMO_VALUE\nenv: {API_TOKEN: *shared}",
			want:  "source: &shared plain\n---\nsource: &shared [REDACTED]\nenv: {API_TOKEN: [REDACTED]}",
		},
		{
			name:  "indented document marker inside an aliased scalar",
			input: "source: &shared |\n  first\n  ---\n  DEMO_VALUE\npassword: *shared\nstatus: failed",
			want:  "source: &shared [REDACTED]\npassword: [REDACTED]\nstatus: failed",
		},
		{
			name:  "indented document marker inside a Kubernetes Secret scalar",
			input: "stringData:\n  config: |\n    first\n    ---\n    DEMO_VALUE\nkind: Secret",
			want:  "stringData:\n  config: [REDACTED]\n    [REDACTED]\n    [REDACTED]\n    [REDACTED]\nkind: Secret",
		},
		{
			name:  "commented alias in a flow mapping",
			input: "source: &shared DEMO_VALUE\nenv: {name: API_TOKEN, value: *shared # reused\n}",
			want:  "source: &shared [REDACTED]\nenv: {name: API_TOKEN, value: [REDACTED]\n}",
		},
		{
			name:  "Kubernetes Secret alias of an anchor below its key",
			input: "kind: Secret\nmetadata:\n  source:\n    &shared DEMO_VALUE\nstringData:\n  config:\n    *shared\nstatus: failed",
			want:  "kind: Secret\nmetadata:\n  source:\n    &shared [REDACTED]\nstringData:\n  config:\n    [REDACTED]\nstatus: failed",
		},
		{
			name:  "aliased anchor behind a closed flow collection",
			input: "defaults: {flags: [one], source: &shared DEMO_VALUE, mode: fast}\npassword: *shared",
			want:  "defaults: {flags: [one], source: &shared [REDACTED], mode: fast}\npassword: [REDACTED]",
		},
		{
			name:  "Kubernetes Secret value on the next line",
			input: "kind: Secret\nstringData:\n  config:\n    DEMO_VALUE\n  tagged: !!str\n    DEMO_VALUE\nstatus: failed",
			want:  "kind: Secret\nstringData:\n  config:\n    [REDACTED]\n  tagged: [REDACTED]\n    [REDACTED]\nstatus: failed",
		},
	})
}

func TestRedactSensitiveTextPreservesSimilarKubernetesDataKeys(t *testing.T) {
	assertRedactSensitiveTextUnchanged(t,
		"tls.keyUsage: digital signature\n.dockerconfigjson.backup: public metadata",
		"apiVersion: v1\nkind: ConfigMap\ndata: {config: public-config}\nstringData:\n  settings: public-settings",
		"apiVersion: v1\nkind: >-\n  Con\n  figMap\ndata:\n  config: public-config",
		"apiVersion: v1\nkind: |-\n  ConfigMap\ndata:\n  config: public-config",
		`{"apiVersion":"v1","kind":"ConfigMap","data":{"config":"public-config"},"stringData":{"settings":"public-settings"}}`,
		"data:\n  config: public-config\n# ---\nkind: ConfigMap",
		"items:\n- data:\n    config: public-config\n- kind: Secret",
		`message: "{kind: Secret, data: {config: public-diagnostic}}"`,
		"secretRef:\n  kind: Secret\nstatus:\n  data:\n    count: 42",
		"data:\n  count: 42\n... # end document\nkind: Secret",
		"? kind\n: ConfigMap\n? data\n:\n  config: public-config",
		`"k\u0069nd": ConfigMap
"d\u0061ta":
  config: public-config`,
		"<<: &defaults\n  kind: ConfigMap\ndata:\n  config: public-config",
		"defaults: &defaults {kind: ConfigMap}\n<<: [*defaults]\ndata:\n  config: public-config",
		"kind: ConfigMap\n<<: &defaults\n  kind: Secret\ndata:\n  config: public-config",
		"data:\n  config: public-config\n<<: &defaults\n  kind: Secret\nkind: ConfigMap",
	)
}
