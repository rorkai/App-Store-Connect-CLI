package signing

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/artifacts"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

type signingKeychainInstallOptions struct {
	IdentityPath              string
	IdentityPasswordPath      string
	KeychainPath              string
	KeychainPasswordPath      string
	ExpectedCertificateSHA256 string
	AddToSearchList           bool
	AddAppleIntermediates     bool
	LockOnSleep               bool
}

type signingKeychainInstallDeps struct {
	GOOS                      string
	SecurityAvailable         bool
	Now                       func() time.Time
	Stderr                    io.Writer
	AcquireLock               func(context.Context) (func() error, error)
	CreateKeychain            func(context.Context, string, []byte) (bool, error)
	ImportIdentity            func(context.Context, string, []byte, []byte, []byte, string) error
	KeychainSearchList        func(context.Context) ([]string, error)
	SetKeychainSearchList     func(context.Context, []string) error
	RemoveKeychainSearchEntry func(context.Context, string) error
	DeleteKeychain            func(context.Context, string) error
	AppleIntermediates        func() ([]artifacts.AppleIntermediateCertificate, error)
	ImportCertificate         func(context.Context, string, []byte) error
}

var (
	installSigningKeychainFn      = executeSigningKeychainInstall
	signingKeychainInstallContext = platformSigningRunContext
)

func newSigningKeychainCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "keychain",
		ShortUsage: "asc signing keychain <subcommand> [flags]",
		ShortHelp:  "Manage dedicated local signing keychains.",
		LongHelp:   "Manage dedicated local signing keychains without changing the default keychain.",
	},
		newSigningKeychainListCommand(d),
		newSigningKeychainInstallCommand(d),
		newSigningKeychainUnlockCommand(d),
		newSigningKeychainLockCommand(d),
		newSigningKeychainSetTimeoutCommand(d),
		newSigningKeychainSetPartitionListCommand(d),
		newSigningKeychainDeleteCommand(d),
	)
}

func newSigningKeychainInstallCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("install", flag.ExitOnError)
	identityPath := fs.String("identity", "", "Path to one PKCS#12 code-signing identity (required)")
	identityPasswordPath := fs.String("identity-password-file", "", "Protected file containing the PKCS#12 password (required)")
	keychainPath := fs.String("keychain", "", "New dedicated keychain path (required)")
	keychainPasswordPath := fs.String("keychain-password-file", "", "Protected file containing the new keychain password (required)")
	expectedCertificateSHA256 := fs.String("expected-certificate-sha256", "", "Expected identity certificate SHA-256")
	addToSearchList := fs.Bool("add-to-search-list", false, "Append the new keychain to the user search list")
	addAppleIntermediates := fs.Bool("add-apple-intermediates", false, "Import the embedded Apple intermediate certificate that issued the identity into the new keychain")
	lockOnSleep := fs.Bool("lock-on-sleep", true, "Lock the new keychain when the machine sleeps")
	confirm := fs.Bool("confirm", false, "Confirm persistent keychain creation")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "install",
		ShortUsage: "asc signing keychain install --identity PATH --identity-password-file PATH --keychain PATH --keychain-password-file PATH --confirm [flags]",
		ShortHelp:  "Install one identity in a new persistent keychain.",
		LongHelp: `Create a dedicated persistent keychain and import one code-signing identity.

The destination must not exist. Identity and keychain passwords are read from
protected files and are never placed in command arguments. The command rolls
back the new keychain if import, verification, or search-list activation fails.
Provisioning profiles remain a separate operation under profiles local install.

--add-apple-intermediates imports the Apple Worldwide Developer Relations or
Developer ID intermediate certificate that issued the identity into the new
keychain before the identity import and codesign check. The certificates are
embedded in asc and pinned by SHA-256; nothing is downloaded, and the login and
System keychains are not changed. Expired embedded certificates are skipped.

Examples:
  asc signing keychain install --identity .asc/signing/App.p12 --identity-password-file .asc/secrets/p12-password --keychain .asc/keychains/release.keychain-db --keychain-password-file .asc/secrets/keychain-password --confirm
  asc signing keychain install --identity .asc/signing/App.p12 --identity-password-file .asc/secrets/p12-password --keychain .asc/keychains/release.keychain-db --keychain-password-file .asc/secrets/keychain-password --expected-certificate-sha256 CERTIFICATE_SHA256 --add-to-search-list --confirm --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			identity := strings.TrimSpace(*identityPath)
			if identity == "" {
				return d.RequiredFlagError("--identity", "--identity is required")
			}
			identityPassword := strings.TrimSpace(*identityPasswordPath)
			if identityPassword == "" {
				return d.RequiredFlagError("--identity-password-file", "--identity-password-file is required")
			}
			keychain := strings.TrimSpace(*keychainPath)
			if keychain == "" {
				return d.RequiredFlagError("--keychain", "--keychain is required")
			}
			keychainPassword := strings.TrimSpace(*keychainPasswordPath)
			if keychainPassword == "" {
				return d.RequiredFlagError("--keychain-password-file", "--keychain-password-file is required")
			}
			if err := d.RejectBlankFlags(fs, "expected-certificate-sha256"); err != nil {
				return err
			}
			expectedDigest, err := normalizeOptionalSigningKeychainSHA256(*expectedCertificateSHA256)
			if err != nil {
				return d.UsageErr(err)
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			installCtx, stopSignals := signingKeychainInstallContext(ctx)
			defer stopSignals()
			result, err := installSigningKeychainFn(installCtx, d, signingKeychainInstallOptions{
				IdentityPath:              identity,
				IdentityPasswordPath:      identityPassword,
				KeychainPath:              keychain,
				KeychainPasswordPath:      keychainPassword,
				ExpectedCertificateSHA256: expectedDigest,
				AddToSearchList:           *addToSearchList,
				AddAppleIntermediates:     *addAppleIntermediates,
				LockOnSleep:               *lockOnSleep,
			})
			if err != nil {
				return classifySigningInputError(err)
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func normalizeOptionalSigningKeychainSHA256(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	return normalizeSigningRunExpectedSHA256(value, "expected certificate SHA-256")
}

func executeSigningKeychainInstall(ctx context.Context, d *shared.Deps, options signingKeychainInstallOptions) (*asc.SigningKeychainInstallResult, error) {
	return executeSigningKeychainInstallWith(ctx, options, platformSigningKeychainInstallDeps(d, options.LockOnSleep))
}

func executeSigningKeychainInstallWith(ctx context.Context, options signingKeychainInstallOptions, deps signingKeychainInstallDeps) (result *asc.SigningKeychainInstallResult, resultErr error) {
	if deps.GOOS != "darwin" {
		return nil, shared.NewValidationError(fmt.Errorf("signing keychain install is supported only on macOS"))
	}
	if !deps.SecurityAvailable {
		return nil, shared.NewValidationError(fmt.Errorf("signing keychain install requires a cgo-enabled macOS build"))
	}
	resolvedKeychainPath, err := preflightSigningKeychainPath(options.KeychainPath)
	if errors.Is(err, os.ErrExist) {
		return nil, &signingInputError{
			parameter: "--keychain",
			code:      shared.DiagnosticResourceConflict,
			err:       fmt.Errorf("signing keychain install: %s already exists, and install only creates a new keychain; pass another --keychain path: %w", options.KeychainPath, err),
		}
	}
	if err != nil {
		return nil, signingInputReadError("--keychain", fmt.Errorf("signing keychain install: preflight destination: %w", err))
	}
	if err := requireSigningKeychainInstallDeps(deps, options); err != nil {
		return nil, err
	}
	identityData, err := readBoundedSigningRunFile(options.IdentityPath, signingRunInputLimit, true)
	if err != nil {
		return nil, signingInputReadError("--identity", fmt.Errorf("signing keychain install: read identity: %w", err))
	}
	defer clear(identityData)
	identityPasswordData, err := readBoundedSigningRunFile(options.IdentityPasswordPath, signingRunPasswordLimit, true)
	if err != nil {
		return nil, signingInputReadError("--identity-password-file", fmt.Errorf("signing keychain install: read identity password: %w", err))
	}
	defer clear(identityPasswordData)
	keychainPasswordData, err := readBoundedSigningRunFile(options.KeychainPasswordPath, signingRunPasswordLimit, true)
	if err != nil {
		return nil, signingInputReadError("--keychain-password-file", fmt.Errorf("signing keychain install: read keychain password: %w", err))
	}
	defer clear(keychainPasswordData)

	identityPassword := trimSigningKeychainSecret(identityPasswordData)
	keychainPassword := trimSigningKeychainSecret(keychainPasswordData)
	if len(identityPassword) == 0 {
		return nil, shared.NewValidationError(fmt.Errorf("signing keychain install: identity password is empty"))
	}
	if len(keychainPassword) == 0 {
		return nil, shared.NewValidationError(fmt.Errorf("signing keychain install: keychain password is empty"))
	}
	if bytes.ContainsAny(keychainPassword, "\r\n\x00") {
		return nil, shared.NewValidationError(fmt.Errorf("signing keychain install: keychain password must not contain line breaks or NUL bytes"))
	}

	now := deps.Now
	identity, err := inspectSigningRunIdentity(identityData, identityPassword, now())
	if err != nil {
		return nil, fmt.Errorf("signing keychain install: inspect identity: %w", err)
	}
	if err := validateSigningKeychainCertificate(identity.Certificate); err != nil {
		return nil, fmt.Errorf("signing keychain install: inspect identity: %w", err)
	}
	if options.ExpectedCertificateSHA256 != "" && !strings.EqualFold(options.ExpectedCertificateSHA256, identity.CertificateSHA256) {
		return nil, shared.NewValidationError(fmt.Errorf("signing keychain install: identity certificate does not match --expected-certificate-sha256"))
	}
	teamID, err := signingRunCertificateTeamID(identity.Certificate)
	if err != nil {
		return nil, fmt.Errorf("signing keychain install: inspect identity: %w", err)
	}
	var intermediates []asc.SigningKeychainIntermediate
	var pendingIntermediates []artifacts.AppleIntermediateCertificate
	if options.AddAppleIntermediates {
		embedded, err := deps.AppleIntermediates()
		if err != nil {
			return nil, fmt.Errorf("signing keychain install: load Apple intermediate certificates: %w", err)
		}
		intermediates, pendingIntermediates = selectSigningKeychainIntermediates(deps.Stderr, identity.Certificate, embedded, now())
	}
	unlock, err := deps.AcquireLock(ctx)
	if err != nil {
		return nil, fmt.Errorf("signing keychain install: acquire signing environment lock: %w", err)
	}
	defer func() {
		if unlock == nil {
			return
		}
		if err := unlock(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("signing keychain install: release signing environment lock: %w", err))
		}
	}()
	originalSearchList, err := deps.KeychainSearchList(ctx)
	if err != nil {
		return nil, fmt.Errorf("signing keychain install: read keychain search list: %w", err)
	}
	originalSearchList = append([]string(nil), originalSearchList...)
	searchListHadPath := slices.Contains(originalSearchList, resolvedKeychainPath)

	created := false
	rollback := func(primary error) error {
		if !created {
			return primary
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var cleanupErr error
		if err := deps.DeleteKeychain(cleanupCtx, resolvedKeychainPath); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("delete keychain: %w", err))
		}
		if err := deps.SetKeychainSearchList(cleanupCtx, originalSearchList); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("restore keychain search list: %w", err))
		}
		restoredSearchList, err := deps.KeychainSearchList(cleanupCtx)
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("verify restored keychain search list: %w", err))
		} else if !slices.Equal(restoredSearchList, originalSearchList) {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("restored keychain search list does not match original"))
		}
		if cleanupErr != nil {
			return errors.Join(primary, fmt.Errorf("signing keychain install: rollback new keychain: %w", cleanupErr))
		}
		return fmt.Errorf("%w; new keychain removed and original user search list restored", primary)
	}
	created, err = deps.CreateKeychain(ctx, resolvedKeychainPath, keychainPassword)
	if err != nil {
		return nil, rollback(fmt.Errorf("signing keychain install: create keychain: %w", err))
	}
	removedSearchEntry := false
	if !options.AddToSearchList && searchListHadPath {
		if err := deps.RemoveKeychainSearchEntry(ctx, resolvedKeychainPath); err != nil {
			return nil, rollback(fmt.Errorf("signing keychain install: isolate keychain: %w", err))
		}
		removedSearchEntry = true
	}
	if !searchListHadPath || removedSearchEntry {
		paths := make([]string, 0, len(originalSearchList)+1)
		staged := false
		for _, path := range originalSearchList {
			if path == resolvedKeychainPath {
				if !staged {
					paths = append(paths, resolvedKeychainPath)
					staged = true
				}
				continue
			}
			paths = append(paths, path)
		}
		if !staged {
			paths = append(paths, resolvedKeychainPath)
		}
		if err := deps.SetKeychainSearchList(ctx, paths); err != nil {
			return nil, rollback(fmt.Errorf("signing keychain install: stage keychain search list: %w", err))
		}
	}
	for _, intermediate := range pendingIntermediates {
		if err := deps.ImportCertificate(ctx, resolvedKeychainPath, intermediate.Certificate.Raw); err != nil {
			return nil, rollback(fmt.Errorf("signing keychain install: import Apple intermediate certificate %s: %w", intermediate.Name, err))
		}
	}
	if err := deps.ImportIdentity(ctx, resolvedKeychainPath, keychainPassword, identityData, identityPassword, identity.CertificateSHA1); err != nil {
		return nil, rollback(fmt.Errorf("signing keychain install: import identity: %w", err))
	}

	searchListUpdated := options.AddToSearchList && !searchListHadPath
	if !options.AddToSearchList {
		if err := deps.RemoveKeychainSearchEntry(ctx, resolvedKeychainPath); err != nil {
			return nil, rollback(fmt.Errorf("signing keychain install: isolate keychain: %w", err))
		}
		searchList, err := deps.KeychainSearchList(ctx)
		if err != nil {
			return nil, rollback(fmt.Errorf("signing keychain install: verify keychain isolation: %w", err))
		}
		if slices.Contains(searchList, resolvedKeychainPath) {
			return nil, rollback(fmt.Errorf("signing keychain install: isolate keychain: keychain remains in user search list after removal"))
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, rollback(fmt.Errorf("signing keychain install: %w", err))
	}

	return &asc.SigningKeychainInstallResult{
		Action:            "installed",
		KeychainPath:      resolvedKeychainPath,
		CertificateSHA256: identity.CertificateSHA256,
		CertificateSHA1:   identity.CertificateSHA1,
		TeamID:            teamID,
		SearchListUpdated: searchListUpdated,
		Intermediates:     intermediates,
	}, nil
}

func requireSigningKeychainInstallDeps(deps signingKeychainInstallDeps, options signingKeychainInstallOptions) error {
	if deps.AcquireLock == nil || deps.CreateKeychain == nil || deps.ImportIdentity == nil || deps.DeleteKeychain == nil {
		return fmt.Errorf("signing keychain install: platform keychain operations are unavailable")
	}
	if deps.KeychainSearchList == nil || deps.SetKeychainSearchList == nil {
		return fmt.Errorf("signing keychain install: platform search-list operations are unavailable")
	}
	if !options.AddToSearchList && deps.RemoveKeychainSearchEntry == nil {
		return fmt.Errorf("signing keychain install: platform search-list isolation is unavailable")
	}
	if options.AddAppleIntermediates && (deps.AppleIntermediates == nil || deps.ImportCertificate == nil) {
		return fmt.Errorf("signing keychain install: platform certificate import is unavailable")
	}
	return nil
}

func preflightSigningKeychainPath(path string) (string, error) {
	absolute, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil {
		return "", err
	}
	absolute = filepath.Clean(absolute)
	parent := filepath.Dir(absolute)
	physicalParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", fmt.Errorf("resolve keychain parent: %w", err)
	}
	absolute = filepath.Join(physicalParent, filepath.Base(absolute))
	root, err := rootfs.New(physicalParent)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := root.CheckCreateNewFile(filepath.Base(absolute)); err != nil {
		return "", err
	}
	return absolute, nil
}

func trimSigningKeychainSecret(data []byte) []byte {
	trimmed := bytes.TrimSuffix(data, []byte("\n"))
	return bytes.TrimSuffix(trimmed, []byte("\r"))
}

func validateSigningKeychainCertificate(certificate *x509.Certificate) error {
	if certificate == nil {
		return fmt.Errorf("identity certificate is missing")
	}
	if certificate.KeyUsage != 0 && certificate.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return fmt.Errorf("identity certificate does not permit digital signatures")
	}
	if len(certificate.ExtKeyUsage) == 0 {
		return nil
	}
	for _, usage := range certificate.ExtKeyUsage {
		if usage == x509.ExtKeyUsageCodeSigning || usage == x509.ExtKeyUsageAny {
			return nil
		}
	}
	return fmt.Errorf("identity certificate is not valid for code signing")
}
