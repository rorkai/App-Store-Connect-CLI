package iap

import (
	"context"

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
		IDUsage:            "Availability ID",
		IDType:             "inAppPurchaseAvailabilities",
		RequiredDiagnostic: true,
		ErrorPrefix:        "iap availabilities view",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			resp, err := client.GetInAppPurchaseAvailabilityByID(ctx, id)
			return resp, shared.WithNotFoundRecovery(err, "--id", "Find the in-app purchase's availability ID with asc iap pricing availability view --iap-id IAP_ID --output json and use its data.id.")
		},
	})
}

// newIAPAvailabilitiesAvailableTerritoriesCommand returns the available territories subcommand.
func newIAPAvailabilitiesAvailableTerritoriesCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "pricing availabilities available-territories",
		Name:        "available-territories",
		ShortUsage:  "asc iap pricing availabilities available-territories --id \"AVAILABILITY_ID\"",
		ShortHelp:   "List available territories for an availability.",
		LongHelp: `List available territories for an in-app purchase availability.

Examples:
  asc iap pricing availabilities available-territories --id "AVAILABILITY_ID"
  asc iap pricing availabilities available-territories --id "AVAILABILITY_ID" --paginate`,
		ParentFlag:           "id",
		ParentUsage:          "Availability ID",
		ParentType:           "inAppPurchaseAvailabilities",
		RequiredDiagnostic:   true,
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		ErrorPrefix:          "iap availabilities available-territories",
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetInAppPurchaseAvailabilityAvailableTerritories(ctx, id,
				asc.Limit[asc.IAPAvailabilityTerritoriesOption](limit),
				asc.NextURL[asc.IAPAvailabilityTerritoriesOption](next),
			)
		},
	})
}
