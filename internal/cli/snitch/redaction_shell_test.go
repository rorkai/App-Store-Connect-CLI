package snitch

import (
	"strings"
	"testing"
)

func TestRedactSensitiveTextShellPatterns(t *testing.T) {
	assertRedactionCases(t, []redactionCase{
		{
			name:  "shell assignment",
			input: `command CLIENT_SECRET="super secret value" --verbose`,
			want:  "command CLIENT_SECRET=[REDACTED] --verbose",
		},
		{
			name:  "backtick command substitution in secret flag",
			input: "asc deploy --password `printf supersecret` --verbose",
			want:  `asc deploy --password [REDACTED] --verbose`,
		},
		{
			name:  "multiline backtick command substitution in secret flag",
			input: "asc signing sync push --password `printf '%s' 'opaque-head\nopaque-tail'` --verbose",
			want:  `asc signing sync push --password [REDACTED] --verbose`,
		},
		{
			name:  "dollar command substitution in secret flag",
			input: `asc deploy --password $(printf supersecret) --verbose`,
			want:  `asc deploy --password [REDACTED] --verbose`,
		},
		{
			name:  "nested dollar command substitution in secret flag",
			input: `asc deploy --password $(printf %s $(printf prefix) nested-super-secret) --verbose`,
			want:  `asc deploy --password [REDACTED] --verbose`,
		},
		{
			name:  "fish command substitution in secret flag",
			input: `asc signing sync --password (printf opaque-secret) --verbose`,
			want:  `asc signing sync --password [REDACTED] --verbose`,
		},
		{
			name:  "nested fish command substitution in secret flag",
			input: `asc signing sync --password (printf %s (printf prefix) nested-super-secret) --verbose`,
			want:  `asc signing sync --password [REDACTED] --verbose`,
		},
		{
			name:  "boolean secret marker with quoted executable",
			input: `"asc" web xcode-cloud env-vars set --value s3cret --secret=true`,
			want:  `"asc" web xcode-cloud env-vars set --value [REDACTED] --secret=true`,
		},
		{
			name:  "multi-command shrinking secret keeps subsequent command in scope",
			input: "tool --token very-long-first-secret-value-that-shrinks; tool --token second-secret-value",
			want:  "tool --token [REDACTED]; tool --token [REDACTED]",
		},
		{
			name:  "token piped to a login command",
			input: `$ echo -n DEMO_VALUE | asc cloudkit auth login --type user --token-stdin; echo done`,
			want:  `$ echo -n [REDACTED] | asc cloudkit auth login --type user --token-stdin; echo done`,
		},
		{
			name:  "token piped through a filter across lines",
			input: "printf '%s' DEMO_VALUE |\n  tr -d '\\n' | asc cloudkit auth login --token-stdin\necho done",
			want:  "printf '%s' [REDACTED] |\n  tr -d '\\n' | asc cloudkit auth login --token-stdin\necho done",
		},
		{
			name:  "PowerShell string piped to a login command",
			input: `"DEMO_VALUE" | docker login --username user --password-stdin`,
			want:  `[REDACTED] | docker login --username user --password-stdin`,
		},
		{
			name:  "secret Xcode Cloud value piped to stdin",
			input: `echo DEMO_VALUE | asc web xcode-cloud env-vars set --name FLAG --value-stdin --secret`,
			want:  `echo [REDACTED] | asc web xcode-cloud env-vars set --name FLAG --value-stdin --secret`,
		},
		{
			name:  "token in a here-string",
			input: `asc cloudkit auth login --token-stdin <<< "DEMO_VALUE" --type user`,
			want:  `asc cloudkit auth login --token-stdin <<< [REDACTED] --type user`,
		},
		{
			name:  "token from a literal command substitution",
			input: "echo \"$(printf %s DEMO_VALUE)\" | asc cloudkit auth login --token-stdin",
			want:  "echo [REDACTED] | asc cloudkit auth login --token-stdin",
		},
		{
			name:  "token in an adjacent here-string",
			input: "asc cloudkit auth login --token-stdin<<<\"DEMO_VALUE\"",
			want:  "asc cloudkit auth login --token-stdin<<<[REDACTED]",
		},
		{
			name:  "token in an adjacent here-document",
			input: "asc cloudkit auth login --token-stdin<<EOF\nDEMO_VALUE\nEOF",
			want:  "asc cloudkit auth login --token-stdin<<EOF\n[REDACTED]\nEOF",
		},
		{
			name:  "explicit boolean stdin flags",
			input: "echo DEMO_VALUE | asc web xcode-cloud env-vars set --name FLAG --value-stdin=true --secret=true",
			want:  "echo [REDACTED] | asc web xcode-cloud env-vars set --name FLAG --value-stdin=true --secret=true",
		},
		{
			name:  "here-documents on a compound command line",
			input: "cat <<A && asc cloudkit auth login --token-stdin <<'END-INPUT' && echo done\nplain\nA\nDEMO_VALUE\nEND-INPUT\necho \"DEMO_VALUE\" | asc cloudkit auth login --token-stdin\necho done",
			want:  "cat <<A && asc cloudkit auth login --token-stdin <<'END-INPUT' && echo done\nplain\nA\n[REDACTED]\nEND-INPUT\necho [REDACTED] | asc cloudkit auth login --token-stdin\necho done",
		},
		{
			name:  "here-document before the rest of the pipeline",
			input: "cat <<EOF |\nDEMO_VALUE\nEOF\nasc cloudkit auth login --token-stdin",
			want:  "cat <<EOF |\n[REDACTED]\nEOF\nasc cloudkit auth login --token-stdin",
		},
		{
			name:  "grouped commands piped to a login command",
			input: "{ echo DEMO_VALUE; } | asc cloudkit auth login --token-stdin",
			want:  "{ echo [REDACTED] | asc cloudkit auth login --token-stdin",
		},
		{
			name:  "token in a process substitution",
			input: "asc cloudkit auth login --token-stdin < <(echo DEMO_VALUE)",
			want:  "asc cloudkit auth login --token-stdin < <([REDACTED])",
		},
		{
			name:  "piped token after an apostrophe in prose",
			input: "It doesn't work:\necho DEMO_VALUE | asc cloudkit auth login --token-stdin",
			want:  "It doesn't work:\necho [REDACTED] | asc cloudkit auth login --token-stdin",
		},
		{
			name:  "piped token behind a descriptor redirection",
			input: "printf '%s' DEMO_VALUE 2>&1 | asc cloudkit auth login --token-stdin",
			want:  "printf '%s' [REDACTED] | asc cloudkit auth login --token-stdin",
		},
		{
			name:  "here-string on a continued line",
			input: "asc cloudkit auth login --token-stdin <<< \\\n  DEMO_VALUE",
			want:  "asc cloudkit auth login --token-stdin <<< \\\n  [REDACTED]",
		},
		{
			name:  "quoted here-document with a dollar sign",
			input: "cat <<'EOF' | asc cloudkit auth login --token-stdin\n$DEMO_VALUE\nEOF",
			want:  "cat <<'EOF' | asc cloudkit auth login --token-stdin\n[REDACTED]\nEOF",
		},
		{
			name:  "braces in a grouped literal",
			input: "{ printf '%s' 'DEMO{VALUE}'; } | asc cloudkit auth login --token-stdin",
			want:  "{ printf '%s' [REDACTED] | asc cloudkit auth login --token-stdin",
		},
		{
			name:  "compound command across lines",
			input: "for i in 1; do\n  echo DEMO_VALUE\ndone | asc cloudkit auth login --token-stdin\necho done",
			want:  "for i in 1; do\n  echo [REDACTED] | asc cloudkit auth login --token-stdin\necho done",
		},
		{
			name:  "token in a here-document",
			input: "cat <<'EOF' | asc cloudkit auth login --token-stdin\nDEMO_VALUE\nEOF\necho done",
			want:  "cat <<'EOF' | asc cloudkit auth login --token-stdin\n[REDACTED]\nEOF\necho done",
		},
	})
}

func TestRedactSensitiveTextDeeplyNestedShellCommands(t *testing.T) {
	input := strings.Repeat("$( ", 12) + "docker login -popaque-deep-secret registry.example" + strings.Repeat(" )", 12)
	got, changed := redactSensitiveText(input)
	if !changed || strings.Contains(got, "opaque-deep-secret") || !strings.Contains(got, redactionMarker) {
		t.Fatalf("redactSensitiveText() = %q, changed=%t; want nested secret redacted", got, changed)
	}
	gotAgain, changedAgain := redactSensitiveText(got)
	if changedAgain || gotAgain != got {
		t.Fatalf("redaction is not idempotent: second result %q, changed=%t", gotAgain, changedAgain)
	}
}

func TestRedactSensitiveTextFailsClosedBeyondShellNestingLimit(t *testing.T) {
	boundaryInput := strings.Repeat("$( ", maxShellRedactionDepth) + "openssl pkcs12 -passout pass:opaque-boundary-secret" + strings.Repeat(" )", maxShellRedactionDepth)
	boundaryResult, boundaryChanged := redactSensitiveText(boundaryInput)
	if !boundaryChanged || strings.Contains(boundaryResult, "opaque-boundary-secret") || !strings.Contains(boundaryResult, redactionMarker) {
		t.Fatalf("boundary redaction = %q, changed=%t; want credential-specific redaction", boundaryResult, boundaryChanged)
	}

	input := strings.Repeat("$(echo ", maxShellRedactionDepth+1) + "openssl pkcs12 -passout pass:opaque-depth-limit-secret" + strings.Repeat(")", maxShellRedactionDepth+1)
	got, changed := redactSensitiveText(input)
	if !changed || strings.Contains(got, "opaque-depth-limit-secret") || !strings.Contains(got, redactionMarker) {
		t.Fatalf("redactSensitiveText() = %q, changed=%t; want content beyond nesting limit redacted", got, changed)
	}
	gotAgain, changedAgain := redactSensitiveText(got)
	if changedAgain || gotAgain != got {
		t.Fatalf("redaction is not idempotent: second result %q, changed=%t", gotAgain, changedAgain)
	}

	if got, changed := redactSensitiveTextDepth("public boundary value", maxShellRedactionDepth); changed || got != "public boundary value" {
		t.Fatalf("boundary value = %q, changed=%t; want unchanged", got, changed)
	}
	if got, changed := redactSensitiveTextDepth("unresolved nested content", maxShellRedactionDepth+1); !changed || got != redactionMarker {
		t.Fatalf("over-limit value = %q, changed=%t; want fail-closed marker", got, changed)
	}

	for _, nested := range []string{
		`$(openssl pkcs12 -passout pass:opaque-limit-secret)`,
		"`openssl pkcs12 -passout pass:opaque-limit-secret`",
		`(openssl pkcs12 -passout pass:opaque-limit-secret)`,
		`env -S "openssl pkcs12 -passout pass:opaque-limit-secret"`,
		`sh -c 'openssl pkcs12 -passout pass:opaque-limit-secret'`,
	} {
		got, changed := redactSensitiveTextDepth(nested, maxShellRedactionDepth)
		if !changed || strings.Contains(got, "opaque-limit-secret") || !strings.Contains(got, redactionMarker) {
			t.Errorf("boundary nested redaction for %q = %q, changed=%t; want fail-closed marker", nested, got, changed)
			continue
		}
		gotAgain, changedAgain := redactSensitiveText(got)
		if changedAgain || gotAgain != got {
			t.Errorf("boundary nested redaction is not idempotent for %q: second result %q, changed=%t", nested, gotAgain, changedAgain)
		}
	}
}

func TestRedactSensitiveTextPreservesBenignShellValues(t *testing.T) {
	assertRedactSensitiveTextUnchanged(t,
		`set "STATUS=public value" & echo done`,
		`set STATUS=opaque status value & echo done`,
		`$description = ConvertTo-SecureString "public value" -AsPlainText -Force`,
		`echo "$ACCESS" | asc cloudkit auth login --type user --token-stdin`,
		`printf '%s' "${ACCESS}" | asc cloudkit auth login --type user --token-stdin`,
		`echo hello | asc web xcode-cloud env-vars set --name MODE --value-stdin`,
		`echo hello | asc web xcode-cloud env-vars set --name MODE --value-stdin=false --secret`,
		"cat <<END-INPUT\npublic\nEND-INPUT\nasc cloudkit auth login --token-stdin < token.txt",
		`echo "pass --token-stdin" | grep -- --token-stdin`,
		`echo hello || asc cloudkit auth login --type user --token-stdin`,
		"asc signing sync --notes @'\npublic head\npublic tail\n'@ --verbose",
		`AUTOMATION_SESSION_FILE=/tmp/session.txt`,
		`DB_PASS_FILE=/tmp/database-password tool --db-pass-file /tmp/database-password`,
		`BYPASS=enabled tool --bypass enabled`,
		`COMPASS=north tool --compass north`,
		`echo openssl pkcs12 -export -passout pass:public-value`,
		`echo openssl enc -k public-value -K public-key`,
		`echo openssl passwd -6 public-value`,
		`tool -passout public-value`,
		`tool --passin public-value --passout public-value`,
		`tool -k public-value -K public-key`,
		`openssl enc -iv public-iv -S public-salt -in public-input`,
		`openssl enc -hmac public-value -in public-input`,
		`openssl dgst -mac HMAC -macopt digest:sha256 artifact`,
		`openssl enc -macopt key:public-value -in public-input`,
		`openssl kdf -kdfopt digest:sha256 -kdfopt salt:public-salt -kdfopt info:public-info HKDF`,
		`openssl enc -kdfopt key:public-value -in public-input`,
		`openssl dgst -key public-filename artifact`,
		`openssl req -key public-filename -in request.pem`,
		`openssl ca -keyfile public-filename -in request.pem`,
		`openssl pkeyutl -pkeyopt public-option:public-value -inkey public-key.pem`,
		`openssl req -pkeyopt_passin option:public-value -in request.pem`,
		`openssl s_client -psk_identity public-identity -psk_session public-session.pem`,
		`openssl s_server -psk_hint public-hint -psk_session public-session.pem`,
		`openssl ciphers -psk public-cipher-list`,
		`openssl s_client -pskpublic-value`,
		`openssl s_server --pskpublic-value`,
		`openssl s_client -- -psk public-value`,
		`openssl s_client -brief -- -psk public-value`,
		`openssl pkeyutl -decrypt -- -pkeyopt_passin public-value`,
		`openssl pkeyutl \-- -pkeyopt_passin public-value`,
		`openssl pkeyutl -- --passin public-value`,
		`openssl pkeyutl -- --passin=public-value`,
		`openssl pkeyutl -- -passin public-value`,
		`openssl pkeyutl -- -passin=public-value`,
		`openssl pkeyutl \-- --passin public-value`,
		`openssl pkeyutl -decrypt -- --passin public-value`,
		`openssl s_client -servername --psk public-value`,
		`openssl s_client -psk_identity --psk public-value`,
		`openssl s_server -psk_hint --psk public-value`,
		`openssl pkeyutl -inkey --pkeyopt_passin public-value`,
		`openssl pkeyutl -inkey $(printf $(printf x) -pkeyopt_passin public-value)`,
		`openssl s_client -connect (printf --psk public-value)`,
		`openssl s_client -connect "foo --psk public-value"`,
		`openssl s_client --psk_identity "x --psk public-value"`,
		`openssl req -psk public-value -in request.pem`,
		`echo openssl s_client -psk public-value`,
		`echo openssl dgst -hmac public-value artifact`,
		`openssl passwd -6 -salt public-salt -in passwords.txt`,
		`openssl passwd -help public-value`,
		`if echo openssl pkcs12 -passout pass:public-value; then :; fi`,
		`(echo openssl pkcs12 -passout pass:public-value)`,
		`sudo -l openssl pkcs12 -passout pass:public-value`,
		`xargs echo openssl pkcs12 -passout pass:public-value`,
		`find . -print openssl pkcs12 -passout pass:public-value`,
		`find . -path '-exec' openssl passwd -6 public-value`,
		`find . -name '-exec' openssl passwd -6 public-value`,
		`find . -fprintf report '-exec' openssl passwd -6 public-value`,
		`watch -x echo openssl pkcs12 -passout pass:public-value`,
		`watch --help openssl pkcs12 -passout pass:public-value`,
		`values=(openssl passwd -6 public-value)`,
		`values=(foo\bin\openssl.exe passwd -6 public-array-path)`,
		`values=( docker login -ppublic-value registry.example )`,
		"values=(\n docker login -ppublic-value registry.example\n)",
		`values=( zip -Ppublic-value archive.zip file.txt )`,
		`values=( security unlock-keychain -ppublic-value build.keychain )`,
		`values=( openssl passwd -6 public-value )`,
		`echo sshpass -p public-value ssh build@example.com`,
		`command -v sshpass -p public-value ssh build@example.com`,
		`sshpass -e ssh -p 2222 build@example.com`,
		`sshpass -epublic ssh -p 2222 build@example.com`,
		`sshpass -f -p ssh build@example.com`,
		`sshpass -P -p ssh build@example.com`,
		`sshpass -- ssh -p 2222 build@example.com`,
		`sshpass -h -p public-value ssh build@example.com`,
		`echo ssh-keygen -p -P public-old -N public-new -f id_ed25519`,
		`command -v ssh-keygen -P public-old -N public-new`,
		`ssh-keygen -- -Npublic-new`,
		`ssh-keygen -f -Ppublic-key-file`,
		`ssh-keygen -O -Npublic-option-value`,
		`ssh-keygen -p -n public-principals`,
		`((openssl passwd -6 public-value))`,
		`(( x = (openssl s_client --psk public-value) ))`,
		`arr[(openssl s_client --psk public-value)]`,
		`echo $((openssl passwd -6 public-value))`,
		`echo '(true; openssl passwd -6 public-value)'`,
		`foo () { echo openssl passwd -6 public-value; }`,
		`tool --no-token output.txt`,
		`tool --database-no-password output.txt`,
		`header = "X-Request-ID: public-value"`,
		`proxy-header = "@headers.txt"`,
		`Pass through values`,
		`pass through values`,
	)
}

func TestRedactSensitiveTextRejectsNonExecutingCredentialCommandWrappers(t *testing.T) {
	assertRedactSensitiveTextUnchanged(t,
		`sudo -u build echo keytool -list -storepass public-value`,
		`command -v keytool -storepass public-value`,
		`doas -u build echo openssl -passout public-value`,
		`env -S "echo openssl pkcs12 -passout public-value"`,
		`env -0 echo openssl pkcs12 -passout public-value`,
		`env --null echo openssl pkcs12 -passout public-value`,
		`timeout echo openssl pkcs12 -passout public-value`,
		`timeout 30 echo openssl pkcs12 -passout public-value`,
		`timeout --help openssl pkcs12 -passout public-value`,
		`timeout --foreground=bad 30 openssl pkcs12 -passout public-value`,
		`nohup echo openssl pkcs12 -passout public-value`,
		`nohup --help openssl pkcs12 -passout public-value`,
		`nohup --version openssl pkcs12 -passout public-value`,
		`nohup --unknown openssl pkcs12 -passout public-value`,
		`nohup -- --help openssl pkcs12 -passout public-value`,
		`nohup "" openssl pkcs12 -passout public-value`,
		`bash script.sh openssl pkcs12 -passout public-value`,
		`bash -- -c 'openssl pkcs12 -passout public-value'`,
		`bash -cq 'openssl pkcs12 -passout public-value'`,
		`bash -c 'echo openssl pkcs12 -passout public-value'`,
		`bash -c '' openssl pkcs12 -passout public-value`,
		`bash -c openssl pkcs12 -passout public-value`,
		`bash -c --`,
		`bash --help -c 'openssl pkcs12 -passout public-value'`,
		`bash -z -c 'openssl pkcs12 -passout public-value'`,
		`bash -c 'echo ok' openssl pkcs12 -passout public-value`,
		`bash -c 'exec echo openssl pkcs12 -passout public-value'`,
		`echo bash -c 'openssl pkcs12 -passout public-value'`,
		`exec --help openssl pkcs12 -passout public-value`,
		`exec echo openssl pkcs12 -passout public-value`,
		`nice echo openssl pkcs12 -passout public-value`,
		`nice --help openssl pkcs12 -passout public-value`,
		`nice -q openssl pkcs12 -passout public-value`,
		`nice -n invalid openssl pkcs12 -passout public-value`,
		`nice -n=5 openssl pkcs12 -passout public-value`,
		`nice 10 openssl pkcs12 -passout public-value`,
		`nice +5 openssl pkcs12 -passout public-value`,
		`nice -n openssl pkcs12 -passout public-value`,
		`gnice --adjustment=bad openssl pkcs12 -passout public-value`,
		`time echo openssl pkcs12 -passout public-value`,
		`time --help openssl pkcs12 -passout public-value`,
		`time -V openssl pkcs12 -passout public-value`,
		`time --output= openssl pkcs12 -passout public-value`,
		`stdbuf -oL echo openssl pkcs12 -passout public-value`,
		`stdbuf --help openssl pkcs12 -passout public-value`,
		`stdbuf -o invalid openssl pkcs12 -passout public-value`,
		`setsid echo openssl pkcs12 -passout public-value`,
		`setsid --help openssl pkcs12 -passout public-value`,
		`setsid -x openssl pkcs12 -passout public-value`,
		`ionice echo openssl pkcs12 -passout public-value`,
		`ionice --help openssl pkcs12 -passout public-value`,
		`ionice -p 123 openssl pkcs12 -passout public-value`,
		`ionice --pid=123 openssl pkcs12 -passout public-value`,
		`ionice --class= openssl pkcs12 -passout public-value`,
		`caffeinate echo openssl pkcs12 -passout public-value`,
		`caffeinate -tfoo openssl pkcs12 -passout public-value`,
		`caffeinate -wfoo openssl pkcs12 -passout public-value`,
		`caffeinate -t .5foo openssl pkcs12 -passout public-value`,
		`caffeinate -t Inf openssl pkcs12 -passout public-value`,
		`caffeinate -t -Infinity openssl pkcs12 -passout public-value`,
		`caffeinate -t -i openssl pkcs12 -passout public-value`,
		`arch -- openssl pkcs12 -passout public-value`,
		`arch -arm64 -- openssl pkcs12 -passout public-value`,
		`arch -h openssl pkcs12 -passout public-value`,
		`arch -arch bogus openssl pkcs12 -passout public-value`,
		`arch -e openssl pkcs12 -passout public-value`,
		`arch -dFOO openssl pkcs12 -passout public-value`,
		`arch -eFOO=bar openssl pkcs12 -passout public-value`,
		`xcrun --find openssl pkcs12 -passout public-value`,
		`xcrun -find openssl pkcs12 -passout public-value`,
		`xcrun --show-sdk-path openssl pkcs12 -passout public-value`,
		`xcrun -show-toolchain-path openssl pkcs12 -passout public-value`,
		`xcrun --sdk=macosx openssl pkcs12 -passout public-value`,
		`xcrun -vnrl openssl pkcs12 -passout public-value`,
		`xcrun --sdk openssl pkcs12 -passout public-value`,
		`xcrun echo openssl pkcs12 -passout public-value`,
		`launchctl asuser invalid openssl pkcs12 -passout public-value`,
		`launchctl print system openssl pkcs12 -passout public-value`,
		`launchctl submit -- openssl pkcs12 -passout public-value`,
		`launchctl submit -l signer openssl pkcs12 -passout public-value`,
		`launchctl submit -l signer -p echo -- echo openssl pkcs12 -passout public-value`,
		`launchctl asuser 501 echo openssl pkcs12 -passout public-value`,
		`chroot --help openssl pkcs12 -passout public-value`,
		`chroot -x /mnt openssl pkcs12 -passout public-value`,
		`chroot -u /mnt openssl pkcs12 -passout public-value`,
		`chroot /mnt echo openssl pkcs12 -passout public-value`,
		`echo '$(openssl pkcs12 -passout public-value)'`,
		`echo \$(openssl pkcs12 -passout public-value)`,
		`echo $(echo openssl pkcs12 -passout public-value)`,
		`diff <(echo openssl pkcs12 -passout public-value) expected.txt`,
		`sudo -p "enter credentials: " echo openssl pkcs12 -passout public-value`,
	)
}
