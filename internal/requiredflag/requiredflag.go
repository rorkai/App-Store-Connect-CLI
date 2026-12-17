// Package requiredflag types a missing required command-line flag where the
// error is created, so every layer that reports it, including packages below
// the CLI, keeps the flag it names.
package requiredflag

import "errors"

// MissingError reports that a required flag was not given.
type MissingError struct {
	// Flag is the missing flag, such as "--app".
	Flag    string
	message string
}

func (e *MissingError) Error() string { return e.message }

// New returns a MissingError whose text is "<flag> is required".
func New(flag string) error {
	return &MissingError{Flag: flag, message: flag + " is required"}
}

// NewWithMessage returns a MissingError with a message that adds a note, such
// as "--app is required (or set ASC_APP_ID)".
func NewWithMessage(flag, message string) error {
	return &MissingError{Flag: flag, message: message}
}

// Flag returns the missing flag err reports, or "" when err does not report
// one.
func Flag(err error) string {
	if missing, ok := errors.AsType[*MissingError](err); ok {
		return missing.Flag
	}
	return ""
}
