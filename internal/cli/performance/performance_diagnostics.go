package performance

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/builds"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newPerformanceDiagnosticsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "diagnostics",
		ShortUsage: "asc performance diagnostics <subcommand> [flags]",
		ShortHelp:  "Work with diagnostic signatures and logs.",
		LongHelp: `Work with diagnostic signatures and logs.

Examples:
  asc performance diagnostics list --build-id "BUILD_ID"
  asc performance diagnostics view --id "SIGNATURE_ID"`,
	},
		newPerformanceDiagnosticsListCommand(d),
		newPerformanceDiagnosticsGetCommand(d),
	)
}

func newPerformanceDiagnosticsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("diagnostics list", flag.ExitOnError)

	selector := builds.BindBuildSelector(d, fs, "Build ID to list diagnostics for")
	diagnosticType := fs.String("diagnostic-type", "", "Filter by one diagnostic type ("+strings.Join(diagnosticSignatureTypeList(), ", ")+")")
	fields := fs.String("fields", "", "Fields to return (comma-separated: "+strings.Join(diagnosticSignatureFieldList(), ", ")+")")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc performance diagnostics list (--build-id BUILD_ID | --app APP --latest | --app APP --build-number BUILD_NUMBER --platform PLATFORM [--version VERSION]) [flags]",
		ShortHelp:  "List diagnostic signatures for a build.",
		LongHelp: `List diagnostic signatures for a build.

Examples:
  asc performance diagnostics list --build-id "BUILD_ID"
  asc performance diagnostics list --app "123456789" --build-number "42" --platform IOS
  asc performance diagnostics list --build-id "BUILD_ID" --diagnostic-type "HANGS" --limit 50`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "performance diagnostics list", 200, "diagnostic-type", "fields"); err != nil {
				return err
			}
			if err := selector.Validate(); err != nil {
				return err
			}
			explicitBuildID := selector.BuildID()
			if explicitBuildID != "" {
				if err := validateDiagnosticSignaturesCursor(*next, explicitBuildID); err != nil {
					return d.UsageErr(fmt.Errorf("performance diagnostics list: %w", err))
				}
			}

			diagnosticTypes, err := normalizeDiagnosticSignatureTypes(shared.SplitCSVUpper(*diagnosticType))
			if err != nil {
				return d.UsageErr(fmt.Errorf("performance diagnostics list: %w", err))
			}
			fieldValues, err := normalizeDiagnosticSignatureFields(*fields)
			if err != nil {
				return d.UsageErr(fmt.Errorf("performance diagnostics list: %w", err))
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("performance diagnostics list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			trimmedBuildID, err := selector.ResolveBuildID(requestCtx, client)
			if err != nil {
				return fmt.Errorf("performance diagnostics list: %w", err)
			}
			if explicitBuildID == "" {
				if err := validateDiagnosticSignaturesCursor(*next, trimmedBuildID); err != nil {
					return d.UsageErr(fmt.Errorf("performance diagnostics list: %w", err))
				}
			}

			opts := []asc.DiagnosticSignaturesOption{
				asc.WithDiagnosticSignaturesDiagnosticTypes(diagnosticTypes),
				asc.WithDiagnosticSignaturesFields(fieldValues),
				asc.Limit[asc.DiagnosticSignaturesOption](*limit),
				asc.NextURL[asc.DiagnosticSignaturesOption](*next),
			}

			if *paginate {
				paginateOpts := opts
				if *limit == 0 {
					paginateOpts = append(opts, asc.Limit[asc.DiagnosticSignaturesOption](200))
				}
				firstPage, err := client.GetDiagnosticSignaturesForBuild(requestCtx, trimmedBuildID, paginateOpts...)
				if err != nil {
					return diagnosticsListFetchError(requestCtx, client, trimmedBuildID, err)
				}

				paginated, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetDiagnosticSignaturesForBuild(ctx, trimmedBuildID, asc.NextURL[asc.DiagnosticSignaturesOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("performance diagnostics list: %w", err)
				}

				return d.PrintOutput(paginated, *output.Output, *output.Pretty)
			}

			resp, err := client.GetDiagnosticSignaturesForBuild(requestCtx, trimmedBuildID, opts...)
			if err != nil {
				return diagnosticsListFetchError(requestCtx, client, trimmedBuildID, err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// diagnosticsListNotFoundError carries which of Apple's two 404 causes a
// build's diagnostics or metrics read hit, as found by reading the build's
// app, and what data the read asked for.
type diagnosticsListNotFoundError struct {
	error
	build        diagnosticsBuildLookup
	data         string
	reports      string
	missingBuild string
}

func (e diagnosticsListNotFoundError) Unwrap() error { return e.error }

type diagnosticsBuildLookup int

const (
	diagnosticsBuildUnknown diagnosticsBuildLookup = iota
	diagnosticsBuildExists
	diagnosticsBuildMissing
)

// DiagnosticsListRecoveryHint returns JSON-safe guidance for an unavailable diagnostic listing.
func DiagnosticsListRecoveryHint(err error) string {
	failure, ok := errors.AsType[diagnosticsListNotFoundError](err)
	if !ok {
		return ""
	}
	switch failure.build {
	case diagnosticsBuildExists:
		return "The build exists but has no " + failure.data + ". Apple reports " + failure.reports + " only for App Store builds after a few days of significant usage. Read the build's TestFlight crash reports with asc testflight crashes list --app APP_ID --build-id BUILD_ID, or the metrics of the app's App Store versions with asc performance metrics list --app APP_ID."
	case diagnosticsBuildMissing:
		return "--build-id takes the build's ID, not its build number. " + failure.missingBuild
	}
	return "Verify the build with asc builds info --build-id BUILD_ID. An existing build may have no " + failure.data + "."
}

// diagnosticsListFetchError answers Apple's 404 for a build's diagnostic
// signatures, which Apple returns both for an unknown build and for a build
// without diagnostic data, by reading the build's app to say which one it is.
func diagnosticsListFetchError(ctx context.Context, client *asc.Client, buildID string, err error) error {
	return buildDataNotFoundError(ctx, client, "performance diagnostics list", "diagnostic data", "diagnostics", diagnosticsMissingBuildHint, buildID, err)
}

const (
	diagnosticsMissingBuildHint = "Find it with asc builds list --app APP_ID --paginate --output json and pass the matching build's data[].id, or select the build with --app APP_ID --build-number BUILD_NUMBER --platform PLATFORM."
	metricsMissingBuildHint     = "Find it with asc builds list --app APP_ID --output json and pass the matching build's data[].id."
)

// buildDataNotFoundError answers Apple's 404 for data read under a build by
// reading the build's app: it says whether the build or only its data is
// missing, and names the app for the reads that may have data instead. An
// empty command leaves the error unprefixed for a caller that prefixes it.
func buildDataNotFoundError(ctx context.Context, client *asc.Client, command, data, reports, missingBuild, buildID string, err error) error {
	if command != "" {
		err = fmt.Errorf("%s: failed to fetch: %w", command, err)
	}
	if !asc.IsNotFound(err) {
		return err
	}
	build := diagnosticsBuildUnknown
	parameter := ""
	hint := fmt.Sprintf("The build may exist without %s: Apple reports %s for App Store versions only after a few days of significant usage. Check that the build exists with `asc builds info --build-id %q`.", data, reports, buildID)
	if app, lookupErr := client.GetBuildApp(ctx, buildID); lookupErr == nil {
		build = diagnosticsBuildExists
		hint = fmt.Sprintf("Build %q exists, but App Store Connect has no %s for it: Apple reports %s only for App Store builds after a few days of significant usage, so retrying now will not help. Read the build's TestFlight crash reports with `asc testflight crashes list --app %q --build-id %q`, or the metrics of the app's App Store versions with `asc performance metrics list --app %q`.", buildID, data, reports, app.Data.ID, buildID, app.Data.ID)
	} else if asc.IsNotFound(lookupErr) {
		build = diagnosticsBuildMissing
		parameter = "--build-id"
		hint = fmt.Sprintf("No build has ID %q. --build-id takes the build's ID, not its build number. %s", buildID, missingBuild)
	}
	return shared.WithDiagnostic(&shared.HintedError{
		Err:  diagnosticsListNotFoundError{error: err, build: build, data: data, reports: reports, missingBuild: missingBuild},
		Hint: hint,
	}, shared.DiagnosticResourceNotFound, parameter)
}

func validateDiagnosticSignaturesCursor(next, buildID string) error {
	next = strings.TrimSpace(next)
	if next == "" {
		return nil
	}
	if err := shared.ValidateNextURL(next); err != nil {
		return err
	}
	parsed, err := url.Parse(next)
	if err != nil {
		return err
	}
	path, hasPrefix := strings.CutPrefix(parsed.Path, "/v1/builds/")
	cursorBuildID, hasSuffix := strings.CutSuffix(path, "/diagnosticSignatures")
	if _, err := asc.ValidateResourcePathSegment(cursorBuildID); !hasPrefix || !hasSuffix || err != nil {
		return errors.New("--next must point to a build's diagnostic signatures")
	}
	if buildID != cursorBuildID {
		return errors.New("--build-id must match the build in --next")
	}
	return nil
}

func newPerformanceDiagnosticsGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("diagnostics view", flag.ExitOnError)

	signatureID := fs.String("id", "", "Diagnostic signature ID")
	limit := fs.Int("limit", 0, "Limit number of logs (max 200)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc performance diagnostics view --id \"SIGNATURE_ID\"",
		ShortHelp:  "View diagnostic logs for a signature.",
		LongHelp: `View diagnostic logs for a signature.

Examples:
  asc performance diagnostics view --id "SIGNATURE_ID"
  asc performance diagnostics view --id "SIGNATURE_ID" --limit 50`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "performance diagnostics view", 200); err != nil {
				return err
			}
			trimmedID := strings.TrimSpace(*signatureID)
			if trimmedID == "" {
				return d.RequiredFlag("--id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("performance diagnostics view: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetDiagnosticSignatureLogs(requestCtx, trimmedID, asc.Limit[asc.DiagnosticLogsOption](*limit))
			if err != nil {
				return fmt.Errorf("performance diagnostics view: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

var diagnosticSignatureTypes = map[string]struct{}{
	string(asc.DiagnosticSignatureTypeDiskWrites): {},
	string(asc.DiagnosticSignatureTypeHangs):      {},
	string(asc.DiagnosticSignatureTypeLaunches):   {},
}

func diagnosticSignatureTypeList() []string {
	return []string{
		string(asc.DiagnosticSignatureTypeDiskWrites),
		string(asc.DiagnosticSignatureTypeHangs),
		string(asc.DiagnosticSignatureTypeLaunches),
	}
}

func normalizeDiagnosticSignatureTypes(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	if len(values) > 1 {
		return nil, errors.New("--diagnostic-type accepts one type; leave it out for every type, or run a separate request for each type")
	}
	for _, value := range values {
		if _, ok := diagnosticSignatureTypes[value]; !ok {
			return nil, fmt.Errorf("--diagnostic-type must be one of: %s", strings.Join(diagnosticSignatureTypeList(), ", "))
		}
	}
	return values, nil
}

func diagnosticSignatureFieldList() []string {
	return []string{
		"diagnosticType",
		"signature",
		"weight",
		"insight",
		"logs",
	}
}

func normalizeDiagnosticSignatureFields(value string) ([]string, error) {
	fields := shared.SplitCSV(value)
	if len(fields) == 0 {
		return nil, nil
	}

	allowed := map[string]struct{}{}
	for _, field := range diagnosticSignatureFieldList() {
		allowed[field] = struct{}{}
	}
	for _, field := range fields {
		if _, ok := allowed[field]; !ok {
			return nil, fmt.Errorf("--fields must be one of: %s", strings.Join(diagnosticSignatureFieldList(), ", "))
		}
	}

	return fields, nil
}
