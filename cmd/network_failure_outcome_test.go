package cmd

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// Catches a failure that names no cause or next step: an answer that is not
// JSON, and a file that Apple's upload storage does not confirm.
func TestRunRefusedOrUnreadableAnswerSaysWhatToDo(t *testing.T) {
	artifact := filepath.Join(t.TempDir(), "App.zip")
	if err := os.WriteFile(artifact, []byte("PK\x03\x04"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The empty App.zip is refused, so only the given name works.
	t.Chdir(t.TempDir())
	for path, content := range map[string]string{" App.zip": "PK\x03\x04", "App.zip": "", "Other.zip": "PK\x03\x04"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const submission = `{"data":{"type":"newSubmissions","id":"2efe2717-52ef-43a5-96dc-0797e4ca1041","attributes":{"awsAccessKeyId":"A","awsSecretAccessKey":"B","awsSessionToken":"C","bucket":"bucket","object":"object"}}}`
	submit := []string{"notarization", "submit", "--file", artifact}
	for _, test := range []struct {
		name, answer, wantStderr, wantType, wantJSONHint string
		args                                             []string
		uploadErr                                        error
	}{
		{
			name: "read answered by a web page", answer: "<html>", args: []string{"apps", "list"},
			wantStderr: "invalid character '<' looking for beginning of value\nHint: The answer was cut short or was not in the expected format.",
			wantType:   "request_failed", wantJSONHint: "Try again later.",
		},
		{
			name: "notarization answered by a web page", answer: "<html>", args: submit,
			wantStderr: "invalid character '<' looking for beginning of value\nHint: App Store Connect accepted this change but its reply could not be read",
			wantType:   "request_failed", wantJSONHint: "Verify the current state",
		},
		{
			name: "notarization file not confirmed", answer: submission, args: append([]string{"--strict-auth"}, submit...),
			wantStderr: "S3 upload failed with status 503: Service Unavailable\nHint: Apple's upload storage did not confirm the file. Check asc --strict-auth notarization status --id 2efe2717-52ef-43a5-96dc-0797e4ca1041 before",
			wantType:   "command_failed", wantJSONHint: "asc notarization list before submitting",
		},
		{
			name: "connection lost during the upload", answer: submission, uploadErr: errors.New("connection reset by peer"),
			args:       []string{"notarization", "submit", "--file", " App.zip"},
			wantStderr: "Hint: Apple's upload storage did not confirm the file. Check asc notarization status --id 2efe2717-52ef-43a5-96dc-0797e4ca1041 before",
			wantType:   "request_failed", wantJSONHint: "asc notarization list before submitting",
		},
		{
			name: "notarization without a submission ID", answer: `{"data":{}}`, args: append([]string{"--strict-auth"}, submit...),
			wantStderr: "no submission ID, so nothing was uploaded\nHint: Apple may have created the submission. Check asc --strict-auth notarization list before",
			wantType:   "command_failed", wantJSONHint: "Check asc notarization list before",
		},
		{
			name: "notarization of a file whose exact name is missing", answer: submission, args: []string{"notarization", "submit", "--file", " Other.zip"},
			wantStderr: " Other.zip: ",
			wantType:   "file_not_found",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupBuildFailureOutcomeTest(t, func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodPut && test.uploadErr != nil {
					return nil, test.uploadErr
				}
				if req.Method == http.MethodPut {
					return buildFailureJSONResponse(http.StatusServiceUnavailable, "")
				}
				return buildFailureJSONResponse(http.StatusOK, test.answer)
			})
			_, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "4.0.0"); code != ExitError {
					t.Errorf("exit code = %d, want %d", code, ExitError)
				}
			})
			if !strings.Contains(stderr, test.wantStderr) {
				t.Errorf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			_, stderr = captureCommandOutput(t, func() {
				Run(append([]string{"--error-format", "json"}, test.args...), "4.0.0")
			})
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("decode JSON stderr %q: %v", stderr, err)
			}
			if envelope.Error.Type != test.wantType || !strings.Contains(envelope.Error.Hint, test.wantJSONHint) {
				t.Errorf("JSON error = %+v, want type %q and hint %q", envelope.Error, test.wantType, test.wantJSONHint)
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
		{"connection refused", false, "Check your network connection and proxy settings", "The request got no answer."},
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
