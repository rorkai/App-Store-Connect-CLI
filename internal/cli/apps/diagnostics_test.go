package apps

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"net/http"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestPublicRankPlatformDiagnostics(t *testing.T) {
	for _, tt := range []struct {
		platform string
		code     shared.DiagnosticCode
	}{
		{"", shared.DiagnosticRequiredInputMissing},
		{"unsupported", shared.DiagnosticInvalidInput},
	} {
		d, _ := newAppsTestDeps()
		args := []string{"--app", "123", "--term", "sample"}
		if tt.platform != "" {
			args = append(args, "--platform", tt.platform)
		}
		err := newAppsPublicRankCommand(d).ParseAndRun(context.Background(), args)
		diagnostic, ok := shared.DiagnosticFromError(err)
		if !errors.Is(err, flag.ErrHelp) || !ok || diagnostic.Code != tt.code || diagnostic.Parameter != "--platform" {
			t.Errorf("platform %q: error %v, diagnostic %+v, want %s for --platform", tt.platform, err, diagnostic, tt.code)
		}
	}
}

func TestAppsMissingRequiredInputExposesStructuredDiagnostic(t *testing.T) {
	d, _ := newAppsTestDeps()
	err := newAppsGetCommand(d).ParseAndRun(context.Background(), nil)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("error = %v, want flag.ErrHelp contract", err)
	}

	diagnostic, ok := shared.DiagnosticFromError(err)
	if !ok {
		t.Fatalf("DiagnosticFromError(%v) did not find metadata", err)
	}
	if diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != "--id" {
		t.Fatalf("diagnostic = %+v, want required_input_missing for --id", diagnostic)
	}
}

func TestAppsViewFieldsAndIncludeExposeDiagnosticsAndJSONHints(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	for _, test := range []struct {
		name      string
		cmd       func(*shared.Deps) *ffcli.Command
		args      []string
		wantParam string
		wantErr   string
		wantHint  string
	}{
		{"view invalid --fields", newAppsGetCommand, []string{"--id", "100000001", "--fields", "BAD"}, "--fields", "--fields must be one of:", "isOrEverWasMadeForKids"},
		{"view empty --fields", newAppsGetCommand, []string{"--id", "100000001", "--fields", ""}, "--fields", "pass a comma-separated list from:", "streamlinedPurchasingEnabled"},
		{"view invalid --include", newAppsGetCommand, []string{"--id", "100000001", "--include", "BAD"}, "--include", "--include must be one of:", "appStoreVersions"},
		{"list empty --app-info-fields", newAppsListCommand, []string{"--app-info-fields", ""}, "--app-info-fields", "pass a comma-separated list from:", "appStoreState"},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, stderr := newAppsTestDeps()
			err := test.cmd(d).ParseAndRun(context.Background(), test.args)
			diag, ok := shared.DiagnosticFromError(err)
			if !errors.Is(err, flag.ErrHelp) || !ok || diag.Code != shared.DiagnosticInvalidInput || diag.Parameter != test.wantParam {
				t.Fatalf("err=%v diag=%+v (ok=%v), want invalid_input on %s", err, diag, ok, test.wantParam)
			}
			if !strings.Contains(stderr.String(), test.wantErr) || !strings.Contains(shared.JSONRecoveryHint(err), test.wantHint) {
				t.Fatalf("stderr=%q hint=%q, want %q / %q", stderr.String(), shared.JSONRecoveryHint(err), test.wantErr, test.wantHint)
			}
		})
	}
}

func TestAppsViewAllowsOpenAPIAttributeFields(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	var gotFields string
	client := newAppInfoTestClient(t, appInfoRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/100000001" {
			t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
		}
		gotFields = req.URL.Query().Get("fields[apps]")
		return appInfoJSONResponse(http.StatusOK, `{"data":{"type":"apps","id":"100000001","attributes":{"name":"Example","isOrEverWasMadeForKids":false,"streamlinedPurchasingEnabled":true}}}`), nil
	}))
	var stdout, stderr bytes.Buffer
	d := shared.DefaultDeps()
	d.IO = &shared.IO{Out: &stdout, ErrOut: &stderr}
	d.Client = func() (*asc.Client, error) { return client, nil }

	err := newAppsGetCommand(d).ParseAndRun(context.Background(), []string{
		"--id", "100000001",
		"--fields", "name,isOrEverWasMadeForKids,streamlinedPurchasingEnabled",
		"--output", "json",
	})
	if err != nil || stderr.Len() != 0 {
		t.Fatalf("err = %v stderr = %q", err, stderr.String())
	}
	if gotFields != "name,isOrEverWasMadeForKids,streamlinedPurchasingEnabled" {
		t.Fatalf("fields[apps] = %q, want name,isOrEverWasMadeForKids,streamlinedPurchasingEnabled", gotFields)
	}
	if !strings.Contains(stdout.String(), `"isOrEverWasMadeForKids":false`) || !strings.Contains(stdout.String(), `"streamlinedPurchasingEnabled":true`) {
		t.Fatalf("stdout = %q, want preserved sparse attributes", stdout.String())
	}
}
