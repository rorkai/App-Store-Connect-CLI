package testflight

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newBetaTestersAppsCommand returns the beta-testers apps command group built on d.
func newBetaTestersAppsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "apps",
		ShortUsage: "asc testflight beta-testers apps <subcommand> [flags]",
		ShortHelp:  "List apps for a beta tester.",
		LongHelp: `List apps for a beta tester.

Examples:
  asc testflight beta-testers apps list --tester-id "TESTER_ID"`,
	},
		newBetaTestersAppsListCommand(d),
	)
}

// newBetaTestersAppsListCommand returns the beta-testers apps list subcommand built on d.
func newBetaTestersAppsListCommand(d *shared.Deps) *ffcli.Command {
	return newBetaTestersRelatedListCommand(d, "apps", "apps", func(ctx context.Context, client *asc.Client, testerID string, limit int, next string) (asc.PaginatedResponse, error) {
		return client.GetBetaTesterApps(ctx, testerID, asc.Limit[asc.BetaTesterAppsOption](limit), asc.NextURL[asc.BetaTesterAppsOption](next))
	})
}

// newBetaTestersBetaGroupsCommand returns the beta-testers beta-groups command group built on d.
func newBetaTestersBetaGroupsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "beta-groups",
		ShortUsage: "asc testflight beta-testers beta-groups <subcommand> [flags]",
		ShortHelp:  "List beta groups for a beta tester.",
		LongHelp: `List beta groups for a beta tester.

Examples:
  asc testflight beta-testers beta-groups list --tester-id "TESTER_ID"`,
	},
		newBetaTestersBetaGroupsListCommand(d),
	)
}

// newBetaTestersBetaGroupsListCommand returns the beta-testers beta-groups list subcommand built on d.
func newBetaTestersBetaGroupsListCommand(d *shared.Deps) *ffcli.Command {
	return newBetaTestersRelatedListCommand(d, "beta-groups", "beta groups", func(ctx context.Context, client *asc.Client, testerID string, limit int, next string) (asc.PaginatedResponse, error) {
		return client.GetBetaTesterBetaGroups(ctx, testerID, asc.Limit[asc.BetaTesterBetaGroupsOption](limit), asc.NextURL[asc.BetaTesterBetaGroupsOption](next))
	})
}

// newBetaTestersBuildsCommand returns the beta-testers builds command group built on d.
func newBetaTestersBuildsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "builds",
		ShortUsage: "asc testflight beta-testers builds <subcommand> [flags]",
		ShortHelp:  "List builds for a beta tester.",
		LongHelp: `List builds for a beta tester.

Examples:
  asc testflight beta-testers builds list --tester-id "TESTER_ID"`,
	},
		newBetaTestersBuildsListCommand(d),
	)
}

// newBetaTestersBuildsListCommand returns the beta-testers builds list subcommand built on d.
func newBetaTestersBuildsListCommand(d *shared.Deps) *ffcli.Command {
	return newBetaTestersRelatedListCommand(d, "builds", "builds", func(ctx context.Context, client *asc.Client, testerID string, limit int, next string) (asc.PaginatedResponse, error) {
		return client.GetBetaTesterBuilds(ctx, testerID, asc.Limit[asc.BetaTesterBuildsOption](limit), asc.NextURL[asc.BetaTesterBuildsOption](next))
	})
}

func newBetaTestersRelatedListCommand(d *shared.Deps, name, noun string, fetch func(ctx context.Context, client *asc.Client, testerID string, limit int, next string) (asc.PaginatedResponse, error)) *ffcli.Command {
	fs := d.NewFlagSet(name+" list", flag.ExitOnError)

	testerID := shared.BindResourceIDFlag(fs, "tester-id", "betaTesters", "Beta tester ID")
	aliasID := shared.BindResourceIDFlag(fs, "id", "betaTesters", "Beta tester ID (alias of --tester-id)")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	cmdPath := "testflight beta-testers " + name + " list"
	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc " + cmdPath + " [flags]",
		ShortHelp:  "List " + noun + " for a beta tester.",
		LongHelp: fmt.Sprintf(`List %[2]s for a beta tester.

Examples:
  asc %[1]s --tester-id "TESTER_ID"
  asc %[1]s --tester-id "TESTER_ID" --paginate`, cmdPath, noun),
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, cmdPath, 200); err != nil {
				return err
			}

			testerValue := strings.TrimSpace(*testerID)
			aliasValue := strings.TrimSpace(*aliasID)
			if testerValue == "" {
				testerValue = aliasValue
			} else if aliasValue != "" && aliasValue != testerValue {
				return shared.WithDiagnostic(
					d.UsageErrorCtx(ctx, cmdPath+": --tester-id and --id must match"),
					shared.DiagnosticConflictingInput,
					"",
				)
			}
			if testerValue == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--tester-id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", cmdPath, err)
			}

			requestCtx, cancel := d.ReadSequenceTimeout(ctx)
			defer cancel()

			if *paginate {
				if testerValue == "" {
					return d.RequiredFlag("--tester-id")
				}
				resp, err := d.PaginateWithSpinner(
					requestCtx,
					func(ctx context.Context) (asc.PaginatedResponse, error) {
						return fetch(ctx, client, testerValue, 200, *next)
					},
					func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						return fetch(ctx, client, testerValue, 0, nextURL)
					},
				)
				if err != nil {
					return fmt.Errorf("%s: %w", cmdPath, err)
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := fetch(requestCtx, client, testerValue, *limit, *next)
			if err != nil {
				return fmt.Errorf("%s: failed to fetch: %w", cmdPath, err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}
