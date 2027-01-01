package cmdtest

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// App Store Connect answers with a 404 for the child resource, using the ID of
// the parent that exists, so the ID the caller passed is not the problem.
func TestMissingChildOfPurchaseIsNotReportedAsAWrongID(t *testing.T) {
	missing := func(resourceType, id string) string {
		return `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type '` + resourceType + `' with id '` + id + `'"}]}`
	}
	for _, test := range []struct {
		name, path, body, wantHint string
		envApp, wantText           string
		args                       []string
	}{
		{
			name:     "price schedule",
			path:     "/v2/inAppPurchases/9000000001/iapPriceSchedule",
			body:     missing("inAppPurchasePriceSchedules", "9000000001"),
			args:     []string{"iap", "pricing", "schedules", "view", "--iap-id", "9000000001"},
			wantHint: "asc iap pricing schedules create --app APP_ID --iap-id IAP_ID",
			wantText: "asc iap pricing schedules create --iap-id 9000000001",
		},
		{
			name:     "price schedule next to a default app that was not checked",
			path:     "/v2/inAppPurchases/9000000001/iapPriceSchedule",
			body:     missing("inAppPurchasePriceSchedules", "9000000001"),
			args:     []string{"iap", "pricing", "schedules", "view", "--iap-id", "9000000001"},
			envApp:   "100000001",
			wantHint: "asc iap pricing schedules create --app APP_ID --iap-id IAP_ID",
			wantText: "asc iap pricing schedules create --app APP_ID --iap-id 9000000001",
		},
		{
			name:     "included purchase availability",
			path:     "/v2/inAppPurchases/9000000001",
			body:     missing("inAppPurchaseAvailabilities", "9000000001"),
			args:     []string{"iap", "view", "--id", "9000000001", "--include", "inAppPurchaseAvailability"},
			wantHint: "Leave inAppPurchaseAvailability out of --include",
		},
		{
			name:     "included purchase availability in a next URL",
			path:     "/v1/apps/123456789/inAppPurchasesV2",
			body:     missing("inAppPurchaseAvailabilities", "123456789"),
			args:     []string{"iap", "list", "--next", "https://api.appstoreconnect.apple.com/v1/apps/123456789/inAppPurchasesV2?cursor=2&include=inAppPurchaseAvailability"},
			wantHint: "Start the list again without that include",
		},
		{
			name:     "included subscription availability",
			path:     "/v1/subscriptions/8000000001",
			body:     missing("subscriptionAvailabilities", "8000000001"),
			args:     []string{"subscriptions", "view", "--id", "8000000001", "--include", "subscriptionAvailability"},
			wantHint: "Leave subscriptionAvailability out of --include",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", test.envApp)
			useServerTransport(t, newNotFoundServer(t, test.path, test.body))

			_, _, err := runRootCommand(t, test.args)
			if got := cmd.ExitCodeFromError(err); got != cmd.ExitNotFound {
				t.Fatalf("exit = %d (%v), want %d", got, err, cmd.ExitNotFound)
			}
			if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, test.wantHint) {
				t.Fatalf("hint = %q, want %q", hint, test.wantHint)
			}
			if hinted, ok := errors.AsType[*shared.HintedError](err); test.wantText != "" && (!ok || !strings.Contains(hinted.Hint, test.wantText)) {
				t.Fatalf("text hint of %v, want %q", hinted, test.wantText)
			}
		})
	}
}

func TestPurchaseWriteForbiddenNamesTheRole(t *testing.T) {
	for _, test := range []struct {
		name, wantHint string
		args           []string
	}{
		{"availability", "Admin or App Manager role", []string{"iap", "pricing", "availability", "set", "--iap-id", "9000000001", "--territories", "US", "--available-in-new-territories=false"}},
		{"delete", "Admin or App Manager role", []string{"iap", "delete", "--id", "9000000001", "--confirm"}},
		{"create", "Admin, App Manager, Developer, or Marketing", []string{"iap", "create", "--app", "123456789", "--type", "CONSUMABLE", "--ref-name", "Pro", "--product-id", "com.example.pro"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodGet {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"This request is forbidden for security reasons","detail":"The API key in use does not allow this request"}]}`))
			}))
			t.Cleanup(server.Close)
			useServerTransport(t, server)

			var code int
			_, stderr := captureOutput(t, func() { code = cmd.Run(test.args, "1.2.3") })
			if code == 0 || !strings.Contains(stderr, test.wantHint) {
				t.Fatalf("exit = %d, stderr = %q, want %q", code, stderr, test.wantHint)
			}
		})
	}
}
