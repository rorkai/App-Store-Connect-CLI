package cmd

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunStoreKitMissingCredentialsIsAuthError(t *testing.T) {
	const remediation = "run 'asc storekit auth login' to store StoreKit credentials, set ASC_STOREKIT_* environment credentials, or pass --storekit-profile"
	history := []string{"storekit", "transactions", "history", "--transaction-id", "1", "--environment", "sandbox"}

	tests := []struct {
		name       string
		config     string
		args       []string
		wantStderr string
	}{
		{
			name:       "history without config",
			args:       history,
			wantStderr: "Error: storekit transactions history: configuration not found; " + remediation,
		},
		{
			name:       "history without default profile",
			config:     `{}`,
			args:       history,
			wantStderr: "Error: storekit transactions history: default StoreKit credentials not found; " + remediation,
		},
		{
			name:       "history with unknown profile",
			config:     `{}`,
			args:       append(append([]string{}, history...), "--storekit-profile", "Missing"),
			wantStderr: `Error: storekit transactions history: StoreKit credentials not found for profile "Missing"`,
		},
		{
			name: "status validate without config",
			args: []string{"storekit", "auth", "status", "--validate", "--environment", "sandbox"},
			wantStderr: "Warning: active StoreKit authentication could not be resolved: configuration not found; " + remediation + "\n" +
				"Error: storekit auth status: no credentials available to validate: configuration not found; " + remediation,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			tempDir := t.TempDir()
			for _, key := range []string{
				"ASC_STOREKIT_PROFILE", "ASC_STOREKIT_STRICT_AUTH", "ASC_STOREKIT_KEY_ID",
				"ASC_STOREKIT_ISSUER_ID", "ASC_STOREKIT_PRIVATE_KEY", "ASC_STOREKIT_PRIVATE_KEY_B64",
				"ASC_STOREKIT_PRIVATE_KEY_PATH", "ASC_STOREKIT_BUNDLE_ID", "ASC_STOREKIT_ENVIRONMENT",
			} {
				t.Setenv(key, "")
			}
			configPath := filepath.Join(tempDir, "config.json")
			t.Setenv("HOME", tempDir)
			t.Setenv("ASC_CONFIG_PATH", configPath)
			t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
			if test.config != "" {
				if err := os.WriteFile(configPath, []byte(test.config), 0o600); err != nil {
					t.Fatalf("WriteFile() error: %v", err)
				}
			}

			originalTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })
			http.DefaultTransport = metadataApplyRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Fatalf("unexpected request without credentials: %s %s", req.Method, req.URL)
				return nil, nil
			})

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				gotExitCode = exitCode
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "5.15.0"); code != ExitAuth {
					t.Errorf("Run() exit code = %d, want %d", code, ExitAuth)
				}
			})

			if stdout != "" {
				t.Errorf("stdout = %q, want empty", stdout)
			}
			if strings.TrimSpace(stderr) != test.wantStderr {
				t.Errorf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if gotExitCode != ExitAuth ||
				gotContext.OutcomeKind != telemetry.OutcomeAuthError ||
				gotContext.FailureStage != telemetry.FailureStageValidation {
				t.Fatalf("telemetry exit=%d outcome=%q stage=%q, want exit=%d outcome=%q stage=%q",
					gotExitCode, gotContext.OutcomeKind, gotContext.FailureStage,
					ExitAuth, telemetry.OutcomeAuthError, telemetry.FailureStageValidation)
			}
		})
	}
}
