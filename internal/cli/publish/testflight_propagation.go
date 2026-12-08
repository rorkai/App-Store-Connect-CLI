package publish

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

var postUploadBuildPropagationBackoffs = []time.Duration{
	0,
	2 * time.Second,
	4 * time.Second,
	8 * time.Second,
	16 * time.Second,
	30 * time.Second,
}

var addUploadedBuildBetaGroupsFn = addUploadedBuildBetaGroups

type postUploadBuildDistributionClient interface {
	GetBuild(ctx context.Context, buildID string, opts ...asc.BuildOption) (*asc.BuildResponse, error)
	AddBetaGroupsToBuildWithNotify(ctx context.Context, buildID string, groupIDs []string, notify bool) (asc.BuildBetaGroupsNotificationAction, error)
}

type postUploadBuildPropagationRetryPolicy struct {
	Backoffs         []time.Duration
	Wait             func(context.Context, time.Duration) error
	DiagnosticWriter io.Writer
	BuildLabel       string
}

type postUploadBuildProcessingFailure struct {
	build *asc.BuildResponse
	state string
}

func (e *postUploadBuildProcessingFailure) Error() string {
	return fmt.Sprintf("build processing failed: %s", e.state)
}
func (e *postUploadBuildProcessingFailure) ValidationFailure() bool { return true }
func (e *postUploadBuildProcessingFailure) Diagnostic() shared.Diagnostic {
	return shared.Diagnostic{Code: shared.DiagnosticStateNotReady}
}

func addUploadedBuildBetaGroups(
	ctx context.Context,
	d *shared.Deps,
	client postUploadBuildDistributionClient,
	buildID string,
	groups []shared.ResolvedBetaGroup,
	opts shared.AddBuildBetaGroupsOptions,
) (*shared.AddBuildBetaGroupsResult, error) {
	return addBuildBetaGroupsWithPropagation(ctx, d, client, buildID, groups, opts, "Uploaded TestFlight build")
}

func addBuildBetaGroupsWithPropagation(
	ctx context.Context,
	d *shared.Deps,
	client postUploadBuildDistributionClient,
	buildID string,
	groups []shared.ResolvedBetaGroup,
	opts shared.AddBuildBetaGroupsOptions,
	buildLabel string,
) (*shared.AddBuildBetaGroupsResult, error) {
	return addUploadedBuildBetaGroupsWithPolicy(ctx, client, buildID, groups, opts, postUploadBuildPropagationRetryPolicy{
		Backoffs: postUploadBuildPropagationBackoffs,
		Wait: func(ctx context.Context, delay time.Duration) error {
			return waitForPostUploadBuildPropagation(ctx, d.After, delay)
		},
		DiagnosticWriter: d.IO.ErrOut,
		BuildLabel:       buildLabel,
	})
}

func addUploadedBuildBetaGroupsWithPolicy(
	ctx context.Context,
	client postUploadBuildDistributionClient,
	buildID string,
	groups []shared.ResolvedBetaGroup,
	opts shared.AddBuildBetaGroupsOptions,
	policy postUploadBuildPropagationRetryPolicy,
) (*shared.AddBuildBetaGroupsResult, error) {
	for retryIndex := 0; ; retryIndex++ {
		result, err := shared.AddBuildBetaGroups(ctx, client, buildID, groups, opts)
		if err == nil {
			return result, nil
		}
		if !isPostUploadBuildPropagationError(err, buildID) {
			return nil, err
		}

		confirmedBuild, confirmErr := client.GetBuild(ctx, buildID)
		if confirmErr != nil {
			return nil, fmt.Errorf("build %q could not be confirmed after beta-group relationship returned build-not-found: %w", buildID, confirmErr)
		}
		if confirmedBuild == nil || strings.TrimSpace(confirmedBuild.Data.ID) != strings.TrimSpace(buildID) {
			return nil, fmt.Errorf("build %q could not be confirmed after beta-group relationship returned build-not-found: response did not contain the requested build", buildID)
		}
		confirmedState := strings.ToUpper(strings.TrimSpace(confirmedBuild.Data.Attributes.ProcessingState))
		if confirmedState == asc.BuildProcessingStateFailed || confirmedState == asc.BuildProcessingStateInvalid {
			return nil, &postUploadBuildProcessingFailure{build: confirmedBuild, state: confirmedState}
		}
		if retryIndex >= len(policy.Backoffs) {
			kind := "uploaded build"
			if policy.BuildLabel != "" && !strings.HasPrefix(strings.ToLower(policy.BuildLabel), "uploaded") {
				kind = "build"
			}
			return nil, fmt.Errorf("beta-group relationship still reported %s %q missing after %d attempts: %w", kind, buildID, retryIndex+1, err)
		}
		delay := policy.Backoffs[retryIndex]
		writePostUploadBuildPropagationDiagnostic(policy.DiagnosticWriter, policy.BuildLabel, buildID, retryIndex+2, len(policy.Backoffs)+1, delay)
		if waitErr := policy.Wait(ctx, delay); waitErr != nil {
			return nil, fmt.Errorf("wait to retry beta-group relationship for build %q: %w", buildID, waitErr)
		}
	}
}

func writePostUploadBuildPropagationDiagnostic(writer io.Writer, buildLabel, buildID string, attempt, totalAttempts int, delay time.Duration) {
	if writer == nil {
		return
	}
	if strings.TrimSpace(buildLabel) == "" {
		buildLabel = "Uploaded TestFlight build"
	}
	waitDescription := "immediately"
	if delay > 0 {
		waitDescription = "in " + delay.String()
	}
	fmt.Fprintf(
		writer,
		"%s %s is still propagating; retrying beta-group assignment (attempt %d/%d) %s.\n",
		buildLabel,
		shared.SanitizeTerminal(buildID),
		attempt,
		totalAttempts,
		waitDescription,
	)
}

func isPostUploadBuildPropagationError(err error, buildID string) bool {
	return shared.IsBuildBetaGroupBuildNotFoundError(err, buildID)
}

func waitForPostUploadBuildPropagation(ctx context.Context, after func(time.Duration) <-chan time.Time, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay <= 0 {
		return nil
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-after(delay):
		return nil
	}
}
