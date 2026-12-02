package snitch

import (
	"testing"
)

func TestRedactSensitiveTextToolPatterns(t *testing.T) {
	assertRedactionCases(t, []redactionCase{
		{
			name:  "single quoted authorization header argument",
			input: `curl -H 'Authorization: Bearer opaque-secret' https://example.test`,
			want:  `curl -H 'Authorization: [REDACTED]' https://example.test`,
		},
		{
			name:  "compound quoted authorization header argument",
			input: `curl -H 'Authorization: Bearer 'opaque-secret https://example.test`,
			want:  `curl -H "Authorization: [REDACTED]" https://example.test`,
		},
		{
			name:  "compound authorization header name and value",
			input: `curl --header Auth'oriz'ation:'Bearer opaque-secret' https://example.test`,
			want:  `curl --header "Authorization: [REDACTED]" https://example.test`,
		},
		{
			name:  "quoted curl API key header",
			input: `curl -H "X-API-Key: opaque-secret" https://example.test`,
			want:  `curl -H "X-API-Key: [REDACTED]" https://example.test`,
		},
		{
			name:  "quoted curl auth token header",
			input: `curl --header 'X-Auth-Token: opaque-secret' https://example.test`,
			want:  `curl --header "X-Auth-Token: [REDACTED]" https://example.test`,
		},
		{
			name:  "quoted continuation header argument",
			input: `curl -H "scnt: opaque-lowercase-continuation" https://example.test`,
			want:  `curl -H "scnt: [REDACTED]" https://example.test`,
		},
		{
			name:  "quoted cookie header argument",
			input: `curl -H "Cookie: myacinfo=super-session-secret; dslang=US-EN" https://example.test`,
			want:  `curl -H "Cookie: [REDACTED]" https://example.test`,
		},
		{
			name:  "continued quoted cookie header argument",
			input: "curl -H \"Cookie: myacinfo=super\\\nsecret\" https://example.test",
			want:  `curl -H "Cookie: [REDACTED]" https://example.test`,
		},
		{
			name:  "attached cookie header argument",
			input: `curl -HCookie:myacinfo=super-session-secret https://example.test`,
			want:  `curl -HCookie:[REDACTED] https://example.test`,
		},
		{
			name:  "attached service credential header argument",
			input: `curl -HX-Apple-Widget-Key:header-service-secret https://example.test`,
			want:  `curl -HX-Apple-Widget-Key:[REDACTED] https://example.test`,
		},
		{
			name:  "unquoted separated cookie header argument",
			input: `curl -H Cookie:myacinfo=super-session-secret https://example.test`,
			want:  `curl -H Cookie:[REDACTED] https://example.test`,
		},
		{
			name:  "unquoted long cookie header argument",
			input: `curl --header=Cookie:myacinfo=super-session-secret https://example.test`,
			want:  `curl --header=Cookie:[REDACTED] https://example.test`,
		},
		{
			name:  "unquoted proxy cookie header argument",
			input: `curl --proxy-header Cookie:myacinfo=super-session-secret https://example.test`,
			want:  `curl --proxy-header Cookie:[REDACTED] https://example.test`,
		},
		{
			name:  "curl long cookie data argument",
			input: `curl --cookie 'myacinfo=super-session-secret; dslang=US-EN' https://example.test`,
			want:  `curl --cookie [REDACTED] https://example.test`,
		},
		{
			name:  "curl short cookie data argument",
			input: `curl -b "myacinfo=super-session-secret" https://example.test`,
			want:  `curl -b [REDACTED] https://example.test`,
		},
		{
			name:  "curl cookie equals data argument",
			input: `curl --cookie="myacinfo=super-session-secret" https://example.test`,
			want:  `curl --cookie=[REDACTED] https://example.test`,
		},
		{
			name:  "quoted curl data credential with spaces",
			input: `curl --data 'password=opaque secret tail' https://example.test`,
			want:  `curl --data 'password=[REDACTED]' https://example.test`,
		},
		{
			name:  "quoted curl data urlencode credential with spaces",
			input: `curl --data-urlencode "client_secret=opaque secret tail" https://example.test`,
			want:  `curl --data-urlencode "client_secret=[REDACTED]" https://example.test`,
		},
		{
			name:  "quoted curl short multipart credential with spaces",
			input: `curl -F 'password=opaque secret tail' https://example.test`,
			want:  `curl -F 'password=[REDACTED]' https://example.test`,
		},
		{
			name:  "quoted curl attached short multipart credential with spaces",
			input: `curl -F'password=opaque secret tail' https://example.test`,
			want:  `curl -F'password=[REDACTED]' https://example.test`,
		},
		{
			name:  "quoted curl multipart credential with spaces",
			input: `curl --form "client_secret=opaque secret tail" https://example.test`,
			want:  `curl --form "client_secret=[REDACTED]" https://example.test`,
		},
		{
			name:  "quoted curl literal multipart credential with spaces",
			input: `curl --form-string 'password=opaque secret tail' https://example.test`,
			want:  `curl --form-string 'password=[REDACTED]' https://example.test`,
		},
		{
			name:  "quoted curl literal multipart credential equals form",
			input: `curl --form-string='password=opaque secret tail' https://example.test`,
			want:  `curl --form-string='password=[REDACTED]' https://example.test`,
		},
		{
			name:  "curl attached short cookie data argument",
			input: `curl -bmyacinfo=super-session-secret https://example.test`,
			want:  `curl -b[REDACTED] https://example.test`,
		},
		{
			name:  "PowerShell escaped quote in credential value",
			input: "asc signing sync --password \"opaque`\"suffix\" --verbose",
			want:  "asc signing sync --password [REDACTED] --verbose",
		},
		{
			name:  "PowerShell plaintext SecureString assignment",
			input: `$password = ConvertTo-SecureString "opaque secret" -AsPlainText -Force`,
			want:  `$password = [REDACTED] -AsPlainText -Force`,
		},
		{
			name:  "PowerShell explicit plaintext SecureString assignment",
			input: `$client_secret = ConvertTo-SecureString -String "opaque secret" -AsPlainText -Force`,
			want:  `$client_secret = [REDACTED] -AsPlainText -Force`,
		},
		{
			name:  "PowerShell plaintext SecureString switches before explicit input",
			input: `$password = ConvertTo-SecureString -AsPlainText -String "opaque secret" -Force`,
			want:  `$password = [REDACTED] -Force`,
		},
		{
			name:  "PowerShell plaintext SecureString switches before positional input",
			input: `$client_secret = ConvertTo-SecureString -Force "opaque secret" -AsPlainText`,
			want:  `$client_secret = [REDACTED] -AsPlainText`,
		},
		{
			name:  "curl certificate password argument",
			input: `curl --cert client.p12:supersensitive https://example.test`,
			want:  `curl --cert client.p12:[REDACTED] https://example.test`,
		},
		{
			name:  "curl certificate password equals argument",
			input: `curl --cert="client cert.p12:secret with spaces" https://example.test`,
			want:  `curl --cert="client cert.p12:[REDACTED]" https://example.test`,
		},
		{
			name:  "curl attached short certificate password argument",
			input: `curl -Eclient.p12:supersensitive https://example.test`,
			want:  `curl -Eclient.p12:[REDACTED] https://example.test`,
		},
		{
			name:  "curl certificate password quoted suffix",
			input: `curl --cert client.p12:'supersensitive password' https://example.test`,
			want:  `curl --cert client.p12:[REDACTED] https://example.test`,
		},
		{
			name:  "curl certificate separately quoted path",
			input: `curl --cert "client cert.p12":supersensitive https://example.test`,
			want:  `curl --cert "client cert.p12":[REDACTED] https://example.test`,
		},
		{
			name:  "curl proxy certificate password argument",
			input: `curl --proxy-cert client.p12:opaque-proxy-secret https://example.test`,
			want:  `curl --proxy-cert client.p12:[REDACTED] https://example.test`,
		},
		{
			name:  "Command Prompt quoted set assignment",
			input: `set "PASSWORD=opaque secret value" & echo done`,
			want:  `set "PASSWORD=[REDACTED]" & echo done`,
		},
		{
			name:  "Command Prompt unquoted set assignment with spaces",
			input: `set PASSWORD=opaque secret value & echo done`,
			want:  `set PASSWORD=[REDACTED] & echo done`,
		},
		{
			name:  "Command Prompt unquoted set assignment with escaped operator",
			input: `set PASSWORD=opaque ^& secret value && echo done`,
			want:  `set PASSWORD=[REDACTED] && echo done`,
		},
		{
			name:  "Command Prompt quoted set assignment with escaped quote",
			input: `echo preparing & set "PASSWORD=opaque ^" secret value" & echo done`,
			want:  `echo preparing & set "PASSWORD=[REDACTED]" & echo done`,
		},
		{
			name:  "Command Prompt continued quoted set assignment",
			input: "set \"PASSWORD=opaque^\r\nsecret value\" & echo done",
			want:  "set \"PASSWORD=[REDACTED]\" & echo done",
		},
		{
			name:  "unterminated Command Prompt quoted set assignment",
			input: "set \"PASSWORD=opaque secret value\nstatus: failed",
			want:  "set \"PASSWORD=[REDACTED]\nstatus: failed",
		},
		{
			name:  "PowerShell escaped whitespace in secret flag",
			input: "asc signing sync --password opaque` secret --verbose",
			want:  "asc signing sync --password [REDACTED] --verbose",
		},
		{
			name:  "PowerShell continued secret flag",
			input: "asc signing sync --password opaque`\nsecret --verbose",
			want:  "asc signing sync --password [REDACTED] --verbose",
		},
		{
			name:  "PowerShell single quoted here string in secret flag",
			input: "asc signing sync --password @'\nopaque-head\nopaque-tail\n'@ --verbose",
			want:  "asc signing sync --password [REDACTED] --verbose",
		},
		{
			name:  "PowerShell double quoted here string in secret flag",
			input: "asc signing sync --password @\"\nopaque-head\nopaque-tail\n\"@ --verbose",
			want:  "asc signing sync --password [REDACTED] --verbose",
		},
		{
			name:  "unterminated PowerShell here string in secret flag",
			input: "asc signing sync --password @'\nopaque-head\nopaque-tail",
			want:  "asc signing sync --password [REDACTED]",
		},
		{
			name:  "PowerShell here string credential assignment",
			input: "$password = @'\nopaque-head\nopaque-tail\n'@\nWrite-Host done",
			want:  "$password = [REDACTED]\nWrite-Host done",
		},
		{
			name:  "scoped PowerShell here string credential assignment",
			input: "$env:PASSWORD = @'\nopaque-head\nopaque-tail\n'@\nWrite-Host done",
			want:  "$env:PASSWORD = [REDACTED]\nWrite-Host done",
		},
		{
			name:  "unterminated PowerShell here string credential assignment",
			input: "$password = @\"\nopaque-head\nopaque-tail",
			want:  "$password = [REDACTED]",
		},
		{
			name:  "PowerShell array credential assignment",
			input: `$password = @("opaque-first", @{ nested = "opaque-second" }) ; Write-Host done`,
			want:  `$password = [REDACTED] ; Write-Host done`,
		},
		{
			name:  "PowerShell hashtable credential assignment",
			input: `$client_secret = @{ primary = "opaque-first"; nested = @("opaque-second") }; Write-Host done`,
			want:  `$client_secret = [REDACTED]; Write-Host done`,
		},
		{
			name:  "braced scoped PowerShell collection credential assignment",
			input: `${global:client_secret} = @("opaque-first", "opaque-second"); Write-Host done`,
			want:  `${global:client_secret} = [REDACTED]; Write-Host done`,
		},
		{
			name:  "unterminated PowerShell collection credential assignment",
			input: `${client_secret} = @("opaque-first", "opaque-tail"`,
			want:  `${client_secret} = [REDACTED]`,
		},
		{
			name:  "Command Prompt continued secret flag",
			input: "asc signing sync --password opaque^\r\nsecret --verbose",
			want:  "asc signing sync --password [REDACTED] --verbose",
		},
		{
			name:  "Command Prompt escaped whitespace in secret flag",
			input: "asc signing sync --password opaque^ secret --verbose",
			want:  "asc signing sync --password [REDACTED] --verbose",
		},
		{
			name:  "netrc inline password",
			input: `machine api.example.test login alice password opaque-netrc-secret`,
			want:  `machine api.example.test login alice password [REDACTED]`,
		},
		{
			name:  "netrc multiline password",
			input: "machine api.example.test\n  login alice\n  password opaque-netrc-secret\nmachine public.example.test\n  login guest",
			want:  "machine api.example.test\n  login alice\n  password [REDACTED]\nmachine public.example.test\n  login guest",
		},
		{
			name:  "curl config user credential",
			input: "user = \"alice:opaque-config-secret\"\nurl = \"https://example.test\"",
			want:  "user = [REDACTED]\nurl = \"https://example.test\"",
		},
		{
			name:  "curl config user credential with colon separator",
			input: "user: \"alice:opaque-config-secret\"\nurl = \"https://example.test\"",
			want:  "user: [REDACTED]\nurl = \"https://example.test\"",
		},
		{
			name:  "curl config user credential with whitespace separator",
			input: "proxy-user \"alice:opaque-config-secret\"\nurl = \"https://example.test\"",
			want:  "proxy-user [REDACTED]\nurl = \"https://example.test\"",
		},
		{
			name:  "curl config certificate password",
			input: "cert = \"client.p12:opaque-config-secret\"\nurl = \"https://example.test\"",
			want:  "cert = \"client.p12:[REDACTED]\"\nurl = \"https://example.test\"",
		},
		{
			name:  "curl config proxy certificate password with colon separator",
			input: "proxy-cert: client.p12:opaque-config-secret\nurl = \"https://example.test\"",
			want:  "proxy-cert: client.p12:[REDACTED]\nurl = \"https://example.test\"",
		},
		{
			name:  "curl config Windows certificate password",
			input: `cert = "C:\client.p12:opaque-config-secret"`,
			want:  `cert = "C:\client.p12:[REDACTED]"`,
		},
		{
			name:  "curl config bearer credential",
			input: "oauth2-bearer = \"opaque-bearer-secret\"\nurl = \"https://example.test\"",
			want:  "oauth2-bearer = [REDACTED]\nurl = \"https://example.test\"",
		},
		{
			name:  "curl config bearer credential with whitespace separator",
			input: "oauth2-bearer \"opaque-bearer-secret\"\nurl = \"https://example.test\"",
			want:  "oauth2-bearer [REDACTED]\nurl = \"https://example.test\"",
		},
		{
			name:  "curl config explicit passphrase",
			input: "pass = \"opaque-curl-passphrase\"\nurl = \"sftp://example.test\"",
			want:  "pass = [REDACTED]\nurl = \"sftp://example.test\"",
		},
		{
			name:  "curl config cookie data credential",
			input: "cookie = \"myacinfo=opaque-cookie-secret\"\nurl = \"https://example.test\"",
			want:  "cookie = [REDACTED]\nurl = \"https://example.test\"",
		},
		{
			name:  "curl config cookie data credential with colon separator",
			input: "cookie: \"myacinfo=opaque-cookie-secret\"\nurl = \"https://example.test\"",
			want:  "cookie: [REDACTED]\nurl = \"https://example.test\"",
		},
		{
			name:  "curl config custom credential header",
			input: `header = "X-API-Key: opaque-curl-config-secret"`,
			want:  `header = "X-API-Key: [REDACTED]"`,
		},
		{
			name:  "curl config proxy credential header",
			input: `proxy-header: "X-Auth-Token: opaque-curl-proxy-secret"`,
			want:  `proxy-header: "X-Auth-Token: [REDACTED]"`,
		},
		{
			name:  "curl config unquoted authorization header",
			input: `header Authorization: Bearer opaque-curl-authorization-secret`,
			want:  `header Authorization: [REDACTED]`,
		},
		{
			name:  "curl long user password flag",
			input: `curl --user alice:supersensitive https://example.test`,
			want:  `curl --user [REDACTED] https://example.test`,
		},
		{
			name:  "curl user password in separate quoted shell fragment",
			input: `curl --user alice:'supersensitive password' https://example.test`,
			want:  `curl --user [REDACTED] https://example.test`,
		},
		{
			name:  "curl user with separately quoted username",
			input: `curl --user 'alice':supersensitive https://example.test`,
			want:  `curl --user [REDACTED] https://example.test`,
		},
		{
			name:  "multiline quoted curl user password flag",
			input: "curl --user \"alice:first\nsecond-secret\" https://example.test",
			want:  "curl --user [REDACTED] https://example.test",
		},
		{
			name:  "continued curl user password flag",
			input: "curl --user alice:super\\\nremainingcredential https://example.test",
			want:  "curl --user [REDACTED] https://example.test",
		},
		{
			name:  "curl short user password flag",
			input: `curl -u 'alice:super sensitive' https://example.test`,
			want:  `curl -u [REDACTED] https://example.test`,
		},
		{
			name:  "curl user after similarly named wrapper option",
			input: `sudo -u build curl -u alice:supersensitive https://example.test`,
			want:  `sudo -u build curl -u [REDACTED] https://example.test`,
		},
		{
			name:  "curl attached short user password flag",
			input: `curl -ualice:supersensitive https://example.test`,
			want:  `curl -u[REDACTED] https://example.test`,
		},
		{
			name:  "curl equals user password flag",
			input: `curl --user=alice:supersensitive https://example.test`,
			want:  `curl --user=[REDACTED] https://example.test`,
		},
		{
			name:  "curl OAuth bearer flag",
			input: `curl --oauth2-bearer supersensitive https://example.test`,
			want:  `curl --oauth2-bearer [REDACTED] https://example.test`,
		},
		{
			name:  "curl private key passphrase flag",
			input: `curl --pass superprivatephrase --key client.pem https://example.test`,
			want:  `curl --pass [REDACTED] --key client.pem https://example.test`,
		},
		{
			name:  "curl TLS password flag",
			input: `curl --tlspassword supertlsphrase https://example.test`,
			want:  `curl --tlspassword [REDACTED] https://example.test`,
		},
		{
			name:  "multiline quoted curl certificate password",
			input: "curl --cert \"client.p12:first\nsecond-secret\" https://example.test",
			want:  "curl --cert \"client.p12:[REDACTED]\" https://example.test",
		},
		{
			name:  "curl proxy TLS password flag",
			input: `curl --proxy-tlspassword superproxyphrase https://example.test`,
			want:  `curl --proxy-tlspassword [REDACTED] https://example.test`,
		},
		{
			name:  "curl long proxy user password flag",
			input: `curl --proxy-user alice:supersensitive https://example.test`,
			want:  `curl --proxy-user [REDACTED] https://example.test`,
		},
		{
			name:  "curl short proxy user password flag",
			input: `curl -U 'alice:super sensitive' https://example.test`,
			want:  `curl -U [REDACTED] https://example.test`,
		},
		{
			name:  "curl attached short proxy user password flag",
			input: `curl -Ualice:supersensitive https://example.test`,
			want:  `curl -U[REDACTED] https://example.test`,
		},
		{
			name:  "security key PIN environment assignment",
			input: `ASC_WEB_SECURITY_KEY_PIN=12345678 asc web auth login --two-factor-method security-key`,
			want:  `ASC_WEB_SECURITY_KEY_PIN=[REDACTED] asc web auth login --two-factor-method security-key`,
		},
		{
			name:  "kubectl secret literal",
			input: `kubectl create secret generic foo --from-literal=custom=opaque-secret --namespace demo`,
			want:  `kubectl create secret generic foo --from-literal=[REDACTED] --namespace demo`,
		},
		{
			name:  "kubectl quoted secret literal",
			input: `kubectl create secret generic foo --from-literal "custom=opaque secret" --namespace demo`,
			want:  `kubectl create secret generic foo --from-literal [REDACTED] --namespace demo`,
		},
		{
			name:  "kubectl compound quoted secret literal",
			input: `kubectl create secret generic foo --from-literal=custom="opaque secret" --from-literal=second='opaque two'`,
			want:  `kubectl create secret generic foo --from-literal=[REDACTED] --from-literal=[REDACTED]`,
		},
		{
			name:  "kubectl backslash continued secret literal",
			input: "kubectl create secret generic foo --from-literal=custom=opaque\\\n  secret --namespace demo",
			want:  "kubectl create secret generic foo --from-literal=[REDACTED] --namespace demo",
		},
		{
			name:  "kubectl continued create secret command",
			input: "kubectl create \\\n  secret generic foo --from-literal=custom=opaque-secret --namespace demo",
			want:  "kubectl create \\\n  secret generic foo --from-literal=[REDACTED] --namespace demo",
		},
		{
			name:  "kubectl global option before create secret command",
			input: `kubectl --context demo create secret generic foo --from-literal=custom=opaque-secret --namespace demo`,
			want:  `kubectl --context demo create secret generic foo --from-literal=[REDACTED] --namespace demo`,
		},
		{
			name:  "sudo kubectl secret literal",
			input: `sudo kubectl create secret generic foo --from-literal=custom=opaque-secret --namespace demo`,
			want:  `sudo kubectl create secret generic foo --from-literal=[REDACTED] --namespace demo`,
		},
		{
			name:  "kubectl secret literal through option-bearing wrappers",
			input: `sudo -u build env -v PROFILE=release kubectl create secret generic foo --from-literal=custom=opaque-secret --namespace demo`,
			want:  `sudo -u build env -v PROFILE=release kubectl create secret generic foo --from-literal=[REDACTED] --namespace demo`,
		},
		{
			name:  "security unlock keychain password",
			input: `security unlock-keychain -p "opaque credential" build.keychain`,
			want:  `security unlock-keychain -p [REDACTED] build.keychain`,
		},
		{
			name:  "security password after unindented continuation",
			input: "security unlock-keychain \\\n-popaque-credential build.keychain",
			want:  "security unlock-keychain \\\n-p[REDACTED] build.keychain",
		},
		{
			name:  "security password after similarly named wrapper option",
			input: `sudo -p public-prompt security unlock-keychain -p opaque-credential build.keychain`,
			want:  `sudo -p public-prompt security unlock-keychain -p [REDACTED] build.keychain`,
		},
		{
			name:  "security password through continued wrapper option",
			input: "sudo -p \\\n public-prompt security unlock-keychain -p opaque-credential build.keychain",
			want:  "sudo -p \\\n public-prompt security unlock-keychain -p [REDACTED] build.keychain",
		},
		{
			name:  "sudo security partition list keychain password",
			input: `sudo /usr/bin/security set-key-partition-list -S apple-tool:,apple: -s -k 'opaque credential' build.keychain`,
			want:  `sudo /usr/bin/security set-key-partition-list -S apple-tool:,apple: -s -k [REDACTED] build.keychain`,
		},
		{
			name:  "security old and new keychain passwords",
			input: `security set-keychain-password -o old-credential -p new-credential build.keychain`,
			want:  `security set-keychain-password -o [REDACTED] -p [REDACTED] build.keychain`,
		},
		{
			name:  "security generic password value",
			input: `security add-generic-password -a build -s signing -w opaque-credential build.keychain`,
			want:  `security add-generic-password -a build -s signing -w [REDACTED] build.keychain`,
		},
		{
			name:  "security import passphrase",
			input: `security import signing.p12 -k build.keychain -P opaque-passphrase`,
			want:  `security import signing.p12 -k build.keychain -P [REDACTED]`,
		},
		{
			name:  "continued security password argument",
			input: "security unlock-keychain -p \\\n  opaque-credential build.keychain",
			want:  "security unlock-keychain -p \\\n  [REDACTED] build.keychain",
		},
		{
			name:  "OpenSSL passphrase source flags",
			input: `openssl pkcs12 -export -passout pass:opaque-output -passin pass:opaque-input -passcerts pass:opaque-certs -in signing.pem`,
			want:  `openssl pkcs12 -export -passout [REDACTED] -passin [REDACTED] -passcerts [REDACTED] -in signing.pem`,
		},
		{
			name:  "OpenSSL two-dash passphrase source flags",
			input: `openssl pkeyutl --passin pass:opaque-input --passout=pass:opaque-output --passcerts pass:opaque-certs --pass pass:opaque-pass --k opaque-key --K=opaque-raw-key`,
			want:  `openssl pkeyutl --passin [REDACTED] --passout=[REDACTED] --passcerts [REDACTED] --pass [REDACTED] --k [REDACTED] --K=[REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase flag after unindented continuation",
			input: "openssl pkcs12 \\\n-passout pass:opaque-output -in signing.pem",
			want:  "openssl pkcs12 \\\n-passout [REDACTED] -in signing.pem",
		},
		{
			name:  "OpenSSL enc passphrase and raw key options",
			input: `openssl enc -aes-256-cbc -k opaque-passphrase -K=0123456789abcdef -pass env:ENC_PASSWORD -in plaintext`,
			want:  `openssl enc -aes-256-cbc -k [REDACTED] -K=[REDACTED] -pass [REDACTED] -in plaintext`,
		},
		{
			name:  "OpenSSL digest HMAC key",
			input: `sudo -P openssl dgst -sha256 -hmac "opaque HMAC key" artifact`,
			want:  `sudo -P openssl dgst -sha256 -hmac [REDACTED] artifact`,
		},
		{
			name:  "OpenSSL digest HMAC key after unindented continuation",
			input: "openssl dgst \\\n-hmac=opaque-hmac-secret artifact",
			want:  "openssl dgst \\\n-hmac=[REDACTED] artifact",
		},
		{
			name:  "OpenSSL digest HMAC key from command substitution",
			input: `openssl -provider default dgst -sha256 -hmac $(printf opaque-hmac-secret) artifact`,
			want:  `openssl -provider default dgst -sha256 -hmac [REDACTED] artifact`,
		},
		{
			name:  "OpenSSL digest HMAC key with embedded substitution",
			input: `openssl dgst -hmac prefix$(printf opaque-hmac-secret)suffix artifact`,
			want:  `openssl dgst -hmac [REDACTED] artifact`,
		},
		{
			name:  "OpenSSL digest MAC option key",
			input: `openssl dgst -sha256 -mac HMAC -macopt key:opaque-mac-secret artifact`,
			want:  `openssl dgst -sha256 -mac HMAC -macopt [REDACTED] artifact`,
		},
		{
			name:  "OpenSSL MAC hex key option",
			input: `openssl -provider default mac -digest SHA256 -macopt=hexkey:0123456789abcdef HMAC`,
			want:  `openssl -provider default mac -digest SHA256 -macopt=[REDACTED] HMAC`,
		},
		{
			name:  "OpenSSL MAC option key from embedded substitution",
			input: `openssl mac -macopt "key:prefix$(printf opaque-mac-secret)suffix" HMAC`,
			want:  `openssl mac -macopt [REDACTED] HMAC`,
		},
		{
			name:  "OpenSSL KDF key options",
			input: `sudo -P openssl -provider default kdf -keylen 32 -kdfopt digest:SHA256 -kdfopt key:opaque-kdf-key -kdfopt=hexkey:0123456789abcdef HKDF`,
			want:  `sudo -P openssl -provider default kdf -keylen 32 -kdfopt digest:SHA256 -kdfopt [REDACTED] -kdfopt=[REDACTED] HKDF`,
		},
		{
			name:  "OpenSSL KDF secret options",
			input: `openssl kdf -keylen 32 -kdfopt digest:SHA256 -kdfopt secret:opaque-kdf-secret -kdfopt "hexsecret:prefix$(printf 0123456789abcdef)suffix" TLS1-PRF`,
			want:  `openssl kdf -keylen 32 -kdfopt digest:SHA256 -kdfopt [REDACTED] -kdfopt [REDACTED] TLS1-PRF`,
		},
		{
			name:  "OpenSSL KDF password options",
			input: "openssl kdf \\\n-kdfopt pass:opaque-kdf-password -kdfopt hexpass:0123456789abcdef PBKDF2",
			want:  "openssl kdf \\\n-kdfopt [REDACTED] -kdfopt [REDACTED] PBKDF2",
		},
		{
			name:  "OpenSSL CA private key passphrase",
			input: `openssl ca -config ca.cnf -key=opaque-ca-passphrase -in request.pem`,
			want:  `openssl ca -config ca.cnf -key=[REDACTED] -in request.pem`,
		},
		{
			name:  "OpenSSL CA private key passphrase after unindented continuation",
			input: "openssl ca \\\n-key opaque-ca-passphrase -in request.pem",
			want:  "openssl ca \\\n-key [REDACTED] -in request.pem",
		},
		{
			name:  "OpenSSL CA private key passphrase from arithmetic expansion",
			input: `openssl --provider default ca -key $((1000 + 95)) -in request.pem`,
			want:  `openssl --provider default ca -key [REDACTED] -in request.pem`,
		},
		{
			name:  "OpenSSL CA private key passphrase from backtick substitution",
			input: "openssl ca -key `printf opaque-ca-secret` -in request.pem",
			want:  `openssl ca -key [REDACTED] -in request.pem`,
		},
		{
			name:  "OpenSSL passwd positional password",
			input: `sudo -u build openssl passwd -6 -salt public-salt "opaque password"`,
			want:  `sudo -u build openssl passwd -6 -salt public-salt [REDACTED]`,
		},
		{
			name:  "OpenSSL passwd positional password after option terminator",
			input: `openssl passwd -- opaque-password`,
			want:  `openssl passwd -- [REDACTED]`,
		},
		{
			name:  "OpenSSL passwd positional password from command substitution",
			input: `openssl passwd -6 $(printf opaque-command-substitution)`,
			want:  `openssl passwd -6 [REDACTED]`,
		},
		{
			name:  "OpenSSL passwd positional password with embedded command substitution",
			input: `openssl passwd -6 foo$(printf opaque-command-substitution)bar`,
			want:  `openssl passwd -6 [REDACTED]`,
		},
		{
			name:  "OpenSSL passwd positional password from arithmetic expansion",
			input: `openssl passwd -6 $((1 + 2))`,
			want:  `openssl passwd -6 [REDACTED]`,
		},
		{
			name:  "OpenSSL passwd positional password from backtick substitution",
			input: "openssl passwd -6 `printf opaque-backtick-substitution`",
			want:  `openssl passwd -6 [REDACTED]`,
		},
		{
			name:  "Windows OpenSSL passwd positional password",
			input: `C:\OpenSSL\bin\openssl.exe passwd -6 opaque-windows-password`,
			want:  `C:\OpenSSL\bin\openssl.exe passwd -6 [REDACTED]`,
		},
		{
			name:  "relative Windows OpenSSL passwd positional password",
			input: `.\bin\openssl.exe passwd -6 opaque-windows-password`,
			want:  `.\bin\openssl.exe passwd -6 [REDACTED]`,
		},
		{
			name:  "OpenSSL passwd positional password after command in subshell",
			input: `(true; openssl passwd -6 opaque-subshell-password)`,
			want:  `(true; openssl passwd -6 [REDACTED])`,
		},
		{
			name:  "OpenSSL passwd positional password after conditional in subshell",
			input: `(true && openssl passwd -6 opaque-subshell-password)`,
			want:  `(true && openssl passwd -6 [REDACTED])`,
		},
		{
			name:  "OpenSSL passwd positional password after pipeline in subshell",
			input: `(true | openssl passwd -6 opaque-subshell-password)`,
			want:  `(true | openssl passwd -6 [REDACTED])`,
		},
		{
			name:  "OpenSSL passwd positional password in nested subshell",
			input: `(true; (openssl passwd -6 opaque-nested-password))`,
			want:  `(true; (openssl passwd -6 [REDACTED]))`,
		},
		{
			name:  "OpenSSL passwd positional password in subshell after quoted command",
			input: `echo "safe"; (true; openssl passwd -6 opaque-after-quoted-command)`,
			want:  `echo "safe"; (true; openssl passwd -6 [REDACTED])`,
		},
		{
			name:  "OpenSSL passwd positional password in subshell condition",
			input: `if (true; openssl passwd -6 opaque-condition-password); then :; fi`,
			want:  `if (true; openssl passwd -6 [REDACTED]); then :; fi`,
		},
		{
			name:  "OpenSSL passwd positional password in shell function",
			input: `sign_password() { openssl passwd -6 opaque-function-password; }`,
			want:  `sign_password() { openssl passwd -6 [REDACTED]; }`,
		},
		{
			name:  "OpenSSL passwd positional password in compact shell function",
			input: `sign_password(){ openssl passwd -6 opaque-function-password; }`,
			want:  `sign_password(){ openssl passwd -6 [REDACTED]; }`,
		},
		{
			name:  "OpenSSL passwd positional password in spaced shell function",
			input: `sign_password () { openssl passwd -6 opaque-function-password; }`,
			want:  `sign_password () { openssl passwd -6 [REDACTED]; }`,
		},
		{
			name:  "OpenSSL passwd positional password in function keyword body",
			input: `function sign_password { openssl passwd -6 opaque-function-password; }`,
			want:  `function sign_password { openssl passwd -6 [REDACTED]; }`,
		},
		{
			name:  "OpenSSL passwd positional password in function keyword parenthesized body",
			input: `function sign_password() { openssl passwd -6 opaque-function-password; }`,
			want:  `function sign_password() { openssl passwd -6 [REDACTED]; }`,
		},
		{
			name:  "OpenSSL passwd positional password in compact function keyword body",
			input: `function sign_password(){ openssl passwd -6 opaque-function-password; }`,
			want:  `function sign_password(){ openssl passwd -6 [REDACTED]; }`,
		},
		{
			name:  "OpenSSL passwd positional password in spaced subshell function",
			input: `sign_password () (true; openssl passwd -6 opaque-function-password)`,
			want:  `sign_password () (true; openssl passwd -6 [REDACTED])`,
		},
		{
			name:  "OpenSSL credential in if condition",
			input: `if openssl pkcs12 -export -passout pass:opaque-if-secret; then :; fi`,
			want:  `if openssl pkcs12 -export -passout [REDACTED]; then :; fi`,
		},
		{
			name:  "OpenSSL credential in brace group",
			input: `{ openssl pkcs12 -export -passout pass:opaque-group-secret; }`,
			want:  `{ openssl pkcs12 -export -passout [REDACTED]; }`,
		},
		{
			name:  "OpenSSL credential in subshell",
			input: `(openssl pkcs12 -export -passout pass:opaque-subshell-secret)`,
			want:  `(openssl pkcs12 -export -passout [REDACTED])`,
		},
		{
			name:  "OpenSSL credential in case branch",
			input: `case release in debug) : ;; *) openssl pkcs12 -export -passout pass:opaque-case-secret;; esac`,
			want:  `case release in debug) : ;; *) openssl pkcs12 -export -passout [REDACTED];; esac`,
		},
		{
			name:  "OpenSSL credential after grouped sudo options",
			input: `sudo -iu build openssl pkcs12 -export -passout pass:opaque-sudo-secret`,
			want:  `sudo -iu build openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL credential with escaped command name",
			input: `o\penssl pkcs12 -export -passout pass:opaque-escaped-secret`,
			want:  `o\penssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL credential through xargs shell command",
			input: `xargs -0 sh -c 'openssl pkcs12 -export -passout pass:opaque-xargs-secret'`,
			want:  `xargs -0 sh -c 'openssl pkcs12 -export -passout [REDACTED]'`,
		},
		{
			name:  "OpenSSL credential through xargs optional EOF flag",
			input: `xargs -e openssl pkcs12 -export -passout pass:opaque-xargs-secret`,
			want:  `xargs -e openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL credential through xargs optional long replace flag",
			input: `xargs --replace openssl pkcs12 -export -passout pass:opaque-xargs-secret`,
			want:  `xargs --replace openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL credential through xargs required BSD replacement flag",
			input: `xargs -J replacement openssl pkcs12 -export -passout pass:opaque-xargs-secret`,
			want:  `xargs -J replacement openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL credential through find exec shell command",
			input: `find . -name '*.p12' -exec sh -c 'openssl pkcs12 -export -passout pass:opaque-find-secret' \;`,
			want:  `find . -name '*.p12' -exec sh -c 'openssl pkcs12 -export -passout [REDACTED]' \;`,
		},
		{
			name:  "OpenSSL credential through find confirmation command",
			input: `find . -name '*.p12' -ok openssl passwd -6 opaque-find-secret \;`,
			want:  `find . -name '*.p12' -ok openssl passwd -6 [REDACTED] \;`,
		},
		{
			name:  "OpenSSL credential through watch exec wrapper",
			input: `watch -n 1 -x openssl pkcs12 -export -passout pass:opaque-watch-secret`,
			want:  `watch -n 1 -x openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through env wrapper",
			input: `env PROFILE=release openssl pkey -passin env:SIGNING_PASSWORD -in signing.pem`,
			want:  `env PROFILE=release openssl pkey -passin [REDACTED] -in signing.pem`,
		},
		{
			name:  "OpenSSL passphrase through env debug wrapper",
			input: `env -v openssl pkcs12 -export -passout pass:opaque-output`,
			want:  `env -v openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through env long debug wrapper",
			input: `env --debug openssl pkcs12 -export -passout pass:opaque-output`,
			want:  `env --debug openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through env null wrapper",
			input: `env -iv0 openssl pkcs12 -export -passout pass:opaque-output`,
			want:  `env -iv0 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through env long null wrapper",
			input: `env --null openssl pkcs12 -export -passout pass:opaque-output`,
			want:  `env --null openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through env utility path wrapper",
			input: `env -P /usr/bin openssl pkcs12 -export -passout pass:opaque-output`,
			want:  `env -P /usr/bin openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through env split string wrapper",
			input: `env -S "openssl pkcs12 -export -passout pass:opaque-output"`,
			want:  `env -S "openssl pkcs12 -export -passout [REDACTED]"`,
		},
		{
			name:  "OpenSSL passphrase through env long split string wrapper",
			input: `env --split-string="openssl pkcs12 -export -passout pass:opaque-output"`,
			want:  `env --split-string="openssl pkcs12 -export -passout [REDACTED]"`,
		},
		{
			name:  "OpenSSL passphrase through separate env long split string wrapper",
			input: `env --split-string "PROFILE=release openssl pkcs12 -export -passout pass:opaque-output"`,
			want:  `env --split-string "PROFILE=release openssl pkcs12 -export -passout [REDACTED]"`,
		},
		{
			name:  "OpenSSL passphrase through attached env split string wrapper",
			input: `env -iS"PROFILE=release openssl pkcs12 -export -passout pass:opaque-output"`,
			want:  `env -iS"PROFILE=release openssl pkcs12 -export -passout [REDACTED]"`,
		},
		{
			name:  "OpenSSL passphrase through timeout wrapper",
			input: `timeout 30 openssl pkcs12 -export -passout pass:opaque-timeout-secret`,
			want:  `timeout 30 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through option-bearing gtimeout wrapper",
			input: `gtimeout --preserve-status --kill-after=5s 30s sudo -u build openssl pkcs12 -export -passout pass:opaque-timeout-secret`,
			want:  `gtimeout --preserve-status --kill-after=5s 30s sudo -u build openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through grouped timeout options and hex duration",
			input: `timeout -fk5s 0x1p0d openssl pkcs12 -export -passout pass:opaque-timeout-secret`,
			want:  `timeout -fk5s 0x1p0d openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through fractional timeout duration",
			input: `timeout .5s openssl pkcs12 -export -passout pass:opaque-timeout-secret`,
			want:  `timeout .5s openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through nohup wrapper",
			input: `nohup openssl pkcs12 -export -passout pass:opaque-nohup-secret`,
			want:  `nohup openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through nohup option terminator",
			input: `/usr/bin/nohup -- env PROFILE=release openssl pkcs12 -export -passout pass:opaque-nohup-secret`,
			want:  `/usr/bin/nohup -- env PROFILE=release openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through nested timeout and nohup wrappers",
			input: `timeout 30 nohup sudo -u build openssl pkcs12 -export -passout pass:opaque-nohup-secret`,
			want:  `timeout 30 nohup sudo -u build openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through bash command string",
			input: `bash -c 'openssl pkcs12 -export -passout pass:opaque-shell-secret'`,
			want:  `bash -c 'openssl pkcs12 -export -passout [REDACTED]'`,
		},
		{
			name:  "keytool password through path-qualified shell command string",
			input: `/bin/sh -c "keytool -list -storepass opaque-shell-secret"`,
			want:  `/bin/sh -c "keytool -list -storepass [REDACTED]"`,
		},
		{
			name:  "OpenSSL passphrase in later shell command",
			input: `sudo -u build env PROFILE=release bash -lc 'echo preparing; timeout 30 openssl pkcs12 -export -passout pass:opaque-shell-secret'`,
			want:  `sudo -u build env PROFILE=release bash -lc 'echo preparing; timeout 30 openssl pkcs12 -export -passout [REDACTED]'`,
		},
		{
			name:  "OpenSSL passphrase through nested shell command strings",
			input: `bash -c 'sh -c "openssl pkcs12 -export -passout pass:opaque-shell-secret"'`,
			want:  `bash -c 'sh -c "openssl pkcs12 -export -passout [REDACTED]"'`,
		},
		{
			name:  "OpenSSL passphrase through shell command delimiter",
			input: `bash --noprofile -c -- 'exec openssl pkcs12 -export -passout pass:opaque-shell-secret'`,
			want:  `bash --noprofile -c -- 'exec openssl pkcs12 -export -passout [REDACTED]'`,
		},
		{
			name:  "OpenSSL passphrase through shell options and exec wrapper",
			input: `bash -O extglob -o posix -ic 'exec -a signer openssl pkcs12 -export -passout pass:opaque-shell-secret'`,
			want:  `bash -O extglob -o posix -ic 'exec -a signer openssl pkcs12 -export -passout [REDACTED]'`,
		},
		{
			name:  "OpenSSL passphrase through ANSI C quoted shell command",
			input: `bash -c $'openssl pkcs12 -export -passout pass:opaque-shell-secret'`,
			want:  `bash -c $'openssl pkcs12 -export -passout [REDACTED]'`,
		},
		{
			name:  "OpenSSL passphrase through nice wrapper",
			input: `nice -n 5 openssl pkcs12 -export -passout pass:opaque-nice-secret`,
			want:  `nice -n 5 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through bare nice wrapper",
			input: `nice openssl pkcs12 -export -passout pass:opaque-nice-secret`,
			want:  `nice openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through GNU nice wrapper",
			input: `gnice --adjustment=-5 timeout 30 openssl pkcs12 -export -passout pass:opaque-nice-secret`,
			want:  `gnice --adjustment=-5 timeout 30 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through traditional nice adjustment",
			input: `/usr/bin/nice --5 sudo -u build openssl pkcs12 -export -passout pass:opaque-nice-secret`,
			want:  `/usr/bin/nice --5 sudo -u build openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through time wrapper",
			input: `/usr/bin/time -al -o timing.txt openssl pkcs12 -export -passout pass:opaque-time-secret`,
			want:  `/usr/bin/time -al -o timing.txt openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through GNU time wrapper",
			input: `gtime --verbose --format='%E' timeout 30 openssl pkcs12 -export -passout pass:opaque-time-secret`,
			want:  `gtime --verbose --format='%E' timeout 30 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through stdbuf wrapper",
			input: `stdbuf -oL -e 0 openssl pkcs12 -export -passout pass:opaque-stdbuf-secret`,
			want:  `stdbuf -oL -e 0 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through GNU stdbuf wrapper",
			input: `gstdbuf --output=L --error 0 nice -n5 openssl pkcs12 -export -passout pass:opaque-stdbuf-secret`,
			want:  `gstdbuf --output=L --error 0 nice -n5 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through setsid wrapper",
			input: `setsid -fw env PROFILE=release openssl pkcs12 -export -passout pass:opaque-setsid-secret`,
			want:  `setsid -fw env PROFILE=release openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through ionice wrapper",
			input: `ionice -c 3 openssl pkcs12 -export -passout pass:opaque-ionice-secret`,
			want:  `ionice -c 3 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through long ionice options",
			input: `ionice --class=best-effort --classdata 4 --ignore sudo -K openssl pkcs12 -export -passout pass:opaque-ionice-secret`,
			want:  `ionice --class=best-effort --classdata 4 --ignore sudo -K openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through caffeinate wrapper",
			input: `caffeinate -di -t 60 -- openssl pkcs12 -export -passout pass:opaque-caffeinate-secret`,
			want:  `caffeinate -di -t 60 -- openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through caffeinate wait wrapper",
			input: `caffeinate -w123 openssl pkcs12 -export -passout pass:opaque-caffeinate-secret`,
			want:  `caffeinate -w123 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through dynamic caffeinate arguments",
			input: `caffeinate -t "$CAFFEINATE_TIMEOUT" -w "$(pgrep -n Finder)" openssl pkcs12 -export -passout pass:opaque-caffeinate-secret`,
			want:  `caffeinate -t "$CAFFEINATE_TIMEOUT" -w "$(pgrep -n Finder)" openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through prefix parsed caffeinate arguments",
			input: `caffeinate -t 1foo -w123abc -t0x10 -w-1 openssl pkcs12 -export -passout pass:opaque-caffeinate-secret`,
			want:  `caffeinate -t 1foo -w123abc -t0x10 -w-1 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through arch wrapper",
			input: `env ARCHPREFERENCE=arm64 arch openssl pkcs12 -export -passout pass:opaque-arch-secret`,
			want:  `env ARCHPREFERENCE=arm64 arch openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through arch options",
			input: `arch -arch x86_64 -d FOO-BAR -e =release openssl pkcs12 -export -passout pass:opaque-arch-secret`,
			want:  `arch -arch x86_64 -d FOO-BAR -e =release openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through xcrun wrapper",
			input: `xcrun --sdk macosx --toolchain default -- openssl pkcs12 -export -passout pass:opaque-xcrun-secret`,
			want:  `xcrun --sdk macosx --toolchain default -- openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through xcrun run mode",
			input: `xcrun -v -n -r openssl pkcs12 -export -passout pass:opaque-xcrun-secret`,
			want:  `xcrun -v -n -r openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through single dash xcrun options",
			input: `xcrun -sdk macosx -toolchain default -verbose -no-cache -kill-cache -run -log openssl pkcs12 -export -passout pass:opaque-xcrun-secret`,
			want:  `xcrun -sdk macosx -toolchain default -verbose -no-cache -kill-cache -run -log openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through launchctl asuser wrapper",
			input: `launchctl asuser 501 openssl pkcs12 -export -passout pass:opaque-launchctl-secret`,
			want:  `launchctl asuser 501 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through launchctl bsexec wrapper",
			input: `launchctl bsexec 123 openssl pkcs12 -export -passout pass:opaque-launchctl-secret`,
			want:  `launchctl bsexec 123 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through launchctl submit wrapper",
			input: `launchctl submit -l signer -o output.log -e error.log -- openssl pkcs12 -export -passout pass:opaque-launchctl-secret`,
			want:  `launchctl submit -l signer -o output.log -e error.log -- openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through launchctl submit executable",
			input: `launchctl submit -l signer -p openssl -- signer pkcs12 -export -passout pass:opaque-launchctl-secret`,
			want:  `launchctl submit -l signer -p openssl -- signer pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through launchctl submit wrapper executable",
			input: `launchctl submit -l signer -p /usr/bin/env -- FOO=1 openssl pkcs12 -export -passout pass:opaque-launchctl-secret`,
			want:  `launchctl submit -l signer -p /usr/bin/env -- FOO=1 openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through chroot wrapper",
			input: `chroot /mnt openssl pkcs12 -export -passout pass:opaque-chroot-secret`,
			want:  `chroot /mnt openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through BSD chroot options",
			input: `sudo -P chroot -u build -g staff -G staff,wheel /mnt env PROFILE=release openssl pkcs12 -export -passout pass:opaque-chroot-secret`,
			want:  `sudo -P chroot -u build -g staff -G staff,wheel /mnt env PROFILE=release openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through GNU chroot options",
			input: `chroot --userspec=build:staff --groups= --skip-chdir . openssl pkcs12 -export -passout pass:opaque-chroot-secret`,
			want:  `chroot --userspec=build:staff --groups= --skip-chdir . openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through Homebrew GNU chroot",
			input: `/opt/homebrew/bin/gchroot --userspec=build:staff /mnt openssl pkcs12 -export -passout pass:opaque-gchroot-secret`,
			want:  `/opt/homebrew/bin/gchroot --userspec=build:staff /mnt openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through MSYS chroot executable",
			input: `C:\msys64\usr\bin\chroot.exe --userspec=build:staff C:\root openssl.exe pkcs12 -export -passout pass:opaque-chroot-exe-secret`,
			want:  `C:\msys64\usr\bin\chroot.exe --userspec=build:staff C:\root openssl.exe pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through FreeBSD chroot option",
			input: `chroot -n /mnt openssl pkcs12 -export -passout pass:opaque-chroot-secret`,
			want:  `chroot -n /mnt openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL passphrase through chroot option terminator",
			input: `chroot -- /mnt openssl pkcs12 -export -passout pass:opaque-chroot-secret`,
			want:  `chroot -- /mnt openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL pkeyutl public key option passphrase",
			input: `openssl pkeyutl -decrypt -inkey key.pem -pkeyopt_passin rsa_padding_mode:opaque-pkeyutl-passphrase`,
			want:  `openssl pkeyutl -decrypt -inkey key.pem -pkeyopt_passin [REDACTED]`,
		},
		{
			name:  "OpenSSL pkeyutl public key option passphrase through wrapper",
			input: `sudo -P /usr/bin/openssl pkeyutl -pkeyopt_passin=option:prefix$(printf opaque-pkeyutl)suffix -inkey key.pem`,
			want:  `sudo -P /usr/bin/openssl pkeyutl -pkeyopt_passin=[REDACTED] -inkey key.pem`,
		},
		{
			name:  "OpenSSL client and server PSK values",
			input: `openssl s_client -connect example.com:443 -psk 001122opaqueclientaabb && C:\\OpenSSL\\bin\\openssl.exe s_server -accept 443 -psk=ffeeddopaqueserverccbb`,
			want:  `openssl s_client -connect example.com:443 -psk [REDACTED] && C:\\OpenSSL\\bin\\openssl.exe s_server -accept 443 -psk=[REDACTED]`,
		},
		{
			name:  "OpenSSL client and server password sources",
			input: `openssl s_client -proxy proxy.example:8080 -proxy_pass pass:opaque-proxy-password -srpuser build -srppass opaque-srp-password && openssl s_server -cert server.pem -dpass=pass:opaque-second-key-password`,
			want:  `openssl s_client -proxy proxy.example:8080 -proxy_pass [REDACTED] -srpuser build -srppass [REDACTED] && openssl s_server -cert server.pem -dpass=[REDACTED]`,
		},
		{
			name:  "OpenSSL double-dash passphrase and PSK options",
			input: `openssl pkeyutl --pkeyopt_passin option:opaque-passphrase -inkey key.pem && openssl s_client --psk=001122opaqueclientaabb`,
			want:  `openssl pkeyutl --pkeyopt_passin [REDACTED] -inkey key.pem && openssl s_client --psk=[REDACTED]`,
		},
		{
			name:  "OpenSSL PSK preserves shell comment prose",
			input: `openssl s_client -psk 001122opaqueclientaabb # note --psk public-comment-value`,
			want:  `openssl s_client -psk [REDACTED] # note --psk public-comment-value`,
		},
		{
			name:  "OpenSSL PSK after dash-leading option argument",
			input: `openssl s_client -connect -- -psk 001122opaqueclientaabb`,
			want:  `openssl s_client -connect -- -psk [REDACTED]`,
		},
		{
			name:  "OpenSSL escaped credential options",
			input: `openssl pkeyutl \-pkeyopt_passin option:opaque-passphrase && openssl s_server \--psk=001122opaquepskaabb`,
			want:  `openssl pkeyutl \-pkeyopt_passin [REDACTED] && openssl s_server \--psk=[REDACTED]`,
		},
		{
			name:  "OpenSSL pkeyutl passphrase from Fish substitution",
			input: `openssl pkeyutl -pkeyopt_passin option:(printf opaque-fish-passphrase) -inkey key.pem`,
			want:  `openssl pkeyutl -pkeyopt_passin [REDACTED] -inkey key.pem`,
		},
		{
			name:  "OpenSSL pkeyutl passphrase from nested substitutions",
			input: `openssl pkeyutl -pkeyopt_passin option:$(printf $(printf opaque-nested-passphrase))`,
			want:  `openssl pkeyutl -pkeyopt_passin [REDACTED]`,
		},
		{
			name:  "OpenSSL pkeyutl passphrase from process substitution",
			input: `openssl pkeyutl -pkeyopt_passin option:<(printf opaque-process-passphrase)`,
			want:  `openssl pkeyutl -pkeyopt_passin [REDACTED]`,
		},
		{
			name:  "OpenSSL pkeyutl passphrase from nested Fish substitutions",
			input: `openssl pkeyutl -pkeyopt_passin option:(printf (printf opaque-nested-fish-passphrase))`,
			want:  `openssl pkeyutl -pkeyopt_passin [REDACTED]`,
		},
		{
			name:  "OpenSSL credential options in ANSI-C quotes",
			input: `openssl s_client $'--psk=001122opaqueclientaabb' && openssl pkeyutl $'-pkeyopt_passin' option:opaque-passphrase`,
			want:  `openssl s_client $'--psk=[REDACTED]' && openssl pkeyutl $'-pkeyopt_passin' [REDACTED]`,
		},
		{
			name:  "OpenSSL credential options with ANSI-C escaped dashes",
			input: `openssl pkeyutl $'\x2dpkeyopt_passin' option:opaque-hex-passphrase && openssl pkeyutl $'\u002dpkeyopt_passin=option:opaque-unicode-passphrase'`,
			want:  `openssl pkeyutl $'\x2dpkeyopt_passin' [REDACTED] && openssl pkeyutl $'\u002dpkeyopt_passin=[REDACTED]'`,
		},
		{
			name:  "OpenSSL credential option with ANSI-C escaped separator",
			input: `openssl pkeyutl $'\x2dpkeyopt_passin\x3doption:opaque-encoded-separator-passphrase'`,
			want:  `openssl pkeyutl [REDACTED]`,
		},
		{
			name:  "OpenSSL credential options in locale quotes",
			input: `openssl s_client $"--psk=001122opaqueclientaabb" && openssl pkeyutl $"-pkeyopt_passin" option:opaque-passphrase`,
			want:  `openssl s_client $"--psk=[REDACTED]" && openssl pkeyutl $"-pkeyopt_passin" [REDACTED]`,
		},
		{
			name:  "OpenSSL credential nested in Fish option value",
			input: `openssl s_client -connect (openssl pkeyutl --pkeyopt_passin opaque-inner-passphrase)`,
			want:  `openssl s_client -connect (openssl pkeyutl --pkeyopt_passin [REDACTED])`,
		},
		{
			name:  "OpenSSL credentials in Fish variable slice substitutions",
			input: `echo $PATH[(openssl s_client --psk opaque-fish-slice-secret)]; set x $arr[(openssl pkeyutl --pkeyopt_passin opaque-fish-slice-passphrase)]; echo $PATH[1][(openssl s_client --psk opaque-chained-slice-secret)]; echo $$arr[1][(openssl s_client --psk opaque-indirect-slice-secret)]`,
			want:  `echo $PATH[(openssl s_client --psk [REDACTED])]; set x $arr[(openssl pkeyutl --pkeyopt_passin [REDACTED])]; echo $PATH[1][(openssl s_client --psk [REDACTED])]; echo $$arr[1][(openssl s_client --psk [REDACTED])]`,
		},
		{
			name:  "OpenSSL PSK inside subshell group",
			input: `(openssl s_client -psk 001122opaqueclientaabb)`,
			want:  `(openssl s_client -psk [REDACTED])`,
		},
		{
			name:  "OpenSSL PSK inside conditional subshell group",
			input: `if (openssl s_client -psk 001122opaqueclientaabb); then :; fi`,
			want:  `if (openssl s_client -psk [REDACTED]); then :; fi`,
		},
		{
			name:  "keytool keystore and key passwords",
			input: `keytool -importkeystore -srcstorepass opaque-source-store -deststorepass=opaque-destination-store -srckeypass "opaque source key" -destkeypass 'opaque destination key' -storepass opaque-store -keypass opaque-key`,
			want:  `keytool -importkeystore -srcstorepass [REDACTED] -deststorepass=[REDACTED] -srckeypass [REDACTED] -destkeypass [REDACTED] -storepass [REDACTED] -keypass [REDACTED]`,
		},
		{
			name:  "Windows keytool password sources",
			input: `C:\Java\bin\keytool.exe -list -storepass:env STORE_PASSWORD -keypass:file key-password.txt`,
			want:  `C:\Java\bin\keytool.exe -list -storepass:env [REDACTED] -keypass:file [REDACTED]`,
		},
		{
			name:  "attached macOS security credentials",
			input: `security set-keychain-password -oopaque-old -popaque-new build.keychain && security add-generic-password -wopaque-generic -Xdeadbeef build.keychain && security import signing.p12 -Popaque-import`,
			want:  `security set-keychain-password -o[REDACTED] -p[REDACTED] build.keychain && security add-generic-password -w[REDACTED] -X[REDACTED] build.keychain && security import signing.p12 -P[REDACTED]`,
		},
		{
			name:  "macOS security attached password long-form spelling",
			input: `security unlock-keychain -password build.keychain`,
			want:  `security unlock-keychain -p[REDACTED] build.keychain`,
		},
		{
			name:  "sshpass password argument",
			input: `sshpass -p --opaque-ssh-password ssh build@example.com`,
			want:  `sshpass -p [REDACTED] ssh build@example.com`,
		},
		{
			name:  "sshpass attached grouped password argument",
			input: `sudo -P /usr/bin/sshpass -vp=--opaque-ssh-password ssh build@example.com`,
			want:  `sudo -P /usr/bin/sshpass -vp=[REDACTED] ssh build@example.com`,
		},
		{
			name:  "sshpass password from command substitution",
			input: "sshpass -v \\\n-p \"prefix$(printf opaque-ssh-password)suffix\" ssh build@example.com",
			want:  "sshpass -v \\\n-p [REDACTED] ssh build@example.com",
		},
		{
			name:  "Windows sshpass attached password argument",
			input: `.\\bin\\sshpass.exe -p--opaque-ssh-password ssh build@example.com`,
			want:  `.\\bin\\sshpass.exe -p[REDACTED] ssh build@example.com`,
		},
		{
			name:  "ssh-keygen old and new passphrases",
			input: `ssh-keygen -p -P "opaque old passphrase" -N '--opaque-new-passphrase' -f id_ed25519`,
			want:  `ssh-keygen -p -P [REDACTED] -N [REDACTED] -f id_ed25519`,
		},
		{
			name:  "Windows ssh-keygen attached passphrases through wrapper",
			input: `sudo -P C:\\Windows\\System32\\OpenSSH\\ssh-keygen.exe -p -Popaque-old-passphrase -N=opaque-new-passphrase -f id_ed25519`,
			want:  `sudo -P C:\\Windows\\System32\\OpenSSH\\ssh-keygen.exe -p -P[REDACTED] -N=[REDACTED] -f id_ed25519`,
		},
		{
			name:  "ssh-keygen passphrases through shell command string",
			input: `bash -c 'ssh-keygen -p -P prefix$(printf opaque-old)suffix -N opaque-new -f id_ed25519'`,
			want:  `bash -c 'ssh-keygen -p -P [REDACTED] -N [REDACTED] -f id_ed25519'`,
		},
		{
			name:  "ssh-keygen grouped passphrase option",
			input: `env PROFILE=release /usr/bin/ssh-keygen -qN--opaque-new-passphrase -f id_ed25519`,
			want:  `env PROFILE=release /usr/bin/ssh-keygen -qN[REDACTED] -f id_ed25519`,
		},
		{
			name:  "keytool through option-bearing wrappers",
			input: `sudo -u build env -i PROFILE=release keytool -list -storepass opaque-store`,
			want:  `sudo -u build env -i PROFILE=release keytool -list -storepass [REDACTED]`,
		},
		{
			name:  "OpenSSL through option-bearing wrapper",
			input: `sudo --user=build openssl pkcs12 -passout pass:opaque-output`,
			want:  `sudo --user=build openssl pkcs12 -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL through continued wrapper options",
			input: "sudo \\\n-P openssl pkcs12 -passout pass:opaque-output",
			want:  "sudo \\\n-P openssl pkcs12 -passout [REDACTED]",
		},
		{
			name:  "OpenSSL key after similarly named wrapper option",
			input: `sudo -K openssl enc -K opaque-key -in plaintext`,
			want:  `sudo -K openssl enc -K [REDACTED] -in plaintext`,
		},
		{
			name:  "OpenSSL through wrapper with quoted option argument",
			input: `sudo -p "enter credentials: " openssl pkcs12 -export -passout pass:opaque-output`,
			want:  `sudo -p "enter credentials: " openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL through wrapper with empty quoted option argument",
			input: `sudo -p "" "/usr/bin/openssl" pkcs12 -export -passout pass:opaque-output`,
			want:  `sudo -p "" "/usr/bin/openssl" pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL through wrapper with escaped quoted option argument",
			input: `sudo -p "enter \"credentials\": " openssl pkcs12 -export -passout pass:opaque-output`,
			want:  `sudo -p "enter \"credentials\": " openssl pkcs12 -export -passout [REDACTED]`,
		},
		{
			name:  "OpenSSL through env split string with quoted wrapper argument",
			input: `env -S "sudo -p 'enter credentials: ' openssl pkcs12 -export -passout pass:opaque-output"`,
			want:  `env -S "sudo -p 'enter credentials: ' openssl pkcs12 -export -passout [REDACTED]"`,
		},
		{
			name:  "OpenSSL through env split string shell command",
			input: `env -S "sh -c 'openssl pkcs12 -export -passout pass:opaque-output'"`,
			want:  `env -S "sh -c 'openssl pkcs12 -export -passout [REDACTED]'"`,
		},
		{
			name:  "OpenSSL through attached env split string shell command",
			input: `env --split-string="sh -c 'openssl pkcs12 -export -passout pass:opaque-output'"`,
			want:  `env --split-string="sh -c 'openssl pkcs12 -export -passout [REDACTED]'"`,
		},
		{
			name:  "OpenSSL through escaped env split string command",
			input: `env --split-string=openssl\ pkcs12\ -export\ -passout\ pass:opaque-output`,
			want:  `env --split-string=[REDACTED]`,
		},
		{
			name:  "keytool through doas and command wrappers",
			input: `doas -u build command -p keytool -list -storepass opaque-store`,
			want:  `doas -u build command -p keytool -list -storepass [REDACTED]`,
		},
		{
			name:  "Zip password argument",
			input: `zip -P opaque-zip-secret archive.zip file`,
			want:  `zip -P [REDACTED] archive.zip file`,
		},
		{
			name:  "Zip password after unindented continuation",
			input: "zip \\\n-Popaque-zip-secret archive.zip file",
			want:  "zip \\\n-P[REDACTED] archive.zip file",
		},
		{
			name:  "Zip password through wrapper",
			input: `sudo -u build /usr/bin/zip -P="opaque zip secret" archive.zip file`,
			want:  `sudo -u build /usr/bin/zip -P=[REDACTED] archive.zip file`,
		},
		{
			name:  "Zip password after similarly named wrapper option",
			input: `sudo -P zip -P opaque-zip-secret archive.zip file`,
			want:  `sudo -P zip -P [REDACTED] archive.zip file`,
		},
		{
			name:  "Zip password through continued xargs wrapper",
			input: "xargs \\\n-P 4 zip -P opaque-zip-secret archive.zip file",
			want:  "xargs \\\n-P 4 zip -P [REDACTED] archive.zip file",
		},
		{
			name:  "Zip password through continued sudo wrapper",
			input: "sudo \\\n-P zip -P opaque-zip-secret archive.zip file",
			want:  "sudo \\\n-P zip -P [REDACTED] archive.zip file",
		},
		{
			name:  "Zip password through continued env wrapper",
			input: "env \\\n-P /usr/bin zip -P opaque-zip-secret archive.zip file",
			want:  "env \\\n-P /usr/bin zip -P [REDACTED] archive.zip file",
		},
		{
			name:  "Windows Zip password argument",
			input: `C:\Tools\zip.exe -P opaque-zip-secret archive.zip file`,
			want:  `C:\Tools\zip.exe -P [REDACTED] archive.zip file`,
		},
		{
			name:  "Unzip password argument",
			input: `unzip -P opaque-zip-secret archive.zip`,
			want:  `unzip -P [REDACTED] archive.zip`,
		},
		{
			name:  "OpenSSL passphrase in command substitution",
			input: `result=$(openssl pkcs12 -export -passout pass:opaque-substitution-secret)`,
			want:  `result=$(openssl pkcs12 -export -passout [REDACTED])`,
		},
		{
			name:  "OpenSSL passphrase in backtick substitution",
			input: "echo `openssl pkcs12 -export -passout pass:opaque-substitution-secret`",
			want:  "echo `openssl pkcs12 -export -passout [REDACTED]`",
		},
		{
			name:  "OpenSSL passphrase in process substitution",
			input: `diff <(openssl pkcs12 -export -passout pass:opaque-substitution-secret) expected.txt`,
			want:  `diff <(openssl pkcs12 -export -passout [REDACTED]) expected.txt`,
		},
		{
			name:  "combined curl user and certificate credentials",
			input: `curl --user alice:opaque-user --cert client.p12:opaque-cert https://example.test`,
			want:  `curl --user [REDACTED] --cert client.p12:[REDACTED] https://example.test`,
		},
		{name: "redis-cli password", input: `redis-cli -a opaque-redis-secret PING`, want: `redis-cli -a [REDACTED] PING`},
		{name: "redis-cli attached password", input: `redis-cli -a=opaque-redis-secret PING`, want: `redis-cli -a=[REDACTED] PING`},
		{name: "redis-cli quoted password flag", input: `redis-cli '-a' opaque-redis-secret PING`, want: `redis-cli '-a' [REDACTED] PING`},
		{name: "redis-cli behind sudo", input: `sudo -u build /usr/local/bin/redis-cli -a opaque-redis-secret PING`, want: `sudo -u build /usr/local/bin/redis-cli -a [REDACTED] PING`},
		{name: "redis-cli inside sh -c", input: `sh -c "redis-cli -a opaque-redis-secret PING"`, want: `sh -c "redis-cli -a [REDACTED] PING"`},
	})
}

func TestRedactSensitiveTextToolUnchanged(t *testing.T) {
	tests := []struct {
		name   string
		inputs []string
	}{
		{
			name: "ScopesKubectlSecretLiterals",
			inputs: []string{
				`echo kubectl create secret generic foo --from-literal=custom=public-value`,
				`sudo echo kubectl create secret generic foo --from-literal=custom=public-value`,
				`sudo -u build echo kubectl create secret generic foo --from-literal=custom=public-value`,
				`env -v echo kubectl create secret generic foo --from-literal=custom=public-value`,
				`env -S "echo kubectl create secret generic foo --from-literal=custom=public-value"`,
				`kubectl create configmap foo --from-literal=custom=public-value`,
				`kubectl get pods create secret generic foo --from-literal=custom=public-value`,
				`kubectl run demo -- echo create secret --from-literal=custom=public-value`,
				"kubectl create\nsecret generic foo --from-literal=custom=public-value",
			},
		},
		{
			name: "ScopesSecurityCredentialArguments",
			inputs: []string{
				`sudo -p public-prompt security unlock-keychain build.keychain`,
				`sudo -P security unlock-keychain build.keychain`,
				`echo security unlock-keychain -p public-value build.keychain`,
				`sudo echo security unlock-keychain -p public-value build.keychain`,
				`security export -p output.pem -o exported.pem`,
				`security import signing.cer -k build.keychain`,
				`security list-keychains -p public-value`,
				`tool -p public-value`,
			},
		},
		{
			name: "ScopesKeytoolCredentialArguments",
			inputs: []string{
				`echo keytool -list -storepass public-value`,
				`sudo echo keytool -list -storepass public-value`,
				`echo keytool.exe -list -storepass:env PUBLIC_VALUE`,
				`tool -storepass public-value`,
				`keytool -list -keystore public-value`,
			},
		},
		{
			name: "ScopesJarsignerCredentialArguments",
			inputs: []string{
				`echo jarsigner -storepass public-value signed.jar alias`,
				`sudo echo jarsigner -keypass public-value signed.jar alias`,
				`tool -storepass public-value`,
				`jarsigner -keystore public-value signed.jar alias`,
				`jarsigner -signedjar public-output.jar input.jar alias`,
			},
		},
		{
			name: "ScopesDockerLoginCredentialArguments",
			inputs: []string{
				`sudo -p public-prompt docker login registry.example`,
				`echo docker login -p public-value registry.example`,
				`sudo echo docker login -p public-value registry.example`,
				`docker run -p 8080:80 image`,
				`docker run image login -p public-value`,
				`docker login --password-stdin registry.example`,
				`docker --version login -p public-value registry.example`,
				`tool login -p public-value`,
			},
		},
		{
			name: "ScopesZipCredentialArguments",
			inputs: []string{
				`sudo -P zip archive.zip file`,
				`sudo -P unzip archive.zip`,
				`echo zip -P public-value archive.zip file`,
				`sudo echo zip -P public-value archive.zip file`,
				`tool -P public-value`,
				`zipinfo -P public-value archive.zip`,
			},
		},
		{
			name: "PreservesCurlCookieFilenames",
			inputs: []string{
				`curl --cookie ./cookies.txt https://example.test`,
				`curl --cookie=./cookies.txt https://example.test`,
				`curl -b "$TMPDIR/cookies.jar" https://example.test`,
				`curl -b./cookies.jar https://example.test`,
				`cookie = "./cookies.txt"`,
			},
		},
		{
			name: "PreservesNonCurlShortUArguments",
			inputs: []string{
				`git diff -u HEAD~1:README.md HEAD:README.md`,
				`diff -u before:file after:file`,
			},
		},
		{
			name: "ScopesCurlCertificatePasswordsToCurl",
			inputs: []string{
				`grep -E "host:port" logfile`,
				`grep --cert client.p12:public-pattern logfile`,
				`echo curl --cert client.p12:public-example`,
			},
		},
		{
			name: "PreservesNonCredentialRedisCLIArguments",
			inputs: []string{
				`redis-cli GET -akey`,
				`redis-cli -aopaque-not-an-option PING`,
				`echo redis-cli -a public-example PING`,
			},
		},
		{
			name: "PreservesCurlCertificateWithoutPassword",
			inputs: []string{
				`curl --cert client.pem https://example.test`,
				`curl --cert="client cert.pem" https://example.test`,
				`curl -Eclient.p12 https://example.test`,
				`cert = "client cert.pem"`,
				`proxy-cert: client.p12`,
				`cert = C:\client.p12`,
			},
		},
		{
			name: "PreservesAttachedBenignCurlHeader",
			inputs: []string{
				`curl -HAccept:application/json https://example.test`,
				`curl -H Accept:application/json https://example.test`,
				`curl --header=Accept:application/json https://example.test`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertRedactSensitiveTextUnchanged(t, tt.inputs...)
		})
	}
}
