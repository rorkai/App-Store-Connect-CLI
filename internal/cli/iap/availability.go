package iap

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newIAPAvailabilityCommand returns the canonical pricing availability command group.
func newIAPAvailabilityCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "availability",
		ShortUsage: "asc iap pricing availability <subcommand> [flags]",
		ShortHelp:  "Manage in-app purchase availability.",
		LongHelp: `Manage in-app purchase availability.

Examples:
  asc iap pricing availability view --iap-id "IAP_ID"
  asc iap pricing availability set --iap-id "IAP_ID" --territories "US,Canada"
  asc iap pricing availability set --iap-id "IAP_ID" --all-territories`,
	},
		newIAPAvailabilityGetCommand(d),
		newIAPAvailabilitySetCommand(d),
	)
}

// newIAPAvailabilityGetCommand returns the availability get subcommand.
func newIAPAvailabilityGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("pricing availability view", flag.ExitOnError)

	appID := addIAPLookupAppFlag(fs)
	iapID := shared.BindResourceIDFlag(fs, "iap-id", "inAppPurchases", "In-app purchase ID, product ID, or exact current name")
	include := fs.String("include", "", "Include related resources in JSON: availableTerritories")
	allowMissing := fs.Bool("allow-missing", false, "Return configured=false (exit 0) when the in-app purchase has no availability yet")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc iap pricing availability view --iap-id \"IAP_ID\"",
		ShortHelp:  "View in-app purchase availability.",
		LongHelp: `View in-app purchase availability.

Use --include availableTerritories --output json to see the territories Apple
includes with the availability. For the complete list, run
asc iap pricing availabilities available-territories --iap-id "IAP_ID" --paginate.

Examples:
  asc iap pricing availability view --iap-id "IAP_ID"
  asc iap pricing availability view --iap-id "IAP_ID" --include availableTerritories --output json
  asc iap pricing availability view --iap-id "IAP_ID" --allow-missing`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			iapValue := strings.TrimSpace(*iapID)
			if iapValue == "" {
				return d.RequiredFlag("--iap-id")
			}
			if err := shared.ValidateInclude(*include, "availableTerritories"); err != nil {
				return d.UsageErr(err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap pricing availability view: %w", err)
			}

			typedID := iapValue
			iapValue, err = resolveIAPReadIDWithTimeout(ctx, d, client, *appID, typedID)
			if err != nil {
				return err
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetInAppPurchaseAvailability(requestCtx, iapValue,
				asc.WithIAPAvailabilityInclude(shared.SplitUniqueCSV(*include)),
			)
			if err != nil {
				if *allowMissing && asc.IsMissingResourceOfType(err, "inAppPurchaseAvailabilities") {
					return d.PrintOutput(&asc.AvailabilityNotConfiguredResult{IAPID: iapValue}, *output.Output, *output.Pretty)
				}
				return iapAvailabilityReadError(d, "iap pricing availability view", d.ResolveAppSelector(*appID).SuggestedWriteApp(typedID), iapValue, err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// iapAvailabilityReadError explains a failed read of an in-app purchase's
// availability and names the command that creates a missing one, with
// suggestedApp as its --app.
func iapAvailabilityReadError(d *shared.Deps, command, suggestedApp, iapValue string, err error) error {
	if asc.IsMissingResourceOfType(err, "inAppPurchaseAvailabilities") {
		appArg := ""
		if appValue := strings.TrimSpace(suggestedApp); appValue != "" {
			appArg = "--app " + shared.ShellQuoteFlagValueOr(appValue, "APP_ID") + " "
		}
		fmt.Fprintf(d.IO.ErrOut, "In-app purchase %s has no availability configured yet; create it with: asc iap pricing availability set %s--iap-id %s --all-territories, or choose territories with --territories \"USA\"\n", asc.SanitizeTerminalText(iapValue), appArg, shared.ShellQuoteFlagValueOr(iapValue, "IAP_ID"))
		return shared.NewNotConfiguredReportedError(
			fmt.Errorf("%s: in-app purchase %q has no availability configured", command, iapValue),
			"This in-app purchase has no availability yet. Create it with asc iap pricing availability set --iap-id IAP_ID --all-territories, or choose territories with --territories USA.",
		)
	}
	return shared.WithNotFoundRecovery(fmt.Errorf("%s: failed to fetch: %w", command, err), "--iap-id", iapIDNotFoundHint)
}

// newIAPAvailabilitySetCommand returns the availability set subcommand.
func newIAPAvailabilitySetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("pricing availability set", flag.ExitOnError)

	appID := addIAPLookupAppFlag(fs)
	iapID := shared.BindResourceIDFlag(fs, "iap-id", "inAppPurchases", "In-app purchase ID, product ID, or exact current name")
	territories := shared.BindOnceCSVFlag(fs, "territories", "Territory inputs (comma-separated; accepts alpha-2, alpha-3, or exact English country names; required unless --all-territories)")
	shared.ReplacingListFlags(fs, "territories")
	allTerritories := fs.Bool("all-territories", false, "Make the in-app purchase available in every territory in Apple's current territory catalog (mutually exclusive with --territories)")
	excludeTerritories := shared.BindExcludeTerritoriesFlag(fs)
	availableInNew := fs.Bool("available-in-new-territories", false, "Include new territories automatically; without this flag, the in-app purchase's current setting is kept")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "set",
		ShortUsage: "asc iap pricing availability set --iap-id \"IAP_ID\" (--territories \"US,Canada\" | --all-territories)",
		ShortHelp:  "Set in-app purchase availability in territories.",
		LongHelp: `Set in-app purchase availability in territories.

--all-territories selects every territory in Apple's current territory catalog
instead of a --territories list, and --exclude-territories leaves some of them
out. The selection is the complete new list, not an addition: the in-app
purchase becomes unavailable in every territory that is not in it.

Without --available-in-new-territories, the command keeps the setting the
in-app purchase has now, or leaves it off when the in-app purchase has no
availability yet. Pass --available-in-new-territories=false to turn it off.

Examples:
  asc iap pricing availability set --iap-id "IAP_ID" --territories "US,Canada"
  asc iap pricing availability set --iap-id "IAP_ID" --all-territories --available-in-new-territories
  asc iap pricing availability set --iap-id "IAP_ID" --all-territories --exclude-territories "CHN"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RecoverBoolFlagTailArgs(fs, args, availableInNew); err != nil {
				return err
			}

			iapValue := strings.TrimSpace(*iapID)
			if iapValue == "" {
				return d.RequiredFlag("--iap-id")
			}

			if territories.Provided() && *allTerritories {
				fmt.Fprintln(d.IO.ErrOut, "Error: --territories and --all-territories are mutually exclusive")
				return shared.WithDiagnostic(shared.InvalidValueUsageError("--all-territories"), shared.DiagnosticConflictingInput, "--all-territories")
			}
			var territoryIDs []string
			if !*allTerritories {
				normalized, err := shared.NormalizeASCTerritoryCSV(territories.String())
				if err != nil {
					return d.UsageErr(shared.TerritoryFlagError("--territories", err))
				}
				if len(normalized) == 0 {
					fmt.Fprintln(d.IO.ErrOut, "Error: --territories or --all-territories is required")
					return shared.MissingRequiredUsageError("--territories")
				}
				territoryIDs = normalized
			}

			excluded, err := excludeTerritories.Resolve(d, *allTerritories)
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap availability set: %w", err)
			}

			iapValue, err = resolveIAPLookupIDWithTimeout(ctx, d, client, *appID, iapValue)
			if err != nil {
				return err
			}

			if !shared.FlagProvided(fs, "available-in-new-territories") {
				readCtx, readCancel := d.Timeout(ctx)
				current, err := client.GetInAppPurchaseAvailability(readCtx, iapValue)
				readCancel()
				switch {
				case err == nil && !current.Data.Attributes.FutureTerritoriesKnown():
					return d.MissingUsageError("App Store Connect did not report whether the in-app purchase is available in new territories; pass --available-in-new-territories or --available-in-new-territories=false")
				case err == nil:
					*availableInNew = current.Data.Attributes.AvailableInNewTerritories
				case !errors.Is(err, asc.ErrNotFound):
					return fmt.Errorf("iap availability set: failed to fetch current availability: %w", err)
				case !asc.IsMissingResourceOfType(err, "inAppPurchaseAvailabilities"):
					verifyCtx, verifyCancel := d.Timeout(ctx)
					_, err := client.GetInAppPurchaseV2(verifyCtx, iapValue)
					verifyCancel()
					if err != nil {
						return shared.WithNotFoundRecovery(fmt.Errorf("iap availability set: failed to verify in-app purchase: %w", err), "--iap-id", iapIDNotFoundHint)
					}
				}
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if *allTerritories {
				catalog, err := shared.FetchTerritoryCatalogIDs(requestCtx, client)
				if err == nil {
					territoryIDs, err = shared.ExcludeTerritoryIDs(catalog, excluded)
				}
				if err != nil {
					return fmt.Errorf("iap availability set: %w", err)
				}
			}

			resp, err := client.CreateInAppPurchaseAvailability(requestCtx, iapValue, *availableInNew, territoryIDs)
			if err != nil {
				return fmt.Errorf("iap availability set: failed to set: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}
