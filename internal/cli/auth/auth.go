package auth

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/99designs/keyring"
	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	authsvc "github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

var (
	loginJWTGenerator        = asc.GenerateJWT
	loginNetworkValidate     = validateLoginNetwork
	statusValidateCredential = validateStoredCredential
	listStoredCredentials    = authsvc.ListCredentials
	listCredentialSummaries  = authsvc.ListCredentialSummaries
	keychainAvailable        = authsvc.KeychainAvailable
	migrateKeychainToConfig  = authsvc.MigrateKeychainToConfig
	removeStoredCredential   = authsvc.RemoveCredentialsWithOptions
	removeStoredCredentials  = authsvc.RemoveAllCredentialsWithOptions
)

// Auth command factory
func NewAuthCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("auth", flag.ExitOnError)

	return &ffcli.Command{
		Name:       "auth",
		ShortUsage: "asc auth <subcommand> [flags]",
		ShortHelp:  "Manage authentication for the App Store Connect API.",
		LongHelp: `Manage authentication for the App Store Connect API.

Authentication is handled via App Store Connect API keys. Generate keys at:
https://appstoreconnect.apple.com/access/integrations/api

Credentials can come from the system keychain, the active config file, or environment variables.

Credential resolution:
  - --profile or ASC_PROFILE selects a stored profile and disables the env-only fast path.
  - With no profile and keychain bypass disabled, a complete environment set skips stored lookup.
  - After stored selection succeeds, environment variables can fill eligible missing fields.
  - ASC_BYPASS_KEYCHAIN skips keychain; env fallback follows only missing/default-selection config errors.

Config selection: ASC_CONFIG_PATH; otherwise nearest ancestor .asc/config.json; otherwise ~/.asc/config.json.

Use --strict-auth or ASC_STRICT_AUTH=true (also: 1, yes, y, on) to reject split-source fields.
Set ASC_BYPASS_KEYCHAIN to 1/true/yes/on to bypass keychain.

Use "asc auth status" to see which credentials/profile are currently active.

Examples:
  asc auth status
  asc auth status --verbose
  asc --profile work apps list
  asc auth switch --name work
  asc auth export-to-config --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newAuthInitCommand(d),
			newAuthLoginCommand(d),
			newAuthExportToConfigCommand(d),
			newAuthSwitchCommand(d),
			newAuthLogoutCommand(d),
			NewAuthDoctorCommand(d),
			newAuthStatusCommand(d),
			newAuthIssuerIDCommand(d),
			newAuthTokenCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			if len(args) == 0 {
				return flag.ErrHelp
			}
			fmt.Fprintf(d.IO.ErrOut, "Unknown subcommand: %s\n\n", args[0])
			return flag.ErrHelp
		},
	}
}

// AuthInit command factory
func newAuthInitCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("auth init", flag.ExitOnError)

	force := fs.Bool("force", false, "Overwrite existing config.json")
	local := fs.Bool("local", false, "Write config.json to ./.asc in the current repo")
	open := fs.Bool("open", false, "Open the App Store Connect API keys page in your browser")

	return &ffcli.Command{
		Name:       "init",
		ShortUsage: "asc auth init [flags]",
		ShortHelp:  "Create a template config.json for authentication.",
		LongHelp: `Create a template config.json for authentication.

This writes the ASC_CONFIG_PATH file when that variable is set, otherwise
~/.asc/config.json, with empty fields and secure permissions.
Use --local to write ./.asc/config.json in the current repo instead.

Examples:
  asc auth init
  asc auth init --local
  asc auth init --force
  asc auth init --open`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			var path string
			var err error
			if *local {
				path, err = config.LocalPath()
			} else {
				path, err = config.DefaultWritePath()
			}
			if err != nil {
				return wrapAuthConfigError("auth init", err)
			}

			alreadyExists := func() error {
				hint := existingConfigHint
				if *local {
					hint = existingLocalConfigHint
				}
				return shared.WithDiagnostic(
					shared.NewValidationError(shared.WithRecoveryHints(fmt.Errorf("auth init: config already exists at %s", path), string(hint), hint)),
					shared.DiagnosticResourceConflict,
					"",
				)
			}
			save := config.SaveAtContext
			if !*force {
				if _, err := os.Stat(path); err == nil {
					return alreadyExists()
				} else if !os.IsNotExist(err) {
					return fmt.Errorf("auth init: %w", err)
				}
				// Another command may save credentials before this one writes.
				save = config.CreateAt
			}

			template := &config.Config{}
			if err := save(ctx, path, template); errors.Is(err, os.ErrExist) {
				return alreadyExists()
			} else if err != nil {
				return wrapAuthConfigWriteError("auth init", err, *local)
			}
			if *local {
				d.WarnLocalConfigShadowed(path)
			}

			if *open {
				// The config is already written, so a machine without a
				// browser gets the page's address instead of a failure.
				if err := openURL(ctx, authsvc.APIKeysURL); ctx.Err() != nil {
					return fmt.Errorf("auth init: created %s, then interrupted while opening %s: %w", path, authsvc.APIKeysURL, ctx.Err())
				} else if err != nil {
					fmt.Fprintf(d.IO.ErrOut, "Warning: could not open a browser (%s); open %s yourself.\n", shared.SanitizeTerminal(err.Error()), authsvc.APIKeysURL)
				}
			}

			result := struct {
				ConfigPath string         `json:"config_path"`
				Created    bool           `json:"created"`
				Config     *config.Config `json:"config"`
			}{
				ConfigPath: path,
				Created:    true,
				Config:     template,
			}
			return d.PrintOutput(result, "json", false)
		},
	}
}

// AuthDoctor command factory
func NewAuthDoctorCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("auth doctor", flag.ExitOnError)

	output := shared.BindOutputFlagsWithAllowed(fs, "output", "text", "Output format: text (default), json", "text", "json")
	fix := fs.Bool("fix", false, "Attempt to fix issues where possible")
	confirm := fs.Bool("confirm", false, "Confirm applying fixes")

	return &ffcli.Command{
		Name:       "doctor",
		ShortUsage: "asc auth doctor [flags]",
		ShortHelp:  "Diagnose authentication configuration issues.",
		LongHelp: `Diagnose authentication configuration issues.

Runs a comprehensive health check across keychain availability, config files,
stored profiles, private key files, and environment variables.

Examples:
  asc auth doctor
  asc auth doctor --output json
  asc auth doctor --fix --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			normalizedOutput, err := shared.ValidateOutputFormatAllowed(*output.Output, *output.Pretty, "text", "json")
			if err != nil {
				return d.UsageErr(err)
			}
			if *fix && !*confirm {
				return d.UsageError("--fix requires --confirm")
			}

			report := authsvc.DoctorWithMigrationResolver(
				authsvc.DoctorOptions{
					Fix:            *fix && *confirm,
					Profile:        shared.ResolveProfileName(),
					StrictAuth:     shared.StrictAuthEnabled(),
					SelectionError: shared.BearerTokenOfflineError(),
				},
				doctorMigrationSuggestionResolver(ctx, d),
			)
			if normalizedOutput == "json" {
				if err := d.PrintOutput(report, "json", *output.Pretty); err != nil {
					return err
				}
			} else {
				printDoctorReport(d, report)
			}

			if report.Summary.Errors > 0 {
				return shared.NewValidationReportedError(fmt.Errorf("auth doctor: found %d error(s)", report.Summary.Errors))
			}
			return nil
		},
	}
}

func printDoctorReport(d *shared.Deps, report authsvc.DoctorReport) {
	fmt.Fprintln(d.IO.Out, "Auth Doctor")
	for _, section := range report.Sections {
		if len(section.Checks) == 0 {
			continue
		}
		fmt.Fprintf(d.IO.Out, "\n%s:\n", shared.SanitizeTerminal(section.Title))
		for _, check := range section.Checks {
			fmt.Fprintf(d.IO.Out, "  [%s] %s\n", doctorStatusLabel(check.Status), shared.SanitizeTerminal(check.Message))
		}
	}
	if len(report.Recommendations) > 0 {
		fmt.Fprintln(d.IO.Out, "\nRecommendations:")
		for i, rec := range report.Recommendations {
			fmt.Fprintf(d.IO.Out, "  %d. %s\n", i+1, shared.SanitizeTerminal(rec))
		}
	}

	if report.Summary.Errors == 0 && report.Summary.Warnings == 0 {
		fmt.Fprintln(d.IO.Out, "\nNo issues found.")
	} else {
		fmt.Fprintf(d.IO.Out, "\nFound %d warning(s) and %d error(s).\n", report.Summary.Warnings, report.Summary.Errors)
	}
}

func doctorStatusLabel(status authsvc.DoctorStatus) string {
	switch status {
	case authsvc.DoctorOK:
		return "OK"
	case authsvc.DoctorWarn:
		return "WARN"
	case authsvc.DoctorFail:
		return "FAIL"
	case authsvc.DoctorInfo:
		return "INFO"
	default:
		return strings.ToUpper(string(status))
	}
}

func doctorMigrationSuggestionResolver(ctx context.Context, d *shared.Deps) authsvc.MigrationSuggestionResolver {
	return func(input authsvc.MigrationSuggestionResolverInput) authsvc.MigrationSuggestionResolverOutput {
		result := authsvc.MigrationSuggestionResolverOutput{}
		appID := strings.TrimSpace(input.AppID)
		if appID != "" {
			result.AppID = appID
		}

		needsAppLookup := input.NeedAppID && appID == "" && strings.TrimSpace(input.AppIdentifier) != ""
		needsVersionLookup := input.NeedVersionID
		needsBuildLookup := input.NeedBuildID
		if !needsAppLookup && !needsVersionLookup && !needsBuildLookup {
			return result
		}
		if appID == "" && !needsAppLookup {
			return result
		}

		client, err := d.Client()
		if err != nil {
			return result
		}

		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()

		if needsAppLookup {
			appID, err = shared.ResolveAppIDByExactBundleID(requestCtx, client, input.AppIdentifier)
			if err != nil {
				return result
			}
		}
		if appID == "" {
			return result
		}
		result.AppID = appID

		versionString := strings.TrimSpace(input.MarketingVersion)
		if needsVersionLookup && versionString != "" {
			versionsResp, err := client.GetAppStoreVersions(
				requestCtx, appID,
				asc.WithAppStoreVersionsVersionStrings([]string{versionString}),
				asc.Limit[asc.AppStoreVersionsOption](2),
			)
			// The same version number can exist on several platforms.
			if err == nil && len(versionsResp.Data) == 1 && versionsResp.Links.Next == "" {
				result.VersionID = strings.TrimSpace(versionsResp.Data[0].ID)
			}
		}

		if needsBuildLookup {
			buildOpts := []asc.BuildsOption{
				asc.WithBuildsSort("-uploadedDate"),
				asc.Limit[asc.BuildsOption](1),
			}
			if versionString != "" {
				preReleaseResp, err := client.GetPreReleaseVersions(
					requestCtx,
					asc.WithPreReleaseVersionsAppID(appID),
					asc.WithPreReleaseVersionsVersion(versionString),
					asc.Limit[asc.PreReleaseVersionsOption](1),
				)
				if err == nil && len(preReleaseResp.Data) > 0 {
					buildOpts = append(buildOpts, asc.WithBuildsPreReleaseVersion(preReleaseResp.Data[0].ID))
				}
			}
			buildsResp, err := client.GetBuilds(requestCtx, appID, buildOpts...)
			if err == nil && len(buildsResp.Data) > 0 {
				result.BuildID = strings.TrimSpace(buildsResp.Data[0].ID)
			}
		}

		return result
	}
}

type permissionWarning struct {
	err error
}

func (p *permissionWarning) Error() string {
	return p.err.Error()
}

func (p *permissionWarning) Unwrap() error {
	return p.err
}

func validateStoredCredential(ctx context.Context, cred authsvc.Credential) error {
	var (
		privateKey *ecdsa.PrivateKey
		client     *asc.Client
		err        error
	)
	signingIssuerID := credentialSigningIssuerID(cred)
	if pemValue := strings.TrimSpace(cred.PrivateKeyPEM); pemValue != "" {
		privateKey, err = authsvc.LoadPrivateKeyFromPEM([]byte(pemValue))
		if err != nil {
			return shared.WithPrivateKeyDiagnostic(fmt.Errorf("invalid private key: %w", err), err)
		}
		client, err = asc.NewClientFromPEM(cred.KeyID, signingIssuerID, pemValue)
		if err != nil {
			return shared.WithPrivateKeyDiagnostic(err, err)
		}
	} else {
		pemBytes, err := authsvc.ReadValidatedKeyFile(cred.PrivateKeyPath)
		if err != nil {
			return shared.WithPrivateKeyDiagnostic(fmt.Errorf("invalid private key: %w", err), err)
		}
		privateKey, err = authsvc.LoadPrivateKeyFromPEM(pemBytes)
		if err != nil {
			return shared.WithPrivateKeyDiagnostic(fmt.Errorf("invalid private key: %w", err), err)
		}
		client, err = asc.NewClientFromPEM(cred.KeyID, signingIssuerID, string(pemBytes))
		if err != nil {
			return shared.WithPrivateKeyDiagnostic(err, err)
		}
	}
	if _, err := asc.GenerateJWT(cred.KeyID, signingIssuerID, privateKey); err != nil {
		return fmt.Errorf("failed to generate JWT: %w", err)
	}
	if err := probeCredential(ctx, client, cred.KeyType); err != nil {
		if isPermissionOnlyFailure(err) {
			return &permissionWarning{err: err}
		}
		return withValidationDiagnostic(err, err)
	}
	return nil
}

func credentialSigningIssuerID(cred authsvc.Credential) string {
	if config.IsIndividualCredentialKeyType(cred.KeyType) {
		return ""
	}
	return cred.IssuerID
}

func credentialProbeName(keyType string) string {
	if config.IsEnterpriseCredentialKeyType(keyType) {
		return "bundle IDs list"
	}
	return "apps list"
}

// probeCredential makes one cheap authenticated read on the key's API.
func probeCredential(ctx context.Context, client *asc.Client, keyType string) error {
	if config.IsEnterpriseCredentialKeyType(keyType) {
		client.UseEnterpriseProgramAPI()
		_, err := client.GetBundleIDs(ctx, asc.Limit[asc.BundleIDsOption](1))
		return err
	}
	_, err := client.GetApps(ctx, asc.Limit[asc.AppsOption](1))
	return err
}

func validateLoginCredentials(ctx context.Context, keyID, issuerID, keyPath, privateKeyPEM, keyType string, network bool) error {
	var privateKey *ecdsa.PrivateKey
	var err error
	if privateKeyPEM != "" {
		privateKey, err = authsvc.LoadPrivateKeyFromPEM([]byte(privateKeyPEM))
	} else {
		privateKey, err = authsvc.LoadPrivateKey(keyPath)
	}
	if err != nil {
		return shared.WithPrivateKeyDiagnostic(fmt.Errorf("failed to load private key: %w", err), err)
	}
	if _, err := loginJWTGenerator(keyID, issuerID, privateKey); err != nil {
		return shared.WithDiagnostic(fmt.Errorf("failed to generate JWT: %w", err), shared.DiagnosticInternalError, "--private-key")
	}
	if network {
		if err := loginNetworkValidate(ctx, keyID, issuerID, keyPath, privateKeyPEM, keyType); err != nil {
			return withLoginNetworkDiagnostic(fmt.Errorf("network validation failed: %w", err), err)
		}
	}
	return nil
}

// withLoginNetworkDiagnostic types a failed login network check. A failure
// that carries an App Store Connect HTTP status is left to the central error
// classifier, so it is reported like the same response on any other command;
// only a failure without a response, such as a transport error, is typed
// request_failed here.
func withLoginNetworkDiagnostic(rendered, cause error) error {
	if status, ok := errors.AsType[interface {
		error
		HTTPStatusCode() int
	}](cause); ok && status.HTTPStatusCode() > 0 {
		return rendered
	}
	return shared.WithDiagnostic(rendered, shared.DiagnosticRequestFailed, "")
}

// withValidationDiagnostic types one failed auth status --validate probe. The
// command reports every probe in its output and exits 1, so the probe's own
// error never reaches the central classifier; this diagnostic is the only
// type the summary error can carry.
func withValidationDiagnostic(rendered, cause error) error {
	if asc.IsRequiredAgreementError(cause) {
		return rendered
	}
	code := shared.DiagnosticRequestFailed
	if errors.Is(cause, asc.ErrUnauthorized) {
		code = shared.DiagnosticAuthenticationRejected
	}
	return shared.WithDiagnostic(rendered, code, "")
}

// printPrivateKeyPermissionRemediation follows a key file refusal with the
// exact commands that repair the file, so a first login recovers without
// consulting auth doctor: chmod for an over-permissive key or one its owner
// can't read, preceded by chown when another user owns the file and the
// caller is not root. It offers --fix-permissions only where that flag can
// apply the fix. Other private-key failures print nothing.
func printPrivateKeyPermissionRemediation(d *shared.Deps, cause error, keyPath string) {
	kind, ok := authsvc.PrivateKeyErrorKindOf(cause)
	if !ok || (kind != authsvc.PrivateKeyPermissionsInsecure && kind != authsvc.PrivateKeyPermissionDenied) {
		return
	}
	fix, err := authsvc.PrivateKeyFileFixFor(keyPath)
	if err != nil {
		if kind == authsvc.PrivateKeyPermissionsInsecure {
			fmt.Fprintln(d.IO.ErrOut, "Re-run with --fix-permissions to let asc change the file to 0600.")
		}
		return
	}
	// An owner who can already read the file was denied for another reason,
	// such as a directory on its path, which no change to the file repairs.
	if kind == authsvc.PrivateKeyPermissionDenied && fix.CanChangeMode && fix.Mode&0o400 != 0 {
		return
	}
	offerFlag := kind == authsvc.PrivateKeyPermissionsInsecure && fix.CanChangeMode
	if len(fix.Commands) == 0 {
		switch {
		case offerFlag:
			fmt.Fprintln(d.IO.ErrOut, "Re-run with --fix-permissions to let asc change the file to 0600.")
		case !fix.CanChangeMode:
			fmt.Fprintln(d.IO.ErrOut, "Another user owns this file: make yourself its owner, then change it to mode 0600.")
		default:
			fmt.Fprintln(d.IO.ErrOut, "Change the file to mode 0600 so only you can read it.")
		}
		return
	}
	fmt.Fprintln(d.IO.ErrOut, "To fix, run:")
	for _, command := range fix.Commands {
		fmt.Fprintf(d.IO.ErrOut, "  %s\n", shared.SanitizeTerminal(command))
	}
	if offerFlag {
		fmt.Fprintln(d.IO.ErrOut, "Or re-run with --fix-permissions to let asc change the file to 0600.")
	}
}

func loginIssuerIDHint(keyType string) shared.JSONHint {
	if config.IsEnterpriseCredentialKeyType(keyType) {
		return "Pass --issuer-id with the issuer ID shown at https://developer.apple.com under Users and Access > Integrations."
	}
	return "Pass --issuer-id with the issuer ID shown near the top of the API keys page, " + authsvc.APIKeysURL + ". An individual key has none; pass --key-type individual instead."
}

func loginKeyFileHint(keyType string) shared.JSONHint {
	return "Set --private-key to the path of the unchanged .p8 key file downloaded from Apple. " + shared.LostPrivateKeyHint(keyType)
}

// needsOtherKeyFile reports a key file that no change to its mode makes usable:
// it is missing, a directory, or not an App Store Connect private key.
func needsOtherKeyFile(cause error) bool {
	switch kind, _ := authsvc.PrivateKeyErrorKindOf(cause); kind {
	case authsvc.PrivateKeyNotFound, authsvc.PrivateKeyInvalidFormat, authsvc.PrivateKeyUnsupportedAlgorithm:
		return true
	}
	return false
}

// printPrivateKeyFileHint says which file --private-key needs. For a missing
// file it first names the absolute path a relative key path was looked up at,
// and offers the same file name in ~/Downloads, where a browser saves the key
// downloaded from App Store Connect, when it exists there.
func printPrivateKeyFileHint(d *shared.Deps, cause error, keyPath, keyType string) {
	if !needsOtherKeyFile(cause) {
		return
	}
	hint := string(loginKeyFileHint(keyType))
	if kind, _ := authsvc.PrivateKeyErrorKindOf(cause); kind == authsvc.PrivateKeyNotFound {
		if !filepath.IsAbs(keyPath) && !strings.HasPrefix(keyPath, "~") {
			if abs, err := d.Abs(keyPath); err == nil {
				fmt.Fprintf(d.IO.ErrOut, "Looked for %s\n", shared.SanitizeTerminal(abs))
			}
		}
		if downloaded := downloadedKeyFileHint(keyPath); downloaded != "" {
			hint = downloaded
		}
	}
	fmt.Fprintf(d.IO.ErrOut, "Hint: %s\n", hint)
}

func downloadedKeyFileHint(keyPath string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	downloaded := filepath.Join(home, "Downloads", filepath.Base(keyPath))
	if info, err := os.Stat(downloaded); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	arg, ok := shared.ShellQuote(downloaded)
	if !ok {
		return "the key is in Downloads; re-run with --private-key set to its full path."
	}
	return "the key is in Downloads; re-run with --private-key " + arg
}

// privateKeyPermissionJSONHint offers --fix-permissions in the JSON error for
// an over-permissive key file the caller can change, matching the text
// remediation, without naming the file's path.
func privateKeyPermissionJSONHint(cause error, keyPath string, flagName shared.JSONHint) shared.JSONHint {
	if kind, _ := authsvc.PrivateKeyErrorKindOf(cause); kind != authsvc.PrivateKeyPermissionsInsecure {
		return ""
	}
	if fix, err := authsvc.PrivateKeyFileFixFor(keyPath); err == nil && !fix.CanChangeMode {
		return "Another user owns the file passed to " + flagName + ". Change ownership to your user and run chmod 600 on it."
	}
	return "Run chmod 600 on the file passed to " + flagName + ", or re-run asc auth login with --fix-permissions to let asc change it to 0600."
}

// privateKeyTooPermissiveMessage names the refused key file's mode, so the
// caller sees which bits let other users read it.
func privateKeyTooPermissiveMessage(keyPath string) string {
	if info, err := os.Stat(keyPath); err == nil {
		return fmt.Sprintf("private key file is too permissive (mode %#o); other users can read this credential", info.Mode().Perm())
	}
	return "private key file is too permissive; other users can read this credential"
}

func validateLoginNetwork(ctx context.Context, keyID, issuerID, keyPath, privateKeyPEM, keyType string) error {
	var client *asc.Client
	var err error
	if privateKeyPEM != "" {
		client, err = asc.NewClientFromPEM(keyID, issuerID, privateKeyPEM)
	} else {
		client, err = asc.NewClient(keyID, issuerID, keyPath)
	}
	if err != nil {
		return err
	}
	return probeCredential(ctx, client, keyType)
}

// loginConfigPath returns the config file a keychain-bypassing login writes:
// ./.asc/config.json with --local, otherwise ASC_CONFIG_PATH when set (the only
// file reads consult then), otherwise the global config.
func loginConfigPath(local bool) (string, error) {
	if local {
		return config.LocalPath()
	}
	return config.DefaultWritePath()
}

// savedDefaultProfile returns the default profile name in the config file that
// auth login updates, or "" when it holds none.
func savedDefaultProfile(bypassKeychain, local bool) string {
	path, err := loginConfigPath(local)
	if !bypassKeychain {
		path, err = authsvc.ConfigStorePath()
	}
	if err != nil {
		return ""
	}
	cfg, err := config.LoadAt(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cfg.DefaultKeyName)
}

// warnFolderUsesOtherCredentials tells the user when this folder's own config
// file keeps asc from using the profile name that login just stored in
// writtenPath: the folder has credentials of its own, or names another default.
func warnFolderUsesOtherCredentials(d *shared.Deps, writtenPath, name string) {
	path, cfg, err := authsvc.CredentialConfig()
	if err != nil {
		return
	}
	if !config.SamePath(path, writtenPath) {
		if written, err := config.LoadAt(writtenPath); err == nil && authsvc.SameDefaultCredential(cfg, written) {
			return
		}
		fmt.Fprintf(
			d.IO.ErrOut,
			"Warning: in this folder, asc reads %s instead of %s; to store the credentials for this folder, log in again with --local and the same --name, which replaces any profile of that name there.\n",
			shared.SanitizeTerminal(path),
			shared.SanitizeTerminal(writtenPath),
		)
		return
	}

	folderPath, err := config.Path()
	if err != nil || config.SamePath(folderPath, writtenPath) {
		return
	}
	folderConfig, err := config.LoadAt(folderPath)
	if err != nil {
		return
	}
	if folderDefault := strings.TrimSpace(folderConfig.DefaultKeyName); folderDefault != "" && folderDefault != name {
		advice := "pass its name to the --name flag of asc auth switch in this folder"
		if quoted, ok := shared.ShellQuoteFlagValue(name); ok {
			advice = "run asc auth switch --name " + quoted + " in this folder"
		}
		fmt.Fprintf(
			d.IO.ErrOut,
			"Warning: in this folder, asc reads the default profile from %s, which names '%s'; to make '%s' the default here, %s. ASC_PROFILE, when set, still overrides the default.\n",
			shared.SanitizeTerminal(folderPath),
			shared.SanitizeTerminal(folderDefault),
			shared.SanitizeTerminal(name),
			advice,
		)
	}
}

// warnRetainedGlobalCredentials tells the user when logout left credentials in
// ~/.asc/config.json because ASC_CONFIG_PATH scoped cleanup to another file.
// An empty name refers to all stored credentials.
func warnRetainedGlobalCredentials(d *shared.Deps, name string) {
	globalPath, retained, err := authsvc.RetainedGlobalConfigCredentials(name)
	if err != nil {
		fmt.Fprintf(d.IO.ErrOut, "Warning: could not check ~/.asc/config.json for credentials that auth logout left in place: %s\n", shared.SanitizeTerminal(err.Error()))
		return
	}
	if !retained {
		return
	}
	held := "stored credentials"
	if name != "" {
		held = fmt.Sprintf("credentials named '%s'", shared.SanitizeTerminal(name))
	}
	fmt.Fprintf(
		d.IO.ErrOut,
		"Warning: ASC_CONFIG_PATH is set, so auth logout did not change %s, which still holds %s; to remove them, run auth logout with ASC_CONFIG_PATH unset or pass --include-global.\n",
		shared.SanitizeTerminal(globalPath),
		held,
	)
}

func loginStorageMessage(bypassKeychain, local bool) (string, error) {
	if bypassKeychain {
		path, err := loginConfigPath(local)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Storing credentials in config file at %s", path), nil
	}

	keychainAvailable, err := authsvc.KeychainAvailable()
	if err != nil {
		return "", err
	}
	if keychainAvailable {
		return "Storing credentials in system keychain", nil
	}
	path, err := authsvc.ConfigStorePath()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("System keychain unavailable; storing credentials in config file at %s", path), nil
}

// reportLoginCredentialShapes fails only when the key ID is an issuer UUID and
// the issuer ID is not, which can only mean the two values were swapped.
// Everything less certain is written to stderr as a warning so valid but
// unusual credentials never block a login.
func reportLoginCredentialShapes(d *shared.Deps, keyID, issuerID string, individualKey bool) error {
	if individualKey {
		return nil
	}
	findings := authsvc.InspectCredentialShapes(
		authsvc.CredentialShapeLabels{KeyID: "--key-id", IssuerID: "--issuer-id"},
		keyID,
		issuerID,
	)
	for _, finding := range findings {
		if !finding.DefiniteSwap {
			continue
		}
		return shared.WithDiagnostic(
			d.UsageErrorf("auth login: %s. %s", finding.Message, finding.Recommendation),
			shared.DiagnosticInvalidInput,
			finding.Field,
		)
	}
	for _, finding := range findings {
		fmt.Fprintf(d.IO.ErrOut, "Warning: %s. %s\n", finding.Message, finding.Recommendation)
	}
	return nil
}

// AuthLogin command factory
func newAuthLoginCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("auth login", flag.ExitOnError)

	name := fs.String("name", "", "Friendly name for this key (optional on first login: defaults to --profile, ASC_PROFILE, or \"default\" when no profiles are stored)")
	keyID := fs.String("key-id", "", "App Store Connect API Key ID (read from an AuthKey_<KEY_ID>.p8 file name when omitted)")
	issuerID := fs.String("issuer-id", "", "App Store Connect Issuer ID")
	keyType := fs.String("key-type", config.CredentialKeyTypeTeam, "API key type: team, individual, or enterprise (Enterprise Program API)")
	keyPath := fs.String("private-key", "", "Path to private key (.p8) file")
	keyJSON := fs.String("key-json", "", "Path to a JSON API key file with key_id, issuer_id and key; replaces --key-id, --issuer-id and --private-key")
	bypassKeychain := fs.Bool("bypass-keychain", false, "Store credentials in config.json instead of keychain")
	local := fs.Bool("local", false, "When bypassing keychain, write to ./.asc/config.json")
	network := fs.Bool("network", false, "Validate credentials with a lightweight API request")
	skipValidation := fs.Bool("skip-validation", false, "Skip JWT and network validation checks")
	fixPermissions := fs.Bool("fix-permissions", false, "Change an over-permissive private key file to 0600 before reading it")

	return &ffcli.Command{
		Name:       "login",
		ShortUsage: "asc auth login [flags]",
		ShortHelp:  "Register and store App Store Connect API key credentials.",
		LongHelp: `Register and store App Store Connect API key credentials.

This command stores your API credentials in the system keychain when available,
with a local config fallback (restricted permissions). Use --bypass-keychain to
explicitly bypass keychain and write credentials to a config file instead: the
ASC_CONFIG_PATH file when that variable is set, otherwise ~/.asc/config.json.
Add --local to write ./.asc/config.json for the current repo.

--name may be omitted on a first login: with no stored profiles the key is saved
as "default". Once profiles exist, --name is required and the error lists them.

The profile you store becomes the default for commands that name no profile. Use
asc auth switch to choose another one.

The private key file must not be readable by other users. An over-permissive key
fails validation and, when its path is safe to render, prints the exact chmod
command that repairs it. Pass --fix-permissions to let asc change the file to
0600 first and report what it changed. If the operating system cannot securely
open the file for descriptor-bound repair, asc fails without changing it.

Examples:
  asc auth login --name "MyKey" --key-id "ABC123" --issuer-id "DEF456" --private-key /path/to/AuthKey.p8
  asc auth login --name "MyIndividualKey" --key-id "ABC123" --key-type individual --private-key /path/to/AuthKey.p8
  asc auth login --bypass-keychain --local --name "MyKey" --key-id "ABC123" --issuer-id "DEF456" --private-key /path/to/AuthKey.p8
  asc auth login --name "MyEnterpriseKey" --key-id "ABC123" --issuer-id "DEF456" --key-type enterprise --private-key /path/to/AuthKey.p8
  asc auth login --network --name "MyKey" --key-id "ABC123" --issuer-id "DEF456" --private-key /path/to/AuthKey.p8
  asc auth login --skip-validation --name "MyKey" --key-id "ABC123" --issuer-id "DEF456" --private-key /path/to/AuthKey.p8
  asc auth login --fix-permissions --name "MyKey" --key-id "ABC123" --issuer-id "DEF456" --private-key /path/to/AuthKey.p8
  asc auth login --name "MyKey" --key-json /path/to/api_key.json

--key-json reads the key ID, issuer ID and private key from a JSON API key file
with key_id, issuer_id and key (PEM text, or its base64 when
is_key_content_base64 is true); "in_house": true selects --key-type enterprise.
Without a keychain, the key is written to a 0600 file in the keys directory
beside the config file, and that file's path is printed to stderr.

When using system keychain storage, the encrypted key material is stored in keychain
so commands continue to work even if the original .p8 file is removed.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			bypassKeychainEnabled := *bypassKeychain || authsvc.ShouldBypassKeychain()
			if *local && !bypassKeychainEnabled {
				return shared.WithDiagnostic(d.UsageError("--local requires --bypass-keychain or ASC_BYPASS_KEYCHAIN set to 1/true/yes/on"), shared.DiagnosticInvalidInput, "--local")
			}
			if *skipValidation && *network {
				return shared.WithDiagnostic(d.InvalidUsageError("--skip-validation and --network are mutually exclusive"), shared.DiagnosticConflictingInput, "--skip-validation")
			}
			privateKeyPEM := ""
			if shared.FlagProvided(fs, "key-json") {
				for _, conflicting := range []string{"key-id", "issuer-id", "private-key"} {
					if shared.FlagProvided(fs, conflicting) {
						return shared.WithDiagnostic(d.InvalidUsageErrorf("--key-json cannot be combined with --%s", conflicting), shared.DiagnosticConflictingInput, "--key-json")
					}
				}
				if strings.TrimSpace(*keyJSON) == "" {
					return d.RequiredFlag("--key-json")
				}
				loaded, err := readLoginKeyJSON(d, *keyJSON, *fixPermissions)
				if err != nil {
					return err
				}
				if shared.FlagProvided(fs, "key-type") {
					explicit := config.NormalizeCredentialKeyType(*keyType)
					if explicit == config.CredentialKeyTypeIndividual || (loaded.KeyType != "" && explicit != loaded.KeyType) {
						return shared.WithDiagnostic(
							d.InvalidUsageErrorf(`--key-type %s conflicts with "in_house": %t in the --key-json file`, explicit, loaded.KeyType == config.CredentialKeyTypeEnterprise),
							shared.DiagnosticConflictingInput,
							"--key-type",
						)
					}
				} else if loaded.KeyType != "" {
					*keyType = loaded.KeyType
				}
				*keyID, *issuerID, privateKeyPEM = loaded.KeyID, loaded.IssuerID, loaded.PrivateKeyPEM
			}
			if !shared.FlagProvided(fs, "name") {
				profileName, err := omittedLoginProfileName(d, bypassKeychainEnabled, *local)
				if err != nil {
					return err
				}
				*name = profileName
			}
			if strings.TrimSpace(*name) == "" {
				return d.RequiredFlag("--name")
			}
			trimmedKeyID := strings.TrimSpace(*keyID)
			if !shared.FlagProvided(fs, "key-id") {
				if inferred := keyIDHintFromKeyPath(*keyPath); inferred != "" {
					fmt.Fprintf(d.IO.ErrOut, "Using --key-id %s from the private key file name\n", inferred)
					trimmedKeyID = inferred
				}
			}
			if trimmedKeyID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --key-id is required")
				if hint := keyIDHintFromKeyPath(*keyPath); hint != "" {
					fmt.Fprintf(d.IO.ErrOut, "Hint: the key file name suggests --key-id %s\n", hint)
				} else {
					fmt.Fprintln(d.IO.ErrOut, "Hint: the key ID is listed next to the key on the API keys page and in the downloaded file name, AuthKey_<KEY_ID>.p8.")
				}
				fmt.Fprintf(d.IO.ErrOut, "Hint: create an API key at %s, then run: %s\n", authsvc.APIKeysURL, authsvc.LoginCommandExample)
				return shared.MissingRequiredUsageError("--key-id")
			}
			*keyID = trimmedKeyID
			normalizedKeyType := config.NormalizeCredentialKeyType(*keyType)
			if !config.IsValidCredentialKeyType(normalizedKeyType) {
				return shared.WithDiagnostic(d.InvalidUsageError("--key-type must be one of: team, individual, enterprise"), shared.DiagnosticInvalidInput, "--key-type")
			}
			trimmedIssuerID := strings.TrimSpace(*issuerID)
			if normalizedKeyType != config.CredentialKeyTypeIndividual && trimmedIssuerID == "" {
				err := d.RequiredFlag("--issuer-id")
				fmt.Fprintf(d.IO.ErrOut, "Hint: %s\n", loginIssuerIDHint(normalizedKeyType))
				return shared.WithJSONRecoveryHint(err, loginIssuerIDHint(normalizedKeyType))
			}
			if normalizedKeyType == config.CredentialKeyTypeIndividual && trimmedIssuerID != "" {
				return shared.WithDiagnostic(d.InvalidUsageError("--issuer-id must be omitted when --key-type individual"), shared.DiagnosticConflictingInput, "--issuer-id")
			}
			*issuerID = trimmedIssuerID
			if privateKeyPEM == "" && strings.TrimSpace(*keyPath) == "" {
				err := d.RequiredFlag("--private-key")
				fmt.Fprintf(d.IO.ErrOut, "Hint: %s\n", loginKeyFileHint(normalizedKeyType))
				return shared.WithJSONRecoveryHint(err, loginKeyFileHint(normalizedKeyType))
			}
			if err := reportLoginCredentialShapes(d, *keyID, *issuerID, normalizedKeyType == config.CredentialKeyTypeIndividual); err != nil {
				return err
			}

			if privateKeyPEM == "" {
				if *fixPermissions {
					changed, err := authsvc.FixPrivateKeyFilePermissions(*keyPath)
					// A missing file is left to ValidateKeyFile below, which
					// reports it as a usage error naming the path.
					if kind, _ := authsvc.PrivateKeyErrorKindOf(err); err != nil && kind != authsvc.PrivateKeyNotFound {
						rendered := errors.New(shared.SanitizeTerminal(fmt.Sprintf("auth login: failed to fix private key permissions: %v", err)))
						return shared.WithPrivateKeyDiagnostic(shared.NewErrorWithCause(rendered, err), err)
					}
					if changed {
						fmt.Fprintf(d.IO.ErrOut, "Changed private key file permissions to 0600: %s\n", shared.SanitizeTerminal(*keyPath))
					}
				}

				if err := authsvc.ValidateKeyFile(*keyPath); err != nil {
					message := err.Error()
					if kind, _ := authsvc.PrivateKeyErrorKindOf(err); kind == authsvc.PrivateKeyPermissionsInsecure {
						message = privateKeyTooPermissiveMessage(*keyPath)
					}
					rendered := shared.WithPrivateKeyDiagnostic(d.InvalidInputErrorf("auth login: invalid private key: %s", message), err)
					printPrivateKeyPermissionRemediation(d, err, *keyPath)
					printPrivateKeyFileHint(d, err, *keyPath, normalizedKeyType)
					hint := privateKeyPermissionJSONHint(err, *keyPath, "--private-key")
					if needsOtherKeyFile(err) {
						hint = loginKeyFileHint(normalizedKeyType)
					}
					return shared.WithJSONRecoveryHint(rendered, hint)
				}
			}

			if !*skipValidation {
				if err := validateLoginCredentials(ctx, *keyID, *issuerID, *keyPath, privateKeyPEM, normalizedKeyType, *network); err != nil {
					return fmt.Errorf("auth login: %w", err)
				}
			}

			storageMessage, err := loginStorageMessage(bypassKeychainEnabled, *local)
			if err != nil {
				return wrapAuthConfigError("auth login", err)
			}
			fmt.Fprintln(d.IO.Out, storageMessage)
			previousDefault := savedDefaultProfile(bypassKeychainEnabled, *local)

			// Store credentials securely
			writtenKeyPath := ""
			if bypassKeychainEnabled {
				path, err := loginConfigPath(*local)
				if err != nil {
					return wrapAuthConfigError("auth login", err)
				}
				if privateKeyPEM != "" {
					writtenKeyPath, err = authsvc.StoreCredentialsPEMConfigAtWithKeyType(*name, *keyID, *issuerID, privateKeyPEM, path, normalizedKeyType)
				} else {
					err = authsvc.StoreCredentialsConfigAtWithKeyType(*name, *keyID, *issuerID, *keyPath, path, normalizedKeyType)
				}
				if err != nil {
					return wrapAuthConfigWriteError("auth login: failed to store credentials", err, *local)
				}
				if *local {
					d.WarnLocalConfigShadowed(path)
				} else {
					warnFolderUsesOtherCredentials(d, path, strings.TrimSpace(*name))
				}
			} else {
				var err error
				if privateKeyPEM != "" {
					writtenKeyPath, err = authsvc.StoreCredentialsPEMWithKeyType(*name, *keyID, *issuerID, privateKeyPEM, normalizedKeyType)
				} else {
					err = authsvc.StoreCredentialsWithKeyType(*name, *keyID, *issuerID, *keyPath, normalizedKeyType)
				}
				if err != nil {
					return loginStoreError(err)
				}
			}
			if writtenKeyPath != "" {
				fmt.Fprintf(d.IO.ErrOut, "Private key from --key-json saved to %s\n", shared.SanitizeTerminal(writtenKeyPath))
			}

			registered := strings.TrimSpace(*name)
			fmt.Fprintf(d.IO.Out, "Successfully registered API key '%s'\n", shared.SanitizeTerminal(registered))
			// Commands that name no profile now use this key, possibly of another team.
			shared.PrintDefaultProfileChange(d.IO.Out, previousDefault, registered)
			return nil
		},
	}
}

const loginKeychainHint = "This process cannot use the system keychain. Rerun asc auth login where the keychain is reachable and unlocked, or add --bypass-keychain to store the credentials in the config file."

// loginDefaultSaveError says how to use credentials that login stored in the
// keychain without making them the default, before the config file advice.
func loginDefaultSaveError(stored *authsvc.DefaultProfileSaveError) error {
	err := wrapAuthConfigError("auth login", stored)
	const jsonHint shared.JSONHint = "Do not log in again. Run commands as asc --profile PROFILE COMMAND, or make it the default with asc auth switch --name PROFILE once the config file can be written."
	advice := shared.CarriedJSONHint(err)
	if advice != "" {
		advice = " " + advice
	}
	return shared.WithRecoveryTemplate(err, jsonHint+advice, "PROFILE", shared.ShellQuoteFlagValueOr(stored.Name, "PROFILE"))
}

// loginStoreError explains credentials that login could not store: a stored
// profile that has to be removed first, a system keychain that refused, or,
// without a keychain, a config file that could not be written.
func loginStoreError(err error) error {
	if stored, ok := errors.AsType[*authsvc.DefaultProfileSaveError](err); ok {
		return loginDefaultSaveError(stored)
	}
	const prefix = "auth login: failed to store credentials"
	if conflict, ok := errors.AsType[*authsvc.ProfileNameConflictError](err); ok {
		hint := "Remove only the existing profile by passing its name to the --name flag of asc auth logout, then retry."
		if quoted, ok := shared.ShellQuoteFlagValue(conflict.Existing); ok {
			hint = "Remove the existing profile with `asc auth logout --name " + quoted + " --confirm` and retry."
		}
		return shared.WithRecoveryHints(fmt.Errorf("%s: %w", prefix, err), hint, "Remove only the existing profile with asc auth logout --name PROFILE --confirm, then retry.")
	}
	if isKeychainFailure(err) {
		return loginKeychainError(fmt.Errorf("%s: %w", prefix, err))
	}
	return wrapAuthConfigError(prefix, err)
}

// loginKeychainError types a system keychain that refused to list or store
// credentials and names the way to log in without it. Other errors are
// returned as they are.
func loginKeychainError(err error) error {
	if !isKeychainFailure(err) {
		return err
	}
	return shared.WithDiagnostic(shared.WithRecoveryHints(shared.NewValidationError(err), loginKeychainHint, loginKeychainHint), shared.DiagnosticDependencyFailed, "")
}

func isKeychainFailure(err error) bool {
	return errors.Is(err, authsvc.ErrKeychainReadFailed) || errors.Is(err, authsvc.ErrKeychainWriteFailed)
}

// defaultLoginProfileName is the name stored credentials resolve to when none
// was given, matching the name unnamed legacy credentials are listed under.
const defaultLoginProfileName = "default"

// omittedLoginProfileName chooses the profile name for `auth login` without
// --name. With nothing stored in the destination it uses the profile selected
// with --profile or ASC_PROFILE, or the default name; once
// profiles exist it refuses to guess, so an implicit default can never overwrite
// one, and lists the names to pass explicitly.
func omittedLoginProfileName(d *shared.Deps, bypassKeychain, local bool) (string, error) {
	names, err := existingLoginProfileNames(bypassKeychain, local)
	if err != nil {
		return "", loginKeychainError(fmt.Errorf("auth login: %w", err))
	}
	if len(names) == 0 {
		if selected := shared.ResolveProfileName(); selected != "" {
			return selected, nil
		}
		return defaultLoginProfileName, nil
	}
	update := "one of those names"
	if quoted, ok := shared.ShellQuoteFlagValue(names[0]); ok {
		update = quoted
	}
	return "", shared.WithDiagnostic(
		d.MissingUsageErrorf(
			"--name is required when profiles already exist (%s); re-run with --name %s to update that profile, or --name with a new name to add one",
			strings.Join(names, ", "), update,
		),
		shared.DiagnosticRequiredInputMissing,
		"--name",
	)
}

// existingLoginProfileNames lists the profile names in the store `auth login`
// would write to: the config file from loginConfigPath when bypassing the
// keychain, otherwise the merged keychain and config credentials.
func existingLoginProfileNames(bypassKeychain, local bool) ([]string, error) {
	if !bypassKeychain {
		credentials, err := listCredentialSummaries()
		if err != nil {
			if _, ok := errors.AsType[*authsvc.CredentialsWarning](err); !ok {
				return nil, fmt.Errorf("failed to list credentials: %w", err)
			}
		}
		names := make([]string, 0, len(credentials))
		for _, credential := range credentials {
			names = appendProfileName(names, credential.Name)
		}
		if defaultPath, pathErr := config.DefaultWritePath(); pathErr == nil && strings.TrimSpace(defaultPath) != "" {
			if defaultCfg, loadErr := config.LoadAt(defaultPath); loadErr == nil {
				names = appendConfigProfileNames(names, defaultCfg)
			}
		}
		return names, nil
	}

	path, err := loginConfigPath(local)
	if err != nil {
		return nil, err
	}
	cfg, err := config.LoadAt(path)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return appendConfigProfileNames(make([]string, 0, len(cfg.Keys)+1), cfg), nil
}

func appendConfigProfileNames(names []string, cfg *config.Config) []string {
	if cfg == nil {
		return names
	}
	for _, credential := range cfg.Keys {
		names = appendProfileName(names, credential.Name)
	}
	if strings.TrimSpace(cfg.KeyID) != "" {
		legacyName := strings.TrimSpace(cfg.DefaultKeyName)
		if legacyName == "" {
			legacyName = defaultLoginProfileName
		}
		names = appendProfileName(names, legacyName)
	}
	return names
}

func appendProfileName(names []string, name string) []string {
	name = strings.TrimSpace(name)
	if name == "" || slices.Contains(names, name) {
		return names
	}
	return append(names, name)
}

// AuthExportToConfigCommand copies keychain-backed credentials to config.json.
func newAuthExportToConfigCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("auth export-to-config", flag.ExitOnError)

	confirm := fs.Bool("confirm", false, "Confirm writing keychain credentials to config.json")
	local := fs.Bool("local", false, "Write credentials to ./.asc/config.json in the current repo")
	configPath := fs.String("config", "", "Write credentials to this config.json path")
	privateKeyDir := fs.String("private-key-dir", "", "Directory for exported .p8 files when original key files are missing")
	removeKeychain := fs.Bool("remove-keychain", false, "Remove migrated credentials from keychain after config.json is written")
	output := shared.BindOutputFlagsWithAllowed(fs, "output", defaultAuthStatusOutputFormat(d), "Output format: table, json", "table", "json")

	return &ffcli.Command{
		Name:       "export-to-config",
		ShortUsage: "asc auth export-to-config --confirm [flags]",
		ShortHelp:  "Copy keychain credentials into config.json.",
		LongHelp: `Copy keychain credentials into config.json.

This helps move from system keychain storage to JSON config storage. Credentials
are written to ~/.asc/config.json by default, or to ./.asc/config.json with
--local. If a keychain entry has embedded private key material and the original
.p8 file is missing, the key is exported as a secure .p8 file and config.json
references that exported file.

Use --remove-keychain to delete migrated keychain entries after config.json is
written successfully. Otherwise keychain entries are left in place.

Examples:
  asc auth export-to-config --confirm
  asc auth export-to-config --confirm --local
  asc auth export-to-config --confirm --private-key-dir ~/.asc/keys
  asc auth export-to-config --confirm --remove-keychain
  asc auth export-to-config --confirm --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			normalizedOutput, err := shared.ValidateOutputFormatAllowed(*output.Output, *output.Pretty, "table", "json")
			if err != nil {
				return d.UsageErr(err)
			}
			// --profile would otherwise be ignored and every profile exported.
			if strings.TrimSpace(shared.SelectedProfile()) != "" {
				return shared.WithDiagnostic(
					d.InvalidUsageError("--profile does not select what auth export-to-config exports; remove it to export every keychain profile"),
					shared.DiagnosticConflictingInput,
					"--"+shared.RootProfileFlagName,
				)
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			if *local && *configPath != "" {
				return d.InvalidUsageError("--local and --config are mutually exclusive")
			}

			targetConfigPath := *configPath
			if targetConfigPath == "" {
				if *local {
					targetConfigPath, err = config.LocalPath()
				} else {
					targetConfigPath, err = config.DefaultWritePath()
				}
				if err != nil {
					return wrapAuthConfigError("auth export-to-config", err)
				}
			} else {
				targetConfigPath, err = d.Abs(targetConfigPath)
				if err != nil {
					return fmt.Errorf("auth export-to-config: invalid --config: %w", err)
				}
			}

			result, err := migrateKeychainToConfig(authsvc.MigrateKeychainToConfigOptions{
				ConfigPath:     targetConfigPath,
				PrivateKeyDir:  *privateKeyDir,
				RemoveKeychain: *removeKeychain,
			})
			if err != nil {
				return wrapAuthMigrationError(err)
			}

			if normalizedOutput == "json" {
				return d.PrintOutput(result, "json", *output.Pretty)
			}
			printMigrateToConfigResult(d, result, *removeKeychain)
			return nil
		},
	}
}

func printMigrateToConfigResult(d *shared.Deps, result authsvc.MigrateKeychainToConfigResult, removeKeychain bool) {
	fmt.Fprintf(d.IO.Out, "Migrated %d credential(s) to %s\n", len(result.Migrated), result.ConfigPath)
	if result.PrivateKeyDir != "" {
		fmt.Fprintf(d.IO.Out, "Private key directory: %s\n", result.PrivateKeyDir)
	}
	if len(result.Migrated) > 0 {
		fmt.Fprintln(d.IO.Out)
		asc.RenderTableTo(
			d.IO.Out,
			[]string{"Name", "Key ID", "Private Key", "Exported"},
			buildMigrateToConfigRows(result.Migrated),
		)
	}
	if result.RemovedFromKeychain {
		fmt.Fprintln(d.IO.Out, "\nRemoved migrated credentials from keychain.")
	} else if removeKeychain && len(result.Warnings) > 0 {
		fmt.Fprintln(d.IO.Out, "\nKeychain cleanup incomplete; inspect warnings below.")
	} else {
		fmt.Fprintln(d.IO.Out, "\nKeychain entries were left unchanged. Set ASC_BYPASS_KEYCHAIN=1 to prefer config.json.")
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(d.IO.Out, "Warning: %s\n", warning)
	}
}

func buildMigrateToConfigRows(credentials []authsvc.MigratedCredential) [][]string {
	rows := make([][]string, 0, len(credentials))
	for _, cred := range credentials {
		exported := "no"
		if cred.ExportedPrivateKey {
			exported = "yes"
		}
		rows = append(rows, []string{
			cred.Name,
			cred.KeyID,
			cred.PrivateKeyPath,
			exported,
		})
	}
	return rows
}

// AuthSwitch command factory
func newAuthSwitchCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("auth switch", flag.ExitOnError)

	name := fs.String("name", "", "Profile name to set as default")

	return &ffcli.Command{
		Name:       "switch",
		ShortUsage: "asc auth switch --name <profile>",
		ShortHelp:  "Switch the default authentication profile.",
		LongHelp: `Switch the default authentication profile.

This updates the default profile used for keychain or config credentials.

Examples:
  asc auth switch --name "Personal"
  asc auth switch --name "Client"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedName := strings.TrimSpace(*name)
			if trimmedName == "" {
				return d.RequiredFlag("--name")
			}

			credentials, err := listCredentialSummaries()
			var listWarning *authsvc.CredentialsWarning
			if err != nil {
				if warning, ok := errors.AsType[*authsvc.CredentialsWarning](err); ok {
					listWarning = warning
					fmt.Fprintf(d.IO.ErrOut, "Warning: %s\n", warning)
				} else {
					return wrapAuthConfigError("auth switch: failed to list credentials", err)
				}
			}
			if len(credentials) == 0 {
				if listWarning != nil {
					return wrapAuthConfigError("auth switch: failed to list credentials", listWarning.Unwrap())
				}
				return shared.WithDiagnostic(
					shared.NewValidationError(fmt.Errorf("auth switch: no credentials stored")),
					shared.DiagnosticStateNotReady,
					"",
				)
			}

			found := false
			for _, cred := range credentials {
				if strings.TrimSpace(cred.Name) == trimmedName {
					found = true
					break
				}
			}
			if !found {
				if listWarning != nil {
					return wrapAuthConfigError("auth switch: failed to list credentials", listWarning.Unwrap())
				}
				return shared.WithDiagnostic(
					shared.NewValidationError(fmt.Errorf("auth switch: profile %q not found", trimmedName)),
					shared.DiagnosticInvalidInput,
					"--name",
				)
			}

			if err := authsvc.SetDefaultCredentials(trimmedName); err != nil {
				return wrapAuthConfigError("auth switch", err)
			}

			fmt.Fprintf(d.IO.Out, "Default profile set to '%s'\n", shared.SanitizeTerminal(trimmedName))
			return nil
		},
	}
}

// AuthLogout command factory
func newAuthLogoutCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("auth logout", flag.ExitOnError)
	all := fs.Bool("all", false, "Remove all stored credentials")
	name := fs.String("name", "", "Remove a named credential")
	confirm := fs.Bool("confirm", false, "Confirm credential removal (required)")
	includeGlobal := fs.Bool("include-global", false, "Also remove matching credentials from ~/.asc/config.json when ASC_CONFIG_PATH points to another file")

	return &ffcli.Command{
		Name:       "logout",
		ShortUsage: "asc auth logout [--name NAME | --all] --confirm",
		ShortHelp:  "Remove stored API credentials.",
		LongHelp: `Remove stored API credentials.

Omitting --name removes all stored credentials. --confirm is required before
any credential is removed.

Logout removes matching credentials from the keychain and the active config
file. When ASC_CONFIG_PATH is set, that file is the only config file changed;
~/.asc/config.json is left alone, and a warning names it if it still holds
matching credentials. Pass --include-global to remove them from
~/.asc/config.json as well. Without ASC_CONFIG_PATH, logout also cleans
~/.asc/config.json. When ASC_BYPASS_KEYCHAIN is set, logout changes config
files only and leaves keychain entries untouched.

Examples:
  asc auth logout --all --confirm
  asc auth logout --name "MyKey" --confirm
  asc auth logout --all --include-global --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			confirmProvided := shared.FlagProvided(fs, "confirm")
			if confirmProvided && !*confirm {
				return d.InvalidUsageError("--confirm must be true when specified")
			}
			trimmedName := strings.TrimSpace(*name)
			if trimmedName == "" && shared.FlagProvided(fs, "name") {
				return d.InvalidUsageError("--name cannot be blank")
			}
			if trimmedName != "" && *all {
				return d.InvalidUsageError("--all and --name are mutually exclusive")
			}
			if trimmedName == "" && !*all && shared.FlagProvided(fs, "all") {
				return d.InvalidUsageError("--all=false needs --name; pass the name of the credential to remove, or use --all to remove every stored credential")
			}
			// --profile would otherwise be ignored and every profile removed.
			if profile := strings.TrimSpace(shared.SelectedProfile()); profile != "" && trimmedName == "" && !*all {
				remedy := "pass that profile's name to --name to remove it, or use --all to remove every stored credential"
				if quoted, ok := shared.ShellQuoteFlagValue(profile); ok {
					remedy = "use --name " + quoted + " to remove that profile, or --all to remove every stored credential"
				}
				return shared.WithDiagnostic(
					d.InvalidUsageError("--profile does not select what auth logout removes; "+remedy),
					shared.DiagnosticConflictingInput,
					"--"+shared.RootProfileFlagName,
				)
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			if authsvc.ShouldBypassKeychain() {
				fmt.Fprintln(d.IO.ErrOut, "Note: ASC_BYPASS_KEYCHAIN is set, so auth logout changes config files only and leaves keychain entries untouched.")
			}

			opts := authsvc.RemoveOptions{IncludeGlobalConfig: *includeGlobal, Context: ctx}
			if trimmedName != "" {
				err := removeStoredCredential(trimmedName, opts)
				if !opts.IncludeGlobalConfig {
					warnRetainedGlobalCredentials(d, trimmedName)
				}
				if err != nil {
					wrapped := fmt.Errorf("auth logout: failed to remove credentials: %w", err)
					if errors.Is(err, config.ErrInvalidPath) {
						return shared.WithDiagnostic(shared.NewValidationError(wrapped), shared.DiagnosticInvalidInput, "")
					}
					if errors.Is(err, keyring.ErrKeyNotFound) || errors.Is(err, config.ErrNotFound) {
						return shared.WithDiagnostic(shared.NewValidationError(wrapped), shared.DiagnosticInvalidInput, "--name")
					}
					return wrapped
				}
				fmt.Fprintf(d.IO.Out, "Successfully removed stored credential '%s'\n", shared.SanitizeTerminal(trimmedName))
				return nil
			}

			err := removeStoredCredentials(opts)
			if !opts.IncludeGlobalConfig {
				warnRetainedGlobalCredentials(d, "")
			}
			if err != nil {
				return wrapAuthConfigError("auth logout: failed to remove credentials", err)
			}

			fmt.Fprintln(d.IO.Out, "Successfully removed stored credentials")
			return nil
		},
	}
}

// AuthStatus command factory
// unreadableKeychainHint is the next step when auth status cannot list the
// system keychain, which agent sandboxes commonly refuse.
const unreadableKeychainHint = "This process cannot read the system keychain, for example inside an agent sandbox. Run `asc auth status` where the keychain is reachable. ASC_BYPASS_KEYCHAIN=1 lists only config-file and environment credentials: profiles stored in the keychain are not shown then, so an empty list does not mean none are stored."

func newAuthStatusCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("auth status", flag.ExitOnError)
	output := shared.BindOutputFlagsWithAllowed(fs, "output", defaultAuthStatusOutputFormat(d), "Output format: table, json", "table", "json")
	verbose := fs.Bool("verbose", false, "Show detailed storage information")
	validate := fs.Bool("validate", false, "Validate stored credentials and the ASC_BEARER_TOKEN via network")

	return &ffcli.Command{
		Name:       "status",
		ShortUsage: "asc auth status",
		ShortHelp:  "Show active profile and authentication status.",
		LongHelp: `Show current authentication status.

Displays information about stored API keys and which one is currently active.
When ASC_BEARER_TOKEN or ASC_BEARER_TOKEN_COMMAND is set, it also shows the
key and expiry of the token every command sends instead (never the token);
ASC_BEARER_TOKEN_COMMAND runs only with --validate.
Add --validate to perform a network validation for each stored credential
and for that token.

Examples:
  asc auth status
  asc auth status --output json
  asc auth status --verbose
  asc auth status --validate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			normalizedOutput, err := shared.ValidateOutputFormatAllowed(*output.Output, *output.Pretty, "table", "json")
			if err != nil {
				return d.UsageErr(err)
			}

			credentialLister := listCredentialSummaries
			if *validate {
				credentialLister = listStoredCredentials
			}
			credentials, err := credentialLister()
			var listWarning *authsvc.CredentialsWarning
			if err != nil {
				warning, ok := errors.AsType[*authsvc.CredentialsWarning](err)
				if corrupt, isCorrupt := errors.AsType[*authsvc.InvalidKeychainEntryError](err); !ok && isCorrupt {
					remedy := "Remove only that profile by passing its name to the --name flag of asc auth logout,"
					if quoted, ok := shared.ShellQuoteFlagValue(corrupt.Name); ok {
						remedy = "Remove it with `asc auth logout --name " + quoted + " --confirm`"
					}
					return shared.WithDiagnostic(
						shared.NewValidationError(
							shared.WithRecoveryHints(fmt.Errorf("auth status: failed to list credentials: %w", err), shared.SanitizeTerminal(fmt.Sprintf(
								"The keychain entry for profile %q is not valid. %s and store the key again with `asc auth login`.",
								corrupt.Name, remedy)), "A keychain profile is invalid. Identify the affected profile, and verify you still have its API key. Remove only that profile with asc auth logout --name PROFILE --confirm, then add its key back with asc auth login."),
						),
						shared.DiagnosticFileInvalidFormat,
						"",
					)
				}
				if !ok && errors.Is(err, authsvc.ErrKeychainReadFailed) {
					return shared.WithRecoveryHints(shared.UnreadableKeychainError(fmt.Errorf("auth status: cannot read the system keychain: %w", err)), unreadableKeychainHint, unreadableKeychainHint)
				}
				if !ok {
					return wrapAuthConfigError("auth status: failed to list credentials", err)
				}
				listWarning = warning
			}

			bypassKeychain := authsvc.ShouldBypassKeychain()
			hasKeychainCreds := false
			for _, cred := range credentials {
				if cred.Source == "keychain" {
					hasKeychainCreds = true
					break
				}
			}
			var (
				isKeychainAvailable bool
				keychainErr         error
			)
			if !bypassKeychain && hasKeychainCreds {
				isKeychainAvailable = true
			} else {
				isKeychainAvailable, keychainErr = keychainAvailable()
			}
			configPath, configErr := config.Path()
			storageBackend := "System Keychain"
			storageLocation := "system keychain"
			var warnings []string
			if listWarning != nil {
				warnings = append(warnings, listWarning.Error())
			}

			if bypassKeychain {
				storageBackend = "Config File"
				storageLocation = "unknown"
				if configErr == nil {
					storageLocation = configPath
				}
				warnings = append(warnings, "Keychain bypassed via ASC_BYPASS_KEYCHAIN (truthy values: 1/true/yes/on).")
			} else if !isKeychainAvailable {
				storageBackend = "Config File"
				storageLocation = "unknown"
				if configErr == nil {
					storageLocation = configPath
				}
				if keychainErr != nil {
					warnings = append(warnings, fmt.Sprintf("System keychain error: %v", keychainErr))
				} else {
					warnings = append(warnings, "System keychain unavailable. Credentials stored in config file.")
				}
			}

			hasConfigCreds := false
			for _, cred := range credentials {
				if cred.Source == "config" {
					hasConfigCreds = true
					break
				}
			}
			if hasConfigCreds && isKeychainAvailable && !bypassKeychain {
				warnings = append(warnings, "Some credentials are stored in config file (less secure).")
			}

			if normalizedOutput == "table" {
				fmt.Fprintf(d.IO.Out, "Credential storage: %s\n", storageBackend)
				fmt.Fprintf(d.IO.Out, "Location: %s\n", storageLocation)
				for _, warning := range warnings {
					fmt.Fprintf(d.IO.Out, "Warning: %s\n", warning)
				}
				if *verbose {
					fmt.Fprintf(d.IO.Out, "Keychain available: %t\n", isKeychainAvailable)
					if keychainErr != nil {
						fmt.Fprintf(d.IO.Out, "Keychain error: %v\n", keychainErr)
					}
					if configErr == nil {
						fmt.Fprintf(d.IO.Out, "Config path: %s\n", configPath)
					}
				}
				fmt.Fprintln(d.IO.Out)
			}

			profile := shared.ResolveProfileName()
			envKeyID := strings.TrimSpace(os.Getenv("ASC_KEY_ID"))
			envIssuerID := strings.TrimSpace(os.Getenv("ASC_ISSUER_ID"))
			envKeyTypeRaw := strings.TrimSpace(os.Getenv("ASC_KEY_TYPE"))
			envKeyType := config.NormalizeCredentialKeyType(envKeyTypeRaw)
			envKeyTypeValid := envKeyTypeRaw == "" || config.IsValidCredentialKeyType(envKeyType)
			hasKeyEnv := strings.TrimSpace(os.Getenv("ASC_PRIVATE_KEY_PATH")) != "" ||
				strings.TrimSpace(os.Getenv(shared.PrivateKeyEnvVar)) != "" ||
				strings.TrimSpace(os.Getenv(shared.PrivateKeyBase64EnvVar)) != ""
			envProvided := envKeyID != "" || envIssuerID != "" || hasKeyEnv || envKeyTypeRaw != ""
			envComplete := shared.HasCompleteEnvironmentCredentials()
			environmentNote := authStatusEnvironmentNote(profile, bypassKeychain && (!envComplete || !authsvc.EnvironmentKeyFirst()), envProvided, envComplete, envKeyTypeValid)
			activeEnvironmentSource := profile == "" && authsvc.EnvironmentKeyFirst() && envComplete && envKeyTypeValid
			bearerToken := func() *authStatusBearerTokenOutput {
				if !*validate {
					return authStatusBearerToken(ctx, false)
				}
				probeCtx, cancel := d.Timeout(ctx)
				defer cancel()
				return authStatusBearerToken(probeCtx, true)
			}()

			validationFailures := 0
			var validationDiagnostic shared.Diagnostic
			hasValidationDiagnostic := false
			validationDiagnosticConsistent := true
			recordValidationFailure := func(err error) {
				validationFailures++
				diagnostic, ok := shared.DiagnosticFromError(err)
				switch {
				case !ok:
					validationDiagnosticConsistent = false
				case !hasValidationDiagnostic:
					validationDiagnostic = diagnostic
					hasValidationDiagnostic = true
				case diagnostic != validationDiagnostic:
					validationDiagnosticConsistent = false
				}
			}
			credentialOutput := make([]authStatusCredentialOutput, 0, len(credentials))
			if len(credentials) == 0 {
				if normalizedOutput == "table" {
					if activeEnvironmentSource || bearerToken != nil {
						fmt.Fprintln(d.IO.Out, "No stored credentials found.")
					} else {
						fmt.Fprintln(d.IO.Out, "No credentials stored. Run 'asc auth login' to get started.")
					}
				}
			} else {
				if normalizedOutput == "table" {
					fmt.Fprintln(d.IO.Out, "Stored credentials:")
					asc.RenderTableTo(
						d.IO.Out,
						[]string{"Name", "Key ID", "Default", "Stored In"},
						buildAuthStatusCredentialRows(credentials),
					)
				}
				for _, cred := range credentials {
					credentialEntry := authStatusCredentialOutput{
						Name:      cred.Name,
						KeyID:     cred.KeyID,
						IsDefault: cred.IsDefault,
						StoredIn:  credentialStorageLabel(cred),
					}
					if *validate {
						err := func() error {
							probeCtx, cancel := d.Timeout(ctx)
							defer cancel()
							return statusValidateCredential(probeCtx, cred)
						}()
						if err != nil {
							if _, ok := errors.AsType[*permissionWarning](err); ok {
								credentialEntry.Validation = "works"
								credentialEntry.ValidationDetail = "insufficient permissions for " + credentialProbeName(cred.KeyType)
								if normalizedOutput == "table" {
									fmt.Fprintf(d.IO.Out, "    %s (Key ID: %s): works (%s)\n", cred.Name, cred.KeyID, credentialEntry.ValidationDetail)
								}
							} else {
								recordValidationFailure(err)
								credentialEntry.Validation = "failed"
								credentialEntry.ValidationError = err.Error()
								if normalizedOutput == "table" {
									fmt.Fprintf(d.IO.Out, "    %s (Key ID: %s): failed (%v)\n", cred.Name, cred.KeyID, err)
								}
							}
						} else {
							credentialEntry.Validation = "works"
							if normalizedOutput == "table" {
								fmt.Fprintf(d.IO.Out, "    %s (Key ID: %s): works\n", cred.Name, cred.KeyID)
							}
						}
					}
					credentialOutput = append(credentialOutput, credentialEntry)
				}
			}

			if normalizedOutput == "table" && environmentNote != "" {
				fmt.Fprintln(d.IO.Out, environmentNote)
			}
			if bearerToken != nil {
				if bearerToken.validationErr != nil {
					recordValidationFailure(bearerToken.validationErr)
				}
				if normalizedOutput == "table" {
					fmt.Fprintln(d.IO.Out, bearerToken.summary())
				}
			}

			if normalizedOutput == "json" {
				payload := authStatusOutput{
					StorageBackend:                 storageBackend,
					StorageLocation:                storageLocation,
					Warnings:                       warnings,
					Credentials:                    credentialOutput,
					Profile:                        profile,
					EnvironmentCredentialsProvided: envProvided,
					EnvironmentCredentialsComplete: envComplete,
					EnvironmentNote:                environmentNote,
					BearerToken:                    bearerToken,
					ValidationFailures:             validationFailures,
				}
				if *verbose {
					payload.KeychainAvailable = boolPointer(isKeychainAvailable)
					if keychainErr != nil {
						payload.KeychainError = keychainErr.Error()
					}
					if configErr == nil {
						payload.ConfigPath = configPath
					}
				}
				if err := d.PrintOutput(payload, "json", *output.Pretty); err != nil {
					return err
				}
			}

			if *validate && validationFailures > 0 {
				validationError := error(fmt.Errorf("auth status: validation failed for %d credential(s)", validationFailures))
				if hasValidationDiagnostic && validationDiagnosticConsistent {
					validationError = shared.WithDiagnostic(validationError, validationDiagnostic.Code, validationDiagnostic.Parameter)
				}
				return shared.NewValidationReportedError(validationError)
			}
			return nil
		},
	}
}

func credentialStorageLabel(cred authsvc.Credential) string {
	if strings.TrimSpace(cred.SourcePath) != "" {
		return fmt.Sprintf("%s: %s", cred.Source, cred.SourcePath)
	}
	if strings.TrimSpace(cred.Source) != "" {
		return cred.Source
	}
	return "unknown"
}

type authStatusCredentialOutput struct {
	Name             string `json:"name"`
	KeyID            string `json:"keyId"`
	IsDefault        bool   `json:"isDefault"`
	StoredIn         string `json:"storedIn"`
	Validation       string `json:"validation,omitempty"`
	ValidationDetail string `json:"validationDetail,omitempty"`
	ValidationError  string `json:"validationError,omitempty"`
}

type authStatusOutput struct {
	StorageBackend                 string                       `json:"storageBackend"`
	StorageLocation                string                       `json:"storageLocation"`
	Warnings                       []string                     `json:"warnings,omitempty"`
	Credentials                    []authStatusCredentialOutput `json:"credentials"`
	Profile                        string                       `json:"profile,omitempty"`
	EnvironmentCredentialsProvided bool                         `json:"environmentCredentialsProvided"`
	EnvironmentCredentialsComplete bool                         `json:"environmentCredentialsComplete"`
	EnvironmentNote                string                       `json:"environmentNote,omitempty"`
	BearerToken                    *authStatusBearerTokenOutput `json:"bearerToken,omitempty"`
	ValidationFailures             int                          `json:"validationFailures,omitempty"`
	KeychainAvailable              *bool                        `json:"keychainAvailable,omitempty"`
	KeychainError                  string                       `json:"keychainError,omitempty"`
	ConfigPath                     string                       `json:"configPath,omitempty"`
}

// authStatusBearerTokenOutput describes the token signed elsewhere that every
// API command sends instead of signing one with a stored or environment key.
// It never carries the token itself.
type authStatusBearerTokenOutput struct {
	Source           string `json:"source"`
	RenewedBy        string `json:"renewedBy,omitempty"`
	KeyID            string `json:"keyId,omitempty"`
	ExpiresAt        string `json:"expiresAt,omitempty"`
	Expired          *bool  `json:"expired,omitempty"`
	Error            string `json:"error,omitempty"`
	Validation       string `json:"validation,omitempty"`
	ValidationDetail string `json:"validationDetail,omitempty"`
	ValidationError  string `json:"validationError,omitempty"`

	validationErr error
}

// authStatusBearerToken reports ASC_BEARER_TOKEN and ASC_BEARER_TOKEN_COMMAND,
// or nil when neither is set. With validate it sends the stored-credential
// probe through the client every command would get, so it fails the way they
// would: an expired token, Apple rejecting it, or an agreement blocking the team.
func authStatusBearerToken(ctx context.Context, validate bool) *authStatusBearerTokenOutput {
	token, command := shared.BearerTokenEnv()
	if token == "" && command == "" {
		return nil
	}
	status := &authStatusBearerTokenOutput{Source: "ASC_BEARER_TOKEN"}
	switch {
	case token == "":
		status.Source = "ASC_BEARER_TOKEN_COMMAND"
	case command != "":
		status.RenewedBy = "ASC_BEARER_TOKEN_COMMAND"
	}
	if token != "" {
		info, err := asc.InspectBearerToken(token)
		if err != nil {
			status.Error = err.Error()
		} else {
			status.setToken(info)
		}
	}
	// Every command refuses the token under these selections, so say so
	// even without --validate.
	if err := shared.BearerTokenSelectionError(); err != nil {
		status.Error = err.Error()
	}
	if !validate {
		return status
	}
	client, _, err := shared.BearerTokenClient(0)
	if err == nil {
		if err = probeCredential(ctx, client, ""); err != nil && !isPermissionOnlyFailure(err) {
			err = withValidationDiagnostic(err, err)
		}
		// The command may have replaced ASC_BEARER_TOKEN; report the token
		// the probe actually sent.
		if info, ok := client.BearerTokenInfo(); ok {
			status.setToken(info)
		}
	}
	switch {
	case err == nil:
		status.Validation = "works"
	case isPermissionOnlyFailure(err):
		status.Validation = "works"
		status.ValidationDetail = "insufficient permissions for " + credentialProbeName("")
	default:
		status.Validation = "failed"
		status.ValidationError = err.Error()
		status.validationErr = err
	}
	return status
}

func (s *authStatusBearerTokenOutput) setToken(info asc.BearerTokenInfo) {
	s.KeyID = info.KeyID
	s.ExpiresAt = info.ExpiresAt.UTC().Format(time.RFC3339)
	s.Expired = boolPointer(!time.Now().Before(info.ExpiresAt))
}

func (s *authStatusBearerTokenOutput) summary() string {
	var details []string
	if s.KeyID != "" {
		// kid comes from an unverified token header.
		details = append(details, "key "+shared.SanitizeTerminal(s.KeyID))
	}
	if s.Expired != nil {
		verb := "expires"
		if *s.Expired {
			verb = "expired"
		}
		details = append(details, verb+" "+s.ExpiresAt)
	}
	if s.RenewedBy != "" {
		details = append(details, "renewed by "+s.RenewedBy)
	}
	if s.Error != "" && !strings.Contains(s.ValidationError, s.Error) {
		details = append(details, shared.SanitizeTerminal(s.Error))
	}
	line := "Bearer token: " + s.Source
	if len(details) > 0 {
		line += " (" + strings.Join(details, ", ") + ")"
	}
	if s.Error == "" {
		line += ", used ahead of stored and environment credentials"
	}
	switch {
	case s.ValidationDetail != "":
		line += ": works (" + s.ValidationDetail + ")"
	case s.ValidationError != "":
		line += ": failed (" + shared.SanitizeTerminal(s.ValidationError) + ")"
	case s.Validation != "":
		line += ": " + s.Validation
	}
	return line
}

// isPermissionOnlyFailure reports a 403 that still proves the credential
// authenticates. An agreement-blocked 403 does not count: it fails every
// request for the team until an Account Holder accepts the agreement.
func isPermissionOnlyFailure(err error) bool {
	return errors.Is(err, asc.ErrForbidden) && !asc.IsRequiredAgreementError(err)
}

func buildAuthStatusCredentialRows(credentials []authsvc.Credential) [][]string {
	rows := make([][]string, 0, len(credentials))
	for _, cred := range credentials {
		defaultLabel := "no"
		if cred.IsDefault {
			defaultLabel = "yes"
		}
		rows = append(rows, []string{
			cred.Name,
			cred.KeyID,
			defaultLabel,
			credentialStorageLabel(cred),
		})
	}
	return rows
}

func defaultAuthStatusOutputFormat(d *shared.Deps) string {
	if d.DefaultOutputFormat() == "json" {
		return "json"
	}
	return "table"
}

func authStatusEnvironmentNote(profile string, bypassKeychain, envProvided, envComplete, envKeyTypeValid bool) string {
	if profile != "" && envProvided {
		return fmt.Sprintf("Profile %q selected; environment credentials will be ignored.", profile)
	}
	if !envProvided {
		return ""
	}
	if !bypassKeychain {
		if envComplete && envKeyTypeValid {
			return "Complete environment credential fields take precedence when no profile is selected; stored credential lookup is skipped."
		}
		return ""
	}
	if !envKeyTypeValid {
		return "Environment credentials are incomplete. ASC_KEY_TYPE must be one of: team, individual, enterprise."
	}
	if !envComplete {
		return "Environment credentials are incomplete. Set ASC_KEY_ID, ASC_ISSUER_ID (unless ASC_KEY_TYPE=individual), and one of ASC_PRIVATE_KEY_PATH/ASC_PRIVATE_KEY/ASC_PRIVATE_KEY_B64."
	}
	return "Environment credentials detected (ASC_KEY_ID present). In bypass mode, stored config credentials are preferred; environment credentials are only used when no stored config credential is selected."
}

func boolPointer(value bool) *bool {
	result := value
	return &result
}

// AuthIssuerIDCommand prints the active App Store Connect issuer ID.
func newAuthIssuerIDCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("auth issuer-id", flag.ExitOnError)

	name := fs.String("name", "", "Profile name (uses default profile if omitted)")
	output := shared.BindOutputFlagsWithAllowed(fs, "output", "text", "Output format: text (raw issuer ID), json", "text", "json")

	return &ffcli.Command{
		Name:       "issuer-id",
		ShortUsage: "asc auth issuer-id [flags]",
		ShortHelp:  "Print the active App Store Connect issuer ID.",
		LongHelp: `Print the active App Store Connect issuer ID.

This reads the issuer ID from the currently resolved authentication credentials
without making a network request. With ASC_BEARER_TOKEN or
ASC_BEARER_TOKEN_COMMAND it is the issuer that the token names.

Examples:
  asc auth issuer-id
  asc auth issuer-id --name "MyKey"
  asc auth issuer-id --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedName := strings.TrimSpace(*name)
			if trimmedName == "" && shared.FlagProvided(fs, "name") {
				return d.InvalidUsageError("--name cannot be blank")
			}
			normalizedOutput, err := shared.ValidateOutputFormatAllowed(*output.Output, *output.Pretty, "text", "json")
			if err != nil {
				return d.UsageErr(err)
			}

			cred, err := issuerIDCredentials(trimmedName)
			if err != nil {
				return fmt.Errorf("auth issuer-id: %w", err)
			}

			if normalizedOutput == "json" {
				return d.PrintOutput(struct {
					IssuerID string `json:"issuerId"`
					Profile  string `json:"profile,omitempty"`
				}{
					IssuerID: cred.IssuerID,
					Profile:  cred.Profile,
				}, "json", *output.Pretty)
			}

			fmt.Fprint(d.IO.Out, cred.IssuerID)
			return nil
		},
	}
}

// issuerIDCredentials resolves the stored or environment credentials, or the
// issuer that a bearer token names when commands use the token instead.
func issuerIDCredentials(name string) (shared.ResolvedAuthCredentials, error) {
	if name == "" && shared.ResolveProfileName() == "" {
		if token, command := shared.BearerTokenEnv(); token != "" || command != "" {
			info, err := asc.InspectBearerToken(token)
			// An issuer does not expire, so an expired token still names it.
			if err != nil || command != "" || shared.BearerTokenSelectionError() != nil {
				client, _, err := shared.BearerTokenClient(0)
				if err != nil {
					return shared.ResolvedAuthCredentials{}, err
				}
				info, _ = client.BearerTokenInfo()
			}
			if asc.HasInterpretedTerminalSequence(info.IssuerID) {
				return shared.ResolvedAuthCredentials{}, errors.New("the issuer of the bearer token contains control characters")
			}
			if info.IssuerID == "" {
				return shared.ResolvedAuthCredentials{}, errors.New("the bearer token that commands use names no issuer; use --name to print the issuer ID of a stored profile")
			}
			return shared.ResolvedAuthCredentials{IssuerID: info.IssuerID}, nil
		}
	}
	return shared.ResolveAuthCredentials(name)
}

// authTokenConfirmRequiredMessage explains the --confirm gate in one line. It
// keeps the "required" wording so the failure stays classified as
// missing_required with usage exit code 2.
const authTokenConfirmRequiredMessage = "--confirm is required because `asc auth token` prints a live bearer token to stdout, " +
	"where it can leak into shell history, logs, or CI output"

// authTokenConfirmInvocation reconstructs the exact command that satisfies the
// --confirm gate, preserving the root --profile and --strict-auth overrides and
// every command flag the caller already supplied so agents can re-run it
// verbatim. ok is false when a supplied value cannot be rendered as a copyable
// shell argument, in which case no suggestion is printed at all.
func authTokenConfirmInvocation(d *shared.Deps, fs *flag.FlagSet) (string, bool) {
	rootFlags, ok := shared.RootFlagsForNextCommand()
	if !ok {
		return "", false
	}
	parts := []string{"asc"}
	parts = append(parts, rootFlags...)
	parts = append(parts, "auth", "token")
	if fs != nil {
		// flag.Visit walks only the flags that were set, in lexical order, so
		// the rendered invocation is deterministic.
		fs.Visit(func(f *flag.Flag) {
			if !ok || f.Name == "confirm" {
				// --confirm is re-added last, including when the caller passed
				// --confirm=false.
				return
			}
			if boolFlag, isBool := f.Value.(interface{ IsBoolFlag() bool }); isBool && boolFlag.IsBoolFlag() {
				if f.Value.String() == "true" {
					parts = append(parts, "--"+f.Name)
				}
				return
			}
			quoted, quotable := shared.ShellQuote(d.TypedFlagValue(f))
			if !quotable {
				ok = false
				return
			}
			parts = append(parts, "--"+f.Name, quoted)
		})
	}
	if !ok {
		return "", false
	}
	parts = append(parts, "--confirm")
	return strings.Join(parts, " "), true
}

// AuthTokenCommand prints a signed JWT for direct API calls.
func newAuthTokenCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("auth token", flag.ExitOnError)

	name := fs.String("name", "", "Profile name (uses default profile if omitted)")
	confirm := fs.Bool("confirm", false, "Confirm printing a live JWT to stdout")
	output := shared.BindOutputFlagsWithAllowed(fs, "output", "text", "Output format: text (raw token), json", "text", "json")

	return &ffcli.Command{
		Name:       "token",
		ShortUsage: "asc auth token --confirm [flags]",
		ShortHelp:  "Print a signed JWT for direct App Store Connect API calls.",
		LongHelp: `Print a signed JWT for direct App Store Connect API calls.

The token is valid for 10 minutes and printed to stdout so it can be used
in shell pipelines.

Requires --confirm because this prints a live bearer token to stdout.

Examples:
  asc auth token --confirm
  asc auth token --name "MyKey" --confirm
  asc auth token --confirm --output json
  curl -H "Authorization: Bearer $(asc auth token --confirm)" https://api.appstoreconnect.apple.com/v1/apps`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedName := strings.TrimSpace(*name)
			if trimmedName == "" && shared.FlagProvided(fs, "name") {
				return d.InvalidUsageError("--name cannot be blank")
			}
			normalizedOutput, err := shared.ValidateOutputFormatAllowed(*output.Output, *output.Pretty, "text", "json")
			if err != nil {
				return d.UsageErr(err)
			}
			if !*confirm {
				// UsageError writes the "Error:" line first, so the exact
				// re-invocation is appended straight after it and still lands
				// ahead of the usage page ffcli renders for flag.ErrHelp.
				usageErr := d.MissingUsageError(authTokenConfirmRequiredMessage)
				if invocation, ok := authTokenConfirmInvocation(d, fs); ok {
					fmt.Fprintf(d.IO.ErrOut, "Re-run: %s\n", invocation)
				}
				return usageErr
			}

			cred, err := shared.ResolveAuthCredentials(trimmedName)
			if err != nil {
				return fmt.Errorf("auth token: %w", err)
			}

			privateKey, err := loadCredentialKey(cred)
			if err != nil {
				return fmt.Errorf("auth token: %w", err)
			}

			generateToken := asc.GenerateJWT
			if config.IsEnterpriseCredentialKeyType(cred.KeyType) {
				generateToken = asc.GenerateEnterpriseJWT
			}
			token, err := generateToken(cred.KeyID, cred.IssuerID, privateKey)
			if err != nil {
				return fmt.Errorf("auth token: failed to generate JWT: %w", err)
			}

			if normalizedOutput == "json" {
				return d.PrintOutput(struct {
					Token   string `json:"token"`
					KeyID   string `json:"keyId"`
					Profile string `json:"profile,omitempty"`
				}{
					Token:   token,
					KeyID:   cred.KeyID,
					Profile: cred.Profile,
				}, "json", *output.Pretty)
			}

			fmt.Fprint(d.IO.Out, token)
			return nil
		},
	}
}

// The login commands named here write to the file that auth init found: login
// stores in the keychain unless it is bypassed, and --local selects ./.asc.
const (
	replaceConfigWarning                         = " --force replaces the whole file, including every profile stored in it."
	existingConfigHint           shared.JSONHint = "Edit that file, or run " + authsvc.LoginCommandExample + " --bypass-keychain to add a key to it." + replaceConfigWarning
	existingLocalConfigHint      shared.JSONHint = "Edit that file, or run " + authsvc.LoginCommandExample + " --bypass-keychain --local to add a key to it." + replaceConfigWarning
	configPathAdvice                             = " ASC_CONFIG_PATH to the absolute path of a config file you can write. To run without a config file, set ASC_KEY_ID, ASC_ISSUER_ID, and ASC_PRIVATE_KEY_PATH instead."
	unwritableConfigPathHint     shared.JSONHint = "Set" + configPathAdvice
	unwritableLocalConfigDirHint shared.JSONHint = "--local always writes to ./.asc in this repo. Drop --local and set" + configPathAdvice
)

func wrapAuthConfigError(prefix string, err error) error {
	return wrapAuthConfigWriteError(prefix, err, false)
}

// wrapAuthConfigWriteError is wrapAuthConfigError for a command whose --local
// flag chose the config path.
func wrapAuthConfigWriteError(prefix string, err error, local bool) error {
	wrapped := fmt.Errorf("%s: %w", prefix, err)
	hint := unwritableConfigPathHint
	if local {
		hint = unwritableLocalConfigDirHint
	}
	if errors.Is(err, config.ErrNoHomeDirectory) {
		return shared.WithDiagnostic(shared.NewValidationError(shared.WithRecoveryHints(wrapped, string(hint), hint)), shared.DiagnosticStateNotReady, "")
	}
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) {
		return shared.WithDiagnostic(shared.NewValidationError(shared.WithRecoveryHints(wrapped, string(hint), hint)), shared.DiagnosticFilePermissionDenied, "")
	}
	if errors.Is(err, config.ErrInvalidPath) {
		return shared.WithDiagnostic(shared.NewValidationError(wrapped), shared.DiagnosticInvalidInput, "")
	}
	return wrapped
}

func wrapAuthMigrationError(err error) error {
	wrapped := fmt.Errorf("auth export-to-config: %w", err)
	if errors.Is(err, config.ErrInvalidPath) {
		return shared.WithDiagnostic(shared.NewValidationError(wrapped), shared.DiagnosticInvalidInput, "")
	}
	if kind, ok := authsvc.MigrationErrorKindOf(err); ok {
		switch kind {
		case authsvc.MigrationKeychainUnavailable, authsvc.MigrationNoCredentials:
			return shared.WithDiagnostic(shared.NewValidationError(wrapped), shared.DiagnosticStateNotReady, "")
		case authsvc.MigrationProfileConflict, authsvc.MigrationExistingPrivateKeyFile:
			return shared.WithDiagnostic(shared.NewValidationError(wrapped), shared.DiagnosticResourceConflict, "")
		}
	}
	if kind, ok := authsvc.PrivateKeyErrorKindOf(err); ok && kind != authsvc.PrivateKeyAccessFailed {
		return shared.WithPrivateKeyDiagnostic(shared.NewValidationError(wrapped), err)
	}
	return wrapped
}

func loadCredentialKey(cred shared.ResolvedAuthCredentials) (*ecdsa.PrivateKey, error) {
	if pemValue := cred.KeyPEM; pemValue != "" {
		privateKey, err := authsvc.LoadPrivateKeyFromPEM([]byte(pemValue))
		if err != nil {
			return nil, shared.WithPrivateKeyRecovery(err, err, cred.KeyType)
		}
		return privateKey, nil
	}
	privateKey, err := authsvc.LoadValidatedPrivateKey(cred.KeyPath)
	if err != nil {
		return nil, shared.WithPrivateKeyRecovery(fmt.Errorf("invalid private key: %w", err), err, cred.KeyType)
	}
	return privateKey, nil
}
