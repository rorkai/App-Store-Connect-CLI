package cloudkit

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

func logsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit logs", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "logs",
		ShortUsage: "asc cloudkit logs <subcommand> [flags]",
		ShortHelp:  "Query a container's CloudKit database logs.",
		LongHelp: `Query a container's CloudKit database logs.

` + managementTokenHelp + `

Examples:
  asc cloudkit logs query --team-id TEAM123 --container iCloud.com.example.app --environment production`,
		FlagSet:     fs,
		UsageFunc:   d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{logsQueryCommand(d)},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

func logsQueryCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit logs query", flag.ExitOnError)
	teamID := fs.String("team-id", "", "Apple Developer Program team ID")
	container := fs.String("container", "", "CloudKit container ID (for example iCloud.com.example.app)")
	environment := fs.String("environment", "", "CloudKit environment: development or production")
	since := fs.String("since", "", "Earliest log time (RFC3339)")
	until := fs.String("until", "", "Latest log time (RFC3339)")
	database := fs.String("database", "", "Only logs for this database")
	operationType := fs.String("operation-type", "", "Only logs for this operation type")
	userID := fs.String("user-id", "", "Only logs for this user record ID")
	errorFilter := fs.String("error", "", "Only logs with this error")
	limit := fs.Int("limit", 0, "Maximum logs per page (Apple's default when unset)")
	paginate := fs.Bool("paginate", false, "Fetch every page")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "query",
		ShortUsage: "asc cloudkit logs query --team-id ID --container ID --environment ENV [flags]",
		ShortHelp:  "Query a container's CloudKit database logs.",
		LongHelp: `Query a container's CloudKit database logs.

Filter values are sent to Apple as given. JSON output is Apple's response body
unchanged. With --paginate, the logs of every page are returned in one body
without nextKey or previousKey.

The query is sent as a POST but only reads, so it runs in read-only mode.

` + managementTokenHelp + `

Examples:
  asc cloudkit logs query --team-id TEAM123 --container iCloud.com.example.app --environment production
  asc cloudkit logs query --team-id TEAM123 --container iCloud.com.example.app --environment production --since 2026-12-01T00:00:00Z --until 2026-12-02T00:00:00Z
  asc cloudkit logs query --team-id TEAM123 --container iCloud.com.example.app --environment development --paginate --output json`,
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
			cleanContainer := strings.TrimSpace(*container)
			if cleanContainer == "" {
				return d.RequiredFlag("--container")
			}
			for _, segment := range []struct{ name, value string }{{"--team-id", cleanTeam}, {"--container", cleanContainer}} {
				if segment.value == "." || segment.value == ".." || url.PathEscape(segment.value) != segment.value {
					return d.UsageErrorf("%s must not be . or .. or contain URL-reserved characters", segment.name)
				}
			}
			if strings.TrimSpace(*environment) == "" {
				return d.RequiredFlag("--environment")
			}
			env, err := normalizeEnvironment(*environment)
			if err != nil {
				return d.UsageError(err.Error())
			}
			if *limit < 0 {
				return d.UsageError("--limit must be a positive number")
			}
			query := cloudkitcore.DatabaseLogsQuery{
				EarliestTime:  strings.TrimSpace(*since),
				LatestTime:    strings.TrimSpace(*until),
				Database:      strings.TrimSpace(*database),
				UserID:        strings.TrimSpace(*userID),
				OperationType: strings.TrimSpace(*operationType),
				Error:         strings.TrimSpace(*errorFilter),
			}
			for _, bound := range []struct{ name, value string }{{"--since", query.EarliestTime}, {"--until", query.LatestTime}} {
				if bound.value == "" {
					continue
				}
				if _, err := time.Parse(time.RFC3339, bound.value); err != nil {
					return d.UsageErrorf("%s must be an RFC3339 time, for example 2026-12-01T00:00:00Z", bound.name)
				}
			}
			client, err := cloudkitcore.NewManagementClient(d.HTTPTransport())
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			raw, err := client.QueryDatabaseLogs(reqCtx, cleanTeam, cleanContainer, env, query, *limit, *paginate)
			if err != nil {
				return err
			}
			var page struct {
				NextKey string                       `json:"nextKey"`
				Logs    []map[string]json.RawMessage `json:"logs"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				return fmt.Errorf("decode CloudKit logs: %w", err)
			}
			columns := []string{"time", "database", "operationType", "error", "executionTimeMs", "requestId"}
			headers := []string{"Time", "Database", "Operation", "Error", "Execution ms", "Request ID"}
			rows := make([][]string, 0, len(page.Logs))
			for _, entry := range page.Logs {
				row := make([]string, len(columns))
				for i, column := range columns {
					row[i] = logValue(entry[column])
				}
				rows = append(rows, row)
			}
			if err := printRaw(d, raw, format, *output.Pretty, headers, rows); err != nil {
				return err
			}
			if page.NextKey != "" && format != "json" {
				fmt.Fprintln(d.IO.ErrOut, "More logs are available; use --paginate to fetch every page.")
			}
			return nil
		},
	}
}

func logValue(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	return string(raw)
}
