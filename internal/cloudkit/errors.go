package cloudkit

import "errors"

// ErrManagementToken indicates cktool had no CloudKit management token or
// Apple rejected the one it used.
var ErrManagementToken = errors.New("CloudKit management token missing or rejected")

// ErrServerKey indicates no CloudKit server-to-server key was given or
// CloudKit Web Services rejected it.
var ErrServerKey = errors.New("CloudKit server-to-server key missing or rejected")
