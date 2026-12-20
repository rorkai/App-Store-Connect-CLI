package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunBuildsAddGroupsUnprocessableIsExpectedNegativeOutcome(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_APP_ID", "")

	postCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1/app":
			fmt.Fprint(w, `{"data":{"type":"apps","id":"app-1"}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/betaGroups":
			fmt.Fprint(w, `{"data":[{"type":"betaGroups","id":"group-external","attributes":{"name":"External QA","isInternalGroup":false}}]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/builds/build-1/relationships/betaGroups":
			postCount++
			w.WriteHeader(http.StatusUnprocessableEntity)
			fmt.Fprint(w, `{"errors":[{"status":"422","code":"STATE_ERROR.ENTITY_STATE_INVALID","title":"The request cannot be fulfilled","detail":"This build cannot be added to the requested beta group."}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1":
			fmt.Fprint(w, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID","expired":false,"buildAudienceType":"APP_STORE_ELIGIBLE","usesNonExemptEncryption":false}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1/buildBetaDetail":
			fmt.Fprint(w, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"externalBuildState":"READY_FOR_BETA_TESTING"}}}`)
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
		}
	}))
	defer server.Close()

	client := newHTTPStatusTestClient(t, server.URL)
	t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) {
		return client, nil
	}))

	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
	var gotExitCode int
	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
		gotExitCode = exitCode
		gotContext = eventContext
	}

	wantExit := HTTPStatusToExitCode(http.StatusUnprocessableEntity)
	_, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{
			"builds", "add-groups",
			"--build-id", "build-1",
			"--group", "group-external",
		}, "4.0.0"); code != wantExit {
			t.Fatalf("Run() exit code = %d, want %d", code, wantExit)
		}
	})

	if postCount != 1 {
		t.Fatalf("expected one beta-group POST, got %d", postCount)
	}
	if !strings.Contains(stderr, "This build cannot be added to the requested beta group.") ||
		!strings.Contains(stderr, "Current build state: processingState=VALID") {
		t.Fatalf("stderr = %q, want Apple detail and current state", stderr)
	}
	if gotExitCode != wantExit || gotContext.OutcomeKind != telemetry.OutcomeExpectedNegative {
		t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
	}
	if gotContext.HTTPStatus != http.StatusUnprocessableEntity ||
		gotContext.DiagnosticCode != string(shared.DiagnosticStateNotReady) {
		t.Fatalf("unexpected diagnostic context: %+v", gotContext)
	}
	if gotContext.APIMethod != http.MethodPost || gotContext.APIPath != "/v1/builds/build-1/relationships/betaGroups" ||
		gotContext.APIErrorCode != "STATE_ERROR.ENTITY_STATE_INVALID" {
		t.Fatalf("rejected request context = %q %q %q", gotContext.APIMethod, gotContext.APIPath, gotContext.APIErrorCode)
	}
	t.Setenv("ASC_TELEMETRY_EPHEMERAL", "1")
	ev, ok := telemetry.BuildEventWithContext("asc builds add-groups", "4.0.0", time.Second, gotExitCode, gotContext)
	if !ok {
		t.Fatal("BuildEventWithContext() returned ok=false, want true")
	}
	if ev.OutcomeKind != telemetry.OutcomeExpectedNegative {
		t.Fatalf("BuildEventWithContext() OutcomeKind = %q, want %q", ev.OutcomeKind, telemetry.OutcomeExpectedNegative)
	}
	if ev.HTTPStatus == nil || *ev.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("BuildEventWithContext() HTTPStatus = %v, want %d", ev.HTTPStatus, http.StatusUnprocessableEntity)
	}
	if ev.DiagnosticCode == nil || *ev.DiagnosticCode != string(shared.DiagnosticStateNotReady) {
		t.Fatalf("BuildEventWithContext() DiagnosticCode = %v, want %q", ev.DiagnosticCode, shared.DiagnosticStateNotReady)
	}
}

func TestRunBuildsAddGroupsPreflightIsExpectedNegativeWithoutPost(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_APP_ID", "")

	postCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1/app":
			fmt.Fprint(w, `{"data":{"type":"apps","id":"app-1"}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/betaGroups":
			fmt.Fprint(w, `{"data":[{"type":"betaGroups","id":"group-external","attributes":{"name":"External QA","isInternalGroup":false}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1":
			fmt.Fprint(w, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"PROCESSING","expired":false}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1/buildBetaDetail":
			fmt.Fprint(w, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"externalBuildState":"PROCESSING"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/builds/build-1/relationships/betaGroups":
			postCount++
			t.Fatalf("unexpected beta-group POST during processing preflight")
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	}))
	defer server.Close()

	client := newHTTPStatusTestClient(t, server.URL)
	t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

	originalEmitTelemetry := emitTelemetry
	t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
	var gotExitCode int
	var gotContext telemetry.EventContext
	emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
		gotExitCode = exitCode
		gotContext = eventContext
	}

	_, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{
			"builds", "add-groups",
			"--build-id", "build-1",
			"--group", "group-external",
		}, "4.0.0"); code != ExitError {
			t.Fatalf("Run() exit code = %d, want validation exit %d", code, ExitError)
		}
	})

	if postCount != 0 {
		t.Fatalf("expected no beta-group POST, got %d", postCount)
	}
	if !strings.Contains(stderr, "processingState PROCESSING") {
		t.Fatalf("stderr = %q, want processing precondition", stderr)
	}
	if gotExitCode != ExitError || gotContext.OutcomeKind != telemetry.OutcomeExpectedNegative || gotContext.DiagnosticCode != string(shared.DiagnosticStateNotReady) {
		t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
	}
	if gotContext.APIMethod != "" || gotContext.APIPath != "" || gotContext.APIErrorCode != "" {
		t.Fatalf("a failure before any request was rejected carries %q %q %q", gotContext.APIMethod, gotContext.APIPath, gotContext.APIErrorCode)
	}
}
