package web

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// A blank value, as from an unset shell variable, must not switch off an
// identity check or leave the choice to a default.
func TestWebCommandsRefuseBlankGuardsAndSelectors(t *testing.T) {
	original := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = original })
	resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
		return nil, "", errors.New("session was resolved")
	}
	for _, test := range []struct{ command, flag string }{
		{"apps delete --app 1234567890 --confirm", "--expected-bundle-id"},
		{"apps delete --app 1234567890 --confirm", "--expected-name"},
		{"apps create --name App --bundle-id com.example.app --sku APP", "--access"},
		{"apps create --name App --bundle-id com.example.app --sku APP", "--platform"},
		{"apps distribution set --app 1234567890 --method public --confirm", "--education-discount"},
		{"apps history --app 1234567890", "--version-id"},
		{"app-bundles create --name Bundle --sku BUNDLE --apps 1,2 --confirm", "--price-tier"},
		{"review show --app 1234567890", "--submission"},
		{"review iaps attach --app 1234567890 --iap-id iap-1 --confirm", "--submission"},
		{"review subscriptions attach --app 1234567890 --subscription-id sub-1 --review-items --confirm", "--submission"},
		{"review subscriptions attach-group --app 1234567890 --group-id group-1 --review-items --confirm", "--submission"},
		{"subscriptions availability remove-from-sale --subscription-id sub-1 --confirm", "--plan-availability-id"},
	} {
		t.Run(test.command+" "+test.flag, func(t *testing.T) {
			d, _, stderr := newWebTestDeps()
			err := NewWebCommand(d).ParseAndRun(context.Background(), append(strings.Fields(test.command), test.flag, ""))
			if want := test.flag + " must not be empty"; shared.ClassifyUsageError(err) == "" || !strings.Contains(stderr.String(), want) {
				t.Fatalf("error = %v, stderr = %q; want usage error %q", err, stderr, want)
			}
		})
	}
}
