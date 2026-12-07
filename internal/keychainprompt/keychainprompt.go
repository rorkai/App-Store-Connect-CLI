// Package keychainprompt turns off macOS Keychain prompts for runs that have
// no terminal, so a keychain item this binary is not yet trusted to read fails
// instead of opening an "Always Allow" dialog nobody may be there to answer.
package keychainprompt

import "errors"

// ErrInteractionNotAllowed reports a keychain item that needs the user's
// approval while prompts are off.
var ErrInteractionNotAllowed = errors.New("keychain interaction not allowed")
