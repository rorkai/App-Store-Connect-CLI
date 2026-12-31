package builds

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type buildExpireCandidate struct {
	resource   asc.Resource[asc.BuildAttributes]
	uploadedAt time.Time
	ageDays    int
}

// newBuildsExpireAllCommand returns a command to batch expire builds.
func newBuildsExpireAllCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("builds expire-all", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID or bundle ID (required, or ASC_APP_ID env)")
	version := fs.String("version", "", "Only consider builds of this marketing version (CFBundleShortVersionString)")
	platform := fs.String("platform", "", "Only consider builds of this platform: IOS, MAC_OS, TV_OS, VISION_OS")
	olderThan := fs.String("older-than", "", "Expire builds older than duration (e.g., 90d, 2w, 30d) or date (YYYY-MM-DD)")
	keepLatest := fs.Int("keep-latest", 0, "Keep the N most recent builds")
	dryRun := fs.Bool("dry-run", false, "Preview builds that would be expired without expiring")
	confirm := fs.Bool("confirm", false, "Confirm expiration (required unless --dry-run)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "expire-all",
		ShortUsage: "asc builds expire-all [flags]",
		ShortHelp:  "Expire multiple TestFlight builds for an app.",
		LongHelp: `Expire multiple TestFlight builds for an app.

Use --older-than to expire builds older than a duration or date, and optionally
--keep-latest to preserve recent builds. Use --dry-run to preview without
expiring. Either --older-than or --keep-latest is always required.

Use --version to restrict the candidate set to one marketing version
(CFBundleShortVersionString). It only narrows candidates and never expires
anything on its own, so it must still be combined with --older-than or
--keep-latest. Builds of other versions are left untouched, and an empty
--version or --older-than is rejected.

Candidates are ordered newest first by uploaded date, so --keep-latest N
preserves the N most recently uploaded candidates, and it is applied after the
--version filter. It counts the builds of all platforms together: for an app
with iOS and macOS builds, --keep-latest 1 keeps one build in total. Use
--platform to consider the builds of one platform only.

Examples:
  asc builds expire-all --app "123456789" --older-than 90d --dry-run
  asc builds expire-all --app "123456789" --older-than 30d --confirm
  asc builds expire-all --app "123456789" --keep-latest 5 --confirm
  asc builds expire-all --app "123456789" --version "1.2.3" --keep-latest 1 --confirm
  asc builds expire-all --app "123456789" --version "1.2.3" --older-than 30d --confirm
  asc builds expire-all --app "123456789" --platform MAC_OS --keep-latest 1 --confirm
  asc builds expire-all --app "123456789" --older-than "2025-01-01" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)\n\n")
				return shared.MissingRequiredUsageError("--app")
			}
			if err := shared.RequireSingleFilterValue("--app", resolvedAppID); err != nil {
				return d.UsageErr(fmt.Errorf("builds expire-all: %w", err))
			}

			versionValue := strings.TrimSpace(*version)
			if versionValue == "" && shared.FlagProvided(fs, "version") {
				return d.InvalidUsageErrorf("builds expire-all: --version must not be empty")
			}

			platformValue := ""
			if shared.FlagProvided(fs, "platform") {
				normalized, err := shared.NormalizePlatform("--platform", *platform)
				if err != nil {
					return d.UsageErr(fmt.Errorf("builds expire-all: %w", err))
				}
				platformValue = string(normalized)
			}

			olderThanValue := strings.TrimSpace(*olderThan)
			if olderThanValue == "" && shared.FlagProvided(fs, "older-than") {
				return d.InvalidUsageErrorf("builds expire-all: --older-than must not be empty")
			}
			if olderThanValue == "" && *keepLatest == 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --older-than or --keep-latest is required")
				return shared.MissingRequiredUsageError("")
			}
			if *keepLatest < 0 {
				return d.InvalidUsageError("builds expire-all: --keep-latest must be greater than or equal to 0")
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}

			now := d.Now().UTC()
			var olderThanThreshold time.Time
			if olderThanValue != "" {
				threshold, err := parseOlderThanThreshold(olderThanValue, now)
				if err != nil {
					return d.UsageErr(fmt.Errorf("builds expire-all: %w", err))
				}
				olderThanThreshold = threshold
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("builds expire-all: %w", err)
			}
			lookupCtx, lookupCancel := d.Timeout(ctx)
			resolvedAppID, err = shared.ResolveAppBundleIDSelector(lookupCtx, client, resolvedAppID)
			lookupCancel()
			if err != nil {
				return fmt.Errorf("builds expire-all: %w", err)
			}

			// Marketing version lives on the related pre-release version, so the
			// candidate set is narrowed with the same lookup "builds list" uses.
			filterOpts := []asc.BuildsOption{}
			versionMatchedNoTrain := false
			if versionValue != "" {
				lookupCtx, lookupCancel := d.Timeout(ctx)
				preReleaseVersionIDs, lookupErr := d.FindPreReleaseVersionIDs(lookupCtx, client, resolvedAppID, versionValue, platformValue)
				lookupCancel()
				if lookupErr != nil {
					return fmt.Errorf("builds expire-all: %w", lookupErr)
				}
				if len(preReleaseVersionIDs) == 0 {
					versionMatchedNoTrain = true
				} else {
					filterOpts = append(filterOpts, asc.WithBuildsPreReleaseVersions(preReleaseVersionIDs))
				}
			}
			if platformValue != "" {
				filterOpts = append(filterOpts, asc.WithBuildsPreReleaseVersionPlatforms([]string{platformValue}))
			}

			var fetchedBuilds []asc.Resource[asc.BuildAttributes]
			if !versionMatchedNoTrain {
				fetchedBuilds, err = fetchBuildExpireAllCandidates(ctx, d, client, resolvedAppID, filterOpts)
				if err != nil {
					return err
				}
			}

			candidates := make([]buildExpireCandidate, 0, len(fetchedBuilds))
			skippedExpired := 0
			skippedInvalid := 0
			for _, item := range fetchedBuilds {
				if item.Attributes.Expired {
					skippedExpired++
					continue
				}
				uploadedAt, err := shared.ParseBuildTimestamp(item.Attributes.UploadedDate)
				if err != nil {
					skippedInvalid++
					fmt.Fprintf(d.IO.ErrOut, "Warning: build %s has invalid uploadedDate %q: %v\n", item.ID, item.Attributes.UploadedDate, err)
					continue
				}
				ageDays := max(int(now.Sub(uploadedAt).Hours()/24), 0)
				candidates = append(candidates, buildExpireCandidate{
					resource:   item,
					uploadedAt: uploadedAt,
					ageDays:    ageDays,
				})
			}

			sort.Slice(candidates, func(i, j int) bool {
				return candidates[i].uploadedAt.After(candidates[j].uploadedAt)
			})

			if *keepLatest > 0 {
				if *keepLatest >= len(candidates) {
					candidates = nil
				} else {
					candidates = candidates[*keepLatest:]
				}
			}

			if olderThanValue != "" {
				filtered := candidates[:0]
				for _, candidate := range candidates {
					if candidate.uploadedAt.Before(olderThanThreshold) {
						filtered = append(filtered, candidate)
					}
				}
				candidates = filtered
			}

			items := make([]asc.BuildExpireAllItem, 0, len(candidates))
			failures := make([]asc.BuildExpireAllFailure, 0)
			var firstErr, refused error
			expiredCount := 0

			for _, candidate := range candidates {
				item := buildExpireAllItem(candidate)
				if *dryRun {
					items = append(items, item)
					continue
				}

				requestCtx, cancel := d.Timeout(ctx)
				_, expireErr := client.ExpireBuild(requestCtx, candidate.resource.ID)
				cancel()
				if expireErr != nil {
					if firstErr == nil {
						firstErr = expireErr
					}
					refused = shared.KeepReadOnlyRefusal(refused, expireErr)
					failures = append(failures, asc.BuildExpireAllFailure{
						ID:    candidate.resource.ID,
						Error: expireErr.Error(),
					})
					continue
				}

				expiredCount++
				expired := true
				item.Expired = &expired
				items = append(items, item)
			}

			var versionPtr *string
			if versionValue != "" {
				versionPtr = &versionValue
			}

			var olderThanPtr *string
			if olderThanValue != "" {
				olderThanPtr = &olderThanValue
			}

			var keepLatestPtr *int
			if *keepLatest > 0 {
				keepLatestValue := *keepLatest
				keepLatestPtr = &keepLatestValue
			}

			var skippedExpiredPtr *int
			if skippedExpired > 0 {
				skippedExpiredValue := skippedExpired
				skippedExpiredPtr = &skippedExpiredValue
			}

			var skippedInvalidPtr *int
			if skippedInvalid > 0 {
				skippedInvalidValue := skippedInvalid
				skippedInvalidPtr = &skippedInvalidValue
			}

			result := &asc.BuildExpireAllResult{
				DryRun:              *dryRun,
				AppID:               resolvedAppID,
				Version:             versionPtr,
				Platform:            platformValue,
				OlderThan:           olderThanPtr,
				KeepLatest:          keepLatestPtr,
				SelectedCount:       len(candidates),
				ExpiredCount:        expiredCount,
				SkippedExpiredCount: skippedExpiredPtr,
				SkippedInvalidCount: skippedInvalidPtr,
				Builds:              items,
				Failures:            failures,
			}

			if err := d.PrintOutput(result, *output.Output, *output.Pretty); err != nil {
				return err
			}

			if len(failures) > 0 {
				return shared.NewBatchWriteError(fmt.Sprintf("builds expire-all: %d builds failed to expire", len(failures)), cmp.Or(refused, firstErr))
			}

			return nil
		},
	}
}

// fetchBuildExpireAllCandidates returns every build matching filterOpts, newest
// uploaded first, so selection and --keep-latest operate on the same ordering.
func fetchBuildExpireAllCandidates(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	appID string,
	filterOpts []asc.BuildsOption,
) ([]asc.Resource[asc.BuildAttributes], error) {
	opts := append([]asc.BuildsOption{
		asc.Limit[asc.BuildsOption](200),
		asc.WithBuildsSort("-uploadedDate"),
	}, filterOpts...)

	firstPageCtx, firstPageCancel := d.Timeout(ctx)
	firstPage, err := client.GetBuilds(firstPageCtx, appID, opts...)
	firstPageCancel()
	if err != nil {
		return nil, fmt.Errorf("builds expire-all: failed to fetch: %w", err)
	}

	allPages, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		return client.GetBuilds(requestCtx, appID, asc.NextURL[asc.BuildsOption](nextURL))
	})
	if err != nil {
		return nil, fmt.Errorf("builds expire-all: %w", err)
	}

	builds, ok := allPages.(*asc.BuildsResponse)
	if !ok {
		return nil, fmt.Errorf("builds expire-all: unexpected response type")
	}

	return builds.Data, nil
}

func buildExpireAllItem(candidate buildExpireCandidate) asc.BuildExpireAllItem {
	return asc.BuildExpireAllItem{
		ID:           candidate.resource.ID,
		Version:      candidate.resource.Attributes.Version,
		UploadedDate: candidate.resource.Attributes.UploadedDate,
		AgeDays:      candidate.ageDays,
	}
}

func parseOlderThanThreshold(value string, now time.Time) (time.Time, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return time.Time{}, fmt.Errorf("--older-than must not be empty")
	}
	if parsed, err := time.Parse("2006-01-02", trimmed); err == nil {
		return parsed, nil
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed, nil
	}
	duration, err := parseOlderThanDuration(trimmed)
	if err != nil {
		return time.Time{}, err
	}
	return now.Add(-duration), nil
}

func parseOlderThanDuration(value string) (time.Duration, error) {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == "" {
		return 0, fmt.Errorf("--older-than must not be empty")
	}
	if len(trimmed) < 2 {
		return 0, fmt.Errorf("--older-than must be a duration like 90d, 2w, or 3m")
	}
	unit := trimmed[len(trimmed)-1]
	number := strings.TrimSpace(trimmed[:len(trimmed)-1])
	if number == "" {
		return 0, fmt.Errorf("--older-than must be a duration like 90d, 2w, or 3m")
	}
	valueInt, err := strconv.Atoi(number)
	if err != nil || valueInt <= 0 {
		return 0, fmt.Errorf("--older-than must be a duration like 90d, 2w, or 3m")
	}

	var unitDays int
	switch unit {
	case 'd':
		unitDays = 1
	case 'w':
		unitDays = 7
	case 'm':
		unitDays = 30
	default:
		return 0, fmt.Errorf("--older-than must be a duration like 90d, 2w, or 3m")
	}

	// Reject values that would overflow time.Duration and wrap negative,
	// which would move the threshold into the future and match every build.
	const maxDays = int64(math.MaxInt64 / int64(24*time.Hour))
	if int64(valueInt) > maxDays/int64(unitDays) {
		return 0, fmt.Errorf("--older-than duration is too large")
	}
	return time.Duration(valueInt) * time.Duration(unitDays) * 24 * time.Hour, nil
}
