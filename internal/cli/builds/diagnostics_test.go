package builds

import (
	"context"
	"errors"
	"flag"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestBuildsMissingRequiredInputExposesStructuredDiagnostic(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	d, stderrBuf := newBuildsTestDeps(nil)
	err := newBuildsUploadCommand(d).ParseAndRun(context.Background(), nil)
	stderr := stderrBuf.String()
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("error = %v, want flag.ErrHelp contract", err)
	}
	if got, want := err.Error(), "--app"; got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	if want := "Error: --app is required (or set ASC_APP_ID)\n"; !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want diagnostic %q", stderr, want)
	}

	diagnostic, ok := shared.DiagnosticFromError(err)
	if !ok {
		t.Fatalf("DiagnosticFromError(%v) did not find metadata", err)
	}
	if diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != "--app" {
		t.Fatalf("diagnostic = %+v, want required_input_missing for --app", diagnostic)
	}
}

func TestBuildsMissingArtifactLeavesDiagnosticParameterEmpty(t *testing.T) {
	d, stderrBuf := newBuildsTestDeps(nil)
	err := newBuildsUploadCommand(d).ParseAndRun(context.Background(), []string{"--app", "123456789"})
	stderr := stderrBuf.String()
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("error = %v, want flag.ErrHelp contract", err)
	}
	if want := "Error: --ipa or --pkg is required\n"; !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want diagnostic %q", stderr, want)
	}

	diagnostic, ok := shared.DiagnosticFromError(err)
	if !ok {
		t.Fatalf("DiagnosticFromError(%v) did not find metadata", err)
	}
	if diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != "" {
		t.Fatalf("diagnostic = %+v, want required_input_missing without a parameter", diagnostic)
	}
}

func TestBuildsMissingExpireSelectorLeavesDiagnosticParameterEmpty(t *testing.T) {
	d, stderrBuf := newBuildsTestDeps(nil)
	err := newBuildsExpireAllCommand(d).ParseAndRun(context.Background(), []string{"--app", "123456789"})
	stderr := stderrBuf.String()
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("error = %v, want flag.ErrHelp contract", err)
	}
	if want := "Error: --older-than or --keep-latest is required\n"; !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want diagnostic %q", stderr, want)
	}

	diagnostic, ok := shared.DiagnosticFromError(err)
	if !ok {
		t.Fatalf("DiagnosticFromError(%v) did not find metadata", err)
	}
	if diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != "" {
		t.Fatalf("diagnostic = %+v, want required_input_missing without a parameter", diagnostic)
	}
}

func TestBuildsSelectorValidationExposesStructuredDiagnostics(t *testing.T) {
	tests := []struct {
		name             string
		args             []string
		wantCode         shared.DiagnosticCode
		wantParam        string
		wantPlatformHint bool
	}{
		{
			name:      "missing build selector with ASC_APP_ID set",
			args:      nil,
			wantCode:  shared.DiagnosticRequiredInputMissing,
			wantParam: "",
		},
		{
			name:      "conflicting build-id and app",
			args:      []string{"--build-id", "b1", "--app", "123456789"},
			wantCode:  shared.DiagnosticConflictingInput,
			wantParam: "--build-id",
		},
		{
			name:      "latest and build-number mutually exclusive",
			args:      []string{"--latest", "--build-number", "42"},
			wantCode:  shared.DiagnosticConflictingInput,
			wantParam: "--build-number",
		},
		{
			name:             "build-number requires platform",
			wantPlatformHint: true,
			args:             []string{"--build-number", "42"},
			wantCode:         shared.DiagnosticRequiredInputMissing,
			wantParam:        "--platform",
		},
		{
			name:      "invalid platform",
			args:      []string{"--latest", "--platform", "ANDROID"},
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--platform",
		},
		{
			name:      "exclude-expired requires latest",
			args:      []string{"--exclude-expired"},
			wantCode:  shared.DiagnosticConflictingInput,
			wantParam: "--exclude-expired",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "123456789")
			d, _ := newBuildsTestDeps(nil)
			err := newBuildsBuildBetaDetailViewCommand(d).ParseAndRun(context.Background(), test.args)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("error = %v, want flag.ErrHelp contract", err)
			}
			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok {
				t.Fatalf("DiagnosticFromError(%v) did not find metadata", err)
			}
			if diagnostic.Code != test.wantCode || diagnostic.Parameter != test.wantParam {
				t.Fatalf("diagnostic = %+v, want code=%q param=%q", diagnostic, test.wantCode, test.wantParam)
			}
			if test.wantPlatformHint {
				if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "--build-number") || !strings.Contains(hint, "--platform") || !strings.Contains(hint, "IOS") {
					t.Fatalf("expected numbered build platform guidance, got %q", hint)
				}
			}
		})
	}
}

func TestBuildsInfoInvalidIncludeExposesDiagnosticAndJSONHint(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	for _, value := range []string{"betaGroup", " , "} {
		t.Run(value, func(t *testing.T) {
			d, stderrBuf := newBuildsTestDeps(nil)
			err := newBuildsInfoCommand(d).ParseAndRun(context.Background(), []string{"--build-id", "build-1", "--include", value})
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("error = %v, want flag.ErrHelp", err)
			}
			if !strings.Contains(stderrBuf.String(), "--include must be a comma-separated list of:") {
				t.Fatalf("stderr = %q, want allowed include list", stderrBuf.String())
			}
			diag, ok := shared.DiagnosticFromError(err)
			if !ok || diag.Code != shared.DiagnosticInvalidInput || diag.Parameter != "--include" {
				t.Fatalf("diagnostic = %+v (ok=%v), want invalid_input on --include", diag, ok)
			}
			hint := shared.JSONRecoveryHint(err)
			for _, want := range []string{"preReleaseVersion", "betaGroups", "buildBetaDetail", "appStoreVersion", "buildBundles"} {
				if !strings.Contains(hint, want) {
					t.Fatalf("JSONRecoveryHint = %q, missing %q", hint, want)
				}
			}
		})
	}
}
