package buildbundles

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewBuildBundlesCommand returns the build-bundles command with subcommands,
// built on d.
func NewBuildBundlesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "build-bundles",
		ShortUsage: "asc build-bundles <subcommand> [flags]",
		ShortHelp:  "Manage build bundles and App Clip data.",
		LongHelp: `Manage build bundles and App Clip data.

Examples:
  asc build-bundles list --build-id "BUILD_ID"
  asc build-bundles file-sizes list --id "BUILD_BUNDLE_ID"
  asc build-bundles app-clip cache-status view --id "BUILD_BUNDLE_ID"
  asc build-bundles app-clip debug-status view --id "BUILD_BUNDLE_ID"
  asc build-bundles app-clip invocations list --id "BUILD_BUNDLE_ID"`,
	},
		newBuildBundlesListCommand(d),
		newBuildBundleFileSizesCommand(d),
		newBuildBundlesAppClipCommand(d),
	)
}

// newBuildBundlesListCommand returns the build bundles list subcommand built on d.
func newBuildBundlesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	buildID := shared.BindResourceIDFlag(fs, "build-id", "builds", "Build ID")
	shared.BindFlagAlias(fs, "build", "build-id")
	limit := fs.Int("limit", 0, "Maximum included build bundles (1-50)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc build-bundles list [flags]",
		ShortHelp:  "List build bundles for a build.",
		LongHelp: `List build bundles for a build.

Examples:
  asc build-bundles list --build-id "BUILD_ID"
  asc build-bundles list --build-id "BUILD_ID" --limit 10`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "build-bundles list", 50); err != nil {
				return err
			}

			buildValue := strings.TrimSpace(*buildID)
			if buildValue == "" {
				return d.RequiredFlag("--build-id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("build-bundles list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.BuildBundlesOption{}
			if *limit > 0 {
				opts = append(opts, asc.WithBuildBundlesLimit(*limit))
			}

			resp, err := client.GetBuildBundlesForBuild(requestCtx, buildValue, opts...)
			if err != nil {
				return fmt.Errorf("build-bundles list: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newBuildBundleFileSizesCommand returns the build bundle file sizes command group built on d.
func newBuildBundleFileSizesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "file-sizes",
		ShortUsage: "asc build-bundles file-sizes <subcommand> [flags]",
		ShortHelp:  "Manage build bundle file size data.",
		LongHelp: `Manage build bundle file size data.

Examples:
  asc build-bundles file-sizes list --id "BUILD_BUNDLE_ID"
  asc build-bundles file-sizes list --id "BUILD_BUNDLE_ID" --paginate`,
	},
		newBuildBundleFileSizesListCommand(d),
	)
}

// newBuildBundleFileSizesListCommand returns the list subcommand built on d.
func newBuildBundleFileSizesListCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Name:       "list",
		ShortUsage: "asc build-bundles file-sizes list [flags]",
		ShortHelp:  "List build bundle file sizes.",
		LongHelp: `List build bundle file sizes.

With --build-id, the command finds the bundle of the build. A build with
several bundles, such as an app with an App Clip, needs --id; the error lists
their IDs.

Examples:
  asc build-bundles file-sizes list --id "BUILD_BUNDLE_ID"
  asc build-bundles file-sizes list --build-id "BUILD_ID"
  asc build-bundles file-sizes list --id "BUILD_BUNDLE_ID" --limit 100
  asc build-bundles file-sizes list --id "BUILD_BUNDLE_ID" --paginate`,
		ParentFlag:      "id",
		ParentUsage:     "Build bundle ID",
		LookupFlag:      "build-id",
		LookupFlagUsage: "Build ID, for a build with one bundle",
		LookupFlagType:  "builds",
		LookupParent: func(ctx context.Context, client *asc.Client, buildID string) (string, error) {
			return onlyBundleOfBuild(ctx, d, client, buildID)
		},
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		Deps:                 d,
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetBuildBundleFileSizes(ctx, id, asc.Limit[asc.BuildBundleFileSizesOption](limit), asc.NextURL[asc.BuildBundleFileSizesOption](next))
		},
	})
}

// onlyBundleOfBuild returns the ID of the one bundle of a build.
func onlyBundleOfBuild(ctx context.Context, d *shared.Deps, client *asc.Client, buildID string) (string, error) {
	const command = "build-bundles file-sizes list"
	bundles, err := client.GetBuildBundlesForBuild(ctx, buildID, asc.WithBuildBundlesLimit(50))
	if err != nil {
		err = fmt.Errorf("%s: find the bundle of the build: %w", command, err)
		return "", shared.WithNotFoundRecovery(err, "--build-id", "--build-id takes a build's ID, not its build number or a build bundle ID. Find it with asc builds list --app APP_ID --output json (data[].id), or pass a build bundle ID with --id.")
	}
	switch len(bundles.Data) {
	case 1:
		return bundles.Data[0].ID, nil
	case 0:
		err := shared.NewValidationError(fmt.Errorf("%s: App Store Connect lists no build bundle for build %q; a build that is still processing may not have one yet", command, shared.SanitizeTerminal(buildID)))
		return "", shared.WithDiagnostic(err, shared.DiagnosticStateNotReady, "--build-id")
	}
	candidates := make([]shared.AmbiguousCandidate, 0, len(bundles.Data))
	for _, bundle := range bundles.Data {
		candidate := shared.AmbiguousCandidate{ID: bundle.ID}
		if bundle.Attributes.BundleID != nil {
			candidate.Label = *bundle.Attributes.BundleID
		}
		if bundle.Attributes.BundleType != nil {
			candidate.Extra = string(*bundle.Attributes.BundleType)
		}
		candidates = append(candidates, candidate)
	}
	return "", d.AmbiguousUsageError(fmt.Errorf("%s: %w", command, shared.AmbiguousError("build bundle", "--id", "build "+buildID, candidates)))
}

// newBuildBundlesAppClipCommand returns the app-clip command group built on d.
func newBuildBundlesAppClipCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "app-clip",
		ShortUsage: "asc build-bundles app-clip <subcommand> [flags]",
		ShortHelp:  "Manage App Clip data for build bundles.",
		LongHelp: `Manage App Clip data for build bundles.

Examples:
  asc build-bundles app-clip cache-status view --id "BUILD_BUNDLE_ID"
  asc build-bundles app-clip debug-status view --id "BUILD_BUNDLE_ID"
  asc build-bundles app-clip invocations list --id "BUILD_BUNDLE_ID"`,
	},
		newBuildBundlesAppClipCacheStatusCommand(d),
		newBuildBundlesAppClipDebugStatusCommand(d),
		newBuildBundlesAppClipInvocationsCommand(d),
	)
}

// newBuildBundlesAppClipCacheStatusCommand returns the cache-status command group built on d.
func newBuildBundlesAppClipCacheStatusCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "cache-status",
		ShortUsage: "asc build-bundles app-clip cache-status <subcommand> [flags]",
		ShortHelp:  "Fetch App Clip domain cache status.",
		LongHelp: `Fetch App Clip domain cache status.

Examples:
  asc build-bundles app-clip cache-status view --id "BUILD_BUNDLE_ID"`,
	},
		newBuildBundlesAppClipCacheStatusGetCommand(d),
	)
}

// newBuildBundlesAppClipCacheStatusGetCommand returns the cache-status get subcommand built on d.
func newBuildBundlesAppClipCacheStatusGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:       d,
		Name:       "view",
		ShortUsage: "asc build-bundles app-clip cache-status view --id \"BUILD_BUNDLE_ID\"",
		ShortHelp:  "View App Clip domain cache status for a build bundle.",
		LongHelp: `View App Clip domain cache status for a build bundle.

Examples:
  asc build-bundles app-clip cache-status view --id "BUILD_BUNDLE_ID"`,
		IDUsage: "Build bundle ID",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			resp, err := client.GetBuildBundleAppClipDomainCacheStatus(ctx, id)
			if err != nil {
				if asc.IsNotFound(err) {
					return asc.NewAppClipDomainStatusResult(id, nil), nil
				}
				return nil, err
			}
			return asc.NewAppClipDomainStatusResult(id, resp), nil
		},
	})
}

// newBuildBundlesAppClipDebugStatusCommand returns the debug-status command group built on d.
func newBuildBundlesAppClipDebugStatusCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "debug-status",
		ShortUsage: "asc build-bundles app-clip debug-status <subcommand> [flags]",
		ShortHelp:  "Fetch App Clip domain debug status.",
		LongHelp: `Fetch App Clip domain debug status.

Examples:
  asc build-bundles app-clip debug-status view --id "BUILD_BUNDLE_ID"`,
	},
		newBuildBundlesAppClipDebugStatusGetCommand(d),
	)
}

// newBuildBundlesAppClipDebugStatusGetCommand returns the debug-status get subcommand built on d.
func newBuildBundlesAppClipDebugStatusGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:       d,
		Name:       "view",
		ShortUsage: "asc build-bundles app-clip debug-status view --id \"BUILD_BUNDLE_ID\"",
		ShortHelp:  "View App Clip domain debug status for a build bundle.",
		LongHelp: `View App Clip domain debug status for a build bundle.

Examples:
  asc build-bundles app-clip debug-status view --id "BUILD_BUNDLE_ID"`,
		IDUsage: "Build bundle ID",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			resp, err := client.GetBuildBundleAppClipDomainDebugStatus(ctx, id)
			if err != nil {
				if asc.IsNotFound(err) {
					return asc.NewAppClipDomainStatusResult(id, nil), nil
				}
				return nil, err
			}
			return asc.NewAppClipDomainStatusResult(id, resp), nil
		},
	})
}

// newBuildBundlesAppClipInvocationsCommand returns the invocations command group built on d.
func newBuildBundlesAppClipInvocationsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "invocations",
		ShortUsage: "asc build-bundles app-clip invocations <subcommand> [flags]",
		ShortHelp:  "Manage App Clip invocations.",
		LongHelp: `Manage App Clip invocations.

Examples:
  asc build-bundles app-clip invocations list --id "BUILD_BUNDLE_ID"
  asc build-bundles app-clip invocations list --id "BUILD_BUNDLE_ID" --paginate`,
	},
		newBuildBundlesAppClipInvocationsListCommand(d),
	)
}

// newBuildBundlesAppClipInvocationsListCommand returns the invocations list subcommand built on d.
func newBuildBundlesAppClipInvocationsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	buildBundleID := fs.String("id", "", "Build bundle ID")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc build-bundles app-clip invocations list [flags]",
		ShortHelp:  "List App Clip invocations for a build bundle.",
		LongHelp: `List App Clip invocations for a build bundle.

Examples:
  asc build-bundles app-clip invocations list --id "BUILD_BUNDLE_ID"
  asc build-bundles app-clip invocations list --id "BUILD_BUNDLE_ID" --limit 50
  asc build-bundles app-clip invocations list --id "BUILD_BUNDLE_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "build-bundles app-clip invocations list", 200); err != nil {
				return err
			}

			buildBundleValue := strings.TrimSpace(*buildBundleID)
			if buildBundleValue == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("build-bundles app-clip invocations list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.BetaAppClipInvocationsOption{
				asc.Limit[asc.BetaAppClipInvocationsOption](*limit),
				asc.NextURL[asc.BetaAppClipInvocationsOption](*next),
			}

			if *paginate {
				paginateOpts := append(opts, asc.Limit[asc.BetaAppClipInvocationsOption](200))
				firstPage, err := client.GetBuildBundleBetaAppClipInvocations(requestCtx, buildBundleValue, paginateOpts...)
				if err != nil {
					if asc.IsNotFoundWithParent(err, asc.ResourceTypeBuildBundles) {
						empty := &asc.BetaAppClipInvocationsResponse{Data: []asc.Resource[asc.BetaAppClipInvocationAttributes]{}}
						return d.PrintOutput(empty, *output.Output, *output.Pretty)
					}
					return fmt.Errorf("build-bundles app-clip invocations list: failed to fetch: %w", err)
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetBuildBundleBetaAppClipInvocations(ctx, buildBundleValue, asc.NextURL[asc.BetaAppClipInvocationsOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("build-bundles app-clip invocations list: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetBuildBundleBetaAppClipInvocations(requestCtx, buildBundleValue, opts...)
			if err != nil {
				if asc.IsNotFoundWithParent(err, asc.ResourceTypeBuildBundles) {
					empty := &asc.BetaAppClipInvocationsResponse{Data: []asc.Resource[asc.BetaAppClipInvocationAttributes]{}}
					return d.PrintOutput(empty, *output.Output, *output.Pretty)
				}
				return fmt.Errorf("build-bundles app-clip invocations list: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}
