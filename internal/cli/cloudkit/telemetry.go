package cloudkit

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

func telemetryCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit telemetry", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "telemetry",
		ShortUsage: "asc cloudkit telemetry <subcommand> [flags]",
		ShortHelp:  "Read CloudKit database telemetry and usage.",
		LongHelp: `Read CloudKit database telemetry and usage for a container environment.

` + managementTokenHelp + `

Examples:
  asc cloudkit telemetry database --team-id TEAM123 --container iCloud.com.example.app --environment production
  asc cloudkit telemetry usage --team-id TEAM123 --container iCloud.com.example.app --environment production`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			telemetryReadCommand(d, "database", cloudkitcore.TelemetryDatabase,
				"Read database operation telemetry.",
				"Read operation counts, latency, request size, and errors for a CloudKit\ncontainer environment's database."),
			telemetryReadCommand(d, "usage", cloudkitcore.TelemetryDatabaseUsage,
				"Read database usage against quotas.",
				"Read bandwidth, request rate, record and asset storage, and user usage for\na CloudKit container environment's database, by month and by year."),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

func telemetryReadCommand(d *shared.Deps, name, resource, shortHelp, description string) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit telemetry "+name, flag.ExitOnError)
	teamID := fs.String("team-id", "", "Apple Developer Program team ID")
	containerID := fs.String("container", "", "iCloud container identifier (e.g. iCloud.com.example.app)")
	environment := fs.String("environment", "", "CloudKit environment: development or production")
	var queryValues shared.MultiStringFlag
	fs.Var(&queryValues, "query", "Query parameter as key=value; the key is trimmed and both are URL-encoded (repeatable)")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       name,
		ShortUsage: "asc cloudkit telemetry " + name + " --team-id ID --container ID --environment <development|production> [--query KEY=VALUE]... [flags]",
		ShortHelp:  shortHelp,
		LongHelp: description + `

JSON output is Apple's response body unchanged. Table output lists each metric
series with its point count and last point.

` + managementTokenHelp + `

Examples:
  asc cloudkit telemetry ` + name + ` --team-id TEAM123 --container iCloud.com.example.app --environment production
  asc cloudkit telemetry ` + name + ` --team-id TEAM123 --container iCloud.com.example.app --environment development --output json --pretty`,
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
			cleanContainer := strings.TrimSpace(*containerID)
			if cleanContainer == "" {
				return d.RequiredFlag("--container")
			}
			for _, id := range [][2]string{{"--team-id", cleanTeam}, {"--container", cleanContainer}} {
				if id[1] == "." || id[1] == ".." {
					return d.UsageError(fmt.Sprintf("%s %q is not a valid ID", id[0], id[1]))
				}
			}
			if strings.TrimSpace(*environment) == "" {
				return d.RequiredFlag("--environment")
			}
			env, err := normalizeEnvironment(*environment)
			if err != nil {
				return d.UsageError(err.Error())
			}
			query := url.Values{}
			for _, pair := range queryValues {
				key, value, ok := strings.Cut(pair, "=")
				key = strings.TrimSpace(key)
				if !ok || key == "" {
					return d.UsageError(fmt.Sprintf("--query %q must be key=value", pair))
				}
				query.Add(key, value)
			}
			client, err := cloudkitcore.NewManagementClient(d.HTTPTransport())
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			raw, err := client.DatabaseTelemetry(reqCtx, cleanTeam, cleanContainer, env, resource, query)
			if err != nil {
				return err
			}
			if format == "json" {
				return printRaw(d, raw, format, *output.Pretty, nil, nil)
			}
			rows, err := telemetryRows(raw)
			if err != nil {
				return fmt.Errorf("decode CloudKit telemetry: %w", err)
			}
			return printRaw(d, raw, format, *output.Pretty, []string{"Metric", "Points", "Last Timestamp", "Last Value"}, rows)
		},
	}
}

// telemetryRows lists every series in a telemetry body. A series is an array
// of points; nested objects and arrays of objects without a timestamp name
// their series by path, quoting keys that contain path characters.
func telemetryRows(raw json.RawMessage) ([][]string, error) {
	rows := [][]string{}
	if len(bytes.TrimSpace(raw)) == 0 {
		return rows, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var body any
	if err := decoder.Decode(&body); err != nil {
		return nil, err
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch typed := v.(type) {
		case map[string]any:
			for _, key := range sortedKeys(typed) {
				walk(telemetryPath(path, key), typed[key])
			}
		case []any:
			if len(typed) == 0 {
				rows = append(rows, []string{path, "0", "", ""})
				return
			}
			if slices.ContainsFunc(typed, isTelemetryContainer) {
				for i, element := range typed {
					walk(fmt.Sprintf("%s[%d]", path, i), element)
				}
				return
			}
			last := typed[len(typed)-1]
			timestamp, value := "", telemetryValue(last)
			if point, ok := last.(map[string]any); ok {
				if _, hasTimestamp := point["timestamp"]; hasTimestamp {
					timestamp = telemetryValue(point["timestamp"])
					value = telemetryValue(point["value"])
				}
			}
			rows = append(rows, []string{path, fmt.Sprint(len(typed)), timestamp, value})
		default:
			rows = append(rows, []string{path, "", "", telemetryValue(typed)})
		}
	}
	walk("", body)
	return rows, nil
}

func telemetryPath(parent, key string) string {
	if key == "" || strings.ContainsAny(key, `.[]"`) {
		return parent + "[" + strconv.Quote(key) + "]"
	}
	if parent == "" {
		return key
	}
	return parent + "." + key
}

func isTelemetryContainer(v any) bool {
	object, ok := v.(map[string]any)
	if !ok {
		return false
	}
	_, hasTimestamp := object["timestamp"]
	return !hasTimestamp
}

func telemetryValue(v any) string {
	switch typed := v.(type) {
	case nil:
		return ""
	case string:
		return typed
	case json.Number:
		return typed.String()
	case map[string]any:
		parts := make([]string, 0, len(typed))
		for _, key := range sortedKeys(typed) {
			parts = append(parts, key+"="+telemetryValue(typed[key]))
		}
		return strings.Join(parts, " ")
	default:
		data, _ := json.Marshal(typed)
		return string(data)
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
