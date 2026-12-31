package xcodecloud

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type xcodeCloudBuildRunsListFlags struct {
	fs         *flag.FlagSet
	workflowID *string
	productID  *string
	appID      *string
	sort       *string
	limit      *int
	next       *string
	paginate   *bool
	output     shared.OutputFlags
}

func bindXcodeCloudBuildRunsListFlags(d *shared.Deps, fs *flag.FlagSet) xcodeCloudBuildRunsListFlags {
	return xcodeCloudBuildRunsListFlags{
		fs:         fs,
		workflowID: shared.BindResourceIDFlag(fs, "workflow-id", "ciWorkflows", "Workflow ID to list build runs for"),
		productID:  shared.BindResourceIDFlag(fs, "product-id", "ciProducts", "Xcode Cloud product ID to list build runs for"),
		appID:      fs.String("app", "", "List build runs of every workflow of the app: "+xcodeCloudAppFlagUsage),
		sort:       fs.String("sort", "", "Sort by number or -number"),
		limit:      fs.Int("limit", 0, shared.LimitFlagUsage(200)),
		next:       fs.String("next", "", shared.NextFlagUsage),
		paginate:   fs.Bool("paginate", false, shared.PaginateFlagUsage),
		output:     d.BindOutputFlags(fs),
	}
}

// newXcodeCloudBuildRunsCommand returns the xcode-cloud build-runs subcommand.
func newXcodeCloudBuildRunsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("build-runs", flag.ExitOnError)

	flags := bindXcodeCloudBuildRunsListFlags(d, fs)

	return &ffcli.Command{
		Name:       "build-runs",
		ShortUsage: "asc xcode-cloud build-runs [flags]",
		ShortHelp:  "Manage Xcode Cloud build runs.",
		LongHelp: `Manage Xcode Cloud build runs.

Examples:
  asc xcode-cloud build-runs --workflow-id "WORKFLOW_ID"
  asc xcode-cloud build-runs --workflow-id "WORKFLOW_ID" --sort "-number"
  asc xcode-cloud build-runs list --workflow-id "WORKFLOW_ID"
  asc xcode-cloud build-runs view --id "BUILD_RUN_ID"
  asc xcode-cloud build-runs builds --run-id "BUILD_RUN_ID"
  asc xcode-cloud build-runs --workflow-id "WORKFLOW_ID" --limit 50
  asc xcode-cloud build-runs --workflow-id "WORKFLOW_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newXcodeCloudBuildRunsListCommand(d),
			newXcodeCloudBuildRunsGetCommand(d),
			newXcodeCloudBuildRunsBuildsCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return xcodeCloudBuildRunsList(ctx, d, "xcode-cloud build-runs", flags)
		},
	}
}

func newXcodeCloudBuildRunsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	flags := bindXcodeCloudBuildRunsListFlags(d, fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc xcode-cloud build-runs list [flags]",
		ShortHelp:  "List Xcode Cloud build runs for a workflow, product or app.",
		LongHelp: `List Xcode Cloud build runs for a workflow, product or app.

Pass one of --workflow-id, --product-id and --app. Without them, the command
uses the app from ASC_APP_ID or the config file.

Examples:
  asc xcode-cloud build-runs list --workflow-id "WORKFLOW_ID"
  asc xcode-cloud build-runs list --app "APP_ID" --sort "-number"
  asc xcode-cloud build-runs list --product-id "PRODUCT_ID"
  asc xcode-cloud build-runs list --workflow-id "WORKFLOW_ID" --sort "-number"
  asc xcode-cloud build-runs list --workflow-id "WORKFLOW_ID" --limit 50
  asc xcode-cloud build-runs list --workflow-id "WORKFLOW_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			return xcodeCloudBuildRunsList(ctx, d, "xcode-cloud build-runs list", flags)
		},
	}
}

func newXcodeCloudBuildRunsGetCommand(d *shared.Deps) *ffcli.Command {
	var include []string
	cmd := shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "view",
		ShortUsage: "asc xcode-cloud build-runs view --id \"BUILD_RUN_ID\"",
		ShortHelp:  "View details for a build run.",
		LongHelp: `View details for a build run.

--include adds the related resources to the response's "included" array, which
only JSON output prints. For a relationship with many resources, Apple may
include only some of them.

Examples:
  asc xcode-cloud build-runs view --id "BUILD_RUN_ID"
  asc xcode-cloud build-runs view --id "BUILD_RUN_ID" --include sourceBranchOrTag --output json
  asc xcode-cloud build-runs view --id "BUILD_RUN_ID" --output table`,
		IDFlag:           "id",
		IDUsage:          "Build run ID",
		IDType:           "ciBuildRuns",
		FetchErrorPrefix: "xcode-cloud build-runs view",
		Deps:             d,
		ContextTimeout: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return contextWithXcodeCloudTimeout(d, ctx, 0)
		},
		Flags: shared.IncludeFlag(d, &include, "builds", "workflow", "product", "sourceBranchOrTag", "destinationBranch", "pullRequest"),
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetCiBuildRun(ctx, id, asc.WithCiBuildRunInclude(include...))
		},
	})
	shared.BindFlagAlias(cmd.FlagSet, "run-id", "id")
	return cmd
}

func newXcodeCloudBuildRunsBuildsCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Name:       "builds",
		ShortUsage: "asc xcode-cloud build-runs builds [flags]",
		ShortHelp:  "List builds for a build run.",
		LongHelp: `List builds for a build run.

Examples:
  asc xcode-cloud build-runs builds --run-id "BUILD_RUN_ID"
  asc xcode-cloud build-runs builds --run-id "BUILD_RUN_ID" --output table
  asc xcode-cloud build-runs builds --run-id "BUILD_RUN_ID" --limit 50
  asc xcode-cloud build-runs builds --run-id "BUILD_RUN_ID" --paginate`,
		ParentFlag:           "run-id",
		ParentUsage:          "Build run ID to list builds for",
		ParentType:           "ciBuildRuns",
		PaginateIgnoresLimit: true,
		FetchErrorPrefix:     "xcode-cloud build-runs builds",
		Deps:                 d,
		ContextTimeout: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return contextWithXcodeCloudTimeout(d, ctx, 0)
		},
		FetchPage: func(ctx context.Context, client *asc.Client, runID string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetCiBuildRunBuilds(ctx, runID, asc.Limit[asc.CiBuildRunBuildsOption](limit), asc.NextURL[asc.CiBuildRunBuildsOption](next))
		},
	})
}

func xcodeCloudBuildRunsList(ctx context.Context, d *shared.Deps, command string, flags xcodeCloudBuildRunsListFlags) error {
	if err := d.ValidatePaginationFlags(ctx, flags.fs, command, 200, "sort", "product-id", "app"); err != nil {
		return err
	}
	workflowID := strings.TrimSpace(*flags.workflowID)
	productID := strings.TrimSpace(*flags.productID)
	next := strings.TrimSpace(*flags.next)
	var appSelector shared.AppSelector
	if next == "" {
		selected := 0
		for _, name := range []string{"workflow-id", "product-id", "app"} {
			if shared.FlagProvided(flags.fs, name) {
				selected++
			}
		}
		if selected > 1 {
			conflicting := "--product-id"
			if shared.FlagProvided(flags.fs, "app") {
				conflicting = "--app"
			}
			return shared.WithDiagnostic(d.InvalidUsageError("--workflow-id, --product-id, and --app are mutually exclusive"), shared.DiagnosticConflictingInput, conflicting)
		}
		if err := d.RejectBlankFlags(flags.fs, "product-id", "app"); err != nil {
			return err
		}
		// A blank --workflow-id must not widen the list to the configured app.
		if productID == "" && !shared.FlagProvided(flags.fs, "workflow-id") {
			appSelector = d.ResolveAppSelector(*flags.appID)
		}
		if workflowID == "" && productID == "" && appSelector.Value == "" {
			fmt.Fprintln(d.IO.ErrOut, `Error: --workflow-id is required. Find workflow IDs with: asc xcode-cloud workflows list --app "APP_ID". Or pass --app to list the runs of every workflow.`)
			return shared.MissingRequiredUsageError("--workflow-id")
		}
	}
	if err := shared.ValidateSort(*flags.sort, "number", "-number"); err != nil {
		return d.UsageErr(err)
	}

	fetch := func(ctx context.Context, client *asc.Client, limit int, next string) (asc.PaginatedResponse, error) {
		opts := []asc.CiBuildRunsOption{
			asc.WithCiBuildRunsSort(*flags.sort),
			asc.Limit[asc.CiBuildRunsOption](limit),
			asc.NextURL[asc.CiBuildRunsOption](next),
		}
		if productID == "" && appSelector.Value == "" {
			return client.GetCiBuildRuns(ctx, workflowID, opts...)
		}
		ctx = asc.WithNoRedirectReads(ctx)
		if productID == "" {
			var err error
			if productID, err = resolveXcodeCloudProductID(ctx, client, appSelector); err != nil {
				return nil, err
			}
		}
		next, err := client.ValidateNoRedirectReadContinuation(ctx, next, fmt.Sprintf("/v1/ciProducts/%s/buildRuns", url.PathEscape(productID)))
		if err != nil {
			return nil, err
		}
		return client.GetCiProductBuildRuns(ctx, productID, append(opts, asc.NextURL[asc.CiBuildRunsOption](next))...)
	}
	return runXcodeCloudPaginatedList(
		ctx, d, *flags.limit, next, *flags.paginate, *flags.output.Output, *flags.output.Pretty, "xcode-cloud build-runs",
		fetch,
		func(ctx context.Context, client *asc.Client, next string) (asc.PaginatedResponse, error) {
			return fetch(ctx, client, 0, next)
		},
	)
}
