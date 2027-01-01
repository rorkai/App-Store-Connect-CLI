package shared

import (
	"context"
	"errors"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

type jsonRecoveryHintCarrier interface {
	error
	jsonRecoveryHint() JSONHint
}

// JSONHint is recovery guidance for the JSON error envelope. JSON output is
// read by agents and logs, so it must be source-defined text with placeholders
// only: never invocation values or provider text. Untyped string constants
// convert implicitly; any other value needs an explicit JSONHint conversion,
// which TestJSONHintConversionsAreReviewed requires to be reviewed.
type JSONHint string

type jsonRecoveryError struct {
	error
	hint JSONHint
}

func (e jsonRecoveryError) Unwrap() error              { return e.error }
func (e jsonRecoveryError) jsonRecoveryHint() JSONHint { return e.hint }

// WithJSONRecoveryHint attaches source-defined guidance for the JSON envelope.
func WithJSONRecoveryHint(err error, hint JSONHint) error {
	if err == nil || hint == "" {
		return err
	}
	return jsonRecoveryError{error: err, hint: hint}
}

// WithRecoveryHints adds textHint to the text error and jsonHint to the JSON
// envelope. textHint may name invocation values; jsonHint may not.
func WithRecoveryHints(err error, textHint string, jsonHint JSONHint) error {
	return WithJSONRecoveryHint(&HintedError{Err: err, Hint: textHint}, jsonHint)
}

// WithDeleteRefusalHint adds hint when App Store Connect answers a delete with
// "You cannot delete the ...", which names no reason and no other way.
func WithDeleteRefusalHint(err error, hint JSONHint) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || !strings.Contains(strings.ToLower(apiErr.Detail), "you cannot delete the ") {
		return err
	}
	return WithRecoveryHints(err, string(hint), hint)
}

// WithRecoveryTemplate adds hint to the JSON envelope as written, with its
// placeholders, and to the text error with each placeholder replaced by its
// value. replacements alternates placeholder and value, as in
// strings.NewReplacer.
func WithRecoveryTemplate(err error, hint JSONHint, replacements ...string) error {
	return WithRecoveryHints(err, strings.NewReplacer(replacements...).Replace(string(hint)), hint)
}

// WithNotFoundRecovery classifies an App Store Connect 404 as a missing
// resource selected by parameter and adds hint, which names the command that
// lists valid IDs, to the text and JSON errors. Any other error, or a 404
// already classified, is returned unchanged.
func WithNotFoundRecovery(err error, parameter string, hint JSONHint) error {
	if !asc.IsNotFound(err) {
		return err
	}
	if _, ok := DiagnosticFromError(err); ok {
		return err
	}
	return WithDiagnostic(WithRecoveryHints(err, string(hint), hint), DiagnosticResourceNotFound, parameter)
}

// WithParentIDRecovery makes cmd explain flagName with hint when App Store
// Connect reports the resourceType it selects as missing. A missing child of an
// existing parent, and a read that continues with --next, stay unexplained.
func WithParentIDRecovery(cmd *ffcli.Command, resourceType, flagName string, hint JSONHint) *ffcli.Command {
	exec := cmd.Exec
	cmd.Exec = func(ctx context.Context, args []string) error {
		err := exec(ctx, args)
		if requestedNextURL(cmd.FlagSet) != "" || !asc.IsMissingResourceOfType(err, resourceType) || strings.TrimSpace(cmd.FlagSet.Lookup(flagName).Value.String()) == "" {
			return err
		}
		return WithNotFoundRecovery(err, "--"+flagName, hint)
	}
	return cmd
}

// JSONRecoveryHint reads only guidance explicitly provided for JSON output.
func JSONRecoveryHint(err error) string {
	return string(CarriedJSONHint(err))
}

// CarriedJSONHint returns err's JSON recovery hint for reuse in a new one.
func CarriedJSONHint(err error) JSONHint {
	if recovery, ok := errors.AsType[jsonRecoveryHintCarrier](err); ok {
		return recovery.jsonRecoveryHint()
	}
	return ""
}
