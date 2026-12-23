package cloudkit

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

// schemaDeployResult is the plan, and the outcome, of schema deploy: the
// fields of asc cloudkit schema diff --from development --to production, plus
// the schemas and what was deployed.
type schemaDeployResult struct {
	asc.CloudKitSchemaDiffResult
	TeamID                string `json:"teamId"`
	DevelopmentSchemaUUID string `json:"developmentSchemaUUID"`
	ProductionSchemaUUID  string `json:"productionSchemaUUID"`
	DryRun                bool   `json:"dryRun"`
	Deployed              bool   `json:"deployed"`
	Verified              bool   `json:"verified"`
	DeployOutcome         string `json:"deployOutcome,omitempty"`
	Error                 string `json:"error,omitempty"`
}

func schemaDeployCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema deploy", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	dryRun := fs.Bool("dry-run", false, "Print the deploy plan without deploying; wins over --confirm")
	confirm := fs.Bool("confirm", false, "Deploy the development schema to production")
	failOnBreaking := fs.Bool("fail-on-breaking", false, "Exit non-zero when any change could break shipped clients")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "deploy",
		ShortUsage: "asc cloudkit schema deploy --container ID [--team-id ID] [--dry-run | --confirm] [--fail-on-breaking]",
		ShortHelp:  "Deploy the development schema to production.",
		LongHelp: `Deploy a container's development schema to production, as CloudKit
Console's "Deploy Schema Changes" does.

asc always fetches Apple's diff of development against production first and
prints every change in the shape of asc cloudkit schema diff --from
development --to production: changes and breakingChanges, each with a kind
(recordTypeAdded, fieldAdded, indexRemoved, ...) and a severity. With
--dry-run it stops there and exits 0; with neither --dry-run nor --confirm
it prints the plan and exits 2 asking for --confirm. With no changes it
prints "Production is up to date" and deploys nothing.

asc refuses to deploy, and exits 1, when the plan removes a record type or
field or changes a field's type, which production never allows, or when
Apple's diff has an operation asc cannot read (kind unknown); deploy those
in CloudKit Console. With --fail-on-breaking it refuses any breaking
change, which adds removed indexes. Both refusals apply to dry runs too, so
CI can gate on them.

With --confirm, asc sends the deploy once, then fetches the diff again and
fails unless production has a new schema and Apple's diff of the deployed
development schema against it is empty. The JSON receipt is printed
either way, with deployed, verified and error.

` + consoleSessionHelp + `

Examples:
  asc cloudkit schema deploy --container iCloud.com.example.app --dry-run
  asc cloudkit schema deploy --container iCloud.com.example.app --dry-run --fail-on-breaking --output json
  asc cloudkit schema deploy --container iCloud.com.example.app --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageErr(err)
			}
			if err := target.check(d); err != nil {
				return err
			}
			c, _, err := openConsole(ctx, d, *target.appleID)
			if err != nil {
				return err
			}
			var resolved consoleTarget
			var diff cloudkitcore.SchemaDiff
			var development, production []byte
			err = c.run(ctx, func(ctx context.Context) error {
				var err error
				if resolved, err = target.resolve(ctx, d, c); err != nil {
					return err
				}
				if diff, err = fetchSchemaDiff(ctx, c.client, resolved.path); err != nil {
					return err
				}
				if diff.OperationCount() == 0 {
					return nil
				}
				if development, err = c.client.Export(ctx, resolved.path+"/environments/DEVELOPMENT/schema/export"); err != nil {
					return err
				}
				production, err = c.client.Export(ctx, resolved.path+"/environments/PRODUCTION/schema/export")
				return err
			})
			if err != nil {
				return explainConsoleError(err, c.appleID, resolved.teamID, resolved.containerID)
			}
			planned := diff.Plan(string(development), string(production))
			if diff.OperationCount() > 0 {
				exported, err := cloudkitcore.DiffSchemas(ctx, "development", "production", string(development), string(production), true)
				if err != nil {
					return err
				}
				planned.AddedLines, planned.RemovedLines, planned.UnifiedDiff, planned.Warnings = exported.AddedLines, exported.RemovedLines, exported.UnifiedDiff, exported.Warnings
			}
			result := schemaDeployResult{
				CloudKitSchemaDiffResult: planned,
				TeamID:                   resolved.teamID,
				DevelopmentSchemaUUID:    diff.DevelopmentSchemaUUID,
				ProductionSchemaUUID:     diff.ProductionSchemaUUID,
				DryRun:                   *dryRun || !*confirm,
			}
			result.Container = resolved.containerID
			targetFlags := printedFlag(d, fs, "team-id", resolved.teamID, "TEAM_ID") + " " + printedFlag(d, fs, "container", resolved.containerID, "CONTAINER_ID")
			if refusal := deployRefusal(result.Changes, *failOnBreaking); refusal != "" {
				if err := printSchemaDeploy(d, result, format, *output.Pretty); err != nil {
					return err
				}
				return fmt.Errorf("refusing to deploy to production: %s", refusal)
			}
			if !result.HasChanges {
				return printSchemaDeploy(d, result, format, *output.Pretty)
			}
			plan, err := planOnly(ctx, *dryRun, *confirm, true, "schema deploy")
			if err != nil {
				return err
			}
			if plan {
				if err := printSchemaDeploy(d, result, format, *output.Pretty); err != nil {
					return err
				}
				if *dryRun {
					fmt.Fprintf(d.IO.ErrOut, "Dry run: pass --confirm to deploy %d change(s) to production.\n", len(result.Changes))
				}
				return confirmRequired(d, plan, *dryRun, "deploy the development schema to production")
			}
			schema, err := cloudkitcore.PathSegment("schema", diff.DevelopmentSchemaUUID)
			if err != nil {
				return err
			}
			// Promote is retried only after Apple answered 401 or 421, which
			// proves it was not applied. A redirect, a 5xx or no answer leaves
			// the outcome unknown, so it is never sent again.
			var unknownOutcome error
			err = c.run(ctx, func(ctx context.Context) error {
				_, err := c.client.Post(ctx, resolved.path+"/schema/"+schema+"/promote", nil, nil)
				if promoteOutcomeUnknown(err) {
					unknownOutcome = err
					return nil
				}
				return err
			})
			if err != nil {
				return explainConsoleError(err, c.appleID, resolved.teamID, resolved.containerID)
			}
			if unknownOutcome != nil {
				result.DeployOutcome = "unknown"
				err := fmt.Errorf("CloudKit did not confirm the deploy (%s), so it may or may not have reached production; check with `asc cloudkit schema diff %s --from development --to production` before deploying again", unknownOutcome.Error(), targetFlags)
				result.Error = err.Error()
				if printErr := printSchemaDeploy(d, result, format, *output.Pretty); printErr != nil {
					return errors.Join(err, printErr)
				}
				return err
			}
			result.Deployed = true
			var after cloudkitcore.SchemaDiff
			err = c.run(ctx, func(ctx context.Context) error {
				var err error
				after, err = fetchSchemaDiff(ctx, c.client, resolved.path)
				return err
			})
			switch {
			case err != nil:
				err = fmt.Errorf("deployed, but could not verify production: %w", explainConsoleError(err, c.appleID, resolved.teamID, resolved.containerID))
			case after.OperationCount() > 0 || after.DevelopmentSchemaUUID != diff.DevelopmentSchemaUUID || after.ProductionSchemaUUID == diff.ProductionSchemaUUID:
				err = fmt.Errorf("deployed, but CloudKit does not show development schema %s in production (production schema %s, %d operation(s) left); run asc cloudkit schema deploy %s to see what differs", diff.DevelopmentSchemaUUID, after.ProductionSchemaUUID, after.OperationCount(), targetFlags)
			default:
				result.Verified = true
			}
			if err != nil {
				result.Error = err.Error()
			}
			if printErr := printSchemaDeploy(d, result, format, *output.Pretty); printErr != nil {
				return errors.Join(err, printErr)
			}
			return err
		},
	}
}

// promoteOutcomeUnknown reports whether a failed promote may still have been
// applied: Apple redirected it, answered 5xx, or did not answer. Read-only
// mode refuses it before it is sent.
func promoteOutcomeUnknown(err error) bool {
	if err == nil || errors.Is(err, readonly.ErrRefused) {
		return false
	}
	if cloudkitcore.IsConsoleRedirect(err) {
		return true
	}
	apiErr, ok := errors.AsType[*cloudkitcore.APIError](err)
	return !ok || apiErr.StatusCode >= 500
}

func fetchSchemaDiff(ctx context.Context, client *cloudkitcore.ConsoleClient, containerPath string) (cloudkitcore.SchemaDiff, error) {
	raw, err := client.Get(ctx, containerPath+"/schema/diff", nil)
	if err != nil {
		return cloudkitcore.SchemaDiff{}, err
	}
	var diff cloudkitcore.SchemaDiff
	if err := json.Unmarshal(raw, &diff); err != nil {
		return cloudkitcore.SchemaDiff{}, fmt.Errorf("decode CloudKit schema diff: %w", err)
	}
	return diff, nil
}

// deployRefusal names the changes that stop a deploy, or returns "".
func deployRefusal(changes []asc.CloudKitSchemaChange, failOnBreaking bool) string {
	var rejected, breaking, unknown []string
	for _, c := range changes {
		label := c.Kind + " " + strings.Trim(c.RecordType+"."+c.Field, ".")
		switch {
		case c.Kind == cloudkitcore.ChangeUnknown:
			unknown = append(unknown, strings.Trim(c.RecordType+"."+c.Field, ".")+" ("+c.Detail+")")
		case c.Kind == cloudkitcore.ChangeRecordTypeRemoved || c.Kind == cloudkitcore.ChangeFieldRemoved || c.Kind == cloudkitcore.ChangeFieldTypeChanged:
			rejected = append(rejected, label)
		case c.Severity == cloudkitcore.SeverityBreaking:
			breaking = append(breaking, label)
		}
	}
	if len(unknown) > 0 {
		return fmt.Sprintf("asc cannot read %d change(s) in Apple's diff: %s; review and deploy them in CloudKit Console", len(unknown), strings.Join(unknown, ", "))
	}
	if len(rejected) > 0 {
		return fmt.Sprintf("Apple does not allow %s in production", strings.Join(rejected, ", "))
	}
	if failOnBreaking && len(breaking) > 0 {
		return fmt.Sprintf("--fail-on-breaking and %d breaking change(s): %s", len(breaking), strings.Join(breaking, ", "))
	}
	return ""
}

func printSchemaDeploy(d *shared.Deps, result schemaDeployResult, format string, pretty bool) error {
	table := func(markdown bool) func() error {
		return func() error {
			if !result.HasChanges {
				fmt.Fprintln(d.IO.Out, "Production is up to date.")
				return nil
			}
			fmt.Fprintf(d.IO.Out, "%s\n\n", result.Summary)
			headers := []string{"Record Type", "Field", "Change", "Severity", "Detail"}
			rows := make([][]string, 0, len(result.Changes))
			for _, c := range result.Changes {
				rows = append(rows, []string{c.RecordType, c.Field, c.Kind, c.Severity, c.Detail})
			}
			if markdown {
				asc.RenderMarkdownTo(d.IO.Out, headers, rows)
			} else {
				asc.RenderTableTo(d.IO.Out, headers, rows)
			}
			switch {
			case result.Verified:
				fmt.Fprintf(d.IO.Out, "Deployed %d change(s) to production; production now matches development.\n", len(result.Changes))
			case result.Deployed:
				fmt.Fprintf(d.IO.Out, "Deployed %d change(s) to production.\n", len(result.Changes))
			}
			return nil
		}
	}
	return d.PrintOutputWithRenderers(result, format, pretty, table(false), table(true))
}

func schemaHistoryCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema history", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "history",
		ShortUsage: "asc cloudkit schema history --container ID --environment development|production [flags]",
		ShortHelp:  "List an environment's schema versions.",
		LongHelp: `List an environment's schema versions, newest first.

JSON output is Apple's response body unchanged, with each version's text
schema and diff.

` + consoleSessionHelp + `

Examples:
  asc cloudkit schema history --container iCloud.com.example.app --environment production
  asc cloudkit schema history --container iCloud.com.example.app --environment development --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageErr(err)
			}
			if err := target.check(d); err != nil {
				return err
			}
			env, err := parseEnvironmentFlag(d, *environment)
			if err != nil {
				return err
			}
			return runConsoleRead(ctx, d, target, format, *output.Pretty, "/environments/"+env+"/schema/history",
				[]string{"Schema", "Created", "Record Types", "Changed Record Types", "Current"},
				func(raw json.RawMessage) ([][]string, error) {
					var body struct {
						DevelopmentSchemaUUID string `json:"developmentSchemaUuid"`
						ProductionSchemaUUID  string `json:"productionSchemaUuid"`
						Schemas               []struct {
							RecordTypeOperations []json.RawMessage `json:"recordTypeOperations"`
							Schema               struct {
								UUID        string            `json:"uuid"`
								CreatedAt   string            `json:"createdAt"`
								RecordTypes []json.RawMessage `json:"recordTypes"`
							} `json:"schema"`
						} `json:"schemas"`
					}
					if err := json.Unmarshal(raw, &body); err != nil {
						return nil, fmt.Errorf("decode CloudKit schema history: %w", err)
					}
					rows := make([][]string, 0, len(body.Schemas))
					for _, version := range body.Schemas {
						var envs []string
						if version.Schema.UUID != "" {
							if version.Schema.UUID == body.DevelopmentSchemaUUID {
								envs = append(envs, "development")
							}
							if version.Schema.UUID == body.ProductionSchemaUUID {
								envs = append(envs, "production")
							}
						}
						rows = append(rows, []string{
							version.Schema.UUID,
							version.Schema.CreatedAt,
							strconv.Itoa(len(version.Schema.RecordTypes)),
							strconv.Itoa(len(version.RecordTypeOperations)),
							strings.Join(envs, ", "),
						})
					}
					return rows, nil
				})
		},
	}
}
