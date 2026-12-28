package asc

import (
	"errors"
	"strings"
)

type submittedSecretRedactedError struct {
	message      string
	cause        error
	safeAPIError *APIError
}

func (e *submittedSecretRedactedError) Error() string {
	return e.message
}

func (e *submittedSecretRedactedError) Unwrap() error {
	return e.cause
}

func (e *submittedSecretRedactedError) As(target any) bool {
	apiErrorTarget, ok := target.(**APIError)
	if !ok || e.safeAPIError == nil {
		return false
	}
	*apiErrorTarget = e.safeAPIError
	return true
}

// redactSubmittedSecretFromError is the credential-mutation error boundary.
// App Store Connect may echo an invalid submitted password in its structured
// error title, detail, or associated errors. Preserve error classification
// through safe cloned causes while exposing only a redacted message.
func redactSubmittedSecretFromError(err error, secret *string) error {
	if err == nil || secret == nil || *secret == "" {
		return err
	}

	values := []string{*secret, SanitizeTerminalText(*secret)}
	redact := func(value string) string {
		for _, secretValue := range values {
			if secretValue != "" {
				value = strings.ReplaceAll(value, secretValue, RedactedValuePlaceholder)
			}
		}
		return value
	}

	message := redact(err.Error())

	var safeAPIError *APIError
	var apiError *APIError
	if errors.As(err, &apiError) {
		safe := *apiError
		// Code is a protocol enum used by APIError.Is. Preserve it verbatim so a
		// short submitted password cannot accidentally erase classification.
		safe.Title = redact(safe.Title)
		safe.Detail = redact(safe.Detail)
		if apiError.AllDetails != nil {
			safe.AllDetails = make([]string, len(apiError.AllDetails))
			for index, detail := range apiError.AllDetails {
				safe.AllDetails[index] = redact(detail)
			}
		}
		if apiError.Entries != nil {
			safe.Entries = make([]APIErrorEntry, len(apiError.Entries))
			for index, entry := range apiError.Entries {
				// Keep each code verbatim for the same reason as Code above.
				entry.Title = redact(entry.Title)
				entry.Detail = redact(entry.Detail)
				entry.Pointer = redact(entry.Pointer)
				safe.Entries[index] = entry
			}
		}
		if apiError.AssociatedErrors != nil {
			safe.AssociatedErrors = make(map[string][]APIAssociatedError, len(apiError.AssociatedErrors))
			for resource, entries := range apiError.AssociatedErrors {
				safeEntries := make([]APIAssociatedError, len(entries))
				for index, entry := range entries {
					entry.Code = redact(entry.Code)
					entry.Title = redact(entry.Title)
					entry.Detail = redact(entry.Detail)
					entry.Pointer = redact(entry.Pointer)
					safeEntries[index] = entry
				}
				safe.AssociatedErrors[redact(resource)] = safeEntries
			}
		}
		safeAPIError = &safe
	}

	safeCause := err
	if safeAPIError != nil {
		safeCause = safeAPIError
		var statusErr *retryableStatusError
		if errors.As(err, &statusErr) {
			safeStatusErr := *statusErr
			safeStatusErr.message = redact(statusErr.message)
			safeStatusErr.apiErr = safeAPIError
			safeCause = &safeStatusErr
		}
		var retryable *RetryableError
		if errors.As(err, &retryable) {
			safeRetryable := *retryable
			retryableMessage := ""
			if retryable.Err != nil {
				retryableMessage = redact(retryable.Err.Error())
			}
			safeRetryable.Err = &submittedSecretRedactedError{
				message:      retryableMessage,
				cause:        safeCause,
				safeAPIError: safeAPIError,
			}
			safeCause = &safeRetryable
		}
		var delayErr *retryDelayExceededError
		if errors.As(err, &delayErr) {
			safeDelayErr := *delayErr
			delayMessage := ""
			if delayErr.err != nil {
				delayMessage = redact(delayErr.err.Error())
			}
			safeDelayErr.err = &submittedSecretRedactedError{
				message:      delayMessage,
				cause:        safeCause,
				safeAPIError: safeAPIError,
			}
			safeCause = &safeDelayErr
		}
		var budgetErr *retryBudgetExceededError
		if errors.As(err, &budgetErr) {
			safeBudgetErr := *budgetErr
			budgetMessage := ""
			if budgetErr.err != nil {
				budgetMessage = redact(budgetErr.err.Error())
			}
			safeBudgetErr.err = &submittedSecretRedactedError{
				message:      budgetMessage,
				cause:        safeCause,
				safeAPIError: safeAPIError,
			}
			safeCause = &safeBudgetErr
		}
		var cancelledErr *retryCancelledError
		if errors.As(err, &cancelledErr) {
			safeCancelledErr := *cancelledErr
			if cancelledErr.contextErr != nil {
				safeCancelledErr.contextErr = &submittedSecretRedactedError{
					message: redact(cancelledErr.contextErr.Error()),
					cause:   cancelledErr.contextErr,
				}
			}
			cancelledMessage := ""
			if cancelledErr.err != nil {
				cancelledMessage = redact(cancelledErr.err.Error())
			}
			safeCancelledErr.err = &submittedSecretRedactedError{
				message:      cancelledMessage,
				cause:        safeCause,
				safeAPIError: safeAPIError,
			}
			safeCause = &safeCancelledErr
		}
	}
	return &submittedSecretRedactedError{
		message:      message,
		cause:        safeCause,
		safeAPIError: safeAPIError,
	}
}
