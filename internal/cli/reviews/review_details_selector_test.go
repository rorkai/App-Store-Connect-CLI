package reviews

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newReviewDetailsTestClient(t *testing.T, transport http.RoundTripper) func() (*asc.Client, error) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(keyPath, pemBytes, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return func() (*asc.Client, error) {
		return asc.NewClientWithHTTPClient("KEY_ID", "ISSUER_ID", keyPath, &http.Client{Transport: transport})
	}
}

func TestReviewDetailsUpdateByVersionID(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	var patchedPath string
	var patchedNotes string
	transport := reviewRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VER_ID/appStoreReviewDetail":
			return reviewJSONResponse(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-42","attributes":{"notes":"old"}}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreReviewDetails/detail-42":
			patchedPath = req.URL.Path
			var payload struct {
				Data struct {
					Attributes struct {
						Notes string `json:"notes"`
					} `json:"attributes"`
				} `json:"data"`
			}
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				return nil, err
			}
			patchedNotes = payload.Data.Attributes.Notes
			return reviewJSONResponse(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-42","attributes":{"notes":"Updated notes"}}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})

	d, stdout, _ := newReviewTestDeps(newReviewDetailsTestClient(t, transport))
	cmd := newReviewDetailsUpdateCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	err := cmd.ParseAndRun(context.Background(), []string{"--version-id", "VER_ID", "--notes", "Updated notes", "--output", "json"})
	if err != nil {
		t.Fatalf("ParseAndRun() error = %v", err)
	}
	if patchedPath != "/v1/appStoreReviewDetails/detail-42" {
		t.Fatalf("PATCH path = %q, want /v1/appStoreReviewDetails/detail-42", patchedPath)
	}
	if patchedNotes != "Updated notes" {
		t.Fatalf("PATCH notes = %q, want %q", patchedNotes, "Updated notes")
	}
	if !strings.Contains(stdout.String(), `"id":"detail-42"`) {
		t.Fatalf("stdout = %q, want detail-42", stdout.String())
	}
}

func TestReviewDetailsUpdateByVersionIDReusesExistingForDemoCredentials(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	getCount := 0
	patchCount := 0
	transport := reviewRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VER_ID/appStoreReviewDetail":
			getCount++
			return reviewJSONResponse(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-42","attributes":{"demoAccountName":"reviewer@example.com","demoAccountPassword":"secret-password"}}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreReviewDetails/detail-42":
			patchCount++
			return reviewJSONResponse(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-42","attributes":{"demoAccountRequired":true,"demoAccountName":"reviewer@example.com","demoAccountPassword":"secret-password"}}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})

	d, stdout, _ := newReviewTestDeps(newReviewDetailsTestClient(t, transport))
	cmd := newReviewDetailsUpdateCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	err := cmd.ParseAndRun(context.Background(), []string{"--version-id", "VER_ID", "--demo-account-required=true", "--output", "json"})
	if err != nil {
		t.Fatalf("ParseAndRun() error = %v", err)
	}
	if getCount != 1 {
		t.Fatalf("GET count = %d, want 1", getCount)
	}
	if patchCount != 1 {
		t.Fatalf("PATCH count = %d, want 1", patchCount)
	}
	if !strings.Contains(stdout.String(), `"id":"detail-42"`) {
		t.Fatalf("stdout = %q, want detail-42", stdout.String())
	}
}

func TestReviewDetailsUpdateByVersionIDWithAppOwnership(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	var sawVersionOwnership bool
	transport := reviewRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VER_ID":
			sawVersionOwnership = true
			return reviewJSONResponse(http.StatusOK, `{
				"data":{
					"type":"appStoreVersions",
					"id":"VER_ID",
					"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}
				}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VER_ID/appStoreReviewDetail":
			return reviewJSONResponse(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-42","attributes":{"notes":"old"}}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreReviewDetails/detail-42":
			return reviewJSONResponse(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-42","attributes":{"notes":"Scoped notes"}}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})

	d, _, _ := newReviewTestDeps(newReviewDetailsTestClient(t, transport))
	cmd := newReviewDetailsUpdateCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	err := cmd.ParseAndRun(context.Background(), []string{"--app", "123456789", "--version-id", "VER_ID", "--notes", "Scoped notes", "--output", "json"})
	if err != nil {
		t.Fatalf("ParseAndRun() error = %v", err)
	}
	if !sawVersionOwnership {
		t.Fatal("expected version ownership check against --app")
	}
}

func TestReviewDetailsUpdateByVersionIDRejectsMismatchedAppOwnership(t *testing.T) {
	tests := []struct {
		name           string
		envAppID       string
		args           []string
		wantBypassHint bool
	}{
		{
			name:           "explicit --app mismatch",
			envAppID:       "",
			args:           []string{"--app", "123456789", "--version-id", "VER_ID", "--notes", "Scoped notes"},
			wantBypassHint: false,
		},
		{
			name:           "ASC_APP_ID mismatch",
			envAppID:       "123456789",
			args:           []string{"--version-id", "VER_ID", "--notes", "Scoped notes"},
			wantBypassHint: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", tc.envAppID)

			transport := reviewRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VER_ID" {
					return reviewJSONResponse(http.StatusOK, `{
						"data":{
							"type":"appStoreVersions",
							"id":"VER_ID",
							"relationships":{"app":{"data":{"type":"apps","id":"999999999"}}}
						}
					}`)
				}
				return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			})

			d, _, _ := newReviewTestDeps(newReviewDetailsTestClient(t, transport))
			cmd := newReviewDetailsUpdateCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			err := cmd.ParseAndRun(context.Background(), tc.args)
			if err == nil {
				t.Fatal("expected ownership mismatch error, got nil")
			}
			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok || diagnostic.Parameter != "--version-id" {
				t.Fatalf("diagnostic = %+v (ok=%v), want parameter --version-id", diagnostic, ok)
			}
			hasHint := strings.Contains(err.Error(), "For an intentional standalone ID, set ASC_APP_ID=")
			if hasHint != tc.wantBypassHint {
				t.Fatalf("error = %q, wantBypassHint = %v", err.Error(), tc.wantBypassHint)
			}
		})
	}
}

func TestReviewDetailsUpdateConflictingSelectors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name      string
		args      []string
		wantParam string
		wantErr   string
	}{
		{
			name:      "id and version-id",
			args:      []string{"--id", "DETAIL_ID", "--version-id", "VER_ID", "--notes", "hi"},
			wantParam: "--version-id",
			wantErr:   "--id and --version-id are mutually exclusive",
		},
		{
			name:      "id and app",
			args:      []string{"--id", "DETAIL_ID", "--app", "123456789", "--notes", "hi"},
			wantParam: "--app",
			wantErr:   "--app",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, _, stderr := newReviewTestDeps(nil)
			cmd := newReviewDetailsUpdateCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			err := cmd.ParseAndRun(context.Background(), tc.args)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("error = %v, want flag.ErrHelp", err)
			}
			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok {
				t.Fatal("expected structured diagnostic")
			}
			if diagnostic.Code != shared.DiagnosticConflictingInput || diagnostic.Parameter != tc.wantParam {
				t.Fatalf("diagnostic = %+v, want code %q param %q", diagnostic, shared.DiagnosticConflictingInput, tc.wantParam)
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.wantErr)
			}
		})
	}
}
