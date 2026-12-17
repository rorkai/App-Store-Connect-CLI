// Package inputerror holds the sentinel that marks an error about input the
// operator did not supply, so callers can tell missing input from a rejected
// value by type rather than by reading the message.
package inputerror

import "errors"

// ErrRequired marks an error about missing input. Wrap it where the message
// says the input is required, as fmt.Errorf("--name is %w", ErrRequired);
// it prints as "required", so the message text is unchanged.
var ErrRequired = errors.New("required")
