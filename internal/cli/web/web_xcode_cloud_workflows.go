package web

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"sort"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func webXcodeCloudWorkflowsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "web xcode-cloud workflows",
		Name:        "workflows",
		ShortUsage:  "asc web xcode-cloud workflows <subcommand> [flags]",
		ShortHelp:   "List, describe, create, and edit Xcode Cloud workflows.",
		LongHelp: `WEB SESSION WORKFLOWS

Describe and manage workflow state for Xcode Cloud workflows
using Apple's CI API. Requires a web session.

Use list to discover workflow IDs for a product.
Use describe to inspect workflow configuration.
Use create to create a workflow from a full workflow payload.
Use options to inspect the editor option payloads.
Use edit to apply a JSON merge patch to the workflow payload.
Use enable/disable to toggle workflow state.



Examples:
  asc web xcode-cloud workflows list --product-id "UUID" --apple-id "user@example.com"
  asc web xcode-cloud workflows describe --product-id "UUID" --workflow-id "WF-UUID" --apple-id "user@example.com"
  asc web xcode-cloud workflows create --product-id "UUID" --file ./workflow.json --apple-id "user@example.com"
  asc web xcode-cloud workflows options product-config --product-id "UUID" --apple-id "user@example.com"
  asc web xcode-cloud workflows edit --product-id "UUID" --workflow-id "WF-UUID" --patch-file ./workflow.patch.json --apple-id "user@example.com"
  asc web xcode-cloud workflows enable --product-id "UUID" --workflow-id "WF-UUID" --apple-id "user@example.com"
  asc web xcode-cloud workflows disable --product-id "UUID" --workflow-id "WF-UUID" --confirm --apple-id "user@example.com"`,
	},
		webXcodeCloudWorkflowListCommand(d),
		webXcodeCloudWorkflowDescribeCommand(d),
		webXcodeCloudWorkflowCreateCommand(d),
		webXcodeCloudWorkflowOptionsCommand(d),
		webXcodeCloudWorkflowEditCommand(d),
		webXcodeCloudWorkflowEnableCommand(d),
		webXcodeCloudWorkflowDisableCommand(d),
	)
}

// CIWorkflowDescribeResult is the output type for workflows describe.
type CIWorkflowDescribeResult struct {
	ProductID                   string          `json:"product_id"`
	WorkflowID                  string          `json:"workflow_id"`
	Name                        string          `json:"name"`
	Description                 string          `json:"description,omitempty"`
	Disabled                    bool            `json:"disabled"`
	Locked                      bool            `json:"locked"`
	XcodeVersion                json.RawMessage `json:"xcode_version,omitempty"`
	MacOSVersion                json.RawMessage `json:"macos_version,omitempty"`
	Clean                       json.RawMessage `json:"clean,omitempty"`
	ContainerFilePath           string          `json:"container_file_path,omitempty"`
	ProductEnvironmentVariables []string        `json:"product_environment_variables,omitempty"`
	StartConditions             json.RawMessage `json:"start_conditions,omitempty"`
	Actions                     json.RawMessage `json:"actions,omitempty"`
	PostActions                 json.RawMessage `json:"post_actions,omitempty"`
	Repo                        json.RawMessage `json:"repo,omitempty"`
}

// CIWorkflowToggleResult is the output type for workflows enable/disable.
type CIWorkflowToggleResult struct {
	ProductID      string `json:"product_id"`
	WorkflowID     string `json:"workflow_id"`
	WorkflowName   string `json:"workflow_name"`
	Action         string `json:"action"`
	DisabledBefore bool   `json:"disabled_before"`
	DisabledAfter  bool   `json:"disabled_after"`
	Changed        bool   `json:"changed"`
}

// CIWorkflowEditResult is the output type for workflows edit.
type CIWorkflowEditResult struct {
	CIWorkflowDescribeResult
	Changed bool `json:"changed"`
}

// CIWorkflowCreateResult is the output type for workflows create.
type CIWorkflowCreateResult struct {
	CIWorkflowDescribeResult
	Created bool `json:"created"`
}

func webXcodeCloudWorkflowListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web xcode-cloud workflows list", flag.ExitOnError)
	sessionFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	productID := fs.String("product-id", "", "Xcode Cloud product ID (required)")

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc web xcode-cloud workflows list --product-id ID [flags]",
		ShortHelp:  "List workflows for a product.",
		LongHelp: `WEB SESSION WORKFLOWS

List Xcode Cloud workflows for a product using Apple's CI API.
Use the workflow IDs with describe, edit, enable, or disable.

The list endpoint returns workflow ID, name, and description. Enabled state,
branch/trigger configuration, and last-modified are not present in this
payload; use describe for full workflow configuration.



Examples:
  asc web xcode-cloud workflows list --product-id "UUID" --apple-id "user@example.com"
  asc web xcode-cloud workflows list --product-id "UUID" --apple-id "user@example.com" --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			pid := strings.TrimSpace(*productID)
			if pid == "" {
				return d.RequiredFlag("--product-id")
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, sessionFlags)
			defer cancel()
			if err != nil {
				return err
			}
			teamID := strings.TrimSpace(session.PublicProviderID)
			if teamID == "" {
				return fmt.Errorf("xcode-cloud workflows list failed: session has no public provider ID")
			}

			client := newCIClientFn(session)
			var result *asc.WebXcodeCloudWorkflowsListResult
			err = withWebSpinnerWith(d, "Loading Xcode Cloud workflows", func() error {
				workflows, err := client.ListCIWorkflows(requestCtx, teamID, pid)
				if err != nil {
					return err
				}
				result = newWorkflowsListResult(pid, workflows)
				return nil
			})
			if err != nil {
				return withWebAuthHint(err, "xcode-cloud workflows list")
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func newWorkflowsListResult(productID string, resp *webcore.CIWorkflowListResponse) *asc.WebXcodeCloudWorkflowsListResult {
	result := &asc.WebXcodeCloudWorkflowsListResult{
		ProductID: productID,
		Workflows: []asc.WebXcodeCloudWorkflowListItem{},
	}
	if resp == nil {
		return result
	}
	for _, workflow := range resp.Items {
		result.Workflows = append(result.Workflows, asc.WebXcodeCloudWorkflowListItem{
			ID:          workflow.ID,
			Name:        workflow.Content.Name,
			Description: workflow.Content.Description,
		})
	}
	return result
}

func webXcodeCloudWorkflowDescribeCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web xcode-cloud workflows describe", flag.ExitOnError)
	sessionFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	productID := fs.String("product-id", "", "Xcode Cloud product ID (required)")
	workflowID := fs.String("workflow-id", "", "Xcode Cloud workflow ID (required)")

	return &ffcli.Command{
		Name:       "describe",
		ShortUsage: "asc web xcode-cloud workflows describe --product-id ID --workflow-id ID [flags]",
		ShortHelp:  "Show workflow configuration.",
		LongHelp: `WEB SESSION WORKFLOWS

Show workflow configuration for a specific Xcode Cloud workflow.
Includes state, toolchain versions, triggers, actions, and linked shared env vars.



Examples:
  asc web xcode-cloud workflows describe --product-id "UUID" --workflow-id "WF-UUID" --apple-id "user@example.com"
  asc web xcode-cloud workflows describe --product-id "UUID" --workflow-id "WF-UUID" --apple-id "user@example.com" --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			pid := strings.TrimSpace(*productID)
			if pid == "" {
				return d.RequiredFlag("--product-id")
			}
			wfID := strings.TrimSpace(*workflowID)
			if wfID == "" {
				return d.RequiredFlag("--workflow-id")
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, sessionFlags)
			defer cancel()
			if err != nil {
				return err
			}
			teamID := strings.TrimSpace(session.PublicProviderID)
			if teamID == "" {
				return fmt.Errorf("xcode-cloud workflows describe failed: session has no public provider ID")
			}

			client := newCIClientFn(session)
			result := &CIWorkflowDescribeResult{}
			err = withWebSpinnerWith(d, "Loading Xcode Cloud workflow details", func() error {
				workflow, err := client.GetCIWorkflow(requestCtx, teamID, pid, wfID)
				if err != nil {
					return err
				}

				config, err := webcore.ExtractWorkflowConfig(workflow.Content)
				if err != nil {
					return fmt.Errorf("xcode-cloud workflows describe failed: %w", err)
				}

				result = newWorkflowDescribeResult(pid, wfID, config)
				return nil
			})
			if err != nil {
				return withWebAuthHint(err, "xcode-cloud workflows describe")
			}

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderWorkflowDescribeTable(d, result) },
				func() error { return renderWorkflowDescribeMarkdown(d, result) },
			)
		},
	}
}

func webXcodeCloudWorkflowCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web xcode-cloud workflows create", flag.ExitOnError)
	sessionFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	productID := fs.String("product-id", "", "Xcode Cloud product ID (required)")
	workflowID := fs.String("workflow-id", "", "Xcode Cloud workflow ID (optional; defaults to a generated UUID)")
	file := fs.String("file", "", "Path to a full workflow JSON payload (required)")

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc web xcode-cloud workflows create --product-id ID --file ./workflow.json [--workflow-id ID] [flags]",
		ShortHelp:  "Create a workflow from a full payload.",
		LongHelp: `WEB SESSION WORKFLOWS

Create an Xcode Cloud workflow by sending a full workflow payload to the
workflow save endpoint used by the ASC web UI.

If --workflow-id is omitted, a UUID is generated automatically.



Examples:
  asc web xcode-cloud workflows create --product-id "UUID" --file ./workflow.json --apple-id "user@example.com"
  asc web xcode-cloud workflows create --product-id "UUID" --workflow-id "WF-UUID" --file ./workflow.json --apple-id "user@example.com"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			pid := strings.TrimSpace(*productID)
			if pid == "" {
				return d.RequiredFlag("--product-id")
			}
			fileValue := strings.TrimSpace(*file)
			if fileValue == "" {
				return d.RequiredFlag("--file")
			}

			payload, err := d.ReadJSONFilePayload(fileValue)
			if err != nil {
				return fmt.Errorf("xcode-cloud workflows create: %w", err)
			}

			wfID := strings.TrimSpace(*workflowID)
			userProvidedWorkflowID := wfID != ""
			if wfID == "" {
				wfID = newUUID()
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, sessionFlags)
			defer cancel()
			if err != nil {
				return err
			}
			teamID := strings.TrimSpace(session.PublicProviderID)
			if teamID == "" {
				return fmt.Errorf("xcode-cloud workflows create failed: session has no public provider ID")
			}

			client := newCIClientFn(session)
			var result *CIWorkflowCreateResult
			err = withWebSpinnerWith(d, "Creating Xcode Cloud workflow", func() error {
				if userProvidedWorkflowID {
					_, err := client.GetCIWorkflow(requestCtx, teamID, pid, wfID)
					switch {
					case err == nil:
						return fmt.Errorf("xcode-cloud workflows create failed: workflow %q already exists; use edit instead", wfID)
					case !webcore.IsNotFound(err):
						return err
					}
				}

				if err := client.UpdateCIWorkflow(requestCtx, teamID, pid, wfID, payload); err != nil {
					if webAppCreateOutcomeUnknown(err) {
						return shared.WithRecoveryHints(
							&shared.MutationOutcomeUnknownError{Err: fmt.Errorf("workflow %q may have been created: %w", wfID, err)},
							fmt.Sprintf("Rerun the same command with --workflow-id %q: it stops if that workflow already exists. Without it, a rerun can create a second workflow.", wfID),
							"Check whether the workflow exists with asc web xcode-cloud workflows list --product-id PRODUCT_ID before creating it again, or a second workflow may be created.",
						)
					}
					return err
				}

				config, err := webcore.ExtractWorkflowConfig(payload)
				if err != nil {
					return fmt.Errorf("xcode-cloud workflows create failed: %w", err)
				}

				result = &CIWorkflowCreateResult{
					CIWorkflowDescribeResult: *newWorkflowDescribeResult(pid, wfID, config),
					Created:                  true,
				}
				return nil
			})
			if err != nil {
				return withWebAuthHint(err, "xcode-cloud workflows create")
			}

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderWorkflowCreateTable(d, result) },
				func() error { return renderWorkflowCreateMarkdown(d, result) },
			)
		},
	}
}

func webXcodeCloudWorkflowEditCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web xcode-cloud workflows edit", flag.ExitOnError)
	sessionFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	productID := fs.String("product-id", "", "Xcode Cloud product ID (required)")
	workflowID := fs.String("workflow-id", "", "Xcode Cloud workflow ID (required)")
	patchFile := fs.String("patch-file", "", "Path to a JSON merge patch file (required)")

	return &ffcli.Command{
		Name:       "edit",
		ShortUsage: "asc web xcode-cloud workflows edit --product-id ID --workflow-id ID --patch-file ./workflow.patch.json [flags]",
		ShortHelp:  "Edit a workflow with a JSON merge patch.",
		LongHelp: `WEB SESSION WORKFLOWS

Edit an Xcode Cloud workflow by applying a JSON merge patch to the
workflow content returned by the ASC web UI.
Unspecified fields are preserved. For string fields such as description,
prefer explicit empty values when clearing content because Apple's workflow
API does not consistently accept null removals.



Examples:
  asc web xcode-cloud workflows edit --product-id "UUID" --workflow-id "WF-UUID" --patch-file ./workflow.patch.json --apple-id "user@example.com"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			pid := strings.TrimSpace(*productID)
			if pid == "" {
				return d.RequiredFlag("--product-id")
			}
			wfID := strings.TrimSpace(*workflowID)
			if wfID == "" {
				return d.RequiredFlag("--workflow-id")
			}
			patchFileValue := strings.TrimSpace(*patchFile)
			if patchFileValue == "" {
				return d.RequiredFlag("--patch-file")
			}

			patchPayload, err := d.ReadJSONFilePayload(patchFileValue)
			if err != nil {
				return fmt.Errorf("xcode-cloud workflows edit: %w", err)
			}
			patchPayload, err = normalizeWorkflowPatchForPrivateAPI(patchPayload)
			if err != nil {
				return fmt.Errorf("xcode-cloud workflows edit: %w", err)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, sessionFlags)
			defer cancel()
			if err != nil {
				return err
			}
			teamID := strings.TrimSpace(session.PublicProviderID)
			if teamID == "" {
				return fmt.Errorf("xcode-cloud workflows edit failed: session has no public provider ID")
			}

			client := newCIClientFn(session)
			var result *CIWorkflowEditResult
			err = withWebSpinnerWith(d, "Editing Xcode Cloud workflow", func() error {
				workflow, err := client.GetCIWorkflow(requestCtx, teamID, pid, wfID)
				if err != nil {
					return err
				}

				newContent, changed, err := webcore.ApplyJSONMergePatch(workflow.Content, patchPayload)
				if err != nil {
					return fmt.Errorf("xcode-cloud workflows edit failed: %w", err)
				}

				if changed {
					if err := client.UpdateCIWorkflow(requestCtx, teamID, pid, wfID, newContent); err != nil {
						return err
					}
				}

				config, err := webcore.ExtractWorkflowConfig(newContent)
				if err != nil {
					return fmt.Errorf("xcode-cloud workflows edit failed: %w", err)
				}

				result = &CIWorkflowEditResult{
					CIWorkflowDescribeResult: *newWorkflowDescribeResult(pid, wfID, config),
					Changed:                  changed,
				}
				return nil
			})
			if err != nil {
				return withWebAuthHint(err, "xcode-cloud workflows edit")
			}

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderWorkflowEditTable(d, result) },
				func() error { return renderWorkflowEditMarkdown(d, result) },
			)
		},
	}
}

func webXcodeCloudWorkflowEnableCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web xcode-cloud workflows enable", flag.ExitOnError)
	sessionFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	productID := fs.String("product-id", "", "Xcode Cloud product ID (required)")
	workflowID := fs.String("workflow-id", "", "Xcode Cloud workflow ID (required)")

	return &ffcli.Command{
		Name:       "enable",
		ShortUsage: "asc web xcode-cloud workflows enable --product-id ID --workflow-id ID [flags]",
		ShortHelp:  "Enable a workflow.",
		LongHelp: `WEB SESSION WORKFLOWS

Enable an Xcode Cloud workflow by setting disabled=false.
If already enabled, this command reports no change and exits successfully.



Examples:
  asc web xcode-cloud workflows enable --product-id "UUID" --workflow-id "WF-UUID" --apple-id "user@example.com"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			pid := strings.TrimSpace(*productID)
			if pid == "" {
				return d.RequiredFlag("--product-id")
			}
			wfID := strings.TrimSpace(*workflowID)
			if wfID == "" {
				return d.RequiredFlag("--workflow-id")
			}

			result, err := executeWorkflowToggle(ctx, d, sessionFlags, pid, wfID, false, "xcode-cloud workflows enable")
			if err != nil {
				return err
			}

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderWorkflowToggleTable(d, result) },
				func() error { return renderWorkflowToggleMarkdown(d, result) },
			)
		},
	}
}

func webXcodeCloudWorkflowDisableCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web xcode-cloud workflows disable", flag.ExitOnError)
	sessionFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	productID := fs.String("product-id", "", "Xcode Cloud product ID (required)")
	workflowID := fs.String("workflow-id", "", "Xcode Cloud workflow ID (required)")
	confirm := fs.Bool("confirm", false, "Confirm disabling this workflow (required)")

	return &ffcli.Command{
		Name:       "disable",
		ShortUsage: "asc web xcode-cloud workflows disable --product-id ID --workflow-id ID --confirm [flags]",
		ShortHelp:  "Disable a workflow.",
		LongHelp: `WEB SESSION WORKFLOWS

Disable an Xcode Cloud workflow by setting disabled=true.
Requires --confirm.
If already disabled, this command reports no change and exits successfully.



Examples:
  asc web xcode-cloud workflows disable --product-id "UUID" --workflow-id "WF-UUID" --confirm --apple-id "user@example.com"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			pid := strings.TrimSpace(*productID)
			if pid == "" {
				return d.RequiredFlag("--product-id")
			}
			wfID := strings.TrimSpace(*workflowID)
			if wfID == "" {
				return d.RequiredFlag("--workflow-id")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			result, err := executeWorkflowToggle(ctx, d, sessionFlags, pid, wfID, true, "xcode-cloud workflows disable")
			if err != nil {
				return err
			}

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderWorkflowToggleTable(d, result) },
				func() error { return renderWorkflowToggleMarkdown(d, result) },
			)
		},
	}
}

func executeWorkflowToggle(
	ctx context.Context,
	d *shared.Deps,
	sessionFlags webSessionFlags,
	productID, workflowID string,
	disabled bool,
	errorPrefix string,
) (*CIWorkflowToggleResult, error) {
	session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, sessionFlags)
	defer cancel()
	if err != nil {
		return nil, err
	}
	teamID := strings.TrimSpace(session.PublicProviderID)
	if teamID == "" {
		return nil, fmt.Errorf("%s failed: session has no public provider ID", errorPrefix)
	}

	client := newCIClientFn(session)
	var result *CIWorkflowToggleResult
	err = withWebSpinnerWith(d, "Updating Xcode Cloud workflow", func() error {
		workflow, err := client.GetCIWorkflow(requestCtx, teamID, productID, workflowID)
		if err != nil {
			return err
		}

		config, err := webcore.ExtractWorkflowConfig(workflow.Content)
		if err != nil {
			return fmt.Errorf("%s failed: %w", errorPrefix, err)
		}

		before := config.Disabled
		changed := before != disabled
		action := "enabled"
		if disabled {
			action = "disabled"
		}

		if changed {
			newContent, err := webcore.SetWorkflowDisabled(workflow.Content, disabled)
			if err != nil {
				return fmt.Errorf("%s failed: %w", errorPrefix, err)
			}
			if err := client.UpdateCIWorkflow(requestCtx, teamID, productID, workflowID, newContent); err != nil {
				return err
			}
		} else if disabled {
			action = "already-disabled"
		} else {
			action = "already-enabled"
		}

		workflowName := strings.TrimSpace(config.Name)
		if workflowName == "" {
			workflowName = "unknown"
		}

		result = &CIWorkflowToggleResult{
			ProductID:      productID,
			WorkflowID:     workflowID,
			WorkflowName:   workflowName,
			Action:         action,
			DisabledBefore: before,
			DisabledAfter:  disabled,
			Changed:        changed,
		}
		return nil
	})
	if err != nil {
		return nil, withWebAuthHint(err, errorPrefix)
	}

	return result, nil
}

func newWorkflowDescribeResult(productID, workflowID string, config *webcore.CIWorkflowConfig) *CIWorkflowDescribeResult {
	if config == nil {
		return &CIWorkflowDescribeResult{
			ProductID:  productID,
			WorkflowID: workflowID,
		}
	}

	return &CIWorkflowDescribeResult{
		ProductID:                   productID,
		WorkflowID:                  workflowID,
		Name:                        config.Name,
		Description:                 config.Description,
		Disabled:                    config.Disabled,
		Locked:                      config.Locked,
		XcodeVersion:                config.XcodeVersion,
		MacOSVersion:                config.MacOSVersion,
		Clean:                       config.Clean,
		ContainerFilePath:           config.ContainerFilePath,
		ProductEnvironmentVariables: config.ProductEnvironmentVariables,
		StartConditions:             config.StartConditions,
		Actions:                     config.Actions,
		PostActions:                 config.PostActions,
		Repo:                        config.Repo,
	}
}

func renderWorkflowDescribeTable(d *shared.Deps, result *CIWorkflowDescribeResult) error {
	if result == nil {
		return nil
	}

	asc.RenderTableTo(
		d.IO.Out,
		[]string{
			"Workflow",
			"Workflow ID",
			"Disabled",
			"Locked",
			"Xcode",
			"macOS",
			"Triggers",
			"Actions",
			"Post Actions",
			"Shared Vars",
		},
		[][]string{{
			shared.OrNA(strings.TrimSpace(result.Name)),
			result.WorkflowID,
			fmt.Sprintf("%t", result.Disabled),
			fmt.Sprintf("%t", result.Locked),
			shared.OrNA(summarizeJSONValue(result.XcodeVersion)),
			shared.OrNA(summarizeJSONValue(result.MacOSVersion)),
			summarizeStartConditions(result.StartConditions),
			summarizeActionList(result.Actions),
			summarizeActionList(result.PostActions),
			fmt.Sprintf("%d", len(result.ProductEnvironmentVariables)),
		}},
	)
	return nil
}

func renderWorkflowCreateTable(d *shared.Deps, result *CIWorkflowCreateResult) error {
	if result == nil {
		return nil
	}

	asc.RenderTableTo(
		d.IO.Out,
		[]string{
			"Workflow",
			"Workflow ID",
			"Created",
			"Disabled",
			"Locked",
			"Xcode",
			"macOS",
			"Triggers",
			"Actions",
			"Post Actions",
			"Shared Vars",
		},
		[][]string{{
			shared.OrNA(strings.TrimSpace(result.Name)),
			result.WorkflowID,
			fmt.Sprintf("%t", result.Created),
			fmt.Sprintf("%t", result.Disabled),
			fmt.Sprintf("%t", result.Locked),
			shared.OrNA(summarizeJSONValue(result.XcodeVersion)),
			shared.OrNA(summarizeJSONValue(result.MacOSVersion)),
			summarizeStartConditions(result.StartConditions),
			summarizeActionList(result.Actions),
			summarizeActionList(result.PostActions),
			fmt.Sprintf("%d", len(result.ProductEnvironmentVariables)),
		}},
	)
	return nil
}

func renderWorkflowEditTable(d *shared.Deps, result *CIWorkflowEditResult) error {
	if result == nil {
		return nil
	}

	asc.RenderTableTo(
		d.IO.Out,
		[]string{
			"Workflow",
			"Workflow ID",
			"Changed",
			"Disabled",
			"Locked",
			"Xcode",
			"macOS",
			"Triggers",
			"Actions",
			"Post Actions",
			"Shared Vars",
		},
		[][]string{{
			shared.OrNA(strings.TrimSpace(result.Name)),
			result.WorkflowID,
			fmt.Sprintf("%t", result.Changed),
			fmt.Sprintf("%t", result.Disabled),
			fmt.Sprintf("%t", result.Locked),
			shared.OrNA(summarizeJSONValue(result.XcodeVersion)),
			shared.OrNA(summarizeJSONValue(result.MacOSVersion)),
			summarizeStartConditions(result.StartConditions),
			summarizeActionList(result.Actions),
			summarizeActionList(result.PostActions),
			fmt.Sprintf("%d", len(result.ProductEnvironmentVariables)),
		}},
	)
	return nil
}

func renderWorkflowDescribeMarkdown(d *shared.Deps, result *CIWorkflowDescribeResult) error {
	if result == nil {
		return nil
	}

	asc.RenderMarkdownTo(
		d.IO.Out,
		[]string{
			"Workflow",
			"Workflow ID",
			"Disabled",
			"Locked",
			"Xcode",
			"macOS",
			"Triggers",
			"Actions",
			"Post Actions",
			"Shared Vars",
		},
		[][]string{{
			shared.OrNA(strings.TrimSpace(result.Name)),
			result.WorkflowID,
			fmt.Sprintf("%t", result.Disabled),
			fmt.Sprintf("%t", result.Locked),
			shared.OrNA(summarizeJSONValue(result.XcodeVersion)),
			shared.OrNA(summarizeJSONValue(result.MacOSVersion)),
			summarizeStartConditions(result.StartConditions),
			summarizeActionList(result.Actions),
			summarizeActionList(result.PostActions),
			fmt.Sprintf("%d", len(result.ProductEnvironmentVariables)),
		}},
	)
	return nil
}

func renderWorkflowCreateMarkdown(d *shared.Deps, result *CIWorkflowCreateResult) error {
	if result == nil {
		return nil
	}

	asc.RenderMarkdownTo(
		d.IO.Out,
		[]string{
			"Workflow",
			"Workflow ID",
			"Created",
			"Disabled",
			"Locked",
			"Xcode",
			"macOS",
			"Triggers",
			"Actions",
			"Post Actions",
			"Shared Vars",
		},
		[][]string{{
			shared.OrNA(strings.TrimSpace(result.Name)),
			result.WorkflowID,
			fmt.Sprintf("%t", result.Created),
			fmt.Sprintf("%t", result.Disabled),
			fmt.Sprintf("%t", result.Locked),
			shared.OrNA(summarizeJSONValue(result.XcodeVersion)),
			shared.OrNA(summarizeJSONValue(result.MacOSVersion)),
			summarizeStartConditions(result.StartConditions),
			summarizeActionList(result.Actions),
			summarizeActionList(result.PostActions),
			fmt.Sprintf("%d", len(result.ProductEnvironmentVariables)),
		}},
	)
	return nil
}

func renderWorkflowEditMarkdown(d *shared.Deps, result *CIWorkflowEditResult) error {
	if result == nil {
		return nil
	}

	asc.RenderMarkdownTo(
		d.IO.Out,
		[]string{
			"Workflow",
			"Workflow ID",
			"Changed",
			"Disabled",
			"Locked",
			"Xcode",
			"macOS",
			"Triggers",
			"Actions",
			"Post Actions",
			"Shared Vars",
		},
		[][]string{{
			shared.OrNA(strings.TrimSpace(result.Name)),
			result.WorkflowID,
			fmt.Sprintf("%t", result.Changed),
			fmt.Sprintf("%t", result.Disabled),
			fmt.Sprintf("%t", result.Locked),
			shared.OrNA(summarizeJSONValue(result.XcodeVersion)),
			shared.OrNA(summarizeJSONValue(result.MacOSVersion)),
			summarizeStartConditions(result.StartConditions),
			summarizeActionList(result.Actions),
			summarizeActionList(result.PostActions),
			fmt.Sprintf("%d", len(result.ProductEnvironmentVariables)),
		}},
	)
	return nil
}

func renderWorkflowToggleTable(d *shared.Deps, result *CIWorkflowToggleResult) error {
	if result == nil {
		return nil
	}

	asc.RenderTableTo(
		d.IO.Out,
		[]string{"Action", "Workflow", "Workflow ID", "Disabled Before", "Disabled After", "Changed"},
		[][]string{{
			result.Action,
			result.WorkflowName,
			result.WorkflowID,
			fmt.Sprintf("%t", result.DisabledBefore),
			fmt.Sprintf("%t", result.DisabledAfter),
			fmt.Sprintf("%t", result.Changed),
		}},
	)
	return nil
}

func renderWorkflowToggleMarkdown(d *shared.Deps, result *CIWorkflowToggleResult) error {
	if result == nil {
		return nil
	}

	asc.RenderMarkdownTo(
		d.IO.Out,
		[]string{"Action", "Workflow", "Workflow ID", "Disabled Before", "Disabled After", "Changed"},
		[][]string{{
			result.Action,
			result.WorkflowName,
			result.WorkflowID,
			fmt.Sprintf("%t", result.DisabledBefore),
			fmt.Sprintf("%t", result.DisabledAfter),
			fmt.Sprintf("%t", result.Changed),
		}},
	)
	return nil
}

func countJSONCollection(raw json.RawMessage) int {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0
	}

	switch trimmed[0] {
	case '[':
		var arr []json.RawMessage
		if err := json.Unmarshal(raw, &arr); err != nil {
			return 0
		}
		return len(arr)
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return 0
		}
		return len(obj)
	default:
		return 1
	}
}

func summarizeJSONValue(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}

	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return strings.TrimSpace(str)
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err == nil {
		for _, key := range []string{"name", "version", "display_name", "id", "alias"} {
			var v string
			if value, ok := obj[key]; ok && json.Unmarshal(value, &v) == nil && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}

	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err == nil {
		return buf.String()
	}
	return trimmed
}

func summarizeStartConditions(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "0"
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err == nil {
		if len(obj) == 0 {
			return "0"
		}

		names := make([]string, 0, len(obj))
		for key := range obj {
			names = append(names, humanizeIdentifier(key))
		}
		sort.Strings(names)
		return summarizeNameList(names)
	}

	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return fmt.Sprintf("%d", countJSONCollection(raw))
	}
	if len(items) == 0 {
		return "0"
	}

	names := make([]string, 0, len(items))
	for _, item := range items {
		name := summarizeStartConditionItem(item)
		if strings.TrimSpace(name) == "" {
			name = "Unnamed"
		}
		names = append(names, name)
	}
	return summarizeNameList(names)
}

func summarizeStartConditionItem(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}

	var item map[string]json.RawMessage
	if err := json.Unmarshal(raw, &item); err != nil || len(item) == 0 {
		var value string
		if err := json.Unmarshal(raw, &value); err == nil {
			return humanizeIdentifier(value)
		}
		return ""
	}

	name := firstNonEmptyJSONField(item, "name", "default_name", "display_name", "title")
	if strings.TrimSpace(name) == "" {
		name = humanizeIdentifier(firstNonEmptyJSONField(item, "type", "kind", "trigger_type", "start_condition_type"))
	}
	if strings.TrimSpace(name) != "" {
		return name
	}
	if len(item) == 1 {
		for key := range item {
			return humanizeIdentifier(key)
		}
	}
	return ""
}

func summarizeActionList(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "0"
	}

	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return fmt.Sprintf("%d", countJSONCollection(raw))
	}
	if len(items) == 0 {
		return "0"
	}

	names := make([]string, 0, len(items))
	for _, item := range items {
		name := firstNonEmptyJSONField(item, "name", "default_name", "display_name", "title")
		if name == "" {
			name = humanizeIdentifier(firstNonEmptyJSONField(item, "action_type", "type", "kind"))
		}
		if strings.TrimSpace(name) == "" {
			name = "Unnamed"
		}
		names = append(names, name)
	}
	return summarizeNameList(names)
}

func normalizeWorkflowPatchForPrivateAPI(patch json.RawMessage) (json.RawMessage, error) {
	var objectPatch map[string]json.RawMessage
	if err := json.Unmarshal(patch, &objectPatch); err != nil {
		// Preserve existing invalid-patch behavior; ApplyJSONMergePatch will report it.
		return patch, nil
	}

	if rawDescription, ok := objectPatch["description"]; ok && bytes.Equal(bytes.TrimSpace(rawDescription), []byte("null")) {
		objectPatch["description"] = json.RawMessage(`""`)
	}

	normalized, err := json.Marshal(objectPatch)
	if err != nil {
		return nil, fmt.Errorf("normalize workflow patch: %w", err)
	}
	return normalized, nil
}

func summarizeNameList(names []string) string {
	const maxPreview = 3
	if len(names) == 0 {
		return "0"
	}

	preview := names
	if len(preview) > maxPreview {
		preview = preview[:maxPreview]
	}

	label := strings.Join(preview, ", ")
	if len(names) > maxPreview {
		label = fmt.Sprintf("%s, +%d more", label, len(names)-maxPreview)
	}
	return fmt.Sprintf("%d (%s)", len(names), label)
}

func firstNonEmptyJSONField(m map[string]json.RawMessage, keys ...string) string {
	for _, key := range keys {
		raw, ok := m[key]
		if !ok {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err == nil {
			value = strings.TrimSpace(value)
			if value != "" {
				return value
			}
		}
	}
	return ""
}

func humanizeIdentifier(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	value = strings.ReplaceAll(value, "_", " ")
	value = strings.ReplaceAll(value, "-", " ")
	value = strings.Join(strings.Fields(value), " ")
	if value == "" {
		return ""
	}

	parts := strings.Split(value, " ")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if len(part) == 1 {
			parts[i] = strings.ToUpper(part)
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + strings.ToLower(part[1:])
	}
	return strings.Join(parts, " ")
}
