package cloudkit

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

const managementTokenHelp = `Uses the CloudKit management token from CLOUDKIT_MANAGEMENT_TOKEN, or the one
saved with asc cloudkit auth login --type management --token-stdin.`

func teamsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit teams", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "teams",
		ShortUsage: "asc cloudkit teams <subcommand> [flags]",
		ShortHelp:  "List teams the CloudKit management token can access.",
		LongHelp: `List teams the CloudKit management token can access.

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
			client, err := managementClient(d)
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			raw, err := client.ListTeams(reqCtx)
			if err != nil {
				return explainError(err)
			}
			var teams cloudkitcore.TeamsResponse
			if err := json.Unmarshal(raw, &teams); err != nil {
				return fmt.Errorf("decode CloudKit teams: %w", err)
			}
			rows := make([][]string, 0, len(teams.Teams))
			for _, team := range teams.Teams {
				rows = append(rows, []string{team.TeamID, team.TeamName, team.TeamType})
			}
			return printRaw(d, raw, format, *output.Pretty, []string{"Team ID", "Name", "Type"}, rows)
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

Examples:
  asc cloudkit containers list`,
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
	teamID := bindTeamIDFlag(fs)
	query := fs.String("query", "", "Only containers whose name or identifier contains TEXT")
	includeHidden := fs.Bool("include-hidden", false, "Include hidden containers")
	limit := fs.Int("limit", 0, "Maximum containers per page (Apple's default when unset)")
	paginate := fs.Bool("paginate", false, "Fetch every page")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc cloudkit containers list [--team-id ID] [flags]",
		ShortHelp:  "List a team's iCloud containers.",
		LongHelp: `List a team's iCloud containers.

JSON output is Apple's response body unchanged. With --paginate, the
containers of every page are returned in one body without nextKey.

` + managementTokenHelp + `

Examples:
  asc cloudkit containers list
  asc cloudkit containers list --team-id TEAM123 --query example --paginate --output json`,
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
			limitSet := false
			fs.Visit(func(f *flag.Flag) { limitSet = limitSet || f.Name == "limit" })
			if limitSet && *limit < 1 {
				return d.UsageError("--limit must be greater than 0")
			}
			if err := checkTeamIDFlag(d, *teamID); err != nil {
				return err
			}
			client, err := managementClient(d)
			if err != nil {
				return err
			}
			team, err := resolveTeamID(ctx, d, client, *teamID)
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			raw, err := client.ListContainers(reqCtx, team, cloudkitcore.ContainersQuery{
				Query:      strings.TrimSpace(*query),
				ShowHidden: *includeHidden,
				Limit:      *limit,
				Paginate:   *paginate,
			})
			if err != nil {
				return explainError(err)
			}
			var page struct {
				NextKey    string                   `json:"nextKey"`
				Containers []cloudkitcore.Container `json:"containers"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				return fmt.Errorf("decode CloudKit containers: %w", err)
			}
			rows := make([][]string, 0, len(page.Containers))
			for _, container := range page.Containers {
				rows = append(rows, []string{container.ID, container.Name, strconv.FormatBool(container.IsHidden)})
			}
			if err := printRaw(d, raw, format, *output.Pretty, []string{"Container", "Name", "Hidden"}, rows); err != nil {
				return err
			}
			if page.NextKey != "" && format != "json" {
				fmt.Fprintln(d.IO.ErrOut, "More containers are available; use --paginate to fetch every page.")
			}
			return nil
		},
	}
}
