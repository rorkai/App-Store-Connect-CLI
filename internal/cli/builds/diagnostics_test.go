package builds

import (
	"context"
	"errors"
	"flag"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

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

func TestReportBuildBetaGroupAssignmentFailureSpecific422Guidance(t *testing.T) {
	tests := []struct {
		name            string
		code            string
		allCodes        []string
		title           string
		detail          string
		wantStderrParts []string
		wantHintParts   []string
	}{
		{
			name:   "another build in review",
			code:   "ENTITY_UNPROCESSABLE.ANOTHER_BUILD_IN_REVIEW",
			title:  "Another build is in review.",
			detail: "Another build of this app is already in beta app review.",
			wantStderrParts: []string{
				"Another build of this app is already in Beta App Review",
				"asc testflight review submissions list",
			},
			wantHintParts: []string{
				"Beta App Review",
				"asc testflight review submissions list",
			},
		},
		{
			name:     "another build in review as secondary error code",
			code:     "ENTITY_UNPROCESSABLE",
			allCodes: []string{"ENTITY_UNPROCESSABLE", "ENTITY_UNPROCESSABLE.ANOTHER_BUILD_IN_REVIEW"},
			title:    "Entity cannot be processed.",
			detail:   "Another build of this app is already in beta app review.",
			wantStderrParts: []string{
				"Another build of this app is already in Beta App Review",
				"asc testflight review submissions list",
			},
			wantHintParts: []string{
				"Beta App Review",
				"asc testflight review submissions list",
			},
		},
		{
			name:   "missing beta app description",
			code:   "ENTITY_UNPROCESSABLE.MISSING_BETA_APP_DESCRIPTION",
			title:  "Missing beta app description.",
			detail: "A beta app description is required before distributing to external testers.",
			wantStderrParts: []string{
				"TestFlight beta app description",
				"asc testflight app-localizations create",
				"asc testflight app-localizations update",
			},
			wantHintParts: []string{
				"TestFlight beta app description",
				"asc testflight app-localizations create",
				"asc testflight app-localizations update",
				"find IDs with asc testflight app-localizations list --app APP_ID",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			client := newBuildsWaitTestClient(t, func(req *http.Request) (*http.Response, error) {
				requests.Add(1)
				return buildsWaitJSONResponse(http.StatusInternalServerError, `{"errors":[]}`)
			})
			d, stderrBuf := newBuildsTestDeps(nil)

			apiErr := &asc.APIError{
				Code:       tc.code,
				AllCodes:   tc.allCodes,
				Title:      tc.title,
				Detail:     tc.detail,
				StatusCode: http.StatusUnprocessableEntity,
			}
			groups := []resolvedBuildBetaGroup{{
				ID:              "group-ext",
				Name:            "External QA",
				IsInternalGroup: false,
			}}

			err := reportBuildBetaGroupAssignmentFailure(context.Background(), d, client, "build-1", groups, apiErr)
			if err == nil {
				t.Fatal("expected non-nil error")
			}
			if got := requests.Load(); got != 0 {
				t.Fatalf("expected 0 post-failure diagnostic requests, got %d", got)
			}

			stderr := stderrBuf.String()
			for _, want := range tc.wantStderrParts {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr = %q, want substring %q", stderr, want)
				}
			}

			hint := shared.JSONRecoveryHint(err)
			for _, want := range tc.wantHintParts {
				if !strings.Contains(hint, want) {
					t.Errorf("JSONRecoveryHint = %q, want substring %q", hint, want)
				}
			}
			if strings.Contains(hint, "Check processing, expiry and export compliance") {
				t.Errorf("JSONRecoveryHint = %q, should not use generic build-state hint", hint)
			}
		})
	}
}

func TestReportBuildBetaGroupAssignmentFailureGeneric422CollectsDiagnosticsConcurrentlyInOrder(t *testing.T) {
	detailDone := make(chan struct{})
	var getBuildCount atomic.Int32
	var getDetailCount atomic.Int32

	client := newBuildsWaitTestClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1/builds/build-1":
			getBuildCount.Add(1)
			select {
			case <-detailDone:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			return buildsWaitJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","expired":false,"usesNonExemptEncryption":false}}}`)
		case "/v1/builds/build-1/buildBetaDetail":
			getDetailCount.Add(1)
			close(detailDone)
			return buildsWaitJSONResponse(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"externalBuildState":"MISSING_EXPORT_COMPLIANCE"}}}`)
		default:
			t.Errorf("unexpected request path: %s", req.URL.Path)
			return buildsWaitJSONResponse(http.StatusNotFound, `{"errors":[]}`)
		}
	})
	d, stderrBuf := newBuildsTestDeps(nil)

	apiErr := &asc.APIError{
		Code:       "ENTITY_UNPROCESSABLE",
		Title:      "Entity cannot be processed",
		Detail:     "Build is not ready for external testing.",
		StatusCode: http.StatusUnprocessableEntity,
	}
	groups := []resolvedBuildBetaGroup{{
		ID:              "group-ext",
		Name:            "External QA",
		IsInternalGroup: false,
	}}

	err := reportBuildBetaGroupAssignmentFailure(context.Background(), d, client, "build-1", groups, apiErr)
	if err == nil {
		t.Fatal("expected non-nil error")
	}
	if got := getBuildCount.Load(); got != 1 {
		t.Fatalf("GetBuild calls = %d, want 1", got)
	}
	if got := getDetailCount.Load(); got != 1 {
		t.Fatalf("GetBuildBuildBetaDetail calls = %d, want 1", got)
	}

	stderr := stderrBuf.String()
	buildIdx := strings.Index(stderr, "Current build state: processingState=VALID")
	externalIdx := strings.Index(stderr, "Current external beta state: externalBuildState=MISSING_EXPORT_COMPLIANCE")
	if buildIdx < 0 {
		t.Fatalf("stderr = %q, missing build state line", stderr)
	}
	if externalIdx < 0 {
		t.Fatalf("stderr = %q, missing external beta state line", stderr)
	}
	if buildIdx >= externalIdx {
		t.Fatalf("expected build state before external beta state, got buildIdx=%d externalIdx=%d in %q", buildIdx, externalIdx, stderr)
	}

	hint := shared.JSONRecoveryHint(err)
	if !strings.Contains(hint, "Check processing, expiry and export compliance") {
		t.Errorf("JSONRecoveryHint = %q, want generic build-state hint", hint)
	}
}
