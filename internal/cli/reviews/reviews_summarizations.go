package reviews

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newReviewsSummarizationsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("summarizations", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	selector := func(name, usage string, csv bool) *string {
		var value string
		bindTrackedReviewStringFlag(fs, name, &value, new(bool), "", csv, usage)
		return &value
	}
	platform := selector("platform", "Filter by one platform: "+strings.Join(reviewSummarizationPlatformList(), ", "), false)
	territory := selector("territory", "Filter by one App Store territory (e.g., US or USA)", false)
	fields := selector("fields", "Fields to include: "+strings.Join(reviewSummarizationFieldsList(), ", "), true)
	territoryFields := selector("territory-fields", "Territory fields to include, comma-separated", true)
	include := selector("include", "Include related resources (e.g., territory), comma-separated", true)
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "summarizations",
		ShortUsage: "asc reviews summarizations (--app APP_ID --platform PLATFORM | --next URL) [flags]",
		ShortHelp:  "List App Store review summarizations.",
		LongHelp: `List App Store review summarizations for an app.

Examples:
  asc reviews summarizations --app "APP_ID" --platform IOS
  asc reviews summarizations --app "APP_ID" --platform IOS --territory USA
  asc reviews summarizations --app "APP_ID" --platform IOS --limit 50
  asc reviews summarizations --next "<links.next>"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "reviews summarizations", 200, "platform", "territory", "fields", "territory-fields", "include", "limit"); err != nil {
				return err
			}
			nextValue := strings.TrimSpace(*next)

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" && nextValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}
			if nextValue != "" {
				resolvedAppID = ""
			}

			fieldsValue, err := normalizeReviewSummarizationFields(*fields)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErrorf("reviews summarizations: %v", err), shared.DiagnosticInvalidInput, "--fields")
			}

			platformValues, err := shared.NormalizeAppStoreVersionPlatforms(shared.SplitCSVUpper(*platform))
			if err != nil {
				return shared.WithDiagnostic(d.UsageErrorf("reviews summarizations: %v", err), shared.DiagnosticInvalidInput, "--platform")
			}
			platformValues = slices.Compact(platformValues)
			if len(platformValues) == 0 && nextValue == "" {
				return d.RequiredFlag("--platform")
			}
			if len(platformValues) > 1 {
				return shared.WithDiagnostic(d.UsageError("reviews summarizations: pass one platform per request with --platform"), shared.DiagnosticInvalidInput, "--platform")
			}
			territoryValues := shared.SplitCSVUpper(*territory)
			for i, code := range territoryValues {
				id, err := ascterritory.Normalize(code)
				if err != nil {
					return shared.WithDiagnostic(d.UsageError("reviews summarizations: pass a valid App Store territory with --territory (e.g., USA)"), shared.DiagnosticInvalidInput, "--territory")
				}
				territoryValues[i] = id
			}
			territoryValues = slices.Compact(territoryValues)
			if shared.FlagProvided(fs, "territory") && len(territoryValues) != 1 {
				return shared.WithDiagnostic(d.UsageError("reviews summarizations: pass one territory per request with --territory"), shared.DiagnosticInvalidInput, "--territory")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("reviews summarizations: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.CustomerReviewSummarizationsOption{
				asc.WithCustomerReviewSummarizationsPlatforms(platformValues),
				asc.WithCustomerReviewSummarizationsTerritories(territoryValues),
				asc.WithCustomerReviewSummarizationsFields(fieldsValue),
				asc.WithCustomerReviewSummarizationsTerritoryFields(shared.SplitCSV(*territoryFields)),
				asc.WithCustomerReviewSummarizationsInclude(shared.SplitCSV(*include)),
				asc.Limit[asc.CustomerReviewSummarizationsOption](*limit),
				asc.NextURL[asc.CustomerReviewSummarizationsOption](*next),
			}

			if *paginate {
				paginateOpts := opts
				if nextValue == "" {
					paginateOpts = append(paginateOpts, asc.Limit[asc.CustomerReviewSummarizationsOption](200))
				}
				summaries, err := d.PaginateWithSpinner(
					requestCtx,
					func(ctx context.Context) (asc.PaginatedResponse, error) {
						return client.GetCustomerReviewSummarizations(ctx, resolvedAppID, paginateOpts...)
					},
					func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						return client.GetCustomerReviewSummarizations(ctx, "", asc.NextURL[asc.CustomerReviewSummarizationsOption](nextURL))
					},
				)
				if err != nil {
					return fmt.Errorf("reviews summarizations: %w", err)
				}
				return d.PrintOutput(summaries, *output.Output, *output.Pretty)
			}

			resp, err := client.GetCustomerReviewSummarizations(requestCtx, resolvedAppID, opts...)
			if err != nil {
				return fmt.Errorf("reviews summarizations: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func reviewSummarizationFieldsList() []string {
	return []string{"createdDate", "locale", "platform", "text"}
}

func reviewSummarizationPlatformList() []string {
	return []string{"IOS", "MAC_OS", "TV_OS", "VISION_OS"}
}

func normalizeReviewSummarizationFields(value string) ([]string, error) {
	values := shared.SplitCSV(value)
	if len(values) == 0 {
		return nil, nil
	}
	allowed := map[string]struct{}{
		"createdDate": {},
		"locale":      {},
		"platform":    {},
		"text":        {},
	}
	for _, field := range values {
		if _, ok := allowed[field]; !ok {
			return nil, fmt.Errorf("--fields must be one of: %s", strings.Join(reviewSummarizationFieldsList(), ", "))
		}
	}
	return values, nil
}
