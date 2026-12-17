package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

type metadataUsageRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn metadataUsageRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestRunMetadataRequiredInputsAreConciseAndStructured(t *testing.T) {
	resetReportFlags(t)
	for _, key := range []string{
		"ASC_APP_ID", "ASC_PROFILE", "ASC_KEY_ID", "ASC_ISSUER_ID", "ASC_PRIVATE_KEY_PATH",
		"ASC_PRIVATE_KEY", "ASC_PRIVATE_KEY_B64", "ASC_KEY_TYPE", "ASC_STRICT_AUTH",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = metadataUsageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return nil, errors.New("metadata required-input validation unexpectedly reached the network: " + req.URL.String())
	})

	tests := []struct {
		name          string
		args          []string
		wantError     string
		wantStderr    string
		wantParameter string
	}{
		{
			name:          "pull missing app",
			args:          []string{"metadata", "pull", "--version", "1.2.3", "--dir", "./metadata"},
			wantError:     "--app is required (or set ASC_APP_ID)",
			wantParameter: "--app",
		},
		{
			name:          "pull missing dir",
			args:          []string{"metadata", "pull", "--app", "app-1", "--version", "1.2.3"},
			wantError:     "--dir is required. Pass the local directory to write the metadata files to, for example: asc metadata pull --app APP_ID --version VERSION --dir ./metadata",
			wantParameter: "--dir",
		},
		{
			name:          "push missing app",
			args:          []string{"metadata", "push", "--version", "1.2.3", "--dir", "./metadata"},
			wantError:     "--app is required (or set ASC_APP_ID)",
			wantParameter: "--app",
		},
		{
			name:          "push missing version",
			args:          []string{"metadata", "push", "--app", "app-1", "--dir", "./metadata"},
			wantError:     "--version is required. Pass the App Store version string, for example --version 1.2.3. If you have version localizations, match the folder under version/ in --dir.",
			wantParameter: "--version",
		},
		{
			name:          "push missing dir",
			args:          []string{"metadata", "push", "--app", "app-1", "--version", "1.2.3"},
			wantError:     "--dir is required",
			wantParameter: "--dir",
		},
		{
			name:          "plan missing app",
			args:          []string{"metadata", "plan", "--version", "1.2.3", "--dir", "./metadata"},
			wantError:     "--app is required (or set ASC_APP_ID)",
			wantParameter: "--app",
		},
		{
			name:          "plan missing version",
			args:          []string{"metadata", "plan", "--app", "app-1", "--dir", "./metadata"},
			wantError:     "--version is required. Pass the App Store version string, for example --version 1.2.3. If you have version localizations, match the folder under version/ in --dir.",
			wantParameter: "--version",
		},
		{
			name:          "plan missing dir",
			args:          []string{"metadata", "plan", "--app", "app-1", "--version", "1.2.3"},
			wantError:     "--dir is required",
			wantParameter: "--dir",
		},
		{
			name:          "apply missing app",
			args:          []string{"metadata", "apply", "--version", "1.2.3", "--dir", "./metadata"},
			wantError:     "--app is required (or set ASC_APP_ID)",
			wantParameter: "--app",
		},
		{
			name:          "apply missing version",
			args:          []string{"metadata", "apply", "--app", "app-1", "--dir", "./metadata"},
			wantError:     "--version is required. Pass the App Store version string, for example --version 1.2.3. If you have version localizations, match the folder under version/ in --dir.",
			wantParameter: "--version",
		},
		{
			name:          "apply missing dir",
			args:          []string{"metadata", "apply", "--app", "app-1", "--version", "1.2.3"},
			wantError:     "--dir is required",
			wantParameter: "--dir",
		},
		{
			name:          "validate missing dir",
			args:          []string{"metadata", "validate"},
			wantError:     "--dir is required",
			wantParameter: "--dir",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				gotExitCode = exitCode
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.2.3"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			want := test.wantStderr
			if want == "" {
				want = "Error: " + test.wantError + "\n"
			}
			if stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
			if strings.Contains(stderr, "DESCRIPTION") || strings.Contains(stderr, "USAGE") || strings.Contains(stderr, "FLAGS") {
				t.Fatalf("required-input failure dumped command help: %q", stderr)
			}
			if gotExitCode != ExitUsage ||
				gotContext.ErrorKind != telemetry.ErrorKindMissingRequired ||
				gotContext.FailureStage != telemetry.FailureStageValidation ||
				gotContext.OutcomeKind != telemetry.OutcomeUsageError ||
				gotContext.FailureParameter != test.wantParameter ||
				gotContext.DiagnosticCode != string(shared.DiagnosticRequiredInputMissing) {
				t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
			}
		})
	}
}

func TestRunMetadataAmbiguousVersionRetainsMissingPlatformClassification(t *testing.T) {
	resetReportFlags(t)
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeRunTestECDSAPEM(t, keyPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "missing.json"))
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STRICT_AUTH", "")
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_TIMEOUT", "1s")
	t.Setenv("ASC_APP_ID", "")
	resetSelectedProfile(t)

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = metadataUsageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/123/appStoreVersions" {
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"data":[
				{"type":"appStoreVersions","id":"version-ios","attributes":{"versionString":"1.2.3","platform":"IOS"}},
				{"type":"appStoreVersions","id":"version-mac","attributes":{"versionString":"1.2.3","platform":"MAC_OS"}}
			],"links":{"next":""}}`)),
		}, nil
	})

	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
	var gotContext telemetry.EventContext
	var gotExitCode int
	emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
		gotExitCode = exitCode
		gotContext = eventContext
	}

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"metadata", "pull", "--app", "123", "--version", "1.2.3", "--dir", filepath.Join(tempDir, "metadata")}, "1.2.3"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, `pass --platform with one of:`) {
		t.Fatalf("stderr = %q, want platform guidance", stderr)
	}
	if gotExitCode != ExitUsage ||
		gotContext.ErrorKind != telemetry.ErrorKindMissingRequired ||
		gotContext.FailureStage != telemetry.FailureStageValidation ||
		gotContext.OutcomeKind != telemetry.OutcomeUsageError ||
		gotContext.FailureParameter != "--platform" ||
		gotContext.DiagnosticCode != "" {
		t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
	}
}

func TestRunMetadataLocalizationAndVersionDiagnosticsJSONAndText(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = metadataUsageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return nil, errors.New("offline validation unexpectedly reached the network: " + req.URL.String())
	})

	runCase := func(t *testing.T, args []string, wantExit int, wantType, wantParam, wantTextHint, wantJSONHint string, forbidInJSON ...string) string {
		t.Helper()

		_, textStderr := captureCommandOutput(t, func() {
			if code := Run(args, "1.2.3"); code != wantExit {
				t.Fatalf("text Run(%v) exit = %d, want %d", args, code, wantExit)
			}
		})
		if wantTextHint != "" && !strings.Contains(textStderr, wantTextHint) {
			t.Fatalf("text stderr = %q, missing %q", textStderr, wantTextHint)
		}

		originalEmitTelemetry := emitTelemetry
		t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
		var gotExit int
		var gotCtx telemetry.EventContext
		emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
			gotExit = exitCode
			gotCtx = eventContext
		}

		_, jsonStderr := captureCommandOutput(t, func() {
			jsonArgs := append([]string{"--error-format=json"}, args...)
			if code := Run(jsonArgs, "1.2.3"); code != wantExit {
				t.Fatalf("json Run(%v) exit = %d, want %d", jsonArgs, code, wantExit)
			}
		})
		var envelope struct {
			Error jsonError `json:"error"`
		}
		if err := json.Unmarshal([]byte(jsonStderr), &envelope); err != nil {
			t.Fatalf("decode json stderr %q: %v", jsonStderr, err)
		}
		if gotExit != wantExit || envelope.Error.ExitCode != wantExit || envelope.Error.Type != wantType {
			t.Fatalf("unexpected JSON error: gotExit=%d envelope=%+v ctx=%+v", gotExit, envelope.Error, gotCtx)
		}
		if wantParam != "" && gotCtx.FailureParameter != wantParam {
			t.Fatalf("FailureParameter = %q, want %q", gotCtx.FailureParameter, wantParam)
		}
		if !strings.Contains(envelope.Error.Hint, wantJSONHint) {
			t.Fatalf("JSON hint = %q, missing %q", envelope.Error.Hint, wantJSONHint)
		}
		for _, forbidden := range forbidInJSON {
			if forbidden != "" && strings.Contains(jsonStderr, forbidden) {
				t.Fatalf("json stderr leaked private value %q: %q", forbidden, jsonStderr)
			}
		}
		return envelope.Error.Hint
	}

	t.Run("validate missing version directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "version", "1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "version", "1.0.0", "en-US.json"), []byte(`{"description":"Good description"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		runCase(t,
			[]string{"metadata", "validate", "--dir", dir, "--version", "2.0.0"},
			ExitUsage, "invalid_input", "--version",
			"Hint:", "omit --version", dir,
		)
	})

	t.Run("validate app-info nested attributes schema", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "app-info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "app-info", "en-US.json"), []byte(`{"attributes":{"name":"App"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		runCase(t,
			[]string{"metadata", "validate", "--dir", dir},
			ExitUsage, "file_invalid_format", "",
			"Hint:", "app-info/<locale>.json", dir,
		)
	})

	t.Run("validate version array keywords schema", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "version", "1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "version", "1.0.0", "en-US.json"), []byte(`{"keywords":["one","two"]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		runCase(t,
			[]string{"metadata", "validate", "--dir", dir},
			ExitUsage, "file_invalid_format", "",
			"Hint:", "comma-separated keywords string", dir,
		)
	})

	t.Run("push app-info nested attributes schema", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "app-info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "app-info", "en-US.json"), []byte(`{"attributes":{"name":"App"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		runCase(t,
			[]string{"metadata", "push", "--app", "123456789", "--version", "1.0.0", "--dir", dir},
			ExitUsage, "file_invalid_format", "",
			"Hint:", "app-info/<locale>.json", dir,
		)
	})

	t.Run("push version over-limit keywords", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "version", "1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		over := strings.Repeat("k", 101)
		if err := os.WriteFile(filepath.Join(dir, "version", "1.0.0", "en-US.json"), []byte(`{"keywords":"`+over+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		runCase(t,
			[]string{"metadata", "push", "--app", "123456789", "--version", "1.0.0", "--dir", dir},
			ExitUsage, "invalid_input", "",
			"Hint:", "asc metadata validate --dir DIR", dir,
		)
	})

	t.Run("push flat root directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "en-US.json"), []byte(`{"name":"App"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		runCase(t,
			[]string{"metadata", "push", "--app", "123456789", "--version", "1.0.0", "--dir", dir},
			ExitUsage, "invalid_input", "--dir",
			"Hint:", "app-info/<locale>.json", dir,
		)
	})

	t.Run("unreadable localization file names the file problem", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "app-info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(dir, "missing.json"), filepath.Join(dir, "app-info", "en-US.json")); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"metadata", "validate", "--dir", dir},
			{"metadata", "push", "--app", "123456789", "--version", "1.0.0", "--dir", dir},
		} {
			runCase(t, args, ExitUsage, "invalid_input", "--dir", "regular file", "regular file", dir, "flat JSON object")
		}
	})

	t.Run("ambiguous locale file name keeps the reason", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "version", "1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "version", "1.0.0", "en.json"), []byte(`{"description":"Good description"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"metadata", "validate", "--dir", dir},
			{"metadata", "push", "--app", "123456789", "--version", "1.0.0", "--dir", dir},
		} {
			hint := runCase(t, args, ExitUsage, "invalid_input", "--dir", "Hint:", "Rename the file to one of these locales: en-AU, en-CA, en-GB, en-US", dir)
			if strings.Contains(hint, "en.json") || strings.Contains(hint, `"en"`) {
				t.Fatalf("JSON hint repeats the file name: %q", hint)
			}
		}
	})

	t.Run("push clear fields in default.json", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "app-info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "app-info", "default.json"), []byte(`{"name":"App","subtitle":null}`), 0o600); err != nil {
			t.Fatal(err)
		}
		runCase(t,
			[]string{"metadata", "push", "--app", "123456789", "--version", "1.0.0", "--dir", dir},
			ExitUsage, "invalid_input", "--dir",
			"Hint:", "default.json", dir,
		)
	})

	t.Run("validate validation errors exit 1 json hint", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "app-info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "app-info", "en-US.json"), []byte(`{"name":"App","subtitle":"`+strings.Repeat("x", 35)+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		runCase(t,
			[]string{"metadata", "validate", "--dir", dir},
			ExitError, "state_not_ready", "",
			"", "stdout",
		)
	})
}
