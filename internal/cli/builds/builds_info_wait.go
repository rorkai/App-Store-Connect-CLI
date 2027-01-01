package builds

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// waitForBuildInfo polls an app-scoped selector until a matching build is
// visible, using the builds wait discovery loop. A wait that times out stays a
// not-found result and names the upload it saw plus the builds wait command.
func waitForBuildInfo(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	opts ResolveBuildOptions,
	timeout time.Duration,
	pollInterval time.Duration,
) (*asc.BuildResponse, error) {
	timeoutCtx, cancel := shared.ContextWithTimeoutDuration(ctx, timeout)
	defer cancel()
	waitCtx, cancelToken := shared.WaitWithinToken(timeoutCtx, d.IO.ErrOut, client)
	defer cancelToken()

	selector := appBuildWaitSelector{
		Latest:           opts.Latest,
		Version:          opts.Version,
		BuildNumber:      opts.BuildNumber,
		ProcessingStates: opts.ProcessingStateValues,
		ExcludeExpired:   opts.ExcludeExpired,
	}
	if opts.Platform != "" {
		platform, err := shared.NormalizeAppStoreVersionPlatform(opts.Platform)
		if err != nil {
			return nil, d.UsageErr(err)
		}
		selector.Platform = platform
	}
	appID, err := shared.ResolveScopedAppID(waitCtx, client, d.ResolveAppSelector(opts.AppID))
	if err != nil {
		return nil, shared.WaitLookupError(waitCtx, err)
	}
	selector.AppID = appID
	if selector.BuildNumber != "" && selector.Platform == "" {
		selector.Platform, err = inferBuildPlatform(waitCtx, d, client, appID)
	}

	var observed buildWaitObservation
	var buildResp *asc.BuildResponse
	if err == nil {
		buildResp, err = waitForBuildDiscovery(waitCtx, d, client, selector, pollInterval, &observed)
	}
	if err == nil || waitCtx.Err() == nil || !errors.Is(err, context.DeadlineExceeded) {
		return buildResp, err
	}

	prefix := fmt.Sprintf("timed out after %s waiting for a matching build to appear", timeout)
	if end := shared.WaitTokenEnd(waitCtx); end != nil {
		prefix = fmt.Sprintf("stopped waiting for a matching build to appear: %v", end)
	}
	if failure := shared.BuildUploadFailureError(observed.upload); failure != nil {
		return nil, fmt.Errorf("%s; %w", prefix, failure)
	}
	state := buildWaitNothingVisibleState + "; " + buildWaitNothingVisibleAdvice(selector)
	if observed.upload != nil {
		state = describeBuildWaitPendingUpload(buildWaitPendingUpload(observed.upload))
	}
	notFound := shared.NewErrorWithCause(
		fmt.Errorf("%s; %s; %s", prefix, state, shared.BuildsWaitHint(appID, selector.Version, selector.BuildNumber, selector.Platform)),
		asc.ErrNotFound,
	)
	if shared.WaitTokenEnd(waitCtx) != nil {
		return nil, shared.WithJSONRecoveryHint(notFound, tokenEndJSONHint)
	}
	return nil, notFound
}
