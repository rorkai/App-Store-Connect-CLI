package subscriptions

import (
	"context"
	"flag"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const subscriptionLookupAppUsage = "App Store Connect app ID (or ASC_APP_ID env; required when --subscription-id uses a product ID or name)"

const subscriptionIDNotFoundHint = "--subscription-id takes the subscription's ID, product ID or exact name. Find it with asc subscriptions list --app APP_ID --paginate --output json and use its data[].id."

func addSubscriptionLookupAppFlag(fs *flag.FlagSet) *string {
	return fs.String("app", "", subscriptionLookupAppUsage)
}

func resolveSubscriptionLookupID(ctx context.Context, d *shared.Deps, client *asc.Client, appValue, selector string) (string, error) {
	return resolveSubscriptionSelector(ctx, d, client, d.ResolveAppSelector(appValue), selector)
}

func resolveSubscriptionSelector(ctx context.Context, d *shared.Deps, client *asc.Client, appSelector shared.AppSelector, selector string) (string, error) {
	if err := d.RequireAppForStableSelector(appSelector.Value, selector, "--subscription-id"); err != nil {
		return "", err
	}
	return shared.ResolveSubscriptionIDWithAppSelector(ctx, client, appSelector, selector)
}

func resolveSubscriptionLookupIDWithTimeout(ctx context.Context, d *shared.Deps, client *asc.Client, appValue, selector string) (string, error) {
	return shared.WaitOutRateLimit(ctx, func() (string, error) {
		lookupCtx, cancel := d.Timeout(ctx)
		defer cancel()

		return resolveSubscriptionLookupID(lookupCtx, d, client, appValue, selector)
	})
}

// resolveSubscriptionReadIDWithTimeout is resolveSubscriptionLookupIDWithTimeout
// for a read, which the default app does not limit when selector is a
// subscription ID.
func resolveSubscriptionReadIDWithTimeout(ctx context.Context, d *shared.Deps, client *asc.Client, appValue, selector string) (string, error) {
	return shared.WaitOutRateLimit(ctx, func() (string, error) {
		lookupCtx, cancel := d.Timeout(ctx)
		defer cancel()

		return resolveSubscriptionSelector(lookupCtx, d, client, d.ResolveAppSelector(appValue).ForProductRead(selector), selector)
	})
}

// subscriptionAppArg is the --app part of a suggested command, from the value as
// typed. Without it, the command would look the subscription up in the
// configured app.
func subscriptionAppArg(typedApp string) string {
	if strings.TrimSpace(typedApp) == "" {
		return ""
	}
	quoted, ok := shared.ShellQuote(typedApp)
	if !ok {
		quoted = "APP_ID"
	}
	return "--app " + quoted + " "
}

// withMissingAvailabilityHint explains Apple's 404 for a read that includes
// subscriptionAvailability when a subscription in it has none yet.
func withMissingAvailabilityHint(err error) error {
	if !asc.IsMissingResourceOfType(err, "subscriptionAvailabilities") {
		return err
	}
	const hint = "App Store Connect refuses this read because a subscription in it has no availability yet. Leave subscriptionAvailability out of --include, and --availability-fields with it, and read availability with asc subscriptions pricing availability view --subscription-id SUB_ID."
	return shared.WithDiagnostic(shared.WithRecoveryHints(err, hint, hint), shared.DiagnosticResourceNotFound, "--include")
}
