package cloudkit

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

// telemetryMetrics maps --metric values to CloudKit Console's chart IDs.
var telemetryMetrics = map[string]string{
	"requests":           "REQUESTS_COUNT",
	"errors":             "TOTAL_ERRORS",
	"error-rate":         "ERROR_RATE",
	"latency":            "LATENCY",
	"bandwidth":          "TOTAL_BANDWIDTH",
	"asset-bandwidth":    "BANDWIDTH_ASSET",
	"metadata-bandwidth": "BANDWIDTH_METADATA",
	"request-size":       "REQUEST_SIZE",
}

var telemetryGranularities = []string{"custom", "day", "week", "month"}

func sortedMetricNames() string {
	names := make([]string, 0, len(telemetryMetrics))
	for name := range telemetryMetrics {
		names = append(names, name)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// timeWindow resolves --since, --start and --end to a UTC window ending now
// unless --end says otherwise.
func timeWindow(d *shared.Deps, since, start, end string) (time.Time, time.Time, error) {
	to := d.Now().UTC()
	if strings.TrimSpace(end) != "" {
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(end))
		if err != nil {
			return time.Time{}, time.Time{}, d.UsageError("--end must be an RFC 3339 time, such as 2026-12-05T10:00:00Z")
		}
		to = parsed.UTC()
	}
	if strings.TrimSpace(start) != "" {
		if strings.TrimSpace(since) != "" {
			return time.Time{}, time.Time{}, d.UsageError("--since and --start are mutually exclusive")
		}
		from, err := time.Parse(time.RFC3339, strings.TrimSpace(start))
		if err != nil {
			return time.Time{}, time.Time{}, d.UsageError("--start must be an RFC 3339 time, such as 2026-12-04T10:00:00Z")
		}
		if !from.Before(to) {
			return time.Time{}, time.Time{}, d.UsageError("--start must be before --end")
		}
		return from.UTC(), to, nil
	}
	window, err := time.ParseDuration(strings.TrimSpace(since))
	if err != nil || window <= 0 {
		return time.Time{}, time.Time{}, d.UsageError("--since must be a positive duration, such as 30m, 24h or 168h")
	}
	return to.Add(-window), to, nil
}

func telemetryCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit telemetry", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	metric := fs.String("metric", "requests", "Metric: "+sortedMetricNames())
	since := fs.String("since", "", "Window ending now, such as 1h, 24h or 168h (default 24h)")
	start := fs.String("start", "", "Window start, RFC 3339 (instead of --since)")
	end := fs.String("end", "", "Window end, RFC 3339 (default now)")
	granularity := fs.String("granularity", "custom", "Bucketing: custom (Apple picks the bucket for the window), day, week or month")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "telemetry",
		ShortUsage: "asc cloudkit telemetry --container ID --environment development|production [--metric NAME] [--since 24h] [flags]",
		ShortHelp:  "Read a container's request, error, latency and bandwidth charts.",
		LongHelp: `Read one of CloudKit Console's telemetry charts for a container
environment: requests, errors, error-rate, latency, bandwidth,
asset-bandwidth, metadata-bandwidth or request-size.

JSON output is Apple's response body unchanged; the table lists every
series point.

` + consoleSessionHelp + `

Examples:
  asc cloudkit telemetry --container iCloud.com.example.app --environment production
  asc cloudkit telemetry --container iCloud.com.example.app --environment production --metric errors --since 168h
  asc cloudkit telemetry --container iCloud.com.example.app --environment development --metric latency --start 2026-12-01T00:00:00Z --end 2026-12-02T00:00:00Z`,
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
			if err := target.check(d); err != nil {
				return err
			}
			env, err := parseEnvironmentFlag(d, *environment)
			if err != nil {
				return err
			}
			chartID, ok := telemetryMetrics[strings.ToLower(strings.TrimSpace(*metric))]
			if !ok {
				return d.UsageErrorf("--metric must be one of: %s", sortedMetricNames())
			}
			grain := strings.ToLower(strings.TrimSpace(*granularity))
			if !slices.Contains(telemetryGranularities, grain) {
				return d.UsageErrorf("--granularity must be one of: %s", strings.Join(telemetryGranularities, ", "))
			}
			window := *since
			if strings.TrimSpace(window) == "" && strings.TrimSpace(*start) == "" {
				window = "24h"
			}
			from, to, err := timeWindow(d, window, *start, *end)
			if err != nil {
				return err
			}
			c, err := openConsole(d, *target.appleID)
			if err != nil {
				return err
			}
			var resolved consoleTarget
			var raw json.RawMessage
			err = c.run(ctx, func(ctx context.Context) error {
				var err error
				if resolved, err = target.resolve(ctx, d, c); err != nil {
					return err
				}
				path := "/v1/chart/telemetry/database/operation" + strings.TrimPrefix(resolved.path, "/v1/database") + "/environments/" + env
				query := url.Values{}
				query.Set("chartId", chartID)
				query.Set("granularity", strings.ToUpper(grain))
				raw, err = c.client.Query(ctx, path, query, cloudkitcore.NewTelemetryWindow(from, to))
				return err
			})
			if err != nil {
				return explainConsoleError(err, c.appleID, resolved.teamID, resolved.containerID)
			}
			var body struct {
				Charts []struct {
					Title       string `json:"title"`
					ValueFormat string `json:"valueFormat"`
					Series      []struct {
						Name string `json:"name"`
						Data []struct {
							Time  string          `json:"time"`
							Value json.RawMessage `json:"value"`
						} `json:"data"`
					} `json:"series"`
				} `json:"charts"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				return fmt.Errorf("decode CloudKit telemetry: %w", err)
			}
			rows := [][]string{}
			for _, chart := range body.Charts {
				for _, series := range chart.Series {
					for _, point := range series.Data {
						rows = append(rows, []string{point.Time, chart.Title, series.Name, string(point.Value), chart.ValueFormat})
					}
				}
			}
			return printRaw(d, raw, format, *output.Pretty, []string{"Time", "Chart", "Series", "Value", "Format"}, rows)
		},
	}
}

const maxLogsPerPage = 1000

func logsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit logs", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	since := fs.String("since", "", "Window ending now, such as 30m, 1h or 24h (default 1h)")
	start := fs.String("start", "", "Window start, RFC 3339 (instead of --since)")
	end := fs.String("end", "", "Window end, RFC 3339 (default now)")
	limit := fs.Int("limit", 100, "Maximum log entries per page (1-1000)")
	paginate := fs.Bool("paginate", false, "Fetch every entry in the window")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "logs",
		ShortUsage: "asc cloudkit logs --container ID --environment development|production [--since 1h] [--limit N] [--paginate]",
		ShortHelp:  "Read a container's database operation logs.",
		LongHelp: `Read the database operation logs CloudKit Console shows for a container
environment, newest first.

JSON output is Apple's response body. With --paginate, asc pages back from
the end of the window and returns every entry in one body.

` + consoleSessionHelp + `

Examples:
  asc cloudkit logs --container iCloud.com.example.app --environment production
  asc cloudkit logs --container iCloud.com.example.app --environment development --since 24h --paginate --output json`,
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
			if err := target.check(d); err != nil {
				return err
			}
			env, err := parseEnvironmentFlag(d, *environment)
			if err != nil {
				return err
			}
			if *limit < 1 || *limit > maxLogsPerPage {
				return d.UsageErrorf("--limit must be between 1 and %d", maxLogsPerPage)
			}
			window := *since
			if strings.TrimSpace(window) == "" && strings.TrimSpace(*start) == "" {
				window = "1h"
			}
			from, to, err := timeWindow(d, window, *start, *end)
			if err != nil {
				return err
			}
			c, err := openConsole(d, *target.appleID)
			if err != nil {
				return err
			}
			var resolved consoleTarget
			var entries []json.RawMessage
			var rows [][]string
			err = c.run(ctx, func(ctx context.Context) error {
				var err error
				if resolved, err = target.resolve(ctx, d, c); err != nil {
					return err
				}
				path := "/v1/logs/database" + strings.TrimPrefix(resolved.path, "/v1/database") + "/environments/" + env + "/logs2"
				entries, rows, err = fetchLogs(ctx, c.client, path, from, to, *limit, *paginate)
				return err
			})
			if err != nil {
				return explainConsoleError(err, c.appleID, resolved.teamID, resolved.containerID)
			}
			raw, err := json.Marshal(struct {
				Logs       []json.RawMessage `json:"logs"`
				TotalCount int               `json:"totalCount"`
			}{Logs: entries, TotalCount: len(entries)})
			if err != nil {
				return err
			}
			return printRaw(d, raw, format, *output.Pretty, []string{"Time", "Operation", "Status", "Database", "Platform", "Ms", "Request"}, rows)
		},
	}
}

type logEntry struct {
	Time            string `json:"time"`
	OperationType   string `json:"operationType"`
	OverallStatus   string `json:"overallStatus"`
	Database        string `json:"database"`
	Platform        string `json:"platform"`
	ExecutionTimeMs string `json:"executionTimeMs"`
	RequestID       string `json:"requestId"`
}

// fetchLogs reads logs newest first. Apple's logs2 has no page cursor, so
// --paginate moves the window's end back to the oldest entry of each full
// page and drops entries it already has.
func fetchLogs(ctx context.Context, client *cloudkitcore.ConsoleClient, path string, from, to time.Time, limit int, paginate bool) ([]json.RawMessage, [][]string, error) {
	entries := []json.RawMessage{}
	rows := [][]string{}
	seen := map[string]bool{}
	for {
		raw, err := client.Query(ctx, path, cloudkitcore.LogsQuery(limit), cloudkitcore.NewTelemetryWindow(from, to))
		if err != nil {
			return nil, nil, err
		}
		var page struct {
			Logs []json.RawMessage `json:"logs"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, nil, fmt.Errorf("decode CloudKit logs: %w", err)
		}
		added := 0
		oldest := to
		for _, item := range page.Logs {
			var entry logEntry
			if err := json.Unmarshal(item, &entry); err != nil {
				return nil, nil, fmt.Errorf("decode CloudKit log entry: %w", err)
			}
			key := entry.RequestID + "|" + entry.Time + "|" + entry.OperationType
			if seen[key] {
				continue
			}
			seen[key] = true
			added++
			entries = append(entries, item)
			rows = append(rows, []string{entry.Time, entry.OperationType, entry.OverallStatus, entry.Database, entry.Platform, entry.ExecutionTimeMs, entry.RequestID})
			if at, err := time.Parse(time.RFC3339Nano, entry.Time); err == nil && at.Before(oldest) {
				oldest = at
			}
		}
		if !paginate || len(page.Logs) < limit || added == 0 || !oldest.After(from) {
			return entries, rows, nil
		}
		// Keep the oldest millisecond in the next window: entries sharing it
		// may not all have fit in this page.
		to = oldest.Add(time.Millisecond)
	}
}

func adminCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit admin", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "admin",
		ShortUsage: "asc cloudkit admin <subcommand> [flags]",
		ShortHelp:  "Read a container's record types, roles, members, settings and subscription types.",
		LongHelp: `Read a container's record types, security roles, team members,
environment settings and subscription types, as CloudKit Console shows them.
These commands only read.

` + consoleSessionHelp + `

Examples:
  asc cloudkit admin record-types --container iCloud.com.example.app --environment production
  asc cloudkit admin roles --container iCloud.com.example.app --environment development
  asc cloudkit admin team-members --container iCloud.com.example.app`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			adminReadCommand(d, adminRead{
				name: "record-types", short: "List an environment's record types.", suffix: "/recordTypes",
				headers: []string{"Record Type", "Fields", "Indexes", "Roles"},
				rows: func(raw json.RawMessage) ([][]string, error) {
					var body struct {
						RecordTypes []struct {
							Name    string            `json:"recordTypeName"`
							Fields  []json.RawMessage `json:"fields"`
							Indexes []json.RawMessage `json:"indexes"`
							Roles   []json.RawMessage `json:"roles"`
						} `json:"recordTypes"`
					}
					if err := json.Unmarshal(raw, &body); err != nil {
						return nil, fmt.Errorf("decode CloudKit record types: %w", err)
					}
					rows := [][]string{}
					for _, rt := range body.RecordTypes {
						rows = append(rows, []string{rt.Name, strconv.Itoa(len(rt.Fields)), strconv.Itoa(len(rt.Indexes)), strconv.Itoa(len(rt.Roles))})
					}
					return rows, nil
				},
			}),
			adminReadCommand(d, adminRead{
				name: "roles", short: "List an environment's security roles.", suffix: "/roles",
				headers: []string{"ID", "Role", "Type", "Record Type Permissions"},
				rows: func(raw json.RawMessage) ([][]string, error) {
					var body struct {
						Roles []struct {
							ID          json.RawMessage   `json:"id"`
							Name        string            `json:"name"`
							Type        string            `json:"type"`
							Permissions []json.RawMessage `json:"recordTypePermissions"`
						} `json:"roles"`
					}
					if err := json.Unmarshal(raw, &body); err != nil {
						return nil, fmt.Errorf("decode CloudKit roles: %w", err)
					}
					rows := [][]string{}
					for _, role := range body.Roles {
						rows = append(rows, []string{string(role.ID), role.Name, role.Type, strconv.Itoa(len(role.Permissions))})
					}
					return rows, nil
				},
			}),
			adminReadCommand(d, adminRead{
				name: "team-members", short: "List the team members who can reach the container.", suffix: "/teamMembers", noEnvironment: true,
				filter: dropMemberIDs, bodyNote: "JSON output is Apple's response body without each member's dsid and containerUserId.",
				headers: []string{"Apple Account", "Name", "Permissions", "Program Admin"},
				rows: func(raw json.RawMessage) ([][]string, error) {
					var body struct {
						Members []struct {
							AppleID      string   `json:"appleId"`
							FirstName    string   `json:"firstName"`
							LastName     string   `json:"lastName"`
							Permissions  []string `json:"permissions"`
							ProgramAdmin bool     `json:"programAdmin"`
						} `json:"members"`
					}
					if err := json.Unmarshal(raw, &body); err != nil {
						return nil, fmt.Errorf("decode CloudKit team members: %w", err)
					}
					rows := [][]string{}
					for _, m := range body.Members {
						rows = append(rows, []string{m.AppleID, strings.TrimSpace(m.FirstName + " " + m.LastName), strings.Join(m.Permissions, ", "), strconv.FormatBool(m.ProgramAdmin)})
					}
					return rows, nil
				},
			}),
			adminReadCommand(d, adminRead{
				name: "settings", short: "Show an environment's settings.", suffix: "/settings",
				headers: []string{"Setting", "Value"},
				rows: func(raw json.RawMessage) ([][]string, error) {
					var body struct {
						Settings map[string]json.RawMessage `json:"settings"`
					}
					if err := json.Unmarshal(raw, &body); err != nil {
						return nil, fmt.Errorf("decode CloudKit settings: %w", err)
					}
					keys := make([]string, 0, len(body.Settings))
					for key := range body.Settings {
						keys = append(keys, key)
					}
					slices.Sort(keys)
					rows := [][]string{}
					for _, key := range keys {
						rows = append(rows, []string{key, string(body.Settings[key])})
					}
					return rows, nil
				},
			}),
			adminReadCommand(d, adminRead{
				name: "subscription-types", short: "List the record types the public database's subscriptions can watch.", suffix: "/databases/PUBLIC/subscriptionTypes",
				headers: []string{"Record Type", "Mutations", "Filters"},
				rows: func(raw json.RawMessage) ([][]string, error) {
					var body struct {
						SubscriptionTypes []struct {
							RecordType string            `json:"recordType"`
							Mutations  []string          `json:"mutations"`
							Filters    []json.RawMessage `json:"filters"`
						} `json:"subscriptionTypes"`
					}
					if err := json.Unmarshal(raw, &body); err != nil {
						return nil, fmt.Errorf("decode CloudKit subscription types: %w", err)
					}
					rows := [][]string{}
					for _, st := range body.SubscriptionTypes {
						rows = append(rows, []string{st.RecordType, strings.Join(st.Mutations, ", "), strconv.Itoa(len(st.Filters))})
					}
					return rows, nil
				},
			}),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

type adminRead struct {
	name          string
	short         string
	suffix        string
	noEnvironment bool
	headers       []string
	rows          func(json.RawMessage) ([][]string, error)
	// filter, when set, rewrites Apple's body before it is printed, and
	// bodyNote then says how.
	filter   func(json.RawMessage) (json.RawMessage, error)
	bodyNote string
}

// dropMemberIDs removes each team member's dsid and containerUserId, Apple's
// internal account identifiers, from a teamMembers body.
func dropMemberIDs(raw json.RawMessage) (json.RawMessage, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return nil, fmt.Errorf("decode CloudKit team members: body is not an object")
	}
	var members []map[string]json.RawMessage
	if err := json.Unmarshal(body["members"], &members); err != nil {
		return nil, fmt.Errorf("decode CloudKit team members: %w", err)
	}
	if members == nil {
		return raw, nil
	}
	for _, m := range members {
		delete(m, "dsid")
		delete(m, "containerUserId")
	}
	encoded, err := json.Marshal(members)
	if err != nil {
		return nil, err
	}
	body["members"] = encoded
	return json.Marshal(body)
}

func adminReadCommand(d *shared.Deps, spec adminRead) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit admin "+spec.name, flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	var environment *string
	usage := "asc cloudkit admin " + spec.name + " --container ID"
	example := "asc cloudkit admin " + spec.name + " --container iCloud.com.example.app"
	if !spec.noEnvironment {
		environment = bindEnvironmentFlag(fs)
		usage += " --environment development|production"
		example += " --environment production"
	}
	output := d.BindOutputFlags(fs)
	bodyNote := spec.bodyNote
	if bodyNote == "" {
		bodyNote = "JSON output is Apple's response body unchanged."
	}
	return &ffcli.Command{
		Name:       spec.name,
		ShortUsage: usage + " [flags]",
		ShortHelp:  spec.short,
		LongHelp: spec.short + `

` + bodyNote + `

` + consoleSessionHelp + `

Examples:
  ` + example,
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
			if err := target.check(d); err != nil {
				return err
			}
			suffix := spec.suffix
			if environment != nil {
				env, err := parseEnvironmentFlag(d, *environment)
				if err != nil {
					return err
				}
				suffix = "/environments/" + env + suffix
			}
			return runConsoleReadFiltered(ctx, d, target, format, *output.Pretty, suffix, spec.headers, spec.rows, spec.filter)
		},
	}
}
