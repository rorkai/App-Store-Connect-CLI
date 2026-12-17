package cmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunLocalizationsUpdateMissingLocale(t *testing.T) {
	for _, tc := range []struct {
		scope, flags, path, lookup string
	}{
		{"version", "--version version-1 --description Example", "/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "asc localizations list --version VERSION_ID --app APP_ID"},
		{"app-info", "--type app-info --app 123 --app-info info-1 --subtitle Example", "/v1/appInfos/info-1/appInfoLocalizations", "asc localizations list --app APP_ID --type app-info --app-info APP_INFO_ID"},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/appInfos/info-1":
					fmt.Fprint(w, `{"data":{"type":"appInfos","id":"info-1","relationships":{"app":{"data":{"type":"apps","id":"123"}}}}}`)
				case "GET " + tc.path:
					fmt.Fprint(w, `{"data":[],"links":{}}`)
				default:
					t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			useOutcomeTestClient(t, server.URL)
			exit, event := captureOutcomeTelemetry(t)
			stdout, stderr := captureCommandOutput(t, func() {
				Run(strings.Fields("--error-format=json localizations update --locale fr-FR "+tc.flags), "test")
			})
			var envelope struct{ Error jsonError }
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil || stdout != "" || envelope.Error.Type != "resource_not_found" ||
				!strings.Contains(envelope.Error.Hint, tc.lookup) || strings.Contains(stderr, "fr-FR") {
				t.Errorf("stdout=%q stderr=%q", stdout, stderr)
			}
			assertOutcome(t, *exit, *event, ExitNotFound, telemetry.OutcomeExpectedNegative, shared.DiagnosticResourceNotFound, "--locale")
		})
	}
}

func TestRunLocalizationsUsageErrorsNameTheFlag(t *testing.T) {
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
		return nil, errors.New("localizations validation unexpectedly reached the network: " + req.URL.String())
	})

	const (
		missing     = shared.DiagnosticRequiredInputMissing
		invalid     = shared.DiagnosticInvalidInput
		conflicting = shared.DiagnosticConflictingInput
	)
	tests := []struct {
		name          string
		subcommand    string
		args          []string
		wantStderr    string
		wantKind      telemetry.ErrorKind
		wantCode      shared.DiagnosticCode
		wantParameter string
	}{
		{
			name:          "oversized app name by id",
			args:          []string{"--type", "app-info", "--id", "loc-1", "--name", strings.Repeat("界", 31)},
			wantStderr:    "Error: --name is 31 characters; App Store Connect allows at most 30. Remove at least 1 character.",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      invalid,
			wantParameter: "--name",
		},
		{
			name:          "oversized subtitle by locale",
			args:          []string{"--type", "app-info", "--app", "100000001", "--locale", "en-US", "--subtitle", strings.Repeat("s", 31)},
			wantStderr:    "Error: --subtitle is 31 characters; App Store Connect allows at most 30. Remove at least 1 character.",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      invalid,
			wantParameter: "--subtitle",
		},
		{
			name:          "blank localization id cannot fall back to version and locale",
			args:          []string{"--id", " ", "--version", "ver-1", "--locale", "en-US", "--description", "Text"},
			wantStderr:    "Error: --id must not be empty",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      invalid,
			wantParameter: "--id",
		},
		{
			name:          "blank app info cannot select an editable record",
			args:          []string{"--type", "app-info", "--app", "100000001", "--app-info=", "--locale", "en-US", "--name", "Name"},
			wantStderr:    "Error: --app-info must not be empty",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      invalid,
			wantParameter: "--app-info",
		},
		{
			name:          "direct id cannot ignore an empty locale",
			args:          []string{"--id", "loc-1", "--locale=", "--description", "Text"},
			wantStderr:    "Error: --id cannot be combined with --version, --app-info, --locale, or --platform",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      conflicting,
			wantParameter: "--locale",
		},
		{
			name:          "platform with direct id",
			args:          []string{"--id", "loc-1", "--platform", "IOS", "--description", "Text"},
			wantStderr:    "Error: --id cannot be combined",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      "platform_with_localization_id",
			wantParameter: "--platform",
		},
		{
			name:          "conflicting platforms cannot select the last one",
			args:          []string{"--app", "100000001", "--version", "1.2", "--platform", "IOS", "--platform", "MAC_OS", "--locale", "en-US", "--description", "Text"},
			wantStderr:    "Error: --platform has conflicting values",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      "conflicting_platforms",
			wantParameter: "--platform",
		},
		{
			name:          "id with parent selector",
			args:          []string{"--id", "loc-1", "--version", "ver-1", "--description", "Text"},
			wantStderr:    "Error: --id cannot be combined with --version, --app-info, --locale, or --platform",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      conflicting,
			wantParameter: "--version",
		},
		{
			name:          "unknown type",
			args:          []string{"--type", "app", "--id", "loc-1", "--name", "Name"},
			wantStderr:    `--type must be "version" or "app-info"`,
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      invalid,
			wantParameter: "--type",
		},
		{
			name:          "empty platform",
			args:          []string{"--platform", " ", "--version", "1.2.3", "--app", "app-1", "--locale", "en-US", "--description", "Text"},
			wantStderr:    "Error: --platform must not be empty",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      invalid,
			wantParameter: "--platform",
		},
		{
			name:          "platform with app-info type",
			args:          []string{"--type", "app-info", "--platform", "IOS", "--app", "app-1", "--locale", "en-US", "--name", "Name"},
			wantStderr:    "Error: --platform requires --type version",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      "platform_with_app_info",
			wantParameter: "--platform",
		},
		{
			name:          "version with app-info type",
			args:          []string{"--type", "app-info", "--version", "ver-1", "--app", "app-1", "--locale", "en-US", "--name", "Name"},
			wantStderr:    "Error: --version requires --type version",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      conflicting,
			wantParameter: "--version",
		},
		{
			name:          "app-info with version type",
			args:          []string{"--app-info", "info-1", "--version", "ver-1", "--locale", "en-US", "--description", "Text"},
			wantStderr:    "Error: --app-info requires --type app-info",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      conflicting,
			wantParameter: "--app-info",
		},
		{
			name:          "clear flag for the other type",
			args:          []string{"--type", "app-info", "--id", "loc-1", "--clear-promotional-text", "--confirm"},
			wantStderr:    "--clear-promotional-text requires --type version",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      conflicting,
			wantParameter: "--clear-promotional-text",
		},
		{
			name:          "clear and set the same field",
			args:          []string{"--type", "app-info", "--id", "loc-1", "--subtitle", "Sub", "--clear-subtitle", "--confirm"},
			wantStderr:    "--subtitle and --clear-subtitle are mutually exclusive",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      conflicting,
			wantParameter: "--clear-subtitle",
		},
		{
			name:          "clear without confirm",
			args:          []string{"--id", "loc-1", "--clear-promotional-text"},
			wantStderr:    "Error: --confirm is required to clear localization fields",
			wantKind:      telemetry.ErrorKindMissingRequired,
			wantCode:      missing,
			wantParameter: "--confirm",
		},
		{
			name:          "unsupported locale",
			args:          []string{"--version", "ver-1", "--locale", "ar", "--description", "Text"},
			wantStderr:    `unsupported locale "ar"; did you mean: ar-SA`,
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      invalid,
			wantParameter: "--locale",
		},
		{
			name:          "keywords over limit",
			args:          []string{"--id", "loc-1", "--keywords", strings.Repeat("k", 101)},
			wantStderr:    "Error: --keywords: keywords are 101 characters; App Store Connect allows at most 100. Remove at least 1 character.",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      invalid,
			wantParameter: "--keywords",
		},
		{
			name:          "whats new over limit",
			args:          []string{"--id", "loc-1", "--whats-new", strings.Repeat("w", 4001)},
			wantStderr:    "Error: --whats-new: whatsNew is 4001 characters; App Store Connect allows at most 4000. Remove at least 1 character.",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      invalid,
			wantParameter: "--whats-new",
		},
		{
			name:          "relative support URL",
			args:          []string{"--id", "loc-1", "--support-url", "relative/support"},
			wantStderr:    "Error: --support-url: supportUrl must be a valid URI",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      invalid,
			wantParameter: "--support-url",
		},
		{
			name:          "version string without app",
			args:          []string{"--version", "1.2.3", "--locale", "en-US", "--description", "Text"},
			wantStderr:    "Error: --app is required (or set ASC_APP_ID) when --version is a version string",
			wantKind:      telemetry.ErrorKindMissingRequired,
			wantCode:      missing,
			wantParameter: "--app",
		},
		{
			name:          "list with platform and version ID",
			subcommand:    "list",
			args:          []string{"--version", "ver-1", "--platform", "IOS"},
			wantStderr:    "Error: --platform only applies when --version is omitted or is a version string with --app",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      "platform_with_version_id",
			wantParameter: "--platform",
		},
		{
			name:          "platform with version ID",
			args:          []string{"--version", "ver-1", "--platform", "IOS", "--locale", "en-US", "--description", "Text"},
			wantStderr:    "Error: --platform requires a version string with --app",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      "platform_with_version_id",
			wantParameter: "--platform",
		},
		{
			name:          "unknown platform",
			args:          []string{"--version", "1.2.3", "--app", "app-1", "--platform", "ANDROID", "--locale", "en-US", "--description", "Text"},
			wantStderr:    "Error: --platform must be one of:",
			wantKind:      telemetry.ErrorKindInvalidValue,
			wantCode:      invalid,
			wantParameter: "--platform",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })

			var gotCommand string
			var gotContext telemetry.EventContext
			emitTelemetry = func(command string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotCommand = command
				gotContext = eventContext
			}

			args := append([]string{"localizations", cmp.Or(test.subcommand, "update")}, test.args...)
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(args, "1.2.3"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, test.wantStderr)
			}
			event, ok := telemetry.BuildEventWithContext(gotCommand, "1.2.3", 0, ExitUsage, gotContext)
			if !ok || event.DiagnosticCode == nil {
				t.Fatal("missing diagnostic in event")
			}
			if *event.DiagnosticCode != string(test.wantCode) {
				t.Fatalf("wire diagnostic = %q, want %q", *event.DiagnosticCode, test.wantCode)
			}
			if gotContext.OutcomeKind != telemetry.OutcomeUsageError ||
				gotContext.ErrorKind != test.wantKind ||
				gotContext.FailureParameter != test.wantParameter ||
				gotContext.DiagnosticCode != string(test.wantCode) {
				t.Fatalf("telemetry = kind %q parameter %q code %q, want kind %q parameter %q code %q",
					gotContext.ErrorKind, gotContext.FailureParameter, gotContext.DiagnosticCode,
					test.wantKind, test.wantParameter, test.wantCode)
			}
		})
	}
}

func TestRunLocalizationsUpdateMissingTypeProvidesTextAndJSONHints(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("DO_NOT_TRACK", "1")
	tests := []struct {
		name     string
		args     []string
		wantFlag string
	}{
		{
			name:     "app-info field without --type app-info",
			args:     []string{"localizations", "update", "--id", "loc-1", "--name", "Updated"},
			wantFlag: "--type app-info",
		},
		{
			name:     "version field with --type app-info",
			args:     []string{"localizations", "update", "--type", "app-info", "--id", "loc-1", "--description", "Updated"},
			wantFlag: "--type version",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "1.2.3"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})
			if stdout != "" || !strings.Contains(stderr, "Hint:") || !strings.Contains(stderr, test.wantFlag) {
				t.Fatalf("text stderr = %q, want Hint containing %q", stderr, test.wantFlag)
			}

			jsonArgs := append([]string{"--error-format", "json"}, test.args...)
			_, jsonStderr := captureCommandOutput(t, func() {
				if code := Run(jsonArgs, "1.2.3"); code != ExitUsage {
					t.Fatalf("Run(json) exit code = %d, want %d", code, ExitUsage)
				}
			})
			if !strings.Contains(jsonStderr, test.wantFlag) {
				t.Fatalf("json stderr = %q, want hint containing %q", jsonStderr, test.wantFlag)
			}
		})
	}
}
