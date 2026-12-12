package builds

import (
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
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
		name          string
		cmd           func(*shared.Deps) *ffcli.Command
		args          []string
		wantCode      shared.DiagnosticCode
		wantParam     string
		wantJSONHints []string
	}{
		{
			name:      "missing build selector with ASC_APP_ID set",
			args:      nil,
			wantCode:  shared.DiagnosticRequiredInputMissing,
			wantParam: "",
		},
		{
			name:          "conflicting build-id and app",
			args:          []string{"--build-id", "b1", "--app", "123456789"},
			wantCode:      shared.DiagnosticConflictingInput,
			wantParam:     "--build-id",
			wantJSONHints: []string{"--build-id BUILD_ID", "--app"},
		},
		{
			name:          "latest and build-number mutually exclusive",
			args:          []string{"--latest", "--build-number", "42"},
			wantCode:      shared.DiagnosticConflictingInput,
			wantParam:     "--build-number",
			wantJSONHints: []string{"--latest", "--build-number"},
		},
		{
			name:          "build-number requires platform",
			args:          []string{"--build-number", "42"},
			wantCode:      shared.DiagnosticRequiredInputMissing,
			wantParam:     "--platform",
			wantJSONHints: []string{"--build-number", "--platform", "IOS"},
		},
		{
			name:      "invalid platform",
			args:      []string{"--latest", "--platform", "ANDROID"},
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--platform",
		},
		{
			name:          "exclude-expired requires latest",
			args:          []string{"--exclude-expired"},
			wantCode:      shared.DiagnosticConflictingInput,
			wantParam:     "--exclude-expired",
			wantJSONHints: []string{"--latest", "--exclude-expired"},
		},
		{
			name:          "processing-state requires latest",
			cmd:           newBuildsInfoCommand,
			args:          []string{"--processing-state", "VALID"},
			wantCode:      shared.DiagnosticConflictingInput,
			wantParam:     "--processing-state",
			wantJSONHints: []string{"--latest", "--processing-state"},
		},
		{
			name:          "add-groups submit and dry-run conflict",
			cmd:           newBuildsAddGroupsCommand,
			args:          []string{"--latest", "--group", "g1", "--submit", "--confirm", "--dry-run"},
			wantCode:      shared.DiagnosticConflictingInput,
			wantParam:     "--dry-run",
			wantJSONHints: []string{"--submit", "--dry-run"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "123456789")
			d, _ := newBuildsTestDeps(nil)
			cmdFn := test.cmd
			if cmdFn == nil {
				cmdFn = newBuildsBuildBetaDetailViewCommand
			}
			err := cmdFn(d).ParseAndRun(context.Background(), test.args)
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
			if len(test.wantJSONHints) > 0 {
				hint := shared.JSONRecoveryHint(err)
				for _, want := range test.wantJSONHints {
					if !strings.Contains(hint, want) {
						t.Fatalf("JSONRecoveryHint = %q, missing %q", hint, want)
					}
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

func TestBuildsRelatedViewDirectBuildIDNotFoundRecovery(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_MAX_RETRIES", "0")
	for _, tc := range []struct {
		name         string
		buildID      string
		path         string
		kind         string
		probeStatus  int
		wantRecovery bool
		command      func(*shared.Deps) *ffcli.Command
	}{
		{
			name:         "build-beta-detail view missing build",
			buildID:      "missing-build",
			path:         "/v1/builds/missing-build/buildBetaDetail",
			kind:         "buildBetaDetails",
			probeStatus:  http.StatusNotFound,
			wantRecovery: true,
			command:      newBuildsBuildBetaDetailViewCommand,
		},
		{
			name:        "build-beta-detail view existing build missing related detail",
			buildID:     "existing-build",
			path:        "/v1/builds/existing-build/buildBetaDetail",
			kind:        "buildBetaDetails",
			probeStatus: http.StatusOK,
			command:     newBuildsBuildBetaDetailViewCommand,
		},
		{
			name:        "build-beta-detail view failed build probe",
			buildID:     "unknown-build",
			path:        "/v1/builds/unknown-build/buildBetaDetail",
			kind:        "buildBetaDetails",
			probeStatus: http.StatusInternalServerError,
			command:     newBuildsBuildBetaDetailViewCommand,
		},
		{
			name:         "beta-app-review-submission view missing build",
			buildID:      "missing-build",
			path:         "/v1/builds/missing-build/betaAppReviewSubmission",
			kind:         "builds",
			wantRecovery: true,
			command:      newBuildsBetaAppReviewSubmissionViewCommand,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newBuildsWaitTestClient(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == tc.path {
					return &http.Response{
						StatusCode: http.StatusNotFound,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type '` + tc.kind + `' with id '` + tc.buildID + `'"}]}`)),
						Request:    req,
					}, nil
				}
				if tc.probeStatus != 0 && req.URL.Path == "/v1/builds/"+tc.buildID {
					body := map[int]string{
						http.StatusOK:                  `{"data":{"type":"builds","id":"` + tc.buildID + `"}}`,
						http.StatusNotFound:            `{"errors":[{"status":"404","code":"NOT_FOUND","detail":"There is no resource of type 'builds' with id '` + tc.buildID + `'"}]}`,
						http.StatusInternalServerError: `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred."}]}`,
					}[tc.probeStatus]
					return &http.Response{
						StatusCode: tc.probeStatus,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
						Request:    req,
					}, nil
				}
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
				return nil, nil
			})
			d, _ := newBuildsTestDeps(func() (*asc.Client, error) { return client, nil })
			err := tc.command(d).ParseAndRun(context.Background(), []string{"--build-id", tc.buildID})
			if !errors.Is(err, asc.ErrNotFound) {
				t.Fatalf("error = %v, want ErrNotFound", err)
			}
			diag, ok := shared.DiagnosticFromError(err)
			var hinted *shared.HintedError
			hasHint := errors.As(err, &hinted)
			jsonHint := shared.JSONRecoveryHint(err)
			if tc.wantRecovery {
				if !ok || diag.Code != shared.DiagnosticResourceNotFound || diag.Parameter != "--build-id" {
					t.Fatalf("diagnostic = %+v (ok=%v), want resource_not_found on --build-id", diag, ok)
				}
				if !hasHint || !strings.Contains(hinted.Hint, "asc builds list --app APP_ID") {
					t.Fatalf("expected build-id text hint, got %+v", hinted)
				}
				if !strings.Contains(jsonHint, "--build-id") || !strings.Contains(jsonHint, "asc builds list --app APP_ID") {
					t.Fatalf("JSONRecoveryHint = %q, want build-id guidance", jsonHint)
				}
				return
			}
			if ok || hasHint || jsonHint != "" {
				t.Fatalf("expected unhinted not-found error for existing build, got diag=%+v (%v) hint=%+v jsonHint=%q", diag, ok, hinted, jsonHint)
			}
		})
	}
}
