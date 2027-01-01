package builds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// ResolveBuildOptions configures how a build is resolved.
type ResolveBuildOptions struct {
	BuildID               string
	AppID                 string
	Version               string
	BuildNumber           string
	Platform              string
	Latest                bool
	ProcessingStateValues []string
	ExcludeExpired        bool
	// InferPlatform lets a command that only reads leave out Platform with
	// BuildNumber when the app has one platform. Writes must not set it.
	InferPlatform bool
}

const buildNumberRequiresPlatformMessage = "--platform is required with --build-number (IOS, MAC_OS, TV_OS, VISION_OS); find the build's platform with asc builds list --app APP_ID --build-number BUILD_NUMBER --include preReleaseVersion --output json, or pass its data[].id to --build-id"

func missingBuildNumberPlatform(d *shared.Deps) error {
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(d.MissingUsageError(buildNumberRequiresPlatformMessage), buildNumberRequiresPlatformMessage),
		shared.DiagnosticRequiredInputMissing,
		"--platform",
	)
}

// inferBuildPlatform returns the app's only platform, read from its App Store
// versions, and names it on stderr. An app with several platforms keeps the
// usage error for a missing --platform, because each can have the build number.
func inferBuildPlatform(ctx context.Context, d *shared.Deps, client *asc.Client, appID string) (string, error) {
	platforms := []string{}
	unknown := false
	firstPage, err := client.GetAppStoreVersions(ctx, appID, asc.Limit[asc.AppStoreVersionsOption](200))
	if err == nil {
		err = asc.PaginateEach(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetAppStoreVersions(ctx, appID, asc.NextURL[asc.AppStoreVersionsOption](nextURL))
		}, func(page asc.PaginatedResponse) error {
			versions, ok := page.(*asc.AppStoreVersionsResponse)
			if !ok {
				return fmt.Errorf("unexpected app store versions response type: %T", page)
			}
			for _, version := range versions.Data {
				platform, err := shared.NormalizeAppStoreVersionPlatform(string(version.Attributes.Platform))
				if err != nil {
					unknown = true
				} else if !slices.Contains(platforms, platform) {
					platforms = append(platforms, platform)
				}
			}
			return nil
		})
	}
	if err != nil {
		return "", fmt.Errorf("failed to read the app's platforms; pass --platform to skip this: %w", err)
	}
	if unknown {
		return "", missingBuildNumberPlatform(d)
	}
	switch len(platforms) {
	case 0:
		return "", missingBuildNumberPlatform(d)
	case 1:
		fmt.Fprintf(d.IO.ErrOut, "Using --platform %s, the app's only platform\n", platforms[0])
		return platforms[0], nil
	}
	fmt.Fprintf(d.IO.ErrOut, "The app has several platforms: %s\n", strings.Join(platforms, ", "))
	return "", missingBuildNumberPlatform(d)
}

// resolveBuildSelectionMaxPages bounds build-number scans when the provider
// keeps returning unique continuation links without making progress.
const resolveBuildSelectionMaxPages = 1000

type buildNumberSelectionOptions struct {
	AppID                 string
	Version               string
	BuildNumber           string
	Platform              string
	Since                 *time.Time
	ProcessingStateValues []string
	InferPlatform         bool
}

// ResolveBuild finds a build by ID, by app+build-number+platform, or by latest.
// Returns the build response or an error. Callers use this to avoid duplicating
// build lookup logic across commands (dsyms, wait, find, etc.).
func ResolveBuild(ctx context.Context, d *shared.Deps, client *asc.Client, opts ResolveBuildOptions) (*asc.BuildResponse, error) {
	if err := validateResolveBuildOptions(d, opts); err != nil {
		return nil, err
	}
	if client == nil {
		return nil, fmt.Errorf("build client is %w", inputerror.ErrRequired)
	}

	buildNumber := strings.TrimSpace(opts.BuildNumber)

	// Direct build ID.
	if opts.BuildID != "" {
		if err := requireBuildOfApp(ctx, client, opts.AppID, opts.BuildID); err != nil {
			return nil, err
		}
		resp, err := client.GetBuild(ctx, opts.BuildID)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch build %s: %w", opts.BuildID, err)
		}
		return resp, nil
	}

	// Latest mode: find the most recently uploaded build.
	if opts.Latest {
		platform := strings.TrimSpace(opts.Platform)
		if platform != "" {
			normalized, err := shared.NormalizeAppStoreVersionPlatform(platform)
			if err != nil {
				return nil, d.UsageErr(err)
			}
			platform = normalized
		}
		buildResp, err := d.ResolveLatestBuild(ctx, client, shared.LatestBuildSelectionOptions{
			AppID:                 strings.TrimSpace(opts.AppID),
			Version:               strings.TrimSpace(opts.Version),
			Platform:              platform,
			ProcessingStateValues: opts.ProcessingStateValues,
			ExcludeExpired:        opts.ExcludeExpired,
		}, false)
		if err != nil {
			if errors.Is(err, asc.ErrNotFound) {
				return nil, err
			}
			return nil, fmt.Errorf("failed to fetch latest build: %w", err)
		}
		return buildResp, nil
	}

	return resolveBuildByNumberSelection(ctx, d, client, buildNumberSelectionOptions{
		AppID:                 strings.TrimSpace(opts.AppID),
		Version:               strings.TrimSpace(opts.Version),
		BuildNumber:           buildNumber,
		Platform:              strings.TrimSpace(opts.Platform),
		ProcessingStateValues: opts.ProcessingStateValues,
		InferPlatform:         opts.InferPlatform,
	}, false)
}

// requireBuildOfApp refuses a build outside the app typed with --app. An empty
// app starts no check.
func requireBuildOfApp(ctx context.Context, client *asc.Client, app, buildID string) error {
	if app = strings.TrimSpace(app); app == "" {
		return nil
	}
	appID, err := shared.ResolveAppIDWithExactLookup(ctx, client, app)
	if err != nil {
		return err
	}
	owner, err := client.GetBuildAppRelationship(asc.WithNoRedirectReads(ctx), buildID)
	if err != nil {
		return fmt.Errorf("read the app of build %s: %w", buildID, err)
	}
	ownerID := strings.TrimSpace(owner.Data.ID)
	if owner.Data.Type != asc.ResourceTypeApps || ownerID == "" {
		return fmt.Errorf("build %q returned no owning app", buildID)
	}
	if ownerID != appID {
		return shared.WithDiagnostic(shared.NewValidationError(&shared.AppScopeMismatchError{
			Err:        fmt.Errorf("build %q belongs to app %q, not %q", buildID, ownerID, appID),
			OwnerAppID: ownerID, SelectedAppID: appID,
		}), shared.DiagnosticInvalidInput, "--build-id")
	}
	return nil
}

func validateResolveBuildOptions(d *shared.Deps, opts ResolveBuildOptions) error {
	buildID := strings.TrimSpace(opts.BuildID)
	buildNumber := strings.TrimSpace(opts.BuildNumber)
	version := strings.TrimSpace(opts.Version)
	platform := strings.TrimSpace(opts.Platform)
	appInput := strings.TrimSpace(opts.AppID)
	hasOtherSelectors := opts.Latest || buildNumber != "" || version != "" || platform != "" || len(opts.ProcessingStateValues) > 0 || opts.ExcludeExpired

	if buildID != "" && hasOtherSelectors {
		return shared.WithDiagnostic(
			shared.WithJSONRecoveryHint(
				d.InvalidUsageError("--build-id cannot be combined with --latest, --build-number, --version, --platform, --processing-state, --exclude-expired, or --not-expired"),
				"Pass --build-id BUILD_ID without --latest, --build-number, --version, --platform, --processing-state, --exclude-expired, or --not-expired, or omit --build-id to select a build with --app.",
			),
			shared.DiagnosticConflictingInput,
			"--build-id",
		)
	}
	if opts.Latest && buildNumber != "" {
		return shared.WithDiagnostic(
			shared.WithJSONRecoveryHint(
				d.InvalidUsageError("--latest and --build-number are mutually exclusive"),
				"Pass --latest for the newest build, or --build-number BUILD_NUMBER --platform PLATFORM for a specific build, not both.",
			),
			shared.DiagnosticConflictingInput,
			"--build-number",
		)
	}
	if buildID != "" {
		return nil
	}

	if d.ResolveAppID(appInput) == "" {
		return shared.WithDiagnostic(
			d.MissingUsageError("--build-id or --app is required (or set ASC_APP_ID)"),
			shared.DiagnosticRequiredInputMissing,
			"--app",
		)
	}
	if len(opts.ProcessingStateValues) > 0 && !opts.Latest {
		return shared.WithDiagnostic(
			shared.WithJSONRecoveryHint(
				d.UsageError("--processing-state requires --latest"),
				"Pass --latest with --processing-state (for example --app APP_ID --latest --processing-state PROCESSING,VALID), or omit --processing-state.",
			),
			shared.DiagnosticConflictingInput,
			"--processing-state",
		)
	}
	if opts.ExcludeExpired && !opts.Latest {
		return excludeExpiredRequiresLatestError(d)
	}
	if !opts.Latest && buildNumber == "" {
		return shared.WithDiagnostic(
			d.MissingUsageError("--build-id, --latest, or --build-number is required"),
			shared.DiagnosticRequiredInputMissing,
			"",
		)
	}
	if buildNumber != "" && platform == "" && !opts.InferPlatform {
		return missingBuildNumberPlatform(d)
	}
	if platform != "" {
		if _, err := shared.NormalizeAppStoreVersionPlatform(platform); err != nil {
			return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform")
		}
	}
	return nil
}

func resolveBuildByNumberSelection(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	opts buildNumberSelectionOptions,
	allowEmpty bool,
) (*asc.BuildResponse, error) {
	if client == nil {
		return nil, fmt.Errorf("build client is %w", inputerror.ErrRequired)
	}

	app := d.ResolveAppSelector(opts.AppID)
	if app.Value == "" {
		return nil, d.RequiredFlagError("--app", "--app is required (or set ASC_APP_ID)")
	}

	buildNumber := strings.TrimSpace(opts.BuildNumber)
	if err := shared.RequireSingleFilterValue("--build-number", buildNumber); err != nil {
		return nil, d.UsageErr(err)
	}
	version := strings.TrimSpace(opts.Version)
	platform := strings.TrimSpace(opts.Platform)
	if platform == "" && !opts.InferPlatform {
		return nil, missingBuildNumberPlatform(d)
	}
	if platform != "" {
		normalized, err := shared.NormalizeAppStoreVersionPlatform(platform)
		if err != nil {
			return nil, d.UsageErr(err)
		}
		platform = normalized
	}

	resolvedAppID, err := shared.ResolveScopedAppID(ctx, client, app)
	if err != nil {
		return nil, err
	}
	if platform == "" {
		if platform, err = inferBuildPlatform(ctx, d, client, resolvedAppID); err != nil {
			return nil, err
		}
	}

	buildOpts := []asc.BuildsOption{
		asc.WithBuildsBuildNumber(buildNumber),
		asc.WithBuildsSort("-uploadedDate"),
		asc.Limit[asc.BuildsOption](200),
	}
	if len(opts.ProcessingStateValues) > 0 {
		buildOpts = append(buildOpts, asc.WithBuildsProcessingStates(opts.ProcessingStateValues))
	}
	var preReleaseVersionIDs []string
	if version != "" {
		if opts.Since != nil {
			preReleaseVersionIDs, err = d.FindPreReleaseVersionIDsWithMaxPages(ctx, client, resolvedAppID, version, platform, resolveBuildSelectionMaxPages)
		} else {
			preReleaseVersionIDs, err = d.FindPreReleaseVersionIDs(ctx, client, resolvedAppID, version, platform)
		}
		if err != nil {
			return nil, err
		}
		if len(preReleaseVersionIDs) == 0 {
			if allowEmpty {
				return nil, nil
			}
			return nil, withBuildNumberMatches(ctx, client, resolvedAppID, buildNumber, noBuildFoundForBuildNumber(resolvedAppID, buildNumber, version, platform))
		}
		buildOpts = append(buildOpts, asc.WithBuildsPreReleaseVersions(preReleaseVersionIDs))
	} else if platform != "" {
		buildOpts = append(buildOpts, asc.WithBuildsPreReleaseVersionPlatforms([]string{platform}))
	}
	expectedQuery := buildSelectionContinuationQuery(resolvedAppID, buildNumber, platform, preReleaseVersionIDs)

	if opts.Since != nil {
		return resolveBuildByNumberSelectionSince(
			ctx,
			d,
			client,
			resolvedAppID,
			buildNumber,
			version,
			platform,
			buildOpts,
			opts.Since,
			allowEmpty,
		)
	}

	var buildsResp *asc.BuildsResponse
	var nextGuard asc.NextPageGuard
	for page := 1; ; page++ {
		buildsResp, err = client.GetBuilds(ctx, resolvedAppID, buildOpts...)
		if err != nil {
			return nil, err
		}

		nextURL := strings.TrimSpace(buildsResp.Links.Next)
		if len(buildsResp.Data) > 0 || nextURL == "" {
			break
		}
		if page >= resolveBuildSelectionMaxPages {
			return nil, fmt.Errorf("failed to paginate builds: exceeded the %d-page safety limit; narrow the build-number query", resolveBuildSelectionMaxPages)
		}
		if nextGuard.Repeats(nextURL) {
			return nil, fmt.Errorf("failed to paginate builds: %w: %s", asc.ErrRepeatedPaginationURL, nextURL)
		}
		scopedURL, err := client.ValidateNoRedirectReadContinuationQuery(ctx, nextURL, "/v1/builds", expectedQuery)
		if err != nil {
			return nil, err
		}
		buildOpts = []asc.BuildsOption{asc.NextURL[asc.BuildsOption](scopedURL)}
	}
	if len(buildsResp.Data) == 0 {
		if allowEmpty {
			return nil, nil
		}
		return nil, withBuildNumberMatches(ctx, client, resolvedAppID, buildNumber, noBuildFoundForBuildNumber(resolvedAppID, buildNumber, version, platform))
	}

	if len(buildsResp.Data) > 1 || strings.TrimSpace(buildsResp.Links.Next) != "" {
		return nil, ambiguousBuildNumberSelection(d, resolvedAppID, buildNumber, version, platform, shared.BuildCandidates(buildsResp.Data), strings.TrimSpace(buildsResp.Links.Next) != "")
	}

	return &asc.BuildResponse{Data: buildsResp.Data[0], Links: buildsResp.Links}, nil
}

func resolveBuildByNumberSelectionSince(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	appID, buildNumber, version, platform string,
	buildOpts []asc.BuildsOption,
	since *time.Time,
	allowEmpty bool,
) (*asc.BuildResponse, error) {
	threshold := since.UTC()
	var selected *asc.Resource[asc.BuildAttributes]
	pageOpts := append([]asc.BuildsOption{}, buildOpts...)
	var nextGuard asc.NextPageGuard

	for page := 1; ; page++ {
		if page > resolveBuildSelectionMaxPages {
			return nil, fmt.Errorf(
				"failed to paginate builds: exceeded the %d-page safety limit; narrow the build-number query",
				resolveBuildSelectionMaxPages,
			)
		}

		buildsResp, err := client.GetBuilds(ctx, appID, pageOpts...)
		if err != nil {
			return nil, err
		}

		nextURL := strings.TrimSpace(buildsResp.Links.Next)
		if nextURL != "" {
			if nextGuard.Repeats(nextURL) {
				return nil, fmt.Errorf("failed to paginate builds: %w: %s", asc.ErrRepeatedPaginationURL, nextURL)
			}
			pageOpts = []asc.BuildsOption{asc.NextURL[asc.BuildsOption](nextURL)}
		}

		for _, build := range buildsResp.Data {
			uploadedAt, err := parseBuildUploadedTimestamp(build.Attributes.UploadedDate)
			if err != nil {
				return nil, fmt.Errorf("failed to parse uploadedDate for build %s: %w", build.ID, err)
			}
			if uploadedAt.Before(threshold) {
				if selected == nil {
					if allowEmpty {
						return nil, nil
					}
					return nil, noBuildFoundForBuildNumber(appID, buildNumber, version, platform)
				}
				return &asc.BuildResponse{Data: *selected}, nil
			}
			if selected != nil {
				return nil, ambiguousBuildNumberSelection(d, appID, buildNumber, version, platform, shared.BuildCandidates([]asc.Resource[asc.BuildAttributes]{*selected, build}), true)
			}

			selectedBuild := build
			selected = &selectedBuild
		}

		if nextURL == "" {
			if selected == nil {
				if allowEmpty {
					return nil, nil
				}
				return nil, noBuildFoundForBuildNumber(appID, buildNumber, version, platform)
			}
			return &asc.BuildResponse{Data: *selected}, nil
		}
	}
}

func buildSelectionContinuationQuery(appID, buildNumber, platform string, preReleaseVersionIDs []string) url.Values {
	query := url.Values{}
	query.Set("filter[app]", strings.TrimSpace(appID))
	query.Set("filter[version]", strings.TrimSpace(buildNumber))
	if len(preReleaseVersionIDs) > 0 {
		ids := make([]string, 0, len(preReleaseVersionIDs))
		for _, id := range preReleaseVersionIDs {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				ids = append(ids, trimmed)
			}
		}
		if len(ids) > 0 {
			query.Set("filter[preReleaseVersion]", strings.Join(ids, ","))
		}
	} else if platform != "" {
		query.Set("filter[preReleaseVersion.platform]", strings.ToUpper(strings.TrimSpace(platform)))
	}
	return query
}

// noBuildFoundForBuildNumber reports an empty build-number lookup. The error
// carries asc.ErrNotFound so callers exit with the not-found code instead of a
// generic failure.
func noBuildFoundForBuildNumber(appID, buildNumber, version, platform string) error {
	return shared.WithDiagnostic(shared.WithJSONRecoveryHint(shared.NewErrorWithCause(
		fmt.Errorf(
			"no build found for app %s with build number %q%s; check --build-number, --version, and --platform, or use --build-id; %s",
			appID,
			buildNumber,
			describeBuildNumberSelectionFilters(version, platform),
			shared.BuildsWaitHint(appID, version, buildNumber, platform),
		),
		asc.ErrNotFound,
	), noBuildForBuildNumberJSONHint), shared.DiagnosticResourceNotFound, "--build-number")
}

const (
	noBuildForBuildNumberJSONHint = "No build matched --build-number with the given --platform and --version. --build-number takes the build number (CFBundleVersion), not the marketing version; pass that with --version. List the app's builds with asc builds list --app APP_ID --include preReleaseVersion --output json, or pass --build-id. A just-uploaded build can take several minutes to appear; wait for it with asc builds wait --app APP_ID --build-number BUILD_NUMBER --platform PLATFORM."
	buildNumberOtherTrainJSONHint = "Builds with this build number exist under a different --version, --platform or processing state. List them with asc builds list --app APP_ID --build-number BUILD_NUMBER --include preReleaseVersion --output json, then retry with their version and platform, or pass a data[].id to --build-id."
)

// buildNumberMatchesShown caps the builds listed by withBuildNumberMatches.
const buildNumberMatchesShown = 5

// withBuildNumberMatches appends the app's builds that carry buildNumber under
// any version, platform, or processing state to notFound, so a caller whose
// filters excluded the build sees which selector finds it. Lookup failures
// and an empty result leave notFound unchanged.
func withBuildNumberMatches(ctx context.Context, client *asc.Client, appID, buildNumber string, notFound error) error {
	matches, err := listBuildNumberMatches(ctx, client, appID, buildNumber, "")
	if err != nil || len(matches) == 0 {
		return notFound
	}
	lines := []string{fmt.Sprintf("Builds with build number %q for app %s (newest first):", buildNumber, appID)}
	for _, match := range matches {
		lines = append(lines, asc.SanitizeTerminalText(fmt.Sprintf("  version %s  platform %s  %s  --build-id %s",
			valueOrDash(match.train.Version), valueOrDash(string(match.train.Platform)), valueOrDash(match.build.Attributes.ProcessingState), match.build.ID)))
	}
	lines = append(lines, "Retry with the listed --version and --platform, or pass the listed --build-id.")
	return shared.WithJSONRecoveryHint(shared.NewErrorWithCause(errors.New(notFound.Error()+"\n"+strings.Join(lines, "\n")), notFound), buildNumberOtherTrainJSONHint)
}

type buildNumberMatch struct {
	build asc.Resource[asc.BuildAttributes]
	train asc.PrereleaseVersionAttributes
}

// findOtherVersionOfBuildNumber returns the marketing version of the newest
// build with selector's number and platform, or "" when there is none or one of
// them has selector's version. A selector for App Store eligible builds skips a
// build that could not be attached to its own version either.
func findOtherVersionOfBuildNumber(ctx context.Context, client *asc.Client, selector appBuildWaitSelector) (string, error) {
	matches, err := listBuildNumberMatches(ctx, client, selector.AppID, selector.BuildNumber, selector.Platform)
	if err != nil {
		return "", err
	}
	other := ""
	for _, match := range matches {
		version := strings.TrimSpace(match.train.Version)
		if version == "" {
			continue
		}
		if shared.IsEquivalentAppStoreVersion(selector.Version, version) {
			return "", nil
		}
		state := strings.ToUpper(strings.TrimSpace(match.build.Attributes.ProcessingState))
		attachable := state != asc.BuildProcessingStateFailed && state != asc.BuildProcessingStateInvalid && !match.build.Attributes.Expired &&
			match.build.Attributes.BuildAudienceType != asc.BuildAudienceTypeInternalOnly
		if other == "" && (attachable || selector.BuildAudienceType != asc.BuildAudienceTypeAppStoreEligible) {
			other = version
		}
	}
	return other, nil
}

// listBuildNumberMatches returns the app's newest builds that carry buildNumber
// with their versions. An empty platform lists every platform.
func listBuildNumberMatches(ctx context.Context, client *asc.Client, appID, buildNumber, platform string) ([]buildNumberMatch, error) {
	opts := []asc.BuildsOption{
		asc.WithBuildsBuildNumber(buildNumber),
		asc.WithBuildsInclude([]string{"preReleaseVersion"}),
		asc.WithBuildsSort("-uploadedDate"),
		asc.Limit[asc.BuildsOption](buildNumberMatchesShown),
	}
	if platform != "" {
		opts = append(opts, asc.WithBuildsPreReleaseVersionPlatforms([]string{platform}))
	}
	resp, err := client.GetBuilds(ctx, appID, opts...)
	if err != nil {
		return nil, err
	}
	var included []asc.Resource[asc.PrereleaseVersionAttributes]
	_ = json.Unmarshal(resp.Included, &included)
	trains := make(map[string]asc.PrereleaseVersionAttributes, len(included))
	for _, item := range included {
		if item.Type == asc.ResourceTypePreReleaseVersions {
			trains[item.ID] = item.Attributes
		}
	}
	matches := make([]buildNumberMatch, 0, len(resp.Data))
	for _, build := range resp.Data {
		var relationships struct {
			PreReleaseVersion asc.Relationship `json:"preReleaseVersion"`
		}
		_ = json.Unmarshal(build.Relationships, &relationships)
		matches = append(matches, buildNumberMatch{build: build, train: trains[relationships.PreReleaseVersion.Data.ID]})
	}
	return matches, nil
}

func valueOrDash(value string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return "-"
}

// ambiguousBuildNumberSelection reports a build-number lookup that matched
// more than one build. The caller has to narrow the selector, so this stays a
// usage error, and the message names every matching build ID plus the flag
// that accepts one of them.
func ambiguousBuildNumberSelection(d *shared.Deps, appID, buildNumber, version, platform string, candidates []shared.AmbiguousCandidate, candidatesAreSample bool) error {
	hint := describeBuildNumberSelectionHint(version, platform)
	if candidatesAreSample {
		hint = strings.TrimSpace("The listed builds are a sample; additional matches may exist. " + hint)
	}
	return d.AmbiguousUsageError(&shared.AmbiguousSelectionError{
		Kind:                "build",
		Description:         fmt.Sprintf("build number %q%s for app %s", buildNumber, describeBuildNumberSelectionFilters(version, platform), appID),
		Flag:                "--build-id",
		Candidates:          candidates,
		CandidatesAreSample: candidatesAreSample,
		Hint:                hint,
	})
}

func describeBuildNumberSelectionFilters(version, platform string) string {
	var parts []string
	if strings.TrimSpace(version) != "" {
		parts = append(parts, fmt.Sprintf("version %q", strings.TrimSpace(version)))
	}
	if strings.TrimSpace(platform) != "" {
		parts = append(parts, fmt.Sprintf("platform %s", strings.TrimSpace(platform)))
	}
	if len(parts) == 0 {
		return ""
	}
	return " for " + strings.Join(parts, " and ")
}

func describeBuildNumberSelectionHint(version, platform string) string {
	switch {
	case strings.TrimSpace(version) == "" && strings.TrimSpace(platform) == "":
		return "Or narrow the match with --version and/or --platform."
	case strings.TrimSpace(version) == "":
		return "Or narrow the match with --version."
	case strings.TrimSpace(platform) == "":
		return "Or narrow the match with --platform."
	default:
		return ""
	}
}
