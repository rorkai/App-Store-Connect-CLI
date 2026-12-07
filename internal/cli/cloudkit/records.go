package cloudkit

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const (
	keyIDEnvVar          = "ASC_CLOUDKIT_KEY_ID"
	privateKeyPathEnvVar = "ASC_CLOUDKIT_PRIVATE_KEY_PATH"
	maxRecordsFileBytes  = 32 << 20
)

const recordsCredentialsHelp = `Credentials: on the public database (the default), a server-to-server key
from --key-id and --private-key, or ASC_CLOUDKIT_KEY_ID and
ASC_CLOUDKIT_PRIVATE_KEY_PATH, calls CloudKit Web Services. Otherwise, and
always for the private and shared databases, asc uses the CloudKit user token
from CLOUDKIT_USER_TOKEN or asc cloudkit auth login --type user --token-stdin.
--auth server or --auth user picks one when both are configured. Receipts
name the backend: webServices or userToken.`

const serverKeyHint = "Check the server-to-server key: --key-id (or " + keyIDEnvVar + ") must name the key in CloudKit Console > Settings > Tokens & Keys whose private key --private-key (or " + privateKeyPathEnvVar + ") points to, created for this container and environment."

// indexErrorPattern matches Apple's error for a field without the index a
// query needs, such as "Field 'body' is not marked queryable".
var indexErrorPattern = &lazyregexp.Regexp{Expr: `(?i)(?:field '([^']*)' )?is not marked (queryable|sortable)`}

const recordsNotFoundHint = "Check the container with `asc cloudkit containers list` and the zone with `asc cloudkit zones list --container ID --environment ENV --database DB`."

// Apple answers 500, not 401 or 404, for a container Web Services does not
// know and for a user token it cannot read.
const (
	webServicesServerErrorHint = "CloudKit Web Services also answers 500 for a container it does not know: check the container with `asc cloudkit containers list`, then retry."
	userTokenServerErrorHint   = "CloudKit also answers 500 for a user token that is invalid: check it with `asc cloudkit auth status --container ID`, then retry."
)

func recordsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit records", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "records",
		ShortUsage: "asc cloudkit records <subcommand> [flags]",
		ShortHelp:  "Query, view, upsert and delete CloudKit records.",
		LongHelp: `Query, view, upsert and delete CloudKit records.

` + recordsCredentialsHelp + `

Examples:
  asc cloudkit records query --container iCloud.com.example.app --environment development --type Article
  asc cloudkit records upsert --container iCloud.com.example.app --environment production --file records.json --dry-run`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			recordsQueryCommand(d),
			recordsViewCommand(d),
			recordsUpsertCommand(d),
			recordsDeleteCommand(d),
			recordsChangesCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// scopeFlags are the --container, --environment, --database and --zone flags
// of record and zone commands. databases lists the databases the command
// accepts; the first is the default.
type scopeFlags struct {
	fs          *flag.FlagSet
	container   *string
	environment *string
	database    *string
	zone        *string
	zoneOwner   *string
	databases   []string
}

func bindScopeFlags(fs *flag.FlagSet, databases ...string) scopeFlags {
	help := "CloudKit database: " + databases[0]
	if len(databases) > 1 {
		help = "CloudKit database: " + strings.Join(databases[:len(databases)-1], ", ") + " or " + databases[len(databases)-1]
	}
	return scopeFlags{
		fs:          fs,
		container:   fs.String("container", "", "iCloud container identifier"),
		environment: fs.String("environment", "", "CloudKit environment: development or production"),
		database:    fs.String("database", databases[0], help),
		databases:   databases,
	}
}

// withZone adds --zone, defaulting to defaultZone; an empty defaultZone makes
// it required.
func (f scopeFlags) withZone(defaultZone, usage string) scopeFlags {
	f.zone = f.fs.String("zone", defaultZone, usage)
	return f.withZoneOwner()
}

// withZoneOwner adds --zone-owner, which the shared database requires.
func (f scopeFlags) withZoneOwner() scopeFlags {
	f.zoneOwner = f.fs.String("zone-owner", "", "User record name of the zone's owner, as ownerRecordName in `asc cloudkit zones list --database shared` (required with --database shared)")
	return f
}

// scope validates the flags and returns the scope they name.
func (f scopeFlags) scope(d *shared.Deps) (cloudkitcore.Scope, error) {
	if strings.TrimSpace(*f.container) == "" {
		return cloudkitcore.Scope{}, d.RequiredFlag("--container")
	}
	if _, err := cloudkitcore.PathSegment("container", *f.container); err != nil {
		return cloudkitcore.Scope{}, d.UsageError(err.Error())
	}
	if strings.TrimSpace(*f.environment) == "" {
		return cloudkitcore.Scope{}, d.RequiredFlag("--environment")
	}
	if _, err := cloudkitcore.ParseEnvironment(*f.environment); err != nil {
		return cloudkitcore.Scope{}, d.UsageError(err.Error())
	}
	database, err := cloudkitcore.ParseDatabase(*f.database)
	if err != nil || !slices.Contains(f.databases, database) {
		return cloudkitcore.Scope{}, d.UsageErrorf("--database must be %s for this command", strings.Join(f.databases, " or "))
	}
	scope := cloudkitcore.Scope{
		Container:   strings.TrimSpace(*f.container),
		Environment: strings.ToLower(strings.TrimSpace(*f.environment)),
		Database:    database,
	}
	if f.zone != nil {
		if strings.TrimSpace(*f.zone) == "" {
			return cloudkitcore.Scope{}, d.RequiredFlag("--zone")
		}
		if _, err := cloudkitcore.PathSegment("zone", *f.zone); err != nil {
			return cloudkitcore.Scope{}, d.UsageError(err.Error())
		}
		scope.Zone = strings.TrimSpace(*f.zone)
	}
	if f.zoneOwner != nil {
		owner := strings.TrimSpace(*f.zoneOwner)
		switch {
		case database == cloudkitcore.DatabaseShared && owner == "":
			return cloudkitcore.Scope{}, d.UsageError("--database shared needs --zone-owner: the zone owner's user record name, as ownerRecordName in `asc cloudkit zones list --database shared`")
		case database != cloudkitcore.DatabaseShared && owner != "":
			return cloudkitcore.Scope{}, d.UsageError("--zone-owner applies only with --database shared")
		}
		if owner != "" {
			if _, err := cloudkitcore.PathSegment("zone-owner", owner); err != nil {
				return cloudkitcore.Scope{}, d.UsageError(err.Error())
			}
		}
		scope.ZoneOwner = owner
	}
	return scope, nil
}

func allDatabases() []string {
	return []string{cloudkitcore.DatabasePublic, cloudkitcore.DatabasePrivate, cloudkitcore.DatabaseShared}
}

type serverKeyFlags struct {
	keyID      *string
	privateKey *string
	auth       *string
}

func bindServerKeyFlags(fs *flag.FlagSet) serverKeyFlags {
	return serverKeyFlags{
		keyID:      fs.String("key-id", "", "CloudKit server-to-server key ID for the public database (or "+keyIDEnvVar+")"),
		privateKey: fs.String("private-key", "", "Path to the server-to-server private key PEM (or "+privateKeyPathEnvVar+")"),
		auth:       fs.String("auth", "", "Credential to use: server (server-to-server key, public database only) or user (CloudKit user token); default: server when a key is configured for the public database, else user"),
	}
}

// backend returns the client for scope: CloudKit Web Services when the
// database is public and a server-to-server key is given, the user-token
// database API otherwise.
func (f serverKeyFlags) backend(d *shared.Deps, scope cloudkitcore.Scope) (cloudkitcore.RecordsBackend, error) {
	flagKeyID, flagKeyPath := strings.TrimSpace(*f.keyID), strings.TrimSpace(*f.privateKey)
	auth := strings.ToLower(strings.TrimSpace(*f.auth))
	switch {
	case auth != "" && auth != "server" && auth != "user":
		return nil, d.UsageErrorf("--auth must be server or user, got %q", *f.auth)
	case auth == "server" && scope.Database != cloudkitcore.DatabasePublic:
		return nil, d.UsageError("--auth server reaches only the public database; the private and shared databases need --auth user")
	case auth == "user" && (flagKeyID != "" || flagKeyPath != ""):
		return nil, d.UsageError("--key-id and --private-key do not apply with --auth user")
	case (flagKeyID != "" || flagKeyPath != "") && scope.Database != cloudkitcore.DatabasePublic:
		return nil, d.UsageError("--key-id and --private-key reach only the public database; the private and shared databases need a CloudKit user token")
	}
	keyID, keyPath := flagKeyID, flagKeyPath
	if keyID == "" {
		keyID = strings.TrimSpace(os.Getenv(keyIDEnvVar))
	}
	if keyPath == "" {
		keyPath = strings.TrimSpace(os.Getenv(privateKeyPathEnvVar))
	}
	if scope.Database == cloudkitcore.DatabasePublic && auth != "user" {
		switch {
		case keyID != "" && keyPath != "":
			key, err := cloudkitcore.LoadServerKey(keyPath)
			if err != nil {
				return nil, d.InvalidInputErrorf("%v. Pass the server-to-server private key PEM from CloudKit Console with --private-key or %s.", err, privateKeyPathEnvVar)
			}
			return cloudkitcore.NewWebServicesClient(keyID, key, cloudkitcore.WithTransport(d.HTTPTransport())), nil
		case flagKeyID != "":
			return nil, d.UsageErrorf("--key-id needs --private-key or %s", privateKeyPathEnvVar)
		case flagKeyPath != "":
			return nil, d.UsageErrorf("--private-key needs --key-id or %s", keyIDEnvVar)
		case auth == "server":
			return nil, d.UsageErrorf("--auth server needs --key-id and --private-key, or %s and %s", keyIDEnvVar, privateKeyPathEnvVar)
		}
	}
	resolved, err := cloudkitcore.ResolveToken(cloudkitcore.UserToken)
	if err != nil {
		hint := cloudkitcore.UserToken.LoginHint()
		if scope.Database == cloudkitcore.DatabasePublic {
			hint = fmt.Sprintf("Pass --key-id and --private-key (or set %s and %s) with a server-to-server key, or set %s, or save a user token with `asc cloudkit auth login --type user --token-stdin`.", keyIDEnvVar, privateKeyPathEnvVar, cloudkitcore.UserToken.EnvVar())
		}
		return nil, shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint}, hint)
	}
	return cloudkitcore.NewDatabaseClient(resolved.Token, d.HTTPTransport(), d.After), nil
}

// userTokenClient returns the user-token client of zone and change commands.
func userTokenClient(d *shared.Deps) (*cloudkitcore.DatabaseClient, error) {
	resolved, err := cloudkitcore.ResolveToken(cloudkitcore.UserToken)
	if err != nil {
		hint := cloudkitcore.UserToken.LoginHint()
		return nil, shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint}, hint)
	}
	return cloudkitcore.NewDatabaseClient(resolved.Token, d.HTTPTransport(), d.After), nil
}

// explainRecordsError adds the next step to an error from a records or zones
// request.
func explainRecordsError(err error, backend string) error {
	if err == nil {
		return nil
	}
	hint := ""
	switch {
	case errors.Is(err, readonly.ErrRefused):
		return err
	case errors.Is(err, cloudkitcore.ErrAuth):
		hint = cloudkitcore.UserToken.LoginHint() + " A user token works only for the team and container it was created for."
		if backend == asc.CloudKitBackendWebServices {
			hint = serverKeyHint
			if _, tokenErr := cloudkitcore.ResolveToken(cloudkitcore.UserToken); tokenErr == nil {
				hint += " Or pass --auth user to use your CloudKit user token."
			}
		}
	case errors.Is(err, asc.ErrNotFound):
		hint = recordsNotFoundHint
		if strings.Contains(err.Error(), "could not find record_type") || strings.Contains(err.Error(), "Did not find record type") {
			hint = "The record type is not in this environment's schema: create it in development (asc cloudkit schema import), then deploy it to production (asc cloudkit schema deploy --container ID --dry-run, then --confirm)."
		}
		err = shared.WithDiagnostic(err, shared.DiagnosticResourceNotFound, "")
	case indexErrorPattern.MatchString(err.Error()):
		match := indexErrorPattern.FindStringSubmatch(err.Error())
		field, index := match[1], strings.ToUpper(match[2])
		if field == "" {
			field = "the field named above"
		}
		hint = fmt.Sprintf("Mark %s %s in the record type's development schema (asc cloudkit schema export, edit, asc cloudkit schema import), then deploy it to production with asc cloudkit schema deploy.", field, index)
		if field == "recordName" || field == "___recordID" {
			hint = fmt.Sprintf("Mark recordName (___recordID) %s in the record type's development schema: CloudKit needs it to query a record type without a filter on another queryable field.", index)
		}
	case httpStatus(err) == http.StatusInternalServerError:
		hint = userTokenServerErrorHint
		if backend == asc.CloudKitBackendWebServices {
			hint = webServicesServerErrorHint
		}
	default:
		return err
	}
	return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint}, hint)
}

func httpStatus(err error) int {
	var status interface{ HTTPStatusCode() int }
	if errors.As(err, &status) {
		return status.HTTPStatusCode()
	}
	return 0
}

func recordsChangesCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit records changes", flag.ExitOnError)
	scopeFlags := bindScopeFlags(fs, cloudkitcore.DatabasePrivate, cloudkitcore.DatabaseShared).withZone("", "Custom record zone name (required)")
	syncToken := fs.String("sync-token", "", "Change token from an earlier run; omit to start at the zone's first change")
	limit := fs.Int("limit", 0, "Changes per page (1-200; Apple's default when unset)")
	paginate := fs.Bool("paginate", false, "Fetch every page of changes")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "changes",
		ShortUsage: "asc cloudkit records changes --container ID --environment ENV [--database private|shared] --zone ZONE [--sync-token TOKEN] [flags]",
		ShortHelp:  "List record changes in a custom zone since a sync token.",
		LongHelp: `List the records created, changed or deleted in a custom zone of the private
or shared database since a sync token, with the CloudKit user token from
CLOUDKIT_USER_TOKEN or asc cloudkit auth login --type user --token-stdin.
Apple keeps no change history for _defaultZone.

JSON output is Apple's response: recordResults (type existing or deleted),
moreComing, and changeToken. Pass changeToken to --sync-token next time to
see only newer changes. With --paginate, asc follows changeToken until
moreComing is false and returns every result with the last token.

Examples:
  asc cloudkit records changes --container iCloud.com.example.app --environment development --zone Notes
  asc cloudkit records changes --container iCloud.com.example.app --environment development --zone Notes --sync-token TOKEN --paginate --output json`,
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
			scope, err := scopeFlags.scope(d)
			if err != nil {
				return err
			}
			if scope.Zone == cloudkitcore.DefaultZone {
				return d.UsageError("--zone must name a custom zone: Apple keeps no change history for _defaultZone")
			}
			if wasFlagSet(fs, "limit") && (*limit < 1 || *limit > cloudkitcore.MaxBatchSize) {
				return d.UsageErrorf("--limit must be between 1 and %d", cloudkitcore.MaxBatchSize)
			}
			client, err := userTokenClient(d)
			if err != nil {
				return err
			}
			raw, err := client.RecordChanges(ctx, scope, strings.TrimSpace(*syncToken), *limit, *paginate)
			if err != nil {
				return explainRecordsError(err, client.Name())
			}
			var page struct {
				RecordResults []struct {
					Type       string          `json:"type"`
					RecordName string          `json:"recordName"`
					Record     json.RawMessage `json:"record"`
				} `json:"recordResults"`
				MoreComing  bool   `json:"moreComing"`
				ChangeToken string `json:"changeToken"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				return fmt.Errorf("decode CloudKit response: %w", err)
			}
			rows := make([][]string, 0, len(page.RecordResults))
			for _, r := range page.RecordResults {
				recordType := ""
				if r.Record != nil {
					if rec, err := cloudkitcore.SummarizeRecord(r.Record); err == nil {
						recordType = rec.RecordType
					}
				}
				rows = append(rows, []string{r.RecordName, r.Type, recordType})
			}
			if err := printRaw(d, raw, format, *output.Pretty, []string{"Record Name", "Change", "Record Type"}, rows); err != nil {
				return err
			}
			if format != "json" {
				fmt.Fprintf(d.IO.ErrOut, "Sync token: %s\n", shared.SanitizeTerminal(page.ChangeToken))
				if page.MoreComing {
					fmt.Fprintln(d.IO.ErrOut, "More changes are available; use --paginate or pass the sync token again.")
				}
			}
			return nil
		},
	}
}

func noteBackend(d *shared.Deps, backend cloudkitcore.RecordsBackend) {
	fmt.Fprintf(d.IO.ErrOut, "CloudKit backend: %s\n", backend.Name())
}

// parseQueryFlags builds a query from --type, --filter and --sort.
func parseQueryFlags(d *shared.Deps, recordType string, filters, sorts []string) (cloudkitcore.QueryRequest, error) {
	req := cloudkitcore.QueryRequest{RecordType: strings.TrimSpace(recordType)}
	for _, raw := range filters {
		filter, err := cloudkitcore.ParseFilter(raw)
		if err != nil {
			return req, d.UsageError("--filter: " + err.Error())
		}
		req.Filters = append(req.Filters, filter)
	}
	for _, raw := range sorts {
		sort, err := cloudkitcore.ParseSort(raw)
		if err != nil {
			return req, d.UsageError("--sort: " + err.Error())
		}
		req.Sorts = append(req.Sorts, sort)
	}
	return req, nil
}

func recordsQueryCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit records query", flag.ExitOnError)
	scopeFlags := bindScopeFlags(fs, allDatabases()...).withZone(cloudkitcore.DefaultZone, "Record zone name")
	recordType := fs.String("type", "", "Record type to query")
	var filters, sorts shared.MultiStringFlag
	fs.Var(&filters, "filter", `Filter "field <comparator> value", e.g. "status == published" (repeatable)`)
	fs.Var(&sorts, "sort", `Sort "field[:asc|desc]" (repeatable)`)
	fields := fs.String("fields", "", "Comma-separated field names to return (default: all)")
	limit := fs.Int("limit", cloudkitcore.MaxBatchSize, "Records per page (1-200)")
	paginate := fs.Bool("paginate", false, "Fetch every page")
	continuation := fs.String("continuation-token", "", "Resume at the continuation marker or token an earlier query printed")
	downloads := bindDownloadFlags(fs)
	keyFlags := bindServerKeyFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "query",
		ShortUsage: "asc cloudkit records query --container ID --environment ENV [--database DB] [--zone ZONE] --type TYPE [flags]",
		ShortHelp:  "Query records in a CloudKit database.",
		LongHelp: `Query records in a CloudKit database.

` + recordsCredentialsHelp + `

Filters use CloudKit comparator names (EQUALS, IN, BEGINS_WITH, ...) or
==, !=, <, <=, >, >=. Values are quoted strings, JSON lists, numbers, or bare
strings. CloudKit has no Boolean field type, so true and false are sent as the
INT64 values 1 and 0. A field needs QUERYABLE (SORTABLE for --sort) in the
schema.

JSON output is Apple's query response with the records of every fetched page
and their typed field values, so it can be edited and passed to records
upsert --file. The next page's marker is continuationMarker on Web Services
and continuationToken with a user token; pass it to --continuation-token to
fetch the next page with the same query flags, or use --paginate to follow it
to the end.
Pipe to jq -c '.records[]' for one record per line.

--download-assets DIR saves each asset field of the returned records to
DIR/<recordName>/<field><ext> and lists the saved files on stderr. Without
--overwrite, an existing file is left as it is and fails the command after
the other assets are saved. Asset URLs are fetched without CloudKit
credentials.

Examples:
  asc cloudkit records query --container iCloud.com.example.app --environment development --type Article
  asc cloudkit records query --container iCloud.com.example.app --environment production --type Article --filter "published == true" --sort "title:asc" --paginate
  asc cloudkit records query --container iCloud.com.example.app --environment development --database private --zone Notes --type Note --filter 'tags LIST_CONTAINS "work"' --fields title,tags`,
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
			scope, err := scopeFlags.scope(d)
			if err != nil {
				return err
			}
			if strings.TrimSpace(*recordType) == "" {
				return d.RequiredFlag("--type")
			}
			if *limit < 1 || *limit > cloudkitcore.MaxBatchSize {
				return d.UsageErrorf("--limit must be between 1 and %d", cloudkitcore.MaxBatchSize)
			}
			req, err := parseQueryFlags(d, *recordType, filters, sorts)
			if err != nil {
				return err
			}
			req.Fields, req.Limit, req.Paginate, req.Continuation = shared.SplitCSV(*fields), *limit, *paginate, strings.TrimSpace(*continuation)
			if err := downloads.check(d); err != nil {
				return err
			}
			backend, err := keyFlags.backend(d, scope)
			if err != nil {
				return err
			}
			noteBackend(d, backend)
			result, err := backend.QueryRecords(ctx, scope, req)
			if err != nil {
				return explainRecordsError(err, backend.Name())
			}
			headers, rows, err := recordTable(result.Records, req.Fields, nil)
			if err != nil {
				return err
			}
			if err := d.PrintOutputRows(result, format, *output.Pretty, headers, rows); err != nil {
				return err
			}
			if result.Continuation != "" && format != "json" {
				fmt.Fprintf(d.IO.ErrOut, "More records are available; pass --continuation-token %s for the next page, or use --paginate.\n", shared.SanitizeTerminal(result.Continuation))
			}
			return downloads.save(ctx, d, result.Records)
		},
	}
}

func recordsViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit records view", flag.ExitOnError)
	scopeFlags := bindScopeFlags(fs, allDatabases()...).withZone(cloudkitcore.DefaultZone, "Record zone name")
	var names shared.MultiStringFlag
	fs.Var(&names, "name", "Record name (repeatable, up to 200)")
	downloads := bindDownloadFlags(fs)
	keyFlags := bindServerKeyFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc cloudkit records view --container ID --environment ENV [--database DB] [--zone ZONE] --name RECORD [--name RECORD ...] [flags]",
		ShortHelp:  "Look up CloudKit records by name.",
		LongHelp: `Look up CloudKit records by name in one request.

` + recordsCredentialsHelp + `

JSON output is Apple's lookup response unchanged, with one entry per name:
the record, or an entry with NOT_FOUND (serverErrorCode on Web Services,
type "error" with errorCode with a user token). Names that do not exist are
listed on stderr; the command fails with the not-found exit code only when
none of them exist. Any other per-record error, such as a permission error,
fails the command.

--download-assets DIR saves each asset field to DIR/<recordName>/<field><ext>
and lists the saved files on stderr. Without --overwrite, an existing file is
left as it is and fails the command after the other assets are saved. Asset
URLs are fetched without CloudKit credentials.

Examples:
  asc cloudkit records view --container iCloud.com.example.app --environment development --name article-1
  asc cloudkit records view --container iCloud.com.example.app --environment development --database private --name note-1 --name note-2 --output json
  asc cloudkit records view --container iCloud.com.example.app --environment development --name article-1 --download-assets ./assets`,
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
			scope, err := scopeFlags.scope(d)
			if err != nil {
				return err
			}
			recordNames, err := recordNameFlags(d, names)
			if err != nil {
				return err
			}
			if len(recordNames) == 0 {
				return d.RequiredFlag("--name")
			}
			if err := downloads.check(d); err != nil {
				return err
			}
			backend, err := keyFlags.backend(d, scope)
			if err != nil {
				return err
			}
			noteBackend(d, backend)
			raw, missing, err := backend.LookupRecords(ctx, scope, recordNames)
			if err != nil {
				return explainRecordsError(err, backend.Name())
			}
			var records []json.RawMessage
			var lookup struct {
				Records       []json.RawMessage `json:"records"`
				RecordResults []struct {
					Record json.RawMessage `json:"record"`
				} `json:"recordResults"`
			}
			if err := json.Unmarshal(raw, &lookup); err != nil {
				return fmt.Errorf("decode CloudKit response: %w", err)
			}
			records = lookup.Records
			for _, r := range lookup.RecordResults {
				if r.Record != nil {
					records = append(records, r.Record)
				}
			}
			found := make([]json.RawMessage, 0, len(records))
			for _, record := range records {
				if rec, err := cloudkitcore.SummarizeRecord(record); err == nil && rec.ServerErrorCode == "" {
					found = append(found, record)
				}
			}
			headers, rows, err := recordTable(found, nil, missing)
			if err != nil {
				return err
			}
			if err := printRaw(d, raw, format, *output.Pretty, headers, rows); err != nil {
				return err
			}
			if len(missing) > 0 {
				fmt.Fprintf(d.IO.ErrOut, "Not found: %s\n", strings.Join(missing, ", "))
			}
			if err := downloads.save(ctx, d, records); err != nil {
				return err
			}
			if len(missing) == len(recordNames) {
				return shared.NewReportedError(fmt.Errorf("cloudkit records view: none of the %d record(s) exist: %w", len(recordNames), asc.ErrNotFound))
			}
			return nil
		},
	}
}

func recordNameFlags(d *shared.Deps, names []string) ([]string, error) {
	out := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if _, err := cloudkitcore.PathSegment("name", name); err != nil {
			return nil, d.UsageError(err.Error())
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if len(out) > cloudkitcore.MaxBatchSize {
		return nil, d.UsageErrorf("--name accepts at most %d records", cloudkitcore.MaxBatchSize)
	}
	return out, nil
}

// planOnly reports whether a write command only prints its plan: with
// --dry-run, which wins over --confirm, or without --confirm when the write
// needs it, in which case confirmRequired fails the command after the plan.
// A write that goes ahead is refused first in read-only mode.
func planOnly(ctx context.Context, dryRun, confirm, needsConfirm bool, what string) (bool, error) {
	if dryRun || (needsConfirm && !confirm) {
		return true, nil
	}
	return false, readonly.Check(ctx, http.MethodPost, "CloudKit "+what)
}

// confirmRequired returns the usage error for a plan printed because
// --confirm was missing, and nil after a --dry-run or a write.
func confirmRequired(d *shared.Deps, plan, dryRun bool, what string) error {
	if !plan || dryRun {
		return nil
	}
	return shared.WithDiagnostic(d.InvalidInputErrorf("--confirm is required to %s; rerun with --confirm after checking the plan above, or with --dry-run to only print it", what), shared.DiagnosticRequiredInputMissing, "--confirm")
}

func isProduction(scope cloudkitcore.Scope) bool { return scope.Environment == "production" }

func recordsUpsertCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit records upsert", flag.ExitOnError)
	scopeFlags := bindScopeFlags(fs, allDatabases()...).withZone(cloudkitcore.DefaultZone, "Record zone name")
	recordType := fs.String("type", "", "Record type for records that do not set recordType")
	filePath := fs.String("file", "", "JSON file with a records array")
	force := fs.Bool("force", false, "Update changed records without checking their change tag")
	batchSize := fs.Int("batch-size", cloudkitcore.MaxBatchSize, "Records per Web Services records/modify request (1-200)")
	dryRun := fs.Bool("dry-run", false, "Look records up and print the create, update or skip chosen for each without writing")
	confirm := fs.Bool("confirm", false, "Confirm writing to the production environment")
	var assetFlags shared.MultiStringFlag
	fs.Var(&assetFlags, "asset", "Upload the file at PATH to the asset field FIELD, as FIELD=PATH (repeatable; the file must hold one record)")
	keyFlags := bindServerKeyFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "upsert",
		ShortUsage: "asc cloudkit records upsert --container ID --environment ENV [--database DB] [--zone ZONE] [--type TYPE] --file PATH [flags]",
		ShortHelp:  "Create or update CloudKit records from a JSON file.",
		LongHelp: `Create or update CloudKit records from a JSON file.

` + recordsCredentialsHelp + `

The file holds a JSON array of records, or an object with a "records" array
such as records query output. Each record has a recordName, a recordType (or
pass --type), and fields. A field is a field value dictionary such as
{"value": 42, "type": "INT64"} or {"value": 42, "type": "int64Type"}, or a
bare value. Web Services infers the type of a bare value; with a user token
strings are sent as strings, integers as INT64, other numbers as DOUBLE, true
and false as 1 and 0, and lists of those as lists.

An asset field is {"type": "ASSETID", "file": PATH}, with PATH inside the
records file's directory, or --asset FIELD=PATH for a file with one record. Assets go
to the public database only: CloudKit encrypts private and shared database
assets with keys only a device has. asc checks
every asset file (at most 250 MB) before any request, uploads it when the
record is written, and stores Apple's receipt in the field. --dry-run uploads
nothing. A record with an asset file is always updated.

asc looks the records up first. A record whose fields already hold the file's
values is skipped, so its change tag stays. Other existing records are
updated with their current recordChangeTag, or the one in the file; --force
updates without checking it. Absent records are created. A record that
exists with another record type fails, with or without --dry-run, because
CloudKit can't change a record's type. --dry-run prints the create, update
or skip chosen for each record. Writing to production needs
--confirm; without --dry-run or --confirm asc prints that plan and exits 2.
When a request fails, the receipt still lists what completed and the command
exits non-zero. Record failures exit 5 when all are conflicts (a stale
change tag), 4 when all are missing and 3 when all are credential errors.

Examples:
  asc cloudkit records upsert --container iCloud.com.example.app --environment development --type Article --file records.json
  asc cloudkit records upsert --container iCloud.com.example.app --environment production --type Article --file records.json --dry-run
  asc cloudkit records upsert --container iCloud.com.example.app --environment development --database private --zone Notes --file notes.json
  asc cloudkit records upsert --container iCloud.com.example.app --environment development --type Article --file article.json --asset cover=./cover.png`,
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
			scope, err := scopeFlags.scope(d)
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
			plan, err := planOnly(ctx, *dryRun, *confirm, isProduction(scope), "records upsert")
			if err != nil {
				return err
			}
			data, err := readRecordsFile(cleanFile)
			if err != nil {
				return d.InvalidInputErrorf("cloudkit records upsert: %v", err)
			}
			records, err := cloudkitcore.ParseInputRecords(data, *recordType)
			if err != nil {
				return d.InvalidInputErrorf("cloudkit records upsert: %v", err)
			}
			if err := applyAssetFiles(records, cleanFile, assetFlags); err != nil {
				return d.UsageError(err.Error())
			}
			if err := checkAssetFiles(records, scope.Database); err != nil {
				return d.InvalidInputErrorf("cloudkit records upsert: %v", err)
			}
			backend, err := keyFlags.backend(d, scope)
			if err != nil {
				return err
			}
			if backend.Name() != asc.CloudKitBackendWebServices && wasFlagSet(fs, "batch-size") {
				return d.UsageError("--batch-size applies only to Web Services with a server-to-server key; a user token writes one record per request")
			}
			result, upsertErr := backend.UpsertRecords(ctx, scope, cloudkitcore.UpsertRequest{
				Records:   records,
				Force:     *force,
				DryRun:    plan,
				BatchSize: *batchSize,
				OpenAsset: openAssetFile,
			})
			if result == nil {
				return explainRecordsError(upsertErr, backend.Name())
			}
			if err := printReceipt(d, result, format, *output.Pretty, upsertErr, backend.Name(), result.Failures, result.Total, "cloudkit records upsert"); err != nil {
				return err
			}
			return confirmRequired(d, plan, *dryRun, "write records to production")
		},
	}
}

// printReceipt prints a write receipt, then fails when the write failed or
// some records did. Record failures that are all conflicts, missing records
// or rejected credentials exit like that whole-request error.
func printReceipt(d *shared.Deps, receipt any, format string, pretty bool, writeErr error, backend string, failures []asc.CloudKitRecordFailure, total int, command string) error {
	if err := d.PrintOutput(receipt, format, pretty); err != nil {
		return errors.Join(writeErr, err)
	}
	if writeErr != nil {
		return explainRecordsError(writeErr, backend)
	}
	if len(failures) == 0 {
		return nil
	}
	err := fmt.Errorf("%s: %d of %d record(s) failed; see failures in the receipt", command, len(failures), total)
	if class := cloudkitcore.FailureClass(failures); class != nil {
		err = fmt.Errorf("%w: %w", err, class)
	}
	return err
}

func recordsDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit records delete", flag.ExitOnError)
	scopeFlags := bindScopeFlags(fs, allDatabases()...).withZone(cloudkitcore.DefaultZone, "Record zone name")
	var names, filters shared.MultiStringFlag
	fs.Var(&names, "name", "Record name to delete (repeatable, up to 200)")
	recordType := fs.String("type", "", "Delete the records of this type that match --filter (every record of the type without --filter)")
	fs.Var(&filters, "filter", `Filter "field <comparator> value" for --type (repeatable)`)
	dryRun := fs.Bool("dry-run", false, "Count the records that would be deleted without deleting them")
	confirm := fs.Bool("confirm", false, "Confirm the deletion")
	keyFlags := bindServerKeyFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc cloudkit records delete --container ID --environment ENV [--database DB] [--zone ZONE] (--name RECORD ... | --type TYPE [--filter EXPR ...]) [--dry-run] [--confirm]",
		ShortHelp:  "Delete CloudKit records by name or by query.",
		LongHelp: `Delete CloudKit records by name, or every record of a type that matches
the filters.

` + recordsCredentialsHelp + `

--type without --filter deletes every record of the type. --dry-run deletes
nothing and reports how many records would be deleted: with a user token
Apple counts them with its own dry run; on Web Services asc queries them and
lists their names. Deleting needs --confirm; without --dry-run or --confirm
asc prints that dry run and exits 2. The receipt lists failed records, and
the command exits non-zero when any fail: 5 when all are conflicts, 4 when
all are missing, 3 when all are credential errors.

Examples:
  asc cloudkit records delete --container iCloud.com.example.app --environment development --name article-1 --confirm
  asc cloudkit records delete --container iCloud.com.example.app --environment development --type Article --filter "status == draft" --dry-run
  asc cloudkit records delete --container iCloud.com.example.app --environment development --database private --zone Notes --type Note --confirm`,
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
			scope, err := scopeFlags.scope(d)
			if err != nil {
				return err
			}
			recordNames, err := recordNameFlags(d, names)
			if err != nil {
				return err
			}
			cleanType := strings.TrimSpace(*recordType)
			switch {
			case len(recordNames) > 0 && cleanType != "":
				return d.UsageError("--name and --type are mutually exclusive")
			case len(recordNames) == 0 && cleanType == "":
				return d.UsageError("--name or --type is required")
			case len(filters) > 0 && cleanType == "":
				return d.UsageError("--filter needs --type")
			}
			req, err := parseQueryFlags(d, cleanType, filters, nil)
			if err != nil {
				return err
			}
			plan, err := planOnly(ctx, *dryRun, *confirm, true, "records delete")
			if err != nil {
				return err
			}
			backend, err := keyFlags.backend(d, scope)
			if err != nil {
				return err
			}
			var result *asc.CloudKitRecordsDeleteResult
			var deleteErr error
			total := len(recordNames)
			if cleanType != "" {
				result, deleteErr = backend.DeleteRecordsByQuery(ctx, scope, req, plan)
				if result != nil {
					total = result.Matched
				}
			} else {
				result, deleteErr = backend.DeleteRecords(ctx, scope, recordNames, plan)
			}
			if result == nil {
				return explainRecordsError(deleteErr, backend.Name())
			}
			if plan && cleanType != "" && len(req.Filters) == 0 {
				fmt.Fprintf(d.IO.ErrOut, "Without --filter this deletes every %s record: %d would be deleted.\n", cleanType, result.Matched)
			}
			if err := printReceipt(d, result, format, *output.Pretty, deleteErr, backend.Name(), result.Failures, total, "cloudkit records delete"); err != nil {
				return err
			}
			return confirmRequired(d, plan, *dryRun, "delete records")
		},
	}
}

func wasFlagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}

// readRecordsFile reads a records file through rootfs, refusing symlinks,
// directories and files over maxRecordsFileBytes.
func readRecordsFile(path string) ([]byte, error) {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		if errors.Is(err, rootfs.ErrSymlink) {
			return nil, fmt.Errorf("file %q must not be a symlink: %w", path, rootfs.ErrSymlink)
		}
		return nil, openError(path, err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%q must point to a file", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxRecordsFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxRecordsFileBytes {
		return nil, fmt.Errorf("file %q exceeds maximum size of %d bytes", path, maxRecordsFileBytes)
	}
	return data, nil
}
