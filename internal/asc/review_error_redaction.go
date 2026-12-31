package asc

import (
	"context"
	"encoding/json"
	"strings"
)

type submittedSecretsKey struct{}

// withSubmittedSecrets marks the demo account password and webhook secret in a
// request body as submitted by the request made with ctx. App Store Connect may
// repeat a rejected value in its error, so doOnce removes it before a log, a
// retry, or a caller can read the error.
func withSubmittedSecrets(ctx context.Context, body []byte) context.Context {
	var payload struct {
		Data struct {
			Attributes struct {
				DemoAccountPassword any `json:"demoAccountPassword"`
				Secret              any `json:"secret"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ctx
	}
	var secrets []string
	for _, value := range []any{payload.Data.Attributes.DemoAccountPassword, payload.Data.Attributes.Secret} {
		// Formatting an error trims its text, so the secret is also removed
		// without the spaces around it.
		secret, _ := value.(string)
		if trimmed := strings.TrimSpace(secret); trimmed != "" {
			secrets = append(secrets, secret, SanitizeTerminalText(secret), trimmed, SanitizeTerminalText(trimmed))
		}
	}
	if len(secrets) == 0 {
		return ctx
	}
	return context.WithValue(ctx, submittedSecretsKey{}, secrets)
}

func redactSubmittedSecret(ctx context.Context, value string) string {
	secrets, _ := ctx.Value(submittedSecretsKey{}).([]string)
	for _, secret := range secrets {
		if secret != "" {
			value = strings.ReplaceAll(value, secret, RedactedValuePlaceholder)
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
	if ctx.Value(submittedSecretsKey{}) == nil {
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
