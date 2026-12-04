package cloudkit

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

func schemaCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "schema",
		ShortUsage: "asc cloudkit schema <subcommand> [flags]",
		ShortHelp:  "Export, validate, import, diff, reset, and promote CloudKit schemas.",
		LongHelp: `Export, validate, import, diff, reset, and promote CloudKit .ckdb schemas.

Schema operations wrap Xcode's cktool on macOS. cktool reads the CloudKit
management token from CLOUDKIT_MANAGEMENT_TOKEN, or uses the token saved with
xcrun cktool save-token --type management. diff --remote and promote call the
CloudKit management API and require CLOUDKIT_MANAGEMENT_TOKEN.

Examples:
  asc cloudkit schema export --team-id TEAM123 --container iCloud.com.example.app --environment development --out schema.ckdb
  asc cloudkit schema validate --team-id TEAM123 --container iCloud.com.example.app --file schema.ckdb
  asc cloudkit schema import --team-id TEAM123 --container iCloud.com.example.app --environment development --file schema.ckdb --validate
  asc cloudkit schema diff --team-id TEAM123 --container iCloud.com.example.app --from development --to production
  asc cloudkit schema reset --team-id TEAM123 --container iCloud.com.example.app --confirm
  asc cloudkit schema promote --team-id TEAM123 --container iCloud.com.example.app --dry-run`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			schemaExportCommand(d),
			schemaValidateCommand(d),
			schemaImportCommand(d),
			schemaDiffCommand(d),
			schemaResetCommand(d),
			schemaPromoteCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

type schemaExportResult struct {
	Container   string `json:"container"`
	Environment string `json:"environment"`
	Out         string `json:"out"`
	Bytes       int    `json:"bytes"`
}

func schemaExportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema export", flag.ExitOnError)
	teamID := fs.String("team-id", "", "Apple Developer Program team ID")
	container := fs.String("container", "", "iCloud container identifier (e.g. iCloud.com.example.app)")
	environment := fs.String("environment", "", "CloudKit environment: development or production")
	outPath := fs.String("out", "", "Write schema to file instead of stdout")
	overwrite := fs.Bool("overwrite", false, "Replace an existing file at --out")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "export",
		ShortUsage: "asc cloudkit schema export --team-id ID --container ID --environment <development|production> [--out PATH [--overwrite]]",
		ShortHelp:  "Export a CloudKit container schema.",
		LongHelp: `Export a CloudKit container's .ckdb schema from development or production.

When --out is omitted, raw .ckdb text is written to stdout. When --out is set,
the schema is written safely through rootfs and a receipt is printed.

Examples:
  asc cloudkit schema export --team-id TEAM123 --container iCloud.com.example.app --environment development --out schema.ckdb
  asc cloudkit schema export --team-id TEAM123 --container iCloud.com.example.app --environment development --out schema.ckdb --overwrite
  asc cloudkit schema export --team-id TEAM123 --container iCloud.com.example.app --environment production`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			cleanOut := strings.TrimSpace(*outPath)
			var format string
			if cleanOut == "" {
				if flagWasSet(fs, "output") || *output.Pretty {
					return d.UsageError("--output and --pretty require --out (without --out, raw .ckdb schema text is written to stdout)")
				}
				if *overwrite {
					return d.UsageError("--overwrite requires --out")
				}
			} else {
				var err error
				format, err = shared.ValidateOutputFormat(*output.Output, *output.Pretty)
				if err != nil {
					return d.UsageError(err.Error())
				}
			}
			cleanTeam := strings.TrimSpace(*teamID)
			cleanContainer := strings.TrimSpace(*container)
			if cleanTeam == "" {
				return d.RequiredFlag("--team-id")
			}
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
			if cleanOut != "" && !*overwrite {
				if err := checkOutputPathAvailable(cleanOut); err != nil {
					return d.InvalidInputErrorf("cloudkit schema export: %v", err)
				}
			}

			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			data, err := cloudkitcore.ExportSchema(reqCtx, cleanTeam, cleanContainer, env)
			if err != nil {
				return err
			}

			if cleanOut == "" {
				_, writeErr := d.IO.Out.Write(data)
				return writeErr
			}

			writtenPath, err := writeRootedFile(cleanOut, data, 0o644, *overwrite)
			if err != nil {
				return d.InvalidInputErrorf("cloudkit schema export: %v", err)
			}
			result := schemaExportResult{
				Container:   cleanContainer,
				Environment: env,
				Out:         writtenPath,
				Bytes:       len(data),
			}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Container", "Environment", "Out", "Bytes"},
				[][]string{{result.Container, result.Environment, result.Out, fmt.Sprintf("%d", result.Bytes)}},
			)
		},
	}
}

type schemaActionResult struct {
	Container   string `json:"container"`
	Environment string `json:"environment"`
	File        string `json:"file"`
	Valid       bool   `json:"valid,omitempty"`
	Imported    bool   `json:"imported,omitempty"`
	Validated   bool   `json:"validated,omitempty"`
	Message     string `json:"message,omitempty"`
}

func schemaValidateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema validate", flag.ExitOnError)
	teamID := fs.String("team-id", "", "Apple Developer Program team ID")
	container := fs.String("container", "", "iCloud container identifier")
	environment := fs.String("environment", "development", "CloudKit environment: development or production")
	filePath := fs.String("file", "", "Path to local .ckdb schema file")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "validate",
		ShortUsage: "asc cloudkit schema validate --team-id ID --container ID --file PATH [flags]",
		ShortHelp:  "Validate a .ckdb schema file against a CloudKit container.",
		LongHelp: `Validate a local .ckdb schema file against a CloudKit container environment.

Examples:
  asc cloudkit schema validate --team-id TEAM123 --container iCloud.com.example.app --file schema.ckdb
  asc cloudkit schema validate --team-id TEAM123 --container iCloud.com.example.app --environment production --file schema.ckdb --output json`,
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
			cleanContainer := strings.TrimSpace(*container)
			cleanFile := strings.TrimSpace(*filePath)
			if cleanTeam == "" {
				return d.RequiredFlag("--team-id")
			}
			if cleanContainer == "" {
				return d.RequiredFlag("--container")
			}
			if cleanFile == "" {
				return d.RequiredFlag("--file")
			}
			env, err := normalizeEnvironment(*environment)
			if err != nil {
				return d.UsageError(err.Error())
			}
			if err := checkRootedRegularFile(cleanFile, cloudkitcore.MaxSchemaFileBytes); err != nil {
				return d.InvalidInputErrorf("cloudkit schema validate: %v", err)
			}

			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			msg, err := cloudkitcore.ValidateSchema(reqCtx, cleanTeam, cleanContainer, env, cleanFile)
			if err != nil {
				return err
			}
			result := schemaActionResult{
				Container:   cleanContainer,
				Environment: env,
				File:        cleanFile,
				Valid:       true,
				Message:     msg,
			}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Container", "Environment", "File", "Valid"},
				[][]string{{result.Container, result.Environment, result.File, "true"}},
			)
		},
	}
}

func schemaImportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema import", flag.ExitOnError)
	teamID := fs.String("team-id", "", "Apple Developer Program team ID")
	container := fs.String("container", "", "iCloud container identifier")
	environment := fs.String("environment", "development", "CloudKit environment (only development is supported)")
	filePath := fs.String("file", "", "Path to local .ckdb schema file")
	validate := fs.Bool("validate", false, "Validate schema before importing")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "import",
		ShortUsage: "asc cloudkit schema import --team-id ID --container ID --file PATH [--validate]",
		ShortHelp:  "Import a .ckdb schema file into the development environment.",
		LongHelp: `Import a local .ckdb schema file into a CloudKit container's development environment.

cktool import-schema only supports the development environment; promote schemas
to production in CloudKit Console.

Examples:
  asc cloudkit schema import --team-id TEAM123 --container iCloud.com.example.app --environment development --file schema.ckdb
  asc cloudkit schema import --team-id TEAM123 --container iCloud.com.example.app --file schema.ckdb --validate`,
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
			cleanContainer := strings.TrimSpace(*container)
			cleanFile := strings.TrimSpace(*filePath)
			if cleanTeam == "" {
				return d.RequiredFlag("--team-id")
			}
			if cleanContainer == "" {
				return d.RequiredFlag("--container")
			}
			if cleanFile == "" {
				return d.RequiredFlag("--file")
			}
			env, err := normalizeEnvironment(*environment)
			if err != nil {
				return d.UsageError(err.Error())
			}
			if env != "development" {
				return d.UsageError("--environment must be development; cktool import-schema only supports the development environment (promote schemas to production in CloudKit Console)")
			}
			if err := checkRootedRegularFile(cleanFile, cloudkitcore.MaxSchemaFileBytes); err != nil {
				return d.InvalidInputErrorf("cloudkit schema import: %v", err)
			}

			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			msg, err := cloudkitcore.ImportSchema(reqCtx, cleanTeam, cleanContainer, env, cleanFile, *validate)
			if err != nil {
				return err
			}
			result := schemaActionResult{
				Container:   cleanContainer,
				Environment: env,
				File:        cleanFile,
				Imported:    true,
				Validated:   *validate,
				Message:     msg,
			}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Container", "Environment", "File", "Imported", "Validated"},
				[][]string{{result.Container, result.Environment, result.File, "true", boolString(*validate)}},
			)
		},
	}
}

func schemaDiffCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema diff", flag.ExitOnError)
	teamID := fs.String("team-id", "", "Apple Developer Program team ID")
	container := fs.String("container", "", "iCloud container identifier")
	fromEnv := fs.String("from", "development", "Source environment: development or production")
	toEnv := fs.String("to", "production", "Target environment: development or production")
	filePath := fs.String("file", "", "Compare a local .ckdb file against --to environment")
	failOnChanges := fs.Bool("fail-on-changes", false, "Exit non-zero when the schemas differ")
	remote := fs.Bool("remote", false, "Ask the CloudKit management API what promoting development to production would change")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "diff",
		ShortUsage: "asc cloudkit schema diff --team-id ID --container ID [--from ENV --to ENV | --file PATH --to ENV | --remote]",
		ShortHelp:  "Diff CloudKit schemas between environments or a local .ckdb file.",
		LongHelp: `Compare CloudKit schemas between two environments (default: development vs production)
or between a local .ckdb file and a container environment.

With --remote, the CloudKit management API lists the record type and security
role operations that promoting development to production would apply. JSON
output is Apple's response body unchanged. --remote requires
CLOUDKIT_MANAGEMENT_TOKEN and cannot be combined with --from, --to, or --file.

With --fail-on-changes, the diff is printed and the command exits 1 when the
schemas differ, so it can gate a release.

Examples:
  asc cloudkit schema diff --team-id TEAM123 --container iCloud.com.example.app --from development --to production
  asc cloudkit schema diff --team-id TEAM123 --container iCloud.com.example.app --file schema.ckdb --to production --output json
  asc cloudkit schema diff --team-id TEAM123 --container iCloud.com.example.app --from development --to production --fail-on-changes
  asc cloudkit schema diff --team-id TEAM123 --container iCloud.com.example.app --remote --fail-on-changes`,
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
			cleanContainer := strings.TrimSpace(*container)
			cleanFile := strings.TrimSpace(*filePath)
			if cleanTeam == "" {
				return d.RequiredFlag("--team-id")
			}
			if cleanContainer == "" {
				return d.RequiredFlag("--container")
			}
			if *remote {
				for _, name := range []string{"from", "to", "file"} {
					if flagWasSet(fs, name) {
						return d.UsageError("--remote cannot be combined with --" + name)
					}
				}
				for _, f := range [][2]string{{"team-id", cleanTeam}, {"container", cleanContainer}} {
					if err := validatePathSegmentFlag(f[0], f[1]); err != nil {
						return d.UsageError(err.Error())
					}
				}
				client, err := cloudkitcore.NewManagementClient(d.HTTPTransport())
				if err != nil {
					return err
				}
				reqCtx, cancel := d.Timeout(ctx)
				defer cancel()
				raw, diff, err := fetchRemoteSchemaDiff(reqCtx, client, cleanTeam, cleanContainer)
				if err != nil {
					return err
				}
				if err := printRemoteSchemaDiff(d, raw, diff, format, *output.Pretty); err != nil {
					return err
				}
				if *failOnChanges && diff.HasOperations() {
					return fmt.Errorf("cloudkit schema diff: promoting development would apply %d record type and %d role operations to production", len(diff.RecordTypeOperations), len(diff.RoleOperations))
				}
				return nil
			}
			if cleanFile != "" && flagWasSet(fs, "from") {
				return d.UsageError("--file cannot be combined with --from")
			}
			targetEnv, err := normalizeEnvironment(*toEnv)
			if err != nil {
				return d.UsageError("--to must be development or production")
			}

			var fromLabel string
			var fromBytes []byte
			if cleanFile != "" {
				fromLabel = cleanFile
				fromBytes, err = readRootedFileLimited(cleanFile, cloudkitcore.MaxSchemaFileBytes)
				if err != nil {
					return d.InvalidInputErrorf("cloudkit schema diff: %v", err)
				}
			} else {
				sourceEnv, envErr := normalizeEnvironment(*fromEnv)
				if envErr != nil {
					return d.UsageError("--from must be development or production")
				}
				if sourceEnv == targetEnv {
					return d.UsageError("--from and --to must be different environments")
				}
				fromLabel = sourceEnv
			}

			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			if cleanFile == "" {
				fromBytes, err = cloudkitcore.ExportSchema(reqCtx, cleanTeam, cleanContainer, fromLabel)
				if err != nil {
					return err
				}
			}
			toBytes, err := cloudkitcore.ExportSchema(reqCtx, cleanTeam, cleanContainer, targetEnv)
			if err != nil {
				return err
			}

			diff, err := cloudkitcore.DiffSchemas(reqCtx, fromLabel, targetEnv, string(fromBytes), string(toBytes))
			if err != nil {
				return err
			}
			diff.Container = cleanContainer

			if err := d.PrintOutputWithRenderers(
				diff,
				format,
				*output.Pretty,
				func() error { return renderSchemaDiff(d, diff, false) },
				func() error { return renderSchemaDiff(d, diff, true) },
			); err != nil {
				return err
			}
			if *failOnChanges && diff.HasChanges {
				return fmt.Errorf("cloudkit schema diff: %s and %s schemas differ (%d added, %d removed lines)", diff.From, diff.To, diff.AddedLines, diff.RemovedLines)
			}
			return nil
		},
	}
}

type schemaResetResult struct {
	Container   string `json:"container"`
	Environment string `json:"environment"`
	Reset       bool   `json:"reset"`
	Message     string `json:"message,omitempty"`
}

func schemaResetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit schema reset", flag.ExitOnError)
	teamID := fs.String("team-id", "", "Apple Developer Program team ID")
	container := fs.String("container", "", "iCloud container identifier")
	confirm := fs.Bool("confirm", false, "Confirm resetting the development schema and deleting all development data")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "reset",
		ShortUsage: "asc cloudkit schema reset --team-id ID --container ID --confirm",
		ShortHelp:  "Reset the development schema to production and delete development data.",
		LongHelp: `Reset a CloudKit container's development schema to match production and
delete all data in the development environment. This cannot be undone.

Wraps cktool reset-schema. Production is not changed.

Examples:
  asc cloudkit schema reset --team-id TEAM123 --container iCloud.com.example.app --confirm`,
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
			cleanContainer := strings.TrimSpace(*container)
			if cleanTeam == "" {
				return d.RequiredFlag("--team-id")
			}
			if cleanContainer == "" {
				return d.RequiredFlag("--container")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			msg, err := cloudkitcore.ResetSchema(reqCtx, cleanTeam, cleanContainer)
			if err != nil {
				return err
			}
			result := schemaResetResult{
				Container:   cleanContainer,
				Environment: "development",
				Reset:       true,
				Message:     msg,
			}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Container", "Environment", "Reset"},
				[][]string{{result.Container, result.Environment, "true"}},
			)
		},
	}
}

func renderSchemaDiff(d *shared.Deps, diff cloudkitcore.SchemaDiffResult, markdown bool) error {
	headers := []string{"Container", "From", "To", "Has Changes", "Added Lines", "Removed Lines"}
	rows := [][]string{{
		diff.Container,
		diff.From,
		diff.To,
		boolString(diff.HasChanges),
		fmt.Sprintf("%d", diff.AddedLines),
		fmt.Sprintf("%d", diff.RemovedLines),
	}}
	if markdown {
		asc.RenderMarkdownTo(d.IO.Out, headers, rows)
	} else {
		asc.RenderTableTo(d.IO.Out, headers, rows)
	}
	if !diff.HasChanges {
		fmt.Fprintln(d.IO.Out, "No schema differences.")
		return nil
	}
	if markdown {
		fmt.Fprintf(d.IO.Out, "\n```diff\n%s```\n", diff.UnifiedDiff)
		return nil
	}
	fmt.Fprintf(d.IO.Out, "\n%s", diff.UnifiedDiff)
	return nil
}
