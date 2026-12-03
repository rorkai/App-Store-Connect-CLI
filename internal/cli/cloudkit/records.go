package cloudkit

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

func newWebServicesClient(d *shared.Deps, creds cloudkitcore.ServerKeyCredentials) (*cloudkitcore.Client, error) {
	return cloudkitcore.NewClient(creds, cloudkitcore.WithTransport(d.HTTPTransport()))
}

func recordsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit records", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "records",
		ShortUsage: "asc cloudkit records <subcommand> [flags]",
		ShortHelp:  "Query and upsert CloudKit records.",
		LongHelp: `Query and upsert CloudKit records.

Public-database operations use CloudKit Web Services with Server-to-Server ECDSA
keys so they work cross-platform without interactive tokens. Private and shared
database queries fall back to cktool with a user token on macOS.

Examples:
  asc cloudkit records query --container iCloud.com.example.app --environment development --type Article --output json
  asc cloudkit records upsert --container iCloud.com.example.app --environment development --type Article --file records.json --dry-run
  asc cloudkit records upsert --container iCloud.com.example.app --environment production --type Article --file records.json --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			recordsQueryCommand(d),
			recordsUpsertCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

func recordsQueryCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit records query", flag.ExitOnError)
	container := fs.String("container", "", "iCloud container identifier")
	environment := fs.String("environment", "development", "CloudKit environment: development or production")
	database := fs.String("database", "public", "Database scope: public, private, or shared")
	recordType := fs.String("type", "", "CloudKit record type to query")
	zone := fs.String("zone", "_defaultZone", "Record zone name")
	var filters shared.MultiStringFlag
	fs.Var(&filters, "filter", "Filter expression, e.g. \"status == published\" (repeatable)")
	var sortBy shared.MultiStringFlag
	fs.Var(&sortBy, "sort", "Sort field and direction, e.g. \"createdAt:desc\" (repeatable)")
	fields := fs.String("fields", "", "Comma-separated list of field names to request")
	limit := fs.Int("limit", cloudkitcore.MaxBatchSize, "Maximum records per page (1-200)")
	paginate := fs.Bool("paginate", false, "Fetch all pages automatically")
	teamID := fs.String("team-id", "", "Apple Developer Program team ID (required when querying via cktool)")
	profile := fs.String("cloudkit-profile", "", "CloudKit credential profile name")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "query",
		ShortUsage: "asc cloudkit records query --container ID --type RECORD_TYPE [flags]",
		ShortHelp:  "Query records from a CloudKit database.",
		LongHelp: `Query records from a CloudKit container database.

For --database public, asc uses CloudKit Web Services when a Server-to-Server
key is configured, and falls back to cktool with a user token otherwise.

Examples:
  asc cloudkit records query --container iCloud.com.example.app --environment development --type Article --output json
  asc cloudkit records query --container iCloud.com.example.app --environment production --type Article --filter "published == true" --sort "title:asc" --paginate`,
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
			cleanContainer := strings.TrimSpace(*container)
			cleanType := strings.TrimSpace(*recordType)
			if cleanContainer == "" {
				return d.RequiredFlag("--container")
			}
			if cleanType == "" {
				return d.RequiredFlag("--type")
			}
			env, err := normalizeEnvironment(*environment)
			if err != nil {
				return d.UsageError(err.Error())
			}
			db, err := normalizeDatabase(*database)
			if err != nil {
				return d.UsageError(err.Error())
			}
			if *limit < 1 || *limit > cloudkitcore.MaxBatchSize {
				return d.UsageErrorf("--limit must be between 1 and %d", cloudkitcore.MaxBatchSize)
			}

			desiredKeys := shared.SplitCSV(*fields)
			cleanZone := strings.TrimSpace(*zone)
			cleanTeam := strings.TrimSpace(*teamID)

			var result *cloudkitcore.QueryRecordsResult
			if db == "public" {
				creds, _, credErr := cloudkitcore.GetServerKeyCredentials(*profile)
				if credErr == nil {
					client, clientErr := newWebServicesClient(d, creds)
					if clientErr != nil {
						return clientErr
					}
					reqCtx, cancel := d.Timeout(ctx)
					defer cancel()
					result, err = client.QueryRecords(reqCtx, cloudkitcore.QueryRecordsRequest{
						Container:   cleanContainer,
						Environment: env,
						Database:    db,
						Zone:        cleanZone,
						RecordType:  cleanType,
						Filters:     filters,
						SortBy:      sortBy,
						DesiredKeys: desiredKeys,
						Limit:       *limit,
						Paginate:    *paginate,
					})
					if err != nil {
						return err
					}
					return printQueryResult(d, result, format, *output.Pretty)
				}
				if !errors.Is(credErr, cloudkitcore.ErrMissingCredentials) {
					return credErr
				}
			}

			userToken, _, tokenErr := cloudkitcore.GetUserToken(*profile)
			if tokenErr != nil {
				if errors.Is(tokenErr, cloudkitcore.ErrMissingCredentials) && db == "public" {
					return fmt.Errorf("%w: configure a Server-to-Server key (asc cloudkit auth login --type server-key) or a user token (asc cloudkit auth login --type user)", cloudkitcore.ErrMissingCredentials)
				}
				return tokenErr
			}
			if cleanTeam == "" {
				return d.RequiredFlag("--team-id")
			}

			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			result, err = cloudkitcore.QueryRecordsCKTool(reqCtx, cloudkitcore.CKToolQueryRequest{
				TeamID:      cleanTeam,
				Container:   cleanContainer,
				Environment: env,
				Database:    db,
				Zone:        cleanZone,
				RecordType:  cleanType,
				Filters:     filters,
				SortBy:      sortBy,
				DesiredKeys: desiredKeys,
				Limit:       *limit,
				Paginate:    *paginate,
			}, userToken)
			if err != nil {
				return err
			}
			return printQueryResult(d, result, format, *output.Pretty)
		},
	}
}

func printQueryResult(d *shared.Deps, result *cloudkitcore.QueryRecordsResult, format string, pretty bool) error {
	rows := make([][]string, 0, len(result.Records))
	for _, rec := range result.Records {
		rows = append(rows, []string{
			rec.RecordName,
			rec.RecordType,
			rec.RecordChangeTag,
			fmt.Sprintf("%d", len(rec.Fields)),
		})
	}
	return d.PrintOutputRows(
		result,
		format,
		pretty,
		[]string{"Record Name", "Record Type", "Change Tag", "Fields"},
		rows,
	)
}

func recordsUpsertCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit records upsert", flag.ExitOnError)
	container := fs.String("container", "", "iCloud container identifier")
	environment := fs.String("environment", "", "CloudKit environment: development or production")
	database := fs.String("database", "public", "Database scope (only public is supported)")
	recordType := fs.String("type", "", "Default CloudKit record type when omitted per record in JSON")
	zone := fs.String("zone", "_defaultZone", "Record zone name")
	filePath := fs.String("file", "", "Path to JSON file containing records to upsert")
	dryRun := fs.Bool("dry-run", false, "Look up existing records and print planned create/update operations without modifying CloudKit")
	force := fs.Bool("force", false, "Use forceUpdate instead of change-tag-checked update")
	confirm := fs.Bool("confirm", false, "Confirm writes to production")
	batchSize := fs.Int("batch-size", cloudkitcore.MaxBatchSize, "Operations per CloudKit modify request (1-200)")
	profile := fs.String("cloudkit-profile", "", "CloudKit server-key profile name")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "upsert",
		ShortUsage: "asc cloudkit records upsert --container ID --environment <development|production> --file PATH [flags]",
		ShortHelp:  "Create or update records in the CloudKit public database.",
		LongHelp: `Batch create or update records in the CloudKit public database via CloudKit Web Services.

Looks up existing records first to choose create vs update (with recordChangeTag),
or forceUpdate when --force is set. Writing to --environment production requires
--confirm unless --dry-run is set.

Examples:
  asc cloudkit records upsert --container iCloud.com.example.app --environment development --type Article --file records.json --dry-run
  asc cloudkit records upsert --container iCloud.com.example.app --environment production --type Article --file records.json --confirm`,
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
			cleanContainer := strings.TrimSpace(*container)
			cleanFile := strings.TrimSpace(*filePath)
			if cleanContainer == "" {
				return d.RequiredFlag("--container")
			}
			if strings.TrimSpace(*environment) == "" {
				return d.RequiredFlag("--environment")
			}
			env, err := normalizeEnvironment(*environment)
			if err != nil {
				return d.UsageError(err.Error())
			}
			db, err := normalizeDatabase(*database)
			if err != nil {
				return d.UsageError(err.Error())
			}
			if db != "public" {
				return d.UsageError("--database must be public; Server-to-Server keys only support the public database")
			}
			if cleanFile == "" {
				return d.RequiredFlag("--file")
			}
			if *batchSize < 1 || *batchSize > cloudkitcore.MaxBatchSize {
				return d.UsageErrorf("--batch-size must be between 1 and %d", cloudkitcore.MaxBatchSize)
			}
			if env == "production" {
				if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
					return err
				}
			}

			rawBytes, err := readRootedFile(cleanFile)
			if err != nil {
				return d.InvalidInputErrorf("cloudkit records upsert: %v", err)
			}
			inputRecords, err := cloudkitcore.ParseInputRecords(rawBytes, *recordType)
			if err != nil {
				return d.InvalidInputErrorf("cloudkit records upsert: %v", err)
			}

			creds, _, err := cloudkitcore.GetServerKeyCredentials(*profile)
			if err != nil {
				return err
			}
			client, err := newWebServicesClient(d, creds)
			if err != nil {
				return err
			}

			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			result, err := client.UpsertRecords(reqCtx, cloudkitcore.UpsertRecordsRequest{
				Container:   cleanContainer,
				Environment: env,
				Database:    db,
				Zone:        strings.TrimSpace(*zone),
				Records:     inputRecords,
				DryRun:      *dryRun,
				Force:       *force,
				BatchSize:   *batchSize,
			})
			if err != nil {
				return err
			}

			if printErr := d.PrintOutputWithRenderers(
				result,
				format,
				*output.Pretty,
				func() error { return renderUpsertResult(d, result, false) },
				func() error { return renderUpsertResult(d, result, true) },
			); printErr != nil {
				return printErr
			}

			if result.Failed > 0 && !result.DryRun {
				msg := fmt.Sprintf("cloudkit records upsert: %d of %d record(s) failed", result.Failed, result.Total)
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n", msg)
				return shared.NewReportedError(errors.New(msg))
			}
			return nil
		},
	}
}

func renderUpsertResult(d *shared.Deps, result *cloudkitcore.UpsertRecordsResult, markdown bool) error {
	headers := []string{"Container", "Environment", "Dry Run", "Total", "Created", "Updated", "Failed", "Batches"}
	rows := [][]string{{
		result.Container,
		result.Environment,
		boolString(result.DryRun),
		fmt.Sprintf("%d", result.Total),
		fmt.Sprintf("%d", result.Created),
		fmt.Sprintf("%d", result.Updated),
		fmt.Sprintf("%d", result.Failed),
		fmt.Sprintf("%d", result.Batches),
	}}
	if markdown {
		asc.RenderMarkdownTo(d.IO.Out, headers, rows)
	} else {
		asc.RenderTableTo(d.IO.Out, headers, rows)
	}
	if len(result.Failures) > 0 {
		failHeaders := []string{"Record Name", "Operation", "Code", "Reason"}
		failRows := make([][]string, 0, len(result.Failures))
		for _, f := range result.Failures {
			failRows = append(failRows, []string{f.RecordName, f.OperationType, f.ServerErrorCode, f.Reason})
		}
		d.RenderSection("Failures", failHeaders, failRows, markdown)
	}
	return nil
}
