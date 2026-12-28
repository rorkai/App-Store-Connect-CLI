package screenshots

import "fmt"

// KoubouSetupError reports a Koubou install that asc cannot use until the
// caller sets it up. NextStep says how.
type KoubouSetupError struct {
	Err      error
	NextStep string
}

func (e *KoubouSetupError) Error() string { return e.Err.Error() }
func (e *KoubouSetupError) Unwrap() error { return e.Err }

func errKoubouNotFound() error {
	return &KoubouSetupError{
		Err: fmt.Errorf(
			"kou binary not found; install pinned Koubou %s first (%s)",
			pinnedKoubouVersion,
			pinnedKoubouInstallCommand(),
		),
		NextStep: fmt.Sprintf("Install Koubou with `%s`, then run `%s`.", pinnedKoubouInstallCommand(), pinnedKoubouSetupFramesCommand()),
	}
}

// FramedDirectoryError reports a framed directory that could not be read.
type FramedDirectoryError struct{ Err error }

func (e *FramedDirectoryError) Error() string { return "read framed directory: " + e.Err.Error() }
func (e *FramedDirectoryError) Unwrap() error { return e.Err }

// FrameInput identifies a caller-supplied frame input.
type FrameInput string

const (
	FrameInputScreenshot FrameInput = "screenshot"
	FrameInputConfig     FrameInput = "config"
)

// FrameInputError reports that a caller-supplied frame input could not be
// read. Its message is the wrapped error's message.
type FrameInputError struct {
	Input FrameInput
	Err   error
}

func (e *FrameInputError) Error() string { return e.Err.Error() }
func (e *FrameInputError) Unwrap() error { return e.Err }

func newFrameInputError(input FrameInput, err error) error {
	return &FrameInputError{Input: input, Err: err}
}
