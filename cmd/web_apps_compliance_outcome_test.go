package cmd

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	webcmd "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestRunWebAppsComplianceSetRefusalsAreTyped(t *testing.T) {
	const (
		open  = `{"data":[{"id":"req-sec","formName":"SECURITYASF395E","status":"PENDING_COLLECT"}]}`
		label = `{"constraints":{"sec-q":{"presentation":{"label":"PPM.compliance.form.SECURITYASF395E.field.doesyourap2852f.label"},"validation":{"editable":true}}}}`
	)
	evidence := filepath.Join(t.TempDir(), "evidence.pdf")
	if err := os.WriteFile(evidence, []byte("pdf"), 0o600); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notes, []byte("notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name         string
		requirements string
		form         string
		args         []string
		wantCode     int
		want         []string
	}{
		{
			name:         "app has no such requirement",
			requirements: `{"data":[]}`,
			args:         []string{"--declared", "false", "--confirm"},
			wantCode:     ExitNotFound,
			want:         []string{`"type":"resource_not_found"`, "asc web apps compliance list --app"},
		},
		{
			name:         "answer is being verified",
			requirements: strings.Replace(open, "PENDING_COLLECT", "COLLECTED_VERIFY_PENDING", 1),
			args:         []string{"--declared", "false", "--confirm"},
			wantCode:     ExitError,
			want:         []string{`"type":"state_not_ready"`, "asc web apps compliance list --app"},
		},
		{
			name:         "form is not editable",
			requirements: open,
			form:         strings.Replace(label, "true", "false", 1),
			args:         []string{"--declared", "false", "--confirm"},
			wantCode:     ExitError,
			want:         []string{`"type":"state_not_ready"`},
		},
		{
			name:         "form asks something new",
			requirements: open,
			form:         strings.Replace(label, "doesyourap2852f", "anewquestion1", 1),
			args:         []string{"--declared", "false", "--confirm"},
			wantCode:     ExitError,
			want:         []string{`"type":"request_failed"`, "Nothing was saved. Answer this requirement"},
		},
		{
			name:         "evidence type is not accepted",
			requirements: open,
			args:         []string{"--declared", "true", "--proof", evidence, "--report", notes, "--dry-run"},
			wantCode:     ExitError,
			want:         []string{`"type":"file_invalid_format"`, "--report"},
		},
		{
			name:     "evidence file is missing",
			args:     []string{"--declared", "true", "--proof", evidence + ".missing", "--report", evidence, "--dry-run"},
			wantCode: ExitError,
			want:     []string{`"type":"file_not_found"`},
		},
		{
			name:         "requirements are undecodable",
			requirements: `<html>`,
			args:         []string{"--declared", "false", "--confirm"},
			wantCode:     ExitError,
			want:         []string{`"type":"request_failed"`, "response could not be read"},
		},
	}

	// The command registers for interrupts; the first registration in the
	// process must happen outside the synctest bubble.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	signal.Stop(signals)

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_TIMEOUT", "")
			t.Setenv("ASC_TIMEOUT_SECONDS", "")

			restoreSession := webcmd.SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
				return &webcore.AuthSession{PublicProviderID: "account-123", Client: &http.Client{Transport: webAuthImportSessionTransport(func(req *http.Request) (*http.Response, error) {
					const base = "/ppm/compliancerequirements/v1/accounts/account-123"
					body := ""
					switch {
					case req.Method == http.MethodGet && req.URL.Path == base+"/requirements":
						body = test.requirements
					case req.Method == http.MethodPost && req.URL.Path == base+"/entities/1234567890/requirements/req-sec/metadata" && test.form != "":
						body = test.form
					default:
						t.Errorf("unexpected Apple request %s %s", req.Method, req.URL)
						return nil, http.ErrNotSupported
					}
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
				})}}, "cache", nil
			})
			t.Cleanup(restoreSession)

			args := append([]string{"--error-format", "json", "web", "apps", "compliance", "set", "--app", "1234567890", "--requirement", "SECURITY_ASSESSMENT"}, test.args...)
			var code int
			_, stderr := captureCommandOutput(t, func() {
				synctest.Test(t, func(*testing.T) { code = Run(args, "7.21.2") })
			})
			if code != test.wantCode {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, test.wantCode, stderr)
			}
			for _, want := range test.want {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want %q", stderr, want)
				}
			}
		})
	}
}
