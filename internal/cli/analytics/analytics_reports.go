package analytics

import (
	"context"
	"flag"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newAnalyticsReportsCommand returns the analytics reports command group.
func newAnalyticsReportsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "reports",
		ShortUsage: "asc analytics reports <subcommand> [flags]",
		ShortHelp:  "List and view analytics reports.",
		LongHelp: `List and view analytics reports.

Examples:
  asc analytics reports list --request-id "REQUEST_ID"
  asc analytics reports view --report-id "REPORT_ID"
  asc analytics reports links --report-id "REPORT_ID"
  asc analytics reports links --report-id "REPORT_ID" --paginate`,
	},
		newAnalyticsReportsListCommand(d),
		newAnalyticsReportsGetCommand(d),
		newAnalyticsReportsRelationshipsCommand(d),
	)
}

// newAnalyticsReportsGetCommand retrieves a specific analytics report.
func newAnalyticsReportsGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:       d,
		Name:       "view",
		ShortUsage: "asc analytics reports view --report-id \"REPORT_ID\" [flags]",
		ShortHelp:  "View an analytics report by ID.",
		LongHelp: `View an analytics report by ID.

Examples:
  asc analytics reports view --report-id "REPORT_ID"`,
		IDFlag:  "report-id",
		IDUsage: "Analytics report ID",
		IDType:  "analyticsReports",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAnalyticsReport(ctx, id)
		},
	})
}

// newAnalyticsReportsRelationshipsCommand lists instance links for a report.
func newAnalyticsReportsRelationshipsCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:       d,
		Name:       "links",
		ShortUsage: "asc analytics reports links --report-id \"REPORT_ID\" [flags]",
		ShortHelp:  "List analytics report instance relationships.",
		LongHelp: `List analytics report instance relationships.

Examples:
  asc analytics reports links --report-id "REPORT_ID"
  asc analytics reports links --report-id "REPORT_ID" --paginate`,
		ParentFlag:           "report-id",
		ParentUsage:          "Analytics report ID",
		ParentType:           "analyticsReports",
		LimitMax:             analyticsMaxLimit,
		PaginateIgnoresLimit: true,
		Flags: func(fs *flag.FlagSet) func() error {
			return analyticsParentCursorCheck(d, fs, "analytics reports links", "report-id", "analyticsReports", "report", "relationships/instances")
		},
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetAnalyticsReportInstancesRelationships(ctx, id, asc.Limit[asc.LinkagesOption](limit), asc.NextURL[asc.LinkagesOption](next))
		},
	})
}

var analyticsReportCategories = []string{"APP_USAGE", "APP_STORE_ENGAGEMENT", "COMMERCE", "FRAMEWORK_USAGE", "PERFORMANCE"}

// newAnalyticsReportsListCommand lists the reports of an analytics report request.
func newAnalyticsReportsListCommand(d *shared.Deps) *ffcli.Command {
	var categories, names []string
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:       d,
		Name:       "list",
		ShortUsage: "asc analytics reports list --request-id \"REQUEST_ID\" [flags]",
		ShortHelp:  "List the reports of an analytics report request.",
		LongHelp: `List the reports of an analytics report request.

Walk the report hierarchy from a request down to downloadable segments:
  asc analytics requests --app "APP_ID"
  asc analytics reports list --request-id "REQUEST_ID" --category APP_USAGE
  asc analytics instances list --report-id "REPORT_ID" --granularity DAILY
  asc analytics segments list --instance-id "INSTANCE_ID"
  asc analytics download --request-id "REQUEST_ID" --instance-id "INSTANCE_ID" --all-segments --output-dir "./analytics-report"

Examples:
  asc analytics reports list --request-id "REQUEST_ID"
  asc analytics reports list --request-id "REQUEST_ID" --category "APP_USAGE,COMMERCE"
  asc analytics reports list --request-id "REQUEST_ID" --name "App Sessions Standard"
  asc analytics reports list --request-id "REQUEST_ID" --paginate`,
		ParentFlag:           "request-id",
		ParentUsage:          "Analytics report request ID",
		ParentType:           "analyticsReportRequests",
		LimitMax:             analyticsMaxLimit,
		PaginateIgnoresLimit: true,
		NextConflicts:        []string{"category", "name"},
		Flags: func(fs *flag.FlagSet) func() error {
			category := fs.String("category", "", "Filter by category (comma-separated: "+strings.Join(analyticsReportCategories, ", ")+")")
			name := fs.String("name", "", "Filter by report name (comma-separated)")
			checkCursor := analyticsParentCursorCheck(d, fs, "analytics reports list", "request-id", "analyticsReportRequests", "report request", "reports")
			return func() error {
				if err := checkCursor(); err != nil {
					return err
				}
				categories = shared.SplitCSVUpper(*category)
				if strings.TrimSpace(*category) != "" && len(categories) == 0 {
					return d.InvalidUsageErrorf("analytics reports list: --category must be a comma-separated list of: %s", strings.Join(analyticsReportCategories, ", "))
				}
				for _, value := range categories {
					if !slices.Contains(analyticsReportCategories, value) {
						return d.InvalidUsageErrorf("analytics reports list: --category must be a comma-separated list of: %s", strings.Join(analyticsReportCategories, ", "))
					}
				}
				names = shared.SplitCSV(*name)
				if strings.TrimSpace(*name) != "" && len(names) == 0 {
					return d.InvalidUsageError("analytics reports list: --name must not be empty")
				}
				return nil
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetAnalyticsReports(ctx, id,
				asc.WithAnalyticsReportsCategories(categories),
				asc.WithAnalyticsReportsNames(names),
				asc.Limit[asc.AnalyticsReportsOption](limit),
				asc.NextURL[asc.AnalyticsReportsOption](next),
			)
		},
	})
}
