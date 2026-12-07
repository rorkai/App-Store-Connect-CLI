package marketplace

import (
	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewMarketplaceCommand returns the marketplace command with subcommands, built
// on d.
func NewMarketplaceCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "marketplace",
		ShortUsage: "asc marketplace <subcommand> [flags]",
		ShortHelp:  "Manage marketplace resources.",
		LongHelp: `Manage marketplace resources.

Examples:
  asc marketplace search-details view --app "APP_ID"
  asc marketplace webhooks list`,
	},
		newMarketplaceSearchDetailsCommand(d),
		newMarketplaceWebhooksCommand(d),
	)
}
