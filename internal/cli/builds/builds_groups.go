package builds

import (
	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/testflight"
)

// newBuildsGroupsCommand returns the build beta-groups command group.
func newBuildsGroupsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "groups",
		ShortUsage: "asc builds groups <subcommand> [flags]",
		ShortHelp:  "View TestFlight beta groups for builds.",
		LongHelp: `View TestFlight beta groups for builds.

Examples:
  asc builds groups list --build-id "BUILD_ID"`,
	},
		testflight.BuildGroupsListCommandWith(d, testflight.BuildGroupsListCommandConfig{
			ShortUsage: "asc builds groups list --build-id \"BUILD_ID\" [flags]",
			ShortHelp:  "List TestFlight beta groups that contain a build.",
			LongHelp: `List TestFlight beta groups that contain a build.

The membership lookup resolves the build's app and
automatically fetches all required pages. The lookup uses the documented
betaGroups build filter and checks inverse group-to-build relationships for
all-build access. The command returns the same structured membership result as
asc testflight groups list --build-id.

JSON output has groups, which says how each group gets the build (membership),
and data, which lists the same groups as betaGroups resources with name,
isInternalGroup, and hasAccessToAllBuilds.

Examples:
  asc builds groups list --build-id "BUILD_ID"
  asc builds groups list --build-id "BUILD_ID" --output table`,
			ErrorPrefix: "builds groups list",
		}),
	)
}
