package iap

import (
	"context"
	"flag"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newIAPAvailabilitiesCommand returns the canonical pricing availabilities command group.
func newIAPAvailabilitiesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "availabilities",
		ShortUsage: "asc iap pricing availabilities <subcommand> [flags]",
		ShortHelp:  "Inspect in-app purchase availability records.",
		LongHelp: `Inspect in-app purchase availability records.

Examples:
  asc iap pricing availabilities view --id "AVAILABILITY_ID"
  asc iap pricing availabilities available-territories --iap-id "IAP_ID" --paginate
  asc iap pricing availabilities available-territories --id "AVAILABILITY_ID" --paginate`,
	},
		newIAPAvailabilitiesGetCommand(d),
		newIAPAvailabilitiesAvailableTerritoriesCommand(d),
	)
}

// newIAPAvailabilitiesGetCommand returns the availability get subcommand.
func newIAPAvailabilitiesGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:        d,
		FlagSetName: "pricing availabilities view",
		Name:        "view",
		ShortUsage:  "asc iap pricing availabilities view --id \"AVAILABILITY_ID\"",
		ShortHelp:   "View an in-app purchase availability by ID.",
		LongHelp: `View an in-app purchase availability by ID.

Examples:
  asc iap pricing availabilities view --id "AVAILABILITY_ID"`,
		IDUsage:     "Availability ID",
		IDType:      "inAppPurchaseAvailabilities",
		ErrorPrefix: "iap availabilities view",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			resp, err := client.GetInAppPurchaseAvailabilityByID(ctx, id)
			return resp, shared.WithNotFoundRecovery(err, "--id", "Find the in-app purchase's availability ID with asc iap pricing availability view --iap-id IAP_ID --output json and use its data.id.")
		},
	})
}

// newIAPAvailabilitiesAvailableTerritoriesCommand returns the available territories subcommand.
func newIAPAvailabilitiesAvailableTerritoriesCommand(d *shared.Deps) *ffcli.Command {
	const errorPrefix = "iap availabilities available-territories"
	var appID *string
	cmd := shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "pricing availabilities available-territories",
		Name:        "available-territories",
		ShortUsage:  "asc iap pricing availabilities available-territories --iap-id \"IAP_ID\" | --id \"AVAILABILITY_ID\"",
		ShortHelp:   "List available territories for an availability.",
		LongHelp: `List available territories for an in-app purchase availability.

Pass --iap-id for the current availability of an in-app purchase, or --id for
one availability.

Examples:
  asc iap pricing availabilities available-territories --iap-id "IAP_ID" --paginate
  asc iap pricing availabilities available-territories --app "APP_ID" --iap-id "com.example.lifetime" --paginate
  asc iap pricing availabilities available-territories --id "AVAILABILITY_ID"
  asc iap pricing availabilities available-territories --id "AVAILABILITY_ID" --paginate`,
		ParentFlag:  "iap-id",
		ParentUsage: "In-app purchase ID, product ID, or exact current name",
		ParentType:  "inAppPurchases",
		LookupParent: func(ctx context.Context, client *asc.Client, typedID string) (string, error) {
			appSelector := d.ResolveAppSelector(*appID)
			iapValue, err := resolveIAPSelector(ctx, d, client, appSelector.ForProductRead(typedID), typedID)
			if err != nil {
				return "", err
			}
			availability, err := client.GetInAppPurchaseAvailability(ctx, iapValue)
			if err != nil {
				return "", iapAvailabilityReadError(d, errorPrefix, appSelector.SuggestedWriteApp(typedID), iapValue, err)
			}
			return availability.Data.ID, nil
		},
		DirectIDFlag:         "id",
		DirectIDUsage:        "Availability ID",
		DirectIDType:         "inAppPurchaseAvailabilities",
		DirectIDWithNext:     true,
		NextConflicts:        []string{"iap-id", "app"},
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		ErrorPrefix:          errorPrefix,
		Flags: func(fs *flag.FlagSet) func() error {
			appID = addIAPLookupAppFlag(fs)
			return func() error {
				iapValue := strings.TrimSpace(fs.Lookup("iap-id").Value.String())
				if iapValue == "" {
					if shared.FlagProvided(fs, "app") {
						return shared.WithDiagnostic(d.InvalidUsageError("--app requires --iap-id"), shared.DiagnosticConflictingInput, "--app")
					}
					return nil
				}
				return d.RequireAppForStableSelector(d.ResolveAppSelector(*appID).ForProductRead(iapValue).Value, iapValue, "--iap-id")
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			if limit == 0 && strings.TrimSpace(next) == "" {
				limit = 200
			}
			return client.GetInAppPurchaseAvailabilityAvailableTerritories(ctx, id,
				asc.Limit[asc.IAPAvailabilityTerritoriesOption](limit),
				asc.NextURL[asc.IAPAvailabilityTerritoriesOption](next),
			)
		},
	})
	shared.BindFlagAlias(cmd.FlagSet, "availability", "id")
	return cmd
}
