package shared

import (
	"errors"
	"net/http"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// ErrMissingWebSession reports that an `asc web` command needs a signed-in
// Apple web session that is not cached and cannot be created without a
// terminal. It keeps the usage exit code that this failure has always had, but
// it is not reported by the command and does not wrap flag.ErrHelp: the root
// renderer prints its message and hint instead of the command's usage page.
var ErrMissingWebSession = errors.New("missing Apple web session")

// MissingWebSessionError is the rendered form of ErrMissingWebSession. Hint
// carries the next step the root error renderer prints after the message.
type MissingWebSessionError struct {
	Message string
	Hint    string
}

func (e *MissingWebSessionError) Error() string { return e.Message }

// Is lets errors.Is match ErrMissingWebSession through any wrapping.
func (e *MissingWebSessionError) Is(target error) bool { return target == ErrMissingWebSession }

// UsageErrorKind classifies the failure as missing required input, as the
// usage errors it replaced were, so telemetry and command diagnostics keep
// their classification.
func (e *MissingWebSessionError) UsageErrorKind() UsageErrorKind { return UsageErrorMissingRequired }

// WebBrokerRefusalHint is the next step after a web session broker refuses a
// request (403). The broker decides what a lent session may send, so neither
// a retry nor a new sign-in changes its answer.
const WebBrokerRefusalHint = "The web session broker does not lend this request, so do not retry or sign in again; do this step in App Store Connect (https://appstoreconnect.apple.com) or ask the broker's owner."

// ExplainWebBrokerRefusal types a web session broker's 403 as
// dependency_failed with WebBrokerRefusalHint, unless the command already gave
// it a more specific next step. It returns any other error unchanged.
func ExplainWebBrokerRefusal(err error) error {
	refusal, ok := errors.AsType[*web.BrokerError](err)
	if !ok || refusal.Status != http.StatusForbidden {
		return err
	}
	if _, hinted := errors.AsType[*HintedError](err); hinted {
		return err
	}
	return WithDiagnostic(
		WithJSONRecoveryHint(&HintedError{Err: err, Hint: WebBrokerRefusalHint}, WebBrokerRefusalHint),
		DiagnosticDependencyFailed,
		"",
	)
}
