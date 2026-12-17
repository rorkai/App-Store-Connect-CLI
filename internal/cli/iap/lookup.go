package iap

import (
	"context"
	"flag"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const iapLookupAppUsage = "App Store Connect app ID (or ASC_APP_ID env; required when --iap-id uses a product ID or name)"

const iapIDNotFoundHint = "--iap-id takes the in-app purchase's ID, product ID or exact name. Find it with asc iap list --app APP_ID --paginate --output json and use its data[].id."

func addIAPLookupAppFlag(fs *flag.FlagSet) *string {
	return fs.String("app", "", iapLookupAppUsage)
}

func resolveIAPLookupID(ctx context.Context, d *shared.Deps, client *asc.Client, appValue, selector string) (string, error) {
	appSelector := d.ResolveAppSelector(appValue)
	if err := d.RequireAppForStableSelector(appSelector.Value, selector, "--iap-id"); err != nil {
		return "", err
	}
	return shared.ResolveIAPIDWithAppSelector(ctx, client, appSelector, selector)
}

func resolveIAPLookupIDWithTimeout(ctx context.Context, d *shared.Deps, client *asc.Client, appValue, selector string) (string, error) {
	lookupCtx, cancel := d.ReadSequenceTimeout(ctx)
	defer cancel()

	return resolveIAPLookupID(lookupCtx, d, client, appValue, selector)
}
