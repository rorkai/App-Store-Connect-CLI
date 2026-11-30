package shared

import (
	"errors"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

type jsonRecoveryHintCarrier interface {
	error
	jsonRecoveryHint() string
}

type jsonRecoveryError struct {
	error
	hint string
}

func (e jsonRecoveryError) Unwrap() error            { return e.error }
func (e jsonRecoveryError) jsonRecoveryHint() string { return e.hint }

// WithJSONRecoveryHint attaches source-defined guidance for the JSON envelope.
// The hint must not include arbitrary provider text or invocation values.
func WithJSONRecoveryHint(err error, hint string) error {
	if err == nil || hint == "" {
		return err
	}
	return jsonRecoveryError{error: err, hint: hint}
}

// WithNotFoundRecovery classifies an App Store Connect 404 as a missing
// resource selected by parameter and adds hint, which names the command that
// lists valid IDs, to the text and JSON errors. Any other error is returned
// unchanged. The hint must not include invocation values.
func WithNotFoundRecovery(err error, parameter, hint string) error {
	if !asc.IsNotFound(err) {
		return err
	}
	return WithDiagnostic(WithJSONRecoveryHint(&HintedError{Err: err, Hint: hint}, hint), DiagnosticResourceNotFound, parameter)
}

// JSONRecoveryHint reads only guidance explicitly provided for JSON output.
func JSONRecoveryHint(err error) string {
	if recovery, ok := errors.AsType[jsonRecoveryHintCarrier](err); ok {
		return recovery.jsonRecoveryHint()
	}
	return ""
}
