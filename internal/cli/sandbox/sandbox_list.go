package sandbox

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newSandboxListCommand returns the sandbox list subcommand built on d.
func newSandboxListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	email := fs.String("email", "", "Filter by tester email")
	territory := fs.String("territory", "", "Filter by territory (accepts alpha-2, alpha-3, or exact English country name)")
	shared.AllowBlankFlags(fs, "territory")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc sandbox list [flags]",
		ShortHelp:  "List sandbox testers.",
		LongHelp: `List sandbox testers for the App Store Connect team.

Examples:
  asc sandbox list
  asc sandbox list --email "tester@example.com"
  asc sandbox list --territory "United States"
  asc sandbox list --limit 50
  asc sandbox list --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "sandbox list", 200); err != nil {
				return err
			}
			if strings.TrimSpace(*email) != "" {
				if err := validateSandboxEmail(*email); err != nil {
					return d.UsageErr(fmt.Errorf("sandbox list: %w", err))
				}
			}
			normalizedTerritory, err := normalizeSandboxTerritoryFilter(*territory)
			if err != nil {
				return d.UsageErr(fmt.Errorf("sandbox list: %w", err))
			}

			client, err := d.Client()
			if err != nil {
				return err
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.SandboxTestersOption{
				asc.Limit[asc.SandboxTestersOption](*limit),
				asc.NextURL[asc.SandboxTestersOption](*next),
			}
			if strings.TrimSpace(*email) != "" {
				opts = append(opts, asc.WithSandboxTestersEmail(*email))
			}
			if normalizedTerritory != "" {
				opts = append(opts, asc.WithSandboxTestersTerritory(normalizedTerritory))
			}

			// Sandbox testers use a different response type - need to handle separately
			if *paginate {
				// Fetch first page with limit set for consistent pagination
				paginateOpts := append([]asc.SandboxTestersOption{asc.Limit[asc.SandboxTestersOption](200)}, opts...)
				firstPage, err := client.GetSandboxTesters(requestCtx, paginateOpts...)
				if err != nil {
					return fmt.Errorf("sandbox list: failed to fetch: %w", err)
				}

				// Fetch all remaining pages
				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					continuationOpts := append([]asc.SandboxTestersOption(nil), opts...)
					continuationOpts = append(continuationOpts, asc.NextURL[asc.SandboxTestersOption](nextURL))
					return client.GetSandboxTesters(ctx, continuationOpts...)
				})
				if err != nil {
					return fmt.Errorf("sandbox list: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetSandboxTesters(requestCtx, opts...)
			if err != nil {
				return fmt.Errorf("sandbox list: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}
