package shared

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// ErrDownloadDeadline marks an error caused by the download deadline that
// ASC_UPLOAD_TIMEOUT controls, so the error hint names that setting.
var ErrDownloadDeadline = errors.New("download deadline reached")

// ErrTimeoutFlagDeadline marks an error caused by the deadline a command's own
// --timeout flag sets. Its message already names the flag, so no environment
// timeout hint applies.
var ErrTimeoutFlagDeadline = errors.New("--timeout deadline reached")

// errBuildStateRead marks a build wait deadline that expired after App Store
// Connect had answered for the upload.
var errBuildStateRead = errors.New("build state read before the deadline")

// BuildStateWasRead reports whether an expired build wait had an answer about
// its upload, so the build is known not to be ready. Without one, the requests
// failed and the state is unknown.
func BuildStateWasRead(err error) bool { return errors.Is(err, errBuildStateRead) }

type deadlineMarkError struct {
	error
	marker error
}

func (e deadlineMarkError) Unwrap() []error { return []error{e.error, e.marker} }

func markDeadline(err, marker error) error {
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return deadlineMarkError{error: err, marker: marker}
}

// MarkDownloadDeadline marks a deadline error as a download deadline. Other
// errors are returned unchanged.
func MarkDownloadDeadline(err error) error { return markDeadline(err, ErrDownloadDeadline) }

// MarkTimeoutFlagDeadline marks a deadline error as the one a command's
// --timeout flag set. Other errors are returned unchanged.
func MarkTimeoutFlagDeadline(err error) error { return markDeadline(err, ErrTimeoutFlagDeadline) }

// MediaDeliveryTimeout classifies a media delivery wait that ran out of time
// after App Store Connect reported a delivery state as state_not_ready: the
// asset exists and is still processing. Other errors, and a timeout before any
// state was read, are returned unchanged.
func MediaDeliveryTimeout(err error, lastState string) error {
	if err == nil || strings.TrimSpace(lastState) == "" || !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return WithDiagnostic(err, DiagnosticStateNotReady, "")
}

// TimeoutSetting names a timeout a user sets in the environment or the config
// file.
type TimeoutSetting int

const (
	// RequestTimeoutSetting is ASC_TIMEOUT or ASC_TIMEOUT_SECONDS, or timeout
	// or timeout_seconds in the config file.
	RequestTimeoutSetting TimeoutSetting = iota
	// UploadTimeoutSetting is ASC_UPLOAD_TIMEOUT or ASC_UPLOAD_TIMEOUT_SECONDS,
	// or upload_timeout or upload_timeout_seconds in the config file.
	UploadTimeoutSetting
)

// ResolveTimeoutSetting returns the duration the user set for setting, or
// defaultTimeout when it is unset or invalid.
func ResolveTimeoutSetting(setting TimeoutSetting, defaultTimeout time.Duration) time.Duration {
	if setting == UploadTimeoutSetting {
		return asc.ResolveUploadTimeoutWithDefault(defaultTimeout)
	}
	return asc.ResolveTimeoutWithDefault(defaultTimeout)
}

// ContextWithResolvedTimeout returns a context with ASC timeout resolution and
// a package-provided default fallback duration.
func ContextWithResolvedTimeout(ctx context.Context, defaultTimeout time.Duration) (context.Context, context.CancelFunc) {
	return withTimeoutContext(ctx, ResolveTimeoutSetting(RequestTimeoutSetting, defaultTimeout))
}

// The default media upload deadline grows with the files it covers, from the
// base for no recorded work up to the maximum. ASC_UPLOAD_TIMEOUT replaces it.
const (
	mediaUploadBaseTimeout    = 10 * time.Minute
	mediaUploadTimeoutPerFile = time.Minute
	mediaUploadTimeoutPerMiB  = 30 * time.Second
	mediaUploadMaxTimeout     = time.Hour
)

// MediaUploadTimeoutForWork returns the default deadline for uploading files
// totaling bytes and waiting for App Store Connect to process them.
func MediaUploadTimeoutForWork(files int, bytes int64) time.Duration {
	mib := (bytes + 1<<20 - 1) >> 20
	timeout := mediaUploadBaseTimeout +
		time.Duration(files)*mediaUploadTimeoutPerFile +
		time.Duration(mib)*mediaUploadTimeoutPerMiB
	return min(timeout, mediaUploadMaxTimeout)
}
