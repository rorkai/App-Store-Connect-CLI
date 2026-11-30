package cmd

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRunStoreKitTransactionHistoryJSONRecovery(t *testing.T) {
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
	t.Setenv("DO_NOT_TRACK", "1")

	const transaction = "2000000000000001"
	for _, test := range []struct {
		name     string
		status   int
		code     int
		recovery bool
	}{
		{"transaction missing", http.StatusNotFound, 4040010, true},
		{"different 404", http.StatusNotFound, 4040001, false},
		{"same code with different status", http.StatusBadRequest, 4040010, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/inApps/v2/history/"+transaction {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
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
			d := shared.DefaultDeps()
			d.HTTPTransport = func() http.RoundTripper { return &rewriteHostTransport{target: target} }
			var stdout, stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = &stdout, &stderr
			args := []string{"--error-format=json", "storekit", "transactions", "history", "--transaction-id", transaction, "--environment", "production"}
			if code := RunWithDeps(args, "test-version", d); code != ExitError || requests.Load() != 1 {
				t.Fatalf("exit = %d, requests = %d, stderr = %q", code, requests.Load(), stderr.String())
			}

			var want []string
			private := []string{transaction, "com.fixture.privatebundle", "private-provider-detail", keyPath}
			flags := []string{"--transaction-id", "--bundle-id", "--environment"}
			if test.recovery {
				want = flags
			} else {
				private = append(private, flags...)
			}
			checkCatalogRunnerHint(t, stdout.String(), stderr.String(), ExitError, test.status, "request_failed", want, private)
		})
	}
}
