package cloudkit

import (
	"context"
	"flag"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewCommand returns the CloudKit command group on d.
func NewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "cloudkit",
		ShortUsage: "asc cloudkit <subcommand> [flags]",
		ShortHelp:  "Manage CloudKit teams and containers.",
		LongHelp: `Manage CloudKit teams and containers over Apple's CloudKit HTTPS APIs.

Teams and containers use a CloudKit management token from
CLOUDKIT_MANAGEMENT_TOKEN, or one saved with asc cloudkit auth login. Create
the token in CloudKit Console under Settings > Tokens & Keys.

Examples:
  pbpaste | asc cloudkit auth login --type management --token-stdin
  asc cloudkit auth status
  asc cloudkit teams list
  asc cloudkit containers list --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			authCommand(d),
			teamsCommand(d),
			containersCommand(d),
			schemaCommand(d),
			recordsCommand(d),
			zonesCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}
