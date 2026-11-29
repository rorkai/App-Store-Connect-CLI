package shared

import "errors"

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

// JSONRecoveryHint reads only guidance explicitly provided for JSON output.
func JSONRecoveryHint(err error) string {
	if recovery, ok := errors.AsType[jsonRecoveryHintCarrier](err); ok {
		return recovery.jsonRecoveryHint()
	}
	return ""
}
