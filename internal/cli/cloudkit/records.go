package cloudkit

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

const (
	keyIDEnvVar          = "ASC_CLOUDKIT_KEY_ID"
	privateKeyPathEnvVar = "ASC_CLOUDKIT_PRIVATE_KEY_PATH"
	maxRecordsFileBytes  = 32 << 20
)

const serverKeyHelp = `Records commands call CloudKit Web Services on the container's public
database with a server-to-server key from CloudKit Console. Pass the key ID and
the path to its ECDSA P-256 private key PEM with --key-id and --private-key, or
set ASC_CLOUDKIT_KEY_ID and ASC_CLOUDKIT_PRIVATE_KEY_PATH.`

type serverKeyFlags struct {
	keyID      *string
	privateKey *string
}

func bindServerKeyFlags(fs *flag.FlagSet) serverKeyFlags {
	return serverKeyFlags{
		keyID:      fs.String("key-id", "", "CloudKit server-to-server key ID (or "+keyIDEnvVar+")"),
		privateKey: fs.String("private-key", "", "Path to the server-to-server private key PEM (or "+privateKeyPathEnvVar+")"),
	}
}

func (f serverKeyFlags) client(d *shared.Deps) (*cloudkitcore.Client, error) {
	keyID := strings.TrimSpace(*f.keyID)
	if keyID == "" {
		keyID = strings.TrimSpace(os.Getenv(keyIDEnvVar))
	}
	keyPath := strings.TrimSpace(*f.privateKey)
	if keyPath == "" {
		keyPath = strings.TrimSpace(os.Getenv(privateKeyPathEnvVar))
	}
	if keyID == "" || keyPath == "" {
		return nil, fmt.Errorf("%w: pass --key-id and --private-key or set %s and %s", cloudkitcore.ErrServerKey, keyIDEnvVar, privateKeyPathEnvVar)
	}
	key, err := cloudkitcore.LoadServerKey(keyPath)
	if err != nil {
		return nil, err
	}
	return cloudkitcore.NewClient(keyID, key, cloudkitcore.WithTransport(d.HTTPTransport()))
}

func recordsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit records", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "records",
		ShortUsage: "asc cloudkit records <subcommand> [flags]",
		ShortHelp:  "Query and upsert CloudKit public database records.",
		LongHelp: `Query and upsert CloudKit public database records.

` + serverKeyHelp + `

Examples:
  asc cloudkit records query --container iCloud.com.example.app --environment development --type Article
  asc cloudkit records upsert --container iCloud.com.example.app --environment production --file records.json --dry-run`,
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
	environment := fs.String("environment", "", "CloudKit environment: development or production")
	recordType := fs.String("type", "", "Record type to query")
	zone := fs.String("zone", "_defaultZone", "Record zone name")
	var filters, sorts shared.MultiStringFlag
	fs.Var(&filters, "filter", `Filter "field <comparator> value", e.g. "status == published" (repeatable)`)
	fs.Var(&sorts, "sort", `Sort "field[:asc|desc]" (repeatable)`)
	fields := fs.String("fields", "", "Comma-separated field names to return (default: all)")
	limit := fs.Int("limit", cloudkitcore.MaxBatchSize, "Records per page (1-200)")
	paginate := fs.Bool("paginate", false, "Fetch every page")
	keyFlags := bindServerKeyFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "query",
		ShortUsage: "asc cloudkit records query --container ID --environment ENV --type TYPE [flags]",
		ShortHelp:  "Query records in a CloudKit public database.",
		LongHelp: `Query records in a container's CloudKit public database.

` + serverKeyHelp + `

Filters use CloudKit comparator names (EQUALS, IN, BEGINS_WITH, ...) or
==, !=, <, <=, >, >=. Values are quoted strings, JSON lists, numbers, or bare
strings. CloudKit has no Boolean field type, so true and false are sent as the
INT64 values 1 and 0. The JSON output is CloudKit's records/query response
with the records of every fetched page.

Examples:
  asc cloudkit records query --container iCloud.com.example.app --environment development --type Article
  asc cloudkit records query --container iCloud.com.example.app --environment production --type Article --filter "published == true" --sort "title:asc" --paginate
  asc cloudkit records query --container iCloud.com.example.app --environment production --type Article --filter 'region IN ["US","CA"]' --fields title,region`,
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
			target, err := recordsTarget(d, *container, *environment, *zone)
			if err != nil {
				return err
			}
			cleanType := strings.TrimSpace(*recordType)
			if cleanType == "" {
				return d.RequiredFlag("--type")
			}
			if *limit < 1 || *limit > cloudkitcore.MaxBatchSize {
				return d.UsageErrorf("--limit must be between 1 and %d", cloudkitcore.MaxBatchSize)
			}
			req := cloudkitcore.QueryRequest{
				Target:      target,
				RecordType:  cleanType,
				DesiredKeys: shared.SplitCSV(*fields),
				Limit:       *limit,
				Paginate:    *paginate,
			}
			for _, raw := range filters {
				filter, err := cloudkitcore.ParseFilter(raw)
				if err != nil {
					return d.UsageError("--filter: " + err.Error())
				}
				req.Filters = append(req.Filters, filter)
			}
			for _, raw := range sorts {
				sort, err := cloudkitcore.ParseSort(raw)
				if err != nil {
					return d.UsageError("--sort: " + err.Error())
				}
				req.Sorts = append(req.Sorts, sort)
			}

			client, err := keyFlags.client(d)
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			result, err := client.QueryRecords(reqCtx, req)
			if err != nil {
				return err
			}

			rows := make([][]string, 0, len(result.Records))
			for _, raw := range result.Records {
				rec, err := cloudkitcore.SummarizeRecord(raw)
				if err != nil {
					return err
				}
				rows = append(rows, []string{rec.RecordName, rec.RecordType, rec.RecordChangeTag, rec.ServerErrorCode})
			}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Record Name", "Record Type", "Change Tag", "Error"}, rows)
		},
	}
}

func recordsUpsertCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit records upsert", flag.ExitOnError)
	container := fs.String("container", "", "iCloud container identifier")
	environment := fs.String("environment", "", "CloudKit environment: development or production")
	recordType := fs.String("type", "", "Record type for records that do not set recordType")
	zone := fs.String("zone", "_defaultZone", "Record zone name")
	filePath := fs.String("file", "", "JSON file with a records array")
	force := fs.Bool("force", false, "Update existing records with forceUpdate instead of checking their change tag")
	batchSize := fs.Int("batch-size", cloudkitcore.MaxBatchSize, "Operations per records/modify request (1-200)")
	dryRun := fs.Bool("dry-run", false, "Look up records and print the planned operations without writing")
	confirm := fs.Bool("confirm", false, "Confirm writing to the production environment")
	keyFlags := bindServerKeyFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "upsert",
		ShortUsage: "asc cloudkit records upsert --container ID --environment ENV --file PATH [flags]",
		ShortHelp:  "Create or update records in a CloudKit public database.",
		LongHelp: `Create or update records in a container's CloudKit public database.

` + serverKeyHelp + `

The file holds a JSON array of records, or an object with a "records" array.
Each record has a recordName, a recordType (or pass --type), and fields. A
field is a CloudKit field value dictionary such as {"value": 42} or a bare
value, which is wrapped as {"value": ...}.

asc looks the records up first. Existing records are updated with their
current recordChangeTag, or the one set in the file; --force uses forceUpdate
instead. Absent records are created. Writing to production requires --confirm
unless --dry-run is set. When a batch request fails, the receipt still lists
the batches that completed before it and the command exits non-zero.

Examples:
  asc cloudkit records upsert --container iCloud.com.example.app --environment development --type Article --file records.json
  asc cloudkit records upsert --container iCloud.com.example.app --environment production --type Article --file records.json --dry-run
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
			target, err := recordsTarget(d, *container, *environment, *zone)
			if err != nil {
				return err
			}
			cleanFile := strings.TrimSpace(*filePath)
			if cleanFile == "" {
				return d.RequiredFlag("--file")
			}
			if *batchSize < 1 || *batchSize > cloudkitcore.MaxBatchSize {
				return d.UsageErrorf("--batch-size must be between 1 and %d", cloudkitcore.MaxBatchSize)
			}
			if target.Environment == "production" {
				if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
					return err
				}
			}

			data, err := readRootedFileLimited(cleanFile, maxRecordsFileBytes)
			if err != nil {
				return d.InvalidInputErrorf("cloudkit records upsert: %v", err)
			}
			records, err := cloudkitcore.ParseInputRecords(data, *recordType)
			if err != nil {
				return d.InvalidInputErrorf("cloudkit records upsert: %v", err)
			}
			client, err := keyFlags.client(d)
			if err != nil {
				return err
			}

			result, upsertErr := client.UpsertRecords(ctx, cloudkitcore.UpsertRequest{
				Target:    target,
				Records:   records,
				Force:     *force,
				DryRun:    *dryRun,
				BatchSize: *batchSize,
			})
			if result == nil {
				return upsertErr
			}
			if err := d.PrintOutputWithRenderers(result, format, *output.Pretty,
				func() error { return renderUpsertResult(d, result, false) },
				func() error { return renderUpsertResult(d, result, true) },
			); err != nil {
				return errors.Join(upsertErr, err)
			}
			if upsertErr != nil {
				return upsertErr
			}
			if result.Failed > 0 {
				msg := fmt.Sprintf("cloudkit records upsert: %d of %d record(s) failed", result.Failed, result.Total)
				fmt.Fprintf(d.IO.ErrOut, "Error: %s\n", msg)
				return shared.NewReportedError(errors.New(msg))
			}
			return nil
		},
	}
}

func recordsTarget(d *shared.Deps, container, environment, zone string) (cloudkitcore.Target, error) {
	cleanContainer := strings.TrimSpace(container)
	if cleanContainer == "" {
		return cloudkitcore.Target{}, d.RequiredFlag("--container")
	}
	if cleanContainer == "." || cleanContainer == ".." {
		return cloudkitcore.Target{}, d.UsageError(`--container must not be "." or ".."`)
	}
	if strings.TrimSpace(environment) == "" {
		return cloudkitcore.Target{}, d.RequiredFlag("--environment")
	}
	env, err := normalizeEnvironment(environment)
	if err != nil {
		return cloudkitcore.Target{}, d.UsageError(err.Error())
	}
	cleanZone := strings.TrimSpace(zone)
	if cleanZone == "" {
		return cloudkitcore.Target{}, d.UsageError("--zone must not be empty")
	}
	return cloudkitcore.Target{Container: cleanContainer, Environment: env, Zone: cleanZone}, nil
}

func renderUpsertResult(d *shared.Deps, result *cloudkitcore.UpsertResult, markdown bool) error {
	headers := []string{"Container", "Environment", "Dry Run", "Total", "Created", "Updated", "Failed", "Not Confirmed", "Not Sent", "Batches Completed"}
	rows := [][]string{{
		result.Container,
		result.Environment,
		boolString(result.DryRun),
		strconv.Itoa(result.Total),
		strconv.Itoa(result.Created),
		strconv.Itoa(result.Updated),
		strconv.Itoa(result.Failed),
		strconv.Itoa(result.NotConfirmed),
		strconv.Itoa(result.NotSent),
		fmt.Sprintf("%d/%d", result.BatchesCompleted, result.Batches),
	}}
	if markdown {
		asc.RenderMarkdownTo(d.IO.Out, headers, rows)
	} else {
		asc.RenderTableTo(d.IO.Out, headers, rows)
	}
	if result.DryRun {
		opRows := make([][]string, 0, len(result.Operations))
		for _, op := range result.Operations {
			opRows = append(opRows, []string{op.RecordName, op.RecordType, op.OperationType, op.RecordChangeTag})
		}
		d.RenderSection("Planned Operations", []string{"Record Name", "Record Type", "Operation", "Change Tag"}, opRows, markdown)
	}
	if len(result.Failures) > 0 {
		failRows := make([][]string, 0, len(result.Failures))
		for _, f := range result.Failures {
			failRows = append(failRows, []string{f.RecordName, f.OperationType, f.ServerErrorCode, f.Reason})
		}
		d.RenderSection("Failures", []string{"Record Name", "Operation", "Code", "Reason"}, failRows, markdown)
	}
	return nil
}
