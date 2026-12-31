package eula

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewEULACommand returns the end user license agreements command with
// subcommands, built on d.
func NewEULACommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "eula",
		ShortUsage: "asc eula <subcommand> [flags]",
		ShortHelp:  "Manage End User License Agreements (EULA).",
		LongHelp: `Manage End User License Agreements (EULA).

Examples:
  asc eula view --id "EULA_ID"
  asc eula view --app "APP_ID"
  asc eula list --app "APP_ID"
  asc eula create --app "APP_ID" --agreement-text "Terms..." --territory "US,Canada"
  asc eula update --id "EULA_ID" --agreement-text "Updated terms"
  asc eula update --id "EULA_ID" --territory "US,Canada"
  asc eula delete --id "EULA_ID" --confirm`,
	},
		newEULAGetCommand(d),
		newEULAListCommand(d),
		newEULACreateCommand(d),
		newEULAUpdateCommand(d),
		newEULADeleteCommand(d),
	)
}

// newEULAGetCommand returns the eula view subcommand built on d.
func newEULAGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("view", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "id", "endUserLicenseAgreements", "EULA ID")
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc eula view --id \"EULA_ID\" | asc eula view --app \"APP_ID\"",
		ShortHelp:  "View an EULA by ID or app.",
		LongHelp: `View an End User License Agreement (EULA).

Examples:
  asc eula view --id "EULA_ID"
  asc eula view --app "APP_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			idValue := strings.TrimSpace(*id)
			appValue := ""
			if idValue == "" {
				appValue = d.ResolveAppID(*appID)
			}
			if idValue == "" && appValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --id or --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("")
			}
			if idValue != "" && strings.TrimSpace(*appID) != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --id and --app are mutually exclusive")
				return flag.ErrHelp
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("eula view: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			var resp *asc.EndUserLicenseAgreementResponse
			if appValue != "" {
				resp, err = client.GetEndUserLicenseAgreementForApp(requestCtx, appValue)
			} else {
				resp, err = client.GetEndUserLicenseAgreement(requestCtx, idValue)
			}
			if err != nil {
				return fmt.Errorf("eula view: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newEULAListCommand returns the eula list subcommand built on d.
func newEULAListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc eula list --app \"APP_ID\"",
		ShortHelp:  "List the EULA for an app.",
		LongHelp: `List the End User License Agreement (EULA) for an app.

Examples:
  asc eula list --app "APP_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			appValue := d.ResolveAppID(*appID)
			if appValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("eula list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetEndUserLicenseAgreementForApp(requestCtx, appValue)
			if err != nil {
				return fmt.Errorf("eula list: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newEULACreateCommand returns the eula create subcommand built on d.
func newEULACreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("create", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	agreementText := fs.String("agreement-text", "", "Agreement text")
	territories := shared.BindOnceCSVFlag(fs, "territory", "Territory inputs, comma-separated (accepts alpha-2, alpha-3, or exact English country names)")
	allTerritories := fs.Bool("all-territories", false, "Use every current App Store territory")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc eula create --app \"APP_ID\" --agreement-text \"Terms\" (--territory \"US,Canada\" | --all-territories)",
		ShortHelp:  "Create an EULA for an app.",
		LongHelp: `Create an End User License Agreement (EULA).

The agreement applies only in the given territories; elsewhere Apple's standard
agreement stays in place.

Examples:
  asc eula create --app "APP_ID" --agreement-text "Terms..." --all-territories
  asc eula create --app "APP_ID" --agreement-text "Terms..." --territory "US,Canada"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			appValue := d.ResolveAppID(*appID)
			if appValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}
			agreementValue := strings.TrimSpace(*agreementText)
			if agreementValue == "" {
				return d.RequiredFlag("--agreement-text")
			}

			territoryIDs, err := shared.NormalizeASCTerritoryCSV(territories.String())
			if err != nil {
				return d.UsageErr(shared.TerritoryFlagError("--territory", err))
			}
			if *allTerritories && shared.FlagProvided(fs, "territory") {
				return allTerritoriesConflict(d)
			}
			if len(territoryIDs) == 0 && !*allTerritories {
				return d.RequiredFlagError("--territory", "--territory is required (or --all-territories)")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("eula create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if *allTerritories {
				territoryIDs, err = shared.FetchTerritoryCatalogIDs(requestCtx, client)
				if err != nil {
					return fmt.Errorf("eula create: %w", err)
				}
			}

			resp, err := client.CreateEndUserLicenseAgreement(requestCtx, appValue, agreementValue, territoryIDs)
			if err != nil {
				return fmt.Errorf("eula create: failed to create: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func allTerritoriesConflict(d *shared.Deps) error {
	return shared.WithDiagnostic(d.UsageError("--territory and --all-territories are mutually exclusive"), shared.DiagnosticConflictingInput, "--all-territories")
}

// newEULAUpdateCommand returns the eula update subcommand built on d.
func newEULAUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("update", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "id", "endUserLicenseAgreements", "EULA ID")
	agreementText := fs.String("agreement-text", "", "Agreement text")
	territories := shared.BindOnceCSVFlag(fs, "territory", "Territory inputs, comma-separated (accepts alpha-2, alpha-3, or exact English country names)")
	shared.ReplacingListFlags(fs, "territory")
	allTerritories := fs.Bool("all-territories", false, "Use every current App Store territory")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc eula update --id \"EULA_ID\" [--agreement-text \"Terms\"] [--territory \"US,Canada\" | --all-territories]",
		ShortHelp:  "Update an EULA.",
		LongHelp: `Update an End User License Agreement (EULA).

Examples:
  asc eula update --id "EULA_ID" --agreement-text "Updated terms"
  asc eula update --id "EULA_ID" --territory "US,Canada"
  asc eula update --id "EULA_ID" --all-territories`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			idValue := strings.TrimSpace(*id)
			if idValue == "" {
				return d.RequiredFlag("--id")
			}

			var agreementValue *string
			if strings.TrimSpace(*agreementText) != "" {
				value := strings.TrimSpace(*agreementText)
				agreementValue = &value
			}

			territoryIDs, err := shared.NormalizeASCTerritoryFlagCSV("--territory", territories.String())
			if err != nil {
				return d.UsageErr(err)
			}
			if *allTerritories && shared.FlagProvided(fs, "territory") {
				return allTerritoriesConflict(d)
			}
			if agreementValue == nil && len(territoryIDs) == 0 && !*allTerritories {
				return d.UpdateFlagRequired(fs, agreementText, territories, allTerritories)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("eula update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if *allTerritories {
				territoryIDs, err = shared.FetchTerritoryCatalogIDs(requestCtx, client)
				if err != nil {
					return fmt.Errorf("eula update: %w", err)
				}
			}

			resp, err := client.UpdateEndUserLicenseAgreement(requestCtx, idValue, agreementValue, territoryIDs)
			if err != nil {
				return fmt.Errorf("eula update: failed to update: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newEULADeleteCommand returns the eula delete subcommand built on d.
func newEULADeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:       d,
		Name:       "delete",
		ShortUsage: "asc eula delete --id \"EULA_ID\" --confirm",
		ShortHelp:  "Delete an EULA.",
		LongHelp: `Delete an End User License Agreement (EULA).

Examples:
  asc eula delete --id "EULA_ID" --confirm`,
		IDFlag:  "id",
		IDUsage: "EULA ID",
		IDType:  "endUserLicenseAgreements",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteEndUserLicenseAgreement(ctx, id)
		},
		Result: func(id string) any {
			return &asc.DeleteResult{ID: id, Deleted: true}
		},
	})
}
