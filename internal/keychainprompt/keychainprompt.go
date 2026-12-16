// Package keychainprompt limits macOS Keychain prompts for runs that have no
// terminal: it turns them off where nobody can answer an "Always Allow" dialog,
// and elsewhere makes concurrent runs wait on one dialog instead of each
// opening their own.
package keychainprompt

import "errors"

// ErrInteractionNotAllowed reports a keychain item that needs the user's
// approval while prompts are off, or that was not approved in time.
var ErrInteractionNotAllowed = errors.New("keychain interaction not allowed")

// ErrAccessDenied reports a keychain approval dialog the user denied or
// cancelled.
var ErrAccessDenied = errors.New("keychain access denied")
