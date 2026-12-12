package apps

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"net/http"
	"strings"
	"testing"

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

func TestAppsViewEmptyFieldsListsAllowedValuesInJSONHint(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	d, stderr := newAppsTestDeps()

	err := newAppsGetCommand(d).ParseAndRun(context.Background(), []string{"--id", "100000001", "--fields", ""})
	diag, ok := shared.DiagnosticFromError(err)
	if !errors.Is(err, flag.ErrHelp) || !ok || diag.Code != shared.DiagnosticInvalidInput || diag.Parameter != "--fields" {
		t.Fatalf("err=%v diag=%+v (ok=%v), want invalid_input on --fields", err, diag, ok)
	}
	if got, _, _ := strings.Cut(stderr.String(), "\n"); got != "Error: --fields must not be empty" {
		t.Fatalf("stderr first line = %q, want main's text", got)
	}
	if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, strings.Join(appAttributeFields, ", ")) {
		t.Fatalf("JSONRecoveryHint = %q, want every allowed --fields value", hint)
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
