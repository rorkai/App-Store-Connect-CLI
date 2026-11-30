package analytics

import (
	"context"
	"flag"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newAnalyticsSegmentsCommand returns the analytics segments command group.
func newAnalyticsSegmentsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("segments", flag.ExitOnError)

	return &ffcli.Command{
		Name:       "segments",
		ShortUsage: "asc analytics segments <subcommand> [flags]",
		ShortHelp:  "List and view analytics report segments.",
		LongHelp: `List and view analytics report segments.

Examples:
  asc analytics segments list --instance-id "INSTANCE_ID"
  asc analytics segments view --segment-id "SEGMENT_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newAnalyticsSegmentsListCommand(d),
			newAnalyticsSegmentsGetCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// newAnalyticsSegmentsGetCommand retrieves a specific analytics report segment.
func newAnalyticsSegmentsGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:       d,
		Name:       "view",
		ShortUsage: "asc analytics segments view --segment-id \"SEGMENT_ID\" [flags]",
		ShortHelp:  "View an analytics report segment by ID.",
		LongHelp: `View an analytics report segment by ID.

Examples:
  asc analytics segments view --segment-id "SEGMENT_ID"`,
		IDFlag:             "segment-id",
		IDUsage:            "Analytics report segment ID",
		IDType:             "analyticsReportSegments",
		RequiredDiagnostic: true,
		Flags: func(fs *flag.FlagSet) func() error {
			segmentID := fs.Lookup("segment-id").Value
			return func() error {
				if _, err := asc.ValidateResourcePathSegment(strings.TrimSpace(segmentID.String())); err != nil {
					return d.UsageErrorf("analytics segments view: --segment-id: %v", err)
				}
				return nil
			}
		},
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAnalyticsReportSegment(ctx, id)
		},
	})
}

// newAnalyticsSegmentsListCommand lists the segments of an analytics report instance.
func newAnalyticsSegmentsListCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:       d,
		Name:       "list",
		ShortUsage: "asc analytics segments list --instance-id \"INSTANCE_ID\" [flags]",
		ShortHelp:  "List the segments of an analytics report instance.",
		LongHelp: `List the segments of an analytics report instance, with their download URLs.

Walk the report hierarchy from a request down to downloadable segments:
  asc analytics reports list --request-id "REQUEST_ID"
  asc analytics instances list --report-id "REPORT_ID"
  asc analytics segments list --instance-id "INSTANCE_ID"
  asc analytics download --request-id "REQUEST_ID" --instance-id "INSTANCE_ID" --segment-id "SEGMENT_ID"

Examples:
  asc analytics segments list --instance-id "INSTANCE_ID"
  asc analytics segments list --instance-id "INSTANCE_ID" --paginate`,
		ParentFlag:           "instance-id",
		ParentUsage:          "Analytics report instance ID",
		ParentType:           "analyticsReportInstances",
		RequiredDiagnostic:   true,
		LimitMax:             analyticsMaxLimit,
		PaginateIgnoresLimit: true,
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetAnalyticsReportSegments(ctx, id,
				asc.Limit[asc.AnalyticsReportSegmentsOption](limit),
				asc.NextURL[asc.AnalyticsReportSegmentsOption](next),
			)
		},
	})
}
