package web

import (
	"context"
	"errors"
	"flag"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestWebAnalyticsMissingInputs(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", t.TempDir()+"/config.json")
	for _, tt := range []struct {
		args    []string
		missing string
	}{
		{nil, "--app"},
		{[]string{"--app", "123"}, "--start"},
		{[]string{"--app", "123", "--start", "2026-01-01"}, "--end"},
	} {
		t.Run(tt.missing, func(t *testing.T) {
			d, _, stderr := newWebTestDeps()
			err := newWebAnalyticsSubscriptionsCommand(d).ParseAndRun(context.Background(), tt.args)
			diagnostic, ok := shared.DiagnosticFromError(err)
			if !errors.Is(err, flag.ErrHelp) || !ok || diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != tt.missing {
				t.Fatalf("expected missing %s, got %v (%+v)", tt.missing, err, diagnostic)
			}
			if !strings.Contains(stderr.String(), tt.missing+" is required") {
				t.Fatalf("missing guidance for %s: %s", tt.missing, stderr.String())
			}
		})
	}
}

func TestWebPrivacyPullMissingAppExposesStructuredDiagnostic(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	var err error
	d, _, depsStderr := newWebTestDeps()
	stderr := runWithWebTestDepsStderr(depsStderr, func() {
		err = newWebPrivacyPullCommand(d).ParseAndRun(context.Background(), nil)
	})

	if err == nil {
		t.Fatal("expected error")
	}
	if want := "Error: --app is required (or set ASC_APP_ID)\n"; !strings.HasPrefix(stderr, want) {
		t.Fatalf("stderr = %q, want prefix %q", stderr, want)
	}
	if got, want := err.Error(), "--app is required (or set ASC_APP_ID)"; got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("error = %v, want flag.ErrHelp usage contract", err)
	}
	if kind := shared.ClassifyUsageError(err); kind != shared.UsageErrorMissingRequired {
		t.Fatalf("usage kind = %q, want %q", kind, shared.UsageErrorMissingRequired)
	}

	diagnostic, ok := shared.DiagnosticFromError(err)
	if !ok {
		t.Fatalf("DiagnosticFromError(%v) found no metadata", err)
	}
	if diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != "--app" {
		t.Fatalf("diagnostic = %+v, want required_input_missing for --app", diagnostic)
	}
}

func TestWebAppsCreateMissingRequiredInputExposesStructuredDiagnostics(t *testing.T) {
	tests := []struct {
		name       string
		run        func(d *shared.Deps) error
		wantError  string
		wantStderr string
		wantParam  string
	}{
		{
			name: "every create flag missing",
			run: func(d *shared.Deps) error {
				return RunAppsCreate(context.Background(), d, AppsCreateRunOptions{})
			},
			wantError:  "missing required flags: --name, --bundle-id, --sku",
			wantStderr: "Error: missing required flags: --name, --bundle-id, --sku\n",
			wantParam:  "",
		},
		{
			name: "only sku missing",
			run: func(d *shared.Deps) error {
				return RunAppsCreate(context.Background(), d, AppsCreateRunOptions{
					Name:     "My App",
					BundleID: "com.example.app",
				})
			},
			wantError:  "missing required flags: --sku",
			wantStderr: "Error: missing required flags: --sku\n",
			wantParam:  "--sku",
		},
		{
			name: "only name missing",
			run: func(d *shared.Deps) error {
				return RunAppsCreate(context.Background(), d, AppsCreateRunOptions{
					BundleID: "com.example.app",
					SKU:      "MYAPP123",
				})
			},
			wantError:  "missing required flags: --name",
			wantStderr: "Error: missing required flags: --name\n",
			wantParam:  "--name",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d, depsStdout, depsStderr := newWebTestDeps()
			var err error
			_, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
				err = test.run(d)
			})
			if err == nil {
				t.Fatal("expected error")
			}
			if err.Error() != test.wantError {
				t.Fatalf("error = %q, want %q", err, test.wantError)
			}
			if stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("error = %v, want flag.ErrHelp usage contract", err)
			}
			if kind := shared.ClassifyUsageError(err); kind != shared.UsageErrorMissingRequired {
				t.Fatalf("usage kind = %q, want %q", kind, shared.UsageErrorMissingRequired)
			}

			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok {
				t.Fatalf("DiagnosticFromError(%v) found no metadata", err)
			}
			if diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != test.wantParam {
				t.Fatalf("diagnostic = %+v, want required_input_missing for %q", diagnostic, test.wantParam)
			}
		})
	}
}

func TestWebReviewShowInvalidInputExposesStructuredDiagnostics(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	tests := []struct {
		name       string
		args       []string
		wantError  string
		wantStderr string
		wantCode   shared.DiagnosticCode
		wantParam  string
	}{
		{
			name:       "missing app",
			args:       nil,
			wantError:  "--app is required (or set ASC_APP_ID)",
			wantStderr: "Error: --app is required (or set ASC_APP_ID)\n",
			wantCode:   shared.DiagnosticRequiredInputMissing,
			wantParam:  "--app",
		},
		{
			name:       "malformed pattern",
			args:       []string{"--app", "123456789", "--pattern", "[a-"},
			wantError:  "--pattern is invalid: syntax error in pattern",
			wantStderr: "Error: --pattern is invalid: syntax error in pattern\n",
			wantCode:   shared.DiagnosticInvalidInput,
			wantParam:  "--pattern",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d, _, depsStderr := newWebTestDeps()
			command := newWebReviewShowCommand(d)
			if err := command.FlagSet.Parse(test.args); err != nil {
				t.Fatalf("parse flags: %v", err)
			}

			var err error
			stderr := runWithWebTestDepsStderr(depsStderr, func() {
				err = command.Exec(context.Background(), nil)
			})
			if err == nil {
				t.Fatal("expected error")
			}
			if err.Error() != test.wantError {
				t.Fatalf("error = %q, want %q", err, test.wantError)
			}
			if stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("error = %v, want flag.ErrHelp usage contract", err)
			}

			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok {
				t.Fatalf("DiagnosticFromError(%v) found no metadata", err)
			}
			if diagnostic.Code != test.wantCode || diagnostic.Parameter != test.wantParam {
				t.Fatalf("diagnostic = %+v, want code %q parameter %q", diagnostic, test.wantCode, test.wantParam)
			}
		})
	}
}

func TestChooseSubmissionForShowUnknownSubmissionExposesStructuredDiagnostic(t *testing.T) {
	for name, submissions := range map[string][]webcore.ReviewSubmission{
		"other submission": {{ID: "submission-1", State: "COMPLETE"}},
		"no submissions":   nil,
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := chooseSubmissionForShow(submissions, "submission-404")
			if err == nil {
				t.Fatal("expected error")
			}
			if want := "submission \"submission-404\" was not found for this app"; err.Error() != want {
				t.Fatalf("error = %q, want %q", err, want)
			}
			if errors.Is(err, flag.ErrHelp) {
				t.Fatalf("error = %v, want non-usage failure contract", err)
			}

			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok {
				t.Fatalf("DiagnosticFromError(%v) found no metadata", err)
			}
			if diagnostic.Code != shared.DiagnosticResourceNotFound || diagnostic.Parameter != "--submission" {
				t.Fatalf("diagnostic = %+v, want resource_not_found for --submission", diagnostic)
			}
		})
	}
}

func TestWebCommandsRejectNegativeProviderIDBeforeResolvingSession(t *testing.T) {
	for _, name := range []string{"auth login", "privacy pull"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("ASC_WEB_2FA_METHOD", "")
			t.Setenv("ASC_WEB_2FA_PHONE_ID", "")
			var resolutions int
			t.Cleanup(SetResolveWebSession(func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
				resolutions++
				return nil, "", errors.New("session resolution was reached")
			}))
			var err error
			d, _, depsStderr := newWebTestDeps()
			stderr := runWithWebTestDepsStderr(depsStderr, func() {
				if name == "auth login" {
					err = newWebAuthLoginCommand(d).ParseAndRun(context.Background(), []string{"--provider-id=-1"})
				} else {
					err = newWebPrivacyPullCommand(d).ParseAndRun(context.Background(), []string{"--app", "123456789", "--provider-id=-1"})
				}
			})
			if resolutions != 0 {
				t.Errorf("session resolver called %d times, want none", resolutions)
			}
			if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "--provider-id must be non-negative") {
				t.Errorf("err=%v stderr=%q, want invalid provider ID usage error", err, stderr)
			}
			diagnostic, _ := shared.DiagnosticFromError(err)
			if diagnostic.Code != shared.DiagnosticInvalidInput || diagnostic.Parameter != "--provider-id" {
				t.Errorf("diagnostic = %+v, want invalid_input for --provider-id", diagnostic)
			}
		})
	}
}
