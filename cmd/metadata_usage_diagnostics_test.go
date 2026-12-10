package cmd

import (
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

func TestRunMetadataPushAgeRatingRequiredAttributeConflictProvidesGuidance(t *testing.T) {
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
	t.Setenv("ASC_TIMEOUT", "2s")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")
	resetSelectedProfile(t)

	metadataDir := filepath.Join(tempDir, "metadata")
	if err := os.MkdirAll(filepath.Join(metadataDir, "version", "1.2.3"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(metadataDir, "version", "1.2.3", "en-US.json"), []byte(`{"description":"Keep existing description"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(metadataDir, "age-rating.json"), []byte(`{"gambling":false}`), 0o600); err != nil {
		t.Fatal(err)
	}

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = metadataUsageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":{"type":"apps","id":"123","attributes":{"name":"Test App","bundleId":"com.example.test"}}}`)),
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123/appInfos":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"type":"appInfos","id":"info-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`)),
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123/appStoreVersions":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"type":"appStoreVersions","id":"ver-1","attributes":{"versionString":"1.2.3","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`)),
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appInfos/info-1/appInfoLocalizations":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[]}`)),
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/ver-1/appStoreVersionLocalizations":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"type":"appStoreVersionLocalizations","id":"vloc-1","attributes":{"locale":"en-US","description":"Keep existing description"}}]}`)),
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appInfos/info-1/ageRatingDeclaration":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":{"type":"ageRatingDeclarations","id":"age-1","attributes":{"socialMedia":false}}}`)),
			}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/ageRatingDeclarations/age-1":
			return &http.Response{
				StatusCode: http.StatusConflict,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.REQUIRED","title":"An attribute value is required.","detail":"You must provide a value for userGeneratedContent."}]}`)),
			}, nil
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})

	for _, jsonMode := range []bool{false, true} {
		args := []string{"metadata", "push", "--app", "123", "--version", "1.2.3", "--dir", metadataDir, "--include", "age-rating"}
		if jsonMode {
			args = append([]string{"--error-format", "json"}, args...)
		}
		_, stderr := captureCommandOutput(t, func() {
			if code := Run(args, "1.0.0"); code != ExitConflict {
				t.Fatalf("Run(json=%v) exit code = %d, want %d", jsonMode, code, ExitConflict)
			}
		})
		for _, want := range []string{
			"asc metadata pull --app APP_ID --dir ./metadata --include age-rating",
			"userGeneratedContent",
		} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr(json=%v) = %q, missing %q", jsonMode, stderr, want)
			}
		}
	}
}
