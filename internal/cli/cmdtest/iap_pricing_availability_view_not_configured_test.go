package cmdtest

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// Captured live from GET /v2/inAppPurchases/{id}/inAppPurchaseAvailability on
// 2026-09-13 with the IAP ID substituted.
const iapAvailabilityNotConfiguredBody = `{"errors":[{"id":"3ee73c04-a4b6-48e1-b29f-a6242beee89e","status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'inAppPurchaseAvailabilities' with id '9000000001'"}]}`

// Captured live from GET /v2/inAppPurchases/999999999999/inAppPurchaseAvailability
// on 2026-09-13 with the IAP ID substituted.
const iapNotFoundBody = `{"errors":[{"id":"6a1d8b64-3d4e-4a1c-9d0e-2f7c3b5a9e10","status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'inAppPurchases' with id '9000000001'"}]}`

func TestIAPPricingAvailabilityViewNotConfiguredIsExpectedNegative(t *testing.T) {
	for _, test := range []struct {
		name     string
		args     []string
		envApp   string
		wantHint string
	}{
		{
			name:     "IAP ID only",
			args:     []string{"iap", "pricing", "availability", "view", "--iap-id", "9000000001", "--output", "json"},
			wantHint: `asc iap pricing availability set --iap-id 9000000001 --all-territories, or choose territories with --territories "USA"`,
		},
		{
			name:     "default app that the read did not check",
			args:     []string{"iap", "pricing", "availability", "view", "--iap-id", "9000000001", "--output", "json"},
			envApp:   "100000001",
			wantHint: `asc iap pricing availability set --app APP_ID --iap-id 9000000001 --all-territories, or choose territories with --territories "USA"`,
		},
		{
			name:     "explicit app",
			args:     []string{"iap", "pricing", "availability", "view", "--app", "123456789", "--iap-id", "9000000001", "--output", "json"},
			wantHint: `asc iap pricing availability set --app 123456789 --iap-id 9000000001 --all-territories, or choose territories with --territories "USA"`,
		},
		{
			name:     "app name a shell would expand",
			args:     []string{"iap", "pricing", "availability", "view", "--app", "Pay $HOME", "--iap-id", "9000000001", "--output", "json"},
			wantHint: "asc iap pricing availability set --app " + shared.ShellQuoteFlagValueOr("Pay $HOME", "APP_ID") + ` --iap-id 9000000001 --all-territories, or choose territories with --territories "USA"`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", test.envApp)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps" && req.URL.Query().Get("filter[bundleId]") != "":
					_, _ = w.Write([]byte(`{"data":[],"links":{}}`))
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps":
					_, _ = w.Write([]byte(`{"data":[{"type":"apps","id":"123456789","attributes":{"name":"Pay $HOME","bundleId":"com.example.pay"}}],"links":{}}`))
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789/inAppPurchasesV2" && req.URL.Query().Get("filter[productId]") != "":
					_, _ = w.Write([]byte(`{"data":[],"links":{}}`))
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789/inAppPurchasesV2":
					_, _ = w.Write([]byte(`{"data":[{"type":"inAppPurchases","id":"9000000001","attributes":{"name":"Pro","productId":"com.example.pro"}}],"links":{}}`))
				case req.Method == http.MethodGet && req.URL.Path == "/v2/inAppPurchases/9000000001/inAppPurchaseAvailability":
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(iapAvailabilityNotConfiguredBody))
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					http.Error(w, "unexpected request", http.StatusInternalServerError)
				}
			}))
			t.Cleanup(server.Close)
			useServerTransport(t, server)

			stdout, stderr, runErr := runRootCommand(t, test.args)

			assertNotConfiguredExpectedNegative(t, runErr, "This in-app purchase has no availability yet. Create it with asc iap pricing availability set --app APP_ID --iap-id IAP_ID --all-territories, or choose territories with --territories USA.")
			wantStderr := "In-app purchase 9000000001 has no availability configured yet; create it with: " + test.wantHint + "\n"
			if stderr != wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, wantStderr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
		})
	}
}

func TestIAPPricingAvailabilityViewUnknownIAPStillReturnsNotFound(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	useServerTransport(t, newNotFoundServer(t, "/v2/inAppPurchases/9000000001/inAppPurchaseAvailability", iapNotFoundBody))

	stdout, stderr, runErr := runRootCommand(t, []string{"iap", "pricing", "availability", "view", "--iap-id", "9000000001", "--output", "json"})

	if runErr == nil || !errors.Is(runErr, asc.ErrNotFound) {
		t.Fatalf("expected asc.ErrNotFound, got %v", runErr)
	}
	var apiErr *asc.APIError
	if !errors.As(runErr, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("expected wrapped 404 API error, got %v", runErr)
	}
	if got := cmd.ExitCodeFromError(runErr); got != cmd.ExitNotFound {
		t.Fatalf("expected exit code %d, got %d", cmd.ExitNotFound, got)
	}
	if shared.IsValidationError(runErr) {
		t.Fatalf("unknown IAP must not be classified as an expected negative: %v", runErr)
	}
	if !strings.Contains(runErr.Error(), "iap pricing availability view: failed to fetch: The specified resource does not exist: There is no resource of type 'inAppPurchases' with id '9000000001'") {
		t.Fatalf("expected Apple's not-found detail, got %v", runErr)
	}
	if stdout != "" || stderr != "" {
		t.Fatalf("expected empty streams, got stdout=%q stderr=%q", stdout, stderr)
	}
}
