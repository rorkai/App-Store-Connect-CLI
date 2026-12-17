package cmdtest

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestSubscriptionsPricingAvailabilityWithoutAvailabilityIsNotConfigured(t *testing.T) {
	const (
		availabilityPath  = "/v1/subscriptions/9000000002/subscriptionAvailability"
		notConfiguredBody = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'subscriptionAvailabilities' with id '9000000002'"}]}`
		unknownBody       = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'subscriptions' with id '9000000002'"}]}`
		wantStderr        = "Subscription 9000000002 has no availability configured yet; create it with: asc subscriptions pricing availability edit --subscription-id 9000000002 --territories \"USA\"\n"
	)
	for _, test := range []struct {
		name          string
		args          []string
		body          string
		notConfigured bool
	}{
		{name: "view", args: []string{"subscriptions", "pricing", "availability", "view"}, body: notConfiguredBody, notConfigured: true},
		{name: "available territories", args: []string{"subscriptions", "pricing", "availability", "available-territories"}, body: notConfiguredBody, notConfigured: true},
		{name: "introductory offers for all territories", args: []string{"subscriptions", "offers", "introductory", "create", "--all-territories", "--offer-duration", "ONE_MONTH", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1"}, body: notConfiguredBody, notConfigured: true},
		{name: "unknown subscription stays not found", args: []string{"subscriptions", "pricing", "availability", "view"}, body: unknownBody},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")
			useServerTransport(t, newNotFoundServer(t, availabilityPath, test.body))

			stdout, stderr, runErr := runRootCommand(t, append(test.args, "--subscription-id", "9000000002", "--output", "json"))

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !test.notConfigured {
				if got := cmd.ExitCodeFromError(runErr); got != cmd.ExitNotFound || !errors.Is(runErr, asc.ErrNotFound) {
					t.Fatalf("expected not-found exit %d, got %d (%v)", cmd.ExitNotFound, got, runErr)
				}
				return
			}
			assertNotConfiguredExpectedNegative(t, runErr, "This subscription has no availability yet. Create it with asc subscriptions pricing availability edit --subscription-id SUBSCRIPTION_ID --territories USA.")
			if stderr != wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, wantStderr)
			}
		})
	}
}
