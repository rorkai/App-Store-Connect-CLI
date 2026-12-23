package web

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

const (
	webSessionBundleTempPattern   = ".asc-web-session-*"
	webSessionBundleBackupPattern = ".asc-web-session-backup-*"
	webSessionBundleFileMode      = 0o600
	webSessionBundleEnvName       = "ASC_WEB_SESSION"
)

// sessionTransferWarning writes the reminders that an exported bundle is a
// credential and that an imported session still needs live validation.
// d.IO.ErrOut is resolved per call so redirected process output is honored.
func sessionTransferWarning(d *shared.Deps, format string, args ...any) {
	_, _ = fmt.Fprintf(d.IO.ErrOut, format, args...)
}

func formatSessionBundleTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func formatOptionalSessionBundleTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return formatSessionBundleTime(*value)
}

// newWebAuthExportCommand writes the cached web session to a portable file.
func newWebAuthExportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web auth export", flag.ExitOnError)

	appleID := fs.String("apple-id", "", "Apple Account email to export (default exports the last cached session)")
	outputPath := fs.String("output-path", "", "Destination file for the exported session bundle (required)")
	overwrite := fs.Bool("overwrite", false, "Replace an existing file at --output-path")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "export",
		ShortUsage: "asc web auth export --output-path FILE [--apple-id EMAIL] [--overwrite]",
		ShortHelp:  "Export the cached web session to a file.",
		LongHelp: `WEB SESSION WORKFLOWS

Write the cached Apple web session to a JSON bundle so another machine or a CI
job can reuse it with "asc web auth import" instead of repeating two-factor
verification.

The bundle holds live session cookies. It is written with 0600 permissions;
store it in a secrets manager and delete it once it has been consumed. Cookie
values are never printed to stdout.

The bundle records the Apple Account email and the session cookies for Apple's
App Store Connect and developer origins. Apple's login populates a cookie jar
that keeps only cookie names and values, so an exported bundle usually carries
no expiry date and reports "expiresAt" only when the cached cookies record one.
The export itself does not validate the session. Import performs local bundle
validation by default; pass --validate on the target machine to check the
temporary bundle session with Apple before reading or writing the cache. If
--validate is omitted, run "asc web auth status" afterwards to validate the
resumed session when network access is available.

Examples:
  asc web auth export --output-path ./web-session.json
  asc web auth export --output-path ./web-session.json --apple-id "user@example.com"
  asc web auth export --output-path ./web-session.json --overwrite --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := refuseUnderWebBroker(d, "asc web auth export"); err != nil {
				return err
			}
			outputPathValue := *outputPath
			if strings.TrimSpace(outputPathValue) == "" {
				return d.RequiredFlagError("--output-path", "--output-path is required")
			}
			trimmedAppleID := strings.TrimSpace(*appleID)

			bundle, ok, err := webcore.ExportSessionBundle(trimmedAppleID)
			if err != nil {
				return fmt.Errorf("web auth export failed: %w", err)
			}
			if !ok || bundle == nil {
				return newMissingWebSessionError(trimmedAppleID, "")
			}

			payload, err := json.MarshalIndent(bundle, "", "  ")
			if err != nil {
				return fmt.Errorf("web auth export failed: %w", err)
			}
			payload = append(payload, '\n')

			overwritten, err := writeWebSessionBundle(d, outputPathValue, payload, *overwrite)
			if err != nil {
				return fmt.Errorf("web auth export failed: %w", err)
			}

			sessionTransferWarning(
				d,
				"Wrote Apple web-session credentials to %s. Treat this file as a secret and remove it once it is stored.\n",
				outputPathValue,
			)

			return d.PrintOutput(&asc.WebSessionExportResult{
				Path:        outputPathValue,
				AppleID:     bundle.AppleID,
				CookieCount: len(bundle.Cookies),
				ExportedAt:  formatSessionBundleTime(bundle.ExportedAt),
				ExpiresAt:   formatOptionalSessionBundleTime(bundle.ExpiresAt),
				Overwritten: overwritten,
			}, *output.Output, *output.Pretty)
		},
	}
}

// writeWebSessionBundle publishes the bundle without following symlinks and
// reports whether an existing file was replaced. The no-replace attempt runs
// first so a missing --overwrite fails before the destination is touched.
func writeWebSessionBundle(d *shared.Deps, path string, payload []byte, overwrite bool) (bool, error) {
	write := func(replace bool) error {
		_, err := shared.SafeWriteFileNoSymlinkWithPreparationAndCreator(
			d.OSPath(path),
			webSessionBundleFileMode,
			replace,
			webSessionBundleTempPattern,
			webSessionBundleBackupPattern,
			prepareWebSessionBundleOutput,
			createWebSessionBundleStagingFile,
			func(file *os.File) (int64, error) {
				written, writeErr := file.Write(payload)
				return int64(written), writeErr
			},
		)
		return err
	}

	err := write(false)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return false, shared.ClassifyLocalFileError(err, "--output-path", "")
	}
	if !overwrite {
		return false, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("%w; pass --overwrite to replace it", err)), shared.DiagnosticResourceConflict, "--output-path")
	}
	if err := write(true); err != nil {
		return false, shared.ClassifyLocalFileError(err, "--output-path", "")
	}
	return true, nil
}

// newWebAuthImportCommand loads a previously exported session bundle into the
// cache used by "asc web" commands.
func newWebAuthImportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web auth import", flag.ExitOnError)

	filePath := fs.String("file", "", "Path to a session bundle produced by \"asc web auth export\" (mutually exclusive with --from-env)")
	fromEnv := fs.Bool("from-env", false, "Read the canonical session bundle from ASC_WEB_SESSION")
	appleID := fs.String("apple-id", "", "Require the bundle to belong to this Apple Account email")
	overwrite := fs.Bool("overwrite", false, "Replace an existing cached session for the bundle Apple Account")
	validate := fs.Bool("validate", false, "Validate the bundle with Apple before importing it")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "import",
		ShortUsage: "asc web auth import (--file FILE | --from-env) [--apple-id EMAIL] [--overwrite] [--validate]",
		ShortHelp:  "Import a web session bundle into the session cache.",
		LongHelp: `WEB SESSION WORKFLOWS

Load a session bundle written by "asc web auth export" into the same cache
"asc web auth login" writes, so CI can reuse an existing Apple web session
instead of repeating two-factor verification.

Use --from-env to read the same versioned JSON bundle from ASC_WEB_SESSION when
a CI secret store provides environment input. The environment value is
accepted only with this explicit flag; it is never treated as a global session
mode. --file and --from-env are mutually exclusive. Raw cookie headers,
opaque tokens, and other environment variables are not accepted. The same
versioned bundle schema and 1 MiB parser ceiling are used. Process launchers
and operating systems can impose lower per-value or total-environment limits
before asc starts; use --file when the CI environment cannot carry the bundle.
For an environment import, the JSON receipt's path is the fixed
ASC_WEB_SESSION source marker; the value itself is never echoed or staged as an
extra source file. The decoded session is persisted through the configured
cache, just as with --file. Mask the CI secret and disable shell tracing when
using this source.

The bundle is checked before anything is stored: the document kind and version
must match, cookies must belong to Apple's supported session origins, cookie
domains must be storable for those origins, and expired cookies are dropped. A
bundle with no usable cookie is refused without writing to the cache. Pass
--apple-id to refuse a bundle that belongs to a different Apple Account. Pass
--overwrite to replace a cached session that already exists for that account.
The imported session also becomes the last cached session, so "asc web"
commands resume it without --apple-id.

Import performs local bundle validation before writing anything to the cache.
Invalid, expired, malformed, unsupported-origin, and unstorable-cookie bundles
are rejected without changing the cache. Import does not contact Apple unless
--validate is provided. With --validate, asc sends the bundle's temporary
cookie jar to Apple's session endpoint before reading or writing the cache and
requires the returned Apple Account to match the bundle. A failed live
validation leaves the cache unchanged. Without --validate, run "asc web auth
status" afterwards to validate the resumed session with Apple when network
access is available.

Examples:
  asc web auth import --file ./web-session.json
  ASC_WEB_SESSION="$(cat ./web-session.json)" asc web auth import --from-env --validate
  asc web auth import --file ./web-session.json --apple-id "user@example.com" --overwrite
  asc web auth import --file ./web-session.json --validate
  asc web auth import --file ./web-session.json --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := refuseUnderWebBroker(d, "asc web auth import"); err != nil {
				return err
			}
			filePathValue := *filePath
			fileFlagProvided := shared.FlagProvided(fs, "file")
			if *fromEnv && fileFlagProvided {
				return d.InvalidUsageError("--file and --from-env are mutually exclusive")
			}

			var sourceLabel string
			var payload []byte
			var err error
			if *fromEnv {
				sourceLabel = webSessionBundleEnvName
				value, ok := os.LookupEnv(webSessionBundleEnvName)
				if !ok || strings.TrimSpace(value) == "" {
					return d.InvalidUsageError(webSessionBundleEnvName + " is unset or empty when --from-env is used")
				}
				if len(value) > webcore.MaxSessionBundleSize {
					return shared.WithDiagnostic(
						shared.NewValidationError(fmt.Errorf("web auth import failed: %s exceeds %d-byte limit", webSessionBundleEnvName, webcore.MaxSessionBundleSize)),
						shared.DiagnosticInvalidInput,
						"--from-env",
					)
				}
				payload = []byte(value)
			} else {
				if strings.TrimSpace(filePathValue) == "" {
					return d.MissingUsageError("one of --file or --from-env is required")
				}
				sourceLabel = filePathValue
				payload, err = readWebSessionBundleFile(d, filePathValue)
			}
			if err != nil {
				return fmt.Errorf("web auth import failed: %w", err)
			}
			bundle, err := webcore.DecodeSessionBundle(payload)
			if err != nil {
				if *fromEnv {
					return shared.WithRecoveryHints(shared.WithDiagnostic(
						shared.NewValidationError(fmt.Errorf("web auth import failed: invalid session bundle from %s", webSessionBundleEnvName)),
						shared.DiagnosticInvalidInput,
						"--from-env",
					), webSessionBundleSourceHint, webSessionBundleSourceHint)
				}
				return shared.WithRecoveryHints(shared.WithDiagnostic(
					shared.NewValidationError(fmt.Errorf("web auth import failed: %w", err)),
					shared.DiagnosticFileInvalidFormat,
					"--file",
				), webSessionBundleSourceHint, webSessionBundleSourceHint)
			}
			trimmedAppleID := strings.TrimSpace(*appleID)
			if trimmedAppleID != "" && !strings.EqualFold(trimmedAppleID, bundle.AppleID) {
				return shared.WithDiagnostic(
					shared.NewValidationError(fmt.Errorf("web auth import failed: bundle appleId %s does not match --apple-id %s", bundle.AppleID, trimmedAppleID)),
					shared.DiagnosticInvalidInput,
					"--apple-id",
				)
			}
			if *validate {
				requestCtx, cancel := newWebRequestContextWith(ctx, d)
				defer cancel()
				if err := webcore.ValidateSessionBundle(requestCtx, bundle); err != nil {
					sourceFlag := "--file"
					if *fromEnv {
						sourceFlag = "--from-env"
					}
					return classifyWebAuthImportValidationError(fmt.Errorf("web auth import failed: live session validation: %w", err), sourceFlag)
				}
			}
			existing, ok, err := webcore.LoadCachedSession(bundle.AppleID)
			if err != nil {
				if !*overwrite {
					return classifyWebAuthImportCachedReadError(bundle.AppleID, err)
				}
			} else if ok && existing != nil && !*overwrite {
				return shared.WithDiagnostic(
					shared.NewValidationError(fmt.Errorf("web auth import failed: a cached web session for %s already exists; pass --overwrite to replace it", bundle.AppleID)),
					shared.DiagnosticResourceConflict,
					"--overwrite",
				)
			}
			summary, err := webcore.ImportSessionBundleWithOptions(bundle, *overwrite)
			if err != nil {
				return classifyWebAuthImportPersistError(err)
			}

			sourceNote := ""
			if *fromEnv {
				sourceNote = " from " + webSessionBundleEnvName
			}
			if *validate {
				sessionTransferWarning(d, "Imported web session for %s%s after Apple validation.\n", summary.AppleID, sourceNote)
			} else {
				sessionTransferWarning(
					d,
					"Imported web session for %s%s after local bundle validation. Run \"asc web auth status\" to validate it with Apple.\n",
					summary.AppleID, sourceNote,
				)
			}

			return d.PrintOutput(&asc.WebSessionImportResult{
				Path:                  sourceLabel,
				AppleID:               summary.AppleID,
				CookieCount:           summary.CookieCount,
				SkippedExpiredCookies: summary.SkippedExpired,
				ExpiresAt:             formatOptionalSessionBundleTime(summary.ExpiresAt),
				Imported:              true,
			}, *output.Output, *output.Pretty)
		},
	}
}

func classifyWebAuthImportCachedReadError(appleID string, err error) error {
	message := "could not be read"
	malformed := webcore.IsMalformedSessionCache(err)
	if malformed {
		message += "; pass --overwrite to replace it"
	}
	err = fmt.Errorf("web auth import failed: cached web session for %s %s: %w", appleID, message, withKeychainApprovalStep(err))
	if malformed {
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticResourceConflict, "")
	}
	return classifyWebSessionStorageError(err, webSessionImportStorageHint)
}

func classifyWebAuthImportPersistError(err error) error {
	wrapped := fmt.Errorf("web auth import failed: %w", err)
	switch {
	case errors.Is(err, webcore.ErrSessionBundleUnusable):
		return classifyExpiredWebSessionBundle(wrapped)
	case errors.Is(err, webcore.ErrCachedSessionAlreadyExists):
		return shared.WithDiagnostic(shared.NewValidationError(wrapped), shared.DiagnosticResourceConflict, "--overwrite")
	default:
		return classifyWebSessionStorageError(wrapped, webSessionImportStorageHint)
	}
}

const (
	webSessionBundleSourceHint = "Create the bundle with 'asc web auth export --output-path FILE' on a machine with a live session and import it unchanged."

	webSessionImportStorageHint = "To keep the session in a private file instead of the system keychain, set ASC_WEB_SESSION_CACHE_BACKEND=file, and point ASC_WEB_SESSION_CACHE_DIR at a directory asc can write to if ~/.asc/web is not one. Then import again."

	webSessionStatusStorageHint = "To stop using the system keychain, set ASC_WEB_SESSION_CACHE_BACKEND=file, and point ASC_WEB_SESSION_CACHE_DIR at a directory asc can write to if ~/.asc/web is not one. Then save a session there with 'asc web auth import --file FILE' or 'asc web auth login'."
)

// withKeychainApprovalStep names the keychain approval command once.
func withKeychainApprovalStep(err error) error {
	if strings.Contains(err.Error(), "Always Allow") {
		return err
	}
	return auth.WrapKeychainAccessError(err, "asc web auth login", "")
}

// classifyWebSessionStorageError types a failure to read or write the web
// session cache. storageHint names a cache that needs neither the keychain nor
// the default directory.
func classifyWebSessionStorageError(err error, storageHint shared.JSONHint) error {
	switch {
	case errors.Is(err, webcore.ErrSessionCacheDisabled):
		const hint = "Unset ASC_WEB_SESSION_CACHE and ASC_WEB_SESSION_CACHE_BACKEND to turn web session caching back on, then run the command again."
		return shared.WithRecoveryHints(shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, ""), hint, hint)
	case errors.Is(err, webcore.ErrSessionKeychainBypassed):
		const hint = "ASC_BYPASS_KEYCHAIN turns the keychain off, so unset ASC_WEB_SESSION_CACHE_BACKEND or set it to file, then run the command again."
		return shared.WithRecoveryHints(shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, ""), hint, hint)
	case errors.Is(err, auth.ErrKeychainAccessDenied):
		err = shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticDependencyFailed, "")
	case errors.Is(err, os.ErrPermission):
		err = shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticFilePermissionDenied, "")
	default:
		err = shared.WithDiagnostic(err, shared.DiagnosticDependencyFailed, "")
	}
	return shared.WithRecoveryHints(err, string(storageHint), storageHint)
}

// isAppleSessionReplyError reports whether Apple answered a session check with
// an error status or an unreadable body.
func isAppleSessionReplyError(err error) bool {
	if _, ok := errors.AsType[*webcore.UnreadableResponseError](err); ok {
		return true
	}
	var status interface{ HTTPStatusCode() int }
	return errors.As(err, &status)
}

func classifyWebAuthImportValidationError(err error, sourceFlag string) error {
	switch {
	case errors.Is(err, webcore.ErrSessionAccountMismatch):
		const hint = "The appleId in the bundle must be the Apple Account the session is signed in to. " + webSessionBundleSourceHint
		return shared.WithRecoveryHints(shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, sourceFlag), hint, hint)
	case isAppleSessionReplyError(err):
		const hint = "Apple could not check the session. Nothing was imported. Try again later, or import without --validate and check the session afterwards with 'asc web auth status'."
		return shared.WithRecoveryHints(shared.WithDiagnostic(err, shared.DiagnosticRequestFailed, ""), hint, hint)
	default:
		return classifyExpiredWebSessionBundle(err)
	}
}

func classifyWebAuthStatusError(err error) error {
	wrapped := fmt.Errorf("web auth status failed: %w", err)
	switch {
	case errors.Is(err, webcore.ErrSessionAccountMismatch):
		const hint = "The saved session is signed in to another Apple Account. Remove it with 'asc web auth logout --apple-id EMAIL', then sign in with 'asc web auth login --apple-id EMAIL' or import a bundle written by 'asc web auth export'."
		return shared.WithRecoveryHints(shared.WithDiagnostic(shared.NewValidationError(wrapped), shared.DiagnosticStateNotReady, ""), hint, hint)
	case isAppleSessionReplyError(err):
		const hint = "Apple could not check the saved session. Run 'asc web auth status' again later."
		return shared.WithRecoveryHints(shared.WithDiagnostic(wrapped, shared.DiagnosticRequestFailed, ""), hint, hint)
	case webcore.IsMalformedSessionCache(err):
		const hint = "Replace the damaged session data with 'asc web auth import --file FILE --overwrite' or 'asc web auth login --apple-id EMAIL'."
		return shared.WithRecoveryHints(shared.WithDiagnostic(shared.NewValidationError(wrapped), shared.DiagnosticFileInvalidFormat, ""), hint, hint)
	case errors.Is(err, webcore.ErrCachedSessionUnverified), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return wrapped
	default:
		return classifyWebSessionStorageError(fmt.Errorf("web auth status failed: %w", withKeychainApprovalStep(err)), webSessionStatusStorageHint)
	}
}

// classifyExpiredWebSessionBundle types a bundle whose cookies have all
// expired, or that Apple no longer accepts, as a rejected session.
func classifyExpiredWebSessionBundle(err error) error {
	if !errors.Is(err, webcore.ErrCachedSessionExpired) && !errors.Is(err, webcore.ErrSessionBundleUnusable) {
		return err
	}
	const hint = "The exported web session has expired. Export a fresh one with 'asc web auth export --output-path FILE' on a machine with a live session, or sign in with 'asc web auth login --apple-id EMAIL'."
	return shared.WithRecoveryHints(
		shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticAuthenticationRejected, ""),
		hint,
		hint,
	)
}

func readWebSessionBundleFile(d *shared.Deps, path string) ([]byte, error) {
	file, err := rootfs.OpenFile(d.OSPath(path))
	if err != nil {
		return nil, shared.ClassifyLocalFileError(fmt.Errorf("open --file: %w", err), "--file", shared.DiagnosticInvalidInput)
	}
	defer file.Close()

	payload, err := io.ReadAll(io.LimitReader(file, webcore.MaxSessionBundleSize+1))
	if err != nil {
		return nil, shared.ClassifyLocalFileError(fmt.Errorf("read --file: %w", err), "--file", "")
	}
	if len(payload) > webcore.MaxSessionBundleSize {
		return nil, shared.WithDiagnostic(
			shared.NewValidationError(fmt.Errorf("session bundle exceeds %d-byte limit", webcore.MaxSessionBundleSize)),
			shared.DiagnosticFileInvalidFormat,
			"--file",
		)
	}
	return payload, nil
}
