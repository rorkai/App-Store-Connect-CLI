package cmd

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunListValidationErrorsAreUsageAndSkipASCClient(t *testing.T) {
	tests := []struct {
		name               string
		args               []string
		wantError          string
		wantParameter      string
		wantDiagnosticCode string
		wantJSONType       string
		wantJSONHint       []string
		wantJSONSubstr     []string
	}{
		{
			name:               "screenshots localization selector conflict",
			args:               []string{"screenshots", "list", "--version-localization", "loc-demo", "--app", "123456789"},
			wantError:          "--version-localization cannot be combined with --app, --version, --version-id, --platform, or --locale",
			wantParameter:      "--app",
			wantDiagnosticCode: string(shared.DiagnosticConflictingInput),
			wantJSONHint:       []string{"--version-localization", "--version-id", "--app", "--version", "--locale"},
		},
		{
			name:               "screenshot replacement with a redundant version",
			args:               []string{"screenshots", "upload", "--version-localization", "loc-demo", "--app", "123456789", "--version", "1.2", "--replace"},
			wantError:          "keep --app and omit --version",
			wantParameter:      "--version",
			wantDiagnosticCode: string(shared.DiagnosticConflictingInput),
			wantJSONType:       "conflicting_input",
		},
		{
			name:               "screenshots version selector conflict",
			args:               []string{"screenshots", "list", "--version", "1.2.3", "--version-id", "version-demo"},
			wantError:          "--version and --version-id are mutually exclusive",
			wantParameter:      "--version-id",
			wantDiagnosticCode: string(shared.DiagnosticConflictingInput),
			wantJSONHint:       []string{"--app", "--version", "--version-id"},
		},
		{
			name:          "subscription prices price point ID as subscription",
			args:          []string{"subscriptions", "pricing", "prices", "list", "--id", "eyJzIjoiNjc0NSIsInQiOiJVU0EiLCJwIjoiMTAwMDEifQ"},
			wantError:     "asc subscriptions pricing prices list --subscription-id SUB_ID --price-point-id PRICE_POINT_ID",
			wantParameter: "--subscription-id",
			wantJSONHint:  []string{"--subscription-id", "--price-point-id"},
		},
		{
			name:          "categories invalid limit",
			args:          []string{"categories", "list", "--limit", "0"},
			wantError:     "categories list: --limit must be between 1 and 200",
			wantParameter: "--limit",
		},
		{
			name:          "devices invalid status",
			args:          []string{"devices", "list", "--status", "MAYBE"},
			wantError:     "devices list: --status must be one of: ENABLED, DISABLED",
			wantParameter: "--status",
		},
		{
			name:          "app tags invalid visibility",
			args:          []string{"app-tags", "list", "--app", "123", "--visible-in-app-store", "maybe"},
			wantError:     "app-tags list: --visible-in-app-store must be true or false",
			wantParameter: "--visible-in-app-store",
		},
		{
			name:               "app tags territory fields without include",
			args:               []string{"app-tags", "list", "--app", "123456789", "--territory-fields", "currency"},
			wantError:          "--territory-fields requires --include territories",
			wantParameter:      "--territory-fields",
			wantDiagnosticCode: string(shared.DiagnosticConflictingInput),
		},
		{
			name:               "app tags territory limit without include",
			args:               []string{"app-tags", "list", "--app", "123456789", "--territory-limit", "5"},
			wantError:          "--territory-limit requires --include territories",
			wantParameter:      "--territory-limit",
			wantDiagnosticCode: string(shared.DiagnosticConflictingInput),
		},
		{
			name:               "apps invalid limit",
			args:               []string{"apps", "list", "--limit", "201"},
			wantError:          "apps list: --limit must be between 1 and 200",
			wantParameter:      "--limit",
			wantDiagnosticCode: string(shared.DiagnosticInvalidInput),
		},
		{
			name:               "builds invalid limit",
			args:               []string{"builds", "list", "--limit", "201"},
			wantError:          "builds list: --limit must be between 1 and 200",
			wantParameter:      "--limit",
			wantDiagnosticCode: string(shared.DiagnosticInvalidInput),
		},
		{
			name:               "apps next conflict",
			args:               []string{"apps", "list", "--next", "https://api.appstoreconnect.apple.com/v1/apps?cursor=next", "--limit", "50"},
			wantError:          "--next cannot be combined with --limit",
			wantParameter:      "--limit",
			wantDiagnosticCode: string(shared.DiagnosticConflictingInput),
		},
		{
			name:               "builds invalid beta app review submission fields",
			args:               []string{"builds", "list", "--app", "123456789", "--include", "betaAppReviewSubmission", "--beta-app-review-submission-fields", "private-field"},
			wantError:          "--beta-app-review-submission-fields must be one of",
			wantParameter:      "--beta-app-review-submission-fields",
			wantDiagnosticCode: string(shared.DiagnosticInvalidInput),
			wantJSONType:       "invalid_input",
			wantJSONHint:       []string{"--beta-app-review-submission-fields"},
			wantJSONSubstr:     []string{"betaReviewState", "submittedDate", "build"},
		},
		{
			name:               "builds beta app review submission fields without include",
			args:               []string{"builds", "list", "--app", "123456789", "--beta-app-review-submission-fields", "betaReviewState"},
			wantError:          "--beta-app-review-submission-fields requires --include betaAppReviewSubmission",
			wantParameter:      "--beta-app-review-submission-fields",
			wantDiagnosticCode: string(shared.DiagnosticConflictingInput),
			wantJSONType:       "conflicting_input",
			wantJSONHint:       []string{"--include", "--beta-app-review-submission-fields"},
			wantJSONSubstr:     []string{"betaAppReviewSubmission"},
		},
		{
			name:               "builds invalid build beta detail fields",
			args:               []string{"builds", "list", "--app", "123456789", "--include", "buildBetaDetail", "--build-beta-detail-fields", "private-field"},
			wantError:          "--build-beta-detail-fields must be one of",
			wantParameter:      "--build-beta-detail-fields",
			wantDiagnosticCode: string(shared.DiagnosticInvalidInput),
			wantJSONType:       "invalid_input",
			wantJSONHint:       []string{"--build-beta-detail-fields"},
			wantJSONSubstr:     []string{"autoNotifyEnabled", "internalBuildState", "externalBuildState"},
		},
		{
			name:               "localizations app-info without type app-info",
			args:               []string{"localizations", "list", "--app", "123456789", "--type", "version", "--app-info", "info-demo"},
			wantError:          "--app-info requires --type app-info",
			wantParameter:      "--app-info",
			wantDiagnosticCode: string(shared.DiagnosticConflictingInput),
			wantJSONType:       "conflicting_input",
			wantJSONHint:       []string{"--type", "--app-info", "--app"},
			wantJSONSubstr:     []string{"app-info"},
		},
		{
			name:               "localizations app-info-fields without type app-info",
			args:               []string{"localizations", "list", "--version", "version-demo", "--app-info-fields", "state"},
			wantError:          "--app-info-fields requires --type app-info",
			wantParameter:      "--app-info-fields",
			wantDiagnosticCode: string(shared.DiagnosticConflictingInput),
			wantJSONType:       "conflicting_input",
			wantJSONHint:       []string{"--type", "--app-info-fields"},
			wantJSONSubstr:     []string{"app-info"},
		},
		{
			name:               "subscription prices resolved with price point fields",
			args:               []string{"subscriptions", "pricing", "prices", "list", "--subscription-id", "sub-demo", "--resolved", "--price-point-fields", "customerPrice"},
			wantError:          "--resolved cannot be combined with --price-point-fields",
			wantParameter:      "--price-point-fields",
			wantDiagnosticCode: string(shared.DiagnosticConflictingInput),
			wantJSONType:       "conflicting_input",
			wantJSONHint:       []string{"--resolved", "--price-point-fields"},
			wantJSONSubstr:     []string{"current price, proceeds, and currency"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)

			clientFactoryCalled := false
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) {
				clientFactoryCalled = true
				return nil, errors.New("ASC client factory must not run during list validation")
			}))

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
			if !strings.Contains(stderr, test.wantError) {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantError)
			}
			if gotExitCode != ExitUsage {
				t.Fatalf("telemetry exit code = %d, want %d", gotExitCode, ExitUsage)
			}
			if gotContext.ErrorKind != telemetry.ErrorKindInvalidValue ||
				gotContext.FailureStage != telemetry.FailureStageValidation ||
				gotContext.OutcomeKind != telemetry.OutcomeUsageError ||
				gotContext.FailureParameter != test.wantParameter ||
				gotContext.DiagnosticCode != test.wantDiagnosticCode {
				t.Fatalf("unexpected telemetry context: %+v", gotContext)
			}
			if len(test.wantJSONHint) > 0 || len(test.wantJSONSubstr) > 0 || test.wantJSONType != "" {
				stdout, stderr = captureCommandOutput(t, func() {
					if code := Run(append([]string{"--error-format", "json"}, test.args...), "1.0.0"); code != ExitUsage {
						t.Fatalf("JSON exit = %d", code)
					}
				})
				var envelope struct {
					Error jsonError `json:"error"`
				}
				if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
					t.Fatalf("decode JSON: %v, stderr=%q", err, stderr)
				}
				wantType := test.wantJSONType
				if wantType == "" {
					wantType = "usage_error"
				}
				if stdout != "" || envelope.Error.Type != wantType || envelope.Error.ExitCode != ExitUsage {
					t.Fatalf("JSON stdout=%q stderr=%q wantType=%q", stdout, stderr, wantType)
				}
				flags := regexp.MustCompile(`--[a-z][a-z0-9-]*`).FindAllString(envelope.Error.Hint, -1)
				for _, want := range test.wantJSONHint {
					if !slices.Contains(flags, want) {
						t.Fatalf("JSON hint %q missing %q", envelope.Error.Hint, want)
					}
				}
				for _, want := range test.wantJSONSubstr {
					if !strings.Contains(envelope.Error.Hint, want) {
						t.Fatalf("JSON hint %q missing %q", envelope.Error.Hint, want)
					}
				}
				for _, value := range []string{"loc-demo", "123456789", "1.2.3", "version-demo", "info-demo", "sub-demo", "private-field"} {
					if strings.Contains(stderr, value) {
						t.Fatalf("JSON leaked selector value: %q", stderr)
					}
				}
			}
			if clientFactoryCalled {
				t.Fatal("ASC client factory ran before list validation")
			}
		})
	}
}
