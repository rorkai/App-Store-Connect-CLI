package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunNetworkFailureIsTransportErrorWithHint(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "apps list", args: []string{"apps", "list"}},
		{name: "app-events localization lookup", args: []string{"app-events", "screenshots", "list", "--event-id", "event-1"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_MAX_RETRIES", "0")

			server := httptest.NewServer(http.NotFoundHandler())
			server.Close()
			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			_, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "4.0.0"); code != ExitError {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
				}
			})

			if !strings.Contains(stderr, "connection refused") || !strings.Contains(stderr, "Hint: Check your network connection") {
				t.Fatalf("stderr = %q, want the dial error and a network hint", stderr)
			}
			if gotContext.OutcomeKind != telemetry.OutcomeTransportError || gotContext.FailureStage != telemetry.FailureStageRequest {
				t.Fatalf("telemetry context = %+v, want transport_error at request stage", gotContext)
			}

			stdout, jsonStderr := captureCommandOutput(t, func() {
				args := append([]string{"--error-format", "json"}, test.args...)
				if code := Run(args, "4.0.0"); code != ExitError {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitError)
				}
			})
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal([]byte(jsonStderr), &envelope); err != nil {
				t.Fatalf("decode JSON stderr %q: %v", jsonStderr, err)
			}
			failure := envelope.Error
			if stdout != "" || failure.Type != "request_failed" || failure.ExitCode != ExitError || failure.HTTPStatus != 0 {
				t.Fatalf("stdout = %q, JSON error = %+v", stdout, failure)
			}
			if !strings.Contains(failure.Hint, "Check your network connection and proxy settings (HTTPS_PROXY)") ||
				!strings.Contains(failure.Hint, "Verify the outcome of any write before retrying") ||
				strings.Contains(jsonStderr, "connection refused") {
				t.Fatalf("JSON stderr = %q, want safe network recovery guidance", jsonStderr)
			}
		})
	}
}

func TestRunUnansweredWriteReportsUnknownOutcome(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_MAX_RETRIES", "0")
	dropConnection := func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		_ = conn.Close()
	}
	tests := []struct {
		name        string
		connects    bool
		wantHint    string
		wantMessage string
	}{
		{"connection closed after the request", true, "it may already be applied. Check the current state before retrying", "The write outcome is unknown; the provider may have applied the change."},
		{"connection refused", false, "Check your network connection and proxy settings", "The provider did not answer the request."},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(dropConnection))
			t.Cleanup(server.Close)
			if !test.connects {
				server.Close()
			}
			client := newHTTPStatusTestClient(t, server.URL)
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			args := []string{"devices", "update", "--id", "device-1", "--status", "DISABLED"}

			var stderr strings.Builder
			d.IO.ErrOut = &stderr
			if code := RunWithDeps(args, "test-version", d); code != ExitError || !strings.Contains(stderr.String(), test.wantHint) {
				t.Fatalf("exit code = %d, stderr = %q, want hint %q", code, stderr.String(), test.wantHint)
			}
			failure := checkRunJSONRuntimeHint(t, d, args, ExitError, "request_failed", 0, nil, []string{"device-1"})
			if failure.Message != test.wantMessage {
				t.Errorf("JSON message = %q, want %q", failure.Message, test.wantMessage)
			}
		})
	}
}
