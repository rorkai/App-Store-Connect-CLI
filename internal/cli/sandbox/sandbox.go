package sandbox

import (
	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewSandboxCommand returns the sandbox testers command with subcommands,
// built on d.
func NewSandboxCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "sandbox",
		ShortUsage: "asc sandbox <subcommand> [flags]",
		ShortHelp:  "Manage sandbox testers in App Store Connect.",
		LongHelp: `Manage sandbox testers for in-app purchase testing.

Examples:
  asc sandbox list
  asc sandbox list --email "tester@example.com"
  asc sandbox view --id "SANDBOX_TESTER_ID"
  asc sandbox update --id "SANDBOX_TESTER_ID" --territory "US"
  asc sandbox clear-history --id "SANDBOX_TESTER_ID" --confirm
`,
	},
		newSandboxListCommand(d),
		newSandboxGetCommand(d),
		newSandboxUpdateCommand(d),
		newSandboxClearHistoryCommand(d),
	)
}
