package cloudkit

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

const managementTokenHelp = `Requires a CloudKit management token in CLOUDKIT_MANAGEMENT_TOKEN. Create one
in CloudKit Console under Settings > Tokens & Keys.`

func teamsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit teams", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "teams",
		ShortUsage: "asc cloudkit teams <subcommand> [flags]",
		ShortHelp:  "List teams the CloudKit management token can access.",
		LongHelp: `List teams the CloudKit management token can access.

` + managementTokenHelp + `

Examples:
  asc cloudkit teams list`,
		FlagSet:     fs,
		UsageFunc:   d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{teamsListCommand(d)},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

func teamsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit teams list", flag.ExitOnError)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc cloudkit teams list [flags]",
		ShortHelp:  "List teams the CloudKit management token can access.",
		LongHelp: `List teams the CloudKit management token's user belongs to.

JSON output is Apple's response body unchanged.

` + managementTokenHelp + `

Examples:
  asc cloudkit teams list
  asc cloudkit teams list --output json --pretty`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageError(err.Error())
			}
			client, err := cloudkitcore.NewManagementClient(d.HTTPTransport())
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			raw, err := client.ListTeams(reqCtx)
			if err != nil {
				return err
			}
			var teams cloudkitcore.TeamsResponse
			if err := json.Unmarshal(raw, &teams); err != nil {
				return fmt.Errorf("decode CloudKit teams: %w", err)
			}
			headers := []string{"Team ID", "Name", "Type"}
			rows := make([][]string, 0, len(teams.Teams))
			for _, team := range teams.Teams {
				rows = append(rows, []string{team.TeamID, team.TeamName, team.TeamType})
			}
			return printRaw(d, raw, format, *output.Pretty, headers, rows)
		},
	}
}

func containersCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit containers", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "containers",
		ShortUsage: "asc cloudkit containers <subcommand> [flags]",
		ShortHelp:  "List a team's iCloud containers.",
		LongHelp: `List a team's iCloud containers.

` + managementTokenHelp + `

Examples:
  asc cloudkit containers list --team-id TEAM123`,
		FlagSet:     fs,
		UsageFunc:   d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{containersListCommand(d)},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

func containersListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit containers list", flag.ExitOnError)
	teamID := fs.String("team-id", "", "Apple Developer Program team ID")
	limit := fs.Int("limit", 0, "Maximum containers per page (Apple's default when unset)")
	paginate := fs.Bool("paginate", false, "Fetch every page")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc cloudkit containers list --team-id ID [flags]",
		ShortHelp:  "List a team's iCloud containers.",
		LongHelp: `List a team's iCloud containers.

JSON output is Apple's response body unchanged. With --paginate, the
containers of every page are returned in one body without nextKey.

` + managementTokenHelp + `

Examples:
  asc cloudkit containers list --team-id TEAM123
  asc cloudkit containers list --team-id TEAM123 --paginate --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageError(err.Error())
			}
			cleanTeam := strings.TrimSpace(*teamID)
			if cleanTeam == "" {
				return d.RequiredFlag("--team-id")
			}
			if err := validatePathSegmentFlag("team-id", cleanTeam); err != nil {
				return d.UsageError(err.Error())
			}
			if *limit < 0 {
				return d.UsageError("--limit must be a positive number")
			}
			client, err := cloudkitcore.NewManagementClient(d.HTTPTransport())
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			raw, err := client.ListContainers(reqCtx, cleanTeam, *limit, *paginate)
			if err != nil {
				return err
			}
			var page struct {
				NextKey    string                   `json:"nextKey"`
				Containers []cloudkitcore.Container `json:"containers"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				return fmt.Errorf("decode CloudKit containers: %w", err)
			}
			headers := []string{"Container", "Name", "Hidden"}
			rows := make([][]string, 0, len(page.Containers))
			for _, container := range page.Containers {
				rows = append(rows, []string{container.ID, container.Name, boolString(container.IsHidden)})
			}
			if err := printRaw(d, raw, format, *output.Pretty, headers, rows); err != nil {
				return err
			}
			if page.NextKey != "" && format != "json" {
				fmt.Fprintln(d.IO.ErrOut, "More containers are available; use --paginate to fetch every page.")
			}
			return nil
		},
	}
}

func printRaw(d *shared.Deps, raw json.RawMessage, format string, pretty bool, headers []string, rows [][]string) error {
	return d.PrintOutputWithRenderers(raw, format, pretty,
		func() error { asc.RenderTableTo(d.IO.Out, headers, rows); return nil },
		func() error { asc.RenderMarkdownTo(d.IO.Out, headers, rows); return nil },
	)
}

func fetchRemoteSchemaDiff(ctx context.Context, client *cloudkitcore.ManagementClient, teamID, containerID string) (json.RawMessage, cloudkitcore.SchemaDiff, error) {
	var diff cloudkitcore.SchemaDiff
	raw, err := client.SchemaDiff(ctx, teamID, containerID)
	if err != nil {
		return nil, diff, err
	}
	if err := json.Unmarshal(raw, &diff); err != nil {
		return nil, diff, fmt.Errorf("decode CloudKit schema diff: %w", err)
	}
	if strings.TrimSpace(diff.DevelopmentSchemaUUID) == "" && strings.TrimSpace(diff.ProductionSchemaUUID) == "" {
		return nil, diff, fmt.Errorf("unrecognized CloudKit schema diff response: it names neither developmentSchemaUUID nor productionSchemaUUID")
	}
	return raw, diff, nil
}

func schemaDiffRows(diff cloudkitcore.SchemaDiff) ([]string, [][]string) {
	headers := []string{"Kind", "Name", "Operation", "Detail"}
	rows := make([][]string, 0, len(diff.RecordTypeOperations)+len(diff.RoleOperations))
	for _, op := range diff.RecordTypeOperations {
		rows = append(rows, []string{"record type", op.RecordTypeName, op.OperationType, fmt.Sprintf("%d fields", len(op.Fields))})
	}
	for _, op := range diff.RoleOperations {
		rows = append(rows, []string{"role", op.Name, op.OperationType, op.Type})
	}
	return headers, rows
}

func printRemoteSchemaDiff(d *shared.Deps, raw json.RawMessage, diff cloudkitcore.SchemaDiff, format string, pretty bool) error {
	headers, rows := schemaDiffRows(diff)
	if err := printRaw(d, raw, format, pretty, headers, rows); err != nil {
		return err
	}
	if !diff.HasOperations() && format != "json" {
		fmt.Fprintln(d.IO.Out, "No schema differences.")
	}
	return nil
}

type schemaPromoteResult struct {
	Container             string          `json:"container"`
	DevelopmentSchemaUUID string          `json:"developmentSchemaUUID"`
	ProductionSchemaUUID  string          `json:"productionSchemaUUID"`
	RecordTypeOperations  int             `json:"recordTypeOperations"`
	RoleOperations        int             `json:"roleOperations"`
	Requested             bool            `json:"requested"`
	Response              json.RawMessage `json:"response,omitempty"`
}

func schemaPromoteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema promote", flag.ExitOnError)
	teamID := fs.String("team-id", "", "Apple Developer Program team ID")
	container := fs.String("container", "", "iCloud container identifier")
	developmentSchema := fs.String("development-schema", "", "Development schema UUID to promote, as printed by --dry-run (required with --confirm)")
	dryRun := fs.Bool("dry-run", false, "Print the operations promotion would apply without promoting")
	confirm := fs.Bool("confirm", false, "Confirm deploying the development schema to production (required unless --dry-run)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "promote",
		ShortUsage: "asc cloudkit schema promote --team-id ID --container ID (--dry-run | --confirm --development-schema UUID)",
		ShortHelp:  "Deploy the development schema to production.",
		LongHelp: `Deploy a CloudKit container's development schema to production.

Fetches the schema diff from the CloudKit management API, prints the operations
to stderr, then asks CloudKit to promote the development schema the diff names.
When development and production already match, it promotes nothing and exits 0
with requested set to false. Deploying to production cannot be undone: record
types and fields added to production cannot be deleted.

With --dry-run, prints the operations promotion would apply, the same output as
asc cloudkit schema diff --remote, and promotes nothing, then reports the
development schema UUID. --confirm requires that UUID in --development-schema
and refuses unless the fresh diff names the same UUID.

requested is true when CloudKit answered the promote request with a 2xx status;
response holds its body, if any.

` + managementTokenHelp + `

Examples:
  asc cloudkit schema promote --team-id TEAM123 --container iCloud.com.example.app --dry-run
  asc cloudkit schema promote --team-id TEAM123 --container iCloud.com.example.app --confirm --development-schema 3F2504E0-4F89-11D3-9A0C-0305E82C3301`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageError(err.Error())
			}
			cleanTeam := strings.TrimSpace(*teamID)
			cleanContainer := strings.TrimSpace(*container)
			if cleanTeam == "" {
				return d.RequiredFlag("--team-id")
			}
			if cleanContainer == "" {
				return d.RequiredFlag("--container")
			}
			wantSchema := strings.TrimSpace(*developmentSchema)
			if flagWasSet(fs, "development-schema") && wantSchema == "" {
				return d.UsageError("--development-schema must not be empty")
			}
			for _, f := range [][2]string{{"team-id", cleanTeam}, {"container", cleanContainer}, {"development-schema", wantSchema}} {
				if err := validatePathSegmentFlag(f[0], f[1]); err != nil {
					return d.UsageError(err.Error())
				}
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}
			if !*dryRun && wantSchema == "" {
				return d.UsageError("--development-schema is required with --confirm; run with --dry-run to print the development schema UUID")
			}

			client, err := cloudkitcore.NewManagementClient(d.HTTPTransport())
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			raw, diff, err := fetchRemoteSchemaDiff(reqCtx, client, cleanTeam, cleanContainer)
			if err != nil {
				return err
			}
			schemaUUID := strings.TrimSpace(diff.DevelopmentSchemaUUID)
			if wantSchema != "" && schemaUUID != wantSchema {
				return fmt.Errorf("cloudkit schema promote: the diff names development schema %q, not --development-schema %q; review it with --dry-run", schemaUUID, wantSchema)
			}
			if *dryRun {
				if err := printRemoteSchemaDiff(d, raw, diff, format, *output.Pretty); err != nil {
					return err
				}
				if diff.HasOperations() && schemaUUID != "" {
					fmt.Fprintf(d.IO.ErrOut, "Development schema: %s\nTo promote exactly this schema, rerun with --confirm --development-schema %s\n", schemaUUID, schemaUUID)
				}
				return nil
			}
			result := schemaPromoteResult{
				Container:             cleanContainer,
				DevelopmentSchemaUUID: schemaUUID,
				ProductionSchemaUUID:  strings.TrimSpace(diff.ProductionSchemaUUID),
				RecordTypeOperations:  len(diff.RecordTypeOperations),
				RoleOperations:        len(diff.RoleOperations),
			}
			if diff.HasOperations() {
				if schemaUUID == "" {
					return fmt.Errorf("cloudkit schema promote: schema diff response has no developmentSchemaUUID")
				}
				headers, rows := schemaDiffRows(diff)
				fmt.Fprintf(d.IO.ErrOut, "Promoting development schema %s to production:\n", schemaUUID)
				asc.RenderTableTo(d.IO.ErrOut, headers, rows)
				response, err := client.PromoteSchema(reqCtx, cleanTeam, cleanContainer, schemaUUID)
				if err != nil {
					var apiErr *cloudkitcore.ManagementAPIError
					if errors.As(err, &apiErr) || errors.Is(err, readonly.ErrRefused) {
						return err
					}
					return fmt.Errorf("cloudkit schema promote: the promote request for %s may have been applied; check with asc cloudkit schema promote --dry-run: %w", schemaUUID, err)
				}
				result.Requested = true
				result.Response = response
			} else {
				fmt.Fprintln(d.IO.ErrOut, "Development and production schemas match; nothing to promote.")
			}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Container", "Development Schema", "Record Type Operations", "Role Operations", "Requested"},
				[][]string{{result.Container, result.DevelopmentSchemaUUID, fmt.Sprint(result.RecordTypeOperations), fmt.Sprint(result.RoleOperations), fmt.Sprint(result.Requested)}},
			)
		},
	}
}
