package cloudkit

import "errors"

var (
	// ErrMissingCredentials indicates no usable CloudKit credentials were found.
	ErrMissingCredentials = errors.New("missing CloudKit credentials")
	// ErrCredentialsNotFound indicates a named or typed CloudKit credential does not exist.
	ErrCredentialsNotFound = errors.New("CloudKit credentials not found")
)
