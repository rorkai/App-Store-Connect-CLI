package cloudkit

import "errors"

// ErrManagementToken indicates cktool had no CloudKit management token or
// Apple rejected the one it used.
var ErrManagementToken = errors.New("CloudKit management token missing or rejected")

// ErrManagementAPIAuth indicates the CloudKit management API request had no
// token in CLOUDKIT_MANAGEMENT_TOKEN, or Apple rejected or denied the token.
var ErrManagementAPIAuth = errors.New("CloudKit management API request not authorized")
