package iap

import (
	"context"
	"flag"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const iapLookupAppUsage = "App Store Connect app ID (or ASC_APP_ID env; required when --iap-id uses a product ID or name)"

const iapIDNotFoundHint = "--iap-id takes the in-app purchase's ID, product ID or exact name. Find it with asc iap list --app APP_ID --paginate --output json and use its data[].id. If it is a product ID of nine or more digits, add --app APP_ID: without it the number can be read as an ID."

// withIAPIDRecovery explains --iap-id when a read answers that the ID does not exist.
func withIAPIDRecovery(cmd *ffcli.Command) *ffcli.Command {
	return shared.WithParentIDRecovery(cmd, "inAppPurchases", "iap-id", iapIDNotFoundHint)
}

// withMissingAvailabilityHint explains Apple's 404 for a read that includes
// inAppPurchaseAvailability when an in-app purchase in it has none yet.
func withMissingAvailabilityHint(err error, next string) error {
	if !asc.IsMissingResourceOfType(err, "inAppPurchaseAvailabilities") {
		return err
	}
	if strings.TrimSpace(next) != "" {
		const nextHint = "App Store Connect refuses this read because an in-app purchase in it has no availability yet and the --next URL includes inAppPurchaseAvailability. Start the list again without that include, and read availability with asc iap pricing availability view --iap-id IAP_ID."
		return shared.WithDiagnostic(shared.WithRecoveryHints(err, nextHint, nextHint), shared.DiagnosticResourceNotFound, "--next")
	}
	const hint = "App Store Connect refuses this read because an in-app purchase in it has no availability yet. Leave inAppPurchaseAvailability out of --include, and --iap-availability-fields with it, and read availability with asc iap pricing availability view --iap-id IAP_ID."
	return shared.WithDiagnostic(shared.WithRecoveryHints(err, hint, hint), shared.DiagnosticResourceNotFound, "--include")
}

func addIAPLookupAppFlag(fs *flag.FlagSet) *string {
	return fs.String("app", "", iapLookupAppUsage)
}

func resolveIAPLookupID(ctx context.Context, d *shared.Deps, client *asc.Client, appValue, selector string) (string, error) {
	return resolveIAPSelector(ctx, d, client, d.ResolveAppSelector(appValue), selector)
}

func resolveIAPSelector(ctx context.Context, d *shared.Deps, client *asc.Client, appSelector shared.AppSelector, selector string) (string, error) {
	if err := d.RequireAppForStableSelector(appSelector.Value, selector, "--iap-id"); err != nil {
		return "", err
	}
	return shared.ResolveIAPIDWithAppSelector(ctx, client, appSelector, selector)
}

func resolveIAPLookupIDWithTimeout(ctx context.Context, d *shared.Deps, client *asc.Client, appValue, selector string) (string, error) {
	lookupCtx, cancel := d.Timeout(ctx)
	defer cancel()

	return resolveIAPLookupID(lookupCtx, d, client, appValue, selector)
}

// iapAppArg is the --app part of a suggested command.
func iapAppArg(app string) string {
	if strings.TrimSpace(app) == "" {
		return ""
	}
	return "--app " + shared.ShellQuoteFlagValueOr(strings.TrimSpace(app), "APP_ID") + " "
}

// resolveIAPReadIDWithTimeout is resolveIAPLookupIDWithTimeout for a read, which
// the default app does not limit when selector is an in-app purchase ID.
func resolveIAPReadIDWithTimeout(ctx context.Context, d *shared.Deps, client *asc.Client, appValue, selector string) (string, error) {
	lookupCtx, cancel := d.Timeout(ctx)
	defer cancel()

	return resolveIAPSelector(lookupCtx, d, client, d.ResolveAppSelector(appValue).ForProductRead(selector), selector)
}
