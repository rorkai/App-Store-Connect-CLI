package cmd

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	authcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

func TestRun_VersionFlag(t *testing.T) {
	resetReportFlags(t)
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	var telemetryCalls int
	emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, _ telemetry.EventContext) {
		telemetryCalls++
	}

	stdout, _ := captureCommandOutput(t, func() {
		code := Run([]string{"--version"}, "9.9.9")
		if code != ExitSuccess {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitSuccess)
		}
	})

	if !strings.Contains(stdout, "9.9.9") {
		t.Fatalf("expected version in stdout, got %q", stdout)
	}
	if telemetryCalls != 0 {
		t.Fatalf("telemetry calls = %d, want 0 for version", telemetryCalls)
	}
}

func TestRun_ReportFlagValidationError(t *testing.T) {
	resetReportFlags(t)

	_, stderr := captureCommandOutput(t, func() {
		code := Run([]string{"--report-file", filepath.Join(t.TempDir(), "junit.xml"), "completion", "--shell", "bash"}, "1.0.0")
		if code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if !strings.Contains(stderr, "--report is required") {
		t.Fatalf("expected report validation error, got %q", stderr)
	}
}

func TestRun_ReportFlagValidationErrorEmitsTelemetry(t *testing.T) {
	resetReportFlags(t)

	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
	var calls int
	var commandName string
	var duration time.Duration
	var exitCode int
	emitTelemetry = func(command, _ string, elapsed time.Duration, code int, _ telemetry.EventContext) {
		calls++
		commandName = command
		duration = elapsed
		exitCode = code
	}

	captureCommandOutput(t, func() {
		Run([]string{"--report-file", filepath.Join(t.TempDir(), "junit.xml"), "builds", "list"}, "1.0.0")
	})

	if calls != 1 {
		t.Fatalf("telemetry calls = %d, want 1", calls)
	}
	if commandName != "asc builds list" {
		t.Fatalf("telemetry command = %q, want %q", commandName, "asc builds list")
	}
	if duration != 0 {
		t.Fatalf("telemetry duration = %s, want 0", duration)
	}
	if exitCode != ExitUsage {
		t.Fatalf("telemetry exit code = %d, want %d", exitCode, ExitUsage)
	}
}

func TestRun_InvalidReportFormatWinsOverUnknownFlag(t *testing.T) {
	resetReportFlags(t)
	reportPath := filepath.Join(t.TempDir(), "result.xml")

	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
	var calls int
	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
		calls++
		gotContext = eventContext
	}

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{
			"--report", "xml",
			"--report-file", reportPath,
			"builds", "list", "--ap", "PRIVATE_VALUE",
		}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	want := "Error: --report must be \"junit\" if specified, got \"xml\"\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if strings.Contains(stderr, "PRIVATE_VALUE") {
		t.Fatalf("stderr leaked a following argument: %q", stderr)
	}
	if _, err := os.Stat(reportPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid report format must not write a report, stat error = %v", err)
	}
	if calls != 1 || gotContext.FailureStage != telemetry.FailureStageValidation ||
		gotContext.OutcomeKind != telemetry.OutcomeUsageError {
		t.Fatalf("unexpected telemetry: calls=%d context=%+v", calls, gotContext)
	}
}

func TestRun_UnknownRootFlagAroundReportOptionsWritesJUnit(t *testing.T) {
	for _, tt := range []struct {
		name       string
		leading    []string
		flag       string
		wantStderr string
	}{
		{
			name:       "between complete report options",
			leading:    []string{"--report", "junit", "--bogus"},
			flag:       "--bogus",
			wantStderr: "Error: unknown flag `--bogus` for `asc`\nFor help:\n  asc --help\n",
		},
		{
			name:       "before spaced boolean and report options",
			leading:    []string{"--bogus", "--strict-auth", "false", "--report", "junit"},
			flag:       "--bogus",
			wantStderr: "Error: unknown flag `--bogus` for `asc`\nFor help:\n  asc --help\n",
		},
		{
			name:       "with value before report options",
			leading:    []string{"--profiel", "ci", "--report", "junit"},
			flag:       "--profiel",
			wantStderr: "Error: unknown flag `--profiel` for `asc`\nTry:\n  --profile\nFor help:\n  asc --help\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resetReportFlags(t)
			reportPath := filepath.Join(t.TempDir(), "result.xml")
			args := append(append([]string{}, tt.leading...), "--report-file", reportPath, "builds", "list")

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if stderr != tt.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, tt.wantStderr)
			}
			data, err := os.ReadFile(reportPath)
			if err != nil {
				t.Fatalf("ReadFile() error: %v", err)
			}
			if want := "unknown flag `" + tt.flag + "` for `asc`"; !strings.Contains(string(data), want) {
				t.Fatalf("report does not identify the unknown flag: %s", data)
			}
		})
	}
}

func TestRun_MalformedTripleDashReportPreservesParseError(t *testing.T) {
	resetReportFlags(t)

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"---report", "xml"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	want := "Error: bad flag syntax: ---report\nFor help:\n  asc --help\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
}

func TestRun_InvalidReportFormatAfterUnknownFlagStillWins(t *testing.T) {
	resetReportFlags(t)
	reportPath := filepath.Join(t.TempDir(), "result.xml")

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{
			"--bogus",
			"--report", "xml",
			"--report-file", reportPath,
			"builds", "list",
		}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	want := "Error: --report must be \"junit\" if specified, got \"xml\"\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if _, err := os.Stat(reportPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid report format must not write a report, stat error = %v", err)
	}
}

func TestRun_ParseErrorEmitsTelemetry(t *testing.T) {
	resetReportFlags(t)

	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
	var calls int
	var commandName string
	var duration time.Duration
	var exitCode int
	emitTelemetry = func(command, _ string, elapsed time.Duration, code int, _ telemetry.EventContext) {
		calls++
		commandName = command
		duration = elapsed
		exitCode = code
	}

	captureCommandOutput(t, func() {
		Run([]string{"builds", "--definitely-invalid"}, "1.0.0")
	})

	if calls != 1 {
		t.Fatalf("telemetry calls = %d, want 1", calls)
	}
	if commandName != "asc builds" {
		t.Fatalf("telemetry command = %q, want %q", commandName, "asc builds")
	}
	if duration != 0 {
		t.Fatalf("telemetry duration = %s, want 0", duration)
	}
	if exitCode != ExitUsage {
		t.Fatalf("telemetry exit code = %d, want %d", exitCode, ExitUsage)
	}
}

func TestRun_AdsEndpointGroupsRouteLikeCommandGroups(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr []string
		wantShape  telemetry.InvocationShape
	}{
		{
			name:       "bare group prints help",
			args:       []string{"ads", "campaigns"},
			wantCode:   ExitSuccess,
			wantStdout: "asc ads campaigns [flags]",
		},
		{
			name:       "unknown child suggests nearest child",
			args:       []string{"ads", "campaigns", "veiw"},
			wantCode:   ExitUsage,
			wantStderr: []string{"Error: unknown command `asc ads campaigns veiw`", "asc ads campaigns view --help"},
			wantShape:  telemetry.InvocationShapeUnknownChild,
		},
		{
			name:       "list on a group without list suggests find",
			args:       []string{"ads", "campaigns", "list"},
			wantCode:   ExitUsage,
			wantStderr: []string{"Error: unknown command `asc ads campaigns list`", "asc ads campaigns find --help"},
			wantShape:  telemetry.InvocationShapeUnknownChild,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != test.wantCode {
					t.Fatalf("Run() exit code = %d, want %d", code, test.wantCode)
				}
			})

			if strings.Contains(stderr, "Exec function") {
				t.Fatalf("stderr leaks internal parse error: %q", stderr)
			}
			if !strings.Contains(stdout, test.wantStdout) {
				t.Fatalf("stdout = %q, want it to contain %q", stdout, test.wantStdout)
			}
			for _, want := range test.wantStderr {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
				}
			}
			if test.wantShape != "" && gotContext.InvocationShape != test.wantShape {
				t.Fatalf("telemetry invocation shape = %q, want %q", gotContext.InvocationShape, test.wantShape)
			}
		})
	}
}

func TestRun_ReportWriteFailureReturnsExitError(t *testing.T) {
	resetReportFlags(t)

	reportPath := filepath.Join(t.TempDir(), "junit.xml")
	if err := os.WriteFile(reportPath, []byte("existing"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	_, stderr := captureCommandOutput(t, func() {
		code := Run([]string{
			"--report", "junit",
			"--report-file", reportPath,
			"completion", "--shell", "bash",
		}, "1.0.0")
		if code != ExitError {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
		}
	})

	if !strings.Contains(stderr, "failed to write JUnit report") {
		t.Fatalf("expected JUnit write failure in stderr, got %q", stderr)
	}
}

func TestRun_BareGroupPrintsHelpToStdoutAndExitsSuccessfully(t *testing.T) {
	resetReportFlags(t)
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	var telemetryCalls int
	emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, _ telemetry.EventContext) {
		telemetryCalls++
	}

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"builds"}, "1.0.0"); code != ExitSuccess {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitSuccess)
		}
	})

	if !strings.Contains(stdout, "asc builds list") {
		t.Fatalf("expected builds help on stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if telemetryCalls != 0 {
		t.Fatalf("telemetry calls = %d, want 0 for group help", telemetryCalls)
	}
}

func TestRun_UnknownInputAndBareGroupWriteJUnitReport(t *testing.T) {
	for _, tt := range []struct {
		name        string
		args        []string
		wantCode    int
		wantCase    string
		wantFailure string
	}{
		{name: "bare group", args: []string{"builds"}, wantCode: ExitSuccess, wantCase: "asc builds"},
		{name: "unknown child", args: []string{"builds", "lsit"}, wantCode: ExitUsage, wantCase: "asc builds", wantFailure: "unknown command `asc builds lsit`"},
		{name: "unknown flag", args: []string{"builds", "list", "--ap=PRIVATE_VALUE"}, wantCode: ExitUsage, wantCase: "asc builds list", wantFailure: "unknown flag `--ap` for `asc builds list`"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resetReportFlags(t)
			reportPath := filepath.Join(t.TempDir(), "junit.xml")
			args := append([]string{"--report", "junit", "--report-file", reportPath}, tt.args...)

			captureCommandOutput(t, func() {
				if code := Run(args, "1.0.0"); code != tt.wantCode {
					t.Fatalf("Run() exit code = %d, want %d", code, tt.wantCode)
				}
			})

			data, err := os.ReadFile(reportPath)
			if err != nil {
				t.Fatalf("ReadFile() error: %v", err)
			}
			var suite struct {
				Failures  int `xml:"failures,attr"`
				TestCases []struct {
					Name    string `xml:"name,attr"`
					Failure *struct {
						Message string `xml:"message,attr"`
					} `xml:"failure"`
				} `xml:"testcase"`
			}
			if err := xml.Unmarshal(data, &suite); err != nil {
				t.Fatalf("xml.Unmarshal() error: %v", err)
			}
			wantFailures := 0
			if tt.wantFailure != "" {
				wantFailures = 1
			}
			if suite.Failures != wantFailures {
				t.Fatalf("failures = %d, want %d", suite.Failures, wantFailures)
			}
			if len(suite.TestCases) != 1 || suite.TestCases[0].Name != tt.wantCase {
				t.Fatalf("unexpected testcase payload: %+v", suite.TestCases)
			}
			if tt.wantFailure != "" && (suite.TestCases[0].Failure == nil || suite.TestCases[0].Failure.Message != tt.wantFailure) {
				t.Fatalf("failure = %+v, want message %q", suite.TestCases[0].Failure, tt.wantFailure)
			}
			if strings.Contains(string(data), "PRIVATE_VALUE") {
				t.Fatalf("report leaked an inline flag value: %s", data)
			}
		})
	}
}

func TestRun_UnknownInputReportWriteFailureReturnsExitError(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantPrefix string
		wantChild  string
	}{
		{
			name:       "unknown command",
			args:       []string{"builds", "lsit"},
			wantPrefix: "Error: unknown command `asc builds lsit`\n",
			wantChild:  "other",
		},
		{
			name:       "allowlisted unknown command",
			args:       []string{"builds", "status"},
			wantPrefix: "Error: unknown command `asc builds status`\n",
			wantChild:  "status",
		},
		{
			name:       "unknown flag",
			args:       []string{"builds", "list", "--ap", "PRIVATE_VALUE"},
			wantPrefix: "Error: unknown flag `--ap` for `asc builds list`\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			reportPath := filepath.Join(t.TempDir(), "junit.xml")
			if err := os.WriteFile(reportPath, []byte("existing"), 0o600); err != nil {
				t.Fatalf("WriteFile() error: %v", err)
			}

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var calls int
			var gotCommand string
			var gotExit int
			var gotContext telemetry.EventContext
			emitTelemetry = func(command, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				calls++
				gotCommand = command
				gotExit = exitCode
				gotContext = eventContext
			}

			args := append([]string{
				"--report", "junit",
				"--report-file", reportPath,
			}, test.args...)
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(args, "1.0.0"); code != ExitError {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
				}
			})

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.HasPrefix(stderr, test.wantPrefix) || !strings.Contains(stderr, "Error: failed to write JUnit report:") {
				t.Fatalf("unexpected stderr: %q", stderr)
			}
			if strings.Contains(stderr, "PRIVATE_VALUE") {
				t.Fatalf("stderr leaked a following argument: %q", stderr)
			}
			if calls != 1 || gotExit != ExitError || gotContext.FailureStage != telemetry.FailureStageExecution ||
				gotContext.ErrorKind != telemetry.ErrorKindOther || gotContext.OutcomeKind != telemetry.OutcomeInternalError {
				t.Fatalf("unexpected telemetry: calls=%d command=%q exit=%d context=%+v", calls, gotCommand, gotExit, gotContext)
			}
			if gotContext.AttemptedChild != test.wantChild {
				t.Fatalf("AttemptedChild = %q, want %q", gotContext.AttemptedChild, test.wantChild)
			}
			if !strings.HasPrefix(gotCommand, "asc builds") {
				t.Fatalf("telemetry command = %q, want canonical builds path", gotCommand)
			}
		})
	}
}

func TestUnknownInputJUnitErrorsAreTerminalSafe(t *testing.T) {
	commandErr := unknownCommandError(
		invocationAnalysis{unknownToken: "bad\x1b[31m\r\n"},
		"asc builds",
	)
	if got, want := commandErr.Error(), "unknown command `asc builds bad[31m  `"; got != want {
		t.Fatalf("unknown command error = %q, want %q", got, want)
	}
	if strings.ContainsAny(commandErr.Error(), "\x1b\r\n") {
		t.Fatalf("unknown command report error contains terminal controls: %q", commandErr)
	}

	flagErr := unknownFlagError(
		invocationAnalysis{unknownToken: "--ap=PRIVATE_VALUE\x1b[31m"},
		"asc builds list",
	)
	if got, want := flagErr.Error(), "unknown flag `--ap` for `asc builds list`"; got != want {
		t.Fatalf("unknown flag error = %q, want %q", got, want)
	}
}

func TestRun_ValidateMissingRequiredFlagsReturnsUsage(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_APP_ID", "")
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
		gotContext = eventContext
	}

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"validate"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--app is required (or set ASC_APP_ID)") {
		t.Fatalf("expected missing app error, got %q", stderr)
	}
	if gotContext.ErrorKind != telemetry.ErrorKindMissingRequired || gotContext.FailureStage != telemetry.FailureStageValidation {
		t.Fatalf("unexpected telemetry context: %+v", gotContext)
	}
	if gotContext.FailureParameter != "--app" || gotContext.OutcomeKind != telemetry.OutcomeUsageError {
		t.Fatalf("unexpected missing-parameter telemetry context: %+v", gotContext)
	}
	if gotContext.DiagnosticCode != string(shared.DiagnosticRequiredInputMissing) {
		t.Fatalf("diagnostic code = %q, want %q", gotContext.DiagnosticCode, shared.DiagnosticRequiredInputMissing)
	}
}

func TestRun_ReviewSubmitPreflightReadinessFailuresAreExpectedNegative(t *testing.T) {
	tests := []struct {
		name              string
		localizationsBody string
		wantStderr        string
		wantAppUpdateCall bool
	}{
		{
			name:              "no localizations",
			localizationsBody: `{"data":[]}`,
			wantStderr:        "Submit preflight failed: no app store version localizations found for this version.",
		},
		{
			name:              "missing required fields",
			localizationsBody: `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}]}`,
			wantStderr:        "  - en-US: description, keywords, supportUrl",
			wantAppUpdateCall: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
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

			appUpdateChecked := false
			originalTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })
			http.DefaultTransport = metadataUsageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet {
					t.Fatalf("unexpected request method: %s %s", req.Method, req.URL.RequestURI())
				}
				switch req.URL.Path {
				case "/v1/appStoreVersions/version-1":
					return runSubmitPreflightJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`)
				case "/v1/appStoreVersions/version-1/appStoreVersionSubmission":
					return runSubmitPreflightJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
				case "/v1/appStoreVersions/version-1/appStoreVersionLocalizations":
					return runSubmitPreflightJSONResponse(http.StatusOK, test.localizationsBody)
				case "/v1/apps/app-1/appStoreVersions":
					appUpdateChecked = true
					if !test.wantAppUpdateCall {
						t.Fatalf("did not expect app update lookup for %s", test.name)
					}
					return runSubmitPreflightJSONResponse(http.StatusOK, `{"data":[]}`)
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
					return nil, nil
				}
			})

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				gotExitCode = exitCode
				gotContext = eventContext
			}

			var exitCode int
			stdout, stderr := captureCommandOutput(t, func() {
				exitCode = Run([]string{
					"review", "submit",
					"--app", "app-1",
					"--version-id", "version-1",
					"--build-id", "build-1",
					"--confirm",
				}, "1.0.0")
			})

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if exitCode != ExitError || gotExitCode != ExitError {
				t.Fatalf("exit code = %d, telemetry exit = %d, want %d", exitCode, gotExitCode, ExitError)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want substring %q", stderr, test.wantStderr)
			}
			if !strings.Contains(stderr, "Error: review submit: submit preflight failed") {
				t.Fatalf("stderr = %q, want root error line", stderr)
			}
			if gotContext.FailureStage != telemetry.FailureStageValidation ||
				gotContext.OutcomeKind != telemetry.OutcomeExpectedNegative ||
				gotContext.DiagnosticCode != string(shared.DiagnosticStateNotReady) ||
				gotContext.FailureParameter != "" {
				t.Fatalf("unexpected telemetry: %+v", gotContext)
			}
			if appUpdateChecked != test.wantAppUpdateCall {
				t.Fatalf("app update lookup = %t, want %t", appUpdateChecked, test.wantAppUpdateCall)
			}
		})
	}
}

func runSubmitPreflightJSONResponse(status int, body string) (*http.Response, error) {
	return &http.Response{
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func TestRun_IntroductoryOfferSelectorReportedUsageEmitsUsageTelemetry(t *testing.T) {
	resetReportFlags(t)
	for _, key := range []string{
		"ASC_PROFILE", "ASC_KEY_ID", "ASC_ISSUER_ID", "ASC_PRIVATE_KEY_PATH",
		"ASC_PRIVATE_KEY", "ASC_PRIVATE_KEY_B64", "ASC_STRICT_AUTH",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	for _, test := range []struct {
		name     string
		selector []string
		wantKind telemetry.ErrorKind
	}{
		{name: "missing", wantKind: telemetry.ErrorKindMissingRequired},
		{name: "conflicting", selector: []string{"--territory", "USA", "--all-territories"}, wantKind: telemetry.ErrorKindInvalidValue},
	} {
		t.Run(test.name, func(t *testing.T) {
			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				gotExitCode = exitCode
				gotContext = eventContext
			}

			args := []string{
				"subscriptions", "offers", "introductory", "create",
				"--subscription-id", "8000000001",
				"--offer-duration", "ONE_MONTH",
				"--offer-mode", "FREE_TRIAL",
				"--number-of-periods", "1",
			}
			args = append(args, test.selector...)
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})
			if stdout != "" || !strings.Contains(stderr, "For help:\n  asc subscriptions offers introductory create --help") {
				t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
			}
			if gotExitCode != ExitUsage || gotContext.ErrorKind != test.wantKind ||
				gotContext.FailureStage != telemetry.FailureStageValidation ||
				gotContext.OutcomeKind != telemetry.OutcomeUsageError {
				t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
			}
		})
	}
}

func TestRun_SubscriptionInvalidValuesEmitInvalidValueTelemetry(t *testing.T) {
	resetReportFlags(t)
	for _, test := range []struct {
		name          string
		args          []string
		wantParameter string
		wantCode      shared.DiagnosticCode
	}{
		{
			name: "nonpositive periods",
			args: []string{
				"subscriptions", "offers", "introductory", "create",
				"--subscription-id", "8000000001",
				"--territory", "USA",
				"--offer-duration", "ONE_MONTH",
				"--offer-mode", "FREE_TRIAL",
				"--number-of-periods", "-1",
			},
			wantParameter: "--number-of-periods",
			wantCode:      shared.DiagnosticInvalidInput,
		},
		{
			name: "conflicting localization flags",
			args: []string{
				"subscriptions", "groups", "versions", "localizations", "update",
				"--id", "localization-1",
				"--name", "Premium",
				"--clear-name",
			},
			wantParameter: "--name",
			wantCode:      shared.DiagnosticConflictingInput,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				gotExitCode = exitCode
				gotContext = eventContext
			}

			_, _ = captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})
			if gotExitCode != ExitUsage || gotContext.ErrorKind != telemetry.ErrorKindInvalidValue ||
				gotContext.FailureStage != telemetry.FailureStageValidation ||
				gotContext.FailureParameter != test.wantParameter ||
				gotContext.DiagnosticCode != string(test.wantCode) ||
				gotContext.OutcomeKind != telemetry.OutcomeUsageError {
				t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
			}
		})
	}
}

func TestRun_AuthLoginInvalidKeyTypeEmitsFailureParameter(t *testing.T) {
	resetReportFlags(t)
	tempDir := t.TempDir()
	t.Setenv("HOME", tempDir)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "missing.json"))
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_KEY_TYPE", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STRICT_AUTH", "")
	resetSelectedProfile(t)

	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
		gotContext = eventContext
	}

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{
			"auth", "login",
			"--name", "Test Key",
			"--key-id", "KEY123",
			"--key-type", "personal",
		}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--key-type must be one of: team, individual") {
		t.Fatalf("expected invalid key type error, got %q", stderr)
	}
	if gotContext.ErrorKind != telemetry.ErrorKindInvalidValue ||
		gotContext.FailureStage != telemetry.FailureStageValidation ||
		gotContext.OutcomeKind != telemetry.OutcomeUsageError ||
		gotContext.FailureParameter != "--key-type" {
		t.Fatalf("unexpected invalid-value context: %+v", gotContext)
	}
}

func TestRun_AuthStatusValidationFailuresEmitExpectedNegative(t *testing.T) {
	resetReportFlags(t)
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeRunTestECDSAPEM(t, keyPath)
	configPath := filepath.Join(tempDir, "config.json")
	if err := config.SaveAt(configPath, &config.Config{
		DefaultKeyName: "default",
		Keys: []config.Credential{{
			Name:           "default",
			KeyID:          "KEY123",
			IssuerID:       "ISS456",
			PrivateKeyPath: keyPath,
		}},
	}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	resetSelectedProfile(t)

	restoreValidator := authcli.SetStatusValidateCredential(func(context.Context, auth.Credential) error {
		return errors.New("validation failed")
	})
	t.Cleanup(restoreValidator)

	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
	var gotExitCode int
	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
		gotExitCode = exitCode
		gotContext = eventContext
	}

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"auth", "status", "--validate", "--output", "table"}, "1.0.0"); code != ExitError {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
		}
	})

	if want := "Error: auth status: validation failed for 1 credential(s)\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if !strings.Contains(stdout, "default (Key ID: KEY123): failed") {
		t.Fatalf("expected validation failure output, got %q", stdout)
	}
	if gotExitCode != ExitError || gotContext.FailureStage != telemetry.FailureStageValidation ||
		gotContext.OutcomeKind != telemetry.OutcomeExpectedNegative {
		t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
	}
}

func TestRun_MetadataValidateFindingsEmitExpectedNegative(t *testing.T) {
	resetReportFlags(t)
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	var gotExitCode int
	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
		gotExitCode = exitCode
		gotContext = eventContext
	}

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "app-info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app-info", "en-US.json"), []byte(`{"name":"`+strings.Repeat("n", 31)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"metadata", "validate", "--dir", dir}, "1.0.0"); code != ExitError {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
		}
	})

	if want := "Error: metadata validate: found 1 error(s)\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	var result struct {
		Valid      bool `json:"valid"`
		ErrorCount int  `json:"errorCount"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("json.Unmarshal() error: %v; stdout=%q", err, stdout)
	}
	if result.Valid || result.ErrorCount != 1 {
		t.Fatalf("unexpected validation result: %+v", result)
	}
	if gotExitCode != ExitError || gotContext.FailureStage != telemetry.FailureStageValidation ||
		gotContext.OutcomeKind != telemetry.OutcomeExpectedNegative ||
		gotContext.DiagnosticCode != string(shared.DiagnosticStateNotReady) {
		t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
	}
}

func TestRun_MetadataApplyMixedFailuresUseFirstCauseConsistently(t *testing.T) {
	resetReportFlags(t)
	tempDir := t.TempDir()
	t.Chdir(tempDir)
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeRunTestECDSAPEM(t, keyPath)
	metadataDir := filepath.Join(tempDir, "metadata")
	versionDir := filepath.Join(metadataDir, "version", "1.2.3")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatalf("os.MkdirAll() error: %v", err)
	}
	for locale, description := range map[string]string{
		"fr-FR": "French update",
		"ja":    "Japanese update",
	} {
		path := filepath.Join(versionDir, locale+".json")
		if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"description":%q}`, description)), 0o600); err != nil {
			t.Fatalf("os.WriteFile(%q) error: %v", locale, err)
		}
	}

	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "missing.json"))
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_MAX_RETRIES", "0")
	resetSelectedProfile(t)

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = metadataUsageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		responses := map[string]struct {
			status int
			body   string
		}{
			"/v1/apps/1000000001/appInfos": {
				status: http.StatusOK,
				body:   `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`,
			},
			"/v1/apps/1000000001/appStoreVersions": {
				status: http.StatusOK,
				body:   `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`,
			},
			"/v1/appInfos/appinfo-1/appInfoLocalizations": {
				status: http.StatusOK,
				body:   `{"data":[],"links":{"next":""}}`,
			},
			"/v1/appStoreVersions/version-1/appStoreVersionLocalizations": {
				status: http.StatusOK,
				body:   `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-fr","attributes":{"locale":"fr-FR","description":"Old French"}},{"type":"appStoreVersionLocalizations","id":"loc-ja","attributes":{"locale":"ja","description":"Old Japanese"}}],"links":{"next":""}}`,
			},
			"/v1/appStoreVersionLocalizations/loc-fr": {
				status: http.StatusInternalServerError,
				body:   `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"first failure"}]}`,
			},
			"/v1/appStoreVersionLocalizations/loc-ja": {
				status: http.StatusNotFound,
				body:   `{"errors":[{"status":"404","code":"NOT_FOUND","detail":"later failure"}]}`,
			},
		}
		response, ok := responses[req.URL.Path]
		if !ok {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		return &http.Response{
			StatusCode: response.status,
			Body:       io.NopCloser(strings.NewReader(response.body)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
	var gotExitCode int
	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
		gotExitCode = exitCode
		gotContext = eventContext
	}

	var exitCode int
	stdout, stderr := captureCommandOutput(t, func() {
		exitCode = Run([]string{
			"metadata", "apply",
			"--app", "1000000001",
			"--version", "1.2.3",
			"--dir", metadataDir,
			"--output", "json",
		}, "1.0.0")
	})
	if exitCode != ExitHTTPInternalServer {
		t.Fatalf("Run() exit code = %d, want %d; stdout=%s", exitCode, ExitHTTPInternalServer, stdout)
	}
	if want := "Error: metadata apply: 2 localization(s) failed\nHint: Check Apple's service health with `asc system-status --service \"App Store Connect\"`.\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	var result struct {
		Failed  int `json:"failed"`
		Actions []struct {
			Status string `json:"status"`
		} `json:"actions"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("json.Unmarshal() error: %v; stdout=%q", err, stdout)
	}
	if result.Failed != 2 || len(result.Actions) != 2 || result.Actions[0].Status != "failed" || result.Actions[1].Status != "failed" {
		t.Fatalf("unexpected partial result: %+v", result)
	}
	if gotExitCode != ExitHTTPInternalServer || gotContext.HTTPStatus != http.StatusInternalServerError ||
		gotContext.OutcomeKind != telemetry.OutcomeAPIServerError {
		t.Fatalf("inconsistent event classification: exit=%d context=%+v", gotExitCode, gotContext)
	}
}

func TestRun_MissingRequiredFlagsEmitContext(t *testing.T) {
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	tests := []struct {
		args       []string
		wantStderr string
	}{
		{args: []string{"reviews"}, wantStderr: "--app is required"},
		{args: []string{"reviews", "list"}, wantStderr: "--app is required"},
		{args: []string{"screenshots", "plan", "--version", "1.0"}, wantStderr: "--app is required"},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("expected %q, got %q", test.wantStderr, stderr)
			}
			if gotContext.ErrorKind != telemetry.ErrorKindMissingRequired || gotContext.FailureStage != telemetry.FailureStageValidation {
				t.Fatalf("unexpected telemetry context: %+v", gotContext)
			}
			if gotContext.FailureParameter != "--app" || gotContext.OutcomeKind != telemetry.OutcomeUsageError {
				t.Fatalf("unexpected missing-parameter telemetry context: %+v", gotContext)
			}
		})
	}
}

func TestRun_XcodeExportManagedPassthroughEmitsUsageContext(t *testing.T) {
	resetReportFlags(t)
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	var gotExitCode int
	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
		gotExitCode = exitCode
		gotContext = eventContext
	}

	stdout, stderr := captureCommandOutput(t, func() {
		code := Run([]string{
			"xcode", "export",
			"--archive-path", "Demo.xcarchive",
			"--ipa-path", "Demo.ipa",
			"--xcodebuild-flag=-exportPath=/tmp/elsewhere",
		}, "1.0.0")
		if code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	wantError := `--xcodebuild-flag cannot override asc-managed argument "-exportPath"`
	firstLine, _, _ := strings.Cut(stderr, "\n")
	if firstLine != "Error: "+wantError {
		t.Fatalf("stderr first line = %q, want %q", firstLine, "Error: "+wantError)
	}
	if gotExitCode != ExitUsage || gotContext.FailureStage != telemetry.FailureStageValidation ||
		gotContext.OutcomeKind != telemetry.OutcomeUsageError || gotContext.FailureParameter != "--xcodebuild-flag" {
		t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
	}
}

func TestRun_PublishManagedExportPassthroughEmitsUsageContext(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
	}{
		{
			name: "testflight",
			args: []string{
				"publish", "testflight",
				"--app", "app-1",
				"--workspace", "Demo.xcworkspace",
				"--scheme", "Demo",
				"--version", "1.2.3",
				"--group", "External",
				"--export-xcodebuild-flag=-exportPath=/tmp/elsewhere",
			},
		},
		{
			name: "appstore",
			args: []string{
				"publish", "appstore",
				"--app", "app-1",
				"--workspace", "Demo.xcworkspace",
				"--scheme", "Demo",
				"--version", "1.2.3",
				"--export-xcodebuild-flag=-exportPath=/tmp/elsewhere",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				gotExitCode = exitCode
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			wantError := `--export-xcodebuild-flag cannot override asc-managed argument "-exportPath"`
			firstLine, _, _ := strings.Cut(stderr, "\n")
			if firstLine != "Error: "+wantError {
				t.Fatalf("stderr first line = %q, want %q", firstLine, "Error: "+wantError)
			}
			if gotExitCode != ExitUsage || gotContext.FailureStage != telemetry.FailureStageValidation ||
				gotContext.OutcomeKind != telemetry.OutcomeUsageError || gotContext.FailureParameter != "--export-xcodebuild-flag" {
				t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
			}
		})
	}
}

func TestRun_UnknownCommandsReturnConciseRecovery(t *testing.T) {
	resetReportFlags(t)

	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{
			name: "root typo",
			args: []string{"builts"},
			wantStderr: "Error: unknown command `asc builts`\n" +
				"Try:\n" +
				"  asc builds --help\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "root typo beyond edit distance contract",
			args: []string{"agxxxments"},
			wantStderr: "Error: unknown command `asc agxxxments`\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "nested typo",
			args: []string{"builds", "lsit"},
			wantStderr: "Error: unknown command `asc builds lsit`\n" +
				"Try:\n" +
				"  asc builds list --help\n" +
				"For help:\n" +
				"  asc builds --help\n",
		},
		{
			name: "deep nested typo",
			args: []string{"xcode-cloud", "workflows", "lsit", "--app", "APP_ID"},
			wantStderr: "Error: unknown command `asc xcode-cloud workflows lsit`\n" +
				"Try:\n" +
				"  asc xcode-cloud workflows list --help\n" +
				"For help:\n" +
				"  asc xcode-cloud workflows --help\n",
		},
		{
			name: "repeated program name before an unknown child",
			args: []string{"asc", "builds", "lst"},
			wantStderr: "Error: unknown command `asc asc`\n" +
				"Try:\n" +
				"  asc builds --help\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "repeated program name before a group with flags",
			args: []string{"asc", "builds", "--app", "APP_ID"},
			wantStderr: "Error: unknown command `asc asc`\n" +
				"Try:\n" +
				"  asc builds --help\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "repeated program name before root flags",
			args: []string{"asc", "--profile", "p", "builds", "list"},
			wantStderr: "Error: unknown command `asc asc`\n" +
				"Try:\n" +
				"  asc --profile p builds list\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "repeated program name before a secret flag value",
			args: []string{"asc", "webhooks", "create", "--app", "1", "--secret", "S3CR3T", "--name", "n"},
			wantStderr: "Error: unknown command `asc asc`\n" +
				"Try:\n" +
				"  asc webhooks create --app APP_ID --secret SECRET --name NAME\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "repeated program name before webhook URL and header values",
			args: []string{"asc", "notify", "webhook", "--webhook", "https://example.com/hooks/S3CR3T?key=S3CR3T", "--header=Authorization: Bearer S3CR3T", "--header", "X-Key: S3CR3T", "--message", "Done"},
			wantStderr: "Error: unknown command `asc asc`\n" +
				"Try:\n" +
				"  asc notify webhook --webhook WEBHOOK --header=HEADER --header HEADER --message MESSAGE\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "repeated program name before arguments after --",
			args: []string{"asc", "builds", "list", "--app", "1", "--", "S3CR3T"},
			wantStderr: "Error: unknown command `asc asc`\n" +
				"Try:\n" +
				"  asc builds list --help\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "repeated program name before a flag the command does not define",
			args: []string{"asc", "builds", "list", "--app", "1", "--password", "S3CR3T"},
			wantStderr: "Error: unknown command `asc asc`\n" +
				"Try:\n" +
				"  asc builds list --help\n" +
				"For help:\n" +
				"  asc --help\n",
		},
		{
			name: "no close match",
			args: []string{"builds", "qqqqq"},
			wantStderr: "Error: unknown command `asc builds qqqqq`\n" +
				buildsTaskHintBlock +
				"For help:\n" +
				"  asc builds --help\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			for _, fullHelpSection := range []string{"DESCRIPTION", "USAGE", "SUBCOMMANDS"} {
				if strings.Contains(stderr, fullHelpSection) {
					t.Fatalf("stderr contains full help section %q: %q", fullHelpSection, stderr)
				}
			}
		})
	}
}

func TestRun_ConciseUnknownCommandPreservesTelemetryClassification(t *testing.T) {
	resetReportFlags(t)
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	var calls int
	var commandName string
	var exitCode int
	var eventContext telemetry.EventContext
	emitTelemetry = func(command, _ string, _ time.Duration, code int, context telemetry.EventContext) {
		calls++
		commandName = command
		exitCode = code
		eventContext = context
	}

	_, _ = captureCommandOutput(t, func() {
		if code := Run([]string{"builds", "lsit"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if calls != 1 || commandName != "asc builds" || exitCode != ExitUsage {
		t.Fatalf("telemetry calls=%d command=%q exit=%d", calls, commandName, exitCode)
	}
	if eventContext.InvocationShape != telemetry.InvocationShapeUnknownChild ||
		eventContext.ErrorKind != telemetry.ErrorKindOther ||
		eventContext.FailureStage != telemetry.FailureStageValidation ||
		eventContext.OutcomeKind != telemetry.OutcomeUsageError ||
		eventContext.FailureParameter != "" {
		t.Fatalf("unexpected telemetry context: %+v", eventContext)
	}
}

func TestRun_UnknownCommandSuggestionsAreBoundedAndTerminalSafe(t *testing.T) {
	resetReportFlags(t)

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"app"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	tryBlock, _, found := strings.Cut(strings.TrimPrefix(stderr, "Error: unknown command `asc app`\nTry:\n"), "For help:\n")
	if !found || strings.Count(strings.TrimSpace(tryBlock), "\n") != 2 {
		t.Fatalf("suggestion count is not 3; stderr=%q", stderr)
	}

	_, hostileStderr := captureCommandOutput(t, func() {
		if code := Run([]string{"bad\x1b[31m\r\ncommand"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})
	if strings.ContainsAny(hostileStderr, "\x1b\r") {
		t.Fatalf("stderr contains terminal control characters: %q", hostileStderr)
	}
	firstLine, _, _ := strings.Cut(hostileStderr, "\n")
	if firstLine != "Error: unknown command `asc bad[31m  command`" {
		t.Fatalf("unknown command line = %q", firstLine)
	}
}

func TestRun_UnknownCommandRanksClosestPrefixBeforeSuggestionLimit(t *testing.T) {
	resetReportFlags(t)

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"buil"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "Try:\n  asc builds --help\n") {
		t.Fatalf("closest prefix was truncated from suggestions: %q", stderr)
	}
}

func TestRun_UnknownFlagReturnsConciseRecovery(t *testing.T) {
	resetReportFlags(t)

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"builds", "list", "--ap", "SECRET_VALUE"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	want := "Error: unknown flag `--ap` for `asc builds list`\n" +
		"Try:\n" +
		"  --app\n" +
		"For help:\n" +
		"  asc builds list --help\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if strings.Contains(stderr, "SECRET_VALUE") {
		t.Fatalf("stderr leaked a following argument: %q", stderr)
	}
}

func TestRun_ResourceSelectorGuidance(t *testing.T) {
	resetReportFlags(t)
	dir := filepath.Join(t.TempDir(), "metadata")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("ASC_TEST_LOC_TYPE", "app-info")
	t.Setenv("ASC_APP_ID", "123")
	const sparseQuery = "fields[appStoreVersions]=versionString,platform"

	for _, tt := range []struct {
		name    string
		args    []string
		want    []string
		text    []string // text stderr only; the JSON hint stays placeholder-only
		without string
	}{
		{
			name: "app encryption declarations blank app",
			args: []string{"apps", "app-encryption-declarations", "list", "--app", ""},
			want: []string{"--id APP_ID", "ASC_APP_ID"},
		},
		{
			name: "ads campaign id",
			args: []string{"ads", "campaigns", "view", "--id", "DO_NOT_PRINT"},
			want: []string{"--campaign"},
		},
		{
			name: "ads app id",
			args: []string{"ads", "apps", "view", "--id", "DO_NOT_PRINT"},
			want: []string{"--adam-id"},
		},
		{
			name: "ads report campaign",
			args: []string{"ads", "reports", "apps", "search-terms", "--campaign", "DO_NOT_PRINT"},
			want: []string{"--file", "campaignId", "filters"},
		},
		{
			name: "review details for version app",
			args: []string{"review", "details-for-version", "--app", "DO_NOT_PRINT", "--version-id", "VER_ID"},
			want: []string{"asc review details-get --app APP_ID", "--version-id VERSION_ID"},
		},
		{
			name:    "review details get",
			args:    []string{"review", "details-get", "--version", "DO_NOT_PRINT"},
			want:    []string{"Use --version-id with an App Store version ID.", "asc versions list --app APP_ID --version VERSION"},
			without: "must appear before the command name",
		},
		{
			name:    "builds list",
			args:    []string{"builds", "list", "--app", "123456789", "--version-id", "DO_NOT_PRINT"},
			want:    []string{"asc versions view --version-id VERSION_ID", "versionString", "asc builds list --app APP_ID --version VERSION --platform PLATFORM"},
			without: "must appear before the command name",
		},
		{
			name:    "IAP automatic prices",
			args:    []string{"iap", "pricing", "schedules", "automatic-prices", "--iap-id", "DO_NOT_PRINT"},
			want:    []string{"asc iap pricing schedules view --iap-id IAP_ID --output json", "data.id", "asc iap pricing schedules automatic-prices --schedule-id SCHEDULE_ID"},
			without: "must appear before the command name",
		},
		{
			name:    "IAP base territory",
			args:    []string{"iap", "pricing", "schedules", "base-territory", "--iap-id", "DO_NOT_PRINT"},
			want:    []string{"asc iap pricing schedules view --iap-id IAP_ID --output json", "data.id", "asc iap pricing schedules base-territory --schedule-id SCHEDULE_ID"},
			without: "must appear before the command name",
		},
		{
			name:    "IAP manual prices",
			args:    []string{"iap", "pricing", "schedules", "manual-prices", "--iap-id", "DO_NOT_PRINT"},
			want:    []string{"asc iap pricing schedules view --iap-id IAP_ID --output json", "data.id", "asc iap pricing schedules manual-prices --schedule-id SCHEDULE_ID"},
			without: "must appear before the command name",
		},
		{
			name: "prerelease builds",
			args: []string{"testflight", "pre-release", "builds", "list", "--app", "DO_NOT_PRINT"},
			want: []string{"asc builds list --app APP_ID", "asc testflight pre-release list --app APP_ID", "pre-release version ID", "--id"},
		},
		{
			name: "video previews",
			args: []string{"video-previews", "list", "--app", "DO_NOT_PRINT"},
			want: []string{"asc localizations list --app APP_ID --version VERSION --locale LOCALE --output json", "data[].id", "asc video-previews list --version-localization VERSION_LOCALIZATION_ID", "App IDs are not version localization IDs"},
		},
		{
			name: "localization update",
			args: []string{"localizations", "update", "--version-localization", "DO_NOT_PRINT"},
			want: []string{"asc localizations list --app APP_ID --version VERSION --locale LOCALE --output json", "For an app-scoped update, use --app APP_ID --version VERSION --locale LOCALE", "--id", "data[].id"},
		},
		{
			name: "metadata init",
			args: []string{"metadata", "init", "--dir", dir, "--app", "DO_NOT_PRINT"},
			want: []string{"Omit --app", "asc metadata pull --app APP_ID --dir DIR"},
		},
		{
			name:    "privacy catalog",
			args:    []string{"web", "privacy", "catalog", "--app", "DO_NOT_PRINT"},
			want:    []string{"Omit --app", "asc web privacy pull --app APP_ID"},
			without: "--apple-id",
		},
		{
			name: "versions view separate value",
			args: []string{"versions", "view", "--version-id", "fixture-id", "--fields", "DO_NOT_PRINT"},
			want: []string{"Omit --fields", "asc api GET /v1/appStoreVersions/VERSION_ID", sparseQuery},
		},
		{
			name: "versions view inline value",
			args: []string{"versions", "view", "--version-id", "fixture-id", "--fields=DO_NOT_PRINT"},
			want: []string{"Omit --fields", "asc api GET /v1/appStoreVersions/VERSION_ID", sparseQuery},
		},
		{
			name:    "other command",
			args:    []string{"versions", "list", "--app", "123456789", "--fields", "DO_NOT_PRINT"},
			without: sparseQuery,
		},
		{
			name: "versions list fields",
			args: []string{"versions", "list", "--app", "123456789", "--fields", "DO_NOT_PRINT"},
			want: []string{"Omit --fields", "asc api GET /v1/apps/APP_ID/appStoreVersions"},
		},
		{
			name: "metadata validate include",
			args: []string{"metadata", "validate", "--dir", dir, "--include", "DO_NOT_PRINT"},
			want: []string{"asc metadata plan --app APP_ID --version VERSION --dir DIR --include SCOPES"},
		},
		{
			name: "metadata push check urls",
			args: []string{"metadata", "push", "--dir", dir, "--check-urls"},
			want: []string{"asc metadata validate --dir DIR --check-urls"},
		},
		{
			name: "screenshots validate app",
			args: []string{"screenshots", "validate", "--app", "DO_NOT_PRINT"},
			want: []string{"Omit --app", "local files only", "asc screenshots validate --path PATH --device-type DEVICE_TYPE"},
		},
		{
			name: "screenshots validate version localization",
			args: []string{"screenshots", "validate", "--version-localization", "DO_NOT_PRINT"},
			want: []string{"Omit --version-localization", "local files only", "asc screenshots validate --path PATH --device-type DEVICE_TYPE", "asc screenshots list --app APP_ID --version VERSION"},
		},
		{
			name: "screenshots validate version id",
			args: []string{"screenshots", "validate", "--version-id", "DO_NOT_PRINT"},
			want: []string{"Omit --version-id", "local files only", "asc screenshots validate --path PATH --device-type DEVICE_TYPE"},
		},
		{
			name: "screenshots validate localization id",
			args: []string{"screenshots", "validate", "--localization-id", "DO_NOT_PRINT"},
			want: []string{"Omit --localization-id", "local files only", "asc screenshots validate --path PATH --device-type DEVICE_TYPE"},
		},
		{
			name: "screenshots validate app id",
			args: []string{"screenshots", "validate", "--app-id", "DO_NOT_PRINT"},
			want: []string{"Omit --app-id", "local files only", "asc screenshots validate --path PATH --device-type DEVICE_TYPE"},
		},
		{
			name: "screenshots validate version",
			args: []string{"screenshots", "validate", "--version", "DO_NOT_PRINT"},
			want: []string{"Omit --version", "local files only", "asc screenshots validate --path PATH --device-type DEVICE_TYPE"},
		},
		{
			name: "screenshots validate id",
			args: []string{"screenshots", "validate", "--id", "DO_NOT_PRINT"},
			want: []string{"Omit --id", "local files only", "asc screenshots validate --path PATH --device-type DEVICE_TYPE"},
		},
		{
			name:    "screenshots validate unrelated flag",
			args:    []string{"screenshots", "validate", "--bogus", "DO_NOT_PRINT"},
			without: "local files only",
		},
		{
			name: "screenshots list device type",
			args: []string{"screenshots", "list", "--app", "123456789", "--version", "1.0", "--device-type", "DO_NOT_PRINT"},
			want: []string{"Omit --device-type", "screenshotDisplayType"},
		},
		{
			name: "subscription review screenshot delete app",
			args: []string{"subscriptions", "review", "screenshots", "delete", "--app", "DO_NOT_PRINT"},
			want: []string{"Omit --app", "--screenshot-id SCREENSHOT_ID --confirm"},
		},
		{
			name: "testflight group testers app",
			args: []string{"testflight", "groups", "add-testers", "--app", "DO_NOT_PRINT"},
			want: []string{"--group GROUP_ID", "asc testflight groups list --app APP_ID"},
		},
		{
			name: "app version",
			args: []string{"apps", "view", "--id", "123", "--version", "DO_NOT_PRINT"},
			want: []string{"asc versions view --app APP_ID --version VERSION", "asc versions view --version-id VERSION_ID"},
		},
		{
			name: "app info copyright",
			args: []string{"apps", "info", "edit", "--copyright", "DO_NOT_PRINT"},
			want: []string{"asc versions update --version-id VERSION_ID --copyright TEXT"},
		},
		{
			name: "version content rights",
			args: []string{"versions", "update", "--content-rights", "DO_NOT_PRINT"},
			want: []string{"asc apps update --id APP_ID --content-rights DOES_NOT_USE_THIRD_PARTY_CONTENT"},
		},
		{
			name: "app setup support url",
			args: []string{"app-setup", "info", "set", "--support-url", "DO_NOT_PRINT"},
			want: []string{"asc apps info edit --app APP_ID --version VERSION --platform IOS --locale LOCALE --support-url URL"},
		},
		{
			name: "review details update file",
			args: []string{"review", "details-update", "--version-id", "VER_1", "--file", "DO_NOT_PRINT"},
			want: []string{"asc review details set --version-id VERSION_ID --file PATH", "asc review details plan"},
		},
		{
			name: "review details create file",
			args: []string{"review", "details-create", "--version-id", "VER_1", "--file", "DO_NOT_PRINT"},
			want: []string{"asc review details set --version-id VERSION_ID --file PATH", "asc review details plan"},
		},
		{
			name: "localizations update set",
			args: []string{"localizations", "update", "--id", "loc-1", "--set", "DO_NOT_PRINT"},
			want: []string{"Pass field flags directly", "--description", "--name"},
		},
		{
			name: "localizations list version localization id",
			args: []string{"localizations", "list", "--version-localization-id", "DO_NOT_PRINT"},
			want: []string{"asc localizations view --id LOCALIZATION_ID", "asc localizations list --version VERSION_ID"},
		},
		{
			name: "localizations list localization id",
			args: []string{"localizations", "list", "--localization-id", "DO_NOT_PRINT"},
			want: []string{"asc localizations view --id LOCALIZATION_ID", "asc localizations list --version VERSION_ID", "asc localizations list --app APP_ID"},
		},
		{
			name:    "localizations list id",
			args:    []string{"localizations", "list", "--id", "DO_NOT_PRINT"},
			want:    []string{"asc localizations view --id LOCALIZATION_ID", "asc localizations list --version VERSION_ID", "asc localizations list --app APP_ID"},
			without: "Try:\n  --app",
		},
		{
			name:    "localizations list app-info id",
			args:    []string{"localizations", "list", "--type", "app-info", "--id", "DO_NOT_PRINT"},
			want:    []string{"asc localizations view --type app-info --id LOCALIZATION_ID", "asc localizations list --type app-info --app APP_ID (optionally with --app-info APP_INFO_ID)"},
			without: "--version VERSION_ID",
		},
		{
			name:    "localizations list app-info resource name id",
			args:    []string{"localizations", "list", "--type", "appInfoLocalizations", "--id", "DO_NOT_PRINT"},
			want:    []string{"asc localizations view --type app-info --id LOCALIZATION_ID", "asc localizations list --type app-info --app APP_ID (optionally with --app-info APP_INFO_ID)"},
			without: "--version VERSION_ID",
		},
		{
			name:    "localizations list app-info id before type",
			args:    []string{"localizations", "list", "--id", "DO_NOT_PRINT", "--type", "app-info"},
			want:    []string{"asc localizations view --type app-info --id LOCALIZATION_ID", "asc localizations list --type app-info --app APP_ID (optionally with --app-info APP_INFO_ID)"},
			without: "--version VERSION_ID",
		},
		{
			name:    "localizations list env type app-info id",
			args:    []string{"localizations", "list", "--type", "@env:ASC_TEST_LOC_TYPE", "--id", "DO_NOT_PRINT"},
			want:    []string{"asc localizations view --type app-info --id LOCALIZATION_ID", "asc localizations list --type app-info --app APP_ID (optionally with --app-info APP_INFO_ID)"},
			without: "--version VERSION_ID",
		},
		{
			name:    "localizations list id before unresolved env type",
			args:    []string{"localizations", "list", "--id", "DO_NOT_PRINT", "--type", "@env:ASC_TEST_LOC_TYPE"},
			want:    []string{"asc localizations view --id LOCALIZATION_ID (add --type app-info for app-info localizations)", "asc localizations list --app APP_ID", "--type app-info for app-info localizations"},
			without: "@env:ASC_TEST_LOC_TYPE",
		},
		{
			name:    "localizations list localization id before unresolved file type",
			args:    []string{"localizations", "list", "--localization-id", "DO_NOT_PRINT", "--type", "@file:./loc-type.txt"},
			want:    []string{"asc localizations view --id LOCALIZATION_ID (add --type app-info for app-info localizations)", "asc localizations list --app APP_ID", "--type app-info for app-info localizations"},
			without: "@file:./loc-type.txt",
		},
		{
			name:    "localizations list app-info localization id",
			args:    []string{"localizations", "list", "--type", "app-info", "--localization-id", "DO_NOT_PRINT"},
			want:    []string{"asc localizations view --type app-info --id LOCALIZATION_ID", "asc localizations list --type app-info --app APP_ID (optionally with --app-info APP_INFO_ID)"},
			without: "--version VERSION_ID",
		},
		{
			name:    "localizations list app value app-info does not set type",
			args:    []string{"localizations", "list", "--app", "app-info", "--id", "DO_NOT_PRINT"},
			want:    []string{"asc localizations view --id LOCALIZATION_ID", "asc localizations list --version VERSION_ID"},
			without: "--type app-info",
		},
		{
			name:    "localizations list unrelated flag",
			args:    []string{"localizations", "list", "--version", "ver-1", "--bogus", "DO_NOT_PRINT"},
			without: "asc localizations view --id LOCALIZATION_ID",
		},
		{
			name: "localizations update file",
			args: []string{"localizations", "update", "--id", "loc-1", "--file", "DO_NOT_PRINT"},
			want: []string{"asc localizations upload --version VERSION_ID --path FILE_OR_DIR", "asc metadata push --app APP_ID --version VERSION --dir ./metadata"},
		},
		{
			name: "localizations update path",
			args: []string{"localizations", "update", "--id", "loc-1", "--path", "DO_NOT_PRINT"},
			want: []string{"asc localizations upload", "asc metadata push"},
		},
		{
			name: "localizations update title",
			args: []string{"localizations", "update", "--id", "loc-1", "--title", "DO_NOT_PRINT"},
			want: []string{"--name", "--whats-new"},
		},
		{
			name: "localizations update release-notes",
			args: []string{"localizations", "update", "--id", "loc-1", "--release-notes", "DO_NOT_PRINT"},
			want: []string{"--whats-new"},
		},
		{
			name: "localizations update app info localization",
			args: []string{"localizations", "update", "--type", "app-info", "--app-info-localization", "DO_NOT_PRINT"},
			want: []string{"asc localizations list", "--type app-info", "--id"},
		},
		{
			name: "subscriptions availability edit availability id",
			args: []string{"subscriptions", "pricing", "availability", "edit", "--availability-id", "DO_NOT_PRINT", "--territories", "USA"},
			want: []string{"--subscription-id SUB_ID", "asc subscriptions list"},
		},
		{
			name: "subscriptions availability edit id",
			args: []string{"subscriptions", "pricing", "availability", "edit", "--id", "DO_NOT_PRINT", "--territories", "USA"},
			want: []string{"--subscription-id SUB_ID", "asc subscriptions list"},
		},
		{
			name: "subscriptions availability view id",
			args: []string{"subscriptions", "pricing", "availability", "view", "--id", "DO_NOT_PRINT"},
			want: []string{"--availability-id", "--subscription-id"},
		},
		{
			name: "subscriptions availability territories id",
			args: []string{"subscriptions", "pricing", "availability", "available-territories", "--id", "DO_NOT_PRINT"},
			want: []string{"--availability-id", "--subscription-id"},
		},
		{
			name: "profiles list bundle id",
			args: []string{"profiles", "list", "--bundle-id", "DO_NOT_PRINT"},
			want: []string{"asc bundle-ids profiles list --id BUNDLE_ID", "asc bundle-ids list --identifier"},
		},
		{
			name: "builds wait include",
			args: []string{"builds", "wait", "--app", "123456789", "--latest", "--include", "DO_NOT_PRINT"},
			want: []string{"asc builds info", "--include"},
		},
		{
			name: "reviews response view review id",
			args: []string{"reviews", "response", "view", "--review-id", "DO_NOT_PRINT"},
			want: []string{"asc reviews response for-review --review-id REVIEW_ID", "--id RESPONSE_ID"},
		},
		{
			name: "reviews ratings territory",
			args: []string{"reviews", "ratings", "--territory", "DO_NOT_PRINT"},
			want: []string{"--country us"},
		},
		{
			name: "reviews list country",
			args: []string{"reviews", "list", "--country", "DO_NOT_PRINT"},
			want: []string{"--territory USA"},
		},
		{
			name: "testflight review view build id",
			args: []string{"testflight", "review", "view", "--build-id", "DO_NOT_PRINT"},
			want: []string{"asc testflight review submissions list --build-id BUILD_ID", "asc builds info --build-id BUILD_ID --include betaAppReviewSubmission"},
		},
		{
			name: "review submit submission",
			args: []string{"review", "submit", "--submission", "DO_NOT_PRINT"},
			want: []string{"asc review submissions-submit --id SUBMISSION_ID --confirm"},
		},
		{
			name: "review attachments upload version id",
			args: []string{"review", "attachments-upload", "--version-id", "DO_NOT_PRINT"},
			want: []string{"--review-detail REVIEW_DETAIL_ID", "asc review details-get --version-id VERSION_ID"},
		},
		{
			name: "subscriptions versions list subscription group id",
			args: []string{"subscriptions", "versions", "list", "--subscription-group-id", "DO_NOT_PRINT"},
			want: []string{"--subscription-id SUBSCRIPTION_ID", "asc subscriptions groups versions list --group-id GROUP_ID"},
		},
		{
			name: "subscriptions review screenshots create iap id",
			args: []string{"subscriptions", "review", "screenshots", "create", "--iap-id", "DO_NOT_PRINT"},
			want: []string{"--subscription-id SUBSCRIPTION_ID", "asc iap review-screenshots create --iap-id IAP_ID"},
		},
		{
			name: "subscriptions groups versions localizations create if exists",
			args: []string{"subscriptions", "groups", "versions", "localizations", "create", "--version-id", "VER_1", "--if-exists", "DO_NOT_PRINT"},
			want: []string{"asc subscriptions groups versions localizations list --version-id VERSION_ID", "asc subscriptions groups versions localizations update --id LOCALIZATION_ID"},
		},
		{
			name: "testflight testers view include",
			args: []string{"testflight", "testers", "view", "--id", "TESTER_1", "--include", "DO_NOT_PRINT"},
			want: []string{"asc testflight testers list", "--include apps,betaGroups,builds"},
		},
		{
			name: "testflight groups view include",
			args: []string{"testflight", "groups", "view", "--id", "GROUP_1", "--include", "DO_NOT_PRINT"},
			want: []string{
				"asc testflight groups builds list --group-id GROUP_ID",
				"asc testflight groups testers list --group-id GROUP_ID",
				"asc testflight groups list --app APP_ID --include app,builds,betaTesters,betaRecruitmentCriteria",
			},
		},
		{
			name: "testflight testers builds list app",
			args: []string{"testflight", "testers", "builds", "list", "--app", "DO_NOT_PRINT"},
			want: []string{
				"Find a tester ID with asc testflight testers list --app APP_ID, then pass --tester-id TESTER_ID",
				"asc builds list --app APP_ID",
			},
		},
		{
			name: "pricing availability create availability",
			args: []string{"pricing", "availability", "create", "--app", "123456789", "--availability", "DO_NOT_PRINT"},
			want: []string{"--available", "asc pricing availability edit --app APP_ID --territory TERRITORY --available true"},
		},
		{
			name: "pricing schedule manual prices app",
			args: []string{"pricing", "schedule", "manual-prices", "--app", "DO_NOT_PRINT"},
			want: []string{"asc pricing schedule view --app APP_ID --output json", "asc pricing schedule manual-prices --schedule SCHEDULE_ID"},
		},
		{
			name: "pricing schedule automatic prices app",
			args: []string{"pricing", "schedule", "automatic-prices", "--app", "DO_NOT_PRINT"},
			want: []string{"asc pricing schedule view --app APP_ID --output json", "asc pricing schedule automatic-prices --schedule SCHEDULE_ID"},
		},
		{
			name: "subscriptions offer-codes custom-codes list subscription id",
			args: []string{"subscriptions", "offers", "offer-codes", "custom-codes", "list", "--subscription-id", "DO_NOT_PRINT"},
			want: []string{"--offer-code-id OFFER_CODE_ID", "asc subscriptions offers offer-codes list --subscription-id SUBSCRIPTION_ID"},
		},
		{
			name: "testflight review edit feedback email",
			args: []string{"testflight", "review", "edit", "--id", "DETAIL_1", "--feedback-email", "DO_NOT_PRINT"},
			want: []string{"asc testflight app-localizations list --app APP_ID", "--feedback-email", "--contact-email"},
		},
		{
			name: "testflight app-localizations update app",
			args: []string{"testflight", "app-localizations", "update", "--app", "DO_NOT_PRINT"},
			want: []string{"asc testflight app-localizations list --app APP_ID --output json", "--id LOCALIZATION_ID", "asc testflight app-localizations create"},
		},
		{
			name: "categories list app",
			args: []string{"categories", "list", "--app", "DO_NOT_PRINT"},
			want: []string{"asc apps info relationships view --app APP_ID", "omit --app"},
		},
		{
			name: "categories list platform",
			args: []string{"categories", "list", "--platform", "DO_NOT_PRINT"},
			want: []string{"asc api GET /v1/appCategories --query 'filter[platforms]=IOS'"},
		},
		{
			name: "categories view app",
			args: []string{"categories", "view", "--app", "DO_NOT_PRINT"},
			want: []string{"--category-id CATEGORY_ID", "asc apps info relationships view --app APP_ID", "asc categories set --app APP_ID"},
		},
		{
			name: "build groups app",
			args: []string{"builds", "groups", "list", "--app", "DO_NOT_PRINT"},
			want: []string{"asc testflight groups list --app APP_ID", "asc builds groups list --build-id BUILD_ID"},
		},
		{
			name:    "builds info version id",
			args:    []string{"builds", "info", "--version-id", "DO_NOT_PRINT"},
			want:    []string{"asc builds info --build-id BUILD_ID", "asc versions view --version-id VERSION_ID --include-build --output json", "asc builds list --app APP_ID --version VERSION --platform PLATFORM"},
			without: "\n  --id",
		},
		{
			name: "metadata push version id",
			args: []string{"metadata", "push", "--version-id", "DO_NOT_PRINT"},
			want: []string{"--version VERSION", "version/<VERSION> under --dir", "asc versions view --version-id VERSION_ID --output json"},
		},
		{
			name: "metadata apply version id",
			args: []string{"metadata", "apply", "--version-id", "DO_NOT_PRINT"},
			want: []string{"--version VERSION", "version/<VERSION> under --dir", "asc versions view --version-id VERSION_ID --output json"},
		},
		{
			name: "metadata validate version id",
			args: []string{"metadata", "validate", "--version-id", "DO_NOT_PRINT"},
			want: []string{"--version VERSION", "version/<VERSION> under --dir", "asc versions view --version-id VERSION_ID --output json"},
		},
		{
			name: "testflight notifications send confirm",
			args: []string{"testflight", "notifications", "send", "--build-id", "BUILD_1", "--confirm"},
			want: []string{"asc testflight notifications send does not accept --confirm", "--build-id BUILD_ID"},
		},
		{
			name: "pricing territories list app",
			args: []string{"pricing", "territories", "list", "--app", "DO_NOT_PRINT"},
			want: []string{"omit --app", "asc pricing availability territory-availabilities --app APP_ID", "asc pricing current --app APP_ID", "asc pricing price-points --app APP_ID"},
		},
		{
			name: "pricing availability territory availabilities territory",
			args: []string{"pricing", "availability", "territory-availabilities", "--app", "123456789", "--territory", "DO_NOT_PRINT"},
			want: []string{"Omit --territory", "--paginate"},
		},
		{
			name: "pricing price points price",
			args: []string{"pricing", "price-points", "--app", "123456789", "--price", "DO_NOT_PRINT"},
			want: []string{"Omit --price", "asc pricing tiers --app APP_ID --territory TERRITORY --output table"},
		},
		{
			name: "metadata plan dry run",
			args: []string{"metadata", "plan", "--app", "123456789", "--version", "1.0", "--dir", dir, "--dry-run"},
			want: []string{"Omit --dry-run", "asc metadata plan never writes changes"},
		},
		{
			name: "screenshots upload set id",
			args: []string{"screenshots", "upload", "--version-localization", "LOC", "--path", dir, "--device-type", "IPHONE_65", "--set-id", "DO_NOT_PRINT"},
			want: []string{"--version-localization LOCALIZATION_ID --device-type DEVICE_TYPE", "--app APP_ID --version VERSION --locale LOCALE --device-type DEVICE_TYPE"},
		},
		{
			name:    "phased release app",
			args:    []string{"versions", "phased-release", "--app", "DO_NOT_PRINT"},
			want:    []string{"asc versions list --app APP_ID", "asc versions phased-release view --version-id VERSION_ID"},
			without: "delete --help",
		},
		{
			name:    "phased release view app",
			args:    []string{"versions", "phased-release", "view", "--app", "DO_NOT_PRINT"},
			want:    []string{"asc versions list --app APP_ID", "asc versions phased-release view --version-id VERSION_ID"},
			without: "delete --help",
		},
		{
			name:    "phased release view id",
			args:    []string{"versions", "phased-release", "view", "--id", "DO_NOT_PRINT"},
			want:    []string{"asc versions list --app APP_ID", "asc versions phased-release view --version-id VERSION_ID"},
			without: "delete --help",
		},
		{
			name: "versions update platform",
			args: []string{"versions", "update", "--version-id", "VER_1", "--platform", "DO_NOT_PRINT"},
			want: []string{"--version-id VERSION_ID", "asc versions list --app APP_ID --platform PLATFORM --output json", "omit --platform"},
		},
		{
			name: "apps list app",
			args: []string{"apps", "list", "--app", "DO_NOT_PRINT"},
			want: []string{"asc apps view --id APP_ID", "asc apps list --bundle-id BUNDLE_ID"},
		},
		{
			name: "apps list id",
			args: []string{"apps", "list", "--id", "DO_NOT_PRINT"},
			want: []string{"asc apps view --id APP_ID", "asc apps list --bundle-id BUNDLE_ID"},
		},
		{
			name: "apps info edit privacy policy url",
			args: []string{"apps", "info", "edit", "--app", "123456789", "--locale", "en-US", "--privacy-policy-url", "DO_NOT_PRINT"},
			want: []string{"asc localizations update --type app-info --id LOCALIZATION_ID --privacy-policy-url URL", "asc localizations list --app APP_ID --type app-info", "asc metadata push"},
		},
		{
			name: "builds list group",
			args: []string{"builds", "list", "--app", "123456789", "--group", "DO_NOT_PRINT"},
			want: []string{"asc testflight groups builds list --group-id GROUP_ID", "asc builds groups list --build-id BUILD_ID"},
		},
		{
			name: "builds groups list paginate",
			args: []string{"builds", "groups", "list", "--build-id", "BUILD_1", "--paginate"},
			want: []string{"already fetches all required pages", "omit --paginate"},
		},
		{
			name: "pricing availability view include",
			args: []string{"pricing", "availability", "view", "--app", "123456789", "--include", "DO_NOT_PRINT"},
			want: []string{"has no --include", "asc pricing availability territory-availabilities --app APP_ID"},
		},
		{
			name: "pricing schedule view include",
			args: []string{"pricing", "schedule", "view", "--app", "123456789", "--include", "DO_NOT_PRINT"},
			want: []string{"has no --include", "asc pricing schedule manual-prices --schedule SCHEDULE_ID", "/v1/apps/APP_ID/appPriceSchedule --query 'include=baseTerritory,manualPrices,automaticPrices'"},
		},
		{
			name: "subscriptions pricing availability edit all territories",
			args: []string{"subscriptions", "pricing", "availability", "edit", "--subscription-id", "SUB_1", "--all-territories"},
			want: []string{"asc pricing territories list --paginate --output json", "asc subscriptions pricing availability edit --subscription-id SUB_ID --territories TERRITORY_IDS", "--available-in-new-territories"},
		},
		{
			name: "iap pricing schedules manual-prices include",
			args: []string{"iap", "pricing", "schedules", "manual-prices", "--schedule-id", "SCHED_1", "--include", "DO_NOT_PRINT"},
			want: []string{"has no --include", "Pass --resolved", "inAppPurchasePriceSchedules/SCHEDULE_ID/manualPrices"},
		},
		{
			name: "pricing schedule automatic-prices include",
			args: []string{"pricing", "schedule", "automatic-prices", "--schedule", "SCHED_1", "--include", "DO_NOT_PRINT"},
			want: []string{"has no --include", "Pass --resolved", "appPriceSchedules/SCHEDULE_ID/automaticPrices"},
		},
		{
			name: "xcode-cloud workflows view include",
			args: []string{"xcode-cloud", "workflows", "view", "--id", "WF_1", "--include", "DO_NOT_PRINT"},
			want: []string{"has no --include", "asc xcode-cloud workflows repository --id WORKFLOW_ID", "asc xcode-cloud build-runs list --workflow-id WORKFLOW_ID"},
		},
		{
			name: "root app flag",
			args: []string{"--app", "DO_NOT_PRINT", "versions", "list"},
			want: []string{"--app is not a global flag", "after the subcommand", "ASC_APP_ID"},
		},
		{
			name: "root app flag before a subcommand that takes it",
			args: []string{"--app", "DO_NOT_PRINT", "builds", "list"},
			want: []string{"--app is not a global flag", "ASC_APP_ID"},
			text: []string{"asc builds list --app APP_ID"},
		},
		{
			name: "apps list fields",
			args: []string{"apps", "list", "--fields", "DO_NOT_PRINT"},
			want: []string{"Omit --fields to list full apps", `fields[apps]=name,bundleId`},
		},
		{
			name: "root team-id flag",
			args: []string{"--team-id", "DO_NOT_PRINT", "apps", "list"},
			want: []string{"--team-id is not a global flag", "asc cloudkit containers list --team-id TEAM_ID", "--profile=NAME"},
		},
		{
			name:    "apps list key-id",
			args:    []string{"apps", "list", "--key-id", "DO_NOT_PRINT"},
			want:    []string{"asc auth login --name MyKey --key-id KEY_ID", "ASC_KEY_ID, ASC_ISSUER_ID and ASC_PRIVATE_KEY_PATH"},
			without: "--bundle-id",
		},
		{
			name: "root private-key flag",
			args: []string{"--private-key", "DO_NOT_PRINT", "apps", "list"},
			want: []string{"asc auth login --name MyKey --key-id KEY_ID", "ASC_KEY_ID, ASC_ISSUER_ID and ASC_PRIVATE_KEY_PATH"},
		},
		{
			name:    "app id on a grace period",
			args:    []string{"subscriptions", "grace-periods", "view", "--app-id", "DO_NOT_PRINT"},
			want:    []string{"asc apps subscription-grace-period view --app APP_ID"},
			without: "Try:",
		},
		{
			name: "apps info list paginate",
			args: []string{"apps", "info", "list", "--app", "123456789", "--paginate"},
			want: []string{"makes a single request", "omit --paginate for the first page", "asc api GET /v1/apps/APP_ID/appInfos --paginate"},
		},
		{
			name: "localizations create type",
			args: []string{"localizations", "create", "--app", "123456789", "--type", "DO_NOT_PRINT"},
			want: []string{"creates App Store version localizations", "asc apps rename --app APP_ID --locale LOCALE --name TITLE", "asc metadata push", "asc localizations update --type app-info --app APP_ID --locale LOCALE --subtitle SUBTITLE"},
		},
		{
			name: "ads ad-groups find campaign",
			args: []string{"ads", "ad-groups", "find", "--campaign", "DO_NOT_PRINT"},
			want: []string{"--file", `{"field":"campaignId","operator":"EQUALS","value":CAMPAIGN_ID}`},
		},
		{
			name: "ads targeting-keywords find campaign id",
			args: []string{"ads", "targeting-keywords", "find", "--campaign-id", "DO_NOT_PRINT"},
			want: []string{"--file", `{"field":"campaignId","operator":"EQUALS","value":CAMPAIGN_ID}`},
		},
		{
			name: "ads auth status ads profile",
			args: []string{"ads", "auth", "status", "--ads-profile", "DO_NOT_PRINT"},
			want: []string{"Omit --ads-profile", "every stored Apple Ads profile", "asc ads auth discover --ads-profile NAME"},
		},
		{
			name: "versions list version fields",
			args: []string{"versions", "list", "--app", "123456789", "--version-fields", "DO_NOT_PRINT"},
			want: []string{"Omit --version-fields", `asc api GET /v1/apps/APP_ID/appStoreVersions --query "fields[appStoreVersions]=versionString,appStoreState"`},
		},
		{
			name: "subscriptions plan availability show plan type",
			args: []string{"subscriptions", "pricing", "plan-availability", "show", "--subscription-id", "SUB_1", "--plan-type", "DO_NOT_PRINT"},
			want: []string{"Omit --plan-type", "every billing plan", "asc subscriptions pricing plan-availability set"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, mode := range []string{"text", "json"} {
				t.Run(mode, func(t *testing.T) {
					deps := shared.DefaultDeps()
					deps.Client = func() (*asc.Client, error) {
						t.Fatal("parse refusal must not construct the API client")
						return nil, nil
					}
					var stdout, stderr bytes.Buffer
					deps.IO.Out, deps.IO.ErrOut = &stdout, &stderr
					args := append([]string{"--error-format", mode}, tt.args...)
					if code := RunWithDeps(args, "test-version", deps); code != ExitUsage || stdout.Len() != 0 {
						t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
					}
					got := stderr.String()
					if strings.Contains(got, "DO_NOT_PRINT") {
						t.Fatalf("rejected value leaked to %s stderr: %q", mode, got)
					}
					if tt.without != "" && strings.Contains(got, tt.without) {
						t.Fatalf("unexpected %q in %s", tt.without, got)
					}
					if mode == "json" {
						var envelope struct {
							Error jsonError `json:"error"`
						}
						if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
							t.Fatalf("decode JSON stderr %q: %v", got, err)
						}
						if envelope.Error.Type != "invalid_flag" || envelope.Error.ExitCode != ExitUsage || envelope.Error.HTTPStatus != 0 {
							t.Fatalf("unexpected JSON error %+v", envelope.Error)
						}
						got = envelope.Error.Hint
					} else if !strings.Contains(got, "unknown flag") {
						t.Fatalf("text stderr = %q, want unknown flag", got)
					} else {
						for _, want := range tt.text {
							if !strings.Contains(got, want) {
								t.Errorf("text guidance = %q, missing %q", got, want)
							}
						}
					}
					for _, want := range tt.want {
						if !strings.Contains(got, want) {
							t.Errorf("guidance = %q, missing %q", got, want)
						}
					}
				})
			}
		})
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("metadata init wrote to %q before rejecting the flag: %v", dir, err)
	}
}

func TestRun_MetadataInvalidSettingsJSONGuidance(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("DO_NOT_TRACK", "1")
	const rejected = "fixture-unknown-field"

	wantHints := map[string]string{
		"categories":         `Use a flat JSON object in categories.json under --dir for --include categories (example: {"primaryCategory":"UTILITIES"}), or pull current values into a new directory with asc metadata pull --app APP_ID --version VERSION --dir ./metadata-current --include categories. Run asc metadata --help for the supported fields.`,
		"age-rating":         `Use a flat JSON object with camelCase booleans and enums in age-rating.json under --dir for --include age-rating (example: {"gambling":false,"contests":"NONE"}), or pull current values into a new directory with asc metadata pull --app APP_ID --version VERSION --dir ./metadata-current --include age-rating. Run asc metadata --help for the supported fields.`,
		"review-information": `Use a flat JSON object in review-information.json under --dir for --include review-information with @env:NAME or @file:PATH for demoAccountPassword (example: {"contactFirstName":"Dev","contactPhone":"+1 408 555 0100","demoAccountRequired":false,"notes":"Use the guest flow."}), or pull current values into a new directory with asc metadata pull --app APP_ID --version VERSION --dir ./metadata-current --include review-information. Run asc metadata --help for the supported fields.`,
	}

	for _, scope := range []string{"categories", "age-rating", "review-information"} {
		t.Run(scope, func(t *testing.T) {
			dir := t.TempDir()
			filename := scope + ".json"
			file := filepath.Join(dir, filename)
			if err := os.WriteFile(file, []byte(`{"fixture-unknown-field":"fixture-value"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			hint := wantHints[scope]

			stdout, stderr := captureCommandOutput(t, func() {
				args := []string{
					"--error-format", "json", "metadata", "plan", "--app", "123456789",
					"--version", "1.2.3", "--dir", dir, "--include", scope,
				}
				if code := Run(args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("invalid JSON error: %v", err)
			}
			if stdout != "" || strings.Contains(stderr, rejected) || strings.Contains(stderr, dir) ||
				envelope.Error.Type != "file_invalid_format" || envelope.Error.ExitCode != ExitUsage || envelope.Error.Hint != hint {
				t.Fatalf("unexpected CLI output: stdout=%q stderr=%q", stdout, stderr)
			}

			textStdout, textStderr := captureCommandOutput(t, func() {
				args := []string{
					"metadata", "push", "--app", "123456789",
					"--version", "1.2.3", "--dir", dir, "--include", scope,
				}
				if code := Run(args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})
			if textStdout != "" || !strings.Contains(textStderr, "invalid metadata schema") || !strings.Contains(textStderr, "Hint: "+hint) {
				t.Fatalf("unexpected text CLI output: stdout=%q stderr=%q", textStdout, textStderr)
			}
		})
	}
}

func TestRun_GroupsBuildsListRecoversGroupsListFlags(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_APP_ID", "")

	const help = "For help:\n  asc testflight groups builds list --help\n"
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{
			name:       "build id",
			args:       []string{"testflight", "groups", "builds", "list", "--build-id", "BUILD_ID"},
			wantStderr: "Error: unknown flag `--build-id` for `asc testflight groups builds list`\nTry:\n  asc testflight groups list --build-id BUILD_ID\n" + help,
		},
		{
			name:       "app with empty optional next",
			args:       []string{"testflight", "groups", "builds", "list", "--app", "APP_ID", "--next="},
			wantStderr: "Error: unknown flag `--app` for `asc testflight groups builds list`\nTry:\n  asc testflight groups list --app APP_ID --next=\n" + help,
		},
		{
			name:       "group id mixed with a groups list flag",
			args:       []string{"testflight", "groups", "builds", "list", "--group-id", "GROUP_ID", "--app", "APP_ID"},
			wantStderr: "Error: unknown flag `--app` for `asc testflight groups builds list`\n" + help,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("exit code = %d, want %d", code, ExitUsage)
				}
			})
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
		})
	}
}

func TestRun_CommonWrongCommandPathsRecoverInOneStep(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STRICT_AUTH", "")

	tests := []struct {
		name        string
		args        []string
		wantStderr  string
		wantCommand string
	}{
		{
			name:        "joined review submissions after a root flag with spaced false boolean",
			args:        []string{"--profile", "Team Profile", "reviewsubmissions", "list", "--app", "APP_ID", "--paginate", "false"},
			wantStderr:  "Error: unknown command `asc reviewsubmissions list`\nTry:\n  asc --profile 'Team Profile' review submissions list --app APP_ID --paginate false\nFor help:\n  asc --help\n",
			wantCommand: "asc",
		},
		{
			name:        "joined review submissions",
			args:        []string{"reviewsubmissions", "list", "--app", "APP_ID"},
			wantStderr:  "Error: unknown command `asc reviewsubmissions list`\nTry:\n  asc review submissions list --app APP_ID\nFor help:\n  asc --help\n",
			wantCommand: "asc",
		},
		{
			name:        "joined review submissions with inline int",
			args:        []string{"reviewsubmissions", "list", "--app", "APP_ID", "--limit=10"},
			wantStderr:  "Error: unknown command `asc reviewsubmissions list`\nTry:\n  asc review submissions list --app APP_ID --limit=10\nFor help:\n  asc --help\n",
			wantCommand: "asc",
		},
		{
			name:        "joined review submissions with spaced int",
			args:        []string{"reviewsubmissions", "list", "--app", "APP_ID", "--limit", "10"},
			wantStderr:  "Error: unknown command `asc reviewsubmissions list`\nTry:\n  asc review submissions list --app APP_ID --limit 10\nFor help:\n  asc --help\n",
			wantCommand: "asc",
		},
		{
			name:        "joined review submissions short help",
			args:        []string{"reviewsubmissions", "list", "-h"},
			wantStderr:  "Error: unknown command `asc reviewsubmissions list`\nTry:\n  asc review submissions list -h\nFor help:\n  asc --help\n",
			wantCommand: "asc",
		},
		{
			name:        "joined review submissions with empty optional platform",
			args:        []string{"reviewsubmissions", "list", "--app", "APP_ID", "--platform="},
			wantStderr:  "Error: unknown command `asc reviewsubmissions list`\nTry:\n  asc review submissions list --app APP_ID --platform=\nFor help:\n  asc --help\n",
			wantCommand: "asc",
		},
		{
			name:        "joined review submissions with spaced empty optional platform",
			args:        []string{"reviewsubmissions", "list", "--app", "APP_ID", "--platform", ""},
			wantStderr:  "Error: unknown command `asc reviewsubmissions list`\nTry:\n  asc review submissions list --app APP_ID --platform ''\nFor help:\n  asc --help\n",
			wantCommand: "asc",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

			var telemetryCalls int
			var gotCommand string
			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(command, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				telemetryCalls++
				gotCommand = command
				gotExitCode = exitCode
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if telemetryCalls != 1 || gotCommand != test.wantCommand || gotExitCode != ExitUsage {
				t.Fatalf("unexpected telemetry call: calls=%d command=%q exit=%d", telemetryCalls, gotCommand, gotExitCode)
			}
			if gotContext.InvocationShape != telemetry.InvocationShapeUnknownChild ||
				gotContext.ErrorKind != telemetry.ErrorKindOther ||
				gotContext.FailureStage != telemetry.FailureStageValidation ||
				gotContext.OutcomeKind != telemetry.OutcomeUsageError ||
				gotContext.FailureParameter != "" {
				t.Fatalf("unexpected telemetry context: %+v", gotContext)
			}
		})
	}
}

func TestRun_CommonWrongCommandPathUsesConfiguredAppID(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_APP_ID", "temporary")
	if err := os.Unsetenv("ASC_APP_ID"); err != nil {
		t.Fatalf("Unsetenv() error: %v", err)
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(configPath, []byte(`{"app_id":"APP_FROM_CONFIG"}`), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	t.Setenv("ASC_CONFIG_PATH", configPath)

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"reviewsubmissions", "list"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	want := "Error: unknown command `asc reviewsubmissions list`\n" +
		"Try:\n" +
		"  asc review submissions list\n" +
		"For help:\n" +
		"  asc --help\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
}

func TestRun_CommonWrongCommandPathDoesNotCopyInvalidTypedValues(t *testing.T) {
	tests := [][]string{
		{"reviewsubmissions", "list", "--limit=abc"},
		{"reviewsubmissions", "list", "--limit", "abc"},
	}
	want := "Error: unknown command `asc reviewsubmissions`\n" +
		"Try:\n" +
		"  asc reviews --help\n" +
		"  asc review --help\n" +
		"For help:\n" +
		"  asc --help\n"

	for _, args := range tests {
		resetReportFlags(t)
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run(args, "1.0.0"); code != ExitUsage {
				t.Fatalf("Run(%q) exit code = %d, want %d", args, code, ExitUsage)
			}
		})

		if stdout != "" {
			t.Fatalf("Run(%q) stdout = %q, want empty", args, stdout)
		}
		if stderr != want {
			t.Fatalf("Run(%q) stderr = %q, want %q", args, stderr, want)
		}
	}
}

func TestRun_CommonWrongCommandPathDoesNotCopyUnsupportedSuffix(t *testing.T) {
	tests := [][]string{
		{"reviewsubmissions", "list", "--app", "APP_ID", "localizations"},
		{"reviewsubmissions", "list", "--app"},
		{"reviewsubmissions", "list", "---app", "APP_ID"},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--paginate=maybe"},
	}
	want := "Error: unknown command `asc reviewsubmissions`\n" +
		"Try:\n" +
		"  asc reviews --help\n" +
		"  asc review --help\n" +
		"For help:\n" +
		"  asc --help\n"

	for _, args := range tests {
		resetReportFlags(t)
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run(args, "1.0.0"); code != ExitUsage {
				t.Fatalf("Run(%q) exit code = %d, want %d", args, code, ExitUsage)
			}
		})

		if stdout != "" {
			t.Fatalf("Run(%q) stdout = %q, want empty", args, stdout)
		}
		if stderr != want {
			t.Fatalf("Run(%q) stderr = %q, want %q", args, stderr, want)
		}
	}
}

func TestRun_CommonWrongCommandPathRecoveryDoesNotInterceptCanonicalHelp(t *testing.T) {
	resetReportFlags(t)

	tests := [][]string{
		{"versions", "view", "--help"},
		{"review", "submissions", "list", "--help"},
		{"review", "submissions-list", "--help"},
		{"testflight", "groups", "list", "--help"},
	}
	for _, args := range tests {
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run(args, "1.0.0"); code != ExitSuccess {
				t.Fatalf("Run(%q) exit code = %d, want %d", args, code, ExitSuccess)
			}
		})
		if stderr != "" {
			t.Fatalf("Run(%q) stderr = %q, want empty", args, stderr)
		}
		if strings.Contains(stdout, "Try:") {
			t.Fatalf("Run(%q) was intercepted by recovery: %q", args, stdout)
		}
		if !strings.Contains(stdout, "USAGE") {
			t.Fatalf("Run(%q) stdout = %q, want command help", args, stdout)
		}
	}
}

func TestRun_CommonWrongCommandPathWritesJUnitReport(t *testing.T) {
	resetReportFlags(t)
	reportPath := filepath.Join(t.TempDir(), "junit.xml")

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{
			"--report", "junit",
			"--report-file", reportPath,
			"reviewsubmissions", "list", "--app", "APP_ID",
		}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	wantStderr := "Error: unknown command `asc reviewsubmissions list`\n" +
		"Try:\n" +
		"  asc review submissions list --app APP_ID\n" +
		"For help:\n" +
		"  asc --help\n"
	if stderr != wantStderr || strings.Contains(stderr, reportPath) {
		t.Fatalf("stderr = %q, want %q without report path", stderr, wantStderr)
	}

	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	var suite struct {
		Failures  int `xml:"failures,attr"`
		TestCases []struct {
			Name    string `xml:"name,attr"`
			Failure struct {
				Message string `xml:"message,attr"`
			} `xml:"failure"`
		} `xml:"testcase"`
	}
	if err := xml.Unmarshal(data, &suite); err != nil {
		t.Fatalf("xml.Unmarshal() error: %v", err)
	}
	if suite.Failures != 1 || len(suite.TestCases) != 1 || suite.TestCases[0].Name != "asc" {
		t.Fatalf("unexpected JUnit payload: %+v", suite)
	}
	if got, want := suite.TestCases[0].Failure.Message, "unknown command `asc reviewsubmissions list`"; got != want {
		t.Fatalf("failure message = %q, want %q", got, want)
	}
}

func TestRun_CommonWrongCommandPathPreservesRootFlagValueNamedReport(t *testing.T) {
	resetReportFlags(t)
	resetSelectedProfile(t)

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{
			"--profile", "--report", "reviewsubmissions", "list", "--app", "APP_ID",
		}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	want := "Error: unknown command `asc reviewsubmissions list`\n" +
		"Try:\n" +
		"  asc --profile --report review submissions list --app APP_ID\n" +
		"For help:\n" +
		"  asc --help\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
}

func TestRun_CommonWrongCommandPathReportWriteFailureReturnsExitError(t *testing.T) {
	resetReportFlags(t)
	reportPath := filepath.Join(t.TempDir(), "junit.xml")
	if err := os.WriteFile(reportPath, []byte("existing"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
	var calls int
	var gotCommand string
	var gotExit int
	var gotContext telemetry.EventContext
	emitTelemetry = func(command, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
		calls++
		gotCommand = command
		gotExit = exitCode
		gotContext = eventContext
	}

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{
			"--report", "junit",
			"--report-file", reportPath,
			"reviewsubmissions", "list", "--app", "APP_ID",
		}, "1.0.0"); code != ExitError {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
		}
	})

	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if !strings.HasPrefix(stderr, "Error: unknown command `asc reviewsubmissions list`\nTry:\n") ||
		!strings.Contains(stderr, "For help:\n  asc --help\n") ||
		!strings.Contains(stderr, "Error: failed to write JUnit report:") {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
	if calls != 1 || gotCommand != "asc" || gotExit != ExitError ||
		gotContext.FailureStage != telemetry.FailureStageExecution ||
		gotContext.ErrorKind != telemetry.ErrorKindOther ||
		gotContext.OutcomeKind != telemetry.OutcomeInternalError {
		t.Fatalf("unexpected telemetry: calls=%d command=%q exit=%d context=%+v", calls, gotCommand, gotExit, gotContext)
	}
}

func TestRun_UnknownHybridSubcommandReturnsUsageBeforeAuth(t *testing.T) {
	resetReportFlags(t)

	tempDir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "missing.json"))
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STRICT_AUTH", "")

	tests := []struct {
		name string
		args []string
	}{
		{name: "reviews", args: []string{"reviews", "lsti", "--app", "APP_ID"}},
		{name: "xcode cloud workflows", args: []string{"xcode-cloud", "workflows", "lsti", "--app", "APP_ID"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, "For help:\n") {
				t.Fatalf("expected concise help pointer, got %q", stderr)
			}
			if strings.Contains(stderr, "SUBCOMMANDS") {
				t.Fatalf("did not expect full command help, got %q", stderr)
			}
			if strings.Contains(stderr, "missing authentication") {
				t.Fatalf("expected unknown child validation before auth resolution, got %q", stderr)
			}
		})
	}
}

func TestRun_RemovedCommandsPreserveMigrationGuidance(t *testing.T) {
	resetReportFlags(t)

	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "apps create", args: []string{"apps", "create"}, wantStderr: "Use `asc web apps create` instead."},
		{name: "submit create", args: []string{"submit", "create"}, wantStderr: "Use `asc review submit`"},
		{name: "submit preflight", args: []string{"submit", "preflight"}, wantStderr: "Use `asc validate` instead."},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("expected migration guidance %q, got %q", test.wantStderr, stderr)
			}
		})
	}
}

func TestRun_SnitchPreservesPositionalDescription(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	var gotExitCode int
	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
		gotExitCode = exitCode
		gotContext = eventContext
	}

	_, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"snitch", "--dry-run", "status command needs bundle ID support"}, "1.0.0"); code != ExitSuccess {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitSuccess)
		}
	})

	if !strings.Contains(stderr, "status command needs bundle ID support") {
		t.Fatalf("expected snitch preview to preserve description, got %q", stderr)
	}
	if gotExitCode != ExitSuccess || gotContext.InvocationShape != telemetry.InvocationShapeLeaf {
		t.Fatalf("unexpected telemetry for successful positional snitch: exit=%d context=%+v", gotExitCode, gotContext)
	}
}

func TestRun_UnknownFlagSuggestsRealFlagAndEmitsContext(t *testing.T) {
	resetReportFlags(t)
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
		gotContext = eventContext
	}

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"versions", "attach-build", "--version-id", "VERSION_ID", "--buid-id", "BUILD_ID"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "Error: unknown flag `--buid-id` for `asc versions attach-build`") {
		t.Fatalf("expected normalized unknown flag diagnostic, got %q", stderr)
	}
	if strings.Contains(stderr, "flag provided but not defined") {
		t.Fatalf("did not expect raw Go flag diagnostic, got %q", stderr)
	}
	if !strings.Contains(stderr, "Try:\n  --build-id\n") {
		t.Fatalf("expected --build-id suggestion, got %q", stderr)
	}
	if gotContext.InvocationShape != telemetry.InvocationShapeLeaf ||
		gotContext.ErrorKind != telemetry.ErrorKindUnknownFlag ||
		gotContext.FailureStage != telemetry.FailureStageParse ||
		gotContext.OutcomeKind != telemetry.OutcomeUsageError {
		t.Fatalf("unexpected telemetry context: %+v", gotContext)
	}
	if gotContext.FailureParameter != "--buid-id" {
		t.Fatalf("FailureParameter = %q, want --buid-id", gotContext.FailureParameter)
	}
}

func TestRun_UnknownIdentifierFlagsSuggestCommandSpecificFlags(t *testing.T) {
	resetReportFlags(t)

	tests := []struct {
		name           string
		args           []string
		wantSuggestion string
	}{
		{
			name:           "generic version ID",
			args:           []string{"versions", "app-clip-default-experience", "view", "--id", "VERSION_ID"},
			wantSuggestion: "Try:\n  --version-id\n",
		},
		{
			name:           "qualified subscription version ID",
			args:           []string{"subscriptions", "versions", "view", "--subscription-version-id", "VERSION_ID"},
			wantSuggestion: "Try:\n  --id\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantSuggestion) {
				t.Fatalf("expected %q, got %q", test.wantSuggestion, stderr)
			}
		})
	}
}

func TestRun_UnknownFlagDoesNotSuggestHiddenCompatibilityFlag(t *testing.T) {
	resetReportFlags(t)

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"iap", "setup", "--nam", "value"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "Error: unknown flag `--nam` for `asc iap setup`") {
		t.Fatalf("expected normalized unknown flag diagnostic, got %q", stderr)
	}
	for _, line := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(line, "  --") && strings.Contains(line, "--name") {
			t.Fatalf("hidden compatibility flag must not be suggested, got %q", stderr)
		}
	}
}

func TestRun_UnknownFlagSuggestsTwoFactorCodeCommand(t *testing.T) {
	resetReportFlags(t)

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{
			"web", "apps", "create", "--two-factor-cod", "PRIVATE_VALUE",
		}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	want := "Error: unknown flag `--two-factor-cod` for `asc web apps create`\n" +
		"Try:\n" +
		"  --two-factor-code-command\n" +
		"For help:\n" +
		"  asc web apps create --help\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if strings.Contains(stderr, "PRIVATE_VALUE") {
		t.Fatalf("stderr leaked a following argument: %q", stderr)
	}
}

func TestRun_UnknownCommandDoesNotSuggestRemovedSurface(t *testing.T) {
	resetReportFlags(t)

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"iap", "imagez"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.HasPrefix(stderr, "Error: unknown command `asc iap imagez`\n") {
		t.Fatalf("expected generic unknown command diagnostic, got %q", stderr)
	}
	if !strings.HasSuffix(stderr, "For help:\n  asc iap --help\n") {
		t.Fatalf("expected generic help pointer, got %q", stderr)
	}
	if strings.Contains(stderr, "asc iap images") {
		t.Fatalf("removed command must not be suggested, got %q", stderr)
	}
}

func TestDeprecatedHelpDetectionUsesLifecycleMarkers(t *testing.T) {
	for _, help := range []string{
		"DEPRECATED: use --app",
		"Deprecated alias for --app",
		"[deprecated, ignored] Previously used this flag",
		"In-app purchase ID, product ID, or exact current name (deprecated)",
	} {
		if !isDeprecatedFlagHelp(help) {
			t.Fatalf("isDeprecatedFlagHelp(%q) = false, want true", help)
		}
	}
	for _, help := range []string{
		"Sparse fields: kidsAgeBand (deprecated by Apple; prefer age-rating data)",
		"not-deprecated compatibility surface",
	} {
		if isDeprecatedFlagHelp(help) {
			t.Fatalf("isDeprecatedFlagHelp(%q) = true, want false", help)
		}
	}

	for _, help := range []string{
		"DEPRECATED: use `asc iap versions images`.",
		"Manage deprecated product-scoped images.",
		"Manage subscription availability (deprecated by Apple).",
	} {
		if !isDeprecatedCommandHelp(help) {
			t.Fatalf("isDeprecatedCommandHelp(%q) = false, want true", help)
		}
	}
	for _, help := range []string{
		"Submit a version that replaces a deprecated resource.",
		"Manage current images.",
		"not-deprecated compatibility surface",
	} {
		if isDeprecatedCommandHelp(help) {
			t.Fatalf("isDeprecatedCommandHelp(%q) = true, want false", help)
		}
	}
}

func TestRun_DeprecationMentionsRemainSuggestionCandidates(t *testing.T) {
	resetReportFlags(t)

	_, commandStderr := captureCommandOutput(t, func() {
		if code := Run([]string{"iap", "versions", "subimt"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})
	if !strings.Contains(commandStderr, "Try:\n  asc iap versions submit --help\n") {
		t.Fatalf("stable command with deprecation context must remain suggestible, got %q", commandStderr)
	}

	_, flagStderr := captureCommandOutput(t, func() {
		if code := Run([]string{"apps", "list", "--app-info-field", "kidsAgeBand"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})
	if !strings.Contains(flagStderr, "Try:\n  --app-info-fields\n") {
		t.Fatalf("stable flag with deprecation context must remain suggestible, got %q", flagStderr)
	}
}

func TestRun_UnknownGroupFlagIsNotClassifiedAsBareGroup(t *testing.T) {
	resetReportFlags(t)
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
		gotContext = eventContext
	}

	captureCommandOutput(t, func() {
		if code := Run([]string{"builds", "--definitely-invalid"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if gotContext.InvocationShape != telemetry.InvocationShapeGroupWithFlags ||
		gotContext.ErrorKind != telemetry.ErrorKindUnknownFlag ||
		gotContext.FailureStage != telemetry.FailureStageParse {
		t.Fatalf("unexpected telemetry context: %+v", gotContext)
	}
}

func TestRun_AlternativeDistributionHelpIncludesEUAddendumAgentGuidance(t *testing.T) {
	resetReportFlags(t)

	stdout, stderr, exitCode := runHelpSubprocess(
		t,
		t.TempDir(),
		"alternative-distribution", "--help",
	)

	if exitCode != ExitSuccess {
		t.Fatalf("help exit code = %d, want %d; stdout=%q stderr=%q", exitCode, ExitSuccess, stdout, stderr)
	}
	combined := stdout + stderr
	for _, expected := range []string{
		"Agent guidance:",
		"Alternative Distribution Addendum for EU Apps",
		"https://appstoreconnect.apple.com/agreements/#/",
	} {
		if !strings.Contains(combined, expected) {
			t.Fatalf("expected help output to contain %q, got stdout=%q stderr=%q", expected, stdout, stderr)
		}
	}
	if strings.Contains(combined, "\n  agreements  ") {
		t.Fatalf("did not expect agreements subcommand in help, got stdout=%q stderr=%q", stdout, stderr)
	}
}

func TestRun_RemovedTopLevelCommandsReturnUnknown(t *testing.T) {
	resetReportFlags(t)

	tests := []struct {
		name string
		arg  string
	}{
		{name: "assets removed", arg: "assets"},
		{name: "shots removed", arg: "shots"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, stderr := captureCommandOutput(t, func() {
				code := Run([]string{test.arg}, "1.0.0")
				if code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})
			if !strings.Contains(stderr, "Error: unknown command `asc "+test.arg+"`") {
				t.Fatalf("expected unknown command in stderr, got %q", stderr)
			}
		})
	}
}

func TestRun_WebBundleIDSyncAppClipInvalidSettingsJSONReturnsUsage(t *testing.T) {
	resetReportFlags(t)

	_, stderr := captureCommandOutput(t, func() {
		code := Run([]string{
			"web", "bundle-ids", "capabilities", "sync-app-clip",
			"--bundle-id", "clip-1",
			"--parent-bundle-id", "parent-1",
			"--capability", "PUSH_NOTIFICATIONS",
			"--settings-json", "null",
		}, "1.0.0")
		if code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if !strings.Contains(stderr, "--settings-json must be a JSON array") {
		t.Fatalf("expected settings-json usage error, got %q", stderr)
	}
	if strings.Contains(stderr, "--apple-id is required") {
		t.Fatalf("expected settings-json validation before auth resolution, got %q", stderr)
	}
}

func TestRun_WebBundleIDSyncAppClipMissingConfirmReturnsUsage(t *testing.T) {
	resetReportFlags(t)

	stdout, stderr := captureCommandOutput(t, func() {
		code := Run([]string{
			"web", "bundle-ids", "capabilities", "sync-app-clip",
			"--bundle-id", "clip-1",
			"--parent-bundle-id", "parent-1",
			"--capability", "PUSH_NOTIFICATIONS",
		}, "1.0.0")
		if code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "Warning: web bundle-ids capabilities sync-app-clip now requires --confirm") {
		t.Fatalf("expected --confirm migration warning, got %q", stderr)
	}
	if !strings.Contains(stderr, "Error: --confirm is required") {
		t.Fatalf("expected --confirm usage error, got %q", stderr)
	}
	if strings.Contains(stderr, "--apple-id is required") {
		t.Fatalf("expected --confirm validation before auth resolution, got %q", stderr)
	}
}

func TestRun_NoArgsShowsHelpReturnsSuccess(t *testing.T) {
	resetReportFlags(t)

	stdout, stderr := captureCommandOutput(t, func() {
		code := Run([]string{}, "1.0.0")
		if code != ExitSuccess {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitSuccess)
		}
	})

	if !strings.Contains(stdout, "USAGE") || !strings.Contains(stdout, "GETTING STARTED COMMANDS") {
		t.Fatalf("expected root help in stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}

func TestShouldCancelRunContextAfterError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "nil error does not cancel",
			err:  nil,
			want: false,
		},
		{
			name: "generic error does not cancel",
			err:  errors.New("boom"),
			want: false,
		},
		{
			name: "context canceled cancels",
			err:  context.Canceled,
			want: true,
		},
		{
			name: "wrapped context canceled cancels",
			err:  fmt.Errorf("prompt interrupted: %w", context.Canceled),
			want: true,
		},
		{
			name: "deadline exceeded cancels",
			err:  context.DeadlineExceeded,
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldCancelRunContextAfterError(tt.err); got != tt.want {
				t.Fatalf("shouldCancelRunContextAfterError(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestRun_HelpSkipsAuthResolution(t *testing.T) {
	resetReportFlags(t)

	tempDir := t.TempDir()

	tests := []struct {
		name          string
		args          []string
		wantHelpText  string
		avoidMessages []string
	}{
		{
			name:          "apps list help",
			args:          []string{"apps", "list", "--help"},
			wantHelpText:  "List apps from App Store Connect.",
			avoidMessages: []string{"missing authentication", "keychain access denied"},
		},
		{
			name:          "auth token help",
			args:          []string{"auth", "token", "--help"},
			wantHelpText:  "Print a signed JWT for direct App Store Connect API calls.",
			avoidMessages: []string{"missing authentication", "--confirm is required", "keychain access denied"},
		},
		{
			name:          "auth issuer-id help",
			args:          []string{"auth", "issuer-id", "--help"},
			wantHelpText:  "Print the active App Store Connect issuer ID.",
			avoidMessages: []string{"missing authentication", "keychain access denied"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, exitCode := runHelpSubprocess(t, tempDir, test.args...)
			combined := stdout + stderr

			if exitCode != 0 {
				t.Fatalf("help exit code = %d, want 0; stdout=%q stderr=%q", exitCode, stdout, stderr)
			}
			if !strings.Contains(combined, test.wantHelpText) {
				t.Fatalf("expected help text %q in output, got stdout=%q stderr=%q", test.wantHelpText, stdout, stderr)
			}
			for _, avoid := range test.avoidMessages {
				if strings.Contains(combined, avoid) {
					t.Fatalf("expected help path to avoid %q, got stdout=%q stderr=%q", avoid, stdout, stderr)
				}
			}
		})
	}
}

func TestRun_HelpSkipsTelemetry(t *testing.T) {
	resetReportFlags(t)
	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

	var telemetryCalls int
	emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, _ telemetry.EventContext) {
		telemetryCalls++
	}

	captureCommandOutput(t, func() {
		if code := Run([]string{"builds", "--help"}, "1.0.0"); code != ExitSuccess {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitSuccess)
		}
	})
	if telemetryCalls != 0 {
		t.Fatalf("telemetry calls = %d, want 0 for help", telemetryCalls)
	}
}

func TestMergeEnvOverridesReplacesExistingKeys(t *testing.T) {
	env := mergeEnvOverrides(
		[]string{
			"ASC_BYPASS_KEYCHAIN=1",
			"ASC_KEY_ID=PARENT",
			"UNCHANGED=keep",
		},
		map[string]string{
			"ASC_BYPASS_KEYCHAIN":  "",
			"ASC_KEY_ID":           "",
			"GO_WANT_HELP_PROCESS": "1",
		},
	)

	values := map[string]string{}
	counts := map[string]int{}
	for _, entry := range env {
		parts := strings.SplitN(entry, "=", 2)
		key := parts[0]
		value := ""
		if len(parts) == 2 {
			value = parts[1]
		}
		values[key] = value
		counts[key]++
	}

	if counts["ASC_BYPASS_KEYCHAIN"] != 1 || values["ASC_BYPASS_KEYCHAIN"] != "" {
		t.Fatalf("expected ASC_BYPASS_KEYCHAIN override, got counts=%v values=%v", counts, values)
	}
	if counts["ASC_KEY_ID"] != 1 || values["ASC_KEY_ID"] != "" {
		t.Fatalf("expected ASC_KEY_ID override, got counts=%v values=%v", counts, values)
	}
	if counts["GO_WANT_HELP_PROCESS"] != 1 || values["GO_WANT_HELP_PROCESS"] != "1" {
		t.Fatalf("expected GO_WANT_HELP_PROCESS override, got counts=%v values=%v", counts, values)
	}
	if values["UNCHANGED"] != "keep" {
		t.Fatalf("expected unrelated env to be preserved, got values=%v", values)
	}
}

func TestHasPositionalArgs_EndOfFlagsSeparator(t *testing.T) {
	root := RootCommand("1.0.0")

	if got := hasPositionalArgs(root.FlagSet, []string{"--", "--version"}); !got {
		t.Fatalf("hasPositionalArgs() = %v, want true", got)
	}
}

func TestRootCommand_UnknownCommandPrintsHelpError(t *testing.T) {
	root := RootCommand("1.2.3")
	if err := root.Parse([]string{"unknown-subcommand"}); err != nil {
		t.Fatalf("Parse() error: %v", err)
	}

	_, stderr := captureCommandOutput(t, func() {
		err := root.Run(context.Background())
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("Run() error = %v, want %v", err, flag.ErrHelp)
		}
	})

	if !strings.Contains(stderr, "Unknown command: unknown-subcommand") {
		t.Fatalf("expected unknown command output, got %q", stderr)
	}
}

func TestRootCommand_UsageGroupsSubcommands(t *testing.T) {
	root := RootCommand("1.2.3")
	usage := root.UsageFunc(root)

	if strings.Contains(usage, "SUBCOMMANDS") {
		t.Fatalf("usage should not use a single SUBCOMMANDS section, got %q", usage)
	}

	if !strings.Contains(usage, "GETTING STARTED COMMANDS") {
		t.Fatalf("expected GETTING STARTED group header, got %q", usage)
	}

	if !strings.Contains(usage, "  auth:") || !strings.Contains(usage, "  doctor:") || !strings.Contains(usage, "  install-skills:") || !strings.Contains(usage, "  init:") {
		t.Fatalf("expected grouped getting started commands with gh-style spacing, got %q", usage)
	}

	if !strings.Contains(usage, "ANALYTICS & FINANCE COMMANDS") {
		t.Fatalf("expected analytics group header, got %q", usage)
	}

	if !strings.Contains(usage, "  analytics:") || !strings.Contains(usage, "  finance:") {
		t.Fatalf("expected grouped analytics/finance commands, got %q", usage)
	}

	if strings.Contains(usage, "  offer-codes:") || strings.Contains(usage, "  win-back-offers:") || strings.Contains(usage, "  promoted-purchases:") {
		t.Fatalf("expected deprecated monetization shims to be hidden from primary root usage, got %q", usage)
	}
	if strings.Contains(usage, "  beta-build-localizations:") {
		t.Fatalf("expected beta-build-localizations to remain hidden from primary root usage, got %q", usage)
	}

	if !strings.Contains(usage, "  subscriptions:") {
		t.Fatalf("expected subscriptions command to remain visible in root usage, got %q", usage)
	}

	if !strings.Contains(usage, "  screenshots:") || !strings.Contains(usage, "  video-previews:") {
		t.Fatalf("expected screenshots and video-previews commands in root usage, got %q", usage)
	}
	if !strings.Contains(usage, "  system-status:") {
		t.Fatalf("expected system-status command in root usage, got %q", usage)
	}

	if strings.Contains(usage, "  assets:") || strings.Contains(usage, "  shots:") {
		t.Fatalf("expected old assets/shots commands to be removed from root usage, got %q", usage)
	}

	releaseIdx := strings.Index(usage, "  release:")
	reviewIdx := strings.Index(usage, "  review:")
	submitIdx := strings.Index(usage, "  submit:")
	publishIdx := strings.Index(usage, "  publish:")
	if releaseIdx == -1 || reviewIdx == -1 || submitIdx == -1 || publishIdx == -1 {
		t.Fatalf("expected release, review, submit, and publish commands in root usage, got %q", usage)
	}
	if releaseIdx > reviewIdx || releaseIdx > submitIdx {
		t.Fatalf("expected release to lead the review and release group, got %q", usage)
	}
	if strings.Contains(usage, "End-to-end publish workflows for TestFlight and App Store.") {
		t.Fatalf("expected publish root help to stop advertising App Store publishing, got %q", usage)
	}
}

func TestRootCommand_ReleaseHelpMentionsCanonicalPathAndStatus(t *testing.T) {
	root := RootCommand("1.2.3")

	var releaseCmd *ffcli.Command
	for _, subcommand := range root.Subcommands {
		if subcommand.Name == "release" {
			releaseCmd = subcommand
			break
		}
	}
	if releaseCmd == nil {
		t.Fatal("expected release subcommand to be registered")
		return
	}

	usage := releaseCmd.UsageFunc(releaseCmd)
	if !strings.Contains(usage, `asc publish appstore --app "APP_ID" --ipa app.ipa --version "VERSION" --submit --confirm`) {
		t.Fatalf("expected release help to point to the canonical publish appstore path, got %q", usage)
	}
	if !strings.Contains(usage, "canonical App Store shipping command") {
		t.Fatalf("expected release help to describe the canonical publish command, got %q", usage)
	}
	if !strings.Contains(usage, `asc status --app "APP_ID"`) {
		t.Fatalf("expected release help to mention status monitoring, got %q", usage)
	}
	if !strings.Contains(usage, `asc validate --app "APP_ID" --version "VERSION"`) {
		t.Fatalf("expected release help to mention canonical readiness validation, got %q", usage)
	}
	if !strings.Contains(usage, `asc submit status --version-id "VERSION_ID"`) {
		t.Fatalf("expected release help to mention submission status lookup, got %q", usage)
	}
	if !strings.Contains(usage, `asc submit cancel --version-id "VERSION_ID" --confirm`) {
		t.Fatalf("expected release help to mention submission cancellation, got %q", usage)
	}
	if strings.Contains(usage, `asc submit create --app "APP_ID" --version "VERSION" --build "BUILD_ID" --confirm`) {
		t.Fatalf("expected release help to stop promoting deprecated submit create guidance, got %q", usage)
	}
	if strings.Contains(usage, `asc submit preflight --app "APP_ID" --version "VERSION" --build "BUILD_ID"`) {
		t.Fatalf("expected release help to stop advertising deprecated submit preflight syntax, got %q", usage)
	}
}

func TestRootCommand_WorkflowHelpMentionsReleaseAndStatusMonitoring(t *testing.T) {
	root := RootCommand("1.2.3")

	var workflowCmd *ffcli.Command
	for _, subcommand := range root.Subcommands {
		if subcommand.Name == "workflow" {
			workflowCmd = subcommand
			break
		}
	}
	if workflowCmd == nil {
		t.Fatal("expected workflow subcommand to be registered")
		return
	}

	usage := workflowCmd.UsageFunc(workflowCmd)
	if !strings.Contains(usage, `asc publish appstore --app $APP_ID --ipa ./build/MyApp.ipa --version $VERSION --submit --confirm`) {
		t.Fatalf("expected workflow help to show the high-level release step, got %q", usage)
	}
	if !strings.Contains(usage, `asc status --app "APP_ID"`) {
		t.Fatalf("expected workflow help to mention post-release status monitoring, got %q", usage)
	}
}

func TestRun_InvalidOutputReturnsUsageBeforeAuth(t *testing.T) {
	resetReportFlags(t)

	tempDir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "missing.json"))
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STRICT_AUTH", "")

	_, stderr := captureCommandOutput(t, func() {
		code := Run([]string{
			"devices", "register",
			"--name", "My Device",
			"--udid", "UDID",
			"--platform", "IOS",
			"--output", "yaml",
		}, "1.0.0")
		if code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if !strings.Contains(stderr, `(got "yaml")`) {
		t.Fatalf("expected output validation error, got %q", stderr)
	}
	if strings.Contains(stderr, "missing authentication") {
		t.Fatalf("expected output validation before auth resolution, got %q", stderr)
	}
}

func TestRun_InvalidPrettyReturnsUsageBeforeAuth(t *testing.T) {
	resetReportFlags(t)

	tempDir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "missing.json"))
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STRICT_AUTH", "")

	_, stderr := captureCommandOutput(t, func() {
		code := Run([]string{
			"devices", "update",
			"--id", "DEVICE_ID",
			"--status", "ENABLED",
			"--output", "table",
			"--pretty",
		}, "1.0.0")
		if code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if !strings.Contains(stderr, "--pretty is only valid with JSON output") {
		t.Fatalf("expected pretty/output validation error, got %q", stderr)
	}
	if strings.Contains(stderr, "missing authentication") {
		t.Fatalf("expected output validation before auth resolution, got %q", stderr)
	}
}

func TestRun_InvalidParentOutputReturnsUsageBeforeLeafExec(t *testing.T) {
	resetReportFlags(t)

	tempDir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "missing.json"))
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STRICT_AUTH", "")

	_, stderr := captureCommandOutput(t, func() {
		code := Run([]string{
			"reviews",
			"--output", "yaml",
			"respond",
			"--review-id", "REVIEW_ID",
			"--response", "Thanks!",
		}, "1.0.0")
		if code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if !strings.Contains(stderr, "--output must be passed after the subcommand name") {
		t.Fatalf("expected output validation error, got %q", stderr)
	}
	if strings.Contains(stderr, "missing authentication") {
		t.Fatalf("expected parent output validation before leaf execution, got %q", stderr)
	}
}

func TestRun_InvalidParentPrettyReturnsUsageBeforeLeafExec(t *testing.T) {
	resetReportFlags(t)

	tempDir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "missing.json"))
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STRICT_AUTH", "")

	_, stderr := captureCommandOutput(t, func() {
		code := Run([]string{
			"reviews",
			"--output", "table",
			"--pretty",
			"respond",
			"--review-id", "REVIEW_ID",
			"--response", "Thanks!",
		}, "1.0.0")
		if code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if !strings.Contains(stderr, "--output, --pretty must be passed after the subcommand name") {
		t.Fatalf("expected pretty/output validation error, got %q", stderr)
	}
	if strings.Contains(stderr, "missing authentication") {
		t.Fatalf("expected parent pretty validation before leaf execution, got %q", stderr)
	}
}

func TestRun_AuthTokenRequiresConfirm(t *testing.T) {
	resetReportFlags(t)

	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeRunTestECDSAPEM(t, keyPath)

	cfg := &config.Config{
		DefaultKeyName: "default",
		Keys: []config.Credential{
			{
				Name:           "default",
				KeyID:          "KEY123",
				IssuerID:       "ISS456",
				PrivateKeyPath: keyPath,
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	resetSelectedProfile(t)

	_, stderr := captureCommandOutput(t, func() {
		code := Run([]string{"auth", "token"}, "1.0.0")
		if code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if !strings.Contains(stderr, "--confirm is required") {
		t.Fatalf("expected confirm required error, got %q", stderr)
	}
}

func TestRun_AuthTokenEnvOnlyCredentials(t *testing.T) {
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
	resetSelectedProfile(t)

	stdout, stderr := captureCommandOutput(t, func() {
		code := Run([]string{"auth", "token", "--confirm", "--output", "json"}, "1.0.0")
		if code != ExitSuccess {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitSuccess)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload struct {
		Token   string `json:"token"`
		KeyID   string `json:"keyId"`
		Profile string `json:"profile"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("json.Unmarshal() error: %v; stdout=%q", err, stdout)
	}
	if payload.KeyID != "ENVKEY" {
		t.Fatalf("expected keyId ENVKEY, got %q", payload.KeyID)
	}
	if payload.Profile != "" {
		t.Fatalf("expected empty profile for env credentials, got %q", payload.Profile)
	}
	if parts := strings.Split(payload.Token, "."); len(parts) != 3 {
		t.Fatalf("expected JWT token, got %q", payload.Token)
	}
}

func TestRun_AuthTokenHonorsRootProfileFlag(t *testing.T) {
	resetReportFlags(t)

	configPath := writeAuthTokenProfilesConfig(t)
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	resetSelectedProfile(t)

	stdout, stderr := captureCommandOutput(t, func() {
		code := Run([]string{"--profile", "second", "auth", "token", "--confirm", "--output", "json"}, "1.0.0")
		if code != ExitSuccess {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitSuccess)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload struct {
		KeyID   string `json:"keyId"`
		Profile string `json:"profile"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("json.Unmarshal() error: %v; stdout=%q", err, stdout)
	}
	if payload.KeyID != "KEY_B" || payload.Profile != "second" {
		t.Fatalf("expected second profile payload, got %+v", payload)
	}
}

func TestRun_AuthTokenHonorsASCProfileEnv(t *testing.T) {
	resetReportFlags(t)

	configPath := writeAuthTokenProfilesConfig(t)
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "second")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	resetSelectedProfile(t)

	stdout, stderr := captureCommandOutput(t, func() {
		code := Run([]string{"auth", "token", "--confirm", "--output", "json"}, "1.0.0")
		if code != ExitSuccess {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitSuccess)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload struct {
		KeyID   string `json:"keyId"`
		Profile string `json:"profile"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("json.Unmarshal() error: %v; stdout=%q", err, stdout)
	}
	if payload.KeyID != "KEY_B" || payload.Profile != "second" {
		t.Fatalf("expected second profile payload, got %+v", payload)
	}
}

func TestRun_AuthTokenAmbiguousProfilesReturnAuthExit(t *testing.T) {
	resetReportFlags(t)

	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeRunTestECDSAPEM(t, keyPath)

	cfg := &config.Config{
		DefaultKeyName: "",
		Keys: []config.Credential{
			{
				Name:           "first",
				KeyID:          "KEY_A",
				IssuerID:       "ISS_A",
				PrivateKeyPath: keyPath,
			},
			{
				Name:           "second",
				KeyID:          "KEY_B",
				IssuerID:       "ISS_B",
				PrivateKeyPath: keyPath,
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	resetSelectedProfile(t)

	_, stderr := captureCommandOutput(t, func() {
		code := Run([]string{"auth", "token", "--confirm"}, "1.0.0")
		if code != ExitAuth {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitAuth)
		}
	})

	if !strings.Contains(stderr, "missing authentication") {
		t.Fatalf("expected missing authentication error, got %q", stderr)
	}
}

func TestRun_AuthTokenRejectsPermissiveKeyFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file mode permissions are not enforced on Windows")
	}
	resetReportFlags(t)

	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeRunTestECDSAPEM(t, keyPath)
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatalf("Chmod() error: %v", err)
	}

	cfg := &config.Config{
		DefaultKeyName: "default",
		Keys: []config.Credential{
			{
				Name:           "default",
				KeyID:          "KEY123",
				IssuerID:       "ISS456",
				PrivateKeyPath: keyPath,
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	resetSelectedProfile(t)

	_, stderr := captureCommandOutput(t, func() {
		code := Run([]string{"auth", "token", "--confirm"}, "1.0.0")
		if code != ExitError {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
		}
	})

	if !strings.Contains(stderr, "private key file is too permissive") {
		t.Fatalf("expected permissive key file error, got %q", stderr)
	}
}

func TestRun_PermissiveEnvKeyFileHintsChmod(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file mode permissions are not enforced on Windows")
	}
	resetReportFlags(t)

	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeRunTestECDSAPEM(t, keyPath)
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatalf("Chmod() error: %v", err)
	}

	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "KEY123")
	t.Setenv("ASC_ISSUER_ID", "ISS456")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	resetSelectedProfile(t)

	_, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"apps", "list"}, "1.0.0"); code != ExitAuth {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitAuth)
		}
	})
	if !strings.Contains(stderr, "Hint: Other users can read the private key file. Run chmod 600") || strings.Contains(stderr, "create one at") {
		t.Fatalf("text stderr = %q, want the chmod hint instead of the create-a-key hint", stderr)
	}

	_, stderr = captureCommandOutput(t, func() {
		if code := Run([]string{"--error-format", "json", "apps", "list"}, "1.0.0"); code != ExitAuth {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitAuth)
		}
	})
	var envelope struct {
		Error jsonError `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
		t.Fatalf("JSON stderr = %q: %v", stderr, err)
	}
	if envelope.Error.Type != "file_permissions_insecure" || !strings.Contains(envelope.Error.Hint, "chmod 600") || strings.Contains(stderr, keyPath) {
		t.Fatalf("JSON stderr = %q, want a path-free chmod 600 hint", stderr)
	}
}

func TestWriteJUnitReport(t *testing.T) {
	resetReportFlags(t)

	reportPath := filepath.Join(t.TempDir(), "junit.xml")
	shared.SetReportFile(reportPath)
	t.Cleanup(func() {
		shared.SetReportFile("")
	})

	runErr := errors.New("boom")
	if err := writeJUnitReport("asc builds list", runErr, 2*time.Second); err != nil {
		t.Fatalf("writeJUnitReport() error: %v", err)
	}

	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}

	var suite struct {
		XMLName   xml.Name `xml:"testsuite"`
		Failures  int      `xml:"failures,attr"`
		TestCases []struct {
			Name    string `xml:"name,attr"`
			Failure *struct {
				Type string `xml:"type,attr"`
			} `xml:"failure"`
		} `xml:"testcase"`
	}
	if err := xml.Unmarshal(data, &suite); err != nil {
		t.Fatalf("xml.Unmarshal() error: %v", err)
	}
	if suite.Failures != 1 {
		t.Fatalf("failures = %d, want 1", suite.Failures)
	}
	if len(suite.TestCases) != 1 || suite.TestCases[0].Name != "asc builds list" {
		t.Fatalf("unexpected testcase payload: %+v", suite.TestCases)
	}
	if suite.TestCases[0].Failure == nil || suite.TestCases[0].Failure.Type != "ERROR" {
		t.Fatalf("expected failure type ERROR, got %+v", suite.TestCases[0].Failure)
	}
}

func TestWriteJUnitReportPreservesMissingRequiredParameter(t *testing.T) {
	resetReportFlags(t)

	reportPath := filepath.Join(t.TempDir(), "junit.xml")
	shared.SetReportFile(reportPath)
	t.Cleanup(func() {
		shared.SetReportFile("")
	})

	if err := writeJUnitReport("asc reviews list", shared.MissingRequiredUsageError("--app"), time.Second); err != nil {
		t.Fatalf("writeJUnitReport() error: %v", err)
	}

	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}

	var suite struct {
		TestCases []struct {
			Failure *struct {
				Message string `xml:"message,attr"`
			} `xml:"failure"`
		} `xml:"testcase"`
	}
	if err := xml.Unmarshal(data, &suite); err != nil {
		t.Fatalf("xml.Unmarshal() error: %v", err)
	}
	if len(suite.TestCases) != 1 || suite.TestCases[0].Failure == nil {
		t.Fatalf("unexpected testcase payload: %+v", suite.TestCases)
	}
	if got := suite.TestCases[0].Failure.Message; got != "--app" {
		t.Fatalf("failure message = %q, want %q", got, "--app")
	}
}

func TestRunXcodeTestWritesStructuredJUnitReport(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("local Xcode commands are macOS-only")
	}
	resetReportFlags(t)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	developerDir := filepath.Join(t.TempDir(), "Xcode.app", "Contents", "Developer")
	binDir := filepath.Join(developerDir, "usr", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() fake developer directory error: %v", err)
	}
	xcodebuildPath := filepath.Join(binDir, "xcodebuild")
	xcodebuildScript := `#!/bin/sh
if [ "$1" = "-version" ]; then
  printf 'Xcode 26.0\nBuild version 26A1\n'
  exit 0
fi
result=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "-resultBundlePath" ] && [ "$#" -gt 1 ]; then
    result="$2"
    shift 2
  else
    shift
  fi
done
if [ -n "$result" ]; then
  mkdir -p "$result"
fi
printf 'structured xcode test diagnostic\n' >&2
exit 0
`
	if err := os.WriteFile(xcodebuildPath, []byte(xcodebuildScript), 0o755); err != nil {
		t.Fatalf("WriteFile() xcodebuild error: %v", err)
	}
	fakeXcrun := filepath.Join(t.TempDir(), "xcrun")
	xcrunScript := `#!/bin/sh
if [ "$1" = "--find" ] && [ "$2" = "xcodebuild" ]; then
  printf '%s\n' "$DEVELOPER_DIR/usr/bin/xcodebuild"
  exit 0
fi
if [ "$4" = "summary" ]; then
  printf '%s\n' '{"totalTestCount":1,"passedTests":1,"failedTests":0,"skippedTests":0,"testFailures":[]}'
else
  printf '%s\n' '{"testNodes":[{"nodeType":"Test Plan","children":[{"nodeType":"Unit test bundle","children":[{"nodeType":"Test Suite","children":[{"nodeType":"Test Case","nodeIdentifier":"DemoTests/Smoke/testPass","name":"testPass","result":"Passed","duration":"0.25"}]}]}]}]}'
fi
`
	if err := os.WriteFile(fakeXcrun, []byte(xcrunScript), 0o700); err != nil {
		t.Fatalf("WriteFile() fake trusted xcrun error: %v", err)
	}
	t.Cleanup(localxcode.OverrideTrustedXcrunPathForTesting(fakeXcrun))
	t.Setenv("DEVELOPER_DIR", developerDir)
	projectPath := filepath.Join(t.TempDir(), "Demo.xcodeproj")
	if err := os.Mkdir(projectPath, 0o755); err != nil {
		t.Fatalf("Mkdir() project error: %v", err)
	}
	resultPath := filepath.Join(t.TempDir(), "Demo-tests.xcresult")
	reportPath := filepath.Join(t.TempDir(), "test-results.xml")
	originalEmitTelemetry := emitTelemetry
	emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, _ telemetry.EventContext) {}
	t.Cleanup(func() {
		emitTelemetry = originalEmitTelemetry
	})

	stdout, stderr := captureCommandOutput(t, func() {
		code := Run([]string{
			"--report", "junit", "--report-file", reportPath,
			"xcode", "test", "--project", projectPath, "--scheme", "Demo",
			"--destination", "generic/platform=iOS", "--result-bundle-path", resultPath,
			"--output", "json",
		}, "4.12.0")
		if code != ExitSuccess {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitSuccess)
		}
	})
	if !strings.Contains(stdout, `"tests"`) || !strings.Contains(stdout, `"testPass"`) {
		t.Fatalf("stdout = %q, want structured test result", stdout)
	}
	if !strings.Contains(stderr, "structured xcode test diagnostic") {
		t.Fatalf("stderr = %q, want streamed Xcode diagnostic", stderr)
	}
	reportData, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("ReadFile() report error: %v", err)
	}
	var suite struct {
		TestCases []struct {
			Name string `xml:"name,attr"`
		} `xml:"testcase"`
	}
	if err := xml.Unmarshal(reportData, &suite); err != nil {
		t.Fatalf("xml.Unmarshal() report error: %v", err)
	}
	if len(suite.TestCases) != 1 || suite.TestCases[0].Name != "testPass" {
		t.Fatalf("JUnit report = %s, want one structured test case", reportData)
	}
}

func resetReportFlags(t *testing.T) {
	t.Helper()
	shared.SetReportFormat("")
	shared.SetReportFile("")
}

func resetSelectedProfile(t *testing.T) {
	t.Helper()
	previousProfile := shared.SelectedProfile()
	shared.SetSelectedProfile("")
	t.Cleanup(func() {
		shared.SetSelectedProfile(previousProfile)
	})
}

func writeAuthTokenProfilesConfig(t *testing.T) string {
	t.Helper()

	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeRunTestECDSAPEM(t, keyPath)

	cfg := &config.Config{
		DefaultKeyName: "first",
		Keys: []config.Credential{
			{
				Name:           "first",
				KeyID:          "KEY_A",
				IssuerID:       "ISS_A",
				PrivateKeyPath: keyPath,
			},
			{
				Name:           "second",
				KeyID:          "KEY_B",
				IssuerID:       "ISS_B",
				PrivateKeyPath: keyPath,
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}
	return configPath
}

func writeRunTestECDSAPEM(t *testing.T, path string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey() error: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("x509.MarshalPKCS8PrivateKey() error: %v", err)
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
}

func captureCommandOutput(t *testing.T, fn func()) (string, string) {
	t.Helper()

	oldStdout := os.Stdout
	oldStderr := os.Stderr

	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() stdout error: %v", err)
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() stderr error: %v", err)
	}

	os.Stdout = stdoutW
	os.Stderr = stderrW

	outC := make(chan string)
	errC := make(chan string)

	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, stdoutR)
		_ = stdoutR.Close()
		outC <- buf.String()
	}()

	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, stderrR)
		_ = stderrR.Close()
		errC <- buf.String()
	}()

	defer func() {
		os.Stdout = oldStdout
		os.Stderr = oldStderr
		_ = stdoutW.Close()
		_ = stderrW.Close()
	}()

	fn()

	_ = stdoutW.Close()
	_ = stderrW.Close()

	return <-outC, <-errC
}

func runHelpSubprocess(t *testing.T, tempDir string, args ...string) (string, string, int) {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable() error: %v", err)
	}

	cmdArgs := []string{"-test.run=TestRunHelpHelperProcess", "--"}
	cmdArgs = append(cmdArgs, args...)
	cmd := exec.Command(exe, cmdArgs...)
	cmd.Env = mergeEnvOverrides(os.Environ(), map[string]string{
		"GO_WANT_HELP_PROCESS": "1",
		"ASC_BYPASS_KEYCHAIN":  "",
		"ASC_CONFIG_PATH":      filepath.Join(tempDir, "missing.json"),
		"ASC_PROFILE":          "",
		"ASC_KEY_ID":           "",
		"ASC_ISSUER_ID":        "",
		"ASC_PRIVATE_KEY_PATH": "",
		"ASC_PRIVATE_KEY":      "",
		"ASC_PRIVATE_KEY_B64":  "",
		"ASC_STRICT_AUTH":      "",
	})

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err = cmd.Run()
	if err == nil {
		return stdout.String(), stderr.String(), 0
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("help subprocess error: %v", err)
	}
	return stdout.String(), stderr.String(), exitErr.ExitCode()
}

func mergeEnvOverrides(base []string, overrides map[string]string) []string {
	filtered := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		parts := strings.SplitN(entry, "=", 2)
		key := parts[0]
		if _, ok := overrides[key]; ok {
			continue
		}
		filtered = append(filtered, entry)
	}

	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		filtered = append(filtered, key+"="+overrides[key])
	}
	return filtered
}

func TestRunHelpHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELP_PROCESS") != "1" {
		return
	}

	sep := -1
	for i, arg := range os.Args {
		if arg == "--" {
			sep = i
			break
		}
	}
	if sep == -1 || sep+1 >= len(os.Args) {
		os.Exit(2)
	}

	code := Run(os.Args[sep+1:], "1.0.0")
	os.Exit(code)
}
