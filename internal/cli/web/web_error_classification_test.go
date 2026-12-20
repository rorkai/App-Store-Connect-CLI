package web

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestWebSessionCacheWriteErrorClassification(t *testing.T) {
	tests := []struct {
		name           string
		err            error
		wantCode       shared.DiagnosticCode
		wantValidation bool
	}{
		{
			name:           "permission denied",
			err:            fs.ErrPermission,
			wantCode:       shared.DiagnosticFilePermissionDenied,
			wantValidation: true,
		},
		{
			name:           "keychain access denied",
			err:            auth.ErrKeychainAccessDenied,
			wantCode:       shared.DiagnosticDependencyFailed,
			wantValidation: true,
		},
		{
			name:           "keychain interaction not allowed stays auth error",
			err:            auth.ErrKeychainInteractionNotAllowed,
			wantCode:       shared.DiagnosticDependencyFailed,
			wantValidation: false,
		},
		{
			name:           "disk full stays internal error",
			err:            errors.New("disk full"),
			wantCode:       shared.DiagnosticDependencyFailed,
			wantValidation: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := webSessionCacheWriteError("web auth login succeeded", tc.err)
			diag, ok := shared.DiagnosticFromError(got)
			if !ok || diag.Code != tc.wantCode {
				t.Fatalf("diagnostic = %+v (ok=%v), want %q", diag, ok, tc.wantCode)
			}
			if shared.IsValidationError(got) != tc.wantValidation {
				t.Fatalf("IsValidationError() = %v, want %v", shared.IsValidationError(got), tc.wantValidation)
			}
		})
	}
}

func TestClassifyWebAuthImportPersistErrorDistinguishesCollisionAndFilesystemExist(t *testing.T) {
	t.Run("cached session collision reports resource_conflict on --overwrite", func(t *testing.T) {
		got := classifyWebAuthImportPersistError(webcore.ErrCachedSessionAlreadyExists)
		diag, ok := shared.DiagnosticFromError(got)
		if !ok || diag.Code != shared.DiagnosticResourceConflict || diag.Parameter != "--overwrite" {
			t.Fatalf("diagnostic = %+v (ok=%v), want %q/--overwrite", diag, ok, shared.DiagnosticResourceConflict)
		}
		if !shared.IsValidationError(got) {
			t.Fatalf("IsValidationError() = false, want true")
		}
	})

	t.Run("unrelated os.ErrExist is not misclassified as cached session collision", func(t *testing.T) {
		got := classifyWebAuthImportPersistError(os.ErrExist)
		if diag, ok := shared.DiagnosticFromError(got); ok && diag.Code == shared.DiagnosticResourceConflict {
			t.Fatalf("diagnostic = %+v, must not classify raw os.ErrExist as resource_conflict", diag)
		}
		if shared.IsValidationError(got) {
			t.Fatalf("IsValidationError() = true, want false for unrelated filesystem ErrExist")
		}
	})

	t.Run("keychain bypassed reports state_not_ready without --overwrite", func(t *testing.T) {
		got := classifyWebAuthImportPersistError(webcore.ErrSessionKeychainBypassed)
		diag, ok := shared.DiagnosticFromError(got)
		if !ok || diag.Code != shared.DiagnosticStateNotReady || diag.Parameter != "" {
			t.Fatalf("diagnostic = %+v (ok=%v), want %q/empty param", diag, ok, shared.DiagnosticStateNotReady)
		}
		if !shared.IsValidationError(got) {
			t.Fatalf("IsValidationError() = false, want true")
		}
	})
}

func TestWebAuthImportClassifiesLocalAndConflictErrors(t *testing.T) {
	validBundle, err := json.Marshal(webcore.SessionBundle{
		Kind:    webcore.SessionBundleKind,
		Version: 1,
		AppleID: "user@example.com",
		Cookies: []webcore.SessionBundleCookie{
			{
				URL:     "https://appstoreconnect.apple.com/",
				Name:    "myacinfo",
				Value:   "token",
				Domain:  "appstoreconnect.apple.com",
				Path:    "/",
				Secure:  true,
				Expires: new(time.Now().UTC().Add(time.Hour)),
			},
		},
	})
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	tempDir := t.TempDir()
	badFile := filepath.Join(tempDir, "bad.json")
	if err := os.WriteFile(badFile, []byte("not-json"), 0o600); err != nil {
		t.Fatalf("os.WriteFile() error = %v", err)
	}
	goodFile := filepath.Join(tempDir, "good.json")
	if err := os.WriteFile(goodFile, validBundle, 0o600); err != nil {
		t.Fatalf("os.WriteFile() error = %v", err)
	}

	tests := []struct {
		name      string
		args      []string
		wantCode  shared.DiagnosticCode
		wantParam string
	}{
		{
			name:      "missing file",
			args:      []string{"--file", filepath.Join(tempDir, "missing.json")},
			wantCode:  shared.DiagnosticFileNotFound,
			wantParam: "--file",
		},
		{
			name:      "invalid bundle file",
			args:      []string{"--file", badFile},
			wantCode:  shared.DiagnosticFileInvalidFormat,
			wantParam: "--file",
		},
		{
			name:      "apple id mismatch",
			args:      []string{"--file", goodFile, "--apple-id", "other@example.com"},
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--apple-id",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, _, _ := newWebTestDeps()
			cmd := newWebAuthImportCommand(d)
			if err := cmd.FlagSet.Parse(tc.args); err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			err := cmd.Exec(context.Background(), cmd.FlagSet.Args())
			if err == nil {
				t.Fatal("expected error")
			}
			diag, ok := shared.DiagnosticFromError(err)
			if !ok || diag.Code != tc.wantCode || diag.Parameter != tc.wantParam {
				t.Fatalf("diagnostic = %+v (ok=%v), want (%q, %q); err=%v", diag, ok, tc.wantCode, tc.wantParam, err)
			}
			if !shared.IsValidationError(err) {
				t.Fatalf("expected validation error, got %v", err)
			}
		})
	}

	t.Run("conflict without overwrite", func(t *testing.T) {
		t.Setenv("ASC_WEB_SESSION_CACHE", "1")
		t.Setenv("ASC_WEB_SESSION_CACHE_BACKEND", "file")
		t.Setenv("ASC_WEB_SESSION_CACHE_DIR", filepath.Join(t.TempDir(), "cache"))

		d, _, _ := newWebTestDeps()
		cmd1 := newWebAuthImportCommand(d)
		if err := cmd1.FlagSet.Parse([]string{"--file", goodFile}); err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		if err := cmd1.Exec(context.Background(), cmd1.FlagSet.Args()); err != nil {
			t.Fatalf("first import error = %v", err)
		}

		cmd2 := newWebAuthImportCommand(d)
		if err := cmd2.FlagSet.Parse([]string{"--file", goodFile}); err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		err := cmd2.Exec(context.Background(), cmd2.FlagSet.Args())
		diag, ok := shared.DiagnosticFromError(err)
		if !ok || diag.Code != shared.DiagnosticResourceConflict || diag.Parameter != "--overwrite" || !shared.IsValidationError(err) {
			t.Fatalf("diagnostic = %+v (ok=%v, val=%v), want resource_conflict on --overwrite; err=%v", diag, ok, shared.IsValidationError(err), err)
		}
	})

	t.Run("cached read keychain errors preserve approval guidance once", func(t *testing.T) {
		for _, tc := range []struct {
			name           string
			err            error
			wantValidation bool
		}{
			{name: "raw access denied", err: auth.ErrKeychainAccessDenied, wantValidation: true},
			{name: "raw interaction not allowed", err: auth.ErrKeychainInteractionNotAllowed, wantValidation: false},
			{name: "already wrapped interaction not allowed", err: auth.WrapKeychainAccessError(auth.ErrKeychainInteractionNotAllowed, "asc web auth login", ""), wantValidation: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got := classifyWebAuthImportCachedReadError("user@example.com", tc.err)
				diag, ok := shared.DiagnosticFromError(got)
				if !ok || diag.Code != shared.DiagnosticDependencyFailed || shared.IsValidationError(got) != tc.wantValidation {
					t.Fatalf("diagnostic = %+v (ok=%v, val=%v), want dependency_failed (val=%v); err=%v", diag, ok, shared.IsValidationError(got), tc.wantValidation, got)
				}
				if count := strings.Count(got.Error(), "Always Allow"); count != 1 {
					t.Fatalf("Always Allow count = %d in %q, want 1", count, got.Error())
				}
				if !strings.Contains(got.Error(), "asc web auth login") {
					t.Fatalf("error = %q, want asc web auth login guidance", got.Error())
				}
			})
		}
	})
}

func TestResolveSessionFromEnvPreservesCausesAndDiagnostics(t *testing.T) {
	validBundle, err := json.Marshal(webcore.SessionBundle{
		Kind:    webcore.SessionBundleKind,
		Version: 1,
		AppleID: "user@example.com",
		Cookies: []webcore.SessionBundleCookie{
			{
				URL:     "https://appstoreconnect.apple.com/",
				Name:    "myacinfo",
				Value:   "token",
				Domain:  "appstoreconnect.apple.com",
				Path:    "/",
				Secure:  true,
				Expires: new(time.Now().UTC().Add(time.Hour)),
			},
		},
	})
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	origOpen := openValidatedSessionBundleFn
	t.Cleanup(func() { openValidatedSessionBundleFn = origOpen })

	run := func(stubErr error) error {
		t.Setenv(webSessionBundleEnvName, string(validBundle))
		openValidatedSessionBundleFn = func(context.Context, *webcore.SessionBundle) (*webcore.AuthSession, error) {
			return nil, stubErr
		}
		d, _, _ := newWebTestDeps()
		fs := d.NewFlagSet("test", 0)
		flags := bindWebSessionFlagsWithSessionFromEnv(fs)
		if err := fs.Parse([]string{"--session-from-env"}); err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		_, err := resolveSessionFromEnv(context.Background(), d, flags)
		return err
	}

	if err := run(context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled err = %v, want context.Canceled", err)
	}

	timeoutErr := run(context.DeadlineExceeded)
	if !errors.Is(timeoutErr, context.DeadlineExceeded) {
		t.Fatalf("timeout err = %v, want context.DeadlineExceeded cause", timeoutErr)
	}
	if diag, ok := shared.DiagnosticFromError(timeoutErr); !ok || diag.Code != shared.DiagnosticRequestFailed {
		t.Fatalf("timeout diagnostic = %+v (ok=%v), want request_failed", diag, ok)
	}
	if timeoutErr.Error() != "web session validation failed; supply a fresh canonical ASC_WEB_SESSION bundle" {
		t.Fatalf("timeout error text = %q, want redacted message", timeoutErr.Error())
	}

	for _, cause := range []error{webcore.ErrCachedSessionExpired, webcore.ErrSessionBundleUnusable} {
		expiredErr := run(cause)
		if !errors.Is(expiredErr, cause) {
			t.Fatalf("expired err = %v, want %v cause", expiredErr, cause)
		}
		if diag, ok := shared.DiagnosticFromError(expiredErr); !ok || diag.Code != shared.DiagnosticAuthenticationRejected || !shared.IsValidationError(expiredErr) {
			t.Fatalf("expired diagnostic = %+v (ok=%v, val=%v), want validation authentication_rejected", diag, ok, shared.IsValidationError(expiredErr))
		}
		if expiredErr.Error() != "web session validation failed; supply a fresh canonical ASC_WEB_SESSION bundle" {
			t.Fatalf("expired error text = %q, want redacted message", expiredErr.Error())
		}
	}
}

func TestWebDownloadDestinationClassifiesExistAndPermissionErrors(t *testing.T) {
	tempDir := t.TempDir()
	existing := filepath.Join(tempDir, "report.pdf")
	if err := os.WriteFile(existing, []byte("old"), 0o600); err != nil {
		t.Fatalf("os.WriteFile() error = %v", err)
	}

	d, _, _ := newWebTestDeps()
	dest, err := newWebDownloadDestination(d, existing, "--out", "pass --overwrite to replace it")
	if err != nil {
		t.Fatalf("newWebDownloadDestination() error = %v", err)
	}
	defer dest.close()

	err = dest.check(false)
	diag, ok := shared.DiagnosticFromError(err)
	if !ok || diag.Code != shared.DiagnosticResourceConflict || diag.Parameter != "--out" || !shared.IsValidationError(err) {
		t.Fatalf("check(false) diagnostic = %+v (ok=%v, val=%v), want resource_conflict on --out; err=%v", diag, ok, shared.IsValidationError(err), err)
	}

	permErr := dest.classifyError(fs.ErrPermission)
	diag, ok = shared.DiagnosticFromError(permErr)
	if !ok || diag.Code != shared.DiagnosticFilePermissionDenied || diag.Parameter != "--out" || !shared.IsValidationError(permErr) {
		t.Fatalf("classifyError(ErrPermission) diagnostic = %+v (ok=%v, val=%v), want file_permission_denied on --out", diag, ok, shared.IsValidationError(permErr))
	}
}

func TestWebAuthMessagesCodeClassifiesLocalFailures(t *testing.T) {
	t.Run("non-macos", func(t *testing.T) {
		origGOOS := messagesCodeGOOSFn
		t.Cleanup(func() { messagesCodeGOOSFn = origGOOS })
		messagesCodeGOOSFn = func() string { return "linux" }

		d, _, _ := newWebTestDeps()
		cmd := newWebAuthMessagesCodeCommand(d)
		err := cmd.Exec(context.Background(), nil)
		diag, ok := shared.DiagnosticFromError(err)
		if !ok || diag.Code != shared.DiagnosticStateNotReady || !shared.IsValidationError(err) {
			t.Fatalf("diagnostic = %+v (ok=%v, val=%v), want validation state_not_ready; err=%v", diag, ok, shared.IsValidationError(err), err)
		}
	})

	t.Run("missing db", func(t *testing.T) {
		origGOOS := messagesCodeGOOSFn
		t.Cleanup(func() { messagesCodeGOOSFn = origGOOS })
		messagesCodeGOOSFn = func() string { return "darwin" }

		d, _, _ := newWebTestDeps()
		cmd := newWebAuthMessagesCodeCommand(d)
		if err := cmd.FlagSet.Parse([]string{"--db", filepath.Join(t.TempDir(), "missing.db")}); err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		err := cmd.Exec(context.Background(), cmd.FlagSet.Args())
		diag, ok := shared.DiagnosticFromError(err)
		if !ok || diag.Code != shared.DiagnosticFileNotFound || diag.Parameter != "--db" || !shared.IsValidationError(err) {
			t.Fatalf("diagnostic = %+v (ok=%v, val=%v), want validation file_not_found on --db; err=%v", diag, ok, shared.IsValidationError(err), err)
		}
	})
}

func TestRunAppsCreateDuplicateNameHintRespectsAutoRenameAndSameAccount(t *testing.T) {
	const differentAccountNameConflict = `{"errors":[{"code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE.DIFFERENT_ACCOUNT","detail":"The app name you entered is already being used."}]}`

	t.Run("auto-rename exhaustion still emits duplicate name hint", func(t *testing.T) {
		h := setupIfExistsCreate(t, differentAccountNameConflict, emptyAppsResponse, emptyAppsResponse)
		origResolve := resolveAppCreateSessionFn
		t.Cleanup(func() { resolveAppCreateSessionFn = origResolve })
		resolveAppCreateSessionFn = func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
			return &webcore.AuthSession{
				Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusConflict,
						Header:     make(http.Header),
						Body:       ioNopCloserString(differentAccountNameConflict),
						Request:    req,
					}, nil
				})},
			}, "test", nil
		}

		d, depsStdout, depsStderr := newWebTestDeps()
		d.Client = h.client
		var err error
		runWithWebTestDeps(depsStdout, depsStderr, func() {
			err = RunAppsCreate(context.Background(), d, ifExistsCreateOptions("", true))
		})
		hinted, ok := errors.AsType[*shared.HintedError](err)
		if !ok || !strings.Contains(hinted.Hint, "Choose a different --name") {
			t.Fatalf("hint = %+v (ok=%v), want duplicate app name hint; err=%v", hinted, ok, err)
		}
	})

	t.Run("same-account conflict prefers if-exists skip hint over duplicate name hint", func(t *testing.T) {
		h := setupIfExistsCreate(t, syntheticDuplicateAppCreate409WithNameDetail, emptyAppsResponse, emptyAppsResponse)

		d, depsStdout, depsStderr := newWebTestDeps()
		d.Client = h.client
		var err error
		runWithWebTestDeps(depsStdout, depsStderr, func() {
			err = RunAppsCreate(context.Background(), d, ifExistsCreateOptions("", false))
		})
		hinted, ok := errors.AsType[*shared.HintedError](err)
		if !ok || !strings.Contains(hinted.Hint, "--if-exists skip") {
			t.Fatalf("hint = %+v (ok=%v), want --if-exists skip hint; err=%v", hinted, ok, err)
		}
	})

	t.Run("same-account conflict with if-exists skip and empty read-back keeps duplicate name hint", func(t *testing.T) {
		h := setupIfExistsCreate(t, syntheticDuplicateAppCreate409WithNameDetail, emptyAppsResponse, emptyAppsResponse)

		d, depsStdout, depsStderr := newWebTestDeps()
		d.Client = h.client
		var err error
		runWithWebTestDeps(depsStdout, depsStderr, func() {
			err = RunAppsCreate(context.Background(), d, ifExistsCreateOptions(shared.IfExistsSkip, false))
		})
		hinted, ok := errors.AsType[*shared.HintedError](err)
		if !ok || !strings.Contains(hinted.Hint, "Choose a different --name") {
			t.Fatalf("hint = %+v (ok=%v), want duplicate app name hint; err=%v", hinted, ok, err)
		}
	})

	t.Run("same-account conflict with --access limited does not recommend --if-exists skip", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
		}{
			{
				name: "with duplicate app name detail",
				body: syntheticDuplicateAppCreate409WithNameDetail,
			},
			{
				name: "captured duplicate codes without name detail",
				body: capturedDuplicateAppCreate409,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_ = setupIfExistsCreate(t, tc.body, emptyAppsResponse, emptyAppsResponse)

				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch req.URL.Path {
					case "/v1/users/USER_1":
						_, _ = w.Write([]byte(`{"data":{"type":"users","id":"USER_1","attributes":{"allAppsVisible":false}}}`))
					default:
						_, _ = w.Write([]byte(emptyAppsResponse))
					}
				}))
				t.Cleanup(server.Close)

				d, depsStdout, depsStderr := newWebTestDeps()
				d.Client = appCreateASCClient(t, server)
				opts := ifExistsCreateOptions("", false)
				opts.Access = appCreateAccessLimited
				opts.Users = []string{"USER_1"}
				var err error
				runWithWebTestDeps(depsStdout, depsStderr, func() {
					err = RunAppsCreate(context.Background(), d, opts)
				})
				hinted, ok := errors.AsType[*shared.HintedError](err)
				if !ok {
					t.Fatalf("expected HintedError, got %T (%v)", err, err)
				}
				jsonHint := shared.JSONRecoveryHint(err)
				if strings.Contains(hinted.Hint, "rerun with --if-exists skip") || strings.Contains(jsonHint, "rerun the same command with --if-exists skip") {
					t.Fatalf("must not recommend --if-exists skip when --access is set; hint=%q jsonHint=%q", hinted.Hint, jsonHint)
				}
				if !strings.Contains(hinted.Hint, "--access change was not applied") || !strings.Contains(hinted.Hint, "asc apps list --bundle-id") || !strings.Contains(hinted.Hint, "asc apps list --sku") {
					t.Fatalf("hint = %q, want unapplied --access guidance with bundle-id and sku lookups", hinted.Hint)
				}
				if !strings.Contains(jsonHint, "--access change was not applied") || !strings.Contains(jsonHint, "asc apps list --bundle-id BUNDLE_ID") || !strings.Contains(jsonHint, "asc apps list --sku SKU") || !strings.Contains(jsonHint, "same --profile and --strict-auth flags as the failed command") {
					t.Fatalf("jsonHint = %q, want templated unapplied --access guidance with bundle-id and sku lookups scoped to the failed command's auth flags", jsonHint)
				}
			})
		}
	})

	t.Run("name-only same-account conflict keeps duplicate name hint", func(t *testing.T) {
		const nameOnlySameAccount = `{"errors":[{"code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE.SAME_ACCOUNT","detail":"The app name you entered is already being used."}]}`
		h := setupIfExistsCreate(t, nameOnlySameAccount, emptyAppsResponse, emptyAppsResponse)

		d, depsStdout, depsStderr := newWebTestDeps()
		d.Client = h.client
		var err error
		runWithWebTestDeps(depsStdout, depsStderr, func() {
			err = RunAppsCreate(context.Background(), d, ifExistsCreateOptions("", false))
		})
		hinted, ok := errors.AsType[*shared.HintedError](err)
		if !ok || !strings.Contains(hinted.Hint, "Choose a different --name") {
			t.Fatalf("hint = %+v (ok=%v), want duplicate app name hint; err=%v", hinted, ok, err)
		}
	})
}

func ioNopCloserString(s string) *stringReadCloser {
	return &stringReadCloser{Reader: strings.NewReader(s)}
}

type stringReadCloser struct {
	*strings.Reader
}

func (*stringReadCloser) Close() error { return nil }
