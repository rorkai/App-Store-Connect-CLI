package web

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

var openValidatedSessionBundleFn = webcore.OpenValidatedSessionBundle

func validateSessionFromEnvFlags(d *shared.Deps, flags webSessionFlags) error {
	if flags.flagSet == nil {
		return nil
	}
	var unsupported string
	flags.flagSet.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "provider-id", "public-provider-id", "two-factor-code-command", "two-factor-method", "two-factor-phone-id":
			if unsupported == "" {
				unsupported = f.Name
			}
		}
	})
	if unsupported != "" {
		return d.InvalidUsageError("--" + unsupported + " is unsupported with --session-from-env")
	}
	return nil
}

func resolveSessionFromEnv(ctx context.Context, d *shared.Deps, flags webSessionFlags) (*webcore.AuthSession, error) {
	if err := validateSessionFromEnvFlags(d, flags); err != nil {
		return nil, err
	}
	for _, name := range []string{"ASC_WEB_SESSION_PROVIDER", "ASC_WEB_SESSION_CSRF"} {
		if os.Getenv(name) != "" {
			return nil, d.InvalidUsageError(name + " is unsupported with --session-from-env")
		}
	}
	value := os.Getenv(webSessionBundleEnvName)
	if strings.TrimSpace(value) == "" {
		return nil, d.InvalidUsageError(webSessionBundleEnvName + " is unset or empty when --session-from-env is used")
	}
	if len(value) > webcore.MaxSessionBundleSize {
		return nil, d.InvalidUsageError(fmt.Sprintf("%s exceeds %d-byte limit", webSessionBundleEnvName, webcore.MaxSessionBundleSize))
	}
	bundle, err := webcore.DecodeSessionBundle([]byte(value))
	if err != nil {
		// Decoder errors may contain caller-controlled credential fields.
		return nil, d.InvalidUsageError("invalid session bundle from " + webSessionBundleEnvName)
	}
	if appleID := strings.TrimSpace(*flags.appleID); appleID != "" && !strings.EqualFold(appleID, strings.TrimSpace(bundle.AppleID)) {
		return nil, d.UsageError("session bundle does not match --apple-id")
	}
	shared.ApplyRootLoggingOverrides()
	validationCtx, cancel := newWebRequestContextWith(ctx, d)
	defer cancel()
	session, err := openValidatedSessionBundleFn(validationCtx, bundle)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, context.Canceled
		}
		redacted := errors.New("web session validation failed; supply a fresh canonical ASC_WEB_SESSION bundle")
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return nil, shared.WithDiagnostic(shared.NewErrorWithCause(redacted, context.DeadlineExceeded), shared.DiagnosticRequestFailed, "")
		case errors.Is(err, webcore.ErrCachedSessionExpired):
			return nil, shared.WithDiagnostic(shared.NewValidationError(shared.NewErrorWithCause(redacted, webcore.ErrCachedSessionExpired)), shared.DiagnosticAuthenticationRejected, "")
		case errors.Is(err, webcore.ErrSessionBundleUnusable):
			return nil, shared.WithDiagnostic(shared.NewValidationError(shared.NewErrorWithCause(redacted, webcore.ErrSessionBundleUnusable)), shared.DiagnosticAuthenticationRejected, "")
		default:
			return nil, shared.WithDiagnostic(redacted, shared.DiagnosticRequestFailed, "")
		}
	}
	return session, nil
}
