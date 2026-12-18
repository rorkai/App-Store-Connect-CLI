package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleads"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/itunes"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

func TestRuntimeFailureContextClassifiesItunesHTTPStatus(t *testing.T) {
	tests := []struct {
		name        string
		statusCode  int
		wantKind    telemetry.ErrorKind
		wantOutcome telemetry.OutcomeKind
	}{
		{
			name:        "public unauthorized response",
			statusCode:  http.StatusUnauthorized,
			wantKind:    telemetry.ErrorKindOther,
			wantOutcome: telemetry.OutcomeAPIClientError,
		},
		{
			name:        "public forbidden response",
			statusCode:  http.StatusForbidden,
			wantKind:    telemetry.ErrorKindOther,
			wantOutcome: telemetry.OutcomeAPIClientError,
		},
		{
			name:        "client error",
			statusCode:  http.StatusTooManyRequests,
			wantKind:    telemetry.ErrorKindOther,
			wantOutcome: telemetry.OutcomeAPIClientError,
		},
		{
			name:        "server error",
			statusCode:  http.StatusServiceUnavailable,
			wantKind:    telemetry.ErrorKindAPI5xx,
			wantOutcome: telemetry.OutcomeAPIServerError,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.statusCode)
			}))
			defer server.Close()

			client := &itunes.Client{BaseURL: server.URL, HTTPClient: server.Client()}
			_, err := client.SearchApps(context.Background(), "focus", "us", 20)
			if err == nil {
				t.Fatal("expected non-success response error")
			}

			got := runtimeFailureContext(
				invocationAnalysis{shape: telemetry.InvocationShapeLeaf},
				err,
				ExitError,
			)
			if got.ErrorKind != test.wantKind || got.FailureStage != telemetry.FailureStageRequest ||
				got.OutcomeKind != test.wantOutcome || got.HTTPStatus != test.statusCode || !got.PublicStorefront {
				t.Fatalf(
					"runtimeFailureContext() = %+v, want kind=%q stage=%q outcome=%q status=%d public storefront",
					got,
					test.wantKind,
					telemetry.FailureStageRequest,
					test.wantOutcome,
					test.statusCode,
				)
			}
		})
	}
}

func TestRuntimeFailureContextClassifiesLowCardinalityFailures(t *testing.T) {
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeLeaf}
	tests := []struct {
		name        string
		err         error
		exitCode    int
		wantKind    telemetry.ErrorKind
		wantStage   telemetry.FailureStage
		wantOutcome telemetry.OutcomeKind
		wantStatus  int
	}{
		{
			name:        "missing auth is local validation",
			err:         shared.ErrMissingAuth,
			exitCode:    ExitAuth,
			wantKind:    telemetry.ErrorKindOther,
			wantStage:   telemetry.FailureStageValidation,
			wantOutcome: telemetry.OutcomeAuthError,
		},
		{
			name:        "missing Apple web session is a missing-input usage failure",
			err:         fmt.Errorf("web review show failed: %w", &shared.MissingWebSessionError{Message: "no Apple web session is cached"}),
			exitCode:    ExitUsage,
			wantKind:    telemetry.ErrorKindMissingRequired,
			wantStage:   telemetry.FailureStageValidation,
			wantOutcome: telemetry.OutcomeUsageError,
		},
		{
			name:        "invalid Apple Account credentials",
			err:         fmt.Errorf("SRP login failed: %w", webcore.ErrInvalidAppleAccountCredentials),
			exitCode:    ExitError,
			wantKind:    telemetry.ErrorKindOther,
			wantStage:   telemetry.FailureStageExecution,
			wantOutcome: telemetry.OutcomeAuthError,
		},
		{
			name:        "reported validation failure",
			err:         shared.NewValidationReportedError(errors.New("found blocking issues")),
			exitCode:    ExitError,
			wantKind:    telemetry.ErrorKindOther,
			wantStage:   telemetry.FailureStageValidation,
			wantOutcome: telemetry.OutcomeExpectedNegative,
		},
		{
			name:        "reported missing usage failure",
			err:         shared.NewReportedUsageError(shared.UsageErrorMissingRequired, "--territory is required"),
			exitCode:    ExitUsage,
			wantKind:    telemetry.ErrorKindMissingRequired,
			wantStage:   telemetry.FailureStageValidation,
			wantOutcome: telemetry.OutcomeUsageError,
		},
		{
			name:        "reported invalid usage failure",
			err:         shared.NewReportedUsageError(shared.UsageErrorInvalidValue, "invalid value for --territory"),
			exitCode:    ExitUsage,
			wantKind:    telemetry.ErrorKindInvalidValue,
			wantStage:   telemetry.FailureStageValidation,
			wantOutcome: telemetry.OutcomeUsageError,
		},
		{
			name:        "API conflict",
			err:         errors.New("conflict"),
			exitCode:    ExitConflict,
			wantKind:    telemetry.ErrorKindAPIConflict,
			wantStage:   telemetry.FailureStageRequest,
			wantOutcome: telemetry.OutcomeConflict,
		},
		{
			name:        "API server failure",
			err:         errors.New("server failure"),
			exitCode:    ExitHTTPInternalServer,
			wantKind:    telemetry.ErrorKindAPI5xx,
			wantStage:   telemetry.FailureStageRequest,
			wantOutcome: telemetry.OutcomeTransportError,
		},
		{
			name:        "API server failure at upper exit code boundary",
			err:         errors.New("server failure"),
			exitCode:    HTTPStatusToExitCode(599),
			wantKind:    telemetry.ErrorKindAPI5xx,
			wantStage:   telemetry.FailureStageRequest,
			wantOutcome: telemetry.OutcomeTransportError,
		},
		{
			name:        "exact API permission failure",
			err:         &asc.APIError{StatusCode: 403},
			exitCode:    ExitHTTPForbidden,
			wantKind:    telemetry.ErrorKindOther,
			wantStage:   telemetry.FailureStageRequest,
			wantOutcome: telemetry.OutcomeAuthError,
			wantStatus:  403,
		},
		{
			name:        "exact API server failure",
			err:         &asc.APIError{StatusCode: 503},
			exitCode:    ExitHTTPServiceUnavailable,
			wantKind:    telemetry.ErrorKindAPI5xx,
			wantStage:   telemetry.FailureStageRequest,
			wantOutcome: telemetry.OutcomeAPIServerError,
			wantStatus:  503,
		},
		{
			name:        "local lookup finds no such resource",
			err:         shared.WithDiagnostic(errors.New("no matching item"), shared.DiagnosticResourceNotFound, ""),
			exitCode:    ExitError,
			wantKind:    telemetry.ErrorKindOther,
			wantStage:   telemetry.FailureStageExecution,
			wantOutcome: telemetry.OutcomeNotFound,
		},
		{
			name:        "local check finds the resource already exists",
			err:         shared.WithDiagnostic(errors.New("item already exists"), shared.DiagnosticResourceConflict, ""),
			exitCode:    ExitError,
			wantKind:    telemetry.ErrorKindOther,
			wantStage:   telemetry.FailureStageExecution,
			wantOutcome: telemetry.OutcomeConflict,
		},
		{
			name:        "dSYM not ready yet",
			err:         shared.WithDiagnostic(errors.New("dSYM is not ready"), shared.DiagnosticDSYMNotReady, "--wait"),
			exitCode:    ExitError,
			wantKind:    telemetry.ErrorKindOther,
			wantStage:   telemetry.FailureStageValidation,
			wantOutcome: telemetry.OutcomeExpectedNegative,
		},
		{
			name:        "credentials rejected without an HTTP status",
			err:         shared.WithDiagnostic(errors.New("credentials rejected"), shared.DiagnosticAuthenticationRejected, ""),
			exitCode:    ExitError,
			wantKind:    telemetry.ErrorKindOther,
			wantStage:   telemetry.FailureStageExecution,
			wantOutcome: telemetry.OutcomeAuthError,
		},
		{
			name:        "unusable caller input",
			err:         shared.WithDiagnostic(errors.New("incomplete environment credentials"), shared.DiagnosticRequiredInputMissing, ""),
			exitCode:    ExitError,
			wantKind:    telemetry.ErrorKindOther,
			wantStage:   telemetry.FailureStageValidation,
			wantOutcome: telemetry.OutcomeExpectedNegative,
		},
		{
			name:        "malformed response stays internal",
			err:         shared.WithDiagnostic(errors.New("response missing data"), shared.DiagnosticRequestFailed, ""),
			exitCode:    ExitError,
			wantKind:    telemetry.ErrorKindOther,
			wantStage:   telemetry.FailureStageExecution,
			wantOutcome: telemetry.OutcomeInternalError,
		},
		{
			name:        "cancelled command",
			err:         context.Canceled,
			exitCode:    ExitError,
			wantKind:    telemetry.ErrorKindOther,
			wantStage:   telemetry.FailureStageExecution,
			wantOutcome: telemetry.OutcomeCancelled,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := runtimeFailureContext(analysis, test.err, test.exitCode)
			if got.ErrorKind != test.wantKind || got.FailureStage != test.wantStage ||
				got.OutcomeKind != test.wantOutcome || got.HTTPStatus != test.wantStatus {
				t.Fatalf(
					"runtimeFailureContext() = %+v, want kind=%q stage=%q outcome=%q status=%d",
					got,
					test.wantKind,
					test.wantStage,
					test.wantOutcome,
					test.wantStatus,
				)
			}
		})
	}
}

func TestEveryDiagnosticCodeHasAnOutcome(t *testing.T) {
	for _, code := range shared.DiagnosticCodes() {
		if _, ok := diagnosticOutcomeKinds[code]; !ok {
			t.Errorf("diagnostic code %q has no entry in diagnosticOutcomeKinds", code)
		}
	}
}

func TestRuntimeFailureContextDoesNotTreatLocalStaplerExitAsAPIStatus(t *testing.T) {
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeLeaf}
	for _, code := range []int{3, 4, 5, 65, 66} {
		t.Run(fmt.Sprintf("exit-%d", code), func(t *testing.T) {
			cause := &localxcode.StaplerCommandError{
				Operation: string(localxcode.StaplerOperationValidate),
				ExitCode:  code,
				Err:       errors.New("local stapler failure"),
			}
			err := shared.NewProcessExitErrorWithCause(code, cause)
			var gotCause *localxcode.StaplerCommandError
			if !errors.As(err, &gotCause) || gotCause != cause {
				t.Fatalf("process exit error = %T %v, want preserved stapler cause", err, err)
			}
			got := runtimeFailureContext(analysis, err, code)
			if got.ErrorKind != telemetry.ErrorKindOther || got.FailureStage != telemetry.FailureStageExecution ||
				got.OutcomeKind != telemetry.OutcomeInternalError || got.HTTPStatus != 0 {
				t.Fatalf("runtimeFailureContext() = %+v, want local execution/internal failure", got)
			}
		})
	}
}

func TestRuntimeFailureContextKeepsInterruptedLocalStaplerExitOutOfAPIBuckets(t *testing.T) {
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeLeaf}
	tests := []struct {
		name        string
		contextErr  error
		wantOutcome telemetry.OutcomeKind
	}{
		{name: "cancellation", contextErr: context.Canceled, wantOutcome: telemetry.OutcomeCancelled},
		{name: "deadline", contextErr: context.DeadlineExceeded, wantOutcome: telemetry.OutcomeTransportError},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// A stapler child can return a concrete status in the same window in
			// which the caller's context is canceled, so the local status and the
			// context error travel together.
			cause := errors.Join(&localxcode.StaplerCommandError{
				Operation: string(localxcode.StaplerOperationStaple),
				ExitCode:  66,
				Err:       errors.New("local stapler failure"),
			}, test.contextErr)
			err := shared.NewProcessExitErrorWithCause(66, cause)
			got := runtimeFailureContext(analysis, err, 66)
			if got.ErrorKind != telemetry.ErrorKindOther || got.FailureStage != telemetry.FailureStageExecution || got.HTTPStatus != 0 {
				t.Fatalf("runtimeFailureContext() = %+v, want local execution failure without API classification", got)
			}
			if got.OutcomeKind != test.wantOutcome {
				t.Fatalf("runtimeFailureContext() outcome = %v, want %v", got.OutcomeKind, test.wantOutcome)
			}
		})
	}
}

func TestValidationFailureContextPrefersStructuredDiagnostic(t *testing.T) {
	err := shared.WithDiagnostic(
		shared.NewReportedUsageError(shared.UsageErrorMissingRequired, "--issuer-id is required"),
		shared.DiagnosticConflictingInput,
		"--key-id",
	)

	got := validationFailureContext(
		invocationAnalysis{shape: telemetry.InvocationShapeLeaf},
		err,
	)

	if got.ErrorKind != telemetry.ErrorKindInvalidValue ||
		got.FailureStage != telemetry.FailureStageValidation ||
		got.FailureParameter != "--key-id" ||
		got.DiagnosticCode != string(shared.DiagnosticConflictingInput) {
		t.Fatalf("validationFailureContext() = %+v", got)
	}
}

func TestValidationFailureContextPreservesUsageKindForUnmappedDiagnostic(t *testing.T) {
	err := shared.WithDiagnostic(
		shared.NewReportedUsageError(shared.UsageErrorInvalidValue, "auth login: invalid private key"),
		shared.DiagnosticFileNotFound,
		"--private-key",
	)

	got := validationFailureContext(
		invocationAnalysis{shape: telemetry.InvocationShapeLeaf},
		err,
	)

	if got.ErrorKind != telemetry.ErrorKindInvalidValue ||
		got.FailureParameter != "--private-key" ||
		got.DiagnosticCode != string(shared.DiagnosticFileNotFound) {
		t.Fatalf("validationFailureContext() = %+v", got)
	}
}

func TestValidationFailureContextRetainsLegacyMessageFallback(t *testing.T) {
	err := shared.NewReportedUsageError(shared.UsageErrorInvalidValue, "invalid value for --territory")

	got := validationFailureContext(
		invocationAnalysis{shape: telemetry.InvocationShapeLeaf},
		err,
	)

	if got.FailureParameter != "--territory" || got.DiagnosticCode != "" {
		t.Fatalf("validationFailureContext() = %+v", got)
	}
}

func TestRuntimeFailureContextCarriesStructuredDiagnostic(t *testing.T) {
	err := shared.WithDiagnostic(
		shared.NewValidationError(errors.New("private key could not be loaded")),
		shared.DiagnosticFileNotFound,
		"--private-key",
	)

	got := runtimeFailureContext(
		invocationAnalysis{shape: telemetry.InvocationShapeLeaf},
		err,
		ExitError,
	)

	if got.FailureStage != telemetry.FailureStageValidation ||
		got.OutcomeKind != telemetry.OutcomeExpectedNegative ||
		got.FailureParameter != "--private-key" ||
		got.DiagnosticCode != string(shared.DiagnosticFileNotFound) {
		t.Fatalf("runtimeFailureContext() = %+v", got)
	}
}

func TestPendingWaitEmitsExpectedNegativeStateNotReady(t *testing.T) {
	err := shared.NewPendingError("builds wait: Build is still pending after 50s")
	eventContext := runtimeFailureContext(
		invocationAnalysis{shape: telemetry.InvocationShapeLeaf},
		err,
		ExitCodeFromError(err),
	)

	event, ok := telemetry.BuildEventWithContext("asc builds wait", "1.0.0", 0, ExitPending, eventContext)
	if !ok {
		t.Fatal("BuildEventWithContext() returned no event")
	}
	if event.OutcomeKind != telemetry.OutcomeExpectedNegative ||
		event.DiagnosticCode == nil || *event.DiagnosticCode != string(shared.DiagnosticStateNotReady) {
		t.Fatalf("event outcome=%q diagnostic=%v, want expected_negative with state_not_ready", event.OutcomeKind, event.DiagnosticCode)
	}
}

func TestReadOnlyRefusalEmitsExpectedNegative(t *testing.T) {
	t.Setenv(readonly.EnvVar, "1")
	readonly.SetFlagEnabled(false)
	t.Cleanup(func() { readonly.SetFlagEnabled(false) })

	err := readonly.Check(context.Background(), http.MethodPatch, "/v1/builds/build-99")
	exitCode := ExitCodeFromError(err)
	if exitCode != ExitReadOnly {
		t.Fatalf("ExitCodeFromError() = %d, want %d", exitCode, ExitReadOnly)
	}
	eventContext := runtimeFailureContext(
		invocationAnalysis{shape: telemetry.InvocationShapeLeaf},
		err,
		exitCode,
	)

	event, ok := telemetry.BuildEventWithContext("asc builds update", "1.0.0", 0, exitCode, eventContext)
	if !ok {
		t.Fatal("BuildEventWithContext() returned no event")
	}
	if event.OutcomeKind != telemetry.OutcomeExpectedNegative {
		t.Fatalf("event.OutcomeKind = %q, want %q", event.OutcomeKind, telemetry.OutcomeExpectedNegative)
	}
	if event.FailureStage == nil || *event.FailureStage != telemetry.FailureStageValidation {
		t.Fatalf("event.FailureStage = %v, want %q", event.FailureStage, telemetry.FailureStageValidation)
	}
}

func TestRuntimeFailureContextKeepsExplainedConflictAsAPIConflict(t *testing.T) {
	// Apple's 409 for a past start date on POST /v1/appPriceSchedules, captured
	// live on 2026-09-26. The pricing command explains it and adds a
	// diagnostic; the event must stay an API conflict with the 409 status.
	body := `{"errors":[{"id":"4e33e336-382f-4c14-b0c6-76e89677419c","status":"409","code":"ENTITY_ERROR.INVALID_START_DATE","title":"There is a problem with the request entity","detail":"Interval can not have a start date in the past","source":{"pointer":"/data/relationships/manualPrices/data/0/attributes/startDate"}}]}`
	err := shared.WithDiagnostic(
		fmt.Errorf("pricing schedule create: --start-date is in the past\n\nApp Store Connect: %w", asc.ParseErrorWithStatus([]byte(body), http.StatusConflict)),
		shared.DiagnosticInvalidInput,
		"--start-date",
	)

	got := runtimeFailureContext(
		invocationAnalysis{shape: telemetry.InvocationShapeLeaf},
		err,
		ExitCodeFromError(err),
	)

	if got.ErrorKind != telemetry.ErrorKindAPIConflict ||
		got.FailureStage != telemetry.FailureStageRequest ||
		got.OutcomeKind != telemetry.OutcomeConflict ||
		got.HTTPStatus != http.StatusConflict ||
		got.FailureParameter != "--start-date" ||
		got.DiagnosticCode != string(shared.DiagnosticInvalidInput) {
		t.Fatalf("runtimeFailureContext() = %+v", got)
	}
}

func TestAnalyzeInvocationPreservesRawTokens(t *testing.T) {
	root := RootCommand("1.0.0")

	got := analyzeInvocation(root, []string{" builds "})

	if got.command != root || got.shape != telemetry.InvocationShapeUnknownChild || got.unknownToken != " builds " {
		t.Fatalf("analyzeInvocation() = %+v, want root unknown child with raw token", got)
	}
}

func TestAnalyzeInvocationStopsFlagParsingAtTerminator(t *testing.T) {
	root := RootCommand("1.0.0")

	t.Run("leaf command stops flag parsing after terminator", func(t *testing.T) {
		got := analyzeInvocation(root, []string{"search", "--limit=abc", "--", "--app"})
		if got.command == nil || got.command.Name != "search" || got.shape != telemetry.InvocationShapeLeaf || got.unknownFlag || got.unknownToken != "" {
			t.Fatalf("analyzeInvocation() = %+v, want search leaf without unknown flag", got)
		}
	})

	t.Run("group command treats unknown token after terminator as unknown child", func(t *testing.T) {
		got := analyzeInvocation(root, []string{"apps", "--", "--unknown"})
		if got.command == nil || got.command.Name != "apps" || got.shape != telemetry.InvocationShapeUnknownChild || got.unknownFlag || got.unknownToken != "--unknown" {
			t.Fatalf("analyzeInvocation() = %+v, want apps unknown child --unknown", got)
		}
	})

	t.Run("group command descends into direct subcommand after terminator", func(t *testing.T) {
		got := analyzeInvocation(root, []string{"apps", "--", "list", "--unknown"})
		if got.command == nil || got.command.Name != "list" || got.shape != telemetry.InvocationShapeLeaf || !got.unknownFlag || got.unknownToken != "--unknown" || got.unknownIndex != 3 {
			t.Fatalf("analyzeInvocation() = %+v, want apps list unknown flag --unknown at index 3", got)
		}
	})

	t.Run("bare terminator on group command keeps bare group shape", func(t *testing.T) {
		got := analyzeInvocation(root, []string{"apps", "--"})
		if got.command == nil || got.command.Name != "apps" || got.shape != telemetry.InvocationShapeBareGroup || got.unknownFlag || got.unknownToken != "" {
			t.Fatalf("analyzeInvocation() = %+v, want apps bare group", got)
		}
	})

	t.Run("Run exits with usage for unknown token after terminator on group", func(t *testing.T) {
		resetReportFlags(t)
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"apps", "--", "--unknown"}, "1.0.0"); code != ExitUsage {
				t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
			}
		})
		if stdout != "" {
			t.Fatalf("stdout = %q, want empty", stdout)
		}
		if !strings.Contains(stderr, "Error: unknown command `asc apps --unknown`") {
			t.Fatalf("stderr = %q, want unknown command error", stderr)
		}
	})

	for _, test := range []struct {
		name      string
		args      []string
		stage     telemetry.FailureStage
		parameter string
	}{
		{"Run emits invalid value telemetry instead of unknown flag after terminator", []string{"search", "--limit=abc", "--", "--app"}, telemetry.FailureStageParse, ""},
		{"Run emits invalid value telemetry for a search flag after the query", []string{"search", "upload", "--limit=abc"}, telemetry.FailureStageValidation, "--limit"},
	} {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			original := emitTelemetry
			t.Cleanup(func() { emitTelemetry = original })
			var calls int
			var gotExit int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				calls++
				gotExit = exitCode
				gotContext = eventContext
			}

			_, _ = captureCommandOutput(t, func() {
				if code := Run(test.args, "1.0.0"); code != ExitUsage {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
				}
			})

			if calls != 1 || gotExit != ExitUsage {
				t.Fatalf("telemetry calls = %d exit = %d, want 1 and %d", calls, gotExit, ExitUsage)
			}
			if gotContext.ErrorKind != telemetry.ErrorKindInvalidValue ||
				gotContext.FailureStage != test.stage ||
				gotContext.OutcomeKind != telemetry.OutcomeUsageError ||
				gotContext.FailureParameter != test.parameter {
				t.Fatalf("telemetry context = %+v, want invalid_value %s usage error with parameter %q", gotContext, test.stage, test.parameter)
			}
		})
	}
}

func TestCommonCommandPathRecoveryDestinationsExist(t *testing.T) {
	root := RootCommand("1.0.0")

	for _, rule := range commonCommandPathRecoveryRules {
		current := root
		for _, part := range rule.destination {
			current = findDirectSubcommand(current, part)
			if current == nil {
				t.Fatalf("recovery destination %q does not resolve to a command", strings.Join(rule.destination, " "))
			}
		}
		if current.Exec == nil {
			t.Fatalf("recovery destination %q is not executable", strings.Join(rule.destination, " "))
		}
	}
}

func TestCommonCommandPathRecoveryRequiresExactUnknownPrefix(t *testing.T) {
	root := RootCommand("1.0.0")
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild}
	tests := [][]string{
		{"builds", "show", "--build-id", "BUILD_ID"},
		{"builds", "get", "--build-id", "BUILD_ID"},
		{"reviewsubmissions", "lists", "--app", "APP_ID"},
		{" reviewsubmissions ", "list", "--app", "APP_ID"},
		{"reviewsubmissions", "get", "--id", "SUBMISSION_ID"},
		{"testflight", "groups", "build", "list", "--build-id", "BUILD_ID"},
	}

	for _, args := range tests {
		if invalid, suggested, _, ok := commonCommandPathRecovery(root, analysis, args); ok {
			t.Fatalf("commonCommandPathRecovery(%q) = (%q, %q, true), want no recovery", args, invalid, suggested)
		}
	}
}

func TestCommonCommandPathRecoveryRejectsUnsupportedSuffix(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	root := RootCommand("1.0.0")
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild}
	tests := [][]string{
		{"reviewsubmissions", "list", "--app", "APP_ID", "--output", "yaml"},
		{"reviewsubmissions", "list", "--app", "APP_ID", "localizations"},
		{"reviewsubmissions", "list", "---app", "APP_ID"},
		{"reviewsubmissions", "list", "--app"},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--paginate=maybe"},
		{"reviewsubmissions", "list", "--limit=abc"},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--limit", ""},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--limit="},
		{"reviewsubmissions", "list", "--limit", "abc"},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--limit", "201"},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--platform", "ANDROID"},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--state", "UNKNOWN"},
		{"reviewsubmissions", "list", "--next", "http://api.appstoreconnect.apple.com/v1/reviewSubmissions"},
		{"reviewsubmissions", "list", "--next", "https://api.appstoreconnect.apple.com/v1/reviewSubmissions", "--app", "APP_ID"},
		{"reviewsubmissions", "list"},
		{"reviewsubmissions", "list", "--unknown", "VALUE"},
		{"testflight", "groups", "builds", "list", "--app", "APP_ID", "--limit", "201"},
		{"testflight", "groups", "builds", "list", "--next", "http://api.appstoreconnect.apple.com/v1/betaGroups"},
		{"testflight", "groups", "builds", "list", "--app", "APP_ID", "--internal", "--external"},
		{"testflight", "groups", "builds", "list", "--build-id", "BUILD_ID", "--limit", "10"},
		{"testflight", "groups", "builds", "list", "--global", "--app", "APP_ID"},
		{"testflight", "groups", "builds", "list"},
		{"testflight", "groups", "builds", "list", "--"},
	}

	for _, args := range tests {
		if invalid, suggested, _, ok := commonCommandPathRecovery(root, analysis, args); ok {
			t.Fatalf("commonCommandPathRecovery(%q) = (%q, %q, true), want no recovery", args, invalid, suggested)
		}
	}
}

func TestCommonCommandPathRecoveryAcceptsCompleteDestinationFlags(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	root := RootCommand("1.0.0")
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild}
	tests := [][]string{
		{"reviewsubmissions", "list", "--app", "APP_ID", "--paginate", "true"},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--paginate", "false"},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--limit=10"},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--limit", "10"},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--platform="},
		{"reviewsubmissions", "list", "--app", "APP_ID", "--platform", ""},
		{"reviewsubmissions", "list", "--next", "https://api.appstoreconnect.apple.com/v1/reviewSubmissions"},
		{"testflight", "groups", "builds", "list", "--app", "APP_ID", "--limit", "10"},
		{"testflight", "groups", "builds", "list", "--app", "APP_ID", "--next="},
		{"testflight", "groups", "builds", "list", "--app", "APP_ID", "--next", ""},
		{"testflight", "groups", "builds", "list", "--build-id", "BUILD_ID", "--internal"},
		{"testflight", "groups", "builds", "list", "--build-id", "BUILD_ID", "--internal=false", "--external"},
		{"testflight", "groups", "builds", "list", "--global"},
	}

	for _, args := range tests {
		if _, _, _, ok := commonCommandPathRecovery(root, analysis, args); !ok {
			t.Fatalf("commonCommandPathRecovery(%q) did not recognize complete destination flags", args)
		}
	}
}

func TestCommonCommandPathRecoveryAcceptsTerminalHelp(t *testing.T) {
	root := RootCommand("1.0.0")
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild}
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"reviewsubmissions", "list", "--help"}, "asc review submissions list --help"},
		{[]string{"reviewsubmissions", "list", "-h"}, "asc review submissions list -h"},
		{[]string{"testflight", "groups", "builds", "list", "--help"}, "asc testflight groups list --help"},
		{[]string{"testflight", "groups", "builds", "list", "-h"}, "asc testflight groups list -h"},
	}

	for _, test := range tests {
		_, suggested, _, ok := commonCommandPathRecovery(root, analysis, test.args)
		if !ok {
			t.Fatalf("commonCommandPathRecovery(%q) did not recognize terminal help", test.args)
		}
		if suggested != test.want {
			t.Fatalf("commonCommandPathRecovery(%q) suggestion = %q, want %q", test.args, suggested, test.want)
		}
	}
}

func TestCommonCommandPathRecoveryRejectsNonTerminalHelp(t *testing.T) {
	root := RootCommand("1.0.0")
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild}
	for _, args := range [][]string{
		{"reviewsubmissions", "list", "--help=true"},
		{"reviewsubmissions", "list", "--help", "--app", "APP_ID"},
		{"reviewsubmissions", "list", "-h", "false"},
	} {
		if invalid, suggested, _, ok := commonCommandPathRecovery(root, analysis, args); ok {
			t.Fatalf("commonCommandPathRecovery(%q) = (%q, %q, true), want no recovery", args, invalid, suggested)
		}
	}
}

func TestCommonCommandPathRecoveryUsesAppIDEnvironment(t *testing.T) {
	t.Setenv("ASC_APP_ID", "APP_ID")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "invalid.json"))
	if err := os.WriteFile(os.Getenv("ASC_CONFIG_PATH"), []byte("not json"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	root := RootCommand("1.0.0")
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild}

	for _, args := range [][]string{
		{"reviewsubmissions", "list", "--limit", "10"},
		{"testflight", "groups", "builds", "list", "--limit", "10"},
	} {
		if _, _, _, ok := commonCommandPathRecovery(root, analysis, args); !ok {
			t.Fatalf("commonCommandPathRecovery(%q) did not honor ASC_APP_ID", args)
		}
	}
}

func TestCommonCommandPathRecoveryUsesConfiguredAppID(t *testing.T) {
	t.Setenv("ASC_APP_ID", "temporary")
	if err := os.Unsetenv("ASC_APP_ID"); err != nil {
		t.Fatalf("Unsetenv() error: %v", err)
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(configPath, []byte(`{"app_id":"APP_FROM_CONFIG"}`), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	t.Setenv("ASC_CONFIG_PATH", configPath)

	root := RootCommand("1.0.0")
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild}
	for _, args := range [][]string{
		{"reviewsubmissions", "list", "--limit", "10"},
		{"testflight", "groups", "builds", "list", "--limit", "10"},
	} {
		if _, _, _, ok := commonCommandPathRecovery(root, analysis, args); !ok {
			t.Fatalf("commonCommandPathRecovery(%q) did not honor configured app ID", args)
		}
	}
}

func TestCommonCommandPathRecoveryOmitsConsumedReportFlags(t *testing.T) {
	root := RootCommand("1.0.0")
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild}
	tests := []struct {
		args []string
		want string
	}{
		{
			args: []string{
				"--report", "junit", "--report-file", "/tmp/junit.xml", "--profile", "Team Profile",
				"reviewsubmissions", "list", "--app", "APP_ID",
			},
			want: "asc --profile 'Team Profile' review submissions list --app APP_ID",
		},
		{
			args: []string{
				"--report=junit", "--report-file=/tmp/junit.xml", "--profile", "report",
				"reviewsubmissions", "list", "--app=APP_ID",
			},
			want: "asc --profile report review submissions list --app=APP_ID",
		},
		{
			args: []string{
				"--profile", "--report", "--report=junit", "--report-file=/tmp/junit.xml",
				"reviewsubmissions", "list", "--app", "APP_ID",
			},
			want: "asc --profile --report review submissions list --app APP_ID",
		},
	}

	for _, test := range tests {
		_, suggested, _, ok := commonCommandPathRecovery(root, analysis, test.args)
		if !ok {
			t.Fatalf("commonCommandPathRecovery(%q) did not recognize exact command path", test.args)
		}
		if suggested != test.want {
			t.Fatalf("commonCommandPathRecovery(%q) suggestion = %q, want %q", test.args, suggested, test.want)
		}
	}
}

func TestCommonCommandPathRecoveryRendersSuffixForSafeShellCopy(t *testing.T) {
	root := RootCommand("1.0.0")
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild}
	tests := []struct {
		args []string
		want string
	}{
		{
			args: []string{"reviewsubmissions", "list", "--app", "APP ID; $(not-a-command)"},
			want: "asc review submissions list --app 'APP ID; $(not-a-command)'",
		},
	}
	for _, test := range tests {
		_, suggested, _, ok := commonCommandPathRecovery(root, analysis, test.args)
		if !ok {
			t.Fatalf("commonCommandPathRecovery(%q) did not recognize exact command path", test.args)
		}
		if suggested != test.want {
			t.Fatalf("suggested command = %q, want %q", suggested, test.want)
		}
	}
}

func TestRenderSuggestedCommandForWindowsUsesOnlyPortableUnquotedArgs(t *testing.T) {
	got, ok := renderSuggestedCommandForOS([]string{
		"versions", "view", "--version-id", "ABC_123", "--next=https://example.com/v1/builds", "--include=build+app",
	}, "windows")
	if !ok {
		t.Fatal("renderSuggestedCommandForOS() rejected portable Windows arguments")
	}
	want := "asc versions view --version-id ABC_123 --next=https://example.com/v1/builds --include=build+app"
	if got != want {
		t.Fatalf("renderSuggestedCommandForOS() = %q, want %q", got, want)
	}
}

func TestRenderSuggestedCommandForWindowsRejectsShellDependentArgs(t *testing.T) {
	for _, arg := range []string{
		"", "Team Profile", "100%", "bang!", "quote'", `double"quote`, "a&b", "a|b", "a<b", "a>b",
		"caret^", "(group)", "@splat", "a,b", "C:\\path", "line\nbreak", "café",
	} {
		if got, ok := renderSuggestedCommandForOS([]string{"versions", "view", "--version-id", arg}, "windows"); ok {
			t.Fatalf("renderSuggestedCommandForOS(%q) = %q, true; want rejection", arg, got)
		}
	}
}

func TestCommonCommandPathRecoveryForWindowsRequiresPortableArgs(t *testing.T) {
	root := RootCommand("1.0.0")
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild}

	_, suggested, _, ok := commonCommandPathRecoveryForOS(root, analysis, []string{
		"reviewsubmissions", "list", "--app", "APP_ID",
	}, "windows")
	if !ok || suggested != "asc review submissions list --app APP_ID" {
		t.Fatalf("portable Windows recovery = (%q, %t), want exact semantic retry", suggested, ok)
	}

	for _, value := range []string{"APP ID", "100%", `C:\\app`} {
		if invalid, suggested, _, ok := commonCommandPathRecoveryForOS(root, analysis, []string{
			"reviewsubmissions", "list", "--app", value,
		}, "windows"); ok {
			t.Fatalf("Windows recovery for %q = (%q, %q, true), want generic fallback", value, invalid, suggested)
		}
	}
}

func TestRenderSuggestedCommandForPOSIXPreservesQuotedArgs(t *testing.T) {
	got, ok := renderSuggestedCommandForOS([]string{"--profile", "Team Profile", "versions", "view", "--include", ""}, "darwin")
	if !ok {
		t.Fatal("renderSuggestedCommandForOS() rejected POSIX quoted arguments")
	}
	want := "asc --profile 'Team Profile' versions view --include ''"
	if got != want {
		t.Fatalf("renderSuggestedCommandForOS() = %q, want %q", got, want)
	}
}

func TestParseFailureContextClassifiesUnknownChildAsOther(t *testing.T) {
	got := parseFailureContext(invocationAnalysis{shape: telemetry.InvocationShapeUnknownChild})

	if got.ErrorKind != telemetry.ErrorKindOther || got.FailureStage != telemetry.FailureStageParse {
		t.Fatalf("parseFailureContext() = %+v, want kind=%q stage=%q", got, telemetry.ErrorKindOther, telemetry.FailureStageParse)
	}
}

func TestRun_GroupUnknownFlagNamesSubcommandsThatAcceptIt(t *testing.T) {
	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{"iap", "--app", "123"}, "1.0.0"); code != ExitUsage {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
		}
	})

	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	want := "Error: unknown flag `--app` for `asc iap`\n" +
		"Did you mean a subcommand? These accept `--app`: list, view, create, import, setup\n" +
		"For help:\n  asc iap --help\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
}

func TestRun_GroupUnknownFlagResolvesSynonymsAndNestedSubcommands(t *testing.T) {
	t.Run("synonym on direct child", func(t *testing.T) {
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"apps", "info", "territory-age-ratings", "--app-info-id", "123"}, "1.0.0"); code != ExitUsage {
				t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
			}
		})
		if stdout != "" {
			t.Fatalf("stdout = %q, want empty", stdout)
		}
		want := "Error: unknown flag `--app-info-id` for `asc apps info territory-age-ratings`\n" +
			"Did you mean a subcommand? These accept `--info-id`: list\n" +
			"For help:\n  asc apps info territory-age-ratings --help\n"
		if stderr != want {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	})

	t.Run("nested subcommand groups under offers", func(t *testing.T) {
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"subscriptions", "offers", "--subscription-id", "123"}, "1.0.0"); code != ExitUsage {
				t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
			}
		})
		if stdout != "" {
			t.Fatalf("stdout = %q, want empty", stdout)
		}
		want := "Error: unknown flag `--subscription-id` for `asc subscriptions offers`\n" +
			"Did you mean a subcommand? Under these subcommands, actions accept `--subscription-id`: introductory, promotional, offer-codes, win-back, retention\n" +
			"For help:\n  asc subscriptions offers --help\n"
		if stderr != want {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	})

	t.Run("exact nested match before synonym on direct child", func(t *testing.T) {
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"iap", "pricing", "--territories", "US"}, "1.0.0"); code != ExitUsage {
				t.Fatalf("Run() exit code = %d, want %d", code, ExitUsage)
			}
		})
		if stdout != "" {
			t.Fatalf("stdout = %q, want empty", stdout)
		}
		want := "Error: unknown flag `--territories` for `asc iap pricing`\n" +
			"Did you mean a subcommand? Under these subcommands, actions accept `--territories`: availability\n" +
			"For help:\n  asc iap pricing --help\n"
		if stderr != want {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	})
}

func TestRuntimeFailureContextSendsOnlyTheCodeAppleReturned(t *testing.T) {
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeLeaf}
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"apple error body", asc.ParseErrorWithStatus([]byte(`{"errors":[{"code":"ENTITY_ERROR.ATTRIBUTE.INVALID","detail":"detail"}]}`), http.StatusConflict), "ENTITY_ERROR.ATTRIBUTE.INVALID"},
		{"body that is not Apple's error format", asc.ParseErrorWithStatus([]byte("<html>Not Found</html>"), http.StatusNotFound), ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := runtimeFailureContext(analysis, test.err, HTTPStatusToExitCode(http.StatusNotFound)).APIErrorCode; got != test.want {
				t.Fatalf("APIErrorCode = %q, want %q", got, test.want)
			}
		})
	}
}

func TestRuntimeFailureContextNamesAppleAdsAndWebRequestsAppleRejected(t *testing.T) {
	respond := func(status int, body string) *http.Client {
		return &http.Client{Transport: metadataUsageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    req,
			}, nil
		})}
	}
	tests := []struct {
		name        string
		commandPath string
		request     func() error
		wantMethod  string
		wantCode    string
	}{
		{
			name:        "Apple Ads",
			commandPath: "asc ads campaigns delete",
			request: func() error {
				client, err := appleads.NewClient(appleads.Credentials{AccessToken: "SECRET-TOKEN"}, appleads.WithHTTPClient(respond(http.StatusBadRequest,
					`{"error":{"code":"INVALID_VALUE","message":"SECRET-MESSAGE","details":[{"code":"BAD_FILTER","message":"SECRET-DETAIL","info":{"campaignId":"SECRET-CAMPAIGN-ID"}}]}}`)))
				if err != nil {
					t.Fatalf("appleads.NewClient() error: %v", err)
				}
				_, err = client.RequestForVersion(context.Background(), appleads.APIVersionPlatformV1, http.MethodDelete, "v1/campaigns/SECRET-CAMPAIGN-ID", url.Values{"name": {"SECRET-NAME"}}, nil, appleads.ContextNone)
				return err
			},
			wantMethod: "DELETE",
			wantCode:   "INVALID_VALUE",
		},
		{
			name:        "web session",
			commandPath: "asc web privacy apply",
			request: func() error {
				t.Cleanup(webcore.DisableRequestPacingForTesting())
				client := webcore.NewClient(&webcore.AuthSession{Client: respond(http.StatusConflict,
					`{"errors":[{"code":"ENTITY_ERROR.ATTRIBUTE.INVALID","detail":"SECRET-DETAIL"}]}`)})
				return client.DeleteAppDataUsage(context.Background(), "SECRET-USAGE-ID")
			},
			wantMethod: "DELETE",
			wantCode:   "ENTITY_ERROR.ATTRIBUTE.INVALID",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.request()
			eventContext := runtimeFailureContext(invocationAnalysis{shape: telemetry.InvocationShapeLeaf}, err, ExitError)
			event, ok := telemetry.BuildEventWithContext(test.commandPath, "1.2.3", 0, ExitError, eventContext)
			if !ok {
				t.Fatal("BuildEventWithContext() returned no event")
			}
			if deref(event.APIMethod) != test.wantMethod || deref(event.APIPathTemplate) != "other" ||
				event.APIQueryParams != nil || deref(event.APIErrorCode) != test.wantCode {
				t.Fatalf("event = %s %s query=%v code=%s, want %s other with no query and code %s",
					deref(event.APIMethod), deref(event.APIPathTemplate), event.APIQueryParams, deref(event.APIErrorCode),
					test.wantMethod, test.wantCode)
			}
			payload, err := json.Marshal(event)
			if err != nil {
				t.Fatalf("marshal event: %v", err)
			}
			for _, secret := range []string{"SECRET", "apple.com", "v1/"} {
				if strings.Contains(string(payload), secret) {
					t.Fatalf("event %s leaks request details (%q)", payload, secret)
				}
			}
		})
	}
}

func TestRuntimeFailureContextNamesAppStoreConnectRequestThatGotNoAnswer(t *testing.T) {
	analysis := invocationAnalysis{shape: telemetry.InvocationShapeLeaf}
	method := func(value string) *string { return &value }
	unanswered := func(op, rawURL string) error {
		return fmt.Errorf("request failed: %w", &url.Error{Op: op, URL: rawURL, Err: errors.New("connection reset by peer")})
	}
	tests := []struct {
		name         string
		err          error
		wantMethod   *string
		wantTemplate *string
	}{
		{
			name:         "App Store Connect request",
			err:          unanswered("Get", asc.BaseURL+"/v1/apps/SECRET-APP-ID/builds?filter[version]=SECRET-VERSION"),
			wantMethod:   method("GET"),
			wantTemplate: method("/v1/apps/{id}/builds"),
		},
		{
			name:         "App Store Connect request outside the schema",
			err:          unanswered("Post", asc.BaseURL+"/v1/SECRET-PATH"),
			wantMethod:   method("POST"),
			wantTemplate: method("other"),
		},
		{name: "Apple Ads request", err: unanswered("Get", "https://api.ads.apple.com/v1/campaigns/SECRET-ID")},
		{name: "Apple web session request", err: unanswered("Get", "https://appstoreconnect.apple.com/iris/v1/apps/SECRET-ID")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			eventContext := runtimeFailureContext(analysis, test.err, ExitError)
			event, ok := telemetry.BuildEventWithContext("asc builds list", "1.2.3", 0, ExitError, eventContext)
			if !ok {
				t.Fatal("BuildEventWithContext() returned no event")
			}
			if !reflect.DeepEqual(event.APIMethod, test.wantMethod) || !reflect.DeepEqual(event.APIPathTemplate, test.wantTemplate) ||
				event.APIQueryParams != nil || event.APIErrorCode != nil || event.OutcomeKind != telemetry.OutcomeTransportError {
				t.Fatalf("event = %s %s query=%v code=%v outcome=%q, want %s %s with no query or code and transport_error",
					deref(event.APIMethod), deref(event.APIPathTemplate), event.APIQueryParams, event.APIErrorCode, event.OutcomeKind,
					deref(test.wantMethod), deref(test.wantTemplate))
			}
			payload, err := json.Marshal(event)
			if err != nil {
				t.Fatalf("marshal event: %v", err)
			}
			for _, secret := range []string{"SECRET", "apple.com"} {
				if strings.Contains(string(payload), secret) {
					t.Fatalf("event %s leaks request details (%q)", payload, secret)
				}
			}
		})
	}
}

func TestFailureParameterFromErrorIgnoresHintCommandFlags(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "retains direct flag failure",
			err:  shared.NewReportedUsageError(shared.UsageErrorInvalidValue, "invalid value for --territory"),
			want: "--territory",
		},
		{
			name: "ignores backticked command flag",
			err:  fmt.Errorf("refusing to overwrite target: Push local edits first with `asc metadata push`, or rerun with --force to replace"),
			want: "",
		},
		{
			name: "ignores command example after create with",
			err:  fmt.Errorf("saved plans require resolved targets; create an editable version with asc subscriptions groups versions create --group-id GROUP_ID"),
			want: "",
		},
		{
			name: "keeps explicit parameter from diagnostic",
			err:  shared.WithDiagnostic(fmt.Errorf("failed after Hint: rerun with --force"), shared.DiagnosticInvalidInput, "--base-price"),
			want: "--base-price",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := failureParameterFromError(test.err); got != test.want {
				t.Fatalf("failureParameterFromError() = %q, want %q", got, test.want)
			}
		})
	}
}
