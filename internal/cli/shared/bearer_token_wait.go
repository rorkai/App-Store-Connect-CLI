package shared

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// waitTokenMargin ends a wait shortly before its token expires, so its last
// request does not reach Apple with an expired token.
const waitTokenMargin = 5 * time.Second

// WaitTokenEndError ends a wait whose token from ASC_BEARER_TOKEN expires
// before the wait does. It is a deadline, not a rejected credential.
type WaitTokenEndError struct{ expiresAt time.Time }

func (e *WaitTokenEndError) Error() string {
	return fmt.Sprintf("the token in %s expires at %s and asc cannot renew it; set %s to a command that prints a new one", bearerTokenEnvVar, e.expiresAt.UTC().Format(time.RFC3339), bearerTokenCommandEnv)
}

func (e *WaitTokenEndError) Is(target error) bool { return target == context.DeadlineExceeded }

func (e *WaitTokenEndError) Timeout() bool { return true }

// WaitWithinToken ends ctx when the token client sends expires, if asc cannot
// renew it, and says so once per client on stderr. WaitTokenEnd tells this end
// from the wait's own timeout.
func WaitWithinToken(ctx context.Context, stderr io.Writer, client *asc.Client) (context.Context, context.CancelFunc) {
	expiresAt, ok := client.UnrenewableTokenExpiry()
	if !ok {
		return ctx, func() {}
	}
	if deadline, bounded := ctx.Deadline(); bounded && !expiresAt.Before(deadline) {
		return ctx, func() {}
	}
	end := expiresAt.Add(-waitTokenMargin)
	if !time.Now().Before(end) {
		// Use what is left of the token: the first check may already succeed.
		end = expiresAt
	}
	cause := &WaitTokenEndError{expiresAt: expiresAt}
	if stderr != nil && client.FirstTokenExpiryNotice() {
		fmt.Fprintf(stderr, "Note: this wait can end early: %v.\n", cause)
	}
	return context.WithDeadlineCause(ctx, end, cause)
}

// WaitLookupError reports a lookup before the first check of a wait that the
// end of its token stopped. Such a lookup fails as an expired token, whether
// its context or the client noticed the end first.
func WaitLookupError(ctx context.Context, err error) error {
	end := WaitTokenEnd(ctx)
	if end == nil || !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, asc.ErrBearerTokenExpired) {
		return err
	}
	return NewErrorWithCause(errors.New(end.Error()), asc.ErrBearerTokenExpired)
}

// WaitTokenEnd returns the token end that ended ctx, or nil when ctx is still
// open or ended for another reason.
func WaitTokenEnd(ctx context.Context) *WaitTokenEndError {
	end, _ := errors.AsType[*WaitTokenEndError](context.Cause(ctx))
	return end
}
