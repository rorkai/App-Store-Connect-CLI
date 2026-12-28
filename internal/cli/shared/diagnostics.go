package shared

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"syscall"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/urlsanitize"
)

// DiagnosticCode is a privacy-safe, low-cardinality reason for a command
// failure. Codes describe the failure independently from the rendered error
// message; pair them with Parameter when the failure concerns a public flag.
type DiagnosticCode string

const (
	DiagnosticRequiredInputMissing       DiagnosticCode = "required_input_missing"
	DiagnosticWebSessionMissing          DiagnosticCode = "web_session_missing"
	DiagnosticWebSessionAmbiguous        DiagnosticCode = "web_session_ambiguous"
	DiagnosticInvalidInput               DiagnosticCode = "invalid_input"
	DiagnosticConflictingInput           DiagnosticCode = "conflicting_input"
	DiagnosticPlatformWithLocalizationID DiagnosticCode = "platform_with_localization_id"
	DiagnosticPlatformWithAppInfo        DiagnosticCode = "platform_with_app_info"
	DiagnosticPlatformWithVersionID      DiagnosticCode = "platform_with_version_id"
	DiagnosticConflictingPlatforms       DiagnosticCode = "conflicting_platforms"
	DiagnosticFileNotFound               DiagnosticCode = "file_not_found"
	DiagnosticFilePermissionDenied       DiagnosticCode = "file_permission_denied"
	DiagnosticFilePermissionsInsecure    DiagnosticCode = "file_permissions_insecure"
	DiagnosticFileInvalidFormat          DiagnosticCode = "file_invalid_format"
	DiagnosticKeyAlgorithmUnsupported    DiagnosticCode = "key_algorithm_unsupported"
	DiagnosticAuthenticationRejected     DiagnosticCode = "authentication_rejected"
	DiagnosticResourceNotFound           DiagnosticCode = "resource_not_found"
	DiagnosticResourceConflict           DiagnosticCode = "resource_conflict"
	DiagnosticStateNotReady              DiagnosticCode = "state_not_ready"
	DiagnosticDSYMNotReady               DiagnosticCode = "dsym_not_ready"
	DiagnosticDependencyFailed           DiagnosticCode = "dependency_failed"
	DiagnosticRequestFailed              DiagnosticCode = "request_failed"
	DiagnosticInternalError              DiagnosticCode = "internal_error"
)

// Diagnostic carries structured failure metadata without changing the error's
// user-facing message, classification, cause chain, or exit-code behavior.
type Diagnostic struct {
	Code      DiagnosticCode
	Parameter string
	MaxLength *int
}

type diagnosticCarrier interface {
	Diagnostic() Diagnostic
}

type diagnosticError struct {
	err        error
	diagnostic Diagnostic
}

func (e diagnosticError) Error() string          { return e.err.Error() }
func (e diagnosticError) Unwrap() error          { return e.err }
func (e diagnosticError) Diagnostic() Diagnostic { return e.diagnostic }

// WithDiagnostic attaches allowlisted structured metadata to err. Unknown
// codes are deliberately ignored so arbitrary strings cannot become a
// telemetry dimension.
func WithDiagnostic(err error, code DiagnosticCode, parameter string) error {
	if err == nil {
		return nil
	}
	if !IsKnownDiagnosticCode(code) {
		return err
	}
	return diagnosticError{
		err: err,
		diagnostic: Diagnostic{
			Code:      code,
			Parameter: strings.TrimSpace(parameter),
		},
	}
}

// WithMaxLengthDiagnostic records a source-defined character limit without the rejected value.
func WithMaxLengthDiagnostic(err error, parameter string, maximum int) error {
	if err == nil {
		return nil
	}
	return diagnosticError{err: err, diagnostic: Diagnostic{
		Code:      DiagnosticInvalidInput,
		Parameter: strings.TrimSpace(parameter),
		MaxLength: new(maximum),
	}}
}

// LocalFileDiagnostic reports the diagnostic for a failure involving a local
// file. A missing or unreadable file maps to file_not_found or
// file_permission_denied. Any other filesystem failure, such as EIO, says
// nothing about the file, so ok is false. Any other error is a problem with
// the file's contents and maps to contentCode; an empty contentCode leaves
// such errors unclassified. A blocked connection also matches
// fs.ErrPermission but is not a local file problem, and neither is a canceled
// read.
func LocalFileDiagnostic(err error, contentCode DiagnosticCode) (code DiagnosticCode, ok bool) {
	var pathErr *fs.PathError
	var errno syscall.Errno
	switch {
	case err == nil, errors.Is(err, context.Canceled):
		return "", false
	case errors.Is(err, fs.ErrNotExist):
		return DiagnosticFileNotFound, true
	case errors.Is(err, fs.ErrPermission) && urlsanitize.TransportCause(err) == nil:
		return DiagnosticFilePermissionDenied, true
	case errors.As(err, &pathErr), errors.As(err, &errno), contentCode == "":
		return "", false
	}
	return contentCode, true
}

// ClassifyLocalFileError applies LocalFileDiagnostic to a failure involving
// the local file named by parameter. A classified failure becomes an
// expected-negative validation error with its message and exit code
// unchanged; any other error is returned as is.
func ClassifyLocalFileError(err error, parameter string, contentCode DiagnosticCode) error {
	code, ok := LocalFileDiagnostic(err, contentCode)
	if !ok {
		return err
	}
	return WithDiagnostic(NewValidationError(err), code, parameter)
}

// missingFlagReporter is an error that reports a required flag that was not
// given: *MissingFlagError, or the matching type of a package below the CLI.
type missingFlagReporter interface {
	error
	MissingFlag() string
}

// DiagnosticFromError returns the outermost allowlisted diagnostic annotation
// in err's chain.
func DiagnosticFromError(err error) (Diagnostic, bool) {
	var carrier diagnosticCarrier
	if !errors.As(err, &carrier) {
		if missing, ok := errors.AsType[missingFlagReporter](err); ok {
			return Diagnostic{Code: DiagnosticRequiredInputMissing, Parameter: missing.MissingFlag()}, true
		}
		return Diagnostic{}, false
	}
	diagnostic := carrier.Diagnostic()
	if !IsKnownDiagnosticCode(diagnostic.Code) {
		return Diagnostic{}, false
	}
	diagnostic.Parameter = strings.TrimSpace(diagnostic.Parameter)
	return diagnostic, true
}

func (code DiagnosticCode) ErrorType() DiagnosticCode {
	switch code {
	case DiagnosticWebSessionMissing, DiagnosticWebSessionAmbiguous:
		return DiagnosticRequiredInputMissing
	case DiagnosticPlatformWithLocalizationID, DiagnosticPlatformWithAppInfo, DiagnosticPlatformWithVersionID, DiagnosticConflictingPlatforms:
		return DiagnosticConflictingInput
	default:
		return code
	}
}

// DiagnosticCodes returns every code in the bounded public diagnostic
// taxonomy, including the codes that report as another error type.
func DiagnosticCodes() []DiagnosticCode {
	return []DiagnosticCode{
		DiagnosticRequiredInputMissing,
		DiagnosticWebSessionMissing,
		DiagnosticWebSessionAmbiguous,
		DiagnosticInvalidInput,
		DiagnosticConflictingInput,
		DiagnosticPlatformWithLocalizationID,
		DiagnosticPlatformWithAppInfo,
		DiagnosticPlatformWithVersionID,
		DiagnosticConflictingPlatforms,
		DiagnosticFileNotFound,
		DiagnosticFilePermissionDenied,
		DiagnosticFilePermissionsInsecure,
		DiagnosticFileInvalidFormat,
		DiagnosticKeyAlgorithmUnsupported,
		DiagnosticAuthenticationRejected,
		DiagnosticResourceNotFound,
		DiagnosticResourceConflict,
		DiagnosticStateNotReady,
		DiagnosticDSYMNotReady,
		DiagnosticDependencyFailed,
		DiagnosticRequestFailed,
		DiagnosticInternalError,
	}
}

// IsKnownDiagnosticCode reports whether code belongs to the bounded public
// diagnostic taxonomy.
func IsKnownDiagnosticCode(code DiagnosticCode) bool {
	return slices.Contains(DiagnosticCodes(), code)
}
