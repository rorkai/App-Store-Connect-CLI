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
		ShortHelp:  "Manage CloudKit teams, containers, and schemas.",
		LongHelp: `Manage CloudKit teams, containers, and schemas.

Teams, containers, roles, record types, settings, members, and API tokens use
the CloudKit management API with the token in CLOUDKIT_MANAGEMENT_TOKEN.
Schema operations wrap Xcode's cktool on macOS. cktool reads the CloudKit
management token from CLOUDKIT_MANAGEMENT_TOKEN, or uses the token saved with
xcrun cktool save-token --type management.

Examples:
  asc cloudkit teams list
  asc cloudkit containers list --team-id TEAM123
  asc cloudkit roles list --team-id TEAM123 --container iCloud.com.example.app --environment production
  asc cloudkit tokens list --team-id TEAM123 --container iCloud.com.example.app --environment production
  asc cloudkit schema export --team-id TEAM123 --container iCloud.com.example.app --environment development --out schema.ckdb
  asc cloudkit schema validate --team-id TEAM123 --container iCloud.com.example.app --file schema.ckdb
  asc cloudkit schema import --team-id TEAM123 --container iCloud.com.example.app --environment development --file schema.ckdb --validate
  asc cloudkit schema diff --team-id TEAM123 --container iCloud.com.example.app --from development --to production`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			teamsCommand(d),
			containersCommand(d),
			schemaCommand(d),
			rolesCommand(d),
			recordTypesCommand(d),
			settingsCommand(d),
			membersCommand(d),
			tokensCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}
