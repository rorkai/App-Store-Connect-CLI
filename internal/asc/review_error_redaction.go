package asc

import (
	"context"
	"strings"
)

type submittedSecretKey struct{}

// withSubmittedSecret marks secret as submitted by the request made with ctx.
// App Store Connect may repeat a rejected password in its error, so doOnce
// removes it before a log, a retry, or a caller can read the error.
func withSubmittedSecret(ctx context.Context, secret *string) context.Context {
	if secret == nil || *secret == "" {
		return ctx
	}
	return context.WithValue(ctx, submittedSecretKey{}, *secret)
}

func redactSubmittedSecret(ctx context.Context, value string) string {
	secret, _ := ctx.Value(submittedSecretKey{}).(string)
	for _, secretValue := range []string{secret, SanitizeTerminalText(secret)} {
		if secretValue != "" {
			value = strings.ReplaceAll(value, secretValue, RedactedValuePlaceholder)
		}
	}
	return value
}

// submittedSecretRedactedError hides the secret in a failure without an API
// error and keeps its cause for classification.
type submittedSecretRedactedError struct {
	message string
	cause   error
}

func (e *submittedSecretRedactedError) Error() string { return e.message }

func (e *submittedSecretRedactedError) Unwrap() error { return e.cause }

// redactSubmittedSecret removes the secret submitted with ctx from the text
// App Store Connect sent. Code, AllCodes, and the code of each entry are
// protocol values used to classify the error, so a short password must not
// change them.
func (e *APIError) redactSubmittedSecret(ctx context.Context) {
	if ctx.Value(submittedSecretKey{}) == nil {
		return
	}
	redact := func(value string) string { return redactSubmittedSecret(ctx, value) }

	e.Title = redact(e.Title)
	e.Detail = redact(e.Detail)
	for index, detail := range e.AllDetails {
		e.AllDetails[index] = redact(detail)
	}
	for index := range e.Entries {
		entry := &e.Entries[index]
		entry.Title = redact(entry.Title)
		entry.Detail = redact(entry.Detail)
		entry.Pointer = redact(entry.Pointer)
	}
	if e.AssociatedErrors != nil {
		associated := make(map[string][]APIAssociatedError, len(e.AssociatedErrors))
		for resource, entries := range e.AssociatedErrors {
			for index := range entries {
				entry := &entries[index]
				entry.Code = redact(entry.Code)
				entry.Title = redact(entry.Title)
				entry.Detail = redact(entry.Detail)
				entry.Pointer = redact(entry.Pointer)
			}
			associated[redact(resource)] = entries
		}
		e.AssociatedErrors = associated
	}
}
