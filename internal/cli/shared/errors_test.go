package shared

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

func TestUsageErrorPreservesValidationMessage(t *testing.T) {
	var usageErr error
	_, stderr := captureOutput(t, func() {
		usageErr = InvalidUsageError("--limit must be positive")
	})

	if usageErr.Error() != "--limit must be positive" {
		t.Fatalf("UsageError().Error() = %q, want %q", usageErr.Error(), "--limit must be positive")
	}
	if !errors.Is(usageErr, flag.ErrHelp) {
		t.Fatalf("UsageError() should unwrap to flag.ErrHelp, got %v", usageErr)
	}
	if got := ClassifyUsageError(usageErr); got != UsageErrorInvalidValue {
		t.Fatalf("ClassifyUsageError() = %q, want %q", got, UsageErrorInvalidValue)
	}
	if !strings.Contains(stderr, "Error: --limit must be positive") {
		t.Fatalf("UsageError() stderr = %q", stderr)
	}
}

func TestRequiredFlagErrorsKeepTheFlagThroughEveryReportingPath(t *testing.T) {
	validatorErr := fmt.Errorf("finance reports: %w", &MissingFlagError{Flag: "--date"})
	for _, tt := range []struct {
		name        string
		report      func() error
		wantStderr  string
		wantMessage string
		wantFlag    string
		wantHelp    bool
	}{
		{
			name:        "message with a note",
			report:      func() error { return RequiredFlagError("--app", "builds dsyms: --app is required (or set ASC_APP_ID)") },
			wantStderr:  "Error: builds dsyms: --app is required (or set ASC_APP_ID)\n",
			wantMessage: "builds dsyms: --app is required (or set ASC_APP_ID)",
			wantFlag:    "--app",
		},
		{
			name:        "validator error printed as a usage error",
			report:      func() error { return UsageErr(validatorErr) },
			wantStderr:  "Error: finance reports: --date is required\n",
			wantMessage: "finance reports: --date is required",
			wantFlag:    "--date",
		},
		{
			name:        "validator error printed before the usage page",
			report:      func() error { return HelpErrorFor(validatorErr) },
			wantMessage: flag.ErrHelp.Error(),
			wantFlag:    "--date",
			wantHelp:    true,
		},
		{
			name:        "untyped validator error",
			report:      func() error { return UsageErr(errors.New("--app or --info-id is required")) },
			wantStderr:  "Error: --app or --info-id is required\n",
			wantMessage: "--app or --info-id is required",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var err error
			_, stderr := captureOutput(t, func() { err = tt.report() })
			if stderr != tt.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, tt.wantStderr)
			}
			if err.Error() != tt.wantMessage || !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("error = %q (is ErrHelp %t), want %q", err, errors.Is(err, flag.ErrHelp), tt.wantMessage)
			}
			if got := ClassifyUsageError(err) == ""; got != tt.wantHelp {
				t.Fatalf("usage page shown = %t, want %t", got, tt.wantHelp)
			}
			diagnostic, ok := DiagnosticFromError(err)
			if tt.wantFlag == "" {
				if ok {
					t.Fatalf("DiagnosticFromError() = %+v, want none", diagnostic)
				}
				return
			}
			if !ok || diagnostic.Code != DiagnosticRequiredInputMissing || diagnostic.Parameter != tt.wantFlag {
				t.Fatalf("DiagnosticFromError() = %+v, %t, want required_input_missing for %s", diagnostic, ok, tt.wantFlag)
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
}

// TestUsageErrorKindComesFromTheCreator fails if a usage error's kind is read
// from its message again: each creator states its kind, whatever the text says.
func TestUsageErrorKindComesFromTheCreator(t *testing.T) {
	d := &Deps{IO: &IO{ErrOut: io.Discard}}
	messages := []string{"--app is required", "--limit must be positive", "unexpected argument"}
	for _, tt := range []struct {
		name   string
		create func(string) error
		want   UsageErrorKind
	}{
		{name: "UsageError", create: d.UsageError, want: UsageErrorOther},
		{name: "InvalidUsageError", create: d.InvalidUsageError, want: UsageErrorInvalidValue},
		{name: "MissingUsageError", create: d.MissingUsageError, want: UsageErrorMissingRequired},
		{name: "InvalidInputError", create: d.InvalidInputError, want: UsageErrorInvalidValue},
		{name: "UsageErr of a plain error", create: func(message string) error { return d.UsageErr(errors.New(message)) }, want: UsageErrorInvalidValue},
		{name: "UsageErr of a required-input error", create: func(message string) error { return d.UsageErr(fmt.Errorf("%s: %w", message, inputerror.ErrRequired)) }, want: UsageErrorMissingRequired},
		{name: "NewReportedUsageError without a kind", create: func(message string) error { return NewReportedUsageError("", message) }, want: UsageErrorOther},
	} {
		for _, message := range messages {
			if got := ClassifyUsageError(tt.create(message)); got != tt.want {
				t.Errorf("%s(%q) kind = %q, want %q", tt.name, message, got, tt.want)
			}
		}
	}

	// UsageErr reads missing input only from the error's type, so an error
	// whose message says something is required must wrap
	// inputerror.ErrRequired, or it reaches the operator as an invalid value.
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate test file")
	}
	repoRoot := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(currentFile))))
	required := regexp.MustCompile(`(^|[^A-Za-z])required([^A-Za-z]|$)`)
	notMissingInput := map[string]bool{
		"2fa required: two-factor code command interrupted: %w":                                           true,
		"2fa required: two-factor code command failed: %s":                                                true,
		"2fa required: two-factor code command failed: %w":                                                true,
		"2fa required: waiting for the two-factor code command to produce a new code was interrupted: %w": true,
		"2fa required: the configured two-factor code command did not produce a code other than the one the expired session already consumed within %s: wait for it to produce a new code, then re-run": true,
		"security key required by Apple: %w; after installing a supported build, run 'asc web auth login --two-factor-method security-key' explicitly":                                                  true,
		"security key required by Apple; retry with --two-factor-method security-key":                                                                                                                   true,
		"web apps create failed: access grant partially applied; manual access repair may be required: %w":                                                                                              true,
		"no app found for bundle ID %q (exact match required); use asc apps list to discover apps":                                                                                                      true,
	}
	fset := token.NewFileSet()
	var untyped []string
	for _, dir := range []string{filepath.Join(repoRoot, "internal", "cli"), filepath.Join(repoRoot, "cmd")} {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return walkErr
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || (selector.Sel.Name != "Errorf" && selector.Sel.Name != "New") {
					return true
				}
				if pkg, ok := selector.X.(*ast.Ident); !ok || (pkg.Name != "fmt" && pkg.Name != "errors") {
					return true
				}
				literal, ok := call.Args[0].(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING || !required.MatchString(literal.Value) {
					return true
				}
				if text, err := strconv.Unquote(literal.Value); err == nil && notMissingInput[text] {
					return true
				}
				for _, arg := range call.Args[1:] {
					if sel, ok := arg.(*ast.SelectorExpr); ok && sel.Sel.Name == "ErrRequired" {
						return true
					}
				}
				position := fset.Position(call.Pos())
				relative, _ := filepath.Rel(repoRoot, position.Filename)
				untyped = append(untyped, fmt.Sprintf("%s:%d", relative, position.Line))
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", dir, err)
		}
	}
	if len(untyped) > 0 {
		t.Errorf("errors saying something is required must wrap inputerror.ErrRequired:\n%s", strings.Join(untyped, "\n"))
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
		{"--group-id or --app is required (or set ASC_APP_ID)", ""},
		{"--id is required (or set ASC_APP_ID)", ""},
		{"--app-clip-id is required (or set ASC_APP_ID)", ""},
	}
	for _, test := range tests {
		if got := AppRequiredRecoveryHint(usageErrorTo(io.Discard, test.message)); got != test.want {
			t.Errorf("AppRequiredRecoveryHint(%q) = %q, want %q", test.message, got, test.want)
		}
	}
	if got := AppRequiredRecoveryHint(requiredFlagErrorTo(io.Discard, "--app", "--app is required (or set ASC_APP_ID)")); got != AppRequiredHint {
		t.Errorf("AppRequiredRecoveryHint(missing --app) = %q, want %q", got, AppRequiredHint)
	}
	if got := AppRequiredRecoveryHint(requireAppForStableSelectorTo(io.Discard, "", "Pro Monthly", "--subscription-id")); got != AppRequiredHint {
		t.Errorf("AppRequiredRecoveryHint(stable selector without app) = %q, want %q", got, AppRequiredHint)
	}
}
