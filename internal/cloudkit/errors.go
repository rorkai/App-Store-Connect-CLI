package cloudkit

import "errors"

// ErrManagementToken indicates cktool had no CloudKit management token or
// Apple rejected the one it used.
var ErrManagementToken = errors.New("CloudKit management token missing or rejected")
