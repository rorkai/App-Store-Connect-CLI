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
			return time.Time{}, time.Time{}, d.InvalidUsageError("--end must be an RFC 3339 time, such as 2026-12-05T10:00:00Z")
		}
		to = parsed.UTC()
	}
	if strings.TrimSpace(start) != "" {
		if strings.TrimSpace(since) != "" {
			return time.Time{}, time.Time{}, d.InvalidUsageError("--since and --start are mutually exclusive")
		}
		from, err := time.Parse(time.RFC3339, strings.TrimSpace(start))
		if err != nil {
			return time.Time{}, time.Time{}, d.InvalidUsageError("--start must be an RFC 3339 time, such as 2026-12-04T10:00:00Z")
		}
		if !from.Before(to) {
			return time.Time{}, time.Time{}, d.InvalidUsageError("--start must be before --end")
		}
		return from.UTC(), to, nil
	}
	window, err := time.ParseDuration(strings.TrimSpace(since))
	if err != nil || window <= 0 {
		return time.Time{}, time.Time{}, d.InvalidUsageError("--since must be a positive duration, such as 30m, 24h or 168h")
	}
	return to.Add(-window), to, nil
}

func telemetryCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit telemetry", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	metric := fs.String("metric", "requests", "Metric: "+sortedMetricNames())
	since := fs.String("since", "24h", "Window ending now, such as 1h, 24h or 168h")
	start := fs.String("start", "", "Window start, RFC 3339 (instead of --since)")
	end := fs.String("end", "", "Window end, RFC 3339 (default: now)")
	granularity := fs.String("granularity", "custom", "Bucketing: custom (Apple picks the bucket for the window), day, week or month")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "telemetry",
		ShortUsage: "asc cloudkit telemetry --container ID --environment development|production [--metric NAME] [--since 24h] [flags]",
		ShortHelp:  "Read a container's request, error, latency and bandwidth charts.",
		LongHelp: `Read one of CloudKit Console's telemetry charts for a container
environment: requests, errors, error-rate, latency, bandwidth,
asset-bandwidth, metadata-bandwidth or request-size.

--granularity day, week and month return Apple's fixed window ending at
today 00:00 UTC (the previous day, 7 days or 30 days), so they take no
--since, --start or --end and leave out today's data.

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
				return d.UsageErr(err)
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
				return d.InvalidUsageErrorf("--metric must be one of: %s", sortedMetricNames())
			}
			grain := strings.ToLower(strings.TrimSpace(*granularity))
			if !slices.Contains(telemetryGranularities, grain) {
				return d.InvalidUsageErrorf("--granularity must be one of: %s", strings.Join(telemetryGranularities, ", "))
			}
			if grain != "custom" {
				windowSet := shared.FlagProvided(fs, "since", "start", "end")
				if windowSet {
					return d.InvalidUsageErrorf("--granularity %s returns Apple's fixed window ending at today 00:00 UTC; drop --since, --start and --end, or use --granularity custom", grain)
				}
			}
			from, to, err := timeWindow(d, sinceFlag(fs, *since), *start, *end)
			if err != nil {
				return err
			}
			c, _, err := openConsole(ctx, d, *target.appleID)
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

// Log filter values CloudKit Console offers (GET /v1/logs/database/teams/{team}/containers/{container}/supportedTypes).
var (
	logOperations = []string{"AssetUploadTokenFetch", "DatabaseChanges", "RecordDelete", "RecordFetch", "RecordModify", "RecordQuery", "RecordResolveToken", "RecordSave", "ShareAccept", "ShareAccess", "ShareDecline", "ShareMetadataFetch", "SubscriptionCreate", "SubscriptionDelete", "SubscriptionFetch", "SubscriptionModify", "UserRetrieve", "WebAuthTokenFetch", "ZoneChanges", "ZoneDelete", "ZoneFetch", "ZoneModify", "ZoneSave", "Other"}
	logStatuses   = []string{"SUCCESS", "USER_ERROR", "SERVICE_UNAVAILABLE", "SERVER_ERROR"}
	logErrors     = []string{"ACCESS_DENIED", "BAD_REQUEST", "CONFLICT", "INTERNAL_ERROR", "NOT_FOUND", "QUOTA_EXCEEDED", "THROTTLED", "TRY_AGAIN_LATER", "VALIDATING_REFERENCE_ERROR", "ZONE_NOT_FOUND", "OTHER"}
	logPlatforms  = []string{"iPhone", "iPad", "Mac", "Watch", "AppleTV", "HomePod", "Vision", "Other"}
)

// logFilterValues splits a comma-separated flag and maps each value to
// Apple's spelling, ignoring case.
func logFilterValues(d *shared.Deps, name, value string, allowed []string) ([]string, error) {
	values := shared.SplitUniqueCSV(value)
	for i, v := range values {
		j := slices.IndexFunc(allowed, func(a string) bool { return strings.EqualFold(a, v) })
		if j < 0 {
			return nil, d.InvalidUsageErrorf("--%s must be one of: %s", name, strings.Join(allowed, ", "))
		}
		values[i] = allowed[j]
	}
	return values, nil
}

func logsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit logs", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	since := fs.String("since", "1h", "Window ending now, such as 30m, 1h or 24h (Apple keeps 7 days)")
	start := fs.String("start", "", "Window start, RFC 3339 (instead of --since)")
	end := fs.String("end", "", "Window end, RFC 3339, exclusive (default: now)")
	limit := fs.Int("limit", 100, "Maximum log entries per page (1-1000)")
	paginate := fs.Bool("paginate", false, "Fetch every entry in the window")
	operation := fs.String("operation", "", "Only these operations, comma-separated, such as RecordQuery,RecordModify")
	status := fs.String("status", "", "Only these statuses, comma-separated: "+strings.Join(logStatuses, ", "))
	errorCode := fs.String("error", "", "Only these errors, comma-separated, such as NOT_FOUND,THROTTLED")
	platform := fs.String("platform", "", "Only these platforms, comma-separated: "+strings.Join(logPlatforms, ", "))
	database := fs.String("database", "", "Only this database: public, private or shared")
	zone := fs.String("zone", "", "Only this zone name")
	user := fs.String("user", "", "Only these CloudKit user record names, comma-separated")
	requestID := fs.String("request-id", "", "Only these request IDs, comma-separated")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "logs",
		ShortUsage: "asc cloudkit logs --container ID --environment development|production [--since 1h] [--operation NAME] [--limit N] [--paginate]",
		ShortHelp:  "Read a container's database operation logs.",
		LongHelp: `Read the database operation logs CloudKit Console shows for a container
environment, newest first. Filters match CloudKit Console's log filters.

JSON output has Apple's log entries in logs, their count in totalCount,
and truncated: true when the page was full, so the window may hold older
entries. Rerun with --paginate, or read the next page with --start set to
nextStart and --end set to nextEnd in place of --since, which would move the
window (it may repeat entries from that millisecond). With --paginate,
asc pages back from the end of the window and returns every entry.

` + consoleSessionHelp + `

Examples:
  asc cloudkit logs --container iCloud.com.example.app --environment production
  asc cloudkit logs --container iCloud.com.example.app --environment production --status USER_ERROR,SERVER_ERROR --since 24h
  asc cloudkit logs --container iCloud.com.example.app --environment development --operation RecordQuery --database public --paginate --output json`,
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
			if *limit < 1 || *limit > maxLogsPerPage {
				return d.InvalidUsageErrorf("--limit must be between 1 and %d", maxLogsPerPage)
			}
			var filter cloudkitcore.LogsFilter
			if filter.OperationType, err = logFilterValues(d, "operation", *operation, logOperations); err != nil {
				return err
			}
			if filter.OverallStatus, err = logFilterValues(d, "status", *status, logStatuses); err != nil {
				return err
			}
			if filter.Error, err = logFilterValues(d, "error", *errorCode, logErrors); err != nil {
				return err
			}
			if filter.Platform, err = logFilterValues(d, "platform", *platform, logPlatforms); err != nil {
				return err
			}
			if db := strings.ToLower(strings.TrimSpace(*database)); db != "" {
				if !slices.Contains(databaseTypes, db) {
					return d.InvalidUsageErrorf("--database must be one of: %s", strings.Join(databaseTypes, ", "))
				}
				filter.Database = strings.ToUpper(db)
			}
			filter.Zone = strings.TrimSpace(*zone)
			filter.UserIDs = shared.SplitUniqueCSV(*user)
			filter.RequestIDs = shared.SplitUniqueCSV(*requestID)
			from, to, err := timeWindow(d, sinceFlag(fs, *since), *start, *end)
			if err != nil {
				return err
			}
			c, _, err := openConsole(ctx, d, *target.appleID)
			if err != nil {
				return err
			}
			var resolved consoleTarget
			if err := c.run(ctx, func(ctx context.Context) error {
				var err error
				resolved, err = target.resolve(ctx, d, c)
				return err
			}); err != nil {
				return explainConsoleError(err, c.appleID, resolved.teamID, resolved.containerID)
			}
			path := "/v1/logs/database" + strings.TrimPrefix(resolved.path, "/v1/database") + "/environments/" + env + "/logs2"
			// Pages overlap by an entry, so --paginate needs room for a new one.
			pageSize := *limit
			if *paginate {
				pageSize = max(pageSize, 2)
			}
			page := func(window cloudkitcore.LogsWindow) (json.RawMessage, error) {
				var raw json.RawMessage
				err := c.run(ctx, func(ctx context.Context) error {
					var err error
					raw, err = c.client.Query(ctx, path, cloudkitcore.LogsQuery(pageSize), window)
					return err
				})
				return raw, err
			}
			result, err := fetchLogs(page, from, to, filter, pageSize, *paginate)
			if err != nil {
				return explainConsoleError(err, c.appleID, resolved.teamID, resolved.containerID)
			}
			raw, err := json.Marshal(result.body)
			if err != nil {
				return err
			}
			if result.body.Truncated && format != "json" {
				hint := fmt.Sprintf("Use --paginate, or --start %s --end %s for the next page.", result.body.NextStart, result.body.NextEnd)
				if shared.FlagProvided(fs, "since") {
					hint = fmt.Sprintf("Use --paginate, or --start %s --end %s instead of --since for the next page.", result.body.NextStart, result.body.NextEnd)
				}
				if result.body.NextEnd == "" {
					hint = "They share one timestamp; " + sharedTimestampAdvice(pageSize) + "."
				}
				fmt.Fprintf(d.IO.ErrOut, "Showing the newest %d entries; the window may hold more. %s\n", len(result.body.Logs), hint)
			}
			return printRaw(d, raw, format, *output.Pretty, []string{"Time", "Operation", "Status", "Database", "Platform", "Ms", "Request"}, result.rows)
		},
	}
}

// sinceFlag returns --since, or "" when only its default applies and
// --start was given.
func sinceFlag(fs *flag.FlagSet, since string) string {
	set := shared.FlagProvided(fs, "since")
	if !set && strings.TrimSpace(fs.Lookup("start").Value.String()) != "" {
		return ""
	}
	return since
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

type logsBody struct {
	Logs       []json.RawMessage `json:"logs"`
	TotalCount int               `json:"totalCount"`
	Truncated  bool              `json:"truncated"`
	NextStart  string            `json:"nextStart,omitempty"`
	NextEnd    string            `json:"nextEnd,omitempty"`
}

type logsResult struct {
	body logsBody
	rows [][]string
}

// sharedTimestampAdvice says how to reach entries that a page of limit entries
// at one timestamp left out.
func sharedTimestampAdvice(limit int) string {
	if limit < maxLogsPerPage {
		return "rerun with a larger --limit"
	}
	return "narrow the logs with filters such as --operation or --status"
}

// fetchLogs reads logs newest first. Apple's logs2 has no page cursor, so
// --paginate moves the window's end back to the oldest entry of each full
// page and drops entries it already has. Each page gets its own timeout.
func fetchLogs(page func(cloudkitcore.LogsWindow) (json.RawMessage, error), from, to time.Time, filter cloudkitcore.LogsFilter, limit int, paginate bool) (logsResult, error) {
	result := logsResult{body: logsBody{Logs: []json.RawMessage{}}, rows: [][]string{}}
	seen := map[string]bool{}
	to = to.Truncate(time.Millisecond) // the precision of a request's window
	for {
		raw, err := page(cloudkitcore.NewLogsWindow(from, to, filter))
		if err != nil {
			return logsResult{}, err
		}
		var body struct {
			Logs       []json.RawMessage `json:"logs"`
			TotalCount *int              `json:"totalCount"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			return logsResult{}, fmt.Errorf("decode CloudKit logs: %w", err)
		}
		added := 0
		oldest := to
		for _, item := range body.Logs {
			var entry logEntry
			if err := json.Unmarshal(item, &entry); err != nil {
				return logsResult{}, fmt.Errorf("decode CloudKit log entry: %w", err)
			}
			if at, err := time.Parse(time.RFC3339Nano, entry.Time); err == nil && at.Before(oldest) {
				oldest = at
			}
			if seen[string(item)] {
				continue
			}
			seen[string(item)] = true
			added++
			result.body.Logs = append(result.body.Logs, item)
			result.rows = append(result.rows, []string{entry.Time, entry.OperationType, entry.OverallStatus, entry.Database, entry.Platform, entry.ExecutionTimeMs, entry.RequestID})
		}
		// A full page may leave out entries even when it reaches the start, since
		// others can share the start's millisecond.
		full := len(body.Logs) >= limit
		// latestTime is exclusive: keep the oldest millisecond in the next
		// window, since entries sharing it may not all have fit in this page.
		next := oldest.Truncate(time.Millisecond).Add(time.Millisecond)
		if !paginate {
			result.body.TotalCount = len(result.body.Logs)
			if body.TotalCount != nil {
				result.body.TotalCount = *body.TotalCount
			}
			if full {
				result.body.Truncated = true
				if next.Before(to) {
					following := cloudkitcore.NewLogsWindow(from, next, filter)
					result.body.NextStart, result.body.NextEnd = following.EarliestTime, following.LatestTime
				}
			}
			return result, nil
		}
		if !full {
			result.body.TotalCount = len(result.body.Logs)
			return result, nil
		}
		if added == 0 || !next.Before(to) {
			return logsResult{}, fmt.Errorf("more than %d log entries share %s, so --paginate cannot page past them; %s", limit, oldest.UTC().Format(time.RFC3339Nano), sharedTimestampAdvice(limit))
		}
		to = next
	}
}

func adminCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "cloudkit admin",
		Name:        "admin",
		ShortUsage:  "asc cloudkit admin <subcommand> [flags]",
		ShortHelp:   "Read a container's record types, roles, members, settings and subscription types.",
		LongHelp: `Read a container's record types, security roles, team members,
environment settings and subscription types, as CloudKit Console shows them.
These commands only read.

` + consoleSessionHelp + `

Examples:
  asc cloudkit admin record-types --container iCloud.com.example.app --environment production
  asc cloudkit admin roles --container iCloud.com.example.app --environment development
  asc cloudkit admin team-members --container iCloud.com.example.app`,
	},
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
	)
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

var databaseTypes = []string{"public", "private", "shared"}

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
				return d.UsageErr(err)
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
