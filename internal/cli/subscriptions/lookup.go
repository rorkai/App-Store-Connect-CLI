package subscriptions

import (
	"context"
	"flag"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const subscriptionLookupAppUsage = "App Store Connect app ID (or ASC_APP_ID env; required when --subscription-id uses a product ID or name)"

const subscriptionIDNotFoundHint = "--subscription-id takes the subscription's ID, product ID or exact name. Find it with asc subscriptions list --app APP_ID --paginate --output json and use its data[].id."

func addSubscriptionLookupAppFlag(fs *flag.FlagSet) *string {
	return fs.String("app", "", subscriptionLookupAppUsage)
}

func resolveSubscriptionLookupID(ctx context.Context, d *shared.Deps, client *asc.Client, appValue, selector string) (string, error) {
	appSelector := d.ResolveAppSelector(appValue)
	if err := d.RequireAppForStableSelector(appSelector.Value, selector, "--subscription-id"); err != nil {
		return "", err
	}
	return shared.ResolveSubscriptionIDWithAppSelector(ctx, client, appSelector, selector)
}

func resolveSubscriptionLookupIDWithTimeout(ctx context.Context, d *shared.Deps, client *asc.Client, appValue, selector string) (string, error) {
	lookupCtx, cancel := d.ReadSequenceTimeout(ctx)
	defer cancel()

	return resolveSubscriptionLookupID(lookupCtx, d, client, appValue, selector)
}
