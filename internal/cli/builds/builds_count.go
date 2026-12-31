package builds

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newBuildsCountCommand returns the builds count subcommand.
func newBuildsCountCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("count", flag.ExitOnError)

	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID, bundle ID, or exact app name (required, or ASC_APP_ID env)")
	version := fs.String("version", "", "Filter by marketing version string (CFBundleShortVersionString)")
	buildNumber := fs.String("build-number", "", "Filter by build number (CFBundleVersion)")
	platform := fs.String("platform", "", "Filter by platform: IOS, MAC_OS, TV_OS, VISION_OS")
	processingState := fs.String("processing-state", "", "Filter by processing state: VALID, PROCESSING, FAILED, INVALID, or all")
	betaReviewState := fs.String("beta-review-state", "", "Filter by beta app review state, comma-separated ("+strings.Join(buildsListBetaReviewStates, ", ")+")")
	groups := bindBuildsGroupFilterFlag(fs)
	excludeExpired := fs.Bool("exclude-expired", false, "Exclude expired builds")
	notExpired := fs.Bool("not-expired", false, "Alias for --exclude-expired")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "count",
		ShortUsage: "asc builds count [flags]",
		ShortHelp:  "Count total builds for an app in App Store Connect.",
		LongHelp: `Count the total number of builds for an app in App Store Connect.

Prefers meta.paging.total from the API response, so most counts finish in a
single request with limit=1. If App Store Connect omits the total, falls back
to paginating and counting the matching builds.

Supports the same filters as "asc builds list" so you can count builds
matching specific criteria without fetching them all.

Examples:
  asc builds count --app "123456789"
  asc builds count --app "123456789" --version "2.1.0"
  asc builds count --app "123456789" --build-number "42"
  asc builds count --app "123456789" --platform IOS
  asc builds count --app "123456789" --processing-state VALID
  asc builds count --app "123456789" --processing-state all
  asc builds count --app "123456789" --beta-review-state "WAITING_FOR_REVIEW,IN_REVIEW"
  asc builds count --app "123456789" --group "External Testers"
  asc builds count --app "123456789" --exclude-expired
  asc builds count --app "123456789" --version "2.1.0" --platform IOS --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RejectBlankFlags(fs, "group"); err != nil {
				return err
			}

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)\n\n")
				return shared.MissingRequiredUsageError("--app")
			}

			platformValue := ""
			if strings.TrimSpace(*platform) != "" {
				normalizedPlatform, err := shared.NormalizePlatform("--platform", *platform)
				if err != nil {
					return d.UsageErr(err)
				}
				platformValue = string(normalizedPlatform)
			}

			buildNumberValue := strings.TrimSpace(*buildNumber)
			processingStateValues, err := normalizeBuildProcessingStateFilter(d, *processingState)
			if err != nil {
				return err
			}

			betaReviewStateValues, err := normalizeBuildsListBetaReviewStates(d, *betaReviewState)
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("builds count: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, d.ResolveAppSelector(*appID))
			if err != nil {
				return fmt.Errorf("builds count: %w", err)
			}

			groupIDs, err := resolveBuildsGroupFilter(requestCtx, client, resolvedAppID, groups.String())
			if err != nil {
				return fmt.Errorf("builds count: %w", err)
			}

			// Resolve pre-release version IDs when filtering by marketing version,
			// matching the same lookup used in builds list.
			var preReleaseVersionIDs []string
			versionValue := strings.TrimSpace(*version)
			if versionValue != "" {
				preReleaseVersionIDs, err = d.FindPreReleaseVersionIDs(requestCtx, client, resolvedAppID, versionValue, platformValue)
				if err != nil {
					return fmt.Errorf("builds count: %w", err)
				}
				if len(preReleaseVersionIDs) == 0 {
					result := &asc.BuildsCountResult{AppID: resolvedAppID, Total: 0}
					return d.PrintOutput(result, *output.Output, *output.Pretty)
				}
			}

			filterOpts := []asc.BuildsOption{}
			if buildNumberValue != "" {
				filterOpts = append(filterOpts, asc.WithBuildsBuildNumber(buildNumberValue))
			}
			if platformValue != "" {
				filterOpts = append(filterOpts, asc.WithBuildsPreReleaseVersionPlatforms([]string{platformValue}))
			}
			if len(processingStateValues) > 0 {
				filterOpts = append(filterOpts, asc.WithBuildsProcessingStates(processingStateValues))
			}
			if len(betaReviewStateValues) > 0 {
				filterOpts = append(filterOpts, asc.WithBuildsBetaReviewStates(betaReviewStateValues))
			}
			if len(groupIDs) > 0 {
				filterOpts = append(filterOpts, asc.WithBuildsBetaGroups(groupIDs))
			}
			if *excludeExpired || *notExpired {
				filterOpts = append(filterOpts, asc.WithBuildsExpired(false))
			}
			if len(preReleaseVersionIDs) > 0 {
				filterOpts = append(filterOpts, asc.WithBuildsPreReleaseVersions(preReleaseVersionIDs))
			}

			// Request only 1 item first — if ASC includes meta.paging.total, we can
			// answer in a single fast request regardless of app size.
			probeOpts := append([]asc.BuildsOption{asc.Limit[asc.BuildsOption](1)}, filterOpts...)
			resp, err := client.GetBuilds(requestCtx, resolvedAppID, probeOpts...)
			if err != nil {
				return fmt.Errorf("builds count: failed to fetch: %w", err)
			}

			total, ok := asc.ParsePagingTotalOK(resp.Meta)
			if ok {
				result := &asc.BuildsCountResult{AppID: resolvedAppID, Total: total}
				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}

			// Some ASC responses omit paging.total. Fall back to paginating and
			// counting matching pages incrementally instead of failing.
			paginateOpts := append([]asc.BuildsOption{asc.Limit[asc.BuildsOption](200)}, filterOpts...)
			total, err = countBuildsViaPagination(
				requestCtx,
				d,
				func(ctx context.Context) (asc.PaginatedResponse, error) {
					return client.GetBuilds(ctx, resolvedAppID, paginateOpts...)
				},
				func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetBuilds(ctx, resolvedAppID, asc.NextURL[asc.BuildsOption](nextURL))
				},
			)
			if err != nil {
				return fmt.Errorf("builds count: failed to count via pagination: %w", err)
			}

			result := &asc.BuildsCountResult{AppID: resolvedAppID, Total: total}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func countBuildsViaPagination(
	ctx context.Context,
	d *shared.Deps,
	fetch shared.FetchFunc,
	next asc.PaginateFunc,
) (int, error) {
	total := 0
	err := d.WithSpinner("", func() error {
		firstPage, err := fetch(ctx)
		if err != nil {
			return err
		}

		return asc.PaginateEach(ctx, firstPage, next, func(page asc.PaginatedResponse) error {
			builds, ok := page.(*asc.BuildsResponse)
			if !ok {
				return fmt.Errorf("unexpected pagination response type %T", page)
			}
			total += len(builds.Data)
			return nil
		})
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}
