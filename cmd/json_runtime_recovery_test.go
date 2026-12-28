package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunRuntimeJSONRecovery(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_MAX_RETRIES", "0")
	const private = "private-provider-diagnostic"
	tests := []struct {
		name         string
		args         []string
		method       string
		path         string
		status       int
		providerCode string
		detail       string
		code         int
		kind         string
		message      string
		want         []string
	}{
		{
			name:   "account agreement",
			args:   []string{"apps", "list"},
			method: http.MethodGet, path: "/v1/apps", status: http.StatusForbidden,
			providerCode: "FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED", detail: private,
			code: ExitAuth, kind: "authentication_required",
			want: []string{"Account Holder", "appstoreconnect.apple.com/agreements"},
		},
		{
			name:   "rejected API key",
			args:   []string{"apps", "list"},
			method: http.MethodGet, path: "/v1/apps", status: http.StatusUnauthorized,
			providerCode: "NOT_AUTHORIZED", detail: private,
			code: ExitAuth, kind: "authentication_required",
			want: []string{"revoked", "asc auth status --validate", "asc auth login"},
		},
		{
			name:   "bundle ID in raw app ID",
			args:   []string{"api", "GET", "/v1/apps/com.private.fixture"},
			method: http.MethodGet, path: "/v1/apps/com.private.fixture", status: http.StatusNotFound,
			providerCode: "NOT_FOUND", detail: "There is no resource of type 'apps' with id 'com.private.fixture'.",
			code: ExitNotFound, kind: "resource_not_found",
			want: []string{"numeric", "asc apps list --bundle-id BUNDLE_ID"},
		},
		{
			name:   "raw build trigger",
			args:   []string{"api", "POST", "/v1/ciBuildRuns", "--confirm", "--body", `{"data":{"type":"ciBuildRuns","relationships":{"workflow":{"data":{"type":"ciWorkflows","id":"private-workflow"}}}}}`},
			method: http.MethodPost, path: "/v1/ciBuildRuns", status: http.StatusInternalServerError,
			providerCode: "UNEXPECTED_ERROR", detail: private,
			code: ExitHTTPInternalServer, kind: "request_failed", message: "The Xcode Cloud request failed.",
			want: []string{"may have started", "asc xcode-cloud build-runs list --workflow-id WORKFLOW_ID --sort=-number"},
		},
		{
			name:   "provider outage",
			args:   []string{"apps", "list"},
			method: http.MethodGet, path: "/v1/apps", status: http.StatusServiceUnavailable,
			providerCode: "SERVICE_UNAVAILABLE", detail: private,
			code: ExitHTTPServiceUnavailable, kind: "request_failed",
			want: []string{"asc system-status", "verifying"},
		},
		{
			name:   "poster frame conflict uses command recovery",
			args:   []string{"video-previews", "set-poster-frame", "--id", "private-preview", "--time-code", "00:00:05.000"},
			method: http.MethodPatch, path: "/v1/appPreviews/private-preview", status: http.StatusConflict,
			providerCode: "CONFLICT", detail: private,
			code: ExitConflict, kind: "resource_conflict",
			want: []string{"asc video-previews list --version-localization VERSION_LOCALIZATION_ID", "videoDeliveryState"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := make(chan string, 5)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				requests <- req.Method + " " + req.URL.Path
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.status)
				fmt.Fprintf(w, `{"errors":[{"status":"%d","code":%q,"detail":%q}]}`, test.status, test.providerCode, test.detail)
			}))
			t.Cleanup(server.Close)
			client := newHTTPStatusTestClient(t, server.URL)
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			failure := checkRunJSONRuntimeHint(t, d, test.args, test.code, test.kind, test.status, test.want,
				[]string{private, "com.private.fixture", "private-preview", "private-workflow"})
			if test.message != "" && failure.Message != test.message {
				t.Errorf("message = %q, want %q", failure.Message, test.message)
			}
			if len(requests) != 1 || <-requests != test.method+" "+test.path {
				t.Fatalf("expected exactly one %s %s", test.method, test.path)
			}
		})
	}
}

// A 2xx reply that is not JSON came from the server or a proxy in front of it,
// so it is a request failure, and a write that got one may have applied.
func TestRunUnreadableAPIResponseIsRequestFailure(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_MAX_RETRIES", "0")
	tests := []struct {
		name    string
		args    []string
		message string
		hint    string
	}{
		{"read", []string{"apps", "list"}, "The provider's response could not be read.", "Verify the outcome of any write"},
		{"write", []string{"devices", "update", "--id", "device-1", "--status", "DISABLED"}, "The write outcome is unknown; the provider may have applied the change.", "Verify the current state before retrying the write."},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, "<html>private page</html>")
			}))
			t.Cleanup(server.Close)
			client := newHTTPStatusTestClient(t, server.URL)
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			gotExit, gotContext := captureOutcomeTelemetry(t)

			failure := checkRunJSONRuntimeHint(t, d, test.args, ExitError, "request_failed", 0, []string{test.hint}, []string{"private page"})
			if failure.Message != test.message {
				t.Errorf("message = %q, want %q", failure.Message, test.message)
			}
			assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeTransportError, shared.DiagnosticRequestFailed, "")
		})
	}
}

func TestRunLocalJSONRecovery(t *testing.T) {
	resetReportFlags(t)
	config := filepath.Join(t.TempDir(), "config.json")
	link := filepath.Join(filepath.Dir(config), "private-link")
	if err := os.WriteFile(config, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(config, link); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		clientErr error
		config    string
		code      int
		kind      string
		want      []string
	}{
		{"missing credentials", shared.ErrMissingAuth, config, ExitAuth, "authentication_required", []string{"asc auth login", "ASC_PRIVATE_KEY_PATH"}},
		{"expired bearer token", asc.ErrBearerTokenExpired, config, ExitAuth, "authentication_required", []string{"ASC_BEARER_TOKEN", "holds your private key"}},
		{"symlinked config", nil, link, ExitUsage, "usage_error", []string{"ASC_CONFIG_PATH", "no symlinks"}},
		{"upload deadline", asc.MarkUploadDeadline(context.DeadlineExceeded), config, ExitError, "command_failed", []string{"ASC_UPLOAD_TIMEOUT", "verifying"}},
		{"request deadline", context.DeadlineExceeded, config, ExitError, "command_failed", []string{"ASC_TIMEOUT", "Verify the outcome"}},
		{"retry stopped by deadline after dial failures", fmt.Errorf("retry cancelled: %w", errors.Join(context.DeadlineExceeded, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED})), config, ExitError, "request_failed", []string{"HTTPS_PROXY", "Verify the outcome"}},
		{"local listener cannot start", &net.OpError{Op: "listen", Net: "tcp", Err: syscall.EADDRINUSE}, config, ExitError, "command_failed", nil},
		{"unknown write outcome after a dial failure", &shared.MutationOutcomeUnknownError{Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}, config, ExitError, "request_failed", []string{"Verify the current state"}},
		{"retry cancelled by the user after dial failures", fmt.Errorf("retry cancelled: %w", errors.Join(context.Canceled, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED})), config, ExitError, "command_failed", []string{"Check the command inputs"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", test.config)
			d := shared.DefaultDeps()
			if test.clientErr != nil {
				d.Client = func() (*asc.Client, error) { return nil, test.clientErr }
			}
			checkRunJSONRuntimeHint(t, d, []string{"apps", "list"}, test.code, test.kind, 0, test.want, []string{link})
		})
	}
}

func TestReviewItemIncludeJSONRecovery(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	checkRunJSONRuntimeHint(t, shared.DefaultDeps(),
		[]string{"review", "items-list", "--submission", "S-1", "--include", "appStoreVersion,subscription,subscriptionGroup"},
		ExitUsage, "invalid_input", 0, []string{"--include", "subscriptionVersion", "subscriptionGroupVersion"}, []string{"S-1", "appStoreVersion,subscription,"})
}

func TestBuildGroupConflictJSONRecovery(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	args := []string{"testflight", "groups", "list", "--build-id", "build-sample", "--limit", "10"}
	checkRunJSONRuntimeHint(t, shared.DefaultDeps(), args, ExitUsage, "conflicting_input", 0,
		[]string{"--limit", "--build-id", "all required pages"}, []string{"build-sample", "--global", "--next"})
}

func TestReviewDetailSelectorJSONRecovery(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	for _, command := range []string{"details-get", "details-update"} {
		for _, flag := range []string{"--version-id", "--app"} {
			t.Run(command+"/"+flag, func(t *testing.T) {
				args := []string{"review", command, "--id", "D-1", flag, "100000001"}
				if command == "details-update" {
					args = append(args, "--notes", "synthetic note")
				}
				checkRunJSONRuntimeHint(t, shared.DefaultDeps(), args, ExitUsage, "conflicting_input", 0,
					[]string{"--id", "--version-id", "--app"}, []string{"D-1", "100000001", "synthetic note"})
			})
		}
	}
}

func checkRunJSONRuntimeHint(t *testing.T, d *shared.Deps, args []string, code int, kind string, status int, want, private []string) jsonError {
	t.Helper()
	var stdout, stderr bytes.Buffer
	d.IO.Out, d.IO.ErrOut = &stdout, &stderr
	if got := RunWithDeps(append([]string{"--error-format=json"}, args...), "test-version", d); got != code || stdout.Len() > 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", got, stdout.String(), stderr.String())
	}
	var envelope struct {
		Version int       `json:"schema_version"`
		Error   jsonError `json:"error"`
	}
	if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
		t.Fatalf("decode JSON stderr %q: %v", stderr.String(), err)
	}
	e := envelope.Error
	if envelope.Version != 1 || e.ExitCode != code || e.Type != kind || e.HTTPStatus != status {
		t.Fatalf("unexpected JSON error %+v", envelope)
	}
	for _, token := range want {
		if !strings.Contains(e.Hint, token) {
			t.Errorf("hint %q missing %q", e.Hint, token)
		}
	}
	for _, token := range private {
		if strings.Contains(stderr.String(), token) {
			t.Errorf("private input in JSON stderr %q", stderr.String())
		}
	}
	return e
}
