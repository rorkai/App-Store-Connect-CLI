package routingcoverage

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewRoutingCoverageCommand returns the routing coverage command group, built
// on d. Its subcommands run unchanged after a deprecation warning. The short
// help avoids the "(deprecated by Apple)" suffix, which would drop the command
// from suggestions although nothing replaces it.
func NewRoutingCoverageCommand(d *shared.Deps) *ffcli.Command {
	group := shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "routing-coverage",
		ShortUsage: "asc routing-coverage <subcommand> [flags]",
		ShortHelp:  "Manage routing app coverage files, which Apple has deprecated.",
		LongHelp: `Manage routing app coverage files.

Apple deprecated geographic coverage files in App Store Connect on
December 10, 2026, and names no replacement. These commands still send the
same requests, and print a deprecation warning on stderr.

Examples:
  asc routing-coverage view --version-id "VERSION_ID"
  asc routing-coverage info --id "COVERAGE_ID"
  asc routing-coverage create --version-id "VERSION_ID" --file ./coverage.geojson
  asc routing-coverage delete --id "COVERAGE_ID" --confirm`,
	},
		newRoutingCoverageGetCommand(d),
		newRoutingCoverageInfoCommand(d),
		newRoutingCoverageCreateCommand(d),
		newRoutingCoverageDeleteCommand(d),
	)
	for _, sub := range group.Subcommands {
		exec := sub.Exec
		sub.Exec = func(ctx context.Context, args []string) error {
			WarnDeprecated(d)
			return exec(ctx, args)
		}
	}
	return group
}

// WarnDeprecated prints a one-line stderr warning that Apple deprecated
// geographic coverage files.
func WarnDeprecated(d *shared.Deps) {
	fmt.Fprintln(d.IO.ErrOut, "Warning: Apple deprecated geographic coverage files in App Store Connect on December 10, 2026, and names no replacement.")
}

func newRoutingCoverageGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:        d,
		FlagSetName: "routing-coverage view",
		Name:        "view",
		ShortUsage:  "asc routing-coverage view --version-id \"VERSION_ID\"",
		ShortHelp:   "View routing app coverage for a version.",
		LongHelp: `View routing app coverage for an App Store version.

Examples:
  asc routing-coverage view --version-id "VERSION_ID"`,
		IDFlag:  "version-id",
		IDUsage: "App Store version ID (required)",
		IDType:  "appStoreVersions",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetRoutingAppCoverageForVersion(ctx, id)
		},
	})
}

func newRoutingCoverageInfoCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		FlagSetName: "routing-coverage info",
		Name:        "info",
		ShortUsage:  "asc routing-coverage info --id \"COVERAGE_ID\"",
		ShortHelp:   "Get routing app coverage by ID.",
		LongHelp: `Get routing app coverage by ID.

Examples:
  asc routing-coverage info --id "COVERAGE_ID"`,
		IDUsage: "Routing app coverage ID (required)",
		IDType:  "routingAppCoverages",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetRoutingAppCoverage(ctx, id)
		},
		Deps: d,
	})
}

const failedCoverageHint = "App Store Connect could not process this file. Check its ID, state and errors with `asc routing-coverage view --version-id VERSION_ID`. If it is still FAILED, delete it with `asc routing-coverage delete --id COVERAGE_ID --confirm`, then upload a corrected file."

func newRoutingCoverageCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("routing-coverage create", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (required)")
	filePath := fs.String("file", "", "Path to routing coverage file (required)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc routing-coverage create --version-id \"VERSION_ID\" --file ./coverage.geojson",
		ShortHelp:  "Upload routing app coverage for a version.",
		LongHelp: `Upload routing app coverage for an App Store version.

Examples:
  asc routing-coverage create --version-id "VERSION_ID" --file ./coverage.geojson`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			versionValue := strings.TrimSpace(*versionID)
			if versionValue == "" {
				return d.RequiredFlag("--version-id")
			}

			pathValue := strings.TrimSpace(*filePath)
			if pathValue == "" {
				return d.RequiredFlag("--file")
			}

			prepared, err := prepareRoutingCoverageFile(d, pathValue, asc.ComputeChecksumFromReader)
			if err != nil {
				return fmt.Errorf("routing-coverage create: %w", err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("routing-coverage create: %w", err)
			}

			commitResp, err := uploadPreparedRoutingCoverageFile(ctx, d, client, versionValue, "", prepared)
			if err != nil {
				return fmt.Errorf("routing-coverage create: %w", err)
			}
			if err := shared.DeliveryFailure("routing coverage", commitResp.Data.ID, commitResp.Data.Attributes.AssetDeliveryState, failedCoverageHint,
				"COVERAGE_ID", shared.ShellQuoteFlagValueOr(commitResp.Data.ID, "COVERAGE_ID"),
				"VERSION_ID", shared.ShellQuoteFlagValueOr(versionValue, "VERSION_ID"),
			); err != nil {
				return fmt.Errorf("routing-coverage create: %w", err)
			}

			return d.PrintOutput(commitResp, *output.Output, *output.Pretty)
		},
	}
}

func newRoutingCoverageDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:        d,
		FlagSetName: "routing-coverage delete",
		Name:        "delete",
		ShortUsage:  "asc routing-coverage delete --id \"COVERAGE_ID\" --confirm",
		ShortHelp:   "Delete routing app coverage.",
		LongHelp: `Delete routing app coverage.

Examples:
  asc routing-coverage delete --id "COVERAGE_ID" --confirm`,
		IDFlag:  "id",
		IDUsage: "Routing app coverage ID (required)",
		IDType:  "routingAppCoverages",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteRoutingAppCoverage(ctx, id)
		},
		Result: func(id string) any {
			return &asc.DeleteResult{ID: id, Deleted: true}
		},
	})
}
