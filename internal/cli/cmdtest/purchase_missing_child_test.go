package cmdtest

import (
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
		args                       []string
	}{
		{
			name:     "price schedule",
			path:     "/v2/inAppPurchases/9000000001/iapPriceSchedule",
			body:     missing("inAppPurchasePriceSchedules", "9000000001"),
			args:     []string{"iap", "pricing", "schedules", "view", "--iap-id", "9000000001"},
			wantHint: "asc iap pricing schedules create --iap-id IAP_ID",
		},
		{
			name:     "included purchase availability",
			path:     "/v2/inAppPurchases/9000000001",
			body:     missing("inAppPurchaseAvailabilities", "9000000001"),
			args:     []string{"iap", "view", "--id", "9000000001", "--include", "inAppPurchaseAvailability"},
			wantHint: "Leave inAppPurchaseAvailability out of --include",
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
			t.Setenv("ASC_APP_ID", "")
			useServerTransport(t, newNotFoundServer(t, test.path, test.body))

			_, _, err := runRootCommand(t, test.args)
			if got := cmd.ExitCodeFromError(err); got != cmd.ExitNotFound {
				t.Fatalf("exit = %d (%v), want %d", got, err, cmd.ExitNotFound)
			}
			if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, test.wantHint) {
				t.Fatalf("hint = %q, want %q", hint, test.wantHint)
			}
		})
	}
}
