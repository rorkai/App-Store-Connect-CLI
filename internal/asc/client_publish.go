package asc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type buildProcessingFailure struct {
	build *BuildResponse
	state string
}

func (e *buildProcessingFailure) Error() string {
	return fmt.Sprintf("build processing failed: %s", e.state)
}

// BuildProcessingFailure returns the error WaitForBuildProcessing stops with
// when build is already FAILED or INVALID, and nil for any other state.
func BuildProcessingFailure(build *BuildResponse) error {
	if build == nil {
		return nil
	}
	state := strings.ToUpper(strings.TrimSpace(build.Data.Attributes.ProcessingState))
	if state != BuildProcessingStateFailed && state != BuildProcessingStateInvalid {
		return nil
	}
	return &buildProcessingFailure{build: build, state: state}
}

// IsBuildProcessingFailure reports whether err is WaitForBuildProcessing
// stopping at a FAILED or INVALID processing state.
func IsBuildProcessingFailure(err error) bool {
	var processingFailure *buildProcessingFailure
	return errors.As(err, &processingFailure)
}

// BuildWithUploadReader returns a function that reads a build and includes the
// upload it came from. The upload only adds detail, so once App Store Connect
// refuses the include, this and every later read leave it out. alsoInclude
// names further related resources, which are left out with it.
func (c *Client) BuildWithUploadReader(buildID string, alsoInclude ...string) func(context.Context) (*BuildResponse, error) {
	include := append([]string{"buildUpload"}, alsoInclude...)
	refused := false
	return func(ctx context.Context) (*BuildResponse, error) {
		if !refused {
			build, err := c.GetBuild(ctx, buildID, WithBuildInclude(include))
			var apiErr *APIError
			if !errors.As(err, &apiErr) || (apiErr.StatusCode != http.StatusBadRequest && apiErr.StatusCode != http.StatusForbidden) {
				return build, err
			}
			refused = true
		}
		return c.GetBuild(ctx, buildID)
	}
}

// WaitForBuildProcessingTo polls a build until processing completes, writing
// transient-error notices to stderr; nil means the process stderr. The build
// must be known to exist: App Store Connect can list a new build before it
// answers for its ID, so a 404 that names the build keeps the wait going.
func (c *Client) WaitForBuildProcessingTo(ctx context.Context, stderr io.Writer, buildID string, pollInterval time.Duration) (*BuildResponse, error) {
	buildID = strings.TrimSpace(buildID)
	if buildID == "" {
		return nil, fmt.Errorf("build ID is required")
	}
	if pollInterval <= 0 {
		pollInterval = 30 * time.Second
	}

	read := c.BuildWithUploadReader(buildID)
	build, err := PollUntilTolerant(ctx, pollInterval, func(ctx context.Context) (*BuildResponse, bool, error) {
		build, err := read(ctx)
		if IsMissingResourceOfType(err, "builds") {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}

		if err := BuildProcessingFailure(build); err != nil {
			return nil, false, err
		}
		if strings.EqualFold(strings.TrimSpace(build.Data.Attributes.ProcessingState), BuildProcessingStateValid) {
			return build, true, nil
		}
		return nil, false, nil
	}, PollOptions{Tolerate: IsTransientWaitError, Stderr: stderr})
	var processingFailure *buildProcessingFailure
	if errors.As(err, &processingFailure) {
		return processingFailure.build, err
	}
	return build, err
}
