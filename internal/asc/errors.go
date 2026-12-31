package asc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

var (
	ErrNotFound              = errors.New("resource not found")
	ErrUnauthorized          = errors.New("unauthorized")
	ErrForbidden             = errors.New("forbidden")
	ErrBadRequest            = errors.New("bad request")
	ErrConflict              = errors.New("resource conflict")
	ErrMissingKeyID          = errors.New("key ID is required")
	ErrRepeatedPaginationURL = errors.New("detected repeated pagination URL")
)

var (
	ErrMissingPaginationFetcher = errors.New("pagination fetch function is required")
	ErrNilPaginationPage        = errors.New("pagination page is nil")
)

type responseBodyReadError struct {
	err   error
	write bool
}

func (e *responseBodyReadError) Error() string {
	return fmt.Sprintf("failed to read response body: %v", e.err)
}

func (e *responseBodyReadError) Unwrap() error {
	return e.err
}

// MalformedUpstreamResponse marks the failure as the server's response, not a
// CLI defect.
func (e *responseBodyReadError) MalformedUpstreamResponse() bool { return true }

// IsResponseBodyReadError reports whether a successful API response body could not be read.
func IsResponseBodyReadError(err error) bool {
	var readErr *responseBodyReadError
	return errors.As(err, &readErr)
}

// responseDecodeError is a 2xx response body that could not be decoded.
type responseDecodeError struct {
	err error
}

func (e *responseDecodeError) Error() string { return e.err.Error() }

func (e *responseDecodeError) Unwrap() error { return e.err }

func (e *responseDecodeError) MalformedUpstreamResponse() bool {
	return malformedUpstreamBody(e.err)
}

// malformedUpstreamBody reports whether a decode failure is the server's.
// Valid JSON that does not fit the target types is a defect in asc's types.
func malformedUpstreamBody(err error) bool {
	_, typeMismatch := errors.AsType[*json.UnmarshalTypeError](err)
	return !typeMismatch
}

// successResponseDecodeError is a responseDecodeError for a write.
type successResponseDecodeError struct {
	err error
}

func (e *successResponseDecodeError) Error() string {
	return e.err.Error()
}

func (e *successResponseDecodeError) Unwrap() error {
	return e.err
}

func (e *successResponseDecodeError) MalformedUpstreamResponse() bool {
	return malformedUpstreamBody(e.err)
}

// IsUnreadableWriteResponse reports whether App Store Connect accepted a write
// but its response body could not be read or decoded, so the change may have
// been applied.
func IsUnreadableWriteResponse(err error) bool {
	if _, undecodable := errors.AsType[*successResponseDecodeError](err); undecodable {
		return true
	}
	readErr, ok := errors.AsType[*responseBodyReadError](err)
	return ok && readErr.write
}

// unansweredWriteError is a write that was sent and got no response.
type unansweredWriteError struct {
	err error
}

func (e *unansweredWriteError) Error() string { return e.err.Error() }

func (e *unansweredWriteError) Unwrap() error { return e.err }

// IsUnansweredWrite reports whether a write was sent to App Store Connect but
// the connection or the time limit ended before a response, so the change may
// have been applied. A write the caller canceled is not reported.
func IsUnansweredWrite(err error) bool {
	_, unanswered := errors.AsType[*unansweredWriteError](err)
	return unanswered && !errors.Is(err, context.Canceled)
}

// IsUnreadableSuccessResponse reports whether App Store Connect accepted a
// request but its response body could not be read or decoded.
func IsUnreadableSuccessResponse(err error) bool {
	_, undecodable := errors.AsType[*successResponseDecodeError](err)
	return undecodable || IsResponseBodyReadError(err)
}

// UploadCommitMayHaveApplied reports whether a failed asset upload commit may
// still have been applied, so callers should read the asset back instead of
// failing or replaying the commit.
func UploadCommitMayHaveApplied(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	if apiErr, ok := errors.AsType[*APIError](err); ok {
		if apiErr.StatusCode == http.StatusTooManyRequests {
			return false
		}
		// Without a code the answer was cut off or did not come from App Store
		// Connect, so its status alone does not prove a refusal.
		return apiErr.StatusCode == http.StatusRequestTimeout || apiErr.StatusCode >= 500 || len(apiErr.AllCodes) == 0 ||
			(apiErr.StatusCode == http.StatusConflict && len(apiErr.AllCodes) == 1 && apiErr.AllCodes[0] == "STATE_ERROR")
	}
	_, invalidJSON := errors.AsType[*json.SyntaxError](err)
	_, invalidType := errors.AsType[*json.UnmarshalTypeError](err)
	if invalidJSON || invalidType || IsResponseBodyReadError(err) {
		return true
	}
	if IsRetryBudgetExhausted(err) || IsRetryDelayExceeded(err) {
		return false
	}
	return IsRetryable(err) || errors.Is(err, context.DeadlineExceeded)
}

// UploadCommitRefused reports whether a failed asset upload commit certainly
// was not applied, because App Store Connect refused it or it was never sent,
// so callers may delete the reservation. Commits are replayed only after a 429,
// so the last answer also speaks for the attempts before it.
func UploadCommitRefused(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	if _, ok := errors.AsType[*APIError](err); ok {
		return !UploadCommitMayHaveApplied(ctx, err)
	}
	if _, ok := errors.AsType[*ProxyRefusedError](err); ok || errors.Is(err, readonly.ErrRefused) {
		return true
	}
	opErr, ok := errors.AsType[*net.OpError](err)
	return ok && opErr.Op == "dial"
}

type buildUploadFileCommitResponseError struct {
	err error
}

func (e *buildUploadFileCommitResponseError) Error() string {
	return e.err.Error()
}

func (e *buildUploadFileCommitResponseError) Unwrap() error {
	return e.err
}

func newBuildUploadFileCommitResponseError(err error) error {
	return &buildUploadFileCommitResponseError{err: err}
}

// IsBuildUploadFileCommitResponseError reports whether a successful
// build-upload-file commit response could not be read or decoded.
func IsBuildUploadFileCommitResponseError(err error) bool {
	var responseErr *buildUploadFileCommitResponseError
	return errors.As(err, &responseErr)
}

// APIError represents a parsed App Store Connect error response.
type APIError struct {
	Code             string
	Title            string
	Detail           string
	StatusCode       int // HTTP status code that triggered this error (0 if unknown)
	AssociatedErrors map[string][]APIAssociatedError
	// AllCodes lists the code of every entry in Apple's errors[] array, in
	// response order, with Code as the first element. Apple can report several
	// causes for one status: a duplicate versionString on
	// POST /v1/appStoreVersions arrives as ENTITY_ERROR.RELATIONSHIP.INVALID
	// followed by ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE. Callers that
	// classify a response by code must consult this slice so a cause reported
	// after the first is not lost. It is empty when the body carried no
	// parsable errors[] array.
	AllCodes []string
	// AllDetails lists every detail from Apple's errors[] array in response
	// order, including empty details. Callers that classify a response by its
	// diagnostic text must consult this slice so a later cause is not lost.
	AllDetails []string
	// Entries lists every errors[] entry's code and detail together, in
	// response order. Callers that match a code against its own detail must
	// use this slice: AllCodes omits empty codes, so its indexes do not line
	// up with AllDetails.
	Entries []APIErrorEntry
	// Remediation is operator guidance for error codes whose cause is an
	// account-level state that no API key permission can satisfy. It is
	// appended to Error() so the guidance travels with the error itself.
	Remediation string

	bearerTokenRejected bool
	// requestMethod and requestPath name the request Apple rejected. They hold
	// real identifiers, so they never reach Error(); RejectedRequest hands
	// them to telemetry, which reduces them to a schema template.
	requestMethod string
	requestPath   string
}

func (e *APIError) recordRequest(resp *http.Response) {
	req := resp.Request
	for req != nil && req.Response != nil && req.Response.Request != nil {
		req = req.Response.Request
	}
	if req == nil || req.URL == nil {
		return
	}
	e.requestMethod = req.Method
	e.requestPath = req.URL.Path
}

// RejectedRequest returns the method and path of the request that produced
// this error, or empty strings when the error did not come from a request.
func (e *APIError) RejectedRequest() (method, path string) {
	return e.requestMethod, e.requestPath
}

// requiredAgreementRemediation explains a 403 that no key permission can fix.
// An unaccepted or expired agreement blocks the whole team, and only the
// Account Holder can clear it.
const requiredAgreementRemediation = "Your team has an unaccepted or expired agreement, which blocks App Store Connect API access account-wide. " +
	"An Account Holder must accept it at https://appstoreconnect.apple.com/agreements (App Store Connect may show the prompt as a banner on its home page instead). " +
	"Access can take a few minutes to return after acceptance. " +
	"An expired Apple Developer Program membership can give the same answer; the Account Holder renews it at https://developer.apple.com/account. " +
	"To see which agreement is pending, run `asc web agreements status` for the Apple Developer Program License Agreement, " +
	"or `asc web business agreements list` for Business agreements such as the Paid Applications Schedule."

// remediationForAPIError returns operator guidance for an App Store Connect
// error code, or an empty string when the code has no account-level cause.
//
// Apple returns the same cause under the FORBIDDEN and FORBIDDEN_ERROR
// prefixes, so accept either known prefix while matching the final segment.
func remediationForAPIError(code string) string {
	code = strings.TrimSpace(code)
	index := strings.LastIndex(code, ".")
	if index < 0 {
		return ""
	}
	prefix := strings.ToUpper(strings.TrimSpace(code[:index]))
	if prefix != "FORBIDDEN" && prefix != "FORBIDDEN_ERROR" {
		return ""
	}
	segment := strings.ToUpper(strings.TrimSpace(code[index+1:]))

	switch segment {
	case "REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED", "PLA_NOT_VALID":
		return requiredAgreementRemediation
	default:
		return ""
	}
}

// IsRequiredAgreementError reports whether App Store Connect rejected API
// access because the team's required agreements are missing or expired.
func IsRequiredAgreementError(err error) bool {
	return RequiredAgreementRecoveryHint(err) != ""
}

// RequiredAgreementRemediation returns the required-agreement guidance for an
// App Store Connect error code, or an empty string for any other code. Clients
// that parse Apple's errors[] array themselves use it to match the API path.
func RequiredAgreementRemediation(code string) string {
	return remediationForAPIError(code)
}

func RequiredAgreementRecoveryHint(err error) string {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr == nil {
		return ""
	}
	return remediationForAPIError(apiErr.Code)
}

// APIErrorEntry is one entry of Apple's errors[] array.
type APIErrorEntry struct {
	Code   string
	Title  string
	Detail string
	// Pointer is the entry's source.pointer, such as /data/attributes/socialMedia.
	Pointer string
}

// APIAssociatedError represents an additional actionable error returned
// under errors[].meta.associatedErrors in App Store Connect responses.
type APIAssociatedError struct {
	Code    string
	Title   string
	Detail  string
	Pointer string
}

func (e *APIError) Error() string {
	title := strings.TrimSpace(SanitizeTerminalText(e.Title))
	detail := strings.TrimSpace(SanitizeTerminalText(e.Detail))
	code := strings.TrimSpace(SanitizeTerminalText(e.Code))
	baseMessage := ""
	switch {
	case title != "" && detail != "":
		baseMessage = fmt.Sprintf("%s: %s", title, detail)
	case title != "":
		baseMessage = title
	case detail != "":
		baseMessage = detail
	case code != "":
		baseMessage = code
	default:
		baseMessage = "API error"
	}

	firstMessage := detail
	if detail == "" && len(e.Entries) > 0 {
		baseMessage = apiErrorText("", baseMessage, "", e.Entries[0].Pointer)
		firstMessage = baseMessage
	}

	sections := []string{baseMessage}
	if associated := formatAssociatedErrors(e.AssociatedErrors); associated != "" {
		sections = append(sections, associated)
	}
	if additional := formatAdditionalErrors(e.Entries, firstMessage); additional != "" {
		sections = append(sections, additional)
	}
	if remediation := strings.TrimSpace(SanitizeTerminalText(e.Remediation)); remediation != "" {
		sections = append(sections, remediation)
	}
	return strings.Join(sections, "\n\n")
}

func (e *APIError) HTTPStatusCode() int {
	if e == nil {
		return 0
	}
	return e.StatusCode
}

// apiErrorText returns the detail of an error entry. Without one, it returns
// the title, or else the code, with the field the entry points to.
func apiErrorText(detail, title, code, pointer string) string {
	if detail = strings.TrimSpace(SanitizeTerminalText(detail)); detail != "" {
		return detail
	}
	text := strings.TrimSpace(SanitizeTerminalText(title))
	if text == "" {
		text = strings.TrimSpace(SanitizeTerminalText(code))
	}
	if pointer = strings.TrimSpace(SanitizeTerminalText(pointer)); text != "" && pointer != "" {
		text += " (" + pointer + ")"
	}
	return text
}

const maxAdditionalAPIErrors = 5

// formatAdditionalErrors lists the errors[] entries after the first, because
// Apple can put the actionable cause in a later entry.
func formatAdditionalErrors(entries []APIErrorEntry, firstMessage string) string {
	if len(entries) < 2 {
		return ""
	}

	seen := map[string]bool{firstMessage: true, "": true}
	messages := make([]string, 0, len(entries)-1)
	for _, entry := range entries[1:] {
		message := apiErrorText(entry.Detail, entry.Title, entry.Code, entry.Pointer)
		if seen[message] {
			continue
		}
		seen[message] = true
		messages = append(messages, message)
	}
	if len(messages) == 0 {
		return ""
	}

	lines := []string{"Additional errors:"}
	for index, message := range messages {
		if index == maxAdditionalAPIErrors {
			lines = append(lines, fmt.Sprintf("  - and %d more", len(messages)-index))
			break
		}
		lines = append(lines, "  - "+message)
	}
	return strings.Join(lines, "\n")
}

func formatAssociatedErrors(values map[string][]APIAssociatedError) string {
	if len(values) == 0 {
		return ""
	}

	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	sections := make([]string, 0, len(keys))
	for _, key := range keys {
		resource := strings.TrimSpace(SanitizeTerminalText(key))
		if resource == "" {
			resource = "(unknown resource)"
		}

		entries := values[key]
		lines := make([]string, 0, len(entries)+1)
		lines = append(lines, fmt.Sprintf("Associated errors for %s:", resource))

		for _, entry := range entries {
			if text := apiErrorText(entry.Detail, entry.Title, entry.Code, entry.Pointer); text != "" {
				lines = append(lines, "  - "+text)
			}
		}

		if len(lines) > 1 {
			sections = append(sections, strings.Join(lines, "\n"))
		}
	}

	if len(sections) == 0 {
		return ""
	}
	return strings.Join(sections, "\n\n")
}

func (e *APIError) Is(target error) bool {
	switch target {
	case ErrInvalidBearerToken:
		return e.bearerTokenRejected
	case ErrNotFound:
		return strings.EqualFold(e.Code, "NOT_FOUND") || e.StatusCode == 404
	case ErrUnauthorized:
		// Apple returns 401 with code NOT_AUTHORIZED, so match on the
		// status code as well as the canonical code string.
		return strings.EqualFold(e.Code, "UNAUTHORIZED") || e.StatusCode == 401
	case ErrForbidden:
		return hasAPIErrorCodePrefix(e.Code, "FORBIDDEN", "FORBIDDEN_ERROR") || e.StatusCode == 403
	case ErrBadRequest:
		return strings.EqualFold(e.Code, "BAD_REQUEST")
	case ErrConflict:
		return strings.EqualFold(e.Code, "CONFLICT") || e.StatusCode == http.StatusConflict
	default:
		return false
	}
}

func hasAPIErrorCodePrefix(code string, prefixes ...string) bool {
	normalized := strings.ToUpper(strings.TrimSpace(code))
	for _, prefix := range prefixes {
		if normalized == prefix || strings.HasPrefix(normalized, prefix+".") {
			return true
		}
	}
	return false
}

// IsProfileNameTakenError reports App Store Connect's 409 for a provisioning
// profile name that a profile in the account already holds, an INVALID one
// included. Apple sends the generic ENTITY_ERROR code for it, so the detail,
// "Multiple profiles found with the name '...'", is the only signal.
func IsProfileNameTakenError(err error) bool {
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok || apiErr == nil || !apiErr.Is(ErrConflict) {
		return false
	}
	for _, detail := range append([]string{apiErr.Detail}, apiErr.AllDetails...) {
		if strings.Contains(strings.ToLower(detail), "multiple profiles found with the name") {
			return true
		}
	}
	return false
}

// IsMissingResourceOfType reports whether err is App Store Connect's 404 for a
// related resource that has not been created yet, such as an app without an
// availability record or price schedule. It keys on the HTTP status and the
// resource type named in Apple's detail so a 404 for the parent resource (for
// example an unknown app ID) is not mistaken for an unconfigured child.
func IsMissingResourceOfType(err error, resourceType string) bool {
	resourceType = strings.ToLower(strings.TrimSpace(resourceType))
	if err == nil || resourceType == "" {
		return false
	}
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok || apiErr == nil || apiErr.StatusCode != http.StatusNotFound {
		return false
	}
	return detailNamesMissingResource(apiErr.Detail, resourceType)
}

// detailNamesMissingResource matches a lowercase resourceType in one detail.
func detailNamesMissingResource(detail, resourceType string) bool {
	detail = strings.ToLower(detail)
	// "There is no resource of type 'appAvailabilities' with id '123'"
	if strings.Contains(detail, "no resource of type '"+resourceType+"'") {
		return true
	}
	// "No appAvailabilities resource exists"
	return strings.Contains(detail, "no "+resourceType+" resource")
}

// IsNotFoundWithParent reports a 404 from a list below a parentType resource
// that does not name that parent as the missing resource. A 404 that names it
// means the given ID does not exist, so the list must not be shown as empty.
func IsNotFoundWithParent(err error, parentType ResourceType) bool {
	if !IsNotFound(err) {
		return false
	}
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok || apiErr == nil {
		return true
	}
	return !slices.ContainsFunc(append([]string{apiErr.Detail}, apiErr.AllDetails...), func(detail string) bool {
		return detailNamesMissingResource(detail, strings.ToLower(string(parentType)))
	})
}
