package cmd

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRunStoreKitTransactionNotFoundNamesOtherEnvironment(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "storekit-key.p8")
	writeRunTestECDSAPEM(t, keyPath)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(dir, "config.json"))
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_STOREKIT_PROFILE", "")
	t.Setenv("ASC_STOREKIT_KEY_ID", "FIXTURE_KEY")
	t.Setenv("ASC_STOREKIT_ISSUER_ID", "FIXTURE_ISSUER")
	t.Setenv("ASC_STOREKIT_PRIVATE_KEY_PATH", keyPath)
	t.Setenv("ASC_STOREKIT_PRIVATE_KEY", "")
	t.Setenv("ASC_STOREKIT_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STOREKIT_BUNDLE_ID", "com.fixture.privatebundle")
	t.Setenv("ASC_STOREKIT_ENVIRONMENT", "")
	t.Setenv("DO_NOT_TRACK", "1")

	const transaction = "2000000000000001"
	for _, test := range []struct {
		name        string
		command     []string
		environment string
		status      int
		code        int
		// write marks a command that changes the transaction, which must not
		// be told to run again in the other environment.
		write bool
		// wantHint is the text and JSON hint; empty means no environment hint.
		wantHint []string
	}{
		{
			name:    "history in production",
			command: []string{"storekit", "transactions", "history"}, environment: "production",
			status: http.StatusNotFound, code: 4040010,
			wantHint: []string{"4040010 in production", "`asc storekit transactions history`", "--environment sandbox"},
		},
		{
			name:    "history in sandbox",
			command: []string{"storekit", "transactions", "history"}, environment: "sandbox",
			status: http.StatusNotFound, code: 4040010,
			wantHint: []string{"4040010 in sandbox", "--environment production"},
		},
		{
			name:    "refunds history",
			command: []string{"storekit", "refunds", "history"}, environment: "production",
			status: http.StatusNotFound, code: 4040010,
			wantHint: []string{"`asc storekit refunds history`", "--environment sandbox"},
		},
		{
			name:    "app transaction",
			command: []string{"storekit", "app-transactions", "view"}, environment: "production",
			status: http.StatusNotFound, code: 4040023,
			wantHint: []string{"4040023 in production", "--environment sandbox"},
		},
		{
			name:    "extension in sandbox",
			command: []string{"storekit", "subscriptions", "extend", "--days", "7", "--reason", "3", "--request-id", "outage-1", "--confirm"}, environment: "sandbox",
			status: http.StatusNotFound, code: 4040005, write: true,
			wantHint: []string{"4040005 in sandbox", "`asc storekit transactions view --transaction-id ID --environment production`", "the same --storekit-profile and --bundle-id"},
		},
		{
			name:    "account not found",
			command: []string{"storekit", "transactions", "history"}, environment: "production",
			status: http.StatusNotFound, code: 4040001,
		},
		{
			name:    "refused key",
			command: []string{"storekit", "transactions", "history"}, environment: "production",
			status: http.StatusUnauthorized, code: 4010000,
			wantHint: []string{"In-App Purchase key", "--storekit-profile", "ASC_STOREKIT_*", "--bundle-id"},
		},
		{
			name:    "same code with different status",
			command: []string{"storekit", "transactions", "history"}, environment: "production",
			status: http.StatusBadRequest, code: 4040010,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			wantExit, wantType := ExitError, "request_failed"
			if test.status == http.StatusUnauthorized {
				wantExit, wantType = ExitAuth, "authentication_required"
			}
			wantHost := "api.storekit.apple.com"
			if test.environment == "sandbox" {
				wantHost = "api.storekit-sandbox.apple.com"
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if (r.Method == http.MethodGet) == test.write || r.Host != wantHost || !strings.HasSuffix(r.URL.Path, "/"+transaction) {
					t.Errorf("unexpected request: %s %s%s", r.Method, r.Host, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.status)
				fmt.Fprintf(w, `{"errorCode":%d,"errorMessage":"private-provider-detail"}`, test.code)
			}))
			t.Cleanup(server.Close)
			target, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			run := func(errorFormat string) (string, string) {
				t.Helper()
				requests.Store(0)
				d := shared.DefaultDeps()
				d.HTTPTransport = func() http.RoundTripper { return &rewriteHostTransport{target: target} }
				var stdout, stderr bytes.Buffer
				d.IO.Out, d.IO.ErrOut = &stdout, &stderr
				args := append([]string{"--error-format=" + errorFormat}, test.command...)
				idFlag := "--transaction-id"
				if test.write {
					idFlag = "--original-transaction-id"
				}
				args = append(args, idFlag, transaction, "--environment", test.environment)
				if code := RunWithDeps(args, "test-version", d); code != wantExit || requests.Load() != 1 {
					t.Fatalf("exit = %d, requests = %d, stderr = %q", code, requests.Load(), stderr.String())
				}
				return stdout.String(), stderr.String()
			}

			_, text := run("text")
			wantText := fmt.Sprintf("%s environment: StoreKit API HTTP %d: %d: private-provider-detail", test.environment, test.status, test.code)
			if test.status != http.StatusNotFound {
				wantText = fmt.Sprintf("StoreKit API HTTP %d: %d: private-provider-detail", test.status, test.code)
			}
			if !strings.Contains(text, wantText) {
				t.Errorf("text stderr %q is missing %q", text, wantText)
			}
			for _, want := range test.wantHint {
				if !strings.Contains(text, "Hint: ") || !strings.Contains(text, want) {
					t.Errorf("text stderr %q is missing hint text %q", text, want)
				}
			}
			if test.write && strings.Contains(text, "Rerun") {
				t.Errorf("text stderr %q tells the user to repeat a write", text)
			}
			if len(test.wantHint) == 0 && strings.Contains(text, "--environment") {
				t.Errorf("text stderr %q names another environment", text)
			}

			stdout, jsonErr := run("json")
			private := []string{transaction, "com.fixture.privatebundle", "private-provider-detail", keyPath}
			if len(test.wantHint) == 0 {
				private = append(private, "--environment")
			}
			checkCatalogRunnerHint(t, stdout, jsonErr, wantExit, test.status, wantType, test.wantHint, private)
		})
	}
}

func TestRunStoreKitAuthStatusValidateWithOneRefusedKeyExitsAuth(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "storekit-key.p8")
	writeRunTestECDSAPEM(t, keyPath)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(dir, "config.json"))
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_STOREKIT_PROFILE", "")
	t.Setenv("ASC_STOREKIT_KEY_ID", "FIXTURE_KEY")
	t.Setenv("ASC_STOREKIT_ISSUER_ID", "FIXTURE_ISSUER")
	t.Setenv("ASC_STOREKIT_PRIVATE_KEY_PATH", keyPath)
	t.Setenv("ASC_STOREKIT_PRIVATE_KEY", "")
	t.Setenv("ASC_STOREKIT_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STOREKIT_BUNDLE_ID", "com.fixture.app")
	t.Setenv("ASC_STOREKIT_ENVIRONMENT", "")
	t.Setenv("DO_NOT_TRACK", "1")

	for status, wantExit := range map[int]int{http.StatusUnauthorized: ExitAuth, http.StatusForbidden: ExitError} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		t.Cleanup(server.Close)
		target, err := url.Parse(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		d := shared.DefaultDeps()
		d.HTTPTransport = func() http.RoundTripper { return &rewriteHostTransport{target: target} }
		var stdout, stderr bytes.Buffer
		d.IO.Out, d.IO.ErrOut = &stdout, &stderr
		code := RunWithDeps([]string{"storekit", "auth", "status", "--validate", "--environment", "sandbox"}, "test-version", d)
		if code != wantExit || !strings.Contains(stderr.String(), "Error: storekit auth status: validation failed for 1 credential(s)") {
			t.Errorf("HTTP %d: exit = %d, want %d, stderr = %q", status, code, wantExit, stderr.String())
		}
	}
}
