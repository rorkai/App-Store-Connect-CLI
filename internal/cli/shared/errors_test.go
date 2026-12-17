package shared

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestUsageErrorPreservesValidationMessage(t *testing.T) {
	var usageErr error
	_, stderr := captureOutput(t, func() {
		usageErr = UsageError("--app is required")
	})

	if usageErr.Error() != "--app is required" {
		t.Fatalf("UsageError().Error() = %q, want %q", usageErr.Error(), "--app is required")
	}
	if !errors.Is(usageErr, flag.ErrHelp) {
		t.Fatalf("UsageError() should unwrap to flag.ErrHelp, got %v", usageErr)
	}
	if got := ClassifyUsageError(usageErr); got != UsageErrorMissingRequired {
		t.Fatalf("ClassifyUsageError() = %q, want %q", got, UsageErrorMissingRequired)
	}
	if got, ok := DiagnosticFromError(usageErr); !ok || got.Code != DiagnosticRequiredInputMissing || got.Parameter != "--app" {
		t.Fatalf("DiagnosticFromError() = %+v, %v, want required_input_missing for --app", got, ok)
	}
	if !strings.Contains(stderr, "Error: --app is required") {
		t.Fatalf("UsageError() stderr = %q", stderr)
	}
}

func TestUsageErrorRecordsTheOneRequiredFlag(t *testing.T) {
	for _, tt := range []struct {
		message       string
		wantParameter string
	}{
		{"--app is required (or set ASC_APP_ID)", "--app"},
		{"--declared is required (supported values: true, false)", "--declared"},
		{"--app or --info-id is required (or set ASC_APP_ID)", ""},
		{"--app is required when --all is set", ""},
		{"screenshots reorder: --set-id is required", "--set-id"},
		{"builds dsyms: --app is required (or set ASC_APP_ID)", "--app"},
		{"apply metadata: --allow-deletes is required to apply delete operations", ""},
		{"--app: --id is required", ""},
	} {
		t.Run(tt.message, func(t *testing.T) {
			var err error
			captureOutput(t, func() { err = UsageError(tt.message) })
			diagnostic, ok := DiagnosticFromError(err)
			if tt.wantParameter == "" {
				if ok {
					t.Fatalf("DiagnosticFromError() = %+v, want none", diagnostic)
				}
				return
			}
			if !ok || diagnostic.Code != DiagnosticRequiredInputMissing || diagnostic.Parameter != tt.wantParameter {
				t.Fatalf("DiagnosticFromError() = %+v, %v, want required_input_missing for %s", diagnostic, ok, tt.wantParameter)
			}
		})
	}
}

func TestUsageErrorSanitizesTerminalControls(t *testing.T) {
	var usageErr error
	_, stderr := captureOutput(t, func() {
		usageErr = UsageError("bad\x1b[31m\r\ncommand")
	})

	const wantMessage = "bad[31m  command"
	if got := usageErr.Error(); got != wantMessage {
		t.Fatalf("UsageError().Error() = %q, want %q", got, wantMessage)
	}
	if !errors.Is(usageErr, flag.ErrHelp) {
		t.Fatalf("UsageError() should unwrap to flag.ErrHelp, got %v", usageErr)
	}
	if got, want := stderr, "Error: "+wantMessage+"\n"; got != want {
		t.Fatalf("UsageError() stderr = %q, want %q", got, want)
	}
}

func TestNewReportedUsageErrorPreservesUsageClassificationWithoutHelp(t *testing.T) {
	err := NewReportedUsageError(UsageErrorInvalidValue, "invalid value for --territory")

	if err.Error() != "invalid value for --territory" {
		t.Fatalf("NewReportedUsageError().Error() = %q", err.Error())
	}
	if errors.Is(err, flag.ErrHelp) {
		t.Fatalf("reported usage error must not unwrap to flag.ErrHelp: %v", err)
	}
	if !IsReportedUsageError(err) {
		t.Fatalf("IsReportedUsageError() = false for %T", err)
	}
	var reported ReportedError
	if !errors.As(err, &reported) || !reported.Reported() {
		t.Fatalf("expected ReportedError marker, got %T", err)
	}
	if got := ClassifyUsageError(err); got != UsageErrorInvalidValue {
		t.Fatalf("ClassifyUsageError() = %q, want %q", got, UsageErrorInvalidValue)
	}
}

func TestDepsInvalidInputErrorReportsWithoutUsagePage(t *testing.T) {
	var stderr bytes.Buffer
	d := &Deps{IO: &IO{ErrOut: &stderr}}

	err := d.InvalidInputErrorf("auth login: invalid private key: %s", "too\x1b[31m permissive")

	const wantMessage = "auth login: invalid private key: too[31m permissive"
	if got := err.Error(); got != wantMessage {
		t.Fatalf("InvalidInputErrorf().Error() = %q, want %q", got, wantMessage)
	}
	if got, want := stderr.String(), "Error: "+wantMessage+"\n"; got != want {
		t.Fatalf("InvalidInputErrorf() stderr = %q, want %q", got, want)
	}
	// flag.ErrHelp would make ffcli print the command's usage page after the
	// message; the error must still count as a reported usage failure (exit 2).
	if errors.Is(err, flag.ErrHelp) {
		t.Fatalf("InvalidInputErrorf() must not unwrap to flag.ErrHelp: %v", err)
	}
	if !IsReportedUsageError(err) || !IsPrintedToStderr(err) {
		t.Fatalf("InvalidInputErrorf() = %T, want an already-printed reported usage error", err)
	}
	if got := ClassifyUsageError(err); got != UsageErrorInvalidValue {
		t.Fatalf("ClassifyUsageError() = %q, want %q", got, UsageErrorInvalidValue)
	}
	if got := ClassifyUsageError(d.InvalidInputError("auth login: --key-json field \"key_id\" is required")); got != UsageErrorMissingRequired {
		t.Fatalf("ClassifyUsageError() = %q, want %q, as UsageError classifies it", got, UsageErrorMissingRequired)
	}
}

func TestNewReportedUsageErrorNormalizesUnknownKind(t *testing.T) {
	err := NewReportedUsageError(UsageErrorKind("unknown"), "--app is required")
	if got := ClassifyUsageError(err); got != UsageErrorMissingRequired {
		t.Fatalf("ClassifyUsageError() = %q, want %q", got, UsageErrorMissingRequired)
	}
}

func TestUsageErrorClassifiesRefusedValuesAndCombinations(t *testing.T) {
	tests := []struct {
		message string
		want    UsageErrorKind
	}{
		{"--build-id cannot be combined with --app, --latest, or --build-number", UsageErrorInvalidValue},
		{"--version 1_0 is not supported for --type SALES --subtype SUMMARY --frequency DAILY", UsageErrorInvalidValue},
		{"--branch must not be empty", UsageErrorInvalidValue},
		{"--tag and --branch are mutually exclusive", UsageErrorInvalidValue},
		{"--overwrite requires --path", UsageErrorOther},
	}
	for _, test := range tests {
		err := usageErrorTo(io.Discard, test.message)
		if got := ClassifyUsageError(err); got != test.want {
			t.Errorf("ClassifyUsageError(%q) = %q, want %q", test.message, got, test.want)
		}
	}
}

func TestWithDiagnosticPreservesExistingErrorContract(t *testing.T) {
	cause := errors.New("credential source")
	base := NewErrorWithCause(
		NewReportedUsageError(UsageErrorMissingRequired, "--name is required"),
		cause,
	)
	err := WithDiagnostic(base, DiagnosticRequiredInputMissing, "--name")

	if got, want := err.Error(), "--name is required"; got != want {
		t.Fatalf("WithDiagnostic().Error() = %q, want %q", got, want)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("WithDiagnostic() should preserve the cause chain: %v", err)
	}
	if !IsReportedUsageError(err) {
		t.Fatalf("WithDiagnostic() should preserve reported usage classification: %T", err)
	}
	if got := ClassifyUsageError(err); got != UsageErrorMissingRequired {
		t.Fatalf("ClassifyUsageError() = %q, want %q", got, UsageErrorMissingRequired)
	}

	diagnostic, ok := DiagnosticFromError(err)
	if !ok {
		t.Fatal("DiagnosticFromError() did not find structured metadata")
	}
	if diagnostic.Code != DiagnosticRequiredInputMissing || diagnostic.Parameter != "--name" {
		t.Fatalf("DiagnosticFromError() = %+v", diagnostic)
	}
}

func TestMissingRequiredUsageErrorCarriesStructuredDiagnostic(t *testing.T) {
	for _, tt := range []struct {
		name          string
		parameter     string
		wantMessage   string
		wantParameter string
	}{
		{name: "without parameter", wantMessage: flag.ErrHelp.Error()},
		{name: "with parameter", parameter: "--app", wantMessage: "--app", wantParameter: "--app"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := MissingRequiredUsageError(tt.parameter)
			if got := err.Error(); got != tt.wantMessage {
				t.Fatalf("MissingRequiredUsageError().Error() = %q, want %q", got, tt.wantMessage)
			}
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("MissingRequiredUsageError() should preserve flag.ErrHelp: %v", err)
			}
			if got := ClassifyUsageError(err); got != UsageErrorMissingRequired {
				t.Fatalf("ClassifyUsageError() = %q, want %q", got, UsageErrorMissingRequired)
			}
			diagnostic, ok := DiagnosticFromError(err)
			if !ok {
				t.Fatal("DiagnosticFromError() did not find required-input metadata")
			}
			if diagnostic.Code != DiagnosticRequiredInputMissing || diagnostic.Parameter != tt.wantParameter {
				t.Fatalf("DiagnosticFromError() = %+v", diagnostic)
			}
		})
	}
}

func TestRequiredFlagPrintsErrorLineAndReturnsMissingRequiredUsageError(t *testing.T) {
	var err error
	stdout, stderr := captureOutput(t, func() {
		err = RequiredFlag("--app")
	})

	if stdout != "" {
		t.Fatalf("RequiredFlag() stdout = %q, want empty", stdout)
	}
	if want := "Error: --app is required\n"; stderr != want {
		t.Fatalf("RequiredFlag() stderr = %q, want %q", stderr, want)
	}
	if want := MissingRequiredUsageError("--app"); !reflect.DeepEqual(err, want) {
		t.Fatalf("RequiredFlag() = %#v, want %#v", err, want)
	}
}

func TestInvalidValueUsageErrorCarriesStructuredDiagnostic(t *testing.T) {
	err := InvalidValueUsageError("--number-of-periods")
	if got := err.Error(); got != flag.ErrHelp.Error() {
		t.Fatalf("InvalidValueUsageError().Error() = %q, want %q", got, flag.ErrHelp.Error())
	}
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("InvalidValueUsageError() should preserve flag.ErrHelp: %v", err)
	}
	if got := ClassifyUsageError(err); got != UsageErrorInvalidValue {
		t.Fatalf("ClassifyUsageError() = %q, want %q", got, UsageErrorInvalidValue)
	}
	diagnostic, ok := DiagnosticFromError(err)
	if !ok {
		t.Fatal("DiagnosticFromError() did not find invalid-input metadata")
	}
	if diagnostic.Code != DiagnosticInvalidInput || diagnostic.Parameter != "--number-of-periods" {
		t.Fatalf("DiagnosticFromError() = %+v", diagnostic)
	}
}

func TestDiagnosticFromErrorUsesOutermostAnnotation(t *testing.T) {
	err := WithDiagnostic(
		WithDiagnostic(errors.New("unchanged"), DiagnosticInvalidInput, "--issuer-id"),
		DiagnosticConflictingInput,
		"--key-type",
	)

	diagnostic, ok := DiagnosticFromError(err)
	if !ok {
		t.Fatal("DiagnosticFromError() did not find structured metadata")
	}
	if diagnostic.Code != DiagnosticConflictingInput || diagnostic.Parameter != "--key-type" {
		t.Fatalf("DiagnosticFromError() = %+v", diagnostic)
	}
}

func TestWithDiagnosticRejectsUnboundedCode(t *testing.T) {
	base := errors.New("unchanged")
	err := WithDiagnostic(base, DiagnosticCode("user-controlled-value"), "--name")

	if !errors.Is(err, base) {
		t.Fatalf("WithDiagnostic() should preserve an error with an unknown code: %T", err)
	}
	if _, ok := DiagnosticFromError(err); ok {
		t.Fatal("DiagnosticFromError() accepted an unknown code")
	}
}

func TestNewProcessExitErrorWithCausePreservesExitCodeAndCause(t *testing.T) {
	cause := errors.New("local child failure")
	err := NewProcessExitErrorWithCause(65, cause)

	if !errors.Is(err, cause) {
		t.Fatalf("NewProcessExitErrorWithCause() = %v, want preserved cause", err)
	}
	if code, ok := ProcessExitCode(err); !ok || code != 65 {
		t.Fatalf("ProcessExitCode() = %d/%v, want 65/true", code, ok)
	}
	if !IsLocalProcessFailure(err) {
		t.Fatalf("IsLocalProcessFailure() = false for %T", err)
	}
}

func TestAppRequiredRecoveryHintNamesOnlyAMissingAppFlag(t *testing.T) {
	tests := []struct {
		message string
		want    string
	}{
		{"--app is required (or set ASC_APP_ID)", AppRequiredHint},
		{"--group-id or --app is required (or set ASC_APP_ID)", ""},
		{"--id is required (or set ASC_APP_ID)", ""},
		{"--app-clip-id is required (or set ASC_APP_ID)", ""},
	}
	for _, test := range tests {
		if got := AppRequiredRecoveryHint(usageErrorTo(io.Discard, test.message)); got != test.want {
			t.Errorf("AppRequiredRecoveryHint(%q) = %q, want %q", test.message, got, test.want)
		}
	}
	if got := AppRequiredRecoveryHint(requireAppForStableSelectorTo(io.Discard, "", "Pro Monthly", "--subscription-id")); got != AppRequiredHint {
		t.Errorf("AppRequiredRecoveryHint(stable selector without app) = %q, want %q", got, AppRequiredHint)
	}
}
