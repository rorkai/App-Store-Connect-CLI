package xcodecloud

import (
	"errors"
	"fmt"
)

var ErrTriggerOutcomeUnknown = errors.New("could not confirm whether Xcode Cloud started the build")

// RawTriggerError keeps request values out of both hints for raw API calls.
func RawTriggerError(err error) error {
	return buildRunRecovery(fmt.Errorf("%w: %w", ErrTriggerOutcomeUnknown, err), "WORKFLOW_ID", "")
}
