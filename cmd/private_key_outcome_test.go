package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunUnusableCredentialSetupIsAuthErrorWithDiagnostic(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "AuthKey_KEY123.p8")
	tests := []struct {
		name          string
		config        string
		configMode    os.FileMode
		globalConfig  string
		env           map[string]string
		wantStderr    string
		wantHint      string
		wantDiagnosis shared.DiagnosticCode
		wantParameter string
	}{
		{
			name:          "missing private key file",
			env:           map[string]string{"ASC_KEY_ID": "KEY123", "ASC_ISSUER_ID": "ISSUER123", "ASC_PRIVATE_KEY_PATH": keyPath},
			wantStderr:    "invalid private key: private key file not found",
			wantHint:      "Hint: Put the private key file back at that path, or set its path in ASC_PRIVATE_KEY_PATH, or for a stored profile run `asc auth login` again with the same --name, adding --bypass-keychain --local if",
			wantDiagnosis: shared.DiagnosticFileNotFound,
			wantParameter: "--private-key",
		},
		{
			name:          "Enterprise key path is a folder",
			env:           map[string]string{"ASC_KEY_ID": "KEY123", "ASC_ISSUER_ID": "ISSUER123", "ASC_KEY_TYPE": "enterprise", "ASC_PRIVATE_KEY_PATH": filepath.Dir(keyPath)},
			wantStderr:    "invalid private key: private key path is a directory",
			wantHint:      "create a new key at https://developer.apple.com under Users and Access > Integrations.",
			wantDiagnosis: shared.DiagnosticFileInvalidFormat,
			wantParameter: "--private-key",
		},
		{
			name:          "undecodable private key variable",
			env:           map[string]string{"ASC_KEY_ID": "KEY123", "ASC_ISSUER_ID": "ISSUER123", "ASC_PRIVATE_KEY_B64": "!!!"},
			wantStderr:    "invalid private key environment: ASC_PRIVATE_KEY_B64: illegal base64 data",
			wantDiagnosis: shared.DiagnosticInvalidInput,
		},
		{
			name:          "unreadable config file",
			config:        `{}`,
			configMode:    0o000,
			wantStderr:    "failed to read config: ",
			wantHint:      "set ASC_CONFIG_PATH",
			wantDiagnosis: shared.DiagnosticFilePermissionDenied,
		},
		{
			name:          "strict auth with an ignored key ID variable",
			config:        `{"key_id":"KEY123","issuer_id":"ISSUER123","private_key_path":"` + filepath.ToSlash(keyPath) + `"}`,
			configMode:    0o600,
			env:           map[string]string{"ASC_STRICT_AUTH": "1", "ASC_KEY_ID": "OTHER456"},
			wantStderr:    "mixed authentication sources detected: ASC_KEY_ID ignored",
			wantDiagnosis: shared.DiagnosticConflictingInput,
		},
		{
			name:          "default profile without a private key",
			config:        `{"default_key_name":"main","keys":[{"name":"main","key_id":"KEY123","issuer_id":"ISSUER123"}]}`,
			configMode:    0o600,
			wantStderr:    `incomplete credentials for profile "main"`,
			wantDiagnosis: shared.DiagnosticRequiredInputMissing,
		},
		{
			name:          "invalid config value",
			config:        `{"timeout":"soon"}`,
			configMode:    0o600,
			wantStderr:    "failed to validate config: invalid configuration: timeout",
			wantDiagnosis: shared.DiagnosticFileInvalidFormat,
		},
		{
			name:          "bearer token with a profile",
			env:           map[string]string{"ASC_BEARER_TOKEN": "header.payload.signature", "ASC_PROFILE": "main"},
			wantStderr:    `ASC_BEARER_TOKEN cannot be combined with profile "main"`,
			wantDiagnosis: shared.DiagnosticConflictingInput,
		},
		{
			name:          "unknown profile with a config that holds no credentials",
			config:        `{}`,
			configMode:    0o600,
			env:           map[string]string{"ASC_PROFILE": "nope"},
			wantStderr:    `credentials not found for profile "nope"; no profiles are configured`,
			wantDiagnosis: shared.DiagnosticInvalidInput,
			wantParameter: "--profile",
		},
		{
			name:          "saved profiles without a default",
			config:        `{"keys":[{"name":"a","key_id":"KEY123","issuer_id":"ISSUER123","private_key_path":"` + filepath.ToSlash(keyPath) + `"},{"name":"b","key_id":"KEY456","issuer_id":"ISSUER123","private_key_path":"` + filepath.ToSlash(keyPath) + `"}]}`,
			configMode:    0o600,
			wantStderr:    "no default profile is selected; available profiles: a, b",
			wantHint:      "asc auth switch --name NAME",
			wantDiagnosis: shared.DiagnosticRequiredInputMissing,
			wantParameter: "--profile",
		},
		{
			name:       "config that holds no credentials",
			config:     `{"app_id":"123"}`,
			configMode: 0o600,
			wantStderr: "config.json has no API key. Run 'asc auth login', or add a key to that file",
		},
		{
			name:       "only saved profile without a private key",
			config:     `{"keys":[{"name":"a","key_id":"KEY123","issuer_id":"ISSUER123"}]}`,
			configMode: 0o600,
			wantStderr: `profile "a" in the config file is missing private_key_path`,
		},
		{
			name:         "repo config without keys when the global profile lacks a private key",
			config:       `{"app_id":"123"}`,
			configMode:   0o600,
			globalConfig: `{"keys":[{"name":"a","key_id":"KEY123","issuer_id":"ISSUER123"}]}`,
			wantStderr:   `profile "a" in the config file is missing private_key_path`,
		},
		{
			name:       "top-level key without a private key",
			config:     `{"key_id":"KEY123","issuer_id":"ISSUER123"}`,
			configMode: 0o600,
			wantStderr: "the top-level key in the config file is missing private_key_path",
		},
		{
			name:       "saved key without a name",
			config:     `{"keys":[{"key_id":"KEY123","issuer_id":"ISSUER123","private_key_path":"` + filepath.ToSlash(keyPath) + `"}]}`,
			configMode: 0o600,
			wantStderr: "a key in the config file is missing name",
		},
		{
			name:          "unparsable config file",
			config:        `{"keys":[`,
			configMode:    0o600,
			wantStderr:    "failed to parse config",
			wantDiagnosis: shared.DiagnosticFileInvalidFormat,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.configMode == 0 && test.config != "" && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("file modes do not deny reads here")
			}
			resetReportFlags(t)
			resetSelectedProfile(t)
			configPath := filepath.Join(t.TempDir(), "config.json")
			t.Setenv("ASC_CONFIG_PATH", configPath)
			if test.globalConfig != "" {
				home := t.TempDir()
				repo := t.TempDir()
				for dir, contents := range map[string]string{home: test.globalConfig, repo: test.config} {
					if err := os.MkdirAll(filepath.Join(dir, ".asc"), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, ".asc", "config.json"), []byte(contents), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				t.Setenv("HOME", home)
				t.Setenv("ASC_CONFIG_PATH", "")
				t.Chdir(repo)
			} else if test.config != "" {
				if err := os.WriteFile(configPath, []byte(test.config), test.configMode); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			for _, name := range []string{"ASC_PROFILE", "ASC_KEY_ID", "ASC_ISSUER_ID", "ASC_KEY_TYPE", "ASC_PRIVATE_KEY_PATH", "ASC_PRIVATE_KEY", "ASC_PRIVATE_KEY_B64", "ASC_STRICT_AUTH", "ASC_BEARER_TOKEN", "ASC_BEARER_TOKEN_COMMAND"} {
				t.Setenv(name, test.env[name])
			}

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				gotExitCode = exitCode
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run([]string{"apps", "list"}, "4.0.0"); code != ExitAuth {
					t.Errorf("Run() exit code = %d, want %d", code, ExitAuth)
				}
			})

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			wantHint := test.wantHint
			if wantHint == "" {
				wantHint = "asc auth login"
			}
			if !strings.Contains(stderr, test.wantStderr) || !strings.Contains(stderr, wantHint) {
				t.Fatalf("stderr = %q, want %q and a hint naming %q", stderr, test.wantStderr, wantHint)
			}
			if gotExitCode != ExitAuth ||
				gotContext.OutcomeKind != telemetry.OutcomeAuthError ||
				gotContext.DiagnosticCode != string(test.wantDiagnosis) ||
				gotContext.FailureParameter != test.wantParameter {
				t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
			}
		})
	}
}
