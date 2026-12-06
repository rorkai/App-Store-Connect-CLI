package cloudkit

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

func schemaCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "schema",
		ShortUsage: "asc cloudkit schema <subcommand> [flags]",
		ShortHelp:  "Export, validate, import, diff, reset and deploy CloudKit schemas.",
		LongHelp: `Export, validate, import, diff and reset CloudKit .ckdb schemas over
Apple's CloudKit management API.

Apple accepts schema imports into the development environment only. Deploy
development to production, and list schema history, with asc cloudkit schema
deploy and history, which use your Apple Account web session (CloudKit
Console) from asc cloudkit console login.

` + managementTokenHelp + `

Examples:
  asc cloudkit schema export --container iCloud.com.example.app --environment production --out schema.ckdb
  asc cloudkit schema validate --container iCloud.com.example.app --file schema.ckdb
  asc cloudkit schema import --container iCloud.com.example.app --file schema.ckdb
  asc cloudkit schema diff --container iCloud.com.example.app --from development --to production --fail-on-breaking
  asc cloudkit schema deploy --container iCloud.com.example.app --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			schemaExportCommand(d),
			schemaValidateCommand(d),
			schemaImportCommand(d),
			schemaDiffCommand(d),
			schemaResetCommand(d),
			schemaDeployCommand(d),
			schemaHistoryCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// schemaTarget holds the --team-id and --container flags every schema
// command takes.
type schemaTarget struct {
	teamID    *string
	container *string
}

func bindSchemaTarget(fs *flag.FlagSet) schemaTarget {
	return schemaTarget{
		teamID:    bindTeamIDFlag(fs),
		container: fs.String("container", "", "iCloud container identifier (e.g. iCloud.com.example.app)"),
	}
}

// check validates the flags before any request.
func (t schemaTarget) check(d *shared.Deps) error {
	if strings.TrimSpace(*t.container) == "" {
		return d.RequiredFlag("--container")
	}
	if _, err := cloudkitcore.PathSegment("container", *t.container); err != nil {
		return d.UsageError(err.Error())
	}
	return checkTeamIDFlag(d, *t.teamID)
}

// resolve returns a management client and the team to send requests to.
func (t schemaTarget) resolve(ctx context.Context, d *shared.Deps) (*cloudkitcore.ManagementClient, string, error) {
	client, err := managementClient(d)
	if err != nil {
		return nil, "", err
	}
	team, err := resolveTeamID(ctx, d, client, *t.teamID)
	if err != nil {
		return nil, "", err
	}
	return client, team, nil
}

func (t schemaTarget) containerID() string { return strings.TrimSpace(*t.container) }

func schemaExportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema export", flag.ExitOnError)
	target := bindSchemaTarget(fs)
	environment := fs.String("environment", "", "CloudKit environment: development or production")
	outPath := fs.String("out", "", "Write the schema to this file and print a receipt")
	overwrite := fs.Bool("overwrite", false, "Replace an existing --out file")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "export",
		ShortUsage: "asc cloudkit schema export [--team-id ID] --container ID --environment development|production [--out FILE [--overwrite]]",
		ShortHelp:  "Export a container's .ckdb schema.",
		LongHelp: `Export a container's schema as .ckdb text.

Without --out, the .ckdb text is written to stdout. With --out, it is written
to FILE and a receipt is printed; an existing FILE is replaced only with
--overwrite.

` + managementTokenHelp + `

Examples:
  asc cloudkit schema export --container iCloud.com.example.app --environment development > schema.ckdb
  asc cloudkit schema export --container iCloud.com.example.app --environment production --out production.ckdb --overwrite`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			out := strings.TrimSpace(*outPath)
			format := ""
			if out == "" {
				if schemaFlagWasSet(fs, "output") || *output.Pretty {
					return d.UsageError("--output and --pretty require --out; without --out the .ckdb text is written to stdout")
				}
				if *overwrite {
					return d.UsageError("--overwrite requires --out")
				}
			} else {
				var err error
				if format, err = shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
					return d.UsageError(err.Error())
				}
			}
			if err := target.check(d); err != nil {
				return err
			}
			if strings.TrimSpace(*environment) == "" {
				return d.RequiredFlag("--environment")
			}
			env, err := cloudkitcore.ParseEnvironment(*environment)
			if err != nil {
				return d.UsageError(err.Error())
			}
			if out != "" && !*overwrite {
				if err := rootfs.CheckCreateNewFile(out); err != nil {
					return d.InvalidInputError(outFileError(out, err).Error())
				}
			}
			client, team, err := target.resolve(ctx, d)
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			data, err := client.ExportSchema(reqCtx, team, target.containerID(), env)
			if err != nil {
				return explainError(err)
			}
			if out == "" {
				_, err := d.IO.Out.Write(data)
				return err
			}
			written, err := writeSchemaFile(out, data, *overwrite)
			if err != nil {
				return err
			}
			return d.PrintOutput(&asc.CloudKitSchemaExportResult{
				Container:   target.containerID(),
				Environment: strings.ToLower(strings.TrimSpace(*environment)),
				Out:         written,
				Bytes:       len(data),
			}, format, *output.Pretty)
		},
	}
}

func schemaValidateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema validate", flag.ExitOnError)
	target := bindSchemaTarget(fs)
	filePath := fs.String("file", "", "Path to a .ckdb schema file")
	strict := fs.Bool("strict", false, "Exit 1 when the schema has lint warnings")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "validate",
		ShortUsage: "asc cloudkit schema validate [--team-id ID] --container ID --file FILE [--strict]",
		ShortHelp:  "Check that a .ckdb file would import into development.",
		LongHelp: `Ask Apple whether a .ckdb schema file would import into the container's
development environment, without changing it. Apple validates against
development only. Exits 1 with Apple's parse error when the schema is invalid.

` + lintHelp + `

` + managementTokenHelp + `

Examples:
  asc cloudkit schema validate --container iCloud.com.example.app --file schema.ckdb`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			return runSchemaValidate(ctx, d, fs, args, target, *filePath, output, *strict)
		},
	}
}

func schemaImportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema import", flag.ExitOnError)
	target := bindSchemaTarget(fs)
	filePath := fs.String("file", "", "Path to a .ckdb schema file")
	dryRun := fs.Bool("dry-run", false, "Validate the file and list what it would remove, without importing it")
	allowDeletions := fs.Bool("allow-deletions", false, "Import even if the file removes or redefines record types, fields or indexes development has")
	confirm := fs.Bool("confirm", false, "Confirm an import that --allow-deletions lets remove record types, fields or indexes")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "import",
		ShortUsage: "asc cloudkit schema import [--team-id ID] --container ID --file FILE [--dry-run] [--allow-deletions --confirm]",
		ShortHelp:  "Import a .ckdb file into the development environment.",
		LongHelp: `Replace the container's development schema with a .ckdb schema file.

Apple accepts imports into development only, so there is no --environment
flag; deploy development to production with asc cloudkit schema deploy.

The file is validated first; Apple's parse error exits 1 and nothing is
imported. Then the current development schema is exported and compared with
the file. An import replaces the whole schema, so record types, fields and
indexes development has and the file lacks, and changed field types, would
be lost along with their data. They are listed in removed, and the import is
refused with exit 2 unless both --allow-deletions and --confirm are passed.
With --dry-run, nothing is imported and nothing is refused.

` + managementTokenHelp + `

Examples:
  asc cloudkit schema import --container iCloud.com.example.app --file schema.ckdb --dry-run
  asc cloudkit schema import --container iCloud.com.example.app --file schema.ckdb
  asc cloudkit schema import --container iCloud.com.example.app --file schema.ckdb --allow-deletions --confirm`,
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
			file, schema, err := readSchemaFlag(d, *filePath)
			if err != nil {
				return err
			}
			client, team, err := target.resolve(ctx, d)
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			validation, err := client.ValidateSchema(reqCtx, team, target.containerID(), schema)
			if err != nil {
				return explainError(err)
			}
			if !validation.IsValid {
				return withHint(fmt.Errorf("%s: Apple rejected %s: %s", fs.Name(), file, validationMessage(validation)), schemaFixHint)
			}
			current, err := client.ExportSchema(reqCtx, team, target.containerID(), "DEVELOPMENT")
			if err != nil {
				return explainError(err)
			}
			diff, err := cloudkitcore.DiffSchemas(reqCtx, file, "development", string(schema), string(current), false)
			if err != nil {
				return err
			}
			result := &asc.CloudKitSchemaImportResult{
				Container:   target.containerID(),
				Environment: "development",
				File:        file,
				DryRun:      *dryRun,
				Removed:     cloudkitcore.Removals(diff.Changes),
				Warnings:    diff.Warnings,
			}
			if *dryRun {
				if err := d.PrintOutput(result, format, *output.Pretty); err != nil {
					return err
				}
				return reportWarnings(d, fs.Name(), result.Warnings, format, false)
			}
			if len(result.Removed) > 0 && (!*allowDeletions || !*confirm) {
				if err := d.PrintOutput(result, format, *output.Pretty); err != nil {
					return err
				}
				if *allowDeletions {
					return confirmRequired(d, true, false, fmt.Sprintf("drop the %d record type(s), field(s) or index(es) listed in removed and their data", len(result.Removed)))
				}
				return d.InvalidInputErrorf("%s: %s would remove %d record type(s), field(s) or index(es) development has; add them to the file (see asc cloudkit schema diff --file %s --environment development), or pass --allow-deletions --confirm to drop them and their data", fs.Name(), file, len(result.Removed), file)
			}
			if err := client.ImportSchema(reqCtx, team, target.containerID(), schema); err != nil {
				if apiErr, ok := errors.AsType[*cloudkitcore.APIError](err); ok && apiErr.StatusCode == http.StatusBadRequest {
					return withHint(err, schemaFixHint+" Development was not changed.")
				}
				return explainError(err)
			}
			result.Imported = true
			if err := d.PrintOutput(result, format, *output.Pretty); err != nil {
				return err
			}
			return reportWarnings(d, fs.Name(), result.Warnings, format, false)
		},
	}
}

func validationMessage(v cloudkitcore.SchemaValidation) string {
	if message := strings.TrimSpace(v.ErrorMessage); message != "" {
		return message
	}
	return "no error message"
}

func runSchemaValidate(ctx context.Context, d *shared.Deps, fs *flag.FlagSet, args []string, target schemaTarget, filePath string, output shared.OutputFlags, strict bool) error {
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
	file, schema, err := readSchemaFlag(d, filePath)
	if err != nil {
		return err
	}
	client, team, err := target.resolve(ctx, d)
	if err != nil {
		return err
	}
	reqCtx, cancel := d.Timeout(ctx)
	defer cancel()
	result, err := client.ValidateSchema(reqCtx, team, target.containerID(), schema)
	if err != nil {
		return explainError(err)
	}
	if !result.IsValid {
		return withHint(fmt.Errorf("%s: Apple rejected %s: %s", fs.Name(), file, validationMessage(result)), schemaFixHint)
	}
	warnings := cloudkitcore.LintSchema(string(schema))
	if err := d.PrintOutput(&asc.CloudKitSchemaValidateResult{
		Container:   target.containerID(),
		Environment: "development",
		File:        file,
		Valid:       true,
		Warnings:    warnings,
	}, format, *output.Pretty); err != nil {
		return err
	}
	return reportWarnings(d, fs.Name(), warnings, format, strict)
}

const lintHelp = `Lint warnings, which never fail the command without --strict, flag record
types whose ___recordID is not QUERYABLE (queries without a filter fail),
REFERENCE fields that are not QUERYABLE (children can't be found by parent),
and containers with 200 or more of the 250 record types allowed.`

// reportWarnings writes warnings to stderr for people reading table or
// markdown output, and with strict fails when there are any.
func reportWarnings(d *shared.Deps, command string, warnings []asc.CloudKitSchemaWarning, format string, strict bool) error {
	if format != "json" {
		for _, w := range warnings {
			where := w.RecordType
			if w.Field != "" {
				where += "." + w.Field
			}
			if where != "" {
				where += ": "
			}
			fmt.Fprintf(d.IO.ErrOut, "Warning: %s\n", shared.SanitizeTerminal(where+w.Message))
		}
	}
	if strict && len(warnings) > 0 {
		return withHint(fmt.Errorf("%s: %d lint warning(s) with --strict", command, len(warnings)),
			"Fix the schema as each warning says, or drop --strict to report warnings without failing.")
	}
	return nil
}

func schemaDiffCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema diff", flag.ExitOnError)
	target := bindSchemaTarget(fs)
	filePath := fs.String("file", "", "Compare this .ckdb file with --environment")
	environment := fs.String("environment", "", "Environment --file is compared with: development or production")
	fromEnv := fs.String("from", "", "Environment whose schema would be applied: development or production")
	toEnv := fs.String("to", "", "Environment the schema would be applied to: development or production")
	failOnChanges := fs.Bool("fail-on-changes", false, "Exit 1 when the schemas differ")
	failOnBreaking := fs.Bool("fail-on-breaking", false, "Exit 1 when there are breaking changes (requires a production target)")
	strict := fs.Bool("strict", false, "Exit 1 when the source schema has lint warnings")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "diff",
		ShortUsage: "asc cloudkit schema diff [--team-id ID] --container ID [--file FILE --environment ENV | --from ENV --to ENV] [--fail-on-changes] [--fail-on-breaking] [--strict]",
		ShortHelp:  "Show what applying one schema to an environment would change.",
		LongHelp: `Show what applying a schema to an environment would change: a local .ckdb
file (--file) to --environment, or the schema of --from to --to. Without
these flags, development is compared with production, which shows record
types, fields and indexes that never reached production.

The result starts with a one-line summary, then lists every change with its
kind (recordTypeAdded, recordTypeRemoved, fieldAdded, fieldRemoved,
fieldTypeChanged, indexAdded, indexRemoved, permissionsChanged, roleAdded,
roleRemoved) and severity. Schemas are compared after dropping comments and
layout, sorting definitions, and filling in the system fields Apple adds, so
a file and Apple's export of the same schema match.

Production is additive only: when the target is production, removed record
types, fields and indexes and changed field types are breaking, and are also
listed in breakingChanges. Everything else, and every change against
development, is nonBreaking.

` + lintHelp + ` Warnings lint the source schema.

Exit codes: 0 when no requested check fails; 1 when --fail-on-breaking finds
breaking changes, --fail-on-changes finds any change, or --strict finds
warnings; 2 for invalid flags; 3 when the token is missing or rejected; 4
when the team or container does not exist.

` + managementTokenHelp + `

Examples:
  asc cloudkit schema diff --container iCloud.com.example.app
  asc cloudkit schema diff --container iCloud.com.example.app --file schema.ckdb --environment production --fail-on-breaking
  asc cloudkit schema diff --container iCloud.com.example.app --file schema.ckdb --environment development --fail-on-changes

GitHub Actions, with the schema committed as schema.ckdb (refresh it with
asc cloudkit schema export --environment development --out schema.ckdb
--overwrite) and the management token saved as a repository secret:

  jobs:
    cloudkit-schema:
      runs-on: ubuntu-latest
      steps:
        - uses: actions/checkout@v4
        - run: curl -fsSL https://asccli.sh/install | bash
        - run: asc cloudkit schema diff --container iCloud.com.example.app --file schema.ckdb --environment production --fail-on-breaking
          env:
            CLOUDKIT_MANAGEMENT_TOKEN: ${{ secrets.CLOUDKIT_MANAGEMENT_TOKEN }}`,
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
			fileMode := schemaFlagWasSet(fs, "file") || schemaFlagWasSet(fs, "environment")
			envMode := schemaFlagWasSet(fs, "from") || schemaFlagWasSet(fs, "to")
			var fromValue, toValue, toFlag string
			switch {
			case fileMode && envMode:
				return d.UsageError("use either --file with --environment, or --from with --to")
			case fileMode:
				if strings.TrimSpace(*filePath) == "" {
					return d.RequiredFlag("--file")
				}
				if strings.TrimSpace(*environment) == "" {
					return d.RequiredFlag("--environment")
				}
				toValue, toFlag = *environment, "--environment"
			case envMode:
				if strings.TrimSpace(*fromEnv) == "" {
					return d.RequiredFlag("--from")
				}
				if strings.TrimSpace(*toEnv) == "" {
					return d.RequiredFlag("--to")
				}
				fromValue, toValue, toFlag = *fromEnv, *toEnv, "--to"
			default:
				envMode = true
				fromValue, toValue, toFlag = "development", "production", "--to"
			}
			toAPI, err := cloudkitcore.ParseEnvironment(toValue)
			if err != nil {
				return d.UsageError(toFlag + " must be development or production")
			}
			var fromAPI string
			if envMode {
				if fromAPI, err = cloudkitcore.ParseEnvironment(fromValue); err != nil {
					return d.UsageError("--from must be development or production")
				}
				if fromAPI == toAPI {
					return d.UsageError("--from and --to must be different environments")
				}
			}
			if *failOnBreaking && toAPI != "PRODUCTION" {
				return d.UsageError("--fail-on-breaking requires " + toFlag + " production")
			}
			fromLabel := strings.ToLower(strings.TrimSpace(fromValue))
			var fromSchema []byte
			if fileMode {
				if fromLabel, fromSchema, err = readSchemaFlag(d, *filePath); err != nil {
					return err
				}
			}
			client, team, err := target.resolve(ctx, d)
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			if envMode {
				if fromSchema, err = client.ExportSchema(reqCtx, team, target.containerID(), fromAPI); err != nil {
					return explainError(err)
				}
			}
			toSchema, err := client.ExportSchema(reqCtx, team, target.containerID(), toAPI)
			if err != nil {
				return explainError(err)
			}
			result, err := cloudkitcore.DiffSchemas(reqCtx, fromLabel, strings.ToLower(strings.TrimSpace(toValue)), string(fromSchema), string(toSchema), toAPI == "PRODUCTION")
			if err != nil {
				return err
			}
			result.Container = target.containerID()
			if err := d.PrintOutput(&result, format, *output.Pretty); err != nil {
				return err
			}
			if *failOnBreaking && len(result.BreakingChanges) > 0 {
				return withHint(fmt.Errorf("cloudkit schema diff: %s has %d breaking change(s) against production", result.From, len(result.BreakingChanges)),
					"Restore the record types, fields, field types and indexes listed under breakingChanges; Apple refuses a schema that removes them from production.")
			}
			if err := reportWarnings(d, "cloudkit schema diff", result.Warnings, format, *strict); err != nil {
				return err
			}
			if *failOnChanges && result.HasChanges {
				return withHint(fmt.Errorf("cloudkit schema diff: %s and %s schemas differ (%d change(s))", result.From, result.To, len(result.Changes)),
					"Apply the source with `asc cloudkit schema import`, or refresh the file with `asc cloudkit schema export`.")
			}
			return nil
		},
	}
}

func schemaResetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema reset", flag.ExitOnError)
	target := bindSchemaTarget(fs)
	dryRun := fs.Bool("dry-run", false, "Print the plan without resetting")
	confirm := fs.Bool("confirm", false, "Reset after printing the plan")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "reset",
		ShortUsage: "asc cloudkit schema reset [--team-id ID] --container ID (--dry-run | --confirm)",
		ShortHelp:  "Reset development to production, deleting all development data.",
		LongHelp: `Reset the container's development environment to production: every record
and zone in development is deleted and the development schema is replaced
with production's. Production is not changed. This cannot be undone.

The command first prints the plan: what is deleted and, in schemaChanges,
what replacing the development schema with production's changes. With
--dry-run it stops there and exits 0; without --dry-run or --confirm it
stops there and exits 2.

` + managementTokenHelp + `

Examples:
  asc cloudkit schema reset --container iCloud.com.example.app --dry-run
  asc cloudkit schema reset --container iCloud.com.example.app --confirm`,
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
			client, team, err := target.resolve(ctx, d)
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			development, err := client.ExportSchema(reqCtx, team, target.containerID(), "DEVELOPMENT")
			if err != nil {
				return explainError(err)
			}
			production, err := client.ExportSchema(reqCtx, team, target.containerID(), "PRODUCTION")
			if err != nil {
				return explainError(err)
			}
			diff, err := cloudkitcore.DiffSchemas(reqCtx, "production", "development", string(production), string(development), false)
			if err != nil {
				return err
			}
			result := &asc.CloudKitSchemaResetResult{
				Container:     target.containerID(),
				Environment:   "development",
				Deletes:       "all records and zones in development",
				SchemaChanges: diff.Changes,
			}
			plan, err := planOnly(ctx, *dryRun, *confirm, true, "schema reset")
			if err != nil {
				return err
			}
			if plan {
				if err := d.PrintOutput(result, format, *output.Pretty); err != nil {
					return err
				}
				return confirmRequired(d, plan, *dryRun, "reset development, which deletes all development data")
			}
			if err := client.ResetDevelopment(reqCtx, team, target.containerID()); err != nil {
				return explainError(err)
			}
			result.Reset = true
			return d.PrintOutput(result, format, *output.Pretty)
		},
	}
}

const schemaFixHint = "Fix the schema at the line and column Apple names, then check it with `asc cloudkit schema validate`."

func withHint(err error, hint string) error {
	return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint}, hint)
}

// readSchemaFlag reads the --file schema through rootfs, refusing symlinks,
// directories and files over MaxSchemaFileBytes.
func readSchemaFlag(d *shared.Deps, path string) (string, []byte, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil, d.RequiredFlag("--file")
	}
	file, err := rootfs.OpenFile(path)
	if err != nil {
		return "", nil, d.InvalidInputErrorf("--file %v", openError(path, err))
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, cloudkitcore.MaxSchemaFileBytes+1))
	if err != nil {
		return "", nil, d.InvalidInputErrorf("--file %q: %v", path, err)
	}
	if int64(len(data)) > cloudkitcore.MaxSchemaFileBytes {
		return "", nil, d.InvalidInputErrorf("--file %q exceeds %d bytes", path, cloudkitcore.MaxSchemaFileBytes)
	}
	return path, data, nil
}

// writeSchemaFile writes data to path through rootfs and returns its absolute
// path. Without overwrite, an existing file is refused.
func writeSchemaFile(path string, data []byte, overwrite bool) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if !overwrite {
		if err := rootfs.CreateNewFileAtomic(absolute, data, 0o644); err != nil {
			return "", outFileError(path, err)
		}
		return absolute, nil
	}
	root, err := rootfs.New(filepath.Dir(absolute))
	if err != nil {
		return "", outFileError(path, err)
	}
	defer func() { _ = root.Close() }()
	if err := root.WriteFile(filepath.Base(absolute), data, 0o644); err != nil {
		return "", outFileError(path, err)
	}
	return absolute, nil
}

func outFileError(path string, err error) error {
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("--out %q already exists; pass --overwrite to replace it", path)
	}
	return fmt.Errorf("--out %q: %w", path, err)
}

func schemaFlagWasSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}
