package localizations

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
	"reflect"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
)

func TestAppInfoAttemptedFieldsKeepsWhitespaceOnlyValues(t *testing.T) {
	got := appInfoAttemptedFields(updateAppInfoParams{
		name:              " ",
		privacyChoicesURL: "\t",
	})

	want := []string{"name", "privacyChoicesUrl"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("appInfoAttemptedFields() = %v, want %v", got, want)
	}
}

func TestVersionAttemptedFieldsKeepsWhitespaceOnlyValues(t *testing.T) {
	got := versionAttemptedFields(updateVersionParams{
		description: " ",
		supportURL:  "\n",
	})

	want := []string{"description", "supportUrl"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("versionAttemptedFields() = %v, want %v", got, want)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func newLocalizationTestClient(t *testing.T, rt http.RoundTripper) *asc.Client {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	keyPath := filepath.Join(t.TempDir(), "AuthKey_TEST.p8")
	if err := os.WriteFile(keyPath, pemBytes, 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	client, err := asc.NewClientWithHTTPClient("KEY123", "ISS456", keyPath, &http.Client{Transport: rt})
	if err != nil {
		t.Fatalf("NewClientWithHTTPClient() error: %v", err)
	}
	return client
}

func runLocalizationsSubcommand(t *testing.T, rt http.RoundTripper, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	var outBuf, errBuf bytes.Buffer
	d := shared.DefaultDeps()
	d.IO.Out = &outBuf
	d.IO.ErrOut = &errBuf
	if rt != nil {
		client := newLocalizationTestClient(t, rt)
		d.Client = func() (*asc.Client, error) { return client, nil }
	}

	root := NewLocalizationsCommand(d)
	root.FlagSet.SetOutput(io.Discard)
	if parseErr := root.Parse(args); parseErr != nil {
		t.Fatalf("Parse(%v) error: %v", args, parseErr)
	}
	err = root.Run(context.Background())
	return outBuf.String(), errBuf.String(), err
}

func jsonHTTPStubResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestLocalizationsListValidationHintsAndAmbiguousAppInfo(t *testing.T) {
	t.Run("text hints on usage errors", func(t *testing.T) {
		tests := []struct {
			name      string
			args      []string
			wantCode  shared.DiagnosticCode
			wantParam string
			wantHints []string
		}{
			{
				name:      "invalid --type",
				args:      []string{"list", "--app", "123456789", "--type", "bogus"},
				wantCode:  shared.DiagnosticInvalidInput,
				wantParam: "--type",
				wantHints: []string{"Hint:", "--type version", "--type app-info"},
			},
			{
				name:      "--app-info without --type app-info",
				args:      []string{"list", "--app", "123456789", "--app-info", "info-1"},
				wantCode:  shared.DiagnosticConflictingInput,
				wantParam: "--app-info",
				wantHints: []string{"Hint:", "asc localizations list --app APP_ID --type app-info --app-info APP_INFO_ID"},
			},
			{
				name:      "empty --app-info",
				args:      []string{"list", "--type", "app-info", "--app", "123456789", "--app-info", "   "},
				wantCode:  shared.DiagnosticInvalidInput,
				wantParam: "--app-info",
				wantHints: []string{"Hint:", "asc apps info list --app APP_ID --output json"},
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				requests := 0
				stdout, stderr, err := runLocalizationsSubcommand(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
					requests++
					return nil, errors.New("unexpected network call")
				}), tc.args...)
				if !errors.Is(err, flag.ErrHelp) || stdout != "" {
					t.Fatalf("stdout=%q err=%v, want flag.ErrHelp and empty stdout", stdout, err)
				}
				if requests != 0 {
					t.Fatalf("unexpected %d HTTP requests", requests)
				}
				diag, ok := shared.DiagnosticFromError(err)
				if !ok || diag.Code != tc.wantCode || diag.Parameter != tc.wantParam {
					t.Fatalf("diagnostic=%+v (ok=%t), want code=%q param=%q", diag, ok, tc.wantCode, tc.wantParam)
				}
				jsonHint := shared.JSONRecoveryHint(err)
				for _, want := range tc.wantHints {
					if !strings.Contains(stderr, want) {
						t.Fatalf("stderr = %q, missing %q", stderr, want)
					}
					if want != "Hint:" && !strings.Contains(jsonHint, want) {
						t.Fatalf("JSONRecoveryHint = %q, missing %q", jsonHint, want)
					}
				}
			})
		}
	})

	t.Run("ambiguous app-info returns usage error", func(t *testing.T) {
		stdout, stderr, err := runLocalizationsSubcommand(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789/appInfos" {
				return jsonHTTPStubResponse(http.StatusOK, `{"data":[{"type":"appInfos","id":"info-live","attributes":{"state":"READY_FOR_DISTRIBUTION"}},{"type":"appInfos","id":"info-rejected","attributes":{"state":"REJECTED"}}]}`), nil
			}
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}), "list", "--app", "123456789", "--type", "app-info")
		if !errors.Is(err, flag.ErrHelp) || stdout != "" {
			t.Fatalf("stdout=%q err=%v, want usage error wrapping flag.ErrHelp", stdout, err)
		}
		diag, ok := shared.DiagnosticFromError(err)
		if !ok || diag.Code != shared.DiagnosticRequiredInputMissing || diag.Parameter != "--app-info" {
			t.Fatalf("diagnostic=%+v (ok=%t), want required_input_missing on --app-info", diag, ok)
		}
		if !strings.Contains(stderr, "pass --app-info with one of:") || !strings.Contains(stderr, "info-live") {
			t.Fatalf("stderr = %q, want app info candidates", stderr)
		}
		if jsonHint := shared.JSONRecoveryHint(err); !strings.Contains(jsonHint, "asc apps info list --app APP_ID --output json") || !strings.Contains(jsonHint, "--app-info APP_INFO_ID") {
			t.Fatalf("JSONRecoveryHint = %q, want app info recovery hint", jsonHint)
		}
	})

	t.Run("not-found recovery differentiates --app-info and --app", func(t *testing.T) {
		tests := []struct {
			name      string
			args      []string
			wantPath  string
			wantParam string
			wantHint  string
		}{
			{
				name:      "wrong --app-info ID",
				args:      []string{"list", "--app", "123456789", "--type", "app-info", "--app-info", "ver-wrong"},
				wantPath:  "/v1/appInfos/ver-wrong",
				wantParam: "--app-info",
				wantHint:  "asc apps info list --app APP_ID --output json",
			},
			{
				name:      "nonexistent --app with omitted --app-info",
				args:      []string{"list", "--app", "999999999", "--type", "app-info"},
				wantPath:  "/v1/apps/999999999/appInfos",
				wantParam: "--app",
				wantHint:  "asc apps list --output json",
			},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := runLocalizationsSubcommand(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.URL.Path != tc.wantPath {
						t.Fatalf("request path = %q, want %q", req.URL.Path, tc.wantPath)
					}
					return jsonHTTPStubResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found","detail":"There is no resource"}]}`), nil
				}), tc.args...)
				if !errors.Is(err, asc.ErrNotFound) {
					t.Fatalf("err = %v, want ErrNotFound", err)
				}
				diag, ok := shared.DiagnosticFromError(err)
				if !ok || diag.Code != shared.DiagnosticResourceNotFound || diag.Parameter != tc.wantParam {
					t.Fatalf("diagnostic=%+v (ok=%t), want resource_not_found on %s", diag, ok, tc.wantParam)
				}
				stderr := errfmt.FormatCommandStderr("asc localizations list", err)
				jsonHint := shared.JSONRecoveryHint(err)
				if !strings.Contains(stderr, tc.wantHint) || !strings.Contains(jsonHint, tc.wantHint) {
					t.Fatalf("stderr=%q jsonHint=%q, both must contain %q", stderr, jsonHint, tc.wantHint)
				}
			})
		}
	})
}

func TestLocalizationsCreateDuplicateConflictHintsUpdateAndSkip(t *testing.T) {
	const duplicate409 = `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"Duplicate attribute","detail":"Entity with locale: 'ja' already exists. Try updating.","source":{"pointer":"/data/attributes/locale"}}]}`
	const state409 = `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Conflict","detail":"Version is not editable."}]}`

	tests := []struct {
		name     string
		args     []string
		body     string
		wantText []string
		wantJSON []string
		noUpdate bool
	}{
		{
			name:     "duplicate with fields suggests --if-exists update and localizations update",
			args:     []string{"create", "--version", "ver-1", "--locale", "ja", "--description", "New text"},
			body:     duplicate409,
			wantText: []string{"--if-exists update", "asc localizations update --version ver-1 --locale ja", "--if-exists skip"},
			wantJSON: []string{"--if-exists update", "asc localizations update --version VERSION_ID --locale LOCALE", "--if-exists skip"},
		},
		{
			name:     "duplicate without fields still mentions update path and skip",
			args:     []string{"create", "--version", "ver-1", "--locale", "ja"},
			body:     duplicate409,
			wantText: []string{"--if-exists update", "asc localizations update --version ver-1 --locale ja", "--if-exists skip"},
			wantJSON: []string{"--if-exists update", "asc localizations update --version VERSION_ID --locale LOCALE", "--if-exists skip"},
		},
		{
			name:     "non-duplicate 409 does not suggest duplicate recovery",
			args:     []string{"create", "--version", "ver-1", "--locale", "ja", "--description", "New text"},
			body:     state409,
			noUpdate: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runLocalizationsSubcommand(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodPost || req.URL.Path != "/v1/appStoreVersionLocalizations" {
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
				}
				return jsonHTTPStubResponse(http.StatusConflict, tc.body), nil
			}), tc.args...)
			if !errors.Is(err, asc.ErrConflict) {
				t.Fatalf("err = %v, want ErrConflict", err)
			}
			stderr := errfmt.FormatCommandStderr("asc localizations create", err)
			jsonHint := shared.JSONRecoveryHint(err)
			if tc.noUpdate {
				if strings.Contains(stderr, "--if-exists update") || jsonHint != "" {
					t.Fatalf("unexpected duplicate hint for non-duplicate 409: stderr=%q jsonHint=%q", stderr, jsonHint)
				}
				return
			}
			diag, ok := shared.DiagnosticFromError(err)
			if !ok || diag.Code != shared.DiagnosticResourceConflict || diag.Parameter != "--locale" {
				t.Fatalf("diagnostic=%+v (ok=%t), want resource_conflict on --locale", diag, ok)
			}
			for _, want := range tc.wantText {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, missing %q", stderr, want)
				}
			}
			for _, want := range tc.wantJSON {
				if !strings.Contains(jsonHint, want) {
					t.Fatalf("jsonHint = %q, missing %q", jsonHint, want)
				}
			}
			if strings.Contains(jsonHint, "ver-1") || strings.Contains(jsonHint, "New text") {
				t.Fatalf("jsonHint leaked invocation values: %q", jsonHint)
			}
		})
	}
}

func TestLocalizationsViewNotFoundRecoveryHint(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantPath string
		wantHint string
	}{
		{
			name:     "version localization",
			args:     []string{"view", "--id", "ver-wrong"},
			wantPath: "/v1/appStoreVersionLocalizations/ver-wrong",
			wantHint: "asc localizations list --app APP_ID --version VERSION --output json",
		},
		{
			name:     "app-info localization",
			args:     []string{"view", "--type", "app-info", "--id", "info-wrong"},
			wantPath: "/v1/appInfoLocalizations/info-wrong",
			wantHint: "asc localizations list --app APP_ID --type app-info --output json",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runLocalizationsSubcommand(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Path != tc.wantPath {
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
				}
				return jsonHTTPStubResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found","detail":"There is no resource"}]}`), nil
			}), tc.args...)
			if !errors.Is(err, asc.ErrNotFound) {
				t.Fatalf("err = %v, want ErrNotFound", err)
			}
			diag, ok := shared.DiagnosticFromError(err)
			if !ok || diag.Code != shared.DiagnosticResourceNotFound || diag.Parameter != "--id" {
				t.Fatalf("diagnostic=%+v (ok=%t), want resource_not_found on --id", diag, ok)
			}
			stderr := errfmt.FormatCommandStderr("asc localizations view", err)
			jsonHint := shared.JSONRecoveryHint(err)
			if !strings.Contains(stderr, tc.wantHint) || !strings.Contains(jsonHint, tc.wantHint) {
				t.Fatalf("stderr=%q jsonHint=%q, both must contain %q", stderr, jsonHint, tc.wantHint)
			}
			if !strings.Contains(stderr, "localization ID") || !strings.Contains(jsonHint, "localization ID") {
				t.Fatalf("hint must clarify --id takes a localization ID: stderr=%q jsonHint=%q", stderr, jsonHint)
			}
		})
	}
}

func TestLocalizationsCreateNotFoundPreservesAppVsVersionLookup(t *testing.T) {
	t.Run("missing bundle app preserves --app diagnostic", func(t *testing.T) {
		_, _, err := runLocalizationsSubcommand(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && req.URL.Path == "/v1/apps" {
				return jsonHTTPStubResponse(http.StatusOK, `{"data":[]}`), nil
			}
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}), "create", "--app", "com.missing.app", "--version", "ver-1", "--locale", "ja")
		if !errors.Is(err, asc.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		diag, ok := shared.DiagnosticFromError(err)
		if !ok || diag.Code != shared.DiagnosticResourceNotFound || diag.Parameter != "--app" {
			t.Fatalf("diagnostic=%+v (ok=%t), want resource_not_found on --app", diag, ok)
		}
		if jsonHint := shared.JSONRecoveryHint(err); jsonHint != "" {
			t.Fatalf("unexpected version recovery JSON hint on missing app: %q", jsonHint)
		}
	})

	t.Run("missing version ID attaches --version recovery hint", func(t *testing.T) {
		_, _, err := runLocalizationsSubcommand(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/ver-missing" {
				return jsonHTTPStubResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found","detail":"There is no resource"}]}`), nil
			}
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}), "create", "--app", "123456789", "--version", "ver-missing", "--locale", "ja")
		if !errors.Is(err, asc.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		diag, ok := shared.DiagnosticFromError(err)
		if !ok || diag.Code != shared.DiagnosticResourceNotFound || diag.Parameter != "--version" {
			t.Fatalf("diagnostic=%+v (ok=%t), want resource_not_found on --version", diag, ok)
		}
		if jsonHint := shared.JSONRecoveryHint(err); !strings.Contains(jsonHint, "asc versions list --app APP_ID --output json") {
			t.Fatalf("jsonHint = %q, want versions list recovery hint", jsonHint)
		}
	})
}
