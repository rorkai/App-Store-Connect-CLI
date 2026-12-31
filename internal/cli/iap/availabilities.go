package iap

import (
	"context"
	"fmt"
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
  asc iap pricing availabilities available-territories --iap-id "IAP_ID"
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

const availableTerritoriesLimitMax = 200

// newIAPAvailabilitiesAvailableTerritoriesCommand returns the available territories subcommand.
func newIAPAvailabilitiesAvailableTerritoriesCommand(d *shared.Deps) *ffcli.Command {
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
  asc iap pricing availabilities available-territories --iap-id "IAP_ID"
  asc iap pricing availabilities available-territories --app "APP_ID" --iap-id "com.example.lifetime"
  asc iap pricing availabilities available-territories --id "AVAILABILITY_ID"
  asc iap pricing availabilities available-territories --id "AVAILABILITY_ID" --paginate`,
		ParentFlag:           "id",
		ParentUsage:          "Availability ID",
		ParentType:           "inAppPurchaseAvailabilities",
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		ErrorPrefix:          "iap availabilities available-territories",
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			if limit == 0 && strings.TrimSpace(next) == "" {
				limit = availableTerritoriesLimitMax
			}
			return client.GetInAppPurchaseAvailabilityAvailableTerritories(ctx, id,
				asc.Limit[asc.IAPAvailabilityTerritoriesOption](limit),
				asc.NextURL[asc.IAPAvailabilityTerritoriesOption](next),
			)
		},
	})
	shared.BindFlagAlias(cmd.FlagSet, "availability", "id")
	appID := addIAPLookupAppFlag(cmd.FlagSet)
	iapID := shared.BindResourceIDFlag(cmd.FlagSet, "iap-id", "inAppPurchases", "In-app purchase ID, product ID, or exact current name")

	listByID := cmd.Exec
	cmd.Exec = func(ctx context.Context, args []string) error {
		fs := cmd.FlagSet
		if err := d.ValidatePaginationFlags(ctx, fs, "iap pricing availabilities available-territories", availableTerritoriesLimitMax, "iap-id", "app"); err != nil {
			return err
		}
		if err := d.RejectBlankFlags(fs, "iap-id"); err != nil {
			return err
		}
		availabilityID := strings.TrimSpace(fs.Lookup("id").Value.String())
		iapValue := strings.TrimSpace(*iapID)
		switch {
		case availabilityID != "" && iapValue != "":
			return d.InvalidUsageError("--id and --iap-id are mutually exclusive")
		case iapValue == "" && shared.FlagProvided(fs, "app"):
			return d.UsageError("--app requires --iap-id")
		case iapValue == "" && availabilityID == "" && strings.TrimSpace(fs.Lookup("next").Value.String()) == "":
			return d.RequiredFlagError("--id", "--iap-id or --id is required")
		case iapValue == "":
			return listByID(ctx, args)
		}

		client, err := d.Client()
		if err != nil {
			return fmt.Errorf("iap availabilities available-territories: %w", err)
		}
		iapValue, err = resolveIAPLookupIDWithTimeout(ctx, d, client, *appID, iapValue)
		if err != nil {
			return err
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		availability, err := client.GetInAppPurchaseAvailability(requestCtx, iapValue)
		if err != nil {
			var hint shared.JSONHint = iapIDNotFoundHint
			if asc.IsMissingResourceOfType(err, "inAppPurchaseAvailabilities") {
				hint = "This in-app purchase has no availability yet. Create it with asc iap pricing availability set --iap-id IAP_ID --all-territories, or choose territories with --territories USA."
			}
			return shared.WithNotFoundRecovery(fmt.Errorf("iap availabilities available-territories: %w", err), "--iap-id", hint)
		}
		if err := fs.Set("id", availability.Data.ID); err != nil {
			return fmt.Errorf("iap availabilities available-territories: %w", err)
		}
		return listByID(ctx, args)
	}
	return cmd
}
