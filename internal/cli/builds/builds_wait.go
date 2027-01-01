package builds

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

const (
	buildsWaitDefaultTimeout      = 15 * time.Minute
	buildsWaitDefaultPollInterval = 30 * time.Second
)

// newBuildsWaitCommand waits for build processing to reach a terminal state.
func newBuildsWaitCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("wait", flag.ExitOnError)

	buildID := shared.BindResourceIDFlag(fs, "build-id", "builds", "Build ID or build upload ID to wait for")
	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID, bundle ID, or exact app name (required when --build-id is not provided)")
	latest := fs.Bool("latest", false, "Wait for the latest matching build for --app context")
	shared.BindFlagAlias(fs, "newest", "latest")
	version := fs.String("version", "", "Optional marketing version filter (CFBundleShortVersionString) for --app")
	buildNumber := fs.String("build-number", "", "Select a unique build by build number (CFBundleVersion) for --app context")
	shared.BindBuildFlagAlias(fs)
	since := fs.String("since", "", "Only consider builds uploaded on or after this RFC3339 timestamp")
	platform := fs.String("platform", "", readPlatformUsage)
	timeout := fs.Duration("timeout", buildsWaitDefaultTimeout, "Maximum time to wait for build processing")
	pollInterval := fs.Duration("poll-interval", buildsWaitDefaultPollInterval, "Polling interval for build status checks")
	failOnInvalid := fs.Bool("fail-on-invalid", false, "Exit non-zero if build reaches INVALID")
	reportPending := fs.Bool("report-pending", false, "When --timeout expires first, print the pending state and resume command to stdout and exit 7 instead of failing")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "wait",
		ShortUsage: "asc builds wait [flags]",
		ShortHelp:  "Wait for a build to finish processing.",
		LongHelp: `Wait for a build to finish processing.

This command polls build processing state until a terminal condition:
  - VALID   -> exits 0
  - FAILED  -> exits non-zero
  - INVALID -> exits non-zero only with --fail-on-invalid

When --timeout expires first, the command fails (exit 1) with the last known
state and the command that resumes the wait. With --report-pending it instead
prints a pending result (status "pending", phase "discovery" or "processing",
the matching build or build upload, elapsed time, and resumeCommand) to stdout
and exits 7, so callers with short time limits can resume. A build upload that
FAILED is still reported as a failure.

Build selector modes (mutually exclusive):
  - --build-id BUILD_ID
      Also takes the uploadId that asc builds upload prints, and then waits for
      the build of that upload.
  - --app APP_ID --latest
      [--version VERSION] [--platform PLATFORM] [--since RFC3339]
  - --app APP_ID --build-number NUMBER [--platform PLATFORM]
      [--version VERSION] [--since RFC3339]
      --platform is required when the app has several platforms.

Examples:
  asc builds wait --build-id "BUILD_ID"
  asc builds wait --build-id "BUILD_ID" --timeout 20m --poll-interval 15s
  asc builds wait --app "1500196580" --latest
  asc builds wait --app "1500196580" --latest --since "2026-03-02T18:00:00Z"
  asc builds wait --app "1500196580" --build-number "2" --platform IOS --version "2.4.0"
  asc builds wait --app "123456789" --build-number "42" --platform MAC_OS --fail-on-invalid
  asc builds wait --app "1500196580" --build-number "78" --platform IOS --timeout 50s --report-pending`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			started := d.Now()
			buildValue := strings.TrimSpace(*buildID)
			resolvedAppID := d.ResolveAppID(*appID)
			versionValue := strings.TrimSpace(*version)
			buildNumberValue := strings.TrimSpace(*buildNumber)
			sinceValue := strings.TrimSpace(*since)
			platformValue := strings.TrimSpace(*platform)

			if *pollInterval <= 0 {
				return waitUsageError(d, "--poll-interval must be greater than 0", shared.DiagnosticInvalidInput, "--poll-interval")
			}
			if *timeout <= 0 {
				return waitUsageError(d, "--timeout must be greater than 0", shared.DiagnosticInvalidInput, "--timeout")
			}

			if buildValue != "" {
				if *latest || versionValue != "" || buildNumberValue != "" || platformValue != "" || sinceValue != "" {
					return waitUsageError(d, "--build-id is mutually exclusive with app-scoped selectors (--latest, --version, --build-number, --platform, --since)", shared.DiagnosticConflictingInput, "--build-id")
				}
			} else {
				if resolvedAppID == "" {
					return waitUsageError(d, "--app is required when --build-id is not provided", shared.DiagnosticRequiredInputMissing, "--app")
				}
				if *latest && buildNumberValue != "" {
					return waitUsageError(d, "--latest and --build-number are mutually exclusive", shared.DiagnosticConflictingInput, "--build-number")
				}
				if !*latest && buildNumberValue == "" {
					return waitUsageError(d, "--latest or --build-number is required when using --app", shared.DiagnosticRequiredInputMissing, "")
				}
				if buildNumberValue != "" && platformValue == "" && shared.FlagProvided(fs, "platform") {
					return missingBuildNumberPlatform(d)
				}
			}

			var normalizedPlatform string
			if platformValue != "" {
				var err error
				normalizedPlatform, err = shared.NormalizeAppStoreVersionPlatform(platformValue)
				if err != nil {
					return d.UsageErr(err)
				}
			}

			var sinceTime *time.Time
			if sinceValue != "" {
				parsedSince, err := parseBuildUploadedTimestamp(sinceValue)
				if err != nil {
					return waitUsageError(d, "--since must be an RFC3339 timestamp (e.g., 2026-03-02T18:00:00Z)", shared.DiagnosticInvalidInput, "--since")
				}
				sinceTime = &parsedSince
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("builds wait: %w", err)
			}

			timeoutCtx, cancel := shared.ContextWithTimeoutDuration(ctx, *timeout)
			defer cancel()
			requestCtx, cancelToken := shared.WaitWithinToken(timeoutCtx, d.IO.ErrOut, client)
			defer cancelToken()

			var buildResp *asc.BuildResponse
			failureContext := shared.BuildProcessingFailureContext{
				ShortVersion: versionValue,
				Platform:     normalizedPlatform,
			}
			timedOut := buildsWaitTimeout{
				d:             d,
				fs:            fs,
				started:       started,
				timeout:       *timeout,
				reportPending: *reportPending,
				output:        output,
				selector: appBuildWaitSelector{
					Latest:      *latest,
					Version:     versionValue,
					BuildNumber: buildNumberValue,
					Platform:    normalizedPlatform,
					Since:       sinceTime,
				},
				sinceValue: sinceValue,
				observed:   buildWaitObservation{readVersion: true},
			}
			ownerChecked := buildValue == ""
			if buildValue != "" {
				timedOut.typedAppID, err = shared.ResolveAppIDWithExactLookup(requestCtx, client, *appID)
				if err != nil {
					if shared.WaitTokenEnd(requestCtx) != nil && errors.Is(err, context.DeadlineExceeded) {
						timedOut.typedAppID = strings.TrimSpace(d.TypedFlagValue(fs.Lookup("app")))
						return timedOut.processingTimeout(requestCtx, buildValue)
					}
					return fmt.Errorf("builds wait: %w", err)
				}
				err = timedOut.requireOwner(requestCtx, client, buildValue)
				// An upload ID has no build to check until the wait finds it.
				if err != nil && !asc.IsNotFound(err) {
					return err
				}
				ownerChecked = err == nil
				buildResp = &asc.BuildResponse{
					Data: asc.Resource[asc.BuildAttributes]{
						ID: buildValue,
					},
				}
			} else {
				lookupAppID, err := shared.ResolveScopedAppID(requestCtx, client, d.ResolveAppSelector(*appID))
				if err != nil {
					if shared.WaitTokenEnd(requestCtx) != nil && errors.Is(err, context.DeadlineExceeded) {
						timedOut.typedAppID = strings.TrimSpace(d.TypedFlagValue(fs.Lookup("app")))
						return timedOut.discoveryTimeout(requestCtx)
					}
					return fmt.Errorf("builds wait: %w", err)
				}
				failureContext.AppID = lookupAppID
				timedOut.selector.AppID = lookupAppID
				if buildNumberValue != "" && normalizedPlatform == "" {
					if normalizedPlatform, err = inferBuildPlatform(requestCtx, d, client, lookupAppID); err != nil {
						if requestCtx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
							return timedOut.discoveryTimeout(requestCtx)
						}
						return fmt.Errorf("builds wait: %w", err)
					}
					failureContext.Platform = normalizedPlatform
					timedOut.selector.Platform = normalizedPlatform
				}

				buildResp, err = waitForBuildDiscovery(requestCtx, d, client, timedOut.selector, *pollInterval, &timedOut.observed)
				if err != nil {
					if requestCtx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
						return timedOut.discoveryTimeout(requestCtx)
					}
					return fmt.Errorf("builds wait: %w", err)
				}
				timedOut.observed.discovered = true
				timedOut.observed.sawBuild(buildResp)
			}

			foundFinal := timedOut.observed.discovered && !timedOut.observed.missed && isFinalBuildState(buildResp)

			waitBuildID := buildResp.Data.ID
			buildResp, err = waitForBuildProcessingState(requestCtx, d, client, waitBuildID, *pollInterval, *failOnInvalid, failureContext, &timedOut.observed)
			// An ID that already answered as a build is not an upload ID.
			if buildValue != "" && timedOut.observed.build == nil && asc.IsNotFound(err) {
				var uploaded *asc.BuildResponse
				uploaded, err = waitForUploadedBuild(requestCtx, d, client, buildValue, *pollInterval, &timedOut.observed, err)
				if requestCtx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
					return timedOut.uploadTimeout(requestCtx, buildValue)
				}
				if err == nil {
					waitBuildID = uploaded.Data.ID
					if err := timedOut.requireOwner(requestCtx, client, waitBuildID); err != nil {
						return err
					}
					ownerChecked = true
					timedOut.observed.sawBuild(uploaded)
					buildResp, err = waitForBuildProcessingState(requestCtx, d, client, waitBuildID, *pollInterval, *failOnInvalid, failureContext, &timedOut.observed)
				}
			}
			newerUpload := *latest && foundFinal && sinceTime == nil && reportNewerProcessingUpload(requestCtx, d, client, timedOut.selector, &timedOut.observed)
			if !newerUpload && timedOut.observed.discovered && versionValue == "" && sinceTime == nil {
				reportMatchedBuild(d.IO.ErrOut, &timedOut.observed, *latest, foundFinal)
			}
			if err != nil {
				if requestCtx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
					return timedOut.processingTimeout(requestCtx, waitBuildID)
				}
				shared.PrintUploadWarnings(d.IO.ErrOut, timedOut.observed.uploadWarnings())
				return fmt.Errorf("builds wait: %w", err)
			}

			if !ownerChecked {
				if err := timedOut.requireOwner(requestCtx, client, waitBuildID); err != nil {
					return err
				}
			}

			warnings := timedOut.observed.uploadWarnings()
			shared.PrintUploadWarnings(d.IO.ErrOut, warnings)

			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return err
			}

			processingState := strings.ToUpper(strings.TrimSpace(buildResp.Data.Attributes.ProcessingState))
			if processingState == "" {
				processingState = "UNKNOWN"
			}
			if processingState == asc.BuildProcessingStateValid && buildResp.Data.Attributes.UsesNonExemptEncryption == nil {
				fmt.Fprintf(d.IO.ErrOut, "Note: the build shows no export compliance answer, so TestFlight may hold it; if none was given, answer with: %s builds update --build-id %q --uses-non-exempt-encryption=TRUE_OR_FALSE\n", shared.NextCommandPrefix(), shared.SanitizeTerminal(waitBuildID))
			}
			result := &asc.BuildWaitResult{
				Data:            buildResp.Data,
				Links:           buildResp.Links,
				Version:         timedOut.observed.version,
				BuildID:         strings.TrimSpace(buildResp.Data.ID),
				BuildNumber:     strings.TrimSpace(buildResp.Data.Attributes.Version),
				ProcessingState: processingState,
				Elapsed:         d.Now().Sub(started).Round(time.Second).String(),
				UploadWarnings:  warnings,
			}
			if versionValue != "" {
				result.Version = versionValue
			}

			return d.PrintOutput(result, format, *output.Pretty)
		},
	}
}

type appBuildWaitSelector struct {
	Latest            bool
	AppID             string
	Version           string
	BuildNumber       string
	Platform          string
	Since             *time.Time
	BuildAudienceType asc.BuildAudienceType
	// ProcessingStates narrows the lookup; nil matches every processing state.
	ProcessingStates []string
	ExcludeExpired   bool
}

// buildWaitObservation is the latest state a wait has seen, kept so a wait
// that times out can say where the build stands.
type buildWaitObservation struct {
	// upload is the newest build upload matching the selector, read while no
	// build is visible yet. It is nil when none matched or none was read.
	upload *asc.BuildUploadResponse
	// otherVersion is the version that has the selected build number while
	// neither a build nor an upload of the selected version does.
	otherVersion string
	// build is the last known build state: from the list that discovered the
	// build, or from reading it by ID.
	build *asc.BuildResponse
	// discovered is set when a list showed the build, so a 404 for its ID
	// means that App Store Connect does not show it there yet.
	discovered bool
	// needsID is set when a list showed the build and the caller goes on to read
	// it by ID, so the wait continues until App Store Connect shows it there.
	needsID bool
	// warnings are the last upload warnings read with the build. A later read
	// may come without its upload.
	warnings []asc.StateDetail
	// readVersion asks build reads for the marketing version, kept in version.
	readVersion bool
	version     string
	// uploadedDate is the last one seen; a read by ID may come without it.
	uploadedDate string
	// missed is set when a discovery poll found no build.
	missed bool
}

func (o *buildWaitObservation) sawBuild(build *asc.BuildResponse) {
	o.build = build
	if warnings := shared.UploadWarnings(build); len(warnings) > 0 {
		o.warnings = warnings
	}
	if uploaded := strings.TrimSpace(build.Data.Attributes.UploadedDate); uploaded != "" {
		o.uploadedDate = uploaded
	}
	if version := includedMarketingVersion(build); version != "" {
		o.version = version
	}
}

// includedMarketingVersion returns the marketing version that came with a
// build read, from its pre-release version or else its upload.
func includedMarketingVersion(build *asc.BuildResponse) string {
	var included []struct {
		Type       asc.ResourceType `json:"type"`
		Attributes struct {
			Version       string `json:"version"`
			UploadVersion string `json:"cfBundleShortVersionString"`
		} `json:"attributes"`
	}
	if build == nil || json.Unmarshal(build.Included, &included) != nil {
		return ""
	}
	fromUpload := ""
	for _, resource := range included {
		switch resource.Type {
		case asc.ResourceTypePreReleaseVersions:
			if version := strings.TrimSpace(resource.Attributes.Version); version != "" {
				return version
			}
		case asc.ResourceTypeBuildUploads:
			fromUpload = strings.TrimSpace(resource.Attributes.UploadVersion)
		}
	}
	return fromUpload
}

// reportMatchedBuild names the build an unscoped selector picked. Build numbers
// repeat across versions, so a build that was final before the wait started can
// be an older one than the caller has in mind.
func reportMatchedBuild(stderr io.Writer, observed *buildWaitObservation, latest, foundFinal bool) {
	attributes := observed.build.Data.Attributes
	line := "Matched build " + strings.TrimSpace(attributes.Version)
	if observed.version != "" {
		line += " of version " + observed.version
	}
	if observed.uploadedDate != "" {
		line += ", uploaded " + observed.uploadedDate
	}
	if foundFinal {
		line += ". It was already finished when first seen; to wait for a newer upload, add "
		if latest {
			line += "--since"
		} else {
			line += "--version or --since"
		}
	}
	fmt.Fprintln(stderr, shared.SanitizeTerminal(line))
}

// waitDiagnosticBudget bounds a read that only explains a wait.
const waitDiagnosticBudget = 10 * time.Second

// otherVersionLookupInterval is the shortest time between two lookups of a
// build number under other versions during one wait.
const otherVersionLookupInterval = time.Minute

// reportNewerProcessingUpload says when --latest picked a finished build while
// App Store Connect still processes a later upload, which it lists only
// afterwards. A failed read reports nothing.
func reportNewerProcessingUpload(ctx context.Context, d *shared.Deps, client *asc.Client, selector appBuildWaitSelector, observed *buildWaitObservation) bool {
	uploadedAt, err := parseBuildUploadedTimestamp(observed.uploadedDate)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, waitDiagnosticBudget)
	defer cancel()
	after := uploadedAt.Add(time.Nanosecond)
	resp, err := shared.LatestBuildUploadForWait(ctx, client, shared.BuildUploadWaitSelector{
		AppID: selector.AppID, Version: selector.Version, Platform: selector.Platform, Since: &after,
		State: asc.BuildProcessingStateProcessing,
	})
	if err != nil || resp == nil {
		return false
	}
	upload := buildWaitPendingUpload(resp)
	if upload.State != asc.BuildProcessingStateProcessing || upload.ID == "" || upload.BuildNumber == "" || upload.Version == "" {
		return false
	}
	fmt.Fprintln(d.IO.ErrOut, shared.SanitizeTerminal(fmt.Sprintf(
		"The latest listed build is %s, but build %s of version %s was uploaded later and is still PROCESSING; wait for it with: %s builds wait --build-id %q",
		strings.TrimSpace(observed.build.Data.Attributes.Version), upload.BuildNumber, upload.Version,
		shared.NextCommandPrefix(), upload.ID)))
	return true
}

// uploadProgress describes the received upload in a discovery progress line.
func (o *buildWaitObservation) uploadProgress() string {
	if o == nil || o.upload == nil {
		return ""
	}
	upload := buildWaitPendingUpload(o.upload)
	if upload.State == "" {
		return ""
	}
	line := "build upload"
	if upload.Version != "" {
		line += " of version " + upload.Version
	}
	return shared.SanitizeTerminal(line+" is "+upload.State) + ", "
}

// uploadWarnings returns the warnings seen on the build's upload. An upload
// found by selector may belong to another build than the one discovered later,
// so it counts only while no list has shown a build.
func (o *buildWaitObservation) uploadWarnings() []asc.StateDetail {
	if len(o.warnings) > 0 {
		return o.warnings
	}
	if o.discovered || o.upload == nil || o.upload.Data.Attributes.State == nil {
		return nil
	}
	return o.upload.Data.Attributes.State.Warnings
}

// waitForBuildDiscovery polls until a build matches selector. Every poll that
// finds no build also records the newest matching build upload, best effort, so
// a timeout can report an upload that App Store Connect accepted but has not
// exposed as a build yet. Without such an upload it names the version that has
// the build number instead. The wait goes on, because each version can have its
// own build with this number and App Store Connect may list it later. A lookup
// of that version that named none is repeated only after
// otherVersionLookupInterval, or later when App Store Connect asked for it.
func waitForBuildDiscovery(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	selector appBuildWaitSelector,
	pollInterval time.Duration,
	observed *buildWaitObservation,
) (*asc.BuildResponse, error) {
	started := d.Now()
	var nextOtherVersionLookup time.Time
	return asc.PollUntilTolerant(ctx, pollInterval, func(ctx context.Context) (*asc.BuildResponse, bool, error) {
		buildResp, err := resolveBuildForAppWait(ctx, d, client, selector, true)
		if err != nil {
			return nil, false, err
		}
		if buildResp != nil {
			return buildResp, true, nil
		}

		observed.missed = true
		readCtx, cancel := context.WithTimeout(ctx, waitDiagnosticBudget)
		defer cancel()
		upload, uploadErr := shared.LatestBuildUploadForWait(readCtx, client, shared.BuildUploadWaitSelector{
			AppID:       selector.AppID,
			Version:     selector.Version,
			BuildNumber: selector.BuildNumber,
			Platform:    selector.Platform,
			Since:       selector.Since,
		})
		// The upload only describes the wait; a failed read keeps the
		// previous observation instead of failing discovery.
		if uploadErr == nil {
			observed.upload = upload
		}

		fmt.Fprintf(
			d.IO.ErrOut,
			"Waiting for build discovery... (%s%s elapsed)\n",
			observed.uploadProgress(),
			d.Now().Sub(started).Round(time.Second),
		)
		if observed.upload != nil {
			observed.otherVersion = ""
		} else if uploadErr == nil && observed.otherVersion == "" && selector.Version != "" && selector.BuildNumber != "" && selector.Since == nil && !d.Now().Before(nextOtherVersionLookup) {
			var lookupErr error
			observed.otherVersion, lookupErr = findOtherVersionOfBuildNumber(readCtx, client, selector)
			nextOtherVersionLookup = d.Now().Add(max(otherVersionLookupInterval, asc.GetRetryAfter(lookupErr)))
			if observed.otherVersion != "" {
				fmt.Fprintf(d.IO.ErrOut, "Build %s exists as version %s, not %s; still waiting for one of version %s\n",
					shared.SanitizeTerminal(selector.BuildNumber), shared.SanitizeTerminal(observed.otherVersion), selector.Version, selector.Version)
			}
		}
		return nil, false, nil
	}, asc.PollOptions{Tolerate: asc.IsTransientWaitError, Stderr: d.IO.ErrOut})
}

func resolveBuildForAppWait(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	selector appBuildWaitSelector,
	allowEmpty bool,
) (*asc.BuildResponse, error) {
	processingStates := selector.ProcessingStates
	if processingStates == nil {
		processingStates = buildsWaitProcessingStates()
	}
	if selector.Latest {
		buildResp, err := d.ResolveLatestBuild(ctx, client, shared.LatestBuildSelectionOptions{
			AppID:                 selector.AppID,
			Version:               selector.Version,
			Platform:              selector.Platform,
			ProcessingStateValues: processingStates,
			ExcludeExpired:        selector.ExcludeExpired,
			BuildAudienceType:     selector.BuildAudienceType,
		}, allowEmpty)
		if err != nil {
			return nil, err
		}
		return applyWaitSinceConstraint(buildResp, selector.Since)
	}

	buildResp, err := resolveBuildByNumberSelection(ctx, d, client, buildNumberSelectionOptions{
		AppID:                 selector.AppID,
		Version:               selector.Version,
		BuildNumber:           selector.BuildNumber,
		Platform:              selector.Platform,
		Since:                 selector.Since,
		ProcessingStateValues: processingStates,
	}, allowEmpty)
	if err != nil {
		return nil, err
	}

	return buildResp, nil
}

func applyWaitSinceConstraint(buildResp *asc.BuildResponse, since *time.Time) (*asc.BuildResponse, error) {
	if buildResp == nil || since == nil {
		return buildResp, nil
	}

	uploadedAt, err := parseBuildUploadedTimestamp(buildResp.Data.Attributes.UploadedDate)
	if err != nil {
		return nil, fmt.Errorf("failed to parse uploadedDate for build %s: %w", buildResp.Data.ID, err)
	}
	if uploadedAt.Before(since.UTC()) {
		return nil, nil
	}

	return buildResp, nil
}

func parseBuildUploadedTimestamp(raw string) (time.Time, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return time.Time{}, fmt.Errorf("timestamp is %w", inputerror.ErrRequired)
	}
	timestamp, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, err
	}
	return timestamp.UTC(), nil
}

func buildsWaitProcessingStates() []string {
	return []string{
		asc.BuildProcessingStateProcessing,
		asc.BuildProcessingStateFailed,
		asc.BuildProcessingStateInvalid,
		asc.BuildProcessingStateValid,
	}
}

// waitForBuildProcessingState polls until the build reaches a terminal
// processing state. When observed is non-nil, it records every build state it
// reads so a timeout can report the last known processing state.
func waitForBuildProcessingState(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	buildID string,
	pollInterval time.Duration,
	failOnInvalid bool,
	failure shared.BuildProcessingFailureContext,
	observed *buildWaitObservation,
) (*asc.BuildResponse, error) {
	started := d.Now()
	read := client.BuildWithUploadReader(buildID)
	if observed != nil && observed.readVersion {
		read = client.BuildWithUploadReader(buildID, "preReleaseVersion")
	}

	// A build that was already read by ID needs no second read once final.
	if observed != nil && observed.build != nil && !observed.discovered {
		if done, err := finalBuildState(observed.build, failOnInvalid); done {
			return observed.build, nil
		} else if err != nil {
			return nil, buildProcessingFailureError(ctx, client, buildID, observed.build, buildProcessingState(observed.build), failure)
		}
	}

	buildResp, err := asc.PollUntilTolerant(ctx, pollInterval, func(ctx context.Context) (*asc.BuildResponse, bool, error) {
		buildResp, err := read(ctx)
		if err != nil {
			if observed != nil && observed.needsID && asc.IsMissingResourceOfType(err, "builds") {
				fmt.Fprintf(d.IO.ErrOut, "Waiting for build %s... (not readable by ID yet, %s elapsed)\n", buildID, d.Now().Sub(started).Round(time.Second))
				return nil, false, nil
			}
			if observed != nil && observed.discovered && shared.IsBuildWaitNotVisibleYet(err) {
				done, stateErr := finalBuildState(observed.build, failOnInvalid)
				if !done && stateErr == nil {
					listed, err := listedBuild(ctx, client, failure.AppID, observed.build)
					if err != nil {
						return nil, false, err
					}
					observed.sawBuild(listed)
					done, stateErr = finalBuildState(listed, failOnInvalid)
				}
				fmt.Fprintf(d.IO.ErrOut, "Waiting for build %s... (%s in the builds list, not readable by ID yet, %s elapsed)\n", buildID, buildProcessingState(observed.build), d.Now().Sub(started).Round(time.Second))
				return observed.build, done, stateErr
			}
			return nil, false, err
		}
		if observed != nil {
			observed.sawBuild(buildResp)
		}

		fmt.Fprintf(
			d.IO.ErrOut,
			"Waiting for build %s... (%s, %s elapsed)\n",
			buildID,
			buildProcessingState(buildResp),
			d.Now().Sub(started).Round(time.Second),
		)

		done, err := finalBuildState(buildResp, failOnInvalid)
		return buildResp, done, err
	}, asc.PollOptions{Tolerate: asc.IsTransientWaitError, Stderr: d.IO.ErrOut})

	// The poller reports an expired context in place of a final state that
	// arrived just before it.
	if errors.Is(err, context.DeadlineExceeded) && observed != nil && observed.build != nil {
		if done, stateErr := finalBuildState(observed.build, failOnInvalid); done {
			return observed.build, nil
		} else if stateErr != nil {
			err = stateErr
		}
	}

	// Processing details are fetched after polling stops: the poller reports an
	// expired context in place of any callback error, so a slow details lookup
	// inside the callback could turn a FAILED build into a timeout.
	var terminal *terminalBuildProcessingState
	if errors.As(err, &terminal) {
		return nil, buildProcessingFailureError(ctx, client, buildID, terminal.build, terminal.state, failure)
	}
	return buildResp, err
}

// waitForUploadedBuild handles a --build-id that names no build. When it is the
// ID of a build upload, it waits for the build of that upload. When App Store
// Connect has no such upload either, it returns notFound with how to find a
// build's ID.
func waitForUploadedBuild(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	uploadID string,
	pollInterval time.Duration,
	observed *buildWaitObservation,
	notFound error,
) (*asc.BuildResponse, error) {
	build, err := shared.WaitForBuildOfUpload(ctx, d.IO.ErrOut, client, uploadID, pollInterval, func(upload *asc.BuildUploadResponse) {
		if observed.upload == nil {
			fmt.Fprintf(d.IO.ErrOut, "%s is a build upload; waiting for its build...\n", shared.SanitizeTerminal(uploadID))
		}
		observed.upload = upload
	})
	if observed.upload == nil && shared.IsBuildWaitNotVisibleYet(err) {
		return nil, withBuildIDNotFoundRecovery(notFound)
	}
	return build, err
}

// listedBuild returns build as the builds list shows it now, or build itself
// when the list does not show it.
func listedBuild(ctx context.Context, client *asc.Client, appID string, build *asc.BuildResponse) (*asc.BuildResponse, error) {
	builds, err := client.GetBuilds(ctx, appID,
		asc.WithBuildsVersion(build.Data.Attributes.Version),
		asc.WithBuildsProcessingStates(buildsWaitProcessingStates()),
		asc.WithBuildsSort("-uploadedDate"),
		asc.Limit[asc.BuildsOption](200),
	)
	if err != nil {
		return nil, err
	}
	for _, listed := range builds.Data {
		if listed.ID == build.Data.ID {
			return &asc.BuildResponse{Data: listed}, nil
		}
	}
	return build, nil
}

func buildProcessingState(build *asc.BuildResponse) string {
	if state := strings.ToUpper(strings.TrimSpace(build.Data.Attributes.ProcessingState)); state != "" {
		return state
	}
	return "UNKNOWN"
}

// finalBuildState reports whether build finished processing, with an error
// when it finished in a state that fails the wait.
func finalBuildState(build *asc.BuildResponse, failOnInvalid bool) (bool, error) {
	switch state := buildProcessingState(build); {
	case state == asc.BuildProcessingStateFailed, state == asc.BuildProcessingStateInvalid && failOnInvalid:
		return false, &terminalBuildProcessingState{build: build, state: state}
	default:
		return state == asc.BuildProcessingStateValid || state == asc.BuildProcessingStateInvalid, nil
	}
}

func isFinalBuildState(build *asc.BuildResponse) bool {
	done, err := finalBuildState(build, true)
	return done || err != nil
}

// terminalBuildProcessingState stops polling at a failing processing state.
type terminalBuildProcessingState struct {
	build *asc.BuildResponse
	state string
}

func (e *terminalBuildProcessingState) Error() string {
	return fmt.Sprintf("build processing failed with state %s", e.state)
}

func buildProcessingFailureError(
	ctx context.Context,
	client *asc.Client,
	buildID string,
	buildResp *asc.BuildResponse,
	state string,
	failure shared.BuildProcessingFailureContext,
) error {
	baseErr := fmt.Errorf("build processing failed with state %s", state)
	failure.BuildID = buildID
	if buildResp != nil {
		failure.BundleVersion = buildResp.Data.Attributes.Version
	}
	return shared.WithDiagnostic(
		shared.NewValidationError(shared.EnrichBuildProcessingFailure(ctx, client, failure, baseErr)),
		shared.DiagnosticStateNotReady,
		"",
	)
}

// waitUsageError reports a builds wait input error with its diagnostic and
// repeats the source-defined message as the JSON recovery hint.
func waitUsageError(d *shared.Deps, message shared.JSONHint, code shared.DiagnosticCode, parameter string) error {
	return shared.WithDiagnostic(shared.WithJSONRecoveryHint(d.UsageError(string(message)), message), code, parameter)
}
