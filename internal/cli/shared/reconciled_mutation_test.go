package shared

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

func TestRunReconciledMutationReadsAgainBeforeReplay(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	mutations := 0
	readbacks := 0

	value, status, err := RunReconciledMutation(
		context.Background(),
		func(context.Context) (string, error) {
			mutations++
			return "", &asc.RetryableError{Err: errors.New("ambiguous timeout")}
		},
		func(context.Context) (string, bool, error) {
			readbacks++
			return "localization-id", readbacks == 2, nil
		},
	)
	if err != nil {
		t.Fatalf("RunReconciledMutation() error: %v", err)
	}
	if value != "localization-id" || status != ReconciledMutationRecovered || mutations != 1 || readbacks != 2 {
		t.Fatalf("unexpected recovery: value=%q status=%q mutations=%d readbacks=%d", value, status, mutations, readbacks)
	}
}

func TestRunReconciledMutationSkipsReadbackOnReadOnlyAndAuthFailures(t *testing.T) {
	for _, wantErr := range []error{readonly.ErrRefused, asc.ErrUnauthorized, asc.ErrForbidden} {
		t.Run(wantErr.Error(), func(t *testing.T) {
			readbacks := 0
			_, _, err := RunReconciledMutation(
				context.Background(),
				func(context.Context) (string, error) {
					return "", wantErr
				},
				func(context.Context) (string, bool, error) {
					readbacks++
					return "existing-id", true, nil
				},
			)
			if !errors.Is(err, wantErr) {
				t.Fatalf("RunReconciledMutation() error = %v, want %v", err, wantErr)
			}
			if readbacks != 0 {
				t.Fatalf("expected 0 readback calls on %v, got %d", wantErr, readbacks)
			}
		})
	}
}

func TestRunReconciledMutationNoReplayStopsAfterNegativeReadback(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")

	mutations := 0
	readbacks := 0
	_, _, err := RunReconciledMutationNoReplayWith(
		context.Background(), DefaultDeps(), func(context.Context) (string, error) {
			mutations++
			return "", &asc.RetryableError{Err: &asc.APIError{StatusCode: http.StatusBadGateway}}
		},
		func(context.Context) (string, bool, error) {
			readbacks++
			return "", false, nil
		},
	)
	if err == nil {
		t.Fatal("expected ambiguous mutation error, got nil")
	}
	if mutations != 1 || readbacks != 2 {
		t.Fatalf("expected one mutation and two readbacks without replay, got mutations=%d readbacks=%d", mutations, readbacks)
	}
}

func TestRunReconciledMutationNoReplayRecoversOnDelayedReadback(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")

	mutations := 0
	readbacks := 0
	value, status, err := RunReconciledMutationNoReplayWith(
		context.Background(), DefaultDeps(), func(context.Context) (string, error) {
			mutations++
			return "", &asc.RetryableError{Err: &asc.APIError{StatusCode: http.StatusBadGateway}}
		},
		func(context.Context) (string, bool, error) {
			readbacks++
			return "subscription-id", readbacks == 2, nil
		},
	)
	if err != nil {
		t.Fatalf("RunReconciledMutationNoReplay() error: %v", err)
	}
	if value != "subscription-id" || status != ReconciledMutationRecovered || mutations != 1 || readbacks != 2 {
		t.Fatalf("unexpected delayed recovery: value=%q status=%q mutations=%d readbacks=%d", value, status, mutations, readbacks)
	}
}

func TestRunReconciledMutationNoReplayPreservesDeterministicFailure(t *testing.T) {
	mutations := 0
	readbacks := 0
	wantErr := &asc.APIError{StatusCode: http.StatusUnprocessableEntity, Code: "INVALID_PRICE"}
	_, _, err := RunReconciledMutationNoReplayWith(
		context.Background(), DefaultDeps(), func(context.Context) (string, error) {
			mutations++
			return "", wantErr
		},
		func(context.Context) (string, bool, error) {
			readbacks++
			return "", false, nil
		},
	)
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected original deterministic error, got %v", err)
	}
	if mutations != 1 || readbacks != 0 {
		t.Fatalf("expected one mutation and no readback for deterministic failure, got mutations=%d readbacks=%d", mutations, readbacks)
	}
}

func TestRunReconciledMutationReadbackFailureOutcome(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")

	ambiguous := &asc.RetryableError{Err: &asc.APIError{StatusCode: http.StatusBadGateway}}
	rejected := &asc.APIError{StatusCode: http.StatusUnprocessableEntity, Code: "ENTITY_ERROR"}
	tests := []struct {
		name          string
		replay        bool
		mutationErr   error
		failReadback  int
		wantUnknown   bool
		wantReadbacks int
	}{
		{name: "ambiguous send, immediate readback fails", mutationErr: ambiguous, failReadback: 1, wantUnknown: true, wantReadbacks: 1},
		{name: "ambiguous send, delayed readback fails", mutationErr: ambiguous, failReadback: 2, wantUnknown: true, wantReadbacks: 2},
		{name: "rejected send, replay readback fails", replay: true, mutationErr: rejected, failReadback: 1, wantReadbacks: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			readErr := errors.New("readback unavailable")
			readbacks := 0
			mutate := func(context.Context) (string, error) { return "", test.mutationErr }
			readback := func(context.Context) (string, bool, error) {
				readbacks++
				if readbacks == test.failReadback {
					return "", false, readErr
				}
				return "", false, nil
			}
			run := RunReconciledMutationNoReplayWith[string]
			if test.replay {
				run = RunReconciledMutationWith[string]
			}
			_, _, err := run(context.Background(), DefaultDeps(), mutate, readback)
			if _, unknown := errors.AsType[*MutationOutcomeUnknownError](err); unknown != test.wantUnknown {
				t.Fatalf("unknown outcome = %t, want %t: %v", unknown, test.wantUnknown, err)
			}
			if !errors.Is(err, test.mutationErr) || !errors.Is(err, readErr) {
				t.Fatalf("expected mutation and readback errors in chain, got %v", err)
			}
			if readbacks != test.wantReadbacks {
				t.Fatalf("readbacks = %d, want %d", readbacks, test.wantReadbacks)
			}
		})
	}
}

func TestRunReconciledMutationNoReplayDoesNotReadRateLimitRejection(t *testing.T) {
	mutations := 0
	readbacks := 0
	_, _, err := RunReconciledMutationNoReplayWith(
		context.Background(), DefaultDeps(), func(context.Context) (string, error) {
			mutations++
			return "", &asc.RetryableError{Err: &asc.APIError{Code: "RATE_LIMIT_EXCEEDED", StatusCode: http.StatusTooManyRequests}}
		},
		func(context.Context) (string, bool, error) {
			readbacks++
			return "", false, nil
		},
	)
	if err == nil {
		t.Fatal("expected rate-limit error, got nil")
	}
	if mutations != 1 || readbacks != 0 {
		t.Fatalf("expected one mutation and no readback for rate-limit rejection, got mutations=%d readbacks=%d", mutations, readbacks)
	}
}

func TestRunReconciledMutationNoReplayStaysUnknownWhenCanceled(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := DefaultDeps()
	d.After = func(time.Duration) <-chan time.Time { cancel(); return nil }
	sent := &asc.RetryableError{Err: errors.New("lost answer")}
	_, _, err := RunReconciledMutationNoReplayWith(ctx, d,
		func(context.Context) (string, error) { return "", sent },
		func(context.Context) (string, bool, error) { return "", false, nil })
	if _, unknown := errors.AsType[*MutationOutcomeUnknownError](err); !unknown || !errors.Is(err, context.Canceled) || !errors.Is(err, sent) {
		t.Fatalf("error = %v, want an unknown outcome that keeps the cancellation and the lost answer", err)
	}
}

func TestMutationReadbackDelayCapsRetryAfter(t *testing.T) {
	opts := asc.RetryOptions{BaseDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond}
	err := &asc.RetryableError{
		RetryAfter: time.Hour,
		Err:        &asc.APIError{StatusCode: http.StatusBadGateway},
	}

	if got := mutationReadbackDelay(opts, 0, err); got != opts.MaxDelay {
		t.Fatalf("mutationReadbackDelay() = %s, want %s", got, opts.MaxDelay)
	}
}

func TestRunReconciledMutationDoesNotRetryRateLimitRejection(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")

	mutations := 0
	readbacks := 0
	_, _, err := RunReconciledMutation(
		context.Background(),
		func(context.Context) (string, error) {
			mutations++
			return "", &asc.RetryableError{
				Err: &asc.APIError{Code: "RATE_LIMIT_EXCEEDED", StatusCode: http.StatusTooManyRequests},
			}
		},
		func(context.Context) (string, bool, error) {
			readbacks++
			return "", false, nil
		},
	)
	if err == nil {
		t.Fatal("expected rate-limit error, got nil")
	}
	if mutations != 1 {
		t.Fatalf("expected one mutation invocation after the client retry budget was exhausted, got %d", mutations)
	}
	if readbacks != 1 {
		t.Fatalf("expected one reconciliation readback for a rejected request, got %d", readbacks)
	}
	if !asc.IsRetryable(err) {
		t.Fatalf("expected retryable rate-limit error, got %v", err)
	}
	var statusErr interface{ HTTPStatusCode() int }
	if !errors.As(err, &statusErr) || statusErr.HTTPStatusCode() != http.StatusTooManyRequests {
		t.Fatalf("expected status 429 to remain inspectable, got %v", err)
	}
}

func TestRunReconciledMutationDoesNotWaitLongerThanTheRetryCap(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_MAX_DELAY", "2s")
	synctest.Test(t, func(t *testing.T) {
		started, mutations := time.Now(), 0
		_, _, err := RunReconciledMutation(
			context.Background(),
			func(context.Context) (string, error) {
				mutations++
				return "", &asc.RetryableError{Err: &asc.APIError{StatusCode: http.StatusServiceUnavailable}, RetryAfter: time.Hour}
			},
			func(context.Context) (string, bool, error) { return "", false, nil },
		)
		if waited := time.Since(started); mutations != 1 || waited != 0 {
			t.Errorf("sent %d mutations and waited %s, want one and no wait", mutations, waited)
		}
		if err == nil || !strings.Contains(err.Error(), "asked to wait 1h0m0s, longer than the 2s retry cap") || !asc.IsRetryable(err) {
			t.Errorf("error = %v, want the cap and the original failure", err)
		}
	})
}

func TestIsTransientMutationErrorRejectsUnhonoredRetryDelay(t *testing.T) {
	_, err := asc.WithRetry(context.Background(), func() (struct{}, error) {
		return struct{}{}, &asc.RetryableError{
			Err:        &asc.APIError{Code: "RATE_LIMIT_EXCEEDED", StatusCode: http.StatusTooManyRequests},
			RetryAfter: time.Hour,
		}
	}, asc.RetryOptions{MaxRetries: 1, BaseDelay: time.Millisecond, MaxDelay: time.Second})
	if err == nil {
		t.Fatal("expected unhonored Retry-After error, got nil")
	}
	if !asc.IsRetryDelayExceeded(err) {
		t.Fatalf("expected retry-delay marker, got %v", err)
	}
	if !asc.IsRetryable(err) {
		t.Fatalf("expected original retryable cause to remain inspectable, got %v", err)
	}
	if IsTransientMutationError(context.Background(), err) {
		t.Fatalf("expected unhonored Retry-After to be terminal to mutation recovery, got %v", err)
	}
}

func TestRunReconciledMutationDoesNotReplayRateLimitAfterRetryCancellation(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")

	rateErr := &asc.RetryableError{
		RetryAfter: time.Hour,
		Err:        &asc.APIError{Code: "RATE_LIMIT_EXCEEDED", StatusCode: http.StatusTooManyRequests},
	}
	mutationErr := fmt.Errorf("retry cancelled: %w", errors.Join(context.DeadlineExceeded, rateErr))
	mutations := 0
	readbacks := 0
	_, _, err := RunReconciledMutation(
		context.Background(),
		func(context.Context) (string, error) {
			mutations++
			return "", mutationErr
		},
		func(context.Context) (string, bool, error) {
			readbacks++
			return "", false, nil
		},
	)
	if err == nil {
		t.Fatal("expected retry cancellation error, got nil")
	}
	if mutations != 1 || readbacks != 1 {
		t.Fatalf("expected one mutation and one reconciliation readback, got mutations=%d readbacks=%d", mutations, readbacks)
	}
	if !errors.Is(err, context.DeadlineExceeded) || !asc.IsRetryable(err) {
		t.Fatalf("expected timeout and retryable causes to remain inspectable, got %v", err)
	}
	if got := asc.GetRetryAfter(err); got != time.Hour {
		t.Fatalf("expected Retry-After to remain inspectable, got %s", got)
	}
}

func TestRunReconciledMutationUsesFreshTimeoutForReplay(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "20ms")
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	mutations := 0
	readbacks := 0

	var value string
	var status ReconciledMutationStatus
	var err error
	synctest.Test(t, func(*testing.T) {
		value, status, err = RunReconciledMutation(
			context.Background(),
			func(ctx context.Context) (string, error) {
				mutations++
				if mutations == 1 {
					<-ctx.Done()
					return "", ctx.Err()
				}
				if err := ctx.Err(); err != nil {
					t.Errorf("replay received expired context: %v", err)
					return "", err
				}
				return "localization-id", nil
			},
			func(context.Context) (string, bool, error) {
				readbacks++
				return "", false, nil
			},
		)
	})
	if err != nil {
		t.Fatalf("RunReconciledMutation() error: %v", err)
	}
	if value != "localization-id" || status != ReconciledMutationApplied || mutations != 2 || readbacks != 2 {
		t.Fatalf("unexpected replay: value=%q status=%q mutations=%d readbacks=%d", value, status, mutations, readbacks)
	}
}

func TestRunReconciledMutationStopsDuringBackoffCancellation(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1h")
	t.Setenv("ASC_MAX_DELAY", "1h")
	ctx, cancel := context.WithCancel(context.Background())
	readbackDone := make(chan struct{})

	go func() {
		<-readbackDone
		cancel()
	}()
	_, _, err := RunReconciledMutation(
		ctx,
		func(context.Context) (string, error) {
			return "", &asc.RetryableError{Err: errors.New("temporary")}
		},
		func(context.Context) (string, bool, error) {
			close(readbackDone)
			return "", false, nil
		},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context canceled, got %v", err)
	}
}

func TestRunReconciledMutationRetriesReadbackChildDeadline(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "10ms")
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	readbacks := 0

	var value string
	var status ReconciledMutationStatus
	var err error
	synctest.Test(t, func(*testing.T) {
		value, status, err = RunReconciledMutation(
			context.Background(),
			func(context.Context) (string, error) {
				return "", &asc.RetryableError{Err: errors.New("ambiguous")}
			},
			func(ctx context.Context) (string, bool, error) {
				value, readErr := RetryReadWithFreshTimeout(ctx, func(requestCtx context.Context) (string, error) {
					readbacks++
					if readbacks == 1 {
						<-requestCtx.Done()
						return "", requestCtx.Err()
					}
					return "localization-id", nil
				})
				return value, value != "", readErr
			},
		)
	})
	if err != nil {
		t.Fatalf("RunReconciledMutation() error: %v", err)
	}
	if value != "localization-id" || status != ReconciledMutationRecovered || readbacks != 2 {
		t.Fatalf("unexpected recovery: value=%q status=%q readbacks=%d", value, status, readbacks)
	}
}

func TestRunReconciledMutationDoesNotStartAfterParentDeadline(t *testing.T) {
	mutations := 0
	var err error
	synctest.Test(t, func(*testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
		defer cancel()
		time.Sleep(time.Millisecond)

		_, _, err = RunReconciledMutation(
			ctx,
			func(context.Context) (string, error) {
				mutations++
				return "", nil
			},
			func(context.Context) (string, bool, error) { return "", false, nil },
		)
	})
	if !errors.Is(err, context.DeadlineExceeded) || mutations != 0 {
		t.Fatalf("expected parent deadline before mutation, err=%v mutations=%d", err, mutations)
	}
}
