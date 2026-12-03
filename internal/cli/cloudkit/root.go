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
		ShortHelp:  "Manage CloudKit schemas and records.",
		LongHelp: `Manage CloudKit container schemas, credentials, and public-database records.

Schema operations wrap Xcode's cktool with CloudKit management tokens.
Public-database record queries and batched upserts use CloudKit Web Services
with Server-to-Server ECDSA keys so they work cross-platform in headless CI.

Examples:
  asc cloudkit auth login --type management --token MANAGEMENT_TOKEN
  asc cloudkit auth login --type server-key --name prod --key-id KEY_ID --private-key ./eckey.pem
  asc cloudkit auth status
  asc cloudkit schema export --team-id TEAM123 --container iCloud.com.example.app --environment development --out schema.ckdb
  asc cloudkit schema diff --team-id TEAM123 --container iCloud.com.example.app --from development --to production
  asc cloudkit records query --container iCloud.com.example.app --environment development --type Article --output json
  asc cloudkit records upsert --container iCloud.com.example.app --environment development --type Article --file records.json --dry-run`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			authCommand(d),
			schemaCommand(d),
			recordsCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}
