package appclips

import (
	"context"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newAppClipDomainStatusCommand returns the domain status command group.
func newAppClipDomainStatusCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "domain-status",
		ShortUsage: "asc app-clips domain-status <subcommand> [flags]",
		ShortHelp:  "Fetch App Clip domain status for a build bundle.",
		LongHelp: `Fetch App Clip domain status for a build bundle.

Examples:
  asc app-clips domain-status cache --build-bundle-id "BUILD_BUNDLE_ID"
  asc app-clips domain-status debug --build-bundle-id "BUILD_BUNDLE_ID"`,
	},
		newAppClipDomainStatusCacheCommand(d),
		newAppClipDomainStatusDebugCommand(d),
	)
}

// newAppClipDomainStatusCacheCommand fetches domain cache status for a build bundle.
func newAppClipDomainStatusCacheCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "cache",
		ShortUsage: "asc app-clips domain-status cache --build-bundle-id \"BUILD_BUNDLE_ID\"",
		ShortHelp:  "Get App Clip domain cache status for a build bundle.",
		LongHelp: `Get App Clip domain cache status for a build bundle.

Examples:
  asc app-clips domain-status cache --build-bundle-id "BUILD_BUNDLE_ID"`,
		IDFlag:             "build-bundle-id",
		IDUsage:            "Build bundle ID",
		RequiredDiagnostic: true,
		Deps:               d,
		Fetch: func(ctx context.Context, client *asc.Client, buildBundleID string) (any, error) {
			resp, err := client.GetBuildBundleAppClipDomainCacheStatus(ctx, buildBundleID)
			if err != nil {
				if asc.IsNotFound(err) {
					return asc.NewAppClipDomainStatusResult(buildBundleID, nil), nil
				}
				return nil, err
			}
			return asc.NewAppClipDomainStatusResult(buildBundleID, resp), nil
		},
	})
}

// newAppClipDomainStatusDebugCommand fetches domain debug status for a build bundle.
func newAppClipDomainStatusDebugCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "debug",
		ShortUsage: "asc app-clips domain-status debug --build-bundle-id \"BUILD_BUNDLE_ID\"",
		ShortHelp:  "Get App Clip domain debug status for a build bundle.",
		LongHelp: `Get App Clip domain debug status for a build bundle.

Examples:
  asc app-clips domain-status debug --build-bundle-id "BUILD_BUNDLE_ID"`,
		IDFlag:             "build-bundle-id",
		IDUsage:            "Build bundle ID",
		RequiredDiagnostic: true,
		Deps:               d,
		Fetch: func(ctx context.Context, client *asc.Client, buildBundleID string) (any, error) {
			resp, err := client.GetBuildBundleAppClipDomainDebugStatus(ctx, buildBundleID)
			if err != nil {
				if asc.IsNotFound(err) {
					return asc.NewAppClipDomainStatusResult(buildBundleID, nil), nil
				}
				return nil, err
			}
			return asc.NewAppClipDomainStatusResult(buildBundleID, resp), nil
		},
	})
}
