package xcodecloud

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const xcodeCloudAppFlagUsage = "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID env)"

func resolveXcodeCloudAppID(ctx context.Context, client *asc.Client, appSelector shared.AppSelector) (string, error) {
	if strings.TrimSpace(appSelector.Value) == "" {
		return "", nil
	}

	return shared.ResolveScopedAppID(ctx, client, appSelector)
}

// resolveXcodeCloudProductID returns the ID of the app's Xcode Cloud product.
func resolveXcodeCloudProductID(ctx context.Context, client *asc.Client, appSelector shared.AppSelector) (string, error) {
	appID, err := resolveXcodeCloudAppID(ctx, client, appSelector)
	if err != nil {
		return "", err
	}
	if appID == "" {
		return "", shared.WithDiagnostic(shared.NewValidationError(errors.New("--app does not name an app")), shared.DiagnosticInvalidInput, "--app")
	}
	product, err := client.ResolveCiProductForApp(ctx, appID)
	if err != nil {
		return "", classifyXcodeCloudLookupError(err)
	}
	return product.ID, nil
}

// getProductWorkflow reads the workflow and refuses one of another product.
func getProductWorkflow(ctx context.Context, client *asc.Client, workflowID, productID, app string) (*asc.CiWorkflowResource, error) {
	const hint shared.JSONHint = "List the app's workflows with asc xcode-cloud workflows list --app APP_ID."
	resp, err := client.GetCiWorkflow(ctx, workflowID, asc.WithViewInclude([]string{"product"}))
	if err != nil {
		return nil, shared.WithNotFoundRecovery(fmt.Errorf("failed to get workflow: %w", err), "--workflow-id", hint)
	}
	workflow := &resp.Data
	if workflow.Type != asc.ResourceTypeCiWorkflows || workflow.ID != workflowID {
		return nil, fmt.Errorf("workflow lookup did not return the requested workflow %q", workflowID)
	}
	if workflow.Relationships == nil || workflow.Relationships.Product == nil || workflow.Relationships.Product.Data.Type != "ciProducts" || workflow.Relationships.Product.Data.ID == "" {
		return nil, fmt.Errorf("cannot check that workflow %q belongs to app %q: the response does not name the workflow's product", workflowID, app)
	}
	if workflow.Relationships.Product.Data.ID != productID {
		err := shared.NewValidationError(fmt.Errorf("workflow %q does not belong to app %q", workflowID, app))
		return nil, shared.WithRecoveryTemplate(
			shared.WithDiagnostic(err, shared.DiagnosticInvalidInput, "--workflow-id"),
			hint,
			"APP_ID", shared.ShellQuoteFlagValueOr(app, "APP_ID"),
		)
	}
	return workflow, nil
}

// NewXcodeCloudCommand returns the xcode-cloud command with subcommands.
func NewXcodeCloudCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "xcode-cloud",
		ShortUsage: "asc xcode-cloud <subcommand> [flags]",
		ShortHelp:  "Trigger and monitor Xcode Cloud workflows.",
		LongHelp: `Trigger and monitor Xcode Cloud workflows.

Examples:
  asc xcode-cloud workflows --app "APP_ID"
  asc xcode-cloud build-runs --workflow-id "WORKFLOW_ID"
  asc xcode-cloud actions --run-id "BUILD_RUN_ID"
  asc xcode-cloud scm providers list
  asc xcode-cloud run --app "APP_ID" --workflow "WorkflowName" --branch "main"
  asc xcode-cloud run --workflow-id "WORKFLOW_ID" --git-reference-id "REF_ID"
  asc xcode-cloud run --workflow-id "WORKFLOW_ID" --pull-request-id "PR_ID"
  asc xcode-cloud run --source-run-id "BUILD_RUN_ID" --clean
  asc xcode-cloud run --app "APP_ID" --workflow "Deploy" --branch "main" --wait
  asc xcode-cloud status --run-id "BUILD_RUN_ID"
  asc xcode-cloud status --run-id "BUILD_RUN_ID" --wait
  asc xcode-cloud doctor --run-id "BUILD_RUN_ID" --wait`,
	},
		newXcodeCloudRunCommand(d),
		newXcodeCloudStatusCommand(d),
		newXcodeCloudDoctorCommand(d),
		newXcodeCloudProductsCommand(d),
		newXcodeCloudWorkflowsCommand(d),
		newXcodeCloudScmCommand(d),
		newXcodeCloudBuildRunsCommand(d),
		newXcodeCloudActionsCommand(d),
		newXcodeCloudArtifactsCommand(d),
		newXcodeCloudTestResultsCommand(d),
		newXcodeCloudIssuesCommand(d),
		newXcodeCloudMacOSVersionsCommand(d),
		newXcodeCloudXcodeVersionsCommand(d),
	)
}

// newXcodeCloudRunCommand returns the xcode-cloud run subcommand.
func newXcodeCloudRunCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("run", flag.ExitOnError)

	appID := fs.String("app", "", xcodeCloudAppFlagUsage)
	workflowName := fs.String("workflow", "", "Workflow name to trigger")
	workflowID := shared.BindResourceIDFlag(fs, "workflow-id", "ciWorkflows", "Workflow ID to trigger (alternative to --workflow)")
	branch := fs.String("branch", "", "Branch or tag name to build")
	gitReferenceID := shared.BindResourceIDFlag(fs, "git-reference-id", "scmGitReferences", "Git reference ID to build (alternative to --branch)")
	pullRequestID := shared.BindResourceIDFlag(fs, "pull-request-id", "scmPullRequests", "Pull request ID to build")
	sourceRunID := shared.BindResourceIDFlag(fs, "source-run-id", "ciBuildRuns", "Source build run ID to rerun")
	clean := fs.Bool("clean", false, "Request a clean build")
	wait := fs.Bool("wait", false, "Wait for build to complete")
	doctor := fs.Bool("doctor", false, "After waiting, diagnose the completed run and inspect failure logs")
	pollInterval := fs.Duration("poll-interval", 10*time.Second, "Poll interval when waiting")
	timeout := fs.Duration("timeout", 0, "Timeout for Xcode Cloud requests (0 = use ASC_TIMEOUT or 30m default)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "run",
		ShortUsage: "asc xcode-cloud run [flags]",
		ShortHelp:  "Trigger an Xcode Cloud workflow build.",
		LongHelp: `Trigger an Xcode Cloud workflow build.

Standard mode:
- Specify workflow by name (requires --app) or by ID (--workflow-id)
- With --app and --workflow-id, the workflow must belong to the app
- Specify source by branch/tag (--branch or --git-reference-id) or pull request (--pull-request-id)

Rerun mode:
- Use --source-run-id to rerun from an existing build run (without workflow/source selectors)

Diagnostic mode:
- Add --wait and the --doctor flag to return the combined doctor report after completion
- A failed build is report data in diagnostic mode and does not make the command exit non-zero

Examples:
  asc xcode-cloud run --app "123456789" --workflow "CI" --branch "main"
  asc xcode-cloud run --workflow-id "WORKFLOW_ID" --git-reference-id "REF_ID"
  asc xcode-cloud run --workflow-id "WORKFLOW_ID" --pull-request-id "PR_ID"
  asc xcode-cloud run --source-run-id "BUILD_RUN_ID" --clean
  asc xcode-cloud run --app "123456789" --workflow "Deploy" --branch "release/1.0" --wait
  asc xcode-cloud run --app "123456789" --workflow "Deploy" --branch "main" --wait --doctor
  asc xcode-cloud run --app "123456789" --workflow "CI" --branch "main" --wait --poll-interval 30s --timeout 1h`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			// Validate input combinations
			hasWorkflowName := strings.TrimSpace(*workflowName) != ""
			hasWorkflowID := strings.TrimSpace(*workflowID) != ""
			hasBranch := strings.TrimSpace(*branch) != ""
			hasGitRefID := strings.TrimSpace(*gitReferenceID) != ""
			hasPullRequestID := strings.TrimSpace(*pullRequestID) != ""
			hasSourceRunID := strings.TrimSpace(*sourceRunID) != ""
			hasExplicitAppID := strings.TrimSpace(*appID) != ""

			if hasWorkflowName && hasWorkflowID {
				return d.InvalidUsageError("--workflow and --workflow-id are mutually exclusive")
			}
			if hasBranch && hasGitRefID {
				return d.InvalidUsageError("--branch and --git-reference-id are mutually exclusive")
			}
			if (hasBranch || hasGitRefID) && hasPullRequestID {
				return d.InvalidUsageError("--branch, --git-reference-id, and --pull-request-id are mutually exclusive")
			}
			if hasSourceRunID {
				if hasExplicitAppID {
					return d.InvalidUsageError("--app cannot be combined with --source-run-id; source-run-id determines the workflow")
				}
				if hasWorkflowName || hasWorkflowID {
					return d.InvalidUsageError("--source-run-id is mutually exclusive with --workflow and --workflow-id")
				}
				if hasBranch || hasGitRefID || hasPullRequestID {
					return d.InvalidUsageError("--source-run-id is mutually exclusive with --branch, --git-reference-id, and --pull-request-id")
				}
			} else {
				if !hasWorkflowName && !hasWorkflowID {
					fmt.Fprintln(d.IO.ErrOut, "Error: --workflow or --workflow-id is required")
					return shared.MissingRequiredUsageError("")
				}
				if !hasBranch && !hasGitRefID && !hasPullRequestID {
					fmt.Fprintln(d.IO.ErrOut, "Error: --branch, --git-reference-id, or --pull-request-id is required")
					return shared.MissingRequiredUsageError("")
				}
			}
			if *timeout < 0 {
				return d.InvalidUsageError("--timeout must be greater than or equal to 0")
			}
			if *wait && *pollInterval <= 0 {
				return d.InvalidUsageError("--poll-interval must be greater than 0")
			}
			if !*wait && shared.FlagProvided(fs, "poll-interval") {
				return d.UsageError("--poll-interval requires --wait")
			}
			if *doctor && !*wait {
				return d.UsageError("--doctor requires --wait")
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return err
			}

			appSelector := d.ResolveAppSelector(*appID)
			if hasWorkflowName && !hasSourceRunID && appSelector.Value == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required when using --workflow (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("xcode-cloud run: %w", err)
			}

			requestCtx, cancel := contextWithXcodeCloudTimeout(d, ctx, *timeout)
			defer cancel()

			resolvedWorkflowID := strings.TrimSpace(*workflowID)
			var workflowNameForOutput string
			var workflow *asc.CiWorkflowResource
			var gitRef *asc.ScmGitReferenceResource
			resolvedGitRefID := strings.TrimSpace(*gitReferenceID)
			resolvedPullRequestID := strings.TrimSpace(*pullRequestID)
			resolvedSourceRunID := strings.TrimSpace(*sourceRunID)
			var refNameForOutput string
			triggerSource := ""

			if !hasSourceRunID {
				proofCtx := asc.WithNoRedirectReads(requestCtx)
				// Resolve the workflow by name, or check that the ID is the app's.
				if hasWorkflowName || hasExplicitAppID {
					productID, err := resolveXcodeCloudProductID(proofCtx, client, appSelector)
					if err != nil {
						return fmt.Errorf("xcode-cloud run: %w", err)
					}

					if hasWorkflowID {
						workflow, err = getProductWorkflow(proofCtx, client, resolvedWorkflowID, productID, appSelector.Value)
					} else {
						workflow, err = client.ResolveCiWorkflowByName(proofCtx, productID, strings.TrimSpace(*workflowName))
					}
					if err != nil {
						return classifyXcodeCloudLookupError(fmt.Errorf("xcode-cloud run: %w", err))
					}

					resolvedWorkflowID = workflow.ID
					workflowNameForOutput = workflow.Attributes.Name
				}

				if resolvedPullRequestID != "" {
					triggerSource = "pull-request"
				} else {
					// Resolve git reference by name if needed.
					if resolvedGitRefID == "" {
						repo, err := client.GetCiWorkflowRepository(proofCtx, resolvedWorkflowID)
						if err != nil {
							return fmt.Errorf("xcode-cloud run: failed to get workflow repository: %w", err)
						}

						gitRef, err = client.ResolveGitReferenceByName(proofCtx, repo.Data.ID, strings.TrimSpace(*branch))
						if err != nil {
							return classifyXcodeCloudLookupError(fmt.Errorf("xcode-cloud run: %w", err))
						}

						resolvedGitRefID = gitRef.ID
						refNameForOutput = gitRef.Attributes.Name
						triggerSource = "branch"
					} else {
						triggerSource = "git-reference"
					}
				}
			} else {
				sourceRunResp, err := getCiBuildRun(
					asc.WithNoRedirectReads(requestCtx),
					client,
					resolvedSourceRunID,
					asc.WithCiBuildRunInclude("workflow"),
					asc.WithCiBuildRunFields("workflow"),
				)
				if err != nil {
					return fmt.Errorf("xcode-cloud run: failed to resolve source run workflow: %w", err)
				}
				source := sourceRunResp.Data
				if source.Type != asc.ResourceTypeCiBuildRuns || source.ID != resolvedSourceRunID {
					return fmt.Errorf("xcode-cloud run: source lookup did not return the requested build run")
				}
				if source.Relationships == nil || source.Relationships.Workflow == nil {
					return fmt.Errorf("xcode-cloud run: source run %q does not contain a workflow relationship", resolvedSourceRunID)
				}
				workflow := source.Relationships.Workflow.Data
				if workflow.Type != asc.ResourceTypeCiWorkflows || strings.TrimSpace(workflow.ID) == "" {
					return fmt.Errorf("xcode-cloud run: source run %q does not contain a valid workflow relationship", resolvedSourceRunID)
				}
				resolvedWorkflowID = workflow.ID
				triggerSource = "source-run"
			}

			relationships := &asc.CiBuildRunCreateRelationships{}
			switch {
			case hasSourceRunID:
				relationships.Workflow = &asc.Relationship{
					Data: asc.ResourceData{Type: asc.ResourceTypeCiWorkflows, ID: resolvedWorkflowID},
				}
				relationships.BuildRun = &asc.Relationship{
					Data: asc.ResourceData{Type: asc.ResourceTypeCiBuildRuns, ID: resolvedSourceRunID},
				}
			case resolvedPullRequestID != "":
				relationships.Workflow = &asc.Relationship{
					Data: asc.ResourceData{Type: asc.ResourceTypeCiWorkflows, ID: resolvedWorkflowID},
				}
				relationships.PullRequest = &asc.Relationship{
					Data: asc.ResourceData{Type: asc.ResourceTypeScmPullRequests, ID: resolvedPullRequestID},
				}
			default:
				relationships.Workflow = &asc.Relationship{
					Data: asc.ResourceData{Type: asc.ResourceTypeCiWorkflows, ID: resolvedWorkflowID},
				}
				relationships.SourceBranchOrTag = &asc.Relationship{
					Data: asc.ResourceData{Type: asc.ResourceTypeScmGitReferences, ID: resolvedGitRefID},
				}
			}

			req := asc.CiBuildRunCreateRequest{
				Data: asc.CiBuildRunCreateData{
					Type:          asc.ResourceTypeCiBuildRuns,
					Relationships: relationships,
				},
			}
			if *clean {
				cleanValue := true
				req.Data.Attributes = &asc.CiBuildRunCreateAttributes{Clean: &cleanValue}
			}

			adviseXcodeCloudStart(d, workflow, gitRef)
			dispatched := false
			triggerCtx := asc.WithMutationDispatchObserver(requestCtx, func() { dispatched = true })
			resp, err := client.CreateCiBuildRun(triggerCtx, req)
			if err != nil {
				if !dispatched || triggerRejected(err) {
					err = fmt.Errorf("xcode-cloud run: failed to trigger build: %w", err)
					if dispatched {
						return triggerConflictRecovery(err, req.Data, hasWorkflowName, hasBranch)
					}
					return err
				}
				return buildRunRecovery(fmt.Errorf("xcode-cloud run: trigger outcome unknown: %w", err), resolvedWorkflowID, "")
			}

			result := &asc.XcodeCloudRunResult{
				BuildRunID:        resp.Data.ID,
				BuildNumber:       resp.Data.Attributes.Number,
				WorkflowID:        resolvedWorkflowID,
				WorkflowName:      workflowNameForOutput,
				TriggerSource:     triggerSource,
				GitReferenceID:    resolvedGitRefID,
				GitReferenceName:  refNameForOutput,
				PullRequestID:     resolvedPullRequestID,
				SourceRunID:       resolvedSourceRunID,
				Clean:             *clean,
				ExecutionProgress: string(resp.Data.Attributes.ExecutionProgress),
				CompletionStatus:  string(resp.Data.Attributes.CompletionStatus),
				StartReason:       resp.Data.Attributes.StartReason,
				CreatedDate:       resp.Data.Attributes.CreatedDate,
				StartedDate:       resp.Data.Attributes.StartedDate,
				FinishedDate:      resp.Data.Attributes.FinishedDate,
			}
			if resp.Data.Relationships != nil {
				if result.WorkflowID == "" && resp.Data.Relationships.Workflow != nil {
					result.WorkflowID = resp.Data.Relationships.Workflow.Data.ID
				}
				if result.GitReferenceID == "" && resp.Data.Relationships.SourceBranchOrTag != nil {
					result.GitReferenceID = resp.Data.Relationships.SourceBranchOrTag.Data.ID
				}
				if result.PullRequestID == "" && resp.Data.Relationships.PullRequest != nil {
					result.PullRequestID = resp.Data.Relationships.PullRequest.Data.ID
				}
			}

			if !*wait {
				err = d.PrintOutput(result, *output.Output, *output.Pretty)
			} else if *doctor {
				doctorResult, diagnoseErr := diagnoseXcodeCloudRun(requestCtx, client, resp.Data.ID, xcodeCloudDoctorOptions{
					Wait:         true,
					PollInterval: *pollInterval,
					Stderr:       d.IO.ErrOut,
				})
				if diagnoseErr != nil {
					err = fmt.Errorf("xcode-cloud run: diagnose build: %w", diagnoseErr)
				} else {
					err = d.PrintOutput(doctorResult, *output.Output, *output.Pretty)
				}
			} else {
				err = waitForBuildCompletion(requestCtx, d, client, resp.Data.ID, *pollInterval, *output.Output, *output.Pretty)
			}
			if err != nil && !shared.IsValidationError(err) {
				return buildRunRecovery(err, resolvedWorkflowID, resp.Data.ID)
			}
			return err
		},
	}
}

// newXcodeCloudStatusCommand returns the xcode-cloud status subcommand.
func newXcodeCloudStatusCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("status", flag.ExitOnError)

	runID := shared.BindResourceIDFlag(fs, "run-id", "ciBuildRuns", "Build run ID to check")
	shared.BindFlagAlias(fs, "id", "run-id")
	wait := fs.Bool("wait", false, "Wait for build to complete")
	pollInterval := fs.Duration("poll-interval", 10*time.Second, "Poll interval when waiting")
	timeout := fs.Duration("timeout", 0, "Timeout for Xcode Cloud requests (0 = use ASC_TIMEOUT or 30m default)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "status",
		ShortUsage: "asc xcode-cloud status [flags]",
		ShortHelp:  "Check the status of an Xcode Cloud build run.",
		LongHelp: `Check the status of an Xcode Cloud build run.

Examples:
  asc xcode-cloud status --run-id "BUILD_RUN_ID"
  asc xcode-cloud status --run-id "BUILD_RUN_ID" --output table
  asc xcode-cloud status --run-id "BUILD_RUN_ID" --wait
  asc xcode-cloud status --run-id "BUILD_RUN_ID" --wait --poll-interval 30s --timeout 1h`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*runID)
			if id == "" {
				return d.RequiredFlag("--run-id")
			}
			if *timeout < 0 {
				return d.InvalidUsageError("--timeout must be greater than or equal to 0")
			}
			if *wait && *pollInterval <= 0 {
				return d.InvalidUsageError("--poll-interval must be greater than 0")
			}
			if !*wait && shared.FlagProvided(fs, "poll-interval") {
				return d.UsageError("--poll-interval requires --wait")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("xcode-cloud status: %w", err)
			}

			requestCtx, cancel := contextWithXcodeCloudTimeout(d, ctx, *timeout)
			defer cancel()

			if *wait {
				err := waitForBuildCompletion(requestCtx, d, client, id, *pollInterval, *output.Output, *output.Pretty)
				return statusRecovery(requestCtx, err, id, true)
			}

			// Single status check
			resp, err := getCiBuildRun(requestCtx, client, id)
			if err != nil {
				return statusRecovery(requestCtx, fmt.Errorf("xcode-cloud status: %w", err), id, false)
			}

			result := buildStatusResult(resp)
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

// A manual start can succeed on a deactivated workflow or through another
// start condition. Never use these observations to suppress the trigger.
func adviseXcodeCloudStart(d *shared.Deps, workflow *asc.CiWorkflowResource, ref *asc.ScmGitReferenceResource) {
	if workflow == nil {
		return
	}
	if workflow.IsDeactivated() {
		fmt.Fprintln(d.IO.ErrOut, "Note: The workflow is deactivated. Xcode Cloud can still allow manual builds.")
	}
	if ref == nil || ref.Attributes.Name == "" {
		return
	}
	var condition *asc.CiManualStartCondition
	switch ref.Attributes.Kind {
	case "BRANCH":
		condition = workflow.Attributes.ManualBranchStartCondition
	case "TAG":
		condition = workflow.Attributes.ManualTagStartCondition
	}
	if condition == nil || condition.Source == nil || condition.Source.IsAllMatch || len(condition.Source.Patterns) == 0 {
		return
	}
	for _, rule := range condition.Source.Patterns {
		if rule.Pattern == "" || ref.Attributes.Name == rule.Pattern || (rule.IsPrefix && strings.HasPrefix(ref.Attributes.Name, rule.Pattern)) {
			return
		}
	}
	fmt.Fprintln(d.IO.ErrOut, "Note: The reference does not match the workflow's Manual Start patterns. Xcode Cloud may allow it through another start condition.")
}
