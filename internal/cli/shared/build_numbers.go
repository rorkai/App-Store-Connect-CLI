package shared

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// LatestBuildSelectionOptions controls how latest/next build helpers select
// build records and in-flight uploads.
type LatestBuildSelectionOptions struct {
	AppID                 string
	Version               string
	Platform              string
	ProcessingStateValues []string
	ExcludeExpired        bool
	BuildAudienceType     asc.BuildAudienceType
}

type latestBuildSelectionResult struct {
	ResolvedAppID        string
	BuildUploadVersions  []string
	NormalizedPlatform   string
	HasPreReleaseFilters bool
	PreReleaseVersionIDs []string
	LatestBuild          *asc.BuildResponse
}

// NextBuildNumberOptions configures next build number calculation.
type NextBuildNumberOptions struct {
	LatestBuildSelectionOptions LatestBuildSelectionOptions
	InitialBuildNumber          int
}

// ResolveLatestBuild finds the latest processed build matching the provided
// app/version/platform filters. When allowEmpty is true, nil is returned when
// no matching build exists. Its notes and "Error:" lines go to d's stderr.
func (d *Deps) ResolveLatestBuild(ctx context.Context, client *asc.Client, opts LatestBuildSelectionOptions, allowEmpty bool) (*asc.BuildResponse, error) {
	return resolveLatestBuildTo(ctx, d.IO.ErrOut, d.ResolveAppID, client, opts, allowEmpty)
}

func resolveLatestBuildTo(ctx context.Context, stderr io.Writer, resolveApp func(string) string, client *asc.Client, opts LatestBuildSelectionOptions, allowEmpty bool) (*asc.BuildResponse, error) {
	selection, err := resolveLatestBuildSelection(ctx, stderr, resolveApp, client, opts, allowEmpty)
	if err != nil {
		return nil, err
	}
	return selection.LatestBuild, nil
}

// NormalizeLatestBuildSelectionOptions validates and normalizes the common
// version/platform filters shared by latest-build selection workflows. An
// invalid value's "Error:" line goes to d's stderr.
func (d *Deps) NormalizeLatestBuildSelectionOptions(appID, version, platform, processingState string, excludeExpired bool) (LatestBuildSelectionOptions, error) {
	return normalizeLatestBuildSelectionOptionsTo(d.IO.ErrOut, d.ResolveAppID, appID, version, platform, processingState, excludeExpired)
}

func normalizeLatestBuildSelectionOptionsTo(stderr io.Writer, resolveApp func(string) string, appID, version, platform, processingState string, excludeExpired bool) (LatestBuildSelectionOptions, error) {
	if resolveApp(strings.TrimSpace(appID)) == "" {
		return LatestBuildSelectionOptions{}, requiredFlagErrorTo(stderr, "--app", "--app is required (or set ASC_APP_ID)")
	}

	processingStateValues, err := normalizeBuildProcessingStateFilterTo(stderr, processingState, BuildProcessingStateFilterOptions{})
	if err != nil {
		return LatestBuildSelectionOptions{}, err
	}

	normalizedPlatform := strings.TrimSpace(platform)
	if normalizedPlatform != "" {
		normalizedPlatform, err = NormalizeAppStoreVersionPlatform(normalizedPlatform)
		if err != nil {
			return LatestBuildSelectionOptions{}, usageErrTo(stderr, err.Error(), err)
		}
	}

	return LatestBuildSelectionOptions{
		AppID:                 strings.TrimSpace(appID),
		Version:               strings.TrimSpace(version),
		Platform:              normalizedPlatform,
		ProcessingStateValues: processingStateValues,
		ExcludeExpired:        excludeExpired,
	}, nil
}

// ResolveNextBuildNumber compares the highest observed processed build and
// in-flight build upload numbers, then returns the next safe build number. Its
// notes, warnings and "Error:" lines go to d's stderr.
func (d *Deps) ResolveNextBuildNumber(ctx context.Context, client *asc.Client, opts NextBuildNumberOptions) (*asc.BuildsNextBuildNumberResult, error) {
	return resolveNextBuildNumberTo(ctx, d.IO.ErrOut, d.ResolveAppID, client, opts)
}

func resolveNextBuildNumberTo(ctx context.Context, stderr io.Writer, resolveApp func(string) string, client *asc.Client, opts NextBuildNumberOptions) (*asc.BuildsNextBuildNumberResult, error) {
	if opts.InitialBuildNumber < 1 {
		return nil, invalidUsageErrorTo(stderr, "--initial-build-number must be >= 1")
	}

	// Resolving the next build number walks the full processed build history
	// and the full build upload history. A single caller-supplied request
	// deadline cannot bound that many sequential pages, so drop the innermost
	// request deadline and give every outbound request its own fresh one.
	scanCtx := contextWithoutCurrentTimeout(ctx)

	selection, err := resolveBuildSelectionScope(scanCtx, stderr, resolveApp, client, opts.LatestBuildSelectionOptions, true)
	if err != nil {
		return nil, err
	}

	type uploadScan struct {
		value  buildNumber
		number *string
		ok     bool
		err    error
		// skipped is printed after the scan, which runs beside the build scan.
		skipped []asc.Resource[asc.BuildUploadAttributes]
	}
	uploadsCtx, cancelUploads := context.WithCancel(scanCtx)
	defer cancelUploads()
	uploadsDone := make(chan uploadScan, 1)
	go func() {
		var scan uploadScan
		scan.value, scan.number, scan.ok, scan.skipped, scan.err = findLatestBuildUploadNumber(
			uploadsCtx,
			client,
			selection.ResolvedAppID,
			selection.BuildUploadVersions,
			selection.NormalizedPlatform,
		)
		uploadsDone <- scan
	}()

	var latestProcessedNumber *string
	var latestObservedNumber *string
	sourcesConsidered := make([]string, 0, 2)

	skipped := &skippedBuildNumberReporter{stderr: stderr}

	highestProcessedValue, highestProcessedNumber, hasProcessed, err := findHighestProcessedBuildNumber(
		scanCtx,
		client,
		selection,
		opts.LatestBuildSelectionOptions,
		skipped,
	)
	if err != nil {
		cancelUploads()
		<-uploadsDone
		return nil, err
	}
	if hasProcessed {
		sourcesConsidered = append(sourcesConsidered, "processed_builds")
	}
	if selection.LatestBuild != nil {
		latestVersion := selection.LatestBuild.Data.Attributes.Version
		if parsed, ok := parseProcessedBuildNumber(latestVersion); ok && !isNonPositiveNumericBuildNumber(latestVersion) {
			value := parsed.String()
			latestProcessedNumber = &value
		}
	}

	uploads := <-uploadsDone
	if uploads.err != nil {
		return nil, uploads.err
	}
	for _, upload := range uploads.skipped {
		skipped.warn("build upload", upload.ID, upload.Attributes.CFBundleVersion)
	}
	latestUploadValue, latestUploadNumber, hasUpload := uploads.value, uploads.number, uploads.ok
	if hasUpload {
		sourcesConsidered = append(sourcesConsidered, "build_uploads")
	}

	var latestObservedValue buildNumber
	hasObserved := false
	if hasProcessed {
		latestObservedValue = highestProcessedValue
		hasObserved = true
		latestObservedNumber = highestProcessedNumber
	}
	if hasUpload && (!hasObserved || latestUploadValue.Compare(latestObservedValue) > 0) {
		latestObservedValue = latestUploadValue
		hasObserved = true
		latestObservedNumber = latestUploadNumber
	}

	nextBuildNumberValue := strconv.FormatInt(int64(opts.InitialBuildNumber), 10)
	if hasObserved {
		nextValue, err := latestObservedValue.Next()
		if err != nil {
			return nil, err
		}
		nextBuildNumberValue = nextValue.String()
	}

	return &asc.BuildsNextBuildNumberResult{
		LatestProcessedBuildNumber: latestProcessedNumber,
		LatestUploadBuildNumber:    latestUploadNumber,
		LatestObservedBuildNumber:  latestObservedNumber,
		NextBuildNumber:            nextBuildNumberValue,
		SourcesConsidered:          sourcesConsidered,
	}, nil
}

// ApplyBuildNumberFloor keeps next unless it must increase to exceed the local build.
func ApplyBuildNumberFloor(next, local string) (string, error) {
	candidate, err := parseBuildNumber(next, "next")
	if err != nil {
		return "", err
	}
	floor, err := parseBuildNumber(local, "local CURRENT_PROJECT_VERSION")
	if err != nil {
		return "", err
	}
	if candidate.Compare(floor) > 0 {
		return next, nil
	}
	above, err := floor.Next()
	if err != nil {
		return "", err
	}
	return above.String(), nil
}

func resolveBuildSelectionScope(ctx context.Context, stderr io.Writer, resolveApp func(string) string, client *asc.Client, opts LatestBuildSelectionOptions, allowEmpty bool) (*latestBuildSelectionResult, error) {
	if client == nil {
		return nil, fmt.Errorf("build client is %w", inputerror.ErrRequired)
	}

	selector := appSelectorWith(resolveApp, opts.AppID)
	if selector.Value == "" {
		return nil, requiredFlagErrorTo(stderr, "--app", "--app is required (or set ASC_APP_ID)")
	}

	lookupCtx, lookupCancel := contextWithTimeout(ctx)
	resolvedAppID, err := ResolveScopedAppID(lookupCtx, client, selector)
	lookupCancel()
	if err != nil {
		return nil, err
	}

	hasPreReleaseFilters := opts.Version != "" || opts.Platform != ""
	buildUploadVersions := versionQueryVariants(opts.Version)

	var preReleaseVersionIDs []string
	if hasPreReleaseFilters {
		preReleaseVersionIDs, err = findPreReleaseVersionIDs(ctx, stderr, client, resolvedAppID, opts.Version, opts.Platform, 0)
		if err != nil {
			return nil, err
		}
		if len(preReleaseVersionIDs) == 0 && !allowEmpty {
			return nil, noPreReleaseVersionFound(resolvedAppID, opts.Version, opts.Platform)
		}
	}

	return &latestBuildSelectionResult{
		ResolvedAppID:        resolvedAppID,
		BuildUploadVersions:  append([]string(nil), buildUploadVersions...),
		NormalizedPlatform:   opts.Platform,
		HasPreReleaseFilters: hasPreReleaseFilters,
		PreReleaseVersionIDs: append([]string(nil), preReleaseVersionIDs...),
	}, nil
}

// latestBuildVersionsPerRequest bounds the version IDs in one builds filter, so
// an app with many versions does not produce an oversized URL.
const latestBuildVersionsPerRequest = 100

func resolveLatestBuildSelection(ctx context.Context, stderr io.Writer, resolveApp func(string) string, client *asc.Client, opts LatestBuildSelectionOptions, allowEmpty bool) (*latestBuildSelectionResult, error) {
	selection, err := resolveBuildSelectionScope(ctx, stderr, resolveApp, client, opts, allowEmpty)
	if err != nil {
		return nil, err
	}
	resolvedAppID, hasPreReleaseFilters, preReleaseVersionIDs := selection.ResolvedAppID, selection.HasPreReleaseFilters, selection.PreReleaseVersionIDs

	var latestBuild *asc.BuildResponse
	if !hasPreReleaseFilters {
		buildOpts := []asc.BuildsOption{
			asc.WithBuildsSort("-uploadedDate"),
			asc.Limit[asc.BuildsOption](200),
		}
		if len(opts.ProcessingStateValues) > 0 {
			buildOpts = append(buildOpts, asc.WithBuildsProcessingStates(opts.ProcessingStateValues))
		}
		if opts.BuildAudienceType != "" {
			buildOpts = append(buildOpts, asc.WithBuildsAudienceType(opts.BuildAudienceType))
		}
		if opts.ExcludeExpired {
			buildOpts = append(buildOpts, asc.WithBuildsExpired(false))
		}

		latestBuild, err = findMostRecentlyUploadedBuildWithExpectedQuery(ctx, client, resolvedAppID, latestBuildSelectionContinuationQuery(resolvedAppID), buildOpts...)
		if err != nil {
			return nil, err
		}
		if latestBuild == nil && !allowEmpty {
			return nil, noLatestBuildFound(resolvedAppID, opts)
		}
	} else {
		limit := 1
		if len(preReleaseVersionIDs) > 1 {
			// Builds of different versions can share an upload time; read a few
			// so the tie is broken by ID below.
			limit = 10
		}
		for versionIDs := range slices.Chunk(preReleaseVersionIDs, latestBuildVersionsPerRequest) {
			buildOpts := []asc.BuildsOption{
				asc.WithBuildsSort("-uploadedDate"),
				asc.Limit[asc.BuildsOption](limit),
				asc.WithBuildsPreReleaseVersions(versionIDs),
			}
			if len(opts.ProcessingStateValues) > 0 {
				buildOpts = append(buildOpts, asc.WithBuildsProcessingStates(opts.ProcessingStateValues))
			}
			if opts.BuildAudienceType != "" {
				buildOpts = append(buildOpts, asc.WithBuildsAudienceType(opts.BuildAudienceType))
			}
			if opts.ExcludeExpired {
				buildOpts = append(buildOpts, asc.WithBuildsExpired(false))
			}
			requestCtx, cancel := contextWithTimeout(ctx)
			builds, err := client.GetBuilds(requestCtx, resolvedAppID, buildOpts...)
			cancel()
			if err != nil {
				return nil, fmt.Errorf("failed to fetch: %w", err)
			}
			for _, candidate := range builds.Data {
				if latestBuild == nil || isMoreRecentUploadedBuild(candidate, latestBuild.Data) {
					latestBuild = &asc.BuildResponse{Data: candidate}
					if len(preReleaseVersionIDs) == 1 {
						latestBuild.Links = builds.Links
					}
				}
			}
		}
		if latestBuild == nil && !allowEmpty {
			return nil, noLatestBuildFound(resolvedAppID, opts)
		}
	}

	selection.LatestBuild = latestBuild
	return selection, nil
}

// noPreReleaseVersionFound reports that no pre-release version matched the
// caller's version/platform filters. The error carries asc.ErrNotFound so the
// CLI exits with the not-found code instead of a generic failure.
func noPreReleaseVersionFound(appID, version, platform string) error {
	version = strings.TrimSpace(version)
	platform = strings.TrimSpace(platform)
	waitHint := BuildsWaitHint(appID, version, "", platform)
	var message string
	switch {
	case version != "" && platform != "":
		message = fmt.Sprintf("no pre-release version found for version %q on platform %s; check --version and --platform; %s", version, platform, waitHint)
	case version != "":
		message = fmt.Sprintf("no pre-release version found for version %q; check --version; %s", version, waitHint)
	default:
		message = fmt.Sprintf("no pre-release version found for platform %s; check --platform; %s", platform, waitHint)
	}
	parameter := "--platform"
	if version != "" {
		parameter = "--version"
	}
	return WithDiagnostic(
		WithJSONRecoveryHint(NewErrorWithCause(errors.New(message), asc.ErrNotFound), noPreReleaseVersionJSONHint),
		DiagnosticResourceNotFound,
		parameter,
	)
}

const noPreReleaseVersionJSONHint = "No build version matched --version and --platform. --version takes the marketing version (CFBundleShortVersionString), not the build number. List the app's builds with their versions and platforms with asc builds list --app APP_ID --include preReleaseVersion --output json. A just-uploaded build can take several minutes to appear; wait for it with asc builds wait --app APP_ID --latest --version VERSION --platform PLATFORM."

// noLatestBuildFound reports that no build matched the latest-build selection
// filters. The error carries asc.ErrNotFound so the CLI exits with the
// not-found code instead of a generic failure.
func noLatestBuildFound(appID string, opts LatestBuildSelectionOptions) error {
	waitHint := BuildsWaitHint(appID, opts.Version, "", opts.Platform)
	filters := describeLatestBuildSelectionFilters(opts)
	if len(filters) == 0 {
		return WithDiagnostic(WithJSONRecoveryHint(NewErrorWithCause(
			fmt.Errorf("no builds found for app %s; check --app; %s", appID, waitHint),
			asc.ErrNotFound,
		), noBuildsForAppJSONHint), DiagnosticResourceNotFound, "--app")
	}
	return WithDiagnostic(WithJSONRecoveryHint(NewErrorWithCause(
		fmt.Errorf(
			"no builds found for app %s matching %s; adjust the filters, or use --build-id; %s",
			appID,
			strings.Join(filters, " and "),
			waitHint,
		),
		asc.ErrNotFound,
	), noLatestBuildJSONHint), DiagnosticResourceNotFound, "--latest")
}

const (
	noBuildsForAppJSONHint = "No build was found for this app. Check --app, or list builds with asc builds list --app APP_ID --output json. A just-uploaded build can take several minutes to appear; wait for it with asc builds wait --app APP_ID --latest."
	noLatestBuildJSONHint  = "No build matched the --latest filters. List the app's builds with their versions, platforms and processing states with asc builds list --app APP_ID --include preReleaseVersion --output json, then adjust --version, --platform, --processing-state or --exclude-expired, or pass --build-id. A just-uploaded build can take several minutes to appear; wait for it with asc builds wait --app APP_ID --latest."
)

// BuildsWaitHint names the builds wait command with the caller's
// selectors, for a build that was just uploaded and is not visible yet. An
// empty buildNumber selects the latest build.
func BuildsWaitHint(appID, version, buildNumber, platform string) string {
	waitArgs := []string{"builds", "wait", "--app", appID}
	if buildNumber = strings.TrimSpace(buildNumber); buildNumber != "" {
		waitArgs = append(waitArgs, "--build-number", buildNumber)
	} else {
		waitArgs = append(waitArgs, "--latest")
	}
	if version = strings.TrimSpace(version); version != "" {
		waitArgs = append(waitArgs, "--version", version)
	}
	if platform = strings.TrimSpace(platform); platform != "" {
		waitArgs = append(waitArgs, "--platform", platform)
	}

	waitCommand, ok := renderASCCommand(waitArgs)
	if !ok {
		return "a just-uploaded build may still be processing; wait for it with `asc builds wait`"
	}
	return fmt.Sprintf("a just-uploaded build may still be processing; wait for it with `%s`", waitCommand)
}

func renderASCCommand(args []string) (string, bool) {
	parts, ok := RootFlagsForNextCommand()
	if !ok {
		return "", false
	}
	parts = append([]string{"asc"}, parts...)
	for _, arg := range args {
		quoted, quotable := ShellQuote(arg)
		if !quotable {
			return "", false
		}
		parts = append(parts, quoted)
	}
	return strings.Join(parts, " "), true
}

func describeLatestBuildSelectionFilters(opts LatestBuildSelectionOptions) []string {
	var filters []string
	if version := strings.TrimSpace(opts.Version); version != "" {
		filters = append(filters, fmt.Sprintf("--version %q", version))
	}
	if platform := strings.TrimSpace(opts.Platform); platform != "" {
		filters = append(filters, "--platform "+platform)
	}
	if len(opts.ProcessingStateValues) > 0 {
		filters = append(filters, "--processing-state "+strings.Join(opts.ProcessingStateValues, ","))
	}
	if opts.ExcludeExpired {
		filters = append(filters, "--exclude-expired")
	}
	return filters
}

// findHighestProcessedBuildNumber also records the most recently uploaded
// scanned build in selection.LatestBuild.
func findHighestProcessedBuildNumber(
	ctx context.Context,
	client *asc.Client,
	selection *latestBuildSelectionResult,
	opts LatestBuildSelectionOptions,
	skipped *skippedBuildNumberReporter,
) (buildNumber, *string, bool, error) {
	if selection.HasPreReleaseFilters && len(selection.PreReleaseVersionIDs) == 0 {
		return buildNumber{}, nil, false, nil
	}

	buildOpts := []asc.BuildsOption{
		asc.WithBuildsSort("-uploadedDate"),
		asc.Limit[asc.BuildsOption](200),
		asc.WithBuildsFields([]string{"version", "uploadedDate"}),
	}
	if len(selection.PreReleaseVersionIDs) > 0 {
		buildOpts = append(buildOpts, asc.WithBuildsPreReleaseVersions(selection.PreReleaseVersionIDs))
	}
	if len(opts.ProcessingStateValues) > 0 {
		buildOpts = append(buildOpts, asc.WithBuildsProcessingStates(opts.ProcessingStateValues))
	}
	if opts.ExcludeExpired {
		buildOpts = append(buildOpts, asc.WithBuildsExpired(false))
	}

	firstPageCtx, firstPageCancel := contextWithTimeout(ctx)
	builds, err := client.GetBuilds(firstPageCtx, selection.ResolvedAppID, buildOpts...)
	firstPageCancel()
	if err != nil {
		return buildNumber{}, nil, false, fmt.Errorf("failed to fetch processed build history: %w", err)
	}

	var highestValue buildNumber
	var highestNumber *string
	hasBuild := false
	processPage := func(page *asc.BuildsResponse) {
		for _, build := range page.Data {
			if selection.LatestBuild == nil || isMoreRecentUploadedBuild(build, selection.LatestBuild.Data) {
				selection.LatestBuild = &asc.BuildResponse{Data: build}
			}
			if isNonPositiveNumericBuildNumber(build.Attributes.Version) {
				continue
			}
			parsed, ok := parseProcessedBuildNumber(build.Attributes.Version)
			if !ok {
				skipped.warn("processed build", build.ID, build.Attributes.Version)
				continue
			}
			if !hasBuild || parsed.Compare(highestValue) > 0 {
				highestValue = parsed
				value := parsed.String()
				highestNumber = &value
				hasBuild = true
			}
		}
	}

	err = asc.PaginateEach(ctx, builds, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		requestCtx, cancel := contextWithTimeout(ctx)
		defer cancel()
		return client.GetBuilds(requestCtx, selection.ResolvedAppID, asc.NextURL[asc.BuildsOption](nextURL))
	}, func(page asc.PaginatedResponse) error {
		resp, ok := page.(*asc.BuildsResponse)
		if !ok {
			return fmt.Errorf("unexpected builds page type %T", page)
		}
		processPage(resp)
		return nil
	})
	if err != nil {
		return buildNumber{}, nil, false, fmt.Errorf("failed to paginate processed build history: %w", err)
	}

	return highestValue, highestNumber, hasBuild, nil
}

// FindPreReleaseVersionIDs returns the exact-matching pre-release version IDs
// for the provided app/version/platform filters. App Store Connect treats
// "1.2" and "1.2.0" as the same version, so when the requested format matches
// nothing the equivalent format is tried before reporting no match, with a note
// on d's stderr.
func (d *Deps) FindPreReleaseVersionIDs(ctx context.Context, client *asc.Client, appID, version, platform string) ([]string, error) {
	return findPreReleaseVersionIDs(ctx, d.IO.ErrOut, client, appID, version, platform, 0)
}

// FindPreReleaseVersionIDsWithMaxPages is the bounded variant used by
// selectors that must keep their complete lookup within a finite pagination
// budget. The unbounded FindPreReleaseVersionIDs remains available for callers
// whose existing pagination semantics must not change.
func (d *Deps) FindPreReleaseVersionIDsWithMaxPages(ctx context.Context, client *asc.Client, appID, version, platform string, maxPages int) ([]string, error) {
	return findPreReleaseVersionIDsWithMaxPagesTo(ctx, d.IO.ErrOut, client, appID, version, platform, maxPages)
}

func findPreReleaseVersionIDsWithMaxPagesTo(ctx context.Context, stderr io.Writer, client *asc.Client, appID, version, platform string, maxPages int) ([]string, error) {
	if maxPages <= 0 {
		return nil, fmt.Errorf("max pages must be greater than zero")
	}
	return findPreReleaseVersionIDs(ctx, stderr, client, appID, version, platform, maxPages)
}

func findPreReleaseVersionIDs(ctx context.Context, stderr io.Writer, client *asc.Client, appID, version, platform string, maxPages int) ([]string, error) {
	requestedVersion := strings.TrimSpace(version)
	if err := RequireSingleFilterValue("--version", requestedVersion); err != nil {
		return nil, usageErrTo(stderr, err.Error(), err)
	}

	variants := versionQueryVariants(requestedVersion)
	if len(variants) == 0 {
		ids, _, err := findPreReleaseVersionIDsForVersions(ctx, client, appID, nil, platform, maxPages)
		return ids, err
	}

	// A platform-scoped lookup can stop at the caller's exact spelling. Without
	// a platform filter, equivalent spellings can legitimately belong to
	// different platform trains, so every variant is requested together.
	if strings.TrimSpace(platform) == "" {
		ids, matchedVersions, err := findPreReleaseVersionIDsForVersions(ctx, client, appID, variants, "", maxPages)
		if err != nil {
			return nil, err
		}
		if _, exactMatched := matchedVersions[requestedVersion]; !exactMatched {
			for _, variant := range variants {
				if variant == requestedVersion {
					continue
				}
				if _, ok := matchedVersions[variant]; ok {
					noteEquivalentVersionMatch(stderr, requestedVersion, variant)
					break
				}
			}
		}
		return ids, nil
	}

	// The requested format is queried first and wins outright, so an app that
	// really does have a train under the caller's exact version string keeps
	// resolving exactly as before.
	for _, variant := range variants {
		ids, _, err := findPreReleaseVersionIDsForVersions(ctx, client, appID, []string{variant}, platform, maxPages)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			continue
		}
		noteEquivalentVersionMatch(stderr, requestedVersion, variant)
		return ids, nil
	}

	return nil, nil
}

func findPreReleaseVersionIDsForVersions(ctx context.Context, client *asc.Client, appID string, versions []string, platform string, maxPages int) ([]string, map[string]struct{}, error) {
	opts := []asc.PreReleaseVersionsOption{asc.WithPreReleaseVersionsAppID(appID)}
	acceptedVersions := make(map[string]struct{}, len(versions))
	for _, version := range versions {
		if normalized := strings.TrimSpace(version); normalized != "" {
			acceptedVersions[normalized] = struct{}{}
		}
	}
	versionFilter := strings.Join(versions, ",")

	if versionFilter != "" {
		opts = append(opts, asc.WithPreReleaseVersionsVersion(versionFilter))
		opts = append(opts, asc.Limit[asc.PreReleaseVersionsOption](200))
	} else {
		opts = append(opts, asc.Limit[asc.PreReleaseVersionsOption](200))
	}

	if platform != "" {
		opts = append(opts, asc.WithPreReleaseVersionsPlatform(platform))
	}
	expectedQuery := url.Values{}
	expectedQuery.Set("filter[app]", strings.TrimSpace(appID))
	if versionFilter != "" {
		expectedQuery.Set("filter[version]", versionFilter)
	}
	if platform != "" {
		expectedQuery.Set("filter[platform]", strings.TrimSpace(platform))
	}

	firstPageCtx, firstPageCancel := contextWithTimeout(ctx)
	firstPage, err := client.GetPreReleaseVersions(firstPageCtx, opts...)
	firstPageCancel()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to lookup pre-release versions: %w", err)
	}

	matchedVersions := make(map[string]struct{}, len(acceptedVersions))
	matchesRequestedVersion := func(preReleaseVersion asc.PreReleaseVersion) bool {
		if len(acceptedVersions) == 0 {
			return true
		}
		versionAttr := strings.TrimSpace(preReleaseVersion.Attributes.Version)
		if versionAttr == "" {
			return true
		}
		if _, ok := acceptedVersions[versionAttr]; ok {
			matchedVersions[versionAttr] = struct{}{}
			return true
		}
		return false
	}

	ids := make([]string, 0, len(firstPage.Data))
	seen := make(map[string]struct{}, len(firstPage.Data))
	appendIDs := func(page *asc.PreReleaseVersionsResponse) {
		for _, preReleaseVersion := range page.Data {
			// App Store Connect can answer a platform filter with the same
			// version of another platform as well.
			trainPlatform := strings.TrimSpace(string(preReleaseVersion.Attributes.Platform))
			if platform != "" && trainPlatform != "" && !strings.EqualFold(trainPlatform, strings.TrimSpace(platform)) {
				continue
			}
			if !matchesRequestedVersion(preReleaseVersion) {
				continue
			}
			id := strings.TrimSpace(preReleaseVersion.ID)
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}

	fetchNext := func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		requestCtx, cancel := contextWithTimeout(ctx)
		defer cancel()
		scopedURL, err := client.ValidateNoRedirectReadContinuationQuery(requestCtx, nextURL, "/v1/preReleaseVersions", expectedQuery)
		if err != nil {
			return nil, err
		}
		return client.GetPreReleaseVersions(requestCtx, asc.WithPreReleaseVersionsAppID(appID), asc.NextURL[asc.PreReleaseVersionsOption](scopedURL))
	}
	consumePage := func(page asc.PaginatedResponse) error {
		resp, ok := page.(*asc.PreReleaseVersionsResponse)
		if !ok {
			return fmt.Errorf("unexpected pre-release versions page type %T", page)
		}
		appendIDs(resp)
		return nil
	}
	if maxPages > 0 {
		err = asc.PaginateEachWithMaxPages(ctx, firstPage, fetchNext, consumePage, maxPages)
	} else {
		err = asc.PaginateEach(ctx, firstPage, fetchNext, consumePage)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("failed to paginate pre-release versions: %w", err)
	}

	return ids, matchedVersions, nil
}

// versionQueryVariants returns the marketing version strings worth querying for
// a caller-supplied version, most specific first. App Store Connect treats
// "1.2" and "1.2.0" as the same version but only exposes the format that was
// uploaded first through filter[version], so a lookup that finds nothing under
// the requested format has to retry the equivalent one before concluding the
// version does not exist. A zero-padded request is also tried without leading
// zeros, because padded uploads have been observed to be queryable only in the
// unpadded form. Versions that are not purely numeric are returned unchanged.
func versionQueryVariants(version string) []string {
	trimmed := strings.TrimSpace(version)
	if trimmed == "" {
		return nil
	}

	variants := []string{trimmed}
	appendVariant := func(candidate string) {
		if candidate == "" {
			return
		}
		for _, existing := range variants {
			if existing == candidate {
				return
			}
		}
		variants = append(variants, candidate)
	}

	segments := strings.Split(trimmed, ".")
	stripped := make([]string, len(segments))
	for i, segment := range segments {
		if segment == "" {
			return variants
		}
		for _, ch := range segment {
			if ch < '0' || ch > '9' {
				return variants
			}
		}
		stripped[i] = strings.TrimLeft(segment, "0")
		if stripped[i] == "" {
			stripped[i] = "0"
		}
	}

	appendTrailingZeroVariant := func(segments []string) {
		switch {
		case len(segments) == 2:
			appendVariant(strings.Join(segments, ".") + ".0")
		case len(segments) == 3 && segments[2] == "0":
			appendVariant(strings.Join(segments[:2], "."))
		}
	}

	appendTrailingZeroVariant(segments)
	appendVariant(strings.Join(stripped, "."))
	appendTrailingZeroVariant(stripped)

	return variants
}

// EquivalentAppStoreVersions lists the spellings IsEquivalentAppStoreVersion
// matches, for a filter that must find any of them.
func EquivalentAppStoreVersions(version string) []string {
	return versionQueryVariants(version)
}

// IsEquivalentAppStoreVersion reports whether two marketing version strings
// are one of the numeric formats App Store Connect accepts as equivalent.
func IsEquivalentAppStoreVersion(requested, actual string) bool {
	variants := versionQueryVariants(actual)
	return slices.ContainsFunc(versionQueryVariants(requested), func(variant string) bool {
		return slices.ContainsFunc(variants, func(other string) bool { return strings.EqualFold(variant, other) })
	})
}

var (
	equivalentVersionNoteMu sync.Mutex
	equivalentVersionNotes  = map[string]struct{}{}
)

// noteEquivalentVersionMatch reports that a lookup succeeded through an
// equivalent version format instead of the exact string the caller asked for.
// Build waits repeat these lookups on every poll, so each requested/matched
// pair is reported only once.
func noteEquivalentVersionMatch(stderr io.Writer, requested, matched string) {
	if requested == "" || matched == "" || requested == matched {
		return
	}

	key := requested + "\x00" + matched
	equivalentVersionNoteMu.Lock()
	_, seen := equivalentVersionNotes[key]
	if !seen {
		equivalentVersionNotes[key] = struct{}{}
	}
	equivalentVersionNoteMu.Unlock()
	if seen {
		return
	}

	fmt.Fprintf(stderr, "note: matched version %q for requested %q\n", matched, requested)
}

func findMostRecentlyUploadedBuildWithExpectedQuery(ctx context.Context, client *asc.Client, appID string, expectedQuery url.Values, opts ...asc.BuildsOption) (*asc.BuildResponse, error) {
	const buildsLatestScanPageLimit = 10

	firstPageCtx, firstPageCancel := contextWithTimeout(ctx)
	firstPage, err := client.GetBuilds(firstPageCtx, appID, opts...)
	firstPageCancel()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch builds: %w", err)
	}

	var latest *asc.Resource[asc.BuildAttributes]
	latestLinks := asc.Links{}
	consumePage := func(page *asc.BuildsResponse) bool {
		pageHadStrictlyNewer := false
		pageLinks := page.GetLinks()
		for i := range page.Data {
			candidate := page.Data[i]
			if latest != nil && isStrictlyMoreRecentUploadedBuild(candidate, *latest) {
				pageHadStrictlyNewer = true
			}
			if latest == nil || isMoreRecentUploadedBuild(candidate, *latest) {
				selected := candidate
				latest = &selected
				if pageLinks != nil {
					latestLinks = *pageLinks
				} else {
					latestLinks = asc.Links{}
				}
			}
		}
		return pageHadStrictlyNewer
	}
	consumePage(firstPage)

	nextURL := firstPage.Links.Next
	pagesScanned := 1
	anomalyDetected := false
	seenProbeURLs := map[string]struct{}{}
	for nextURL != "" && pagesScanned < buildsLatestScanPageLimit {
		if _, seen := seenProbeURLs[nextURL]; seen {
			return nil, fmt.Errorf("failed to paginate builds: %w: %s", asc.ErrRepeatedPaginationURL, nextURL)
		}
		seenProbeURLs[nextURL] = struct{}{}

		nextPageCtx, nextPageCancel := contextWithTimeout(ctx)
		scopedURL, err := client.ValidateNoRedirectReadContinuationQuery(nextPageCtx, nextURL, "/v1/builds", expectedQuery)
		if err != nil {
			nextPageCancel()
			return nil, fmt.Errorf("failed to paginate builds: page %d: %w", pagesScanned+1, err)
		}
		nextPage, err := client.GetBuilds(nextPageCtx, appID, asc.NextURL[asc.BuildsOption](scopedURL))
		nextPageCancel()
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, fmt.Errorf("failed to paginate builds: page %d: %w", pagesScanned+1, err)
			}
			if ctxErr := ctx.Err(); errors.Is(ctxErr, context.Canceled) || errors.Is(ctxErr, context.DeadlineExceeded) {
				return nil, fmt.Errorf("failed to paginate builds: page %d: %w", pagesScanned+1, ctxErr)
			}
			if latest == nil || anomalyDetected {
				return nil, fmt.Errorf("failed to paginate builds: page %d: %w", pagesScanned+1, err)
			}
			break
		}
		pagesScanned++

		hadCandidate := latest != nil
		pageHadNewer := consumePage(nextPage)
		pageLinks := nextPage.GetLinks()
		if pageLinks != nil && pageLinks.Next != "" {
			if _, seen := seenProbeURLs[pageLinks.Next]; seen {
				return nil, fmt.Errorf("failed to paginate builds: %w: %s", asc.ErrRepeatedPaginationURL, pageLinks.Next)
			}
		}

		// An empty page gives no evidence about ordering.
		if !anomalyDetected && hadCandidate && len(nextPage.Data) > 0 {
			if !pageHadNewer {
				break
			}
			anomalyDetected = true
		}

		if pageLinks == nil || pageLinks.Next == "" {
			nextURL = ""
			break
		}
		nextURL = pageLinks.Next
	}
	if nextURL != "" && pagesScanned >= buildsLatestScanPageLimit {
		return nil, fmt.Errorf("failed to paginate builds: reached scan cap of %d pages with additional pages remaining", buildsLatestScanPageLimit)
	}

	if latest == nil {
		return nil, nil
	}

	return &asc.BuildResponse{
		Data:  *latest,
		Links: latestLinks,
	}, nil
}

func latestBuildSelectionContinuationQuery(appID string) url.Values {
	query := url.Values{}
	query.Set("filter[app]", strings.TrimSpace(appID))
	return query
}

func isStrictlyMoreRecentUploadedBuild(candidate, current asc.Resource[asc.BuildAttributes]) bool {
	return compareUploadedDate(candidate.Attributes.UploadedDate, current.Attributes.UploadedDate) > 0
}

func isMoreRecentUploadedBuild(candidate, current asc.Resource[asc.BuildAttributes]) bool {
	comparison := compareUploadedDate(candidate.Attributes.UploadedDate, current.Attributes.UploadedDate)
	if comparison != 0 {
		return comparison > 0
	}
	return candidate.ID > current.ID
}

func compareUploadedDate(left, right string) int {
	leftParsed, leftErr := ParseBuildTimestamp(left)
	rightParsed, rightErr := ParseBuildTimestamp(right)

	switch {
	case leftErr == nil && rightErr == nil:
		if leftParsed.After(rightParsed) {
			return 1
		}
		if leftParsed.Before(rightParsed) {
			return -1
		}
		return 0
	case leftErr == nil && rightErr != nil:
		return 1
	case leftErr != nil && rightErr == nil:
		return -1
	default:
		return strings.Compare(strings.TrimSpace(left), strings.TrimSpace(right))
	}
}

// ParseBuildTimestamp parses ASC uploadedDate values used across build helpers.
func ParseBuildTimestamp(value string) (time.Time, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return time.Time{}, fmt.Errorf("uploadedDate is empty")
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed, nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed, nil
	}
	return time.Time{}, fmt.Errorf("invalid time %q", trimmed)
}

// findLatestBuildUploadNumber also returns the uploads it skipped because
// their build number is not numeric.
func findLatestBuildUploadNumber(ctx context.Context, client *asc.Client, appID string, versions []string, platform string) (buildNumber, *string, bool, []asc.Resource[asc.BuildUploadAttributes], error) {
	opts := []asc.BuildUploadsOption{
		asc.WithBuildUploadsStates([]string{"AWAITING_UPLOAD", "PROCESSING", "COMPLETE"}),
		asc.Limit[asc.BuildUploadsOption](200),
	}
	if len(versions) > 0 {
		opts = append(opts, asc.WithBuildUploadsCFBundleShortVersionStrings(versions))
	}
	if strings.TrimSpace(platform) != "" {
		opts = append(opts, asc.WithBuildUploadsPlatforms([]string{platform}))
	}

	firstPageCtx, firstPageCancel := contextWithTimeout(ctx)
	uploads, err := client.GetBuildUploads(firstPageCtx, appID, opts...)
	firstPageCancel()
	if err != nil {
		return buildNumber{}, nil, false, nil, buildUploadHistoryError(appID, "failed to fetch build uploads", err)
	}

	var latestUploadValue buildNumber
	var latestUploadNumber *string
	hasUpload := false
	var skipped []asc.Resource[asc.BuildUploadAttributes]

	processPage := func(page *asc.BuildUploadsResponse) error {
		for _, upload := range page.Data {
			if isNonPositiveNumericBuildNumber(upload.Attributes.CFBundleVersion) {
				continue
			}
			parsed, err := parseBuildNumber(upload.Attributes.CFBundleVersion, fmt.Sprintf("build upload %s", upload.ID))
			if err != nil {
				if !hasNonNumericCharacter(upload.Attributes.CFBundleVersion) {
					return err
				}
				skipped = append(skipped, upload)
				continue
			}
			if !hasUpload || parsed.Compare(latestUploadValue) > 0 {
				latestUploadValue = parsed
				value := parsed.String()
				latestUploadNumber = &value
				hasUpload = true
			}
		}
		return nil
	}

	err = asc.PaginateEach(ctx, uploads, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		requestCtx, cancel := contextWithTimeout(ctx)
		defer cancel()
		return client.GetBuildUploads(requestCtx, appID, asc.NextURL[asc.BuildUploadsOption](nextURL))
	}, func(page asc.PaginatedResponse) error {
		resp, ok := page.(*asc.BuildUploadsResponse)
		if !ok {
			return fmt.Errorf("unexpected build uploads page type %T", page)
		}
		return processPage(resp)
	})
	if err != nil {
		return buildNumber{}, nil, false, nil, buildUploadHistoryError(appID, "failed to paginate build uploads", err)
	}

	return latestUploadValue, latestUploadNumber, hasUpload, skipped, nil
}

func buildUploadHistoryError(appID, operation string, err error) error {
	if !errors.Is(err, asc.ErrForbidden) && !asc.IsNotFound(err) {
		return fmt.Errorf("%s: %w", operation, err)
	}

	return fmt.Errorf(
		"build upload history is unavailable for app %q; refusing to guess because an in-flight upload may already use the next number. Verify access with asc builds uploads list --app %q --paginate: %w",
		appID,
		appID,
		err,
	)
}

// hasNonNumericCharacter reports whether raw can never equal a computed build
// number, which has only digits and periods. A missing number, or one too large
// to compare, may be the next number or above it.
func hasNonNumericCharacter(raw string) bool {
	return strings.ContainsFunc(strings.TrimSpace(raw), func(r rune) bool {
		return r != '.' && (r < '0' || r > '9')
	})
}

// skippedBuildNumberReporter warns once per build or build upload whose build
// number cannot be interpreted as a positive integer, so a single legacy
// CFBundleVersion anywhere in an app's history never aborts build number
// resolution.
type skippedBuildNumberReporter struct {
	stderr io.Writer
	warned map[string]struct{}
}

func (r *skippedBuildNumberReporter) warn(kind, id, rawBuildNumber string) {
	if r == nil {
		return
	}
	if r.warned == nil {
		r.warned = make(map[string]struct{})
	}
	if _, seen := r.warned[kind+id]; seen {
		return
	}
	r.warned[kind+id] = struct{}{}
	fmt.Fprintf(
		r.stderr,
		"Warning: skipping %s %s: build number %q is not a positive integer\n",
		kind,
		id,
		rawBuildNumber,
	)
}

// parseProcessedBuildNumber parses a processed build's number and reports
// whether it is usable. Callers skip unusable values instead of failing.
func parseProcessedBuildNumber(raw string) (buildNumber, bool) {
	parsed, err := parseBuildNumber(raw, "processed build")
	if err != nil {
		return buildNumber{}, false
	}
	return parsed, true
}

func isNonPositiveNumericBuildNumber(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}

	segments := strings.Split(trimmed, ".")
	if len(segments) == 0 {
		return false
	}
	for i, segment := range segments {
		segment = strings.TrimSpace(segment)
		segments[i] = segment
		if segment == "" {
			return false
		}
		for _, ch := range segment {
			if ch < '0' || ch > '9' {
				return false
			}
		}
	}

	value, err := strconv.ParseInt(segments[0], 10, 64)
	return err == nil && value < 1
}

type buildNumber struct {
	components []int64
}

func (n buildNumber) String() string {
	if len(n.components) == 0 {
		return ""
	}
	parts := make([]string, len(n.components))
	for i, component := range n.components {
		parts[i] = strconv.FormatInt(component, 10)
	}
	return strings.Join(parts, ".")
}

func (n buildNumber) Compare(other buildNumber) int {
	maxLen := len(n.components)
	if len(other.components) > maxLen {
		maxLen = len(other.components)
	}
	for i := 0; i < maxLen; i++ {
		var left int64
		if i < len(n.components) {
			left = n.components[i]
		}
		var right int64
		if i < len(other.components) {
			right = other.components[i]
		}
		if left > right {
			return 1
		}
		if left < right {
			return -1
		}
	}
	return 0
}

func (n buildNumber) Next() (buildNumber, error) {
	if len(n.components) == 0 {
		return buildNumber{}, fmt.Errorf("build number is missing (expected a positive integer)")
	}
	nextComponents := make([]int64, len(n.components))
	copy(nextComponents, n.components)
	last := len(nextComponents) - 1
	if nextComponents[last] == math.MaxInt64 {
		return buildNumber{}, fmt.Errorf("build number %q is too large to increment", n.String())
	}
	nextComponents[last]++
	return buildNumber{components: nextComponents}, nil
}

func parseBuildNumber(raw, source string) (buildNumber, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return buildNumber{}, fmt.Errorf("%s build number is missing (expected a positive integer)", source)
	}

	segments := strings.Split(trimmed, ".")
	components := make([]int64, 0, len(segments))
	for _, segment := range segments {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			return buildNumber{}, fmt.Errorf("%s build number %q is not numeric (expected a positive integer)", source, raw)
		}
		for _, ch := range segment {
			if ch < '0' || ch > '9' {
				return buildNumber{}, fmt.Errorf("%s build number %q is not numeric (expected a positive integer)", source, raw)
			}
		}
		value, err := strconv.ParseInt(segment, 10, 64)
		if err != nil {
			return buildNumber{}, fmt.Errorf("%s build number %q is not numeric (expected a positive integer)", source, raw)
		}
		components = append(components, value)
	}

	if len(components) == 0 || components[0] < 1 {
		return buildNumber{}, fmt.Errorf("%s build number %q must be >= 1", source, raw)
	}

	return buildNumber{components: components}, nil
}
