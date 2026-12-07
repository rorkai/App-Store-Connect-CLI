package performance

import (
	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewPerformanceCommand returns the performance command group.
func NewPerformanceCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "performance",
		ShortUsage: "asc performance <subcommand> [flags]",
		ShortHelp:  "Access performance metrics and diagnostic logs.",
		LongHelp: `Access performance metrics and diagnostic logs.

Examples:
  asc performance metrics list --app "APP_ID"
  asc performance metrics view --build-id "BUILD_ID"
  asc performance diagnostics list --build-id "BUILD_ID"
  asc performance diagnostics view --id "SIGNATURE_ID"
  asc performance download --build-id "BUILD_ID" --output ./metrics.json`,
	},
		newPerformanceMetricsCommand(d),
		newPerformanceOverviewCommand(d),
		newPerformanceDiagnosticsCommand(d),
		newPerformanceDownloadCommand(d),
	)
}
