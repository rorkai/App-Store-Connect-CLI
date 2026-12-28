package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleads"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/analytics"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/api"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/assets"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/metadata"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/performance"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/submit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/subscriptions"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/testflight"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/xcodecloud"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/urlsanitize"
)

const (
	errorFormatFlagName = "error-format"
	genericUsageHint    = "Check the command's --help for required inputs."
)

var requiredFlagName = regexp.MustCompile(`^--[a-z0-9][a-z0-9-]*$`)

func requestedErrorFormat(d *shared.Deps, args []string) string {
	format := "text"
	if !slices.ContainsFunc(args, func(token string) bool {
		name, _ := splitFlagToken(strings.TrimLeft(token, "-"))
		return hasValidFlagPrefix(token) && name == errorFormatFlagName
	}) {
		return format
	}
	flags := newRootCommand("", d, nil).FlagSet
	for i := 0; i < len(args); {
		token := args[i]
		if token == "--" || !hasValidFlagPrefix(token) {
			break
		}
		next, consumed := consumeFlagToken(flags, token, args, i)
		if !consumed {
			i++
			continue
		}
		name, value, inline := strings.Cut(strings.TrimLeft(token, "-"), "=")
		if name == errorFormatFlagName {
			format = value
			if !inline && next == i+2 {
				format = args[i+1]
			}
		} else if !inline && isBoolFlag(flags.Lookup(name)) && next < len(args) {
			if _, err := strconv.ParseBool(strings.TrimSpace(args[next])); err == nil {
				next++
			}
		}
		i = next
	}
	return format
}

func withQuietErrorStream(d *shared.Deps) *shared.Deps {
	deps := *d
	deps.IO = d.IO.WithQuietDiagnostics()
	return &deps
}

type jsonError struct {
	Type              string `json:"type"`
	ExitCode          int    `json:"exit_code"`
	Message           string `json:"message"`
	Hint              string `json:"hint"`
	HTTPStatus        int    `json:"http_status,omitempty"`
	RetryAfterSeconds int64  `json:"retry_after_seconds,omitempty"`
}

func writeJSONError(w io.Writer, exitCode int, failureType, commandName string, err error, hint string) {
	failure := jsonError{ExitCode: exitCode, HTTPStatus: httpStatusFromError(err)}
	failure.Type, failure.Message, failure.Hint = safeJSONErrorDetails(exitCode, failureType, failure.HTTPStatus, err)
	if exitCode != ExitReadOnly {
		if recovery := shared.JSONRecoveryHint(err); recovery != "" {
			failure.Hint = recovery
			if errors.Is(err, submit.ErrReviewSubmitOutcomeUnknown) {
				failure.Message = "App Store Connect may have accepted the review submission."
			}
			if failure.Type == "request_failed" && !asc.IsUnreadableWriteResponse(err) && !asc.IsUnansweredWrite(err) && (commandName == "asc xcode-cloud run" || errors.Is(err, xcodecloud.ErrTriggerOutcomeUnknown)) {
				failure.Message = "The Xcode Cloud request failed."
			}
			if failure.HTTPStatus == http.StatusTooManyRequests {
				failure.Hint = "Wait for any reported delay. " + recovery
			} else if token := errfmt.JSONBearerTokenRecoveryHint(err); token != "" {
				failure.Hint = recovery + " " + token
			}
		} else if _, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err); unknown {
			if token := errfmt.JSONBearerTokenRecoveryHint(err); token != "" {
				failure.Hint = failure.Hint + " " + token
			}
		} else if recovery := errfmt.JSONRecoveryHint(commandName, err); recovery != "" {
			failure.Hint = recovery
		}
	}
	if exitCode == ExitUsage && errors.Is(err, api.ErrUnsupportedInputFlag) {
		failure.Hint = api.InputFlagHint
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); ok && exitCode == ExitUsage && diagnostic.MaxLength != nil {
		failure.Hint = fmt.Sprintf("Shorten %s to at most %d characters, then retry.", diagnostic.Parameter, *diagnostic.MaxLength)
	}
	if exitCode == ExitUsage && hint != "" {
		failure.Hint = hint
	}
	if delay := retryAfterFromError(err); delay > 0 {
		failure.RetryAfterSeconds = 1 + int64((delay-1)/time.Second)
	}
	// A child can exit after writing a line without a newline.
	_, _ = fmt.Fprintln(w)
	_ = json.NewEncoder(w).Encode(struct {
		Version int       `json:"schema_version"`
		Error   jsonError `json:"error"`
	}{Version: 1, Error: failure})
}

// retryAfterFromError reads the server-requested delay from the shared retry
// error or from a provider error that carries its own Retry-After.
func retryAfterFromError(err error) time.Duration {
	if delay := asc.GetRetryAfter(err); delay > 0 {
		return delay
	}
	var provider interface{ RetryAfterDelay() time.Duration }
	if errors.As(err, &provider) {
		return provider.RetryAfterDelay()
	}
	return 0
}

// requestGotNoAnswer reports whether an outgoing request ended without a
// response. A canceled request and a local listener that could not start are
// not counted.
func requestGotNoAnswer(err error) bool {
	cause := urlsanitize.TransportCause(err)
	if opErr, ok := errors.AsType[*net.OpError](cause); ok && opErr.Op == "listen" {
		return false
	}
	return cause != nil && !errors.Is(err, context.Canceled)
}

func safeJSONErrorDetails(exitCode int, failureType string, status int, err error) (kind, message, hint string) {
	if _, ok := shared.ProcessExitCode(err); ok {
		return "child_process_failed", "The child process exited unsuccessfully.", "Check the child process logs for its failure."
	}
	if exitCode == ExitUsage {
		switch failureType {
		case "unknown_command":
			return failureType, "The command is not recognized.", "Run asc --help or use asc search to find the command."
		case "invalid_flag":
			return failureType, "A flag or its value is invalid.", "Check the command's --help for supported flags and values."
		}
		if errors.Is(err, shared.ErrMissingWebSession) {
			return "web_session_required", "An Apple web session is required.", "Run asc web auth status to check the selected account."
		}
	}
	if status == http.StatusTooManyRequests {
		if asc.IsHourlyLimitUsedUp(err) {
			return "rate_limited", "The hourly request limit of this API key is used up.", "Stop other asc processes that use this API key and wait; requests free up over the next hour. Run asc quota to see the remaining budget. Verify the outcome of any write before repeating it."
		}
		return "rate_limited", "The provider rate-limited the request.", "Wait for the reported delay if present and verify the outcome of any write before repeating it."
	}
	_, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err)
	if _, classified := shared.DiagnosticFromError(err); !classified && (asc.IsUnreadableWriteResponse(err) || asc.IsUnansweredWrite(err)) {
		unknown = true
	}
	if unknown && exitCode != ExitReadOnly {
		kind = "command_failed"
		if status != 0 || isMalformedUpstreamResponse(err) || requestGotNoAnswer(err) {
			kind = "request_failed"
		}
		hint = "Verify the current state before retrying the write."
		if asc.IsUnansweredWrite(err) && errors.Is(err, context.DeadlineExceeded) {
			hint = strings.TrimSpace(hint + " " + errfmt.TimeoutHint(err))
		}
		return kind, "The write outcome is unknown; the provider may have applied the change.", hint
	}
	switch exitCode {
	case ExitUsage:
		kind, message, hint = "usage_error", "The command input is incomplete or invalid.", genericUsageHint
		if appHint := shared.AppRequiredRecoveryHint(err); appHint != "" {
			hint = appHint
		}
		if reportVersionHint := analytics.SalesReportVersionHint(err); reportVersionHint != "" {
			hint = reportVersionHint
		}
		if priceListHint := subscriptions.PriceListRecoveryHint(err); priceListHint != "" {
			hint = priceListHint
		}
	case ExitAuth:
		kind, message, hint = "authentication_required", "Authentication or authorization failed.", "Check the active credentials with asc auth status and verify access to the selected resource."
		_, adsAPI := errors.AsType[*appleads.APIError](err)
		if adsAPI || errors.Is(err, appleads.ErrMissingCredentials) || errors.Is(err, appleads.ErrOAuthCredentialsRejected) {
			hint = "Check Apple Ads credentials with asc ads auth status. Verify the ASC_ADS_* settings or configure a profile with asc ads auth login."
		}
		if errors.Is(err, storekit.ErrMissingCredentials) {
			hint = "Check StoreKit credentials with asc storekit auth status. Verify the ASC_STOREKIT_* settings or configure a profile with asc storekit auth login."
		}
	case ExitNotFound:
		kind, message, hint = "resource_not_found", "The requested resource was not found.", "Verify the app and resource selectors."
		if recoveryHint := analytics.SalesReportUnavailableHint(err); recoveryHint != "" {
			hint = recoveryHint
		}
		if recoveryHint := assets.ScreenshotDeleteRecoveryHint(err); recoveryHint != "" {
			hint = recoveryHint
		}
		if recoveryHint := performance.DiagnosticsListRecoveryHint(err); recoveryHint != "" {
			hint = recoveryHint
		}
		if recoveryHint := testflight.CrashLogRecoveryHint(err); recoveryHint != "" {
			hint = recoveryHint
		}
	case ExitConflict:
		kind, message, hint = "resource_conflict", "The request conflicts with the current resource state.", "Read the current state and review the change before repeating it."
	case ExitReadOnly:
		kind, message, hint = "read_only", "Read-only mode refused a write.", "Use a read command or review and explicitly authorize the write outside read-only mode."
	case ExitPending:
		kind, message, hint = "pending", "The requested state is still pending.", "Read the resource status before starting another operation."
	default:
		if status != 0 {
			kind, message, hint = "request_failed", "The provider rejected the request.", "Check the HTTP status and verify the outcome before repeating any write."
		} else {
			kind, message, hint = "command_failed", "The command could not finish.", "Check the command inputs and verify any reported changes before retrying."
			if isMalformedUpstreamResponse(err) {
				kind, message, hint = "request_failed", "The provider's response could not be read.", "Try again later. Verify the outcome of any write before repeating it."
			} else if requestGotNoAnswer(err) {
				kind, message = "request_failed", "The request got no answer."
			}
			if errfmt.IsNetworkAccessBlocked(err) {
				hint = errfmt.BlockedNetworkHint
			} else if errfmt.IsNetworkFailure(err) {
				hint = "Check your network connection and proxy settings (HTTPS_PROXY). Verify the outcome of any write before retrying."
			} else if errors.Is(err, context.DeadlineExceeded) && errfmt.TimeoutHint(err) != "" {
				hint = errfmt.TimeoutHint(err) + " Verify the outcome of any write before retrying."
			} else if choice, ok := errors.AsType[*shared.AmbiguousSelectionError](err); ok && choice.Kind == "segment" && choice.Flag == "--segment-id" {
				hint = "List segment IDs with asc analytics instances links --instance-id INSTANCE_ID --paginate --output json. Use data[].id for --segment-id. To download the complete report, pass --all-segments --output-dir NEW_DIRECTORY and omit --output and --segment-id."
			}
		}
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); ok {
		kind = string(diagnostic.Code.ErrorType())
		switch {
		case exitCode == ExitNotFound && diagnostic.Code == shared.DiagnosticRequestFailed:
			message = "The check failed, so it is unknown whether the resource exists."
		case diagnostic.Code == shared.DiagnosticFilePermissionsInsecure && diagnostic.Parameter == "--private-key":
			hint = "Set the private key file to owner-only access with chmod 600, then retry."
		case exitCode == ExitUsage && diagnostic.Code == shared.DiagnosticRequiredInputMissing && diagnostic.Parameter == "--confirm":
			hint = "Review the target and effects. Add --confirm only when you intentionally want the write."
		case exitCode == ExitUsage && diagnostic.Code == shared.DiagnosticRequiredInputMissing && diagnostic.Parameter == "--vendor":
			hint = shared.VendorNumberSourcesHint
		case exitCode == ExitUsage && diagnostic.Code == shared.DiagnosticRequiredInputMissing && hint == genericUsageHint && requiredFlagName.MatchString(diagnostic.Parameter):
			hint = "Pass " + diagnostic.Parameter + ". The command's --help lists its value and any alternative flags."
		case diagnostic.Code == shared.DiagnosticFileNotFound && errors.Is(err, fs.ErrNotExist) && requiredFlagName.MatchString(diagnostic.Parameter):
			hint = "Check that " + diagnostic.Parameter + " names an existing file or directory."
		case exitCode == ExitUsage && diagnostic.Code == shared.DiagnosticInvalidInput && diagnostic.Parameter == "--output":
			if pathHint := shared.OutputFormatAsPathHint(err); pathHint != "" {
				hint = pathHint
			}
		case exitCode == ExitUsage && diagnostic.Code == shared.DiagnosticInvalidInput && hint == genericUsageHint && requiredFlagName.MatchString(diagnostic.Parameter):
			hint = "Check the value of " + diagnostic.Parameter + ". The command's --help describes what it accepts."
		case exitCode == ExitUsage && diagnostic.Code == shared.DiagnosticFileInvalidFormat:
			if settingsHint := metadata.SettingsSchemaHint(err); settingsHint != "" {
				hint = settingsHint
			}
		case exitCode == ExitNotFound && status == 0 && diagnostic.Code == shared.DiagnosticResourceNotFound && diagnostic.Parameter == "--country":
			hint = "Choose a storefront where the app is released with --country, or use --all with a numeric App Store app ID."
		}
	}
	return kind, message, hint
}
