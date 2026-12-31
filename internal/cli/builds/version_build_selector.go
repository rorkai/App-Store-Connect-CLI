package builds

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// VersionBuildSelector chooses the build to attach to an App Store version:
// an explicit --build-id, or --build-number or --latest within the version's
// train, optionally waiting for processing with --wait.
type VersionBuildSelector struct {
	d            *shared.Deps
	fs           *flag.FlagSet
	buildID      *string
	buildNumber  *string
	latest       *bool
	wait         *bool
	timeout      *time.Duration
	pollInterval *time.Duration
}

// VersionBuildScope is the train a selector searches: builds of one app with
// the version's marketing version string and platform.
type VersionBuildScope struct {
	AppID       string
	Version     string
	Platform    string
	BuildNumber string
}

// BindVersionBuildSelectorWith binds the build selector flags to fs. The
// selector writes its errors and notes to d's streams and bounds its lookup
// with d's timeout.
func BindVersionBuildSelectorWith(d *shared.Deps, fs *flag.FlagSet) *VersionBuildSelector {
	selector := &VersionBuildSelector{
		d:            d,
		fs:           fs,
		buildID:      shared.BindResourceIDFlag(fs, "build-id", "builds", "Build ID to attach"),
		buildNumber:  fs.String("build-number", "", "Build number (CFBundleVersion) to attach from the version's app, version string, and platform"),
		latest:       fs.Bool("latest", false, "Attach the most recently uploaded App Store eligible build for the version's app, version string, and platform"),
		wait:         fs.Bool("wait", false, "Wait for the selected build to finish processing (VALID) before attaching"),
		timeout:      fs.Duration("timeout", buildsWaitDefaultTimeout, "Maximum time to wait with --wait"),
		pollInterval: fs.Duration("poll-interval", buildsWaitDefaultPollInterval, "Polling interval for --wait"),
	}
	shared.BindBuildFlagAlias(fs)
	return selector
}

func (s *VersionBuildSelector) Validate() error {
	selected := 0
	for _, set := range []bool{s.buildIDValue() != "", s.buildNumberValue() != "", *s.latest} {
		if set {
			selected++
		}
	}
	if selected == 0 {
		fmt.Fprintln(s.d.IO.ErrOut, "Error: --build-id, --build-number, or --latest is required")
		return shared.MissingRequiredUsageError("--build-id")
	}
	if selected > 1 {
		parameter := "--build-number"
		if *s.latest {
			parameter = "--latest"
		}
		return shared.WithDiagnostic(
			shared.WithJSONRecoveryHint(
				s.d.InvalidUsageError("--build-id, --build-number, and --latest are mutually exclusive"),
				"Pass only one of --build-id BUILD_ID, --build-number BUILD_NUMBER, or --latest.",
			),
			shared.DiagnosticConflictingInput,
			parameter,
		)
	}

	if !*s.wait {
		waitFlagSet := false
		s.fs.Visit(func(f *flag.Flag) {
			if f.Name == "timeout" || f.Name == "poll-interval" {
				waitFlagSet = true
			}
		})
		if waitFlagSet {
			return s.d.UsageError("--timeout and --poll-interval require --wait")
		}
		return nil
	}
	if *s.timeout <= 0 {
		return s.d.InvalidUsageError("--timeout must be greater than 0")
	}
	if *s.pollInterval <= 0 {
		return s.d.InvalidUsageError("--poll-interval must be greater than 0")
	}
	return nil
}

// NeedsScope reports whether the build is chosen from the version's train.
func (s *VersionBuildSelector) NeedsScope() bool {
	return s.buildIDValue() == ""
}

// ExplicitBuildIDWithoutWait returns the explicit --build-id when --wait is not set.
func (s *VersionBuildSelector) ExplicitBuildIDWithoutWait() (string, bool) {
	id := s.buildIDValue()
	if id == "" || *s.wait {
		return "", false
	}
	return id, true
}

// RequestedBuildNumber returns the explicit build number selector, if any.
func (s *VersionBuildSelector) RequestedBuildNumber() string {
	return s.buildNumberValue()
}

// Resolve returns the selected build ID. --build-id without --wait makes no
// request.
func (s *VersionBuildSelector) Resolve(ctx context.Context, client *asc.Client, scope VersionBuildScope) (string, error) {
	buildID := s.buildIDValue()
	if buildID != "" && !*s.wait {
		return buildID, nil
	}

	selector := appBuildWaitSelector{
		Latest:            *s.latest,
		AppID:             scope.AppID,
		Version:           scope.Version,
		BuildNumber:       s.buildNumberValue(),
		Platform:          scope.Platform,
		BuildAudienceType: asc.BuildAudienceTypeAppStoreEligible,
	}

	if !*s.wait {
		lookupCtx, cancel := s.d.Timeout(ctx)
		defer cancel()
		buildResp, err := resolveBuildForAppWait(lookupCtx, s.d, client, selector, false)
		if err != nil {
			return "", err
		}
		reportSelectedVersionBuild(s.d.IO.ErrOut, buildResp, selector)
		if err := RequireValidBuild(buildResp); err != nil {
			return "", err
		}
		return strings.TrimSpace(buildResp.Data.ID), nil
	}

	timeoutCtx, cancel := shared.ContextWithTimeoutDuration(ctx, *s.timeout)
	defer cancel()
	waitCtx, cancelToken := shared.WaitWithinToken(timeoutCtx, s.d.IO.ErrOut, client)
	defer cancelToken()

	failure := shared.BuildProcessingFailureContext{
		AppID:        selector.AppID,
		ShortVersion: selector.Version,
		Platform:     selector.Platform,
	}
	if buildID == "" {
		otherVersion := ""
		if selector.BuildNumber != "" {
			selector.OnMiss = func(ctx context.Context) {
				if otherVersion != "" {
					return
				}
				if otherVersion = findOtherVersionOfBuildNumber(ctx, client, selector); otherVersion != "" {
					fmt.Fprintf(s.d.IO.ErrOut, "Build %s exists as version %s, not %s; still waiting for one of version %s\n",
						shared.SanitizeTerminal(selector.BuildNumber), shared.SanitizeTerminal(otherVersion), selector.Version, selector.Version)
				}
			}
		}
		buildResp, err := waitForBuildDiscovery(waitCtx, s.d, client, selector, *s.pollInterval, nil)
		if err != nil && otherVersion != "" && waitCtx.Err() != nil && shared.WaitTokenEnd(waitCtx) == nil && errors.Is(err, context.DeadlineExceeded) {
			return "", shared.MarkTimeoutFlagDeadline(fmt.Errorf("timed out after %s waiting for a build %s of version %s; build %s was uploaded as version %s: %s: %w",
				*s.timeout, selector.BuildNumber, selector.Version, selector.BuildNumber, otherVersion, otherVersionRecovery(selector.Version, otherVersion), err))
		}
		if err != nil {
			return "", s.waitError(waitCtx, err, "a matching build to appear")
		}
		if err := shared.RequireAppStoreBuildAudience(buildResp); err != nil {
			return "", err
		}
		reportSelectedVersionBuild(s.d.IO.ErrOut, buildResp, selector)
		buildID = strings.TrimSpace(buildResp.Data.ID)
		if _, err := finalBuildState(buildResp, true); err != nil {
			return "", buildProcessingFailureError(waitCtx, client, buildID, buildResp, buildProcessingState(buildResp), failure)
		}
	}

	// The scope check after this wait reads the build by ID as well.
	observed := &buildWaitObservation{needsID: s.buildIDValue() == ""}
	buildResp, err := waitForBuildProcessingState(waitCtx, s.d, client, buildID, *s.pollInterval, true, failure, observed)
	if err != nil {
		return "", s.waitError(waitCtx, err, fmt.Sprintf("build %s to finish processing", buildID))
	}
	if err := shared.RequireAppStoreBuildAudience(buildResp); err != nil {
		return "", err
	}
	return buildID, nil
}

func (s *VersionBuildSelector) waitError(waitCtx context.Context, err error, target string) error {
	if waitCtx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
		if end := shared.WaitTokenEnd(waitCtx); end != nil {
			return fmt.Errorf("stopped waiting for %s: %w", target, end)
		}
		return shared.MarkTimeoutFlagDeadline(fmt.Errorf("timed out after %s waiting for %s; rerun with a longer --timeout: %w", *s.timeout, target, err))
	}
	return err
}

func (s *VersionBuildSelector) buildIDValue() string {
	return strings.TrimSpace(*s.buildID)
}

func (s *VersionBuildSelector) buildNumberValue() string {
	return strings.TrimSpace(*s.buildNumber)
}

func reportSelectedVersionBuild(stderr io.Writer, buildResp *asc.BuildResponse, selector appBuildWaitSelector) {
	fmt.Fprintf(
		stderr,
		"Selected build %s (%s) for version %s on %s\n",
		strings.TrimSpace(buildResp.Data.Attributes.Version),
		strings.TrimSpace(buildResp.Data.ID),
		selector.Version,
		selector.Platform,
	)
}

// RequireValidBuild verifies that an attach candidate is App Store eligible
// and has reached the documented VALID processing state.
func RequireValidBuild(buildResp *asc.BuildResponse) error {
	if err := shared.RequireAppStoreBuildAudience(buildResp); err != nil {
		return err
	}
	state := strings.ToUpper(strings.TrimSpace(buildResp.Data.Attributes.ProcessingState))
	buildNumber := strings.TrimSpace(buildResp.Data.Attributes.Version)
	buildID := strings.TrimSpace(buildResp.Data.ID)
	switch state {
	case asc.BuildProcessingStateValid:
		return nil
	case asc.BuildProcessingStateProcessing:
		return buildNotValidError(fmt.Errorf("build %s (%s) is still processing; add --wait to attach it once it is VALID", buildNumber, buildID), buildStillProcessingJSONHint)
	default:
		return buildNotValidError(fmt.Errorf("build %s (%s) has processing state %s; only VALID builds can be attached", buildNumber, buildID, state), buildNotValidJSONHint)
	}
}

const (
	buildStillProcessingJSONHint shared.JSONHint = "The selected build is still processing. Add --wait to continue once it is VALID, or wait for it first with asc builds wait --build-id BUILD_ID."
	buildNotValidJSONHint        shared.JSONHint = "The selected build did not reach the VALID processing state, so it cannot be used. Check it with asc builds info and select or upload another build."
)

func buildNotValidError(err error, hint shared.JSONHint) error {
	return shared.WithDiagnostic(shared.WithJSONRecoveryHint(shared.NewValidationError(err), hint), shared.DiagnosticStateNotReady, "")
}
