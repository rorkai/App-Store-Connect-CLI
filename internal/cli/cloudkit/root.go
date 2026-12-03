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
		ShortHelp:  "Manage CloudKit container schemas.",
		LongHelp: `Manage CloudKit container schemas and management credentials.

Schema operations wrap Xcode's cktool on macOS using a CloudKit management token.

Examples:
  printf '%s' "$CLOUDKIT_MANAGEMENT_TOKEN" | asc cloudkit auth login --token-stdin
  asc cloudkit auth status
  asc cloudkit schema export --team-id TEAM123 --container iCloud.com.example.app --environment development --out schema.ckdb
  asc cloudkit schema validate --team-id TEAM123 --container iCloud.com.example.app --file schema.ckdb
  asc cloudkit schema import --team-id TEAM123 --container iCloud.com.example.app --environment development --file schema.ckdb --validate
  asc cloudkit schema diff --team-id TEAM123 --container iCloud.com.example.app --from development --to production`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			authCommand(d),
			schemaCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}
