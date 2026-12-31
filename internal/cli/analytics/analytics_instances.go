package analytics

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newAnalyticsInstancesCommand returns the analytics instances command group.
func newAnalyticsInstancesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "instances",
		ShortUsage: "asc analytics instances <subcommand> [flags]",
		ShortHelp:  "List and view analytics report instances.",
		LongHelp: `List and view analytics report instances.

Examples:
  asc analytics instances list --report-id "REPORT_ID"
  asc analytics instances view --instance-id "INSTANCE_ID"
  asc analytics instances links --instance-id "INSTANCE_ID"
  asc analytics instances links --instance-id "INSTANCE_ID" --paginate`,
	},
		newAnalyticsInstancesListCommand(d),
		newAnalyticsInstancesGetCommand(d),
		newAnalyticsInstancesRelationshipsCommand(d),
	)
}

// newAnalyticsInstancesGetCommand retrieves a specific analytics report instance.
func newAnalyticsInstancesGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:       d,
		Name:       "view",
		ShortUsage: "asc analytics instances view --instance-id \"INSTANCE_ID\" [flags]",
		ShortHelp:  "View an analytics report instance by ID.",
		LongHelp: `View an analytics report instance by ID.

Examples:
  asc analytics instances view --instance-id "INSTANCE_ID"`,
		IDFlag:  "instance-id",
		IDUsage: "Analytics report instance ID",
		IDType:  "analyticsReportInstances",
		Flags: func(fs *flag.FlagSet) func() error {
			instanceID := fs.Lookup("instance-id").Value
			return func() error {
				if _, err := asc.ValidateResourcePathSegment(strings.TrimSpace(instanceID.String())); err != nil {
					return d.UsageErr(fmt.Errorf("analytics instances view: --instance-id: %w", err))
				}
				return nil
			}
		},
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			instance, err := client.GetAnalyticsReportInstance(ctx, id)
			if apiErr, ok := errors.AsType[*asc.APIError](err); ok && apiErr.HTTPStatusCode() == http.StatusNotFound {
				const hint = "Find current instance IDs with `asc analytics reports links --report-id REPORT_ID --paginate --output json` (use `data[].id`) " +
					"or `asc analytics view --request-id REQUEST_ID --paginate --output json` (use `data[].instances[].id`)."
				return nil, shared.WithRecoveryHints(err, hint, hint)
			}
			return instance, err
		},
	})
}

// newAnalyticsInstancesRelationshipsCommand lists segment links for an instance.
func newAnalyticsInstancesRelationshipsCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:       d,
		Name:       "links",
		ShortUsage: "asc analytics instances links --instance-id \"INSTANCE_ID\" [flags]",
		ShortHelp:  "List analytics report segment relationships.",
		LongHelp: `List analytics report segment relationships.

Examples:
  asc analytics instances links --instance-id "INSTANCE_ID"
  asc analytics instances links --instance-id "INSTANCE_ID" --paginate`,
		ParentFlag:           "instance-id",
		ParentUsage:          "Analytics report instance ID",
		ParentType:           "analyticsReportInstances",
		LimitMax:             analyticsMaxLimit,
		PaginateIgnoresLimit: true,
		Flags: func(fs *flag.FlagSet) func() error {
			instanceID := fs.Lookup("instance-id").Value
			checkCursor := analyticsParentCursorCheck(d, fs, "analytics instances links", "instance-id", "analyticsReportInstances", "report instance", "relationships/segments")
			return func() error {
				if id := strings.TrimSpace(instanceID.String()); id != "" {
					if _, err := asc.ValidateResourcePathSegment(id); err != nil {
						return d.UsageErr(fmt.Errorf("analytics instances links: --instance-id: %w", err))
					}
				}
				return checkCursor()
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetAnalyticsReportInstanceSegmentsRelationships(ctx, id, asc.Limit[asc.LinkagesOption](limit), asc.NextURL[asc.LinkagesOption](next))
		},
	})
}

// newAnalyticsInstancesListCommand lists the instances of an analytics report.
func newAnalyticsInstancesListCommand(d *shared.Deps) *ffcli.Command {
	var granularities, processingDates []string
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:       d,
		Name:       "list",
		ShortUsage: "asc analytics instances list --report-id \"REPORT_ID\" [flags]",
		ShortHelp:  "List the instances of an analytics report.",
		LongHelp: `List the instances of an analytics report.

Walk the report hierarchy from a request down to downloadable segments:
  asc analytics reports list --request-id "REQUEST_ID"
  asc analytics instances list --report-id "REPORT_ID" --granularity DAILY
  asc analytics segments list --instance-id "INSTANCE_ID"
  asc analytics download --request-id "REQUEST_ID" --instance-id "INSTANCE_ID" --all-segments --output-dir "./analytics-report"

Examples:
  asc analytics instances list --report-id "REPORT_ID"
  asc analytics instances list --report-id "REPORT_ID" --granularity "DAILY,WEEKLY"
  asc analytics instances list --report-id "REPORT_ID" --processing-date "2024-01-20,2024-01-21"
  asc analytics instances list --report-id "REPORT_ID" --paginate`,
		ParentFlag:           "report-id",
		ParentUsage:          "Analytics report ID",
		ParentType:           "analyticsReports",
		LimitMax:             analyticsMaxLimit,
		PaginateIgnoresLimit: true,
		NextConflicts:        []string{"granularity", "processing-date"},
		Flags: func(fs *flag.FlagSet) func() error {
			granularity := fs.String("granularity", "", "Filter by granularity (comma-separated: DAILY, WEEKLY, MONTHLY)")
			processingDate := fs.String("processing-date", "", "Filter by processing date (comma-separated YYYY-MM-DD)")
			checkCursor := analyticsParentCursorCheck(d, fs, "analytics instances list", "report-id", "analyticsReports", "report", "instances")
			return func() error {
				if err := checkCursor(); err != nil {
					return err
				}
				granularities = nil
				if strings.TrimSpace(*granularity) != "" {
					normalized, err := normalizeAnalyticsGranularities(*granularity)
					if err != nil {
						return d.UsageErr(fmt.Errorf("analytics instances list: %w", err))
					}
					granularities = normalized
				}
				processingDates = nil
				dates := shared.SplitCSV(*processingDate)
				if strings.TrimSpace(*processingDate) != "" && len(dates) == 0 {
					return d.InvalidUsageError("analytics instances list: --processing-date must be in YYYY-MM-DD format")
				}
				for _, value := range dates {
					normalized, err := normalizeAnalyticsProcessingDateFilter(value)
					if err != nil {
						return d.UsageErr(fmt.Errorf("analytics instances list: %w", err))
					}
					processingDates = append(processingDates, normalized)
				}
				return nil
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetAnalyticsReportInstances(ctx, id,
				asc.WithAnalyticsReportInstancesGranularities(granularities),
				asc.WithAnalyticsReportInstancesProcessingDates(processingDates),
				asc.Limit[asc.AnalyticsReportInstancesOption](limit),
				asc.NextURL[asc.AnalyticsReportInstancesOption](next),
			)
		},
	})
}
