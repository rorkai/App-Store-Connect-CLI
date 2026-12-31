package pricing

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestPricingScheduleCreateInvalidInputExposesStructuredDiagnostics(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name       string
		args       []string
		wantError  string
		wantStderr string
		wantUsage  bool
		wantCode   shared.DiagnosticCode
		wantParam  string
	}{
		{
			name:       "no price selection",
			args:       []string{"--app", "APP", "--base-territory", "USA", "--start-date", "2024-03-01"},
			wantStderr: "Error: one of --price-point, --tier, --price, or --free is required\n",
			wantUsage:  true,
			wantCode:   shared.DiagnosticRequiredInputMissing,
			wantParam:  "",
		},
		{
			name:       "conflicting price selection",
			args:       []string{"--app", "APP", "--price-point", "PP", "--price", "0.99", "--base-territory", "USA", "--start-date", "2024-03-01"},
			wantStderr: "Error: --price-point, --tier, --price, and --free are mutually exclusive\n",
			wantUsage:  true,
			wantCode:   shared.DiagnosticConflictingInput,
			wantParam:  "",
		},
		{
			name:       "negative tier",
			args:       []string{"--app", "APP", "--tier", "-1", "--base-territory", "USA", "--start-date", "2024-03-01"},
			wantStderr: "Error: --tier must be a positive integer\n",
			wantUsage:  true,
			wantCode:   shared.DiagnosticInvalidInput,
			wantParam:  "--tier",
		},
		{
			name:       "non numeric price",
			args:       []string{"--app", "APP", "--price", "abc", "--base-territory", "USA", "--start-date", "2024-03-01"},
			wantStderr: "Error: --price must be a number\n",
			wantUsage:  true,
			wantCode:   shared.DiagnosticInvalidInput,
			wantParam:  "--price",
		},
		{
			name:       "unmappable base territory",
			args:       []string{"--app", "APP", "--price-point", "PP", "--base-territory", "Neverland", "--start-date", "2024-03-01"},
			wantError:  "--base-territory: territory \"Neverland\" could not be mapped to an App Store Connect territory ID; use a three-letter ID such as USA, a two-letter code such as US, or the exact English country name, and list territories with: asc pricing territories list --paginate",
			wantStderr: "Error: --base-territory: territory \"Neverland\" could not be mapped to an App Store Connect territory ID; use a three-letter ID such as USA, a two-letter code such as US, or the exact English country name, and list territories with: asc pricing territories list --paginate\n",
			wantUsage:  true,
			wantCode:   shared.DiagnosticInvalidInput,
			wantParam:  "--base-territory",
		},
		{
			name:       "malformed start date",
			args:       []string{"--app", "APP", "--price-point", "PP", "--base-territory", "USA", "--start-date", "03-01-2024"},
			wantError:  "--start-date must be in YYYY-MM-DD format",
			wantStderr: "Error: --start-date must be in YYYY-MM-DD format\n",
			wantUsage:  true,
			wantCode:   shared.DiagnosticInvalidInput,
			wantParam:  "--start-date",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d, stdout, stderrBuf := newTestDeps(nil)
			command := newPricingScheduleCreateCommand(d)
			if err := command.FlagSet.Parse(test.args); err != nil {
				t.Fatalf("parse flags: %v", err)
			}

			err := command.Exec(context.Background(), nil)
			stderr := stderrBuf.String()
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdout.String())
			}
			if err == nil {
				t.Fatal("expected error")
			}
			if test.wantError != "" && err.Error() != test.wantError {
				t.Fatalf("error = %q, want %q", err, test.wantError)
			}
			if test.wantStderr != "" && stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if got := errors.Is(err, flag.ErrHelp); got != test.wantUsage {
				t.Fatalf("errors.Is(err, flag.ErrHelp) = %t, want %t", got, test.wantUsage)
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

type pricingDiagRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn pricingDiagRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestPricingAvailabilityTerritoryAvailabilitiesNotFoundRecovery(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal test key: %v", err)
	}
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write test key: %v", err)
	}
	client, err := asc.NewClientWithHTTPClient("KEY_ID", "ISSUER_ID", keyPath, &http.Client{
		Transport: pricingDiagRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/123456789/appAvailabilityV2" {
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			}
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'appAvailabilities' for app '123456789'"}]}`)),
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("new test client: %v", err)
	}

	d := shared.DefaultDeps()
	var stdout, stderr bytes.Buffer
	d.Client = func() (*asc.Client, error) { return client, nil }
	d.IO = &shared.IO{Out: &stdout, ErrOut: &stderr}
	cmd := newPricingAvailabilityTerritoryAvailabilitiesCommand(d)
	if err := cmd.FlagSet.Parse([]string{"--app", "123456789"}); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	err = cmd.Exec(context.Background(), nil)
	if !asc.IsNotFound(err) {
		t.Fatalf("expected NotFound error, got %v", err)
	}
	diag, ok := shared.DiagnosticFromError(err)
	if !ok || diag.Code != shared.DiagnosticResourceNotFound || diag.Parameter != "--app" {
		t.Fatalf("diagnostic = %+v (ok=%v), want resource_not_found on --app", diag, ok)
	}
	const want = "App APP_ID has no availability yet. Create it with asc pricing availability create --app APP_ID --territory TERRITORIES --available true --available-in-new-territories TRUE_OR_FALSE."
	if hint := shared.JSONRecoveryHint(err); hint != want {
		t.Fatalf("JSONRecoveryHint = %q, want %q", hint, want)
	}
}
