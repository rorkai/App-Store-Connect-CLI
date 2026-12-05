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
		ShortHelp:  "Manage CloudKit teams, containers and subscriptions.",
		LongHelp: `Manage CloudKit teams, containers and subscriptions over Apple's CloudKit
HTTPS APIs.

Teams and containers use a CloudKit management token from
CLOUDKIT_MANAGEMENT_TOKEN, or one saved with asc cloudkit auth login. Create
the token in CloudKit Console under Settings > Tokens & Keys. Subscriptions
use a server-to-server key or a CloudKit user token; see
asc cloudkit subscriptions --help.

Examples:
  pbpaste | asc cloudkit auth login --type management --token-stdin
  asc cloudkit auth status
  asc cloudkit teams list
  asc cloudkit containers list --paginate
  asc cloudkit subscriptions list --container iCloud.com.example.app --environment development`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			authCommand(d),
			teamsCommand(d),
			containersCommand(d),
			schemaCommand(d),
			recordsCommand(d),
			zonesCommand(d),
			subscriptionsCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}
