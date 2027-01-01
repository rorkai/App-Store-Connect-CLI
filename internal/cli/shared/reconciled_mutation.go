package shared

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

// ReconciledMutationStatus describes whether a mutation response was observed
// directly or inferred from a matching readback after an ambiguous failure.
type ReconciledMutationStatus string

const (
	ReconciledMutationApplied   ReconciledMutationStatus = "applied"
	ReconciledMutationRecovered ReconciledMutationStatus = "reconciled"
)

// RunReconciledMutation executes a mutation with a fresh request deadline. If
// the mutation fails ambiguously, it reads state immediately and once more
// after backoff before replaying the mutation. Readback callbacks may span
// pagination and are responsible for fresh per-request deadlines.
func RunReconciledMutation[T any](
	ctx context.Context,
	mutate func(context.Context) (T, error),
	readback func(context.Context) (T, bool, error),
) (T, ReconciledMutationStatus, error) {
	return runReconciledMutation(ctx, ContextWithTimeout, time.After, mutate, readback, true)
}

// RunReconciledMutationWith is RunReconciledMutation with each mutation's
// deadline from d.Timeout and the backoff on d.After.
func RunReconciledMutationWith[T any](
	ctx context.Context,
	d *Deps,
	mutate func(context.Context) (T, error),
	readback func(context.Context) (T, bool, error),
) (T, ReconciledMutationStatus, error) {
	return runReconciledMutation(ctx, d.Timeout, d.After, mutate, readback, true)
}

// MutationOutcomeUnknownError marks an ambiguous mutation that was sent once
// and whose readbacks could not prove it applied. Callers must check state
// before sending it again.
type MutationOutcomeUnknownError struct {
	Err error
}

func (e *MutationOutcomeUnknownError) Error() string { return e.Err.Error() }

func (e *MutationOutcomeUnknownError) Unwrap() error { return e.Err }

// RunReconciledMutationNoReplayWith executes an ambiguous mutation once and
// uses immediate and one delayed readback to determine whether that attempt
// applied. It never replays a mutation after a negative readback; an unproven
// attempt returns a *MutationOutcomeUnknownError.
// Deterministic failures are returned directly so strict API errors keep their
// existing classification. The mutation's deadline comes from d.Timeout and the
// backoff runs on d.After.
func RunReconciledMutationNoReplayWith[T any](
	ctx context.Context,
	d *Deps,
	mutate func(context.Context) (T, error),
	readback func(context.Context) (T, bool, error),
) (T, ReconciledMutationStatus, error) {
	return runReconciledMutation(ctx, d.Timeout, d.After, mutate, readback, false)
}

// RunReconciledMultiRequestMutationWith reconciles a mutation whose callback
// sets deadlines for its own requests. Its eligibility reads, backoff and write
// share the caller's context. replay allows replay after an ambiguous failure.
func RunReconciledMultiRequestMutationWith[T any](
	ctx context.Context,
	d *Deps,
	mutate func(context.Context) (T, error),
	readback func(context.Context) (T, bool, error),
	replay bool,
) (T, ReconciledMutationStatus, error) {
	return runReconciledMutation(ctx, context.WithCancel, d.After, mutate, readback, replay)
}

func runReconciledMutation[T any](
	ctx context.Context,
	timeout func(context.Context) (context.Context, context.CancelFunc),
	after func(time.Duration) <-chan time.Time,
	mutate func(context.Context) (T, error),
	readback func(context.Context) (T, bool, error),
	replay bool,
) (T, ReconciledMutationStatus, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, "", err
	}

	retryOpts := asc.ResolveRetryOptions()
	for retry := 0; ; retry++ {
		value, mutationErr := runMutationWithFreshTimeout(ctx, timeout, mutate)
		if mutationErr == nil {
			return value, ReconciledMutationApplied, nil
		}
		if err := ctx.Err(); err != nil {
			return zero, "", err
		}
		if errors.Is(mutationErr, readonly.ErrRefused) || errors.Is(mutationErr, asc.ErrUnauthorized) || errors.Is(mutationErr, asc.ErrForbidden) {
			return zero, "", mutationErr
		}
		if asc.IsUnreadableWriteResponse(mutationErr) {
			// App Store Connect accepted the write, so only readback may settle it.
			replay = false
		}
		if !replay && !isAmbiguousMutationError(ctx, mutationErr) {
			return zero, "", mutationErr
		}

		value, matches, readErr := runMutationReadback(ctx, readback)
		if readErr != nil {
			return zero, "", readbackFailure(ctx, "mutation and readback", mutationErr, readErr)
		}
		if matches {
			return value, ReconciledMutationRecovered, nil
		}
		if !replay {
			if retry >= retryOpts.MaxRetries {
				return zero, "", &MutationOutcomeUnknownError{Err: mutationErr}
			}
			if err := sleepForMutationRetry(ctx, after, mutationReadbackDelay(retryOpts, retry, mutationErr)); err != nil {
				return zero, "", &MutationOutcomeUnknownError{Err: errors.Join(err, mutationErr)}
			}

			value, matches, readErr = runMutationReadback(ctx, readback)
			if readErr != nil {
				return zero, "", readbackFailure(ctx, "mutation and pre-retry readback", mutationErr, readErr)
			}
			if matches {
				return value, ReconciledMutationRecovered, nil
			}
			return zero, "", &MutationOutcomeUnknownError{Err: mutationErr}
		}
		if isRateLimitRejection(mutationErr) || !IsTransientMutationError(ctx, mutationErr) || retry >= retryOpts.MaxRetries {
			return zero, "", mutationErr
		}
		if err := RetryAfterOverCap(mutationErr); err != nil {
			return zero, "", err
		}

		if err := sleepForMutationRetry(ctx, after, mutationRetryDelay(retryOpts, retry, mutationErr)); err != nil {
			return zero, "", err
		}

		value, matches, readErr = runMutationReadback(ctx, readback)
		if readErr != nil {
			return zero, "", readbackFailure(ctx, "mutation and pre-retry readback", mutationErr, readErr)
		}
		if matches {
			return value, ReconciledMutationRecovered, nil
		}
	}
}

// readbackFailure reports a failed readback. After an ambiguous send the
// mutation may have applied, so the outcome stays unknown.
func readbackFailure(ctx context.Context, step string, mutationErr, readErr error) error {
	err := fmt.Errorf("%s failed: %w", step, errors.Join(mutationErr, readErr))
	if isAmbiguousMutationError(ctx, mutationErr) {
		return &MutationOutcomeUnknownError{Err: err}
	}
	return err
}

func isAmbiguousMutationError(parent context.Context, err error) bool {
	return asc.IsUnreadableSuccessResponse(err) || (!isRateLimitRejection(err) && IsTransientMutationError(parent, err))
}

func isRateLimitRejection(err error) bool {
	if !asc.IsRetryable(err) {
		return false
	}
	var statusErr interface{ HTTPStatusCode() int }
	return errors.As(err, &statusErr) && statusErr.HTTPStatusCode() == http.StatusTooManyRequests
}

func runMutationWithFreshTimeout[T any](ctx context.Context, timeout func(context.Context) (context.Context, context.CancelFunc), mutate func(context.Context) (T, error)) (T, error) {
	requestCtx, cancel := timeout(ctx)
	defer cancel()
	return mutate(requestCtx)
}

func runMutationReadback[T any](ctx context.Context, readback func(context.Context) (T, bool, error)) (T, bool, error) {
	return readback(ctx)
}

// IsTransientMutationError reports whether a mutation can be retried after
// state readback while the parent operation remains healthy.
func IsTransientMutationError(parent context.Context, err error) bool {
	if asc.IsRetryBudgetExhausted(err) {
		return false
	}
	if asc.IsRetryDelayExceeded(err) || asc.IsHourlyLimitUsedUp(err) {
		return false
	}
	if asc.IsRetryable(err) {
		return true
	}
	return parent.Err() == nil && errors.Is(err, context.DeadlineExceeded)
}

// RetryAfterOverCap returns an error that explains why err is not retried when
// App Store Connect asked to wait longer than ASC_MAX_DELAY, or nil. err is a
// transient failure of a write. Unless the rate limit refused it, that write
// may have been saved, so the result is a *MutationOutcomeUnknownError.
func RetryAfterOverCap(err error) error {
	delay, limit := asc.GetRetryAfter(err), asc.ResolveRetryOptions().MaxDelay
	if delay <= limit {
		return nil
	}
	capped := fmt.Errorf("not retried: App Store Connect asked to wait %s, longer than the %s retry cap (raise ASC_MAX_DELAY to wait longer): %w", delay, limit, err)
	if isRateLimitRejection(err) {
		return capped
	}
	return &MutationOutcomeUnknownError{Err: capped}
}

func mutationRetryDelay(opts asc.RetryOptions, retry int, err error) time.Duration {
	if delay := asc.GetRetryAfter(err); delay > 0 {
		return delay
	}
	return asc.BackoffDelay(opts.BaseDelay, opts.MaxDelay, retry)
}

func mutationReadbackDelay(opts asc.RetryOptions, retry int, err error) time.Duration {
	delay := mutationRetryDelay(opts, retry, err)
	if opts.MaxDelay > 0 && delay > opts.MaxDelay {
		return opts.MaxDelay
	}
	return delay
}

func sleepForMutationRetry(ctx context.Context, after func(time.Duration) <-chan time.Time, delay time.Duration) error {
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
