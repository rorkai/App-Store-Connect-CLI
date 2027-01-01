package shared

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"
	"golang.org/x/term"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/diagnosticoutput"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

// ANSI escape codes for bold text
var (
	bold  = "\033[1m"
	reset = "\033[22m"
)

const (
	privateKeyEnvVar       = "ASC_PRIVATE_KEY"
	privateKeyBase64EnvVar = "ASC_PRIVATE_KEY_B64"
	keyTypeEnvVar          = "ASC_KEY_TYPE"
	profileEnvVar          = "ASC_PROFILE"
	strictAuthEnvVar       = "ASC_STRICT_AUTH"
	defaultOutputEnvVar    = "ASC_DEFAULT_OUTPUT"
	bearerTokenEnvVar      = "ASC_BEARER_TOKEN"
	bearerTokenCommandEnv  = "ASC_BEARER_TOKEN_COMMAND"
)

const (
	PrivateKeyEnvVar       = privateKeyEnvVar
	PrivateKeyBase64EnvVar = privateKeyBase64EnvVar
)

var ErrMissingAuth = errors.New("missing authentication")

const (
	insecurePrivateKeyHint   = "Other users can read the private key file. Run chmod 600 on the file from ASC_PRIVATE_KEY_PATH or the profile's private_key_path, then retry."
	missingPrivateKeyHint    = "Put the private key file back at that path, or " + newPrivateKeyPathStep
	unreadablePrivateKeyHint = "Your user cannot read the private key file. Allow it to read the file and open its folder, for example with chmod 600 on a file you own, then retry."
	unusablePrivateKeyHint   = "asc needs the unchanged .p8 key file downloaded from Apple. If you have it, " + newPrivateKeyPathStep
	newPrivateKeyPathStep    = "set its path in ASC_PRIVATE_KEY_PATH, or for a stored profile run `asc auth login` again with the same --name, adding --bypass-keychain --local if the profile is in this folder's .asc/config.json. "

	unknownProfileHint = "Run `asc auth status` to see the stored profiles, then select one with --profile NAME or ASC_PROFILE. To store a new profile, run `" + auth.LoginCommandExample + "`."
)

// RootProfileFlagName is the credential-profile selector bound by
// BindRootFlags. Only the root flag set binds it, but it is accepted before or
// after the command name, so surfaces that enumerate a command's accepted
// flags offer it alongside the command's own flags.
const RootProfileFlagName = "profile"

// FlagTerminatorSentinel preserves a leading `--` for commands that need to
// distinguish escaped positional tokens after flag.FlagSet removes the
// terminator. NUL cannot appear in a real process argument, so it cannot
// collide with operator input.
const FlagTerminatorSentinel = "\x00asc-flag-terminator"

var (
	ascClientFactoryMu sync.RWMutex
	ascClientFactory   = getASCClient
)

type missingAuthError struct {
	msg   string
	cause error
}

func (e missingAuthError) Error() string {
	return e.msg
}

func (e missingAuthError) Unwrap() error {
	return e.cause
}

func (e missingAuthError) Is(target error) bool {
	return target == ErrMissingAuth
}

// unusableCredentialsError reports a credential setup the command cannot use
// the way missing authentication is reported, with the diagnostic that names
// what is wrong with it.
func unusableCredentialsError(err error, code DiagnosticCode) error {
	return WithDiagnostic(missingAuthError{msg: err.Error(), cause: err}, code, "")
}

// IsInvalidConfigFile reports whether err is a config file that does not
// parse or validate, which credential resolution reports with the
// file_invalid_format diagnostic.
func IsInvalidConfigFile(err error) bool {
	return errors.Is(err, config.ErrParse) || errors.Is(err, config.ErrInvalidConfig)
}

// UnreadableKeychainError reports a system keychain this process cannot read
// the way credential resolution does: as an authentication failure with the
// dependency_failed diagnostic. The message is err's text.
func UnreadableKeychainError(err error) error {
	return unusableCredentialsError(err, DiagnosticDependencyFailed)
}

var (
	privateKeyTempMu    sync.Mutex
	privateKeyTempPath  string
	privateKeyTempKey   string
	privateKeyTempPaths []string
	strictAuthWarnMu    sync.Mutex
	strictAuthWarned    = map[string]struct{}{}
	selectedProfile     string
	strictAuth          bool
	retryLog            OptionalBool
	debug               OptionalBool
	apiDebug            OptionalBool

	getCredentialsWithSourceFn = auth.GetCredentialsWithSource
	listCredentialSummariesFn  = auth.ListCredentialSummaries
)

var (
	isTerminal = term.IsTerminal
	noProgress bool
)

// BindRootFlags registers root-level flags that affect shared CLI behavior.
func BindRootFlags(fs *flag.FlagSet) {
	// Keep root debug/retry flags ergonomic while command-level OptionalBool
	// flags continue to require explicit values.
	retryLog.EnableBoolFlag()
	debug.EnableBoolFlag()
	apiDebug.EnableBoolFlag()

	fs.StringVar(&selectedProfile, RootProfileFlagName, "", "Use named authentication profile (accepted before or after the command name)")
	fs.BoolVar(&strictAuth, "strict-auth", false, "Fail when credentials are resolved from multiple sources")
	fs.Var(&retryLog, "retry-log", "Enable retry logging to stderr (overrides ASC_RETRY_LOG/config when set)")
	fs.Var(&debug, "debug", "Enable debug logging to stderr")
	fs.Var(&apiDebug, "api-debug", "Enable HTTP debug logging to stderr (redacts sensitive values)")
	// A fresh root flag set means a fresh invocation: clear any flag-driven
	// read-only state so it never leaks between parses in one process.
	readonly.SetFlagEnabled(false)
	fs.Var(readOnlyFlag{}, readonly.FlagName, "Refuse every mutating request (POST/PATCH/PUT/DELETE) before it is sent; ASC_READ_ONLY=1 has the same effect")
	BindCIFlags(fs)
}

// readOnlyFlag enables read-only mode as soon as the root flag is parsed, so
// every client built afterwards observes it regardless of construction path.
type readOnlyFlag struct{}

func (readOnlyFlag) String() string { return "false" }

func (readOnlyFlag) IsBoolFlag() bool { return true }

func (readOnlyFlag) Set(value string) error {
	enabled, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("invalid boolean value %q for --%s", value, readonly.FlagName)
	}
	if enabled {
		readonly.SetFlagEnabled(true)
	}
	return nil
}

// SelectedProfile returns the current profile override.
func SelectedProfile() string {
	return selectedProfile
}

// RootFlagsForNextCommand returns the explicitly set root flags that a printed
// follow-up command repeats to behave like the current one. Values are rendered
// with ShellQuote; ok is false when any of them cannot be rendered as a copyable
// argument, so callers omit the suggestion entirely rather than print a command
// that would run with a different value.
//
// --report and --report-file are left out because the current command writes
// that file and a report never overwrites one. --debug, --api-debug, and
// --retry-log only add stderr diagnostics.
func RootFlagsForNextCommand() (args []string, ok bool) {
	args = make([]string, 0, 3)
	if profile := strings.TrimSpace(selectedProfile); profile != "" {
		quoted, quotable := ShellQuote(profile)
		if !quotable {
			return nil, false
		}
		args = append(args, "--profile", quoted)
	}
	if strictAuth {
		args = append(args, "--strict-auth")
	}
	return args, true
}

// RootAuthEnvironment returns the explicitly set root authentication flags as
// the environment variables that select the same account in a child asc.
func RootAuthEnvironment() map[string]string {
	env := map[string]string{}
	if profile := strings.TrimSpace(selectedProfile); profile != "" {
		env[profileEnvVar] = profile
	}
	if strictAuth {
		env[strictAuthEnvVar] = "true"
	}
	return env
}

// NextCommandPrefix returns "asc" with the authentication flags a suggested
// command needs to reach the same account. A profile that cannot be rendered
// is left for the user to fill in.
func NextCommandPrefix() string {
	rootFlags, ok := RootFlagsForNextCommand()
	if !ok {
		rootFlags = []string{"--profile", "PROFILE"}
	}
	return strings.Join(append([]string{"asc"}, rootFlags...), " ")
}

// ProgressEnabled reports whether it's safe/appropriate to emit progress messages.
// Progress must be stderr-only and must not appear when d's stderr is
// non-interactive.
func (d *Deps) ProgressEnabled() bool {
	return !d.IO.quietDiagnostics && progressEnabledFor(d.IO.StderrTTY)
}

func progressEnabledFor(stderrTTY bool) bool {
	if noProgress {
		return false
	}
	return stderrTTY
}

// SetNoProgress sets progress suppression (tests only).
func SetNoProgress(value bool) {
	noProgress = value
}

// SetSelectedProfile sets the current profile override (tests only).
func SetSelectedProfile(value string) {
	selectedProfile = value
}

// ResetDefaultOutputFormat clears the cached ASC_DEFAULT_OUTPUT value so that
// the next DefaultOutputFormat call re-reads it. Tests only.
func ResetDefaultOutputFormat() {
	defaultOutputEnvOnce = sync.Once{}
	defaultOutputEnvValue = ""
}

func boldFor(stderrTTY bool, s string) string {
	if !supportsANSIFor(stderrTTY) {
		return s
	}
	return bold + s + reset
}

// OrNA trims a string and returns "n/a" when empty.
func OrNA(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "n/a"
	}
	return trimmed
}

// renderSectionTo writes the section to w; the table title is bold when
// stderrTTY allows ANSI codes.
func renderSectionTo(w io.Writer, stderrTTY bool, title string, headers []string, rows [][]string, markdown bool) {
	if markdown {
		fmt.Fprintf(w, "### %s\n\n", title)
		asc.RenderMarkdownTo(w, headers, rows)
		fmt.Fprintln(w)
		return
	}

	fmt.Fprintf(w, "%s\n", boldFor(stderrTTY, strings.ToUpper(title)))
	asc.RenderTableTo(w, headers, rows)
	fmt.Fprintln(w)
}

func supportsANSIFor(stderrTTY bool) bool {
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	if strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return false
	}
	return stderrTTY
}

// DefaultUsageFunc returns a usage string with bold section headers
func DefaultUsageFunc(c *ffcli.Command) string {
	return defaultUsage(isTerminal(int(os.Stderr.Fd())), c)
}

// defaultUsage renders c's help, with bold headings when stderrTTY allows
// ANSI codes.
func defaultUsage(stderrTTY bool, c *ffcli.Command) string {
	var b strings.Builder

	shortHelp := strings.TrimSpace(c.ShortHelp)
	longHelp := strings.TrimSpace(c.LongHelp)
	if shortHelp == "" && longHelp != "" {
		shortHelp = longHelp
		longHelp = ""
	}

	// DESCRIPTION
	if shortHelp != "" {
		b.WriteString(boldFor(stderrTTY, "DESCRIPTION"))
		b.WriteString("\n")
		b.WriteString("  ")
		b.WriteString(shortHelp)
		b.WriteString("\n\n")
	}

	// USAGE / ShortUsage
	usage := strings.TrimSpace(c.ShortUsage)
	if usage == "" {
		usage = strings.TrimSpace(c.Name)
	}
	if usage != "" {
		b.WriteString(boldFor(stderrTTY, "USAGE"))
		b.WriteString("\n")
		b.WriteString("  ")
		b.WriteString(usage)
		b.WriteString("\n\n")
	}

	// LongHelp (additional description)
	if longHelp != "" {
		if shortHelp != "" && strings.HasPrefix(longHelp, shortHelp) {
			longHelp = strings.TrimSpace(strings.TrimPrefix(longHelp, shortHelp))
		}
		if longHelp != "" {
			b.WriteString(longHelp)
			b.WriteString("\n\n")
		}
	}

	// SUBCOMMANDS
	if len(c.Subcommands) > 0 {
		b.WriteString(boldFor(stderrTTY, "SUBCOMMANDS"))
		b.WriteString("\n")
		tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
		for _, sub := range c.Subcommands {
			fmt.Fprintf(tw, "  %s\t%s\n", sub.Name, sub.ShortHelp)
		}
		tw.Flush()
		b.WriteString("\n")
	}

	// FLAGS
	if c.FlagSet != nil {
		visibleFlags := VisibleHelpFlags(c.FlagSet)
		if len(visibleFlags) > 0 {
			b.WriteString(boldFor(stderrTTY, "FLAGS"))
			b.WriteString("\n")
			tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
			for _, f := range visibleFlags {
				def := f.DefValue
				usage := f.Usage
				if f.Name == "output" {
					usage = strings.Replace(usage, "json (default),", "json,", 1)
				}
				if def != "" {
					fmt.Fprintf(tw, "  --%-12s %s (default: %s)\n", f.Name, usage, def)
					continue
				}
				fmt.Fprintf(tw, "  --%-12s %s\n", f.Name, usage)
			}
			tw.Flush()
			b.WriteString("\n")
		}
	}

	return b.String()
}

type envCredentials struct {
	keyID    string
	issuerID string
	keyPath  string
	keyPEM   string
	keyType  string
	complete bool
}

// OutputFlags stores pointers to output-related flag values.
type OutputFlags struct {
	Output *string
	Pretty *bool
}

type validatedOutputValue struct {
	name          string
	value         *string
	pretty        *bool
	allowed       []string
	defaultKind   string
	staticDefault *string
	explicit      bool
	constraints   *CommandConstraints
	requirements  *CommandRuntimeRequirements
}

func (v *validatedOutputValue) String() string {
	if v == nil || v.value == nil {
		return ""
	}
	return *v.value
}

func (v *validatedOutputValue) Set(value string) error {
	if v == nil || v.value == nil {
		return fmt.Errorf("output flag is not initialized")
	}
	*v.value = value
	v.explicit = true
	return nil
}

func (v *validatedOutputValue) Validate() error {
	if v == nil || v.value == nil {
		return nil
	}

	pretty := false
	if v.pretty != nil {
		pretty = *v.pretty
	}
	// The table default only means stdout is a terminal; --pretty asks for JSON.
	if pretty && !v.explicit && *v.value == "table" && slices.Contains(v.allowed, "json") && defaultOutputFromEnv(io.Discard) == "" {
		*v.value = "json"
	}

	_, err := validateOutputFormatAllowed(v.name, *v.value, pretty, v.allowed...)
	return err
}

// MetadataOutputFlags stores pointers to metadata output-related flag values.
type MetadataOutputFlags struct {
	OutputFormat *string
	Pretty       *bool
}

// ResolvedAuthCredentials contains the concrete auth inputs selected for a command.
type ResolvedAuthCredentials struct {
	KeyID    string
	IssuerID string
	KeyPath  string
	KeyPEM   string
	KeyType  string
	Profile  string
}

type resolvedCredentials struct {
	keyID    string
	issuerID string
	keyPath  string
	keyPEM   string
	keyType  string
	profile  string
}

type credentialSource struct {
	keyID       string
	issuerID    string
	keyMaterial string
}

func resolveEnvCredentials() (envCredentials, error) {
	return resolveEnvCredentialsWithPrivateKey(true)
}

func resolveEnvCredentialsWithPrivateKey(includePrivateKey bool) (envCredentials, error) {
	keyID := strings.TrimSpace(os.Getenv("ASC_KEY_ID"))
	issuerID := strings.TrimSpace(os.Getenv("ASC_ISSUER_ID"))
	keyType := config.NormalizeCredentialKeyType(os.Getenv(keyTypeEnvVar))
	hasKeyMaterial := strings.TrimSpace(os.Getenv("ASC_PRIVATE_KEY_PATH")) != "" ||
		strings.TrimSpace(os.Getenv(privateKeyEnvVar)) != "" ||
		strings.TrimSpace(os.Getenv(privateKeyBase64EnvVar)) != ""

	if keyID == "" && issuerID == "" && !hasKeyMaterial && strings.TrimSpace(os.Getenv(keyTypeEnvVar)) == "" {
		return envCredentials{}, nil
	}
	if !config.IsValidCredentialKeyType(keyType) {
		return envCredentials{}, fmt.Errorf("%s must be one of: team, individual, enterprise", keyTypeEnvVar)
	}

	var keyPath, keyPEM string
	if includePrivateKey {
		var err error
		keyPath, keyPEM, err = resolveEnvKeyMaterial()
		if err != nil {
			return envCredentials{}, err
		}
	}

	creds := envCredentials{
		keyID:    keyID,
		issuerID: issuerID,
		keyPath:  keyPath,
		keyPEM:   keyPEM,
		keyType:  normalizedResolvedKeyType(keyType),
	}
	creds.complete = keyID != "" &&
		(keyPath != "" || keyPEM != "") &&
		(issuerID != "" || config.IsIndividualCredentialKeyType(keyType))
	return creds, nil
}

func resolveCredentials() (resolvedCredentials, error) {
	return resolveCredentialsForProfile("")
}

func resolveCredentialsForProfile(profileOverride string) (resolvedCredentials, error) {
	var actualKeyID, actualIssuerID, actualKeyPath, actualKeyPEM, actualKeyType string
	actualProfile := ""
	profile := strings.TrimSpace(profileOverride)
	if profile == "" {
		profile = resolveProfileName()
	}
	sources := credentialSource{}

	// Fast path: complete environment credentials skip the keychain lookup
	// entirely. Enumerating stored credentials costs several
	// Security-framework round trips per command on macOS and can trigger
	// keychain prompts in env-credentialed CI runs. Explicit profile
	// selection (--profile/ASC_PROFILE) still resolves stored credentials,
	// and ASC_BYPASS_KEYCHAIN keeps preferring config-file credentials over
	// every key but the one a workflow step brings itself.
	// Environment resolution errors of other keys are surfaced below, only when
	// stored credentials leave gaps, matching the previous behavior.
	if profile == "" && auth.EnvironmentKeyFirst() {
		if err := checkWorkflowStepKey(); err != nil {
			return resolvedCredentials{}, err
		}
		if resolved, envErr := resolveEnvCredentials(); envErr == nil && resolved.complete {
			issuerID := resolved.issuerID
			if config.IsIndividualCredentialKeyType(resolved.keyType) {
				issuerID = ""
			}
			return resolvedCredentials{
				keyID:    resolved.keyID,
				issuerID: issuerID,
				keyPath:  resolved.keyPath,
				keyPEM:   resolved.keyPEM,
				keyType:  normalizedResolvedKeyType(resolved.keyType),
			}, nil
		}
	}

	// Priority 1: Stored credentials (keychain/config)
	cfg, storedSource, err := getCredentialsWithSourceFn(profile)
	noDefaultProfile := errors.Is(err, auth.ErrDefaultCredentialsNotFound)
	if err != nil {
		// An explicit keychain denial also fails fast instead of silently
		// falling back to env/config credentials.
		if profile != "" || !allowsEnvFallbackForStoredError(err) {
			return resolvedCredentials{}, storedCredentialsError(profile, err)
		}
	} else if cfg != nil {
		actualKeyID = cfg.KeyID
		actualIssuerID = cfg.IssuerID
		actualKeyPath = cfg.PrivateKeyPath
		actualKeyPEM = strings.TrimSpace(cfg.PrivateKeyPEM)
		actualKeyType = normalizedResolvedKeyType(cfg.KeyType)
		actualProfile = strings.TrimSpace(cfg.DefaultKeyName)
		sources.keyID = storedSource
		sources.issuerID = storedSource
		if actualKeyPath != "" || actualKeyPEM != "" {
			sources.keyMaterial = storedSource
		}
		if profile == "" {
			if err := checkIgnoredEnvCredentialIDs(actualKeyID, actualIssuerID, storedSource); err != nil {
				return resolvedCredentials{}, err
			}
		}
	}

	// Priority 2: Environment variables (fallback for CI/CD or when keychain unavailable)
	if actualKeyID == "" ||
		(actualIssuerID == "" && !config.IsIndividualCredentialKeyType(actualKeyType)) ||
		(actualKeyPath == "" && actualKeyPEM == "") {
		needsPrivateKey := actualKeyPath == "" && actualKeyPEM == ""
		envCreds, err := resolveEnvCredentialsWithPrivateKey(needsPrivateKey)
		if err != nil {
			return resolvedCredentials{}, unusableCredentialsError(fmt.Errorf("invalid private key environment: %w", err), DiagnosticInvalidInput)
		}
		if actualKeyID == "" && envCreds.keyID != "" {
			actualKeyID = envCreds.keyID
			sources.keyID = "env"
		}
		if actualIssuerID == "" && envCreds.issuerID != "" {
			actualIssuerID = envCreds.issuerID
			sources.issuerID = "env"
		}
		if actualKeyType == "" && envCreds.keyType != "" {
			actualKeyType = envCreds.keyType
		}
		if needsPrivateKey && (envCreds.keyPath != "" || envCreds.keyPEM != "") {
			actualKeyPath, actualKeyPEM = envCreds.keyPath, envCreds.keyPEM
			sources.keyMaterial = "env"
		}
	}

	if actualKeyID == "" ||
		(actualIssuerID == "" && !config.IsIndividualCredentialKeyType(actualKeyType)) ||
		(actualKeyPath == "" && actualKeyPEM == "") {
		if err := incompleteEnvCredentialsError(actualKeyID, actualIssuerID, actualKeyPath+actualKeyPEM, actualKeyType); err != nil {
			return resolvedCredentials{}, err
		}
		if noDefaultProfile {
			if names, listErr := storedProfileNames(); len(names) > 0 || listErr != nil {
				return resolvedCredentials{}, noDefaultProfileError("no default profile is selected", names, listErr)
			}
		}
		return resolvedCredentials{}, missingAuthenticationError()
	}
	if config.IsIndividualCredentialKeyType(actualKeyType) {
		actualIssuerID = ""
		sources.issuerID = ""
	}
	if err := checkMixedCredentialSourcesForKeyType(sources, actualKeyType); err != nil {
		return resolvedCredentials{}, err
	}

	return resolvedCredentials{
		keyID:    actualKeyID,
		issuerID: actualIssuerID,
		keyPath:  actualKeyPath,
		keyPEM:   actualKeyPEM,
		keyType:  normalizedResolvedKeyType(actualKeyType),
		profile:  actualProfile,
	}, nil
}

// checkWorkflowStepKey returns an error when a workflow step brings its own key
// and asc cannot read it. Stored credentials must not take its place, because
// they can belong to another account.
func checkWorkflowStepKey() error {
	if !auth.WorkflowStepHasOwnKey() {
		return nil
	}
	if _, err := resolveEnvCredentials(); err != nil {
		return unusableCredentialsError(fmt.Errorf("the API key of this workflow step cannot be used: %w", err), DiagnosticInvalidInput)
	}
	return nil
}

// incompleteEnvCredentialsError names the credential environment variables
// still missing when some are set, or returns nil when none are.
func incompleteEnvCredentialsError(keyID, issuerID, keyMaterial, keyType string) error {
	envSet := false
	for _, name := range []string{"ASC_KEY_ID", "ASC_ISSUER_ID", "ASC_PRIVATE_KEY_PATH", privateKeyEnvVar, privateKeyBase64EnvVar} {
		envSet = envSet || strings.TrimSpace(os.Getenv(name)) != ""
	}
	if !envSet {
		return nil
	}
	var missing []string
	if keyID == "" {
		missing = append(missing, "ASC_KEY_ID")
	}
	if issuerID == "" && !config.IsIndividualCredentialKeyType(keyType) {
		missing = append(missing, "ASC_ISSUER_ID (or ASC_KEY_TYPE=individual for an individual key)")
	}
	if keyMaterial == "" {
		missing = append(missing, "one of ASC_PRIVATE_KEY_PATH, "+privateKeyEnvVar+", "+privateKeyBase64EnvVar)
	}
	return unusableCredentialsError(fmt.Errorf("missing authentication: environment credentials are incomplete: set %s, or run 'asc auth login'", strings.Join(missing, " and ")), DiagnosticRequiredInputMissing)
}

func normalizedResolvedKeyType(keyType string) string {
	normalized := config.NormalizeCredentialKeyType(keyType)
	if normalized == config.CredentialKeyTypeTeam {
		return ""
	}
	return normalized
}

type credentialMetadataSummary struct {
	name     string
	keyID    string
	issuerID string
	keyType  string
}

// ErrBearerTokenWithoutKeyID reports a usable bearer token that does not name
// the API key that signed it.
var ErrBearerTokenWithoutKeyID = errors.New("the bearer token does not name its API key")

func resolveCredentialsMetadataForProfile(profileOverride string) (ResolvedAuthCredentials, error) {
	if client, ok, err := bearerTokenClient(0); ok {
		if err != nil {
			return ResolvedAuthCredentials{}, err
		}
		info, _ := client.BearerTokenInfo()
		if info.KeyID == "" {
			return ResolvedAuthCredentials{}, ErrBearerTokenWithoutKeyID
		}
		return ResolvedAuthCredentials{KeyID: info.KeyID}, nil
	}

	profile := strings.TrimSpace(profileOverride)
	if profile == "" {
		profile = resolveProfileName()
	}
	if profile == "" && auth.EnvironmentKeyFirst() {
		if err := checkWorkflowStepKey(); err != nil {
			return ResolvedAuthCredentials{}, err
		}
		if envMetadata, ok := resolveCompleteEnvCredentialMetadata(); ok {
			return envMetadata, nil
		}
	}
	var storedErr error
	if auth.ShouldBypassKeychain() {
		// Only the config file is read, so metadata of a keychain key with the
		// same name must not win.
		var cfg *config.Config
		cfg, _, storedErr = auth.GetCredentialsWithSource(profile)
		if storedErr == nil && cfg != nil && strings.TrimSpace(cfg.KeyID) != "" {
			return ResolvedAuthCredentials{
				KeyID:    strings.TrimSpace(cfg.KeyID),
				IssuerID: strings.TrimSpace(cfg.IssuerID),
				KeyType:  normalizedResolvedKeyType(cfg.KeyType),
				Profile:  strings.TrimSpace(cfg.DefaultKeyName),
			}, nil
		}
	}
	if profile == "" && (storedErr == nil || allowsEnvFallbackForStoredError(storedErr)) {
		if envMetadata, ok := resolveCompleteEnvCredentialMetadata(); ok {
			return envMetadata, nil
		}
	}

	resolved, err := resolveStoredCredentialMetadata(profile)
	if err == nil {
		return resolved, nil
	}
	if storedFallback, fallbackErr := resolveStoredCredentialsMetadataFallback(profile); fallbackErr == nil {
		return storedFallback, nil
	}
	if profile != "" || !allowsEnvFallbackForStoredError(err) {
		return ResolvedAuthCredentials{}, err
	}

	envKeyID := strings.TrimSpace(os.Getenv("ASC_KEY_ID"))
	if envKeyID != "" {
		return ResolvedAuthCredentials{
			KeyID:    envKeyID,
			IssuerID: strings.TrimSpace(os.Getenv("ASC_ISSUER_ID")),
		}, nil
	}

	if errors.Is(err, auth.ErrDefaultCredentialsNotFound) {
		if names, listErr := storedProfileNames(); len(names) > 0 || listErr != nil {
			return ResolvedAuthCredentials{}, noDefaultProfileError("no default profile is selected", names, listErr)
		}
	}
	return ResolvedAuthCredentials{}, missingAuthenticationError()
}

// missingAuthenticationError says what to do when no usable credentials
// resolve: create the config file, complete the profiles it holds, or, when
// the keychain is bypassed, add a key to it.
func missingAuthenticationError() error {
	path, cfg, err := auth.CredentialConfig()
	if errors.Is(err, config.ErrNotFound) && path != "" {
		return missingAuthError{msg: fmt.Sprintf("missing authentication. Run 'asc auth login' or create %s (see 'asc auth init')", path)}
	}
	if err != nil {
		return missingAuthError{msg: "missing authentication. Run 'asc auth login' or 'asc auth init'"}
	}
	var incomplete []string
	hasKeyFields := false
	topLevel := config.Credential{KeyID: cfg.KeyID, IssuerID: cfg.IssuerID, PrivateKeyPath: cfg.PrivateKeyPath, KeyType: cfg.KeyType}
	for i, key := range append([]config.Credential{topLevel}, cfg.Keys...) {
		name := strings.TrimSpace(key.Name)
		if name == "" && strings.TrimSpace(key.KeyID) == "" && strings.TrimSpace(key.IssuerID) == "" && key.PrivateKeyPath == "" && strings.TrimSpace(key.KeyType) == "" {
			continue
		}
		hasKeyFields = true
		var missing []string
		if i > 0 && name == "" {
			missing = append(missing, "name")
		}
		if strings.TrimSpace(key.KeyID) == "" {
			missing = append(missing, "key_id")
		}
		if strings.TrimSpace(key.IssuerID) == "" && !config.IsIndividualCredentialKeyType(key.KeyType) {
			missing = append(missing, "issuer_id")
		}
		if key.PrivateKeyPath == "" {
			missing = append(missing, "private_key_path")
		}
		if len(missing) == 0 {
			continue
		}
		label := fmt.Sprintf("profile %q", name)
		if i == 0 {
			label = "the top-level key"
		} else if name == "" {
			label = "a key"
		}
		incomplete = append(incomplete, fmt.Sprintf("%s in the config file is missing %s", label, strings.Join(missing, " and ")))
	}
	if len(incomplete) > 0 {
		return missingAuthError{msg: SanitizeTerminal(fmt.Sprintf("missing authentication: %s. Add the missing fields to %s, or run 'asc auth login'", strings.Join(incomplete, "; "), path))}
	}
	if hasKeyFields {
		return missingAuthError{msg: "missing authentication. Run 'asc auth login' or 'asc auth init'"}
	}
	if !auth.ShouldBypassKeychain() {
		return missingAuthError{msg: fmt.Sprintf("missing authentication: %s has no API key. Run 'asc auth login'", path)}
	}
	return missingAuthError{msg: fmt.Sprintf("missing authentication: %s has no API key. Run 'asc auth login', or add a key to that file", path)}
}

func resolveCompleteEnvCredentialMetadata() (ResolvedAuthCredentials, bool) {
	resolved, err := resolveEnvCredentials()
	if err != nil || !resolved.complete {
		return ResolvedAuthCredentials{}, false
	}
	if config.IsIndividualCredentialKeyType(resolved.keyType) {
		resolved.issuerID = ""
	}
	return ResolvedAuthCredentials{
		KeyID:    resolved.keyID,
		IssuerID: resolved.issuerID,
		KeyType:  resolved.keyType,
	}, true
}

// HasCompleteEnvironmentCredentials reports whether environment credentials
// qualify for the no-profile, no-bypass resolution fast path. It validates
// base64 encoding without materializing private key files.
func HasCompleteEnvironmentCredentials() bool {
	_, complete := resolveCompleteEnvCredentialMetadata()
	return complete
}

func resolveStoredCredentialsMetadataFallback(profile string) (ResolvedAuthCredentials, error) {
	credentials, err := listCredentialSummariesFn()
	if err != nil {
		var warning *auth.CredentialsWarning
		if !errors.As(err, &warning) {
			return ResolvedAuthCredentials{}, err
		}
	}

	cred, found, selectErr := selectStoredCredentialMetadataFallback(profile, credentials)
	if selectErr != nil {
		return ResolvedAuthCredentials{}, selectErr
	}
	if !found {
		return ResolvedAuthCredentials{}, config.ErrNotFound
	}

	keyID := strings.TrimSpace(cred.KeyID)
	issuerID := strings.TrimSpace(cred.IssuerID)
	if keyID == "" {
		return ResolvedAuthCredentials{}, config.ErrNotFound
	}

	return ResolvedAuthCredentials{
		KeyID:    keyID,
		IssuerID: issuerID,
		KeyType:  normalizedResolvedKeyType(cred.KeyType),
		Profile:  strings.TrimSpace(cred.Name),
	}, nil
}

func selectStoredCredentialMetadataFallback(profile string, credentials []auth.Credential) (auth.Credential, bool, error) {
	profile = strings.TrimSpace(profile)
	if profile != "" {
		for _, cred := range credentials {
			if strings.TrimSpace(cred.Name) == profile {
				return cred, true, nil
			}
		}
		return auth.Credential{}, false, fmt.Errorf("credentials not found for profile %q", profile)
	}

	for _, cred := range credentials {
		if cred.IsDefault {
			return cred, true, nil
		}
	}
	if len(credentials) > 0 {
		return auth.Credential{}, false, auth.ErrDefaultCredentialsNotFound
	}
	return auth.Credential{}, false, nil
}

func resolveStoredCredentialMetadata(profile string) (ResolvedAuthCredentials, error) {
	cfg, _, err := loadConfigForCredentialMetadata()
	if err != nil {
		return ResolvedAuthCredentials{}, err
	}

	summary, err := selectCredentialMetadataSummary(cfg, profile)
	if err != nil {
		return ResolvedAuthCredentials{}, err
	}
	// Login records a keychain key in the global config, and that key comes
	// before a repo-local config key of the same name.
	if path, pathErr := config.DefaultWritePath(); pathErr == nil && !auth.ShouldBypassKeychain() {
		if globalCfg, loadErr := config.LoadAt(path); loadErr == nil {
			recorded := &config.Config{KeychainMetadata: globalCfg.KeychainMetadata}
			if keychainKey, ok := findCredentialMetadataSummary(recorded, summary.name); ok {
				summary = keychainKey
			}
		}
	}
	return ResolvedAuthCredentials{
		KeyID:    summary.keyID,
		IssuerID: summary.issuerID,
		KeyType:  normalizedResolvedKeyType(summary.keyType),
		Profile:  summary.name,
	}, nil
}

func loadConfigForCredentialMetadata() (*config.Config, string, error) {
	path, err := config.Path()
	if err != nil {
		return nil, "", err
	}
	cfg, err := config.LoadAt(path)
	if err != nil {
		return nil, "", err
	}
	if hasConfigCredentialMetadata(cfg) || strings.TrimSpace(os.Getenv("ASC_CONFIG_PATH")) != "" {
		return cfg, path, nil
	}
	if hasConfigCredentialSelection(cfg) {
		return cfg, path, nil
	}

	globalPath, err := config.GlobalPath()
	if err != nil || globalPath == path {
		return cfg, path, nil
	}
	globalCfg, err := config.LoadAt(globalPath)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return cfg, path, nil
		}
		return nil, "", err
	}
	if hasConfigCredentialMetadata(globalCfg) {
		return globalCfg, globalPath, nil
	}
	return cfg, path, nil
}

func hasConfigCredentialMetadata(cfg *config.Config) bool {
	return len(configCredentialMetadataSummaries(cfg)) > 0
}

func hasConfigCredentialSelection(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	if strings.TrimSpace(cfg.DefaultKeyName) != "" {
		return true
	}
	if strings.TrimSpace(cfg.KeyID) != "" ||
		strings.TrimSpace(cfg.IssuerID) != "" ||
		strings.TrimSpace(cfg.KeyType) != "" {
		return true
	}
	if strings.TrimSpace(cfg.PrivateKeyPath) != "" || strings.TrimSpace(cfg.PrivateKeyPEM) != "" {
		return true
	}
	return len(cfg.Keys) > 0 || len(cfg.KeychainMetadata) > 0
}

func configCredentialMetadataSummaries(cfg *config.Config) []credentialMetadataSummary {
	if cfg == nil {
		return nil
	}

	summaries := make([]credentialMetadataSummary, 0, len(cfg.Keys)+len(cfg.KeychainMetadata)+1)
	seen := make(map[string]struct{}, len(cfg.Keys)+len(cfg.KeychainMetadata)+1)

	for _, entry := range cfg.KeychainMetadata {
		name := strings.TrimSpace(entry.Name)
		keyID := strings.TrimSpace(entry.KeyID)
		if name == "" || keyID == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		summaries = append(summaries, credentialMetadataSummary{
			name:     name,
			keyID:    keyID,
			issuerID: strings.TrimSpace(entry.IssuerID),
			keyType:  normalizedResolvedKeyType(entry.KeyType),
		})
	}

	for _, cred := range cfg.Keys {
		name := strings.TrimSpace(cred.Name)
		keyID := strings.TrimSpace(cred.KeyID)
		if name == "" || keyID == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		summaries = append(summaries, credentialMetadataSummary{
			name:     name,
			keyID:    keyID,
			issuerID: strings.TrimSpace(cred.IssuerID),
			keyType:  normalizedResolvedKeyType(cred.KeyType),
		})
	}

	legacyKeyID := strings.TrimSpace(cfg.KeyID)
	if legacyKeyID != "" {
		name := strings.TrimSpace(cfg.DefaultKeyName)
		if name == "" {
			name = "default"
		}
		if _, ok := seen[name]; !ok {
			summaries = append(summaries, credentialMetadataSummary{
				name:     name,
				keyID:    legacyKeyID,
				issuerID: strings.TrimSpace(cfg.IssuerID),
				keyType:  normalizedResolvedKeyType(cfg.KeyType),
			})
		}
	}

	return summaries
}

func findCredentialMetadataSummary(cfg *config.Config, name string) (credentialMetadataSummary, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return credentialMetadataSummary{}, false
	}
	for _, summary := range configCredentialMetadataSummaries(cfg) {
		if summary.name == name {
			return summary, true
		}
	}
	return credentialMetadataSummary{}, false
}

func selectCredentialMetadataSummary(cfg *config.Config, profile string) (credentialMetadataSummary, error) {
	if cfg == nil {
		return credentialMetadataSummary{}, config.ErrNotFound
	}

	profile = strings.TrimSpace(profile)
	if profile != "" {
		summary, ok := findCredentialMetadataSummary(cfg, profile)
		if !ok {
			return credentialMetadataSummary{}, fmt.Errorf("credentials not found for profile %q", profile)
		}
		return summary, nil
	}

	defaultName := strings.TrimSpace(cfg.DefaultKeyName)
	if defaultName != "" {
		summary, ok := findCredentialMetadataSummary(cfg, defaultName)
		if !ok {
			return credentialMetadataSummary{}, auth.ErrDefaultCredentialsNotFound
		}
		return summary, nil
	}

	summaries := configCredentialMetadataSummaries(cfg)
	if len(summaries) == 1 {
		return summaries[0], nil
	}
	if len(summaries) > 0 {
		return credentialMetadataSummary{}, auth.ErrDefaultCredentialsNotFound
	}
	return credentialMetadataSummary{}, config.ErrNotFound
}

// storedCredentialsError reports expected local credential failures as
// missing authentication, naming what the user can fix.
func storedCredentialsError(profile string, err error) error {
	switch {
	case errors.Is(err, auth.ErrKeychainUnreachable):
		return unusableCredentialsError(fmt.Errorf("this process cannot reach the system keychain, and the config file has no credentials for this profile: %w", err), DiagnosticDependencyFailed)
	case errors.Is(err, auth.ErrKeychainAccessDenied):
		if auth.ConfigHoldsUsableCredentials(profile) {
			err = fmt.Errorf("keychain access denied; set ASC_BYPASS_KEYCHAIN=1 to bypass: %w", err)
		}
		return unusableCredentialsError(err, DiagnosticDependencyFailed)
	case IsInvalidConfigFile(err):
		return unusableCredentialsError(err, DiagnosticFileInvalidFormat)
	case errors.Is(err, auth.ErrKeychainInteractionNotAllowed):
		return unusableCredentialsError(err, DiagnosticDependencyFailed)
	case errors.Is(err, auth.ErrIncompleteCredentials):
		return unusableCredentialsError(err, DiagnosticRequiredInputMissing)
	case errors.Is(err, os.ErrPermission):
		const hint = "This process cannot read the config file. Let it read that file, or set ASC_CONFIG_PATH to the absolute path of one it can read. To run without a config file, select no profile, leave ASC_BYPASS_KEYCHAIN unset, and set ASC_KEY_ID, ASC_ISSUER_ID, and ASC_PRIVATE_KEY_PATH."
		return WithRecoveryHints(unusableCredentialsError(err, DiagnosticFilePermissionDenied), hint, hint)
	case errors.Is(err, auth.ErrKeychainReadFailed):
		return unusableCredentialsError(fmt.Errorf("keychain read failed; set ASC_BYPASS_KEYCHAIN=1 to bypass: %w", err), DiagnosticDependencyFailed)
	case profile != "" && (errors.Is(err, config.ErrNotFound) || errors.Is(err, auth.ErrProfileNotFound)):
		names, _ := storedProfileNames()
		var rendered error = missingAuthError{msg: profileNotFoundMessage(profile, names), cause: err}
		if len(names) > 0 {
			rendered = WithRecoveryHints(rendered, unknownProfileHint, unknownProfileHint)
		}
		return WithDiagnostic(rendered, DiagnosticInvalidInput, "--"+RootProfileFlagName)
	case errors.Is(err, auth.ErrProfileNotFound):
		names, _ := storedProfileNames()
		return noDefaultProfileError(err.Error(), names, nil)
	}
	return err
}

// noDefaultProfileError reports stored credentials that no default selects,
// naming the saved profiles, why they could not be listed, and how to pick one.
func noDefaultProfileError(reason string, names []string, listErr error) error {
	message := "missing authentication: " + reason
	if len(names) > 0 {
		message += "; available profiles: " + strings.Join(names, ", ")
	}
	if listErr != nil {
		message += "; listing saved profiles failed: " + listErr.Error()
	}
	const hint = "Pass --profile NAME, or run `asc auth switch --name NAME` to set the default profile."
	err := WithRecoveryHints(missingAuthError{msg: SanitizeTerminal(message), cause: listErr}, hint, hint)
	return WithDiagnostic(err, DiagnosticRequiredInputMissing, "--"+RootProfileFlagName)
}

func storedProfileNames() ([]string, error) {
	credentials, err := listCredentialSummariesFn()
	names := make([]string, 0, len(credentials))
	for _, cred := range credentials {
		if name := strings.TrimSpace(cred.Name); name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, err
}

func profileNotFoundMessage(profile string, names []string) string {
	message := fmt.Sprintf("credentials not found for profile %q", profile)
	if len(names) > 0 {
		return SanitizeTerminal(message + "; available profiles: " + strings.Join(names, ", "))
	}
	if path, err := config.Path(); err == nil {
		return SanitizeTerminal(message + "; no profiles are configured (config file: " + path + ")")
	}
	return message + "; no profiles are configured"
}

func allowsEnvFallbackForStoredError(err error) bool {
	if errors.Is(err, config.ErrNotFound) || errors.Is(err, auth.ErrDefaultCredentialsNotFound) {
		return true
	}
	// Without a home directory there is no global config, so a complete
	// environment key is the only choice.
	return errors.Is(err, config.ErrNoHomeDirectory) && HasCompleteEnvironmentCredentials()
}

// bearerTokenClient returns a client for ASC_BEARER_TOKEN, a token signed by
// a service that keeps the private key, renewed through
// ASC_BEARER_TOKEN_COMMAND when that is set. Either variable takes precedence
// over every stored or environment key; ok is false when both are unset.
func bearerTokenClient(timeout time.Duration) (client *asc.Client, ok bool, err error) {
	token, command := BearerTokenEnv()
	if token == "" && command == "" {
		return nil, false, nil
	}
	if err := BearerTokenSelectionError(); err != nil {
		return nil, true, unusableCredentialsError(err, DiagnosticConflictingInput)
	}
	ApplyRootLoggingOverrides()
	var renew asc.BearerTokenRenewer
	if command != "" {
		renew = func(ctx context.Context) (string, error) { return readBearerTokenFromCommand(ctx, command) }
	}
	// Client creation has no command context, so Ctrl-C or SIGTERM must stop a
	// stalled first token fetch here.
	ctx, stopInterrupt := NotifyTerminationContext(context.Background())
	defer stopInterrupt()
	client, err = asc.NewClientFromBearerToken(ctx, token, renew, timeout)
	if errors.Is(err, context.Canceled) {
		return nil, true, err
	}
	if errors.Is(err, asc.ErrBearerTokenRenewal) {
		// readBearerTokenFromCommand already names the variable.
		return nil, true, missingAuthError{msg: err.Error(), cause: err}
	}
	if err != nil {
		return nil, true, missingAuthError{msg: fmt.Sprintf("%s: %v", bearerTokenEnvVar, err), cause: err}
	}
	return client, true, nil
}

// BearerTokenEnv returns ASC_BEARER_TOKEN and ASC_BEARER_TOKEN_COMMAND, trimmed.
// When either is set, every App Store Connect API client uses it instead of
// stored or environment keys.
func BearerTokenEnv() (token, command string) {
	return strings.TrimSpace(os.Getenv(bearerTokenEnvVar)), strings.TrimSpace(os.Getenv(bearerTokenCommandEnv))
}

// BearerTokenSelectionError reports a credential selection that a token from
// ASC_BEARER_TOKEN or ASC_BEARER_TOKEN_COMMAND cannot honor, so every command
// refuses the token. It returns nil when neither variable is set.
func BearerTokenSelectionError() error {
	token, command := BearerTokenEnv()
	if token == "" && command == "" {
		return nil
	}
	source := bearerTokenEnvVar
	if command != "" {
		source = bearerTokenCommandEnv
	}
	// The token already names its key and team, so a selection that would
	// pick other credentials or another API host cannot be honored.
	if profile := resolveProfileName(); profile != "" {
		return fmt.Errorf("%s cannot be combined with profile %q from --profile or %s; unset one of them", source, profile, profileEnvVar)
	}
	if config.IsEnterpriseCredentialKeyType(config.NormalizeCredentialKeyType(os.Getenv(keyTypeEnvVar))) {
		return fmt.Errorf("%s does not support %s=enterprise; unset %s or use the enterprise private key", source, keyTypeEnvVar, keyTypeEnvVar)
	}
	return nil
}

// BearerTokenClient returns the client every command would get from
// ASC_BEARER_TOKEN or ASC_BEARER_TOKEN_COMMAND; ok is false when both are unset.
func BearerTokenClient(timeout time.Duration) (client *asc.Client, ok bool, err error) {
	return bearerTokenClient(timeout)
}

// BearerTokenOfflineError is the reason every command refuses the selected
// bearer token, as far as it is known without running the token command.
func BearerTokenOfflineError() error {
	if err := BearerTokenSelectionError(); err != nil {
		return err
	}
	token, command := BearerTokenEnv()
	if token == "" {
		return nil
	}
	if command != "" {
		// The command replaces an expired token, but not a malformed one.
		if _, err := asc.InspectBearerToken(token); err != nil {
			return fmt.Errorf("%s: %w", bearerTokenEnvVar, err)
		}
		return nil
	}
	_, _, err := bearerTokenClient(0)
	return err
}

func getASCClient() (*asc.Client, error) {
	if client, ok, err := bearerTokenClient(0); ok {
		return client, err
	}
	resolved, err := resolveCredentials()
	if err != nil {
		return nil, err
	}
	return newASCClientFromResolvedCredentials(resolved, 0)
}

func getASCClientWithTimeout(timeout time.Duration) (*asc.Client, error) {
	if client, ok, err := bearerTokenClient(timeout); ok {
		return client, err
	}
	resolved, err := resolveCredentials()
	if err != nil {
		return nil, err
	}
	return newASCClientFromResolvedCredentials(resolved, timeout)
}

func newASCClientFromResolvedCredentials(resolved resolvedCredentials, timeout time.Duration) (*asc.Client, error) {
	ApplyRootLoggingOverrides()
	var (
		client *asc.Client
		err    error
	)
	switch {
	case resolved.keyPEM != "" && timeout > 0:
		client, err = asc.NewClientFromPEMWithTimeout(resolved.keyID, resolved.issuerID, resolved.keyPEM, timeout)
	case resolved.keyPEM != "":
		client, err = asc.NewClientFromPEM(resolved.keyID, resolved.issuerID, resolved.keyPEM)
	case timeout > 0:
		client, err = asc.NewClientWithTimeout(resolved.keyID, resolved.issuerID, resolved.keyPath, timeout)
	default:
		client, err = asc.NewClient(resolved.keyID, resolved.issuerID, resolved.keyPath)
	}
	if _, ok := auth.PrivateKeyErrorKindOf(err); ok {
		// An unusable private key leaves the command without working
		// credentials, so report it like missing authentication.
		return nil, WithPrivateKeyRecovery(missingAuthError{msg: err.Error(), cause: err}, err, resolved.keyType)
	}
	if err == nil && config.IsEnterpriseCredentialKeyType(resolved.keyType) {
		client.UseEnterpriseProgramAPI()
	}
	return client, err
}

// LostPrivateKeyHint says where Apple creates a key of keyType to replace one
// whose file is lost.
func LostPrivateKeyHint(keyType string) JSONHint {
	const lost = "Apple offers the download only once; if the file is lost, create a new key "
	switch config.NormalizeCredentialKeyType(keyType) {
	case config.CredentialKeyTypeEnterprise:
		return lost + "at https://developer.apple.com under Users and Access > Integrations."
	case config.CredentialKeyTypeIndividual:
		return lost + "in your App Store Connect user profile under Individual API Key."
	}
	return lost + "at " + auth.APIKeysURL + "."
}

// WithPrivateKeyRecovery is WithPrivateKeyDiagnostic for the key of a stored
// profile or the environment, and says how to give asc a key file it can use.
func WithPrivateKeyRecovery(rendered, cause error, keyType string) error {
	var hint JSONHint
	kind, _ := auth.PrivateKeyErrorKindOf(cause)
	switch kind {
	case auth.PrivateKeyNotFound:
		hint = missingPrivateKeyHint + LostPrivateKeyHint(keyType)
	case auth.PrivateKeyPermissionDenied:
		hint = unreadablePrivateKeyHint
	case auth.PrivateKeyPermissionsInsecure:
		hint = insecurePrivateKeyHint
	case auth.PrivateKeyInvalidFormat, auth.PrivateKeyUnsupportedAlgorithm:
		hint = unusablePrivateKeyHint + LostPrivateKeyHint(keyType)
	}
	if hint != "" {
		rendered = WithRecoveryHints(rendered, string(hint), hint)
	}
	return WithPrivateKeyDiagnostic(rendered, cause)
}

// WithPrivateKeyDiagnostic attaches the --private-key diagnostic that matches
// cause's private key failure reason. Other errors are returned unchanged.
func WithPrivateKeyDiagnostic(rendered, cause error) error {
	kind, ok := auth.PrivateKeyErrorKindOf(cause)
	if !ok {
		return rendered
	}

	code := DiagnosticRequestFailed
	switch kind {
	case auth.PrivateKeyNotFound:
		code = DiagnosticFileNotFound
	case auth.PrivateKeyPermissionDenied:
		code = DiagnosticFilePermissionDenied
	case auth.PrivateKeyPermissionsInsecure:
		code = DiagnosticFilePermissionsInsecure
	case auth.PrivateKeyInvalidFormat:
		code = DiagnosticFileInvalidFormat
	case auth.PrivateKeyUnsupportedAlgorithm:
		code = DiagnosticKeyAlgorithmUnsupported
	case auth.PrivateKeyAccessFailed:
		code = DiagnosticRequestFailed
	}
	return WithDiagnostic(rendered, code, "--private-key")
}

// ApplyRootLoggingOverrides applies root-level logging flag overrides
// (--retry-log, --debug, --api-debug) into the shared ASC runtime.
func ApplyRootLoggingOverrides() {
	if retryLog.IsSet() {
		value := retryLog.Value()
		asc.SetRetryLogOverride(&value)
	} else {
		asc.SetRetryLogOverride(nil)
	}
	if debug.IsSet() {
		value := debug.Value()
		asc.SetDebugOverride(&value)
	} else {
		asc.SetDebugOverride(nil)
	}
	if apiDebug.IsSet() {
		value := apiDebug.Value()
		asc.SetDebugHTTPOverride(&value)
	} else {
		asc.SetDebugHTTPOverride(nil)
	}
}

func checkMixedCredentialSourcesForKeyType(sources credentialSource, keyType string) error {
	keyIDSource := strings.TrimSpace(sources.keyID)
	issuerSource := strings.TrimSpace(sources.issuerID)
	keyMaterialSource := strings.TrimSpace(sources.keyMaterial)
	if keyIDSource == "" || keyMaterialSource == "" {
		return nil
	}
	if config.IsIndividualCredentialKeyType(keyType) {
		if keyIDSource == keyMaterialSource {
			return nil
		}

		message := fmt.Sprintf(
			"Warning: credentials loaded from multiple sources:\n  Key ID: %s\n  Private Key: %s\n",
			keyIDSource,
			keyMaterialSource,
		)
		if strictAuthEnabled() {
			return unusableCredentialsError(fmt.Errorf("mixed authentication sources detected:\n  Key ID: %s\n  Private Key: %s", keyIDSource, keyMaterialSource), DiagnosticConflictingInput)
		}
		fmt.Fprint(diagnosticoutput.Writer(os.Stderr), message)
		return nil
	}

	if issuerSource == "" || keyIDSource == issuerSource && issuerSource == keyMaterialSource {
		return nil
	}

	message := fmt.Sprintf(
		"Warning: credentials loaded from multiple sources:\n  Key ID: %s\n  Issuer ID: %s\n  Private Key: %s\n",
		keyIDSource,
		issuerSource,
		keyMaterialSource,
	)
	if strictAuthEnabled() {
		return unusableCredentialsError(fmt.Errorf("mixed authentication sources detected:\n  Key ID: %s\n  Issuer ID: %s\n  Private Key: %s", keyIDSource, issuerSource, keyMaterialSource), DiagnosticConflictingInput)
	}
	fmt.Fprint(diagnosticoutput.Writer(os.Stderr), message)
	return nil
}

func checkIgnoredEnvCredentialIDs(storedKeyID, storedIssuerID, storedSource string) error {
	envCreds, err := resolveEnvCredentials()
	if err == nil && envCreds.complete {
		return nil
	}
	reason := "the environment credentials are incomplete"
	if err != nil {
		reason = fmt.Sprintf("the environment credentials are invalid (%v)", err)
	}
	var ignored []string
	if envKeyID := strings.TrimSpace(os.Getenv("ASC_KEY_ID")); envKeyID != "" && storedKeyID != "" && envKeyID != strings.TrimSpace(storedKeyID) {
		ignored = append(ignored, "ASC_KEY_ID")
	}
	if envIssuerID := strings.TrimSpace(os.Getenv("ASC_ISSUER_ID")); envIssuerID != "" && storedIssuerID != "" && envIssuerID != strings.TrimSpace(storedIssuerID) {
		ignored = append(ignored, "ASC_ISSUER_ID")
	}
	if len(ignored) == 0 {
		return nil
	}
	names := strings.Join(ignored, " and ")
	if strictAuthEnabled() {
		return unusableCredentialsError(fmt.Errorf("mixed authentication sources detected: %s ignored because %s; using %s credentials", names, reason, storedSource), DiagnosticConflictingInput)
	}
	fmt.Fprintf(diagnosticoutput.Writer(os.Stderr), "Warning: %s ignored because %s; using %s credentials\n", names, reason, storedSource)
	return nil
}

func resolveEnvKeyMaterial() (path, keyPEM string, err error) {
	if path := strings.TrimSpace(os.Getenv("ASC_PRIVATE_KEY_PATH")); path != "" {
		return path, "", nil
	}
	if value := strings.TrimSpace(os.Getenv(privateKeyBase64EnvVar)); value != "" {
		decoded, err := decodeBase64Secret(value)
		if err != nil {
			return "", "", fmt.Errorf("%s: %w", privateKeyBase64EnvVar, err)
		}
		return "", string(decoded), nil
	}
	return "", normalizePrivateKeyValue(os.Getenv(privateKeyEnvVar)), nil
}

func tempPrivateKeyCacheKey(kind, value string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + value))
	return kind + ":" + hex.EncodeToString(sum[:])
}

func cachedTempPrivateKeyPath(cacheKey string) string {
	privateKeyTempMu.Lock()
	defer privateKeyTempMu.Unlock()
	if privateKeyTempPath == "" || privateKeyTempKey != cacheKey {
		return ""
	}
	return privateKeyTempPath
}

func decodeBase64Secret(value string) ([]byte, error) {
	compact := strings.Join(strings.Fields(value), "")
	if compact == "" {
		return nil, fmt.Errorf("empty value")
	}
	decoded, err := base64.StdEncoding.DecodeString(compact)
	if err != nil {
		return nil, err
	}
	if len(decoded) == 0 {
		return nil, fmt.Errorf("decoded to empty value")
	}
	return decoded, nil
}

func normalizePrivateKeyValue(value string) string {
	return auth.NormalizePrivateKeyPEM(value)
}

func writeTempPrivateKey(data []byte, cacheKey string) (string, error) {
	file, err := os.CreateTemp("", "asc-key-*.p8")
	if err != nil {
		return "", err
	}
	if err := finalizeTempPrivateKey(file, data); err != nil {
		return "", err
	}
	registerTempPrivateKey(file.Name(), cacheKey)
	return file.Name(), nil
}

// finalizeTempPrivateKey restricts permissions, writes the key material, and
// closes the temp file. On any failure it removes the file so partial private
// key material never lingers on disk.
func finalizeTempPrivateKey(file *os.File, data []byte) error {
	fail := func(err error) error {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return err
	}
	if err := file.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := file.Write(data); err != nil {
		return fail(err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return err
	}
	return nil
}

func registerTempPrivateKey(path, cacheKey string) {
	privateKeyTempMu.Lock()
	defer privateKeyTempMu.Unlock()
	privateKeyTempPath = path
	privateKeyTempKey = cacheKey
	privateKeyTempPaths = append(privateKeyTempPaths, path)
}

// CleanupTempPrivateKeys removes any temporary private key files created during this run.
func CleanupTempPrivateKeys() {
	privateKeyTempMu.Lock()
	paths := privateKeyTempPaths
	privateKeyTempPaths = nil
	privateKeyTempPath = ""
	privateKeyTempKey = ""
	privateKeyTempMu.Unlock()

	for _, path := range paths {
		_ = os.Remove(path)
	}
}

func resolveProfileName() string {
	if strings.TrimSpace(selectedProfile) != "" {
		return strings.TrimSpace(selectedProfile)
	}
	if value := strings.TrimSpace(os.Getenv(profileEnvVar)); value != "" {
		return value
	}
	return ""
}

func strictAuthEnabled() bool {
	if strictAuth {
		return true
	}
	value := strings.TrimSpace(os.Getenv(strictAuthEnvVar))
	if value == "" {
		return false
	}
	switch strings.ToLower(value) {
	case "1", "t", "true", "yes", "y", "on":
		return true
	case "0", "f", "false", "no", "n", "off":
		return false
	default:
		warnInvalidStrictAuthValueOnce(value)
		return false
	}
}

// StrictAuthEnabled reports whether mixed credential sources must fail.
func StrictAuthEnabled() bool {
	return strictAuthEnabled()
}

func warnInvalidStrictAuthValueOnce(value string) {
	if value == "" {
		return
	}

	strictAuthWarnMu.Lock()
	if _, ok := strictAuthWarned[value]; ok {
		strictAuthWarnMu.Unlock()
		return
	}
	strictAuthWarned[value] = struct{}{}
	strictAuthWarnMu.Unlock()

	fmt.Fprintf(
		diagnosticoutput.Writer(os.Stderr),
		"Warning: invalid %s value %q (expected true/false, 1/0, yes/no, y/n, or on/off); strict auth disabled\n",
		strictAuthEnvVar,
		value,
	)
}

func resetInvalidStrictAuthWarnings() {
	strictAuthWarnMu.Lock()
	defer strictAuthWarnMu.Unlock()
	strictAuthWarned = map[string]struct{}{}
}

func printOutputTo(out, errOut io.Writer, data any, format string, pretty bool) error {
	format, err := validateOutputFormat(format, pretty)
	if err != nil {
		return err
	}
	switch format {
	case "json":
		err = printJSONWithHiddenPasswordNote(out, errOut, data, pretty)
	case "markdown":
		err = asc.PrintMarkdownTo(out, data)
	case "table":
		err = asc.PrintTableTo(out, data)
	default:
		return outputFormatEnumError("output", format, nil)
	}
	return err
}

func printOutputWithRenderersTo(out, errOut io.Writer, data any, format string, pretty bool, tableRenderer, markdownRenderer func() error) error {
	format, err := validateOutputFormat(format, pretty)
	if err != nil {
		return err
	}
	switch format {
	case "json":
		err = printJSONWithHiddenPasswordNote(out, errOut, data, pretty)
	case "table":
		if tableRenderer == nil {
			return fmt.Errorf("table renderer is %w", inputerror.ErrRequired)
		}
		err = tableRenderer()
	case "markdown":
		if markdownRenderer == nil {
			return fmt.Errorf("markdown renderer is %w", inputerror.ErrRequired)
		}
		err = markdownRenderer()
	default:
		return outputFormatEnumError("output", format, nil)
	}
	return err
}

func printOutputRowsTo(out, errOut io.Writer, data any, format string, pretty bool, headers []string, rows [][]string) error {
	return printOutputWithRenderersTo(
		out,
		errOut,
		data,
		format,
		pretty,
		func() error { return asc.WriteTableTo(out, headers, rows) },
		func() error { return asc.WriteMarkdownTo(out, headers, rows) },
	)
}

// usualLimitMax is the largest --limit most App Store Connect lists accept.
const usualLimitMax = 200

// warnMorePages emits a stderr notice when rendered output is a single page of
// a larger collection. PaginateAll clears links.next on aggregated results, so
// a non-empty next link at print time means the output is one unpaginated page.
// A page that holds exactly the typedLimit rows the caller asked for needs no
// notice, except at the usual maximum, which mostly means "all".
func warnMorePages(w io.Writer, data any, typedLimit int) {
	page, ok := data.(asc.PaginatedResponse)
	if !ok {
		return
	}
	// Guard typed nil (non-nil interface containing nil pointer) before
	// calling interface methods that dereference the receiver.
	pageValue := reflect.ValueOf(page)
	if pageValue.Kind() == reflect.Pointer && pageValue.IsNil() {
		return
	}
	links := page.GetLinks()
	if links == nil || links.Next == "" {
		return
	}

	count, countOK := asc.PageDataLen(page)
	if countOK && typedLimit > 0 && count == typedLimit && typedLimit < usualLimitMax {
		return
	}
	if countOK {
		if withMeta, hasMeta := page.(interface{ GetMeta() json.RawMessage }); hasMeta {
			if total, totalOK := asc.ParsePagingTotalOK(withMeta.GetMeta()); totalOK {
				fmt.Fprintf(w, "Warning: showing %d of %d results; more pages exist (use --paginate or --next where supported)\n", count, total)
				return
			}
		}
		fmt.Fprintf(w, "Warning: showing %d results; more pages exist (use --paginate or --next where supported)\n", count)
		return
	}
	fmt.Fprintln(w, "Warning: more pages exist (use --paginate or --next where supported)")
}

func printJSONOutput(w io.Writer, data any, pretty bool) error {
	if pretty {
		return asc.PrintPrettyJSONTo(w, data)
	}
	return asc.PrintJSONTo(w, data)
}

// NormalizeOutputFormat lowercases format and canonicalizes aliases.
func NormalizeOutputFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "md":
		return "markdown"
	default:
		return strings.ToLower(strings.TrimSpace(format))
	}
}

// RejectOutputFormatAsPath reports a usage error, with its "Error:" line on d's
// stderr, when a command whose --output flag takes a path is given an output
// format name there. formatFlag is the command's flag that chooses json, table
// or markdown, or "" when it has none.
func (d *Deps) RejectOutputFormatAsPath(path, formatFlag string) error {
	return rejectOutputFormatAsPathTo(d.IO.ErrOut, path, formatFlag)
}

type outputFormatAsPathError struct {
	error
	formatFlag string
	format     string
}

func (e outputFormatAsPathError) Unwrap() error { return e.error }

// OutputFormatAsPathHint returns recovery guidance without including the supplied path.
func OutputFormatAsPathHint(err error) string {
	failure, ok := errors.AsType[outputFormatAsPathError](err)
	if !ok {
		return ""
	}
	hint := "Use --output with a file path."
	switch failure.formatFlag {
	case "--format", "--output-format":
		hint += fmt.Sprintf(" Pass %s %s to choose the output format.", failure.formatFlag, failure.format)
	}
	return hint
}

func rejectOutputFormatAsPathTo(stderr io.Writer, path, formatFlag string) error {
	value := strings.TrimSpace(path)
	format := NormalizeOutputFormat(value)
	if format != "json" && format != "table" && format != "markdown" {
		return nil
	}
	if formatFlag == "" {
		fmt.Fprintf(stderr, "Error: --output takes a path in this command, not an output format, and no flag here chooses json, table or markdown output; use --output ./%s to write to a path named %s\n", value, value)
	} else {
		fmt.Fprintf(stderr, "Error: --output takes a path in this command, not an output format; use %s %s to choose the format, or --output ./%s to write to a path named %s\n", formatFlag, format, value, value)
	}
	return outputFormatAsPathError{error: InvalidValueUsageError("--output"), formatFlag: formatFlag, format: format}
}

// outputFormatEnumError reports an unsupported output format the way every
// other enumerated flag reports one: the flag, its valid set, and the value
// that was rejected. The message is self-sufficient, so callers do not need to
// follow it with the command's full help page.
func outputFormatEnumError(flagName, value string, allowed []string) error {
	name := strings.TrimSpace(flagName)
	if name == "" {
		name = "output"
	}
	formats := canonicalOutputFormats(allowed)
	return &InvalidFlagValueError{
		Flag:    "--" + name,
		Allowed: formats,
		Message: fmt.Sprintf("--%s must be one of: %s (got %q)", name, strings.Join(formats, ", "), value),
	}
}

// outputValidationUsageError reports a bound output flag rejected before the
// command runs. An unsupported format is invalid input on its flag.
func outputValidationUsageError(err error) error {
	return withDiagnosticOf(NewReportedUsageError(UsageErrorInvalidValue, err.Error()), err)
}

// canonicalOutputFormats resolves aliases and drops duplicates so the advertised
// set lists each accepted format exactly once, in the order the command declared.
func canonicalOutputFormats(allowed []string) []string {
	canonical := make([]string, 0, len(allowed))
	seen := make(map[string]struct{}, len(allowed))
	for _, item := range allowed {
		normalized := NormalizeOutputFormat(item)
		if normalized == "" {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		canonical = append(canonical, normalized)
	}
	if len(canonical) == 0 {
		return []string{"json", "table", "markdown"}
	}
	return canonical
}

func validateOutputFormat(format string, pretty bool) (string, error) {
	return validateOutputFormatAllowed("output", format, pretty, "json", "table", "markdown")
}

func validateOutputFormatAllowed(flagName, format string, pretty bool, allowed ...string) (string, error) {
	if len(allowed) == 0 {
		allowed = []string{"json", "table", "markdown"}
	}
	normalized := NormalizeOutputFormat(format)
	if normalized == "" {
		normalized = "json"
	}
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, item := range allowed {
		if canonical := NormalizeOutputFormat(item); canonical != "" {
			allowedSet[canonical] = struct{}{}
		}
	}
	if _, ok := allowedSet[normalized]; !ok {
		return "", outputFormatEnumError(flagName, format, allowed)
	}
	if pretty && normalized != "json" {
		return "", fmt.Errorf("--pretty is only valid with JSON output")
	}
	return normalized, nil
}

func normalizeDate(value, flagName string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", &MissingFlagError{Flag: flagName}
	}
	parsed, err := time.Parse("2006-01-02", trimmed)
	if err != nil {
		return "", fmt.Errorf("%s must be in YYYY-MM-DD format", flagName)
	}
	return parsed.Format("2006-01-02"), nil
}

func isAppAvailabilityMissing(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, asc.ErrNotFound) {
		return true
	}
	if apiErr, ok := errors.AsType[*asc.APIError](err); ok {
		title := strings.ToLower(strings.TrimSpace(apiErr.Title))
		detail := strings.ToLower(strings.TrimSpace(apiErr.Detail))
		if strings.Contains(title, "resource does not exist") && strings.Contains(detail, "appavailabilities") {
			return true
		}
		if strings.Contains(detail, "appavailabilities") && strings.Contains(detail, "does not exist") {
			return true
		}
	}
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	if strings.Contains(message, "appavailabilities") {
		if strings.Contains(message, "resource does not exist") ||
			strings.Contains(message, "does not exist") ||
			strings.Contains(message, "no resource") ||
			strings.Contains(message, "not found") {
			return true
		}
		if strings.Contains(message, "resource") {
			return true
		}
	}
	return false
}

var (
	defaultOutputEnvOnce  sync.Once
	defaultOutputEnvValue string
)

func defaultOutputFormatFor(stdoutTTY bool, errOut io.Writer) string {
	if format := defaultOutputFromEnv(errOut); format != "" {
		return format
	}
	if IsCIEnvironment() || !stdoutTTY {
		return "json"
	}
	return "table"
}

// defaultOutputFromEnv reads ASC_DEFAULT_OUTPUT once, so an invalid value is
// reported once per process, to the first caller's errOut, however many
// commands bind --output.
func defaultOutputFromEnv(errOut io.Writer) string {
	defaultOutputEnvOnce.Do(func() {
		defaultOutputEnvValue = resolveDefaultOutputEnv(errOut)
	})
	return defaultOutputEnvValue
}

func resolveDefaultOutputEnv(errOut io.Writer) string {
	env := strings.TrimSpace(os.Getenv(defaultOutputEnvVar))
	if env == "" {
		return ""
	}
	normalized := strings.ToLower(env)
	switch normalized {
	case "json", "table", "markdown", "md":
		return normalized
	default:
		fmt.Fprintf(errOut, "Warning: invalid %s value %q (expected json, table, markdown, or md); using json\n", defaultOutputEnvVar, env)
		return "json"
	}
}

// IsCIEnvironment reports whether a known CI system runs this process.
func IsCIEnvironment() bool {
	for _, key := range []string{
		"CI",
		"GITHUB_ACTIONS",
		"GITLAB_CI",
		"CIRCLECI",
		"BUILDKITE",
		"BITRISE_IO",
		"TF_BUILD",
		"TRAVIS",
		"APPVEYOR",
	} {
		switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
		case "1", "true", "yes", "y", "on":
			return true
		}
	}
	return strings.TrimSpace(os.Getenv("TEAMCITY_VERSION")) != "" ||
		strings.TrimSpace(os.Getenv("JENKINS_URL")) != ""
}

// BindOutputFlagsWith registers a custom output-format flag and --pretty.
func BindOutputFlagsWith(fs *flag.FlagSet, flagName, defaultValue, usage string) OutputFlags {
	return BindOutputFlagsWithAllowed(fs, flagName, defaultValue, usage, "json", "table", "markdown")
}

// BindOutputFlagsWithAllowed registers a custom output-format flag and --pretty
// with an explicit allowed format set.
func BindOutputFlagsWithAllowed(fs *flag.FlagSet, flagName, defaultValue, usage string, allowed ...string) OutputFlags {
	name := strings.TrimSpace(flagName)
	if name == "" {
		name = "output"
	}

	if len(allowed) == 0 {
		allowed = []string{"json", "table", "markdown"}
	}

	outputValue := defaultValue
	prettyValue := false
	fs.Var(&validatedOutputValue{
		name:    name,
		value:   &outputValue,
		pretty:  &prettyValue,
		allowed: slices.Clone(allowed),
	}, name, usage)
	// Callers carry `--json` over from other CLIs; on a format selector that
	// offers json it is a hidden second spelling of `--output json`.
	if name == "output" && slices.Contains(allowed, "json") && fs.Lookup("json") == nil {
		BindFlagValueAlias(fs, "json", name, "json")
	}

	return OutputFlags{
		Output: &outputValue,
		Pretty: bindPrettyJSONFlagWithValue(fs, &prettyValue),
	}
}

// BindPrettyJSONFlag registers a --pretty flag for JSON rendering.
func BindPrettyJSONFlag(fs *flag.FlagSet) *bool {
	value := false
	return bindPrettyJSONFlagWithValue(fs, &value)
}

func bindPrettyJSONFlagWithValue(fs *flag.FlagSet, value *bool) *bool {
	fs.BoolVar(value, "pretty", false, "Pretty-print JSON output")
	return value
}

// BindMetadataOutputFlags registers --output-format and --pretty flags on the provided flagset.
func BindMetadataOutputFlags(fs *flag.FlagSet) MetadataOutputFlags {
	defaultValue := "json"
	output := BindOutputFlagsWithAllowed(fs, "output-format", defaultValue, "Output format for metadata: json (default), table, markdown", "json", "table", "markdown")
	value := fs.Lookup("output-format").Value.(*validatedOutputValue)
	value.defaultKind, value.staticDefault = "static", &defaultValue
	return MetadataOutputFlags{
		OutputFormat: output.Output,
		Pretty:       output.Pretty,
	}
}

// ValidateBoundOutputFlags validates any output-format flags bound via the
// shared output helpers on the provided flagset.
func ValidateBoundOutputFlags(fs *flag.FlagSet) error {
	if fs == nil {
		return nil
	}

	var validationErr error
	fs.VisitAll(func(f *flag.Flag) {
		if validationErr != nil {
			return
		}

		validator, ok := f.Value.(interface{ Validate() error })
		if !ok {
			return
		}

		validationErr = validator.Validate()
	})
	return validationErr
}

func validateCommandOutputPath(commands []*ffcli.Command) error {
	for _, cmd := range commands {
		if cmd == nil {
			continue
		}
		if err := ValidateBoundOutputFlags(cmd.FlagSet); err != nil {
			return err
		}
	}
	return nil
}

// WrapCommandOutputValidation ensures no flag given on the command line, to
// cmd or to the parents above it, is blank and shared output flags are valid
// before command execution, so both fail before side effects. The diagnostic
// goes to d's stderr.
func WrapCommandOutputValidation(cmd *ffcli.Command, d *Deps, parents ...*ffcli.Command) {
	wrapCommandOutputValidation(cmd, d, parents)
}

func wrapCommandOutputValidation(cmd *ffcli.Command, d *Deps, parents []*ffcli.Command) {
	if cmd == nil {
		return
	}

	path := append(append([]*ffcli.Command(nil), parents...), cmd)
	for _, sub := range cmd.Subcommands {
		wrapCommandOutputValidation(sub, d, path)
	}

	if cmd.FlagSet != nil {
		useDecimalFlags(cmd.FlagSet)
	}
	if cmd.Exec == nil {
		return
	}

	originalExec := cmd.Exec
	cmd.Exec = func(ctx context.Context, args []string) error {
		if err := rejectGivenBlankFlags(d, path); err != nil {
			return err
		}
		if err := validateCommandOutputPath(path); err != nil {
			// Output-flag diagnostics already name the flag, its valid set,
			// and the rejected value, so report them without dragging the
			// command's full help page along.
			fmt.Fprintf(d.IO.ErrOut, "Error: %s\n", err)
			return outputValidationUsageError(err)
		}
		d.typedLimit = limitTypedIn(cmd.FlagSet)
		if next := requestedNextURL(cmd.FlagSet); next != "" {
			return nextOfAnotherCollection(ctx, d, cmd, originalExec(asc.WithRequestedNextURL(ctx, next), args))
		}
		return originalExec(ctx, args)
	}
}

type AppSelectorSource uint8

const (
	AppSelectorFromFlag AppSelectorSource = iota
	AppSelectorFromConfiguration
)

type AppSelector struct {
	Value  string
	Source AppSelectorSource
	// ReplacesFiles marks a command that can replace local files: even a
	// default app must own what the command names, so the files of one app are
	// not overwritten with those of another.
	ReplacesFiles bool
}

func (d *Deps) ResolveAppSelector(appID string) AppSelector {
	return appSelectorWith(d.ResolveAppID, appID)
}

func appSelectorWith(resolveApp func(string) string, appID string) AppSelector {
	source := AppSelectorFromFlag
	if strings.TrimSpace(appID) == "" {
		source = AppSelectorFromConfiguration
	}
	return AppSelector{Value: resolveApp(appID), Source: source}
}

func resolveAppID(appID string) string {
	return resolveAppIDWith(os.LookupEnv, appID)
}

// ResolveAppID is ResolveAppID with ASC_APP_ID read through d.LookupEnv.
func (d *Deps) ResolveAppID(appID string) string {
	return resolveAppIDWith(d.lookupEnv, appID)
}

// Getenv is os.Getenv through d.LookupEnv.
func (d *Deps) Getenv(name string) string {
	value, _ := d.lookupEnv(name)
	return value
}

func (d *Deps) lookupEnv(name string) (string, bool) {
	if d.LookupEnv == nil {
		return "", false
	}
	return d.LookupEnv(name)
}

func resolveAppIDWith(lookupEnv func(string) (string, bool), appID string) string {
	return appSelfLinkID(resolveRawAppID(lookupEnv, appID))
}

func resolveRawAppID(lookupEnv func(string) (string, bool), appID string) string {
	if appID != "" {
		return appID
	}
	if env, ok := lookupEnv("ASC_APP_ID"); ok {
		return strings.TrimSpace(env)
	}
	cfg, err := config.Load()
	if err != nil || cfg == nil {
		return ""
	}
	return strings.TrimSpace(cfg.AppID)
}

// appSelfLinkID extracts the app ID from an apps self-link so every command
// that resolves its app through ResolveAppID accepts a links.self value. Any
// other value, including a self-link of another type, is left unchanged for
// the caller's own validation and lookup.
func appSelfLinkID(appID string) string {
	if !looksLikeHTTPURL(strings.TrimSpace(appID)) {
		return appID
	}
	id, err := ResourceIDFromValue(appID, "apps")
	if err != nil {
		return appID
	}
	return id
}

type timeoutParentContextKey struct{}

func withTimeoutContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	return context.WithValue(timeoutCtx, timeoutParentContextKey{}, ctx), cancel
}

func contextWithoutTimeout(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	if base, ok := ctx.Value(timeoutParentContextKey{}).(context.Context); ok && base != nil {
		return contextWithoutTimeout(base)
	}
	return ctx
}

// contextWithoutCurrentTimeout removes only the innermost timeout applied by
// withTimeoutContext. Unlike contextWithoutTimeout, it preserves outer parent
// deadlines so they continue to bound subsequent work.
func contextWithoutCurrentTimeout(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	if base, ok := ctx.Value(timeoutParentContextKey{}).(context.Context); ok && base != nil {
		return base
	}
	return ctx
}

// contextWithTimeout bounds App Store Connect requests made with the returned
// context. Each request gets its own request timeout, so a slow lookup does not
// use up the time of the requests after it. An ASC_TIMEOUT or timeout setting
// the user sets explicitly also caps the whole sequence.
func contextWithTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if asc.ResolveTimeoutWithDefault(0) > 0 {
		return withTimeoutContext(ctx, asc.ResolveTimeout())
	}
	sequenceCtx, cancel := context.WithCancel(asc.WithRequestTimeout(ctx, requestTimeoutContext))
	return context.WithValue(sequenceCtx, timeoutParentContextKey{}, ctx), cancel
}

func requestTimeoutContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, asc.ResolveTimeout())
}

func contextWithUploadTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return withTimeoutContext(ctx, asc.ResolveUploadTimeout())
}

func splitCSV(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		cleaned = append(cleaned, part)
	}
	return cleaned
}

func splitUniqueCSV(value string) []string {
	values := splitCSV(value)
	if len(values) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(values))
	unique := make([]string, 0, len(values))
	for _, item := range values {
		if _, exists := seen[item]; exists {
			continue
		}
		seen[item] = struct{}{}
		unique = append(unique, item)
	}
	return unique
}

func splitCSVUpper(value string) []string {
	values := splitCSV(value)
	if len(values) == 0 {
		return nil
	}
	upper := make([]string, 0, len(values))
	for _, item := range values {
		upper = append(upper, strings.ToUpper(item))
	}
	return upper
}

type ASCTerritoryValuePair struct {
	TerritoryID string
	Value       string
}

func joinCSVParts(parts []string) string {
	return strings.Join(parts, ", ")
}

func normalizeASCTerritoryCSVParts(parts []string) ([]string, error) {
	if len(parts) == 0 {
		return nil, nil
	}

	normalized := make([]string, 0, len(parts))
	for start := 0; start < len(parts); {
		candidateParts := make([]string, 0, len(parts)-start)
		matchedID := ""
		nextIndex := -1

		for end := start; end < len(parts); end++ {
			candidateParts = append(candidateParts, parts[end])
			candidate := joinCSVParts(candidateParts)
			territoryID, err := ascterritory.Normalize(candidate)
			if err == nil {
				matchedID = territoryID
				nextIndex = end + 1
			}
		}

		if nextIndex == -1 {
			_, err := ascterritory.Normalize(parts[start])
			return nil, err
		}

		normalized = append(normalized, matchedID)
		start = nextIndex
	}

	return normalized, nil
}

func normalizeASCTerritoryCSV(value string) ([]string, error) {
	values := splitCSV(value)
	if len(values) == 0 {
		return nil, nil
	}
	return normalizeASCTerritoryCSVParts(values)
}

func parseASCTerritoryValueCSV(value string) ([]ASCTerritoryValuePair, error) {
	parts := splitCSV(value)
	if len(parts) == 0 {
		return nil, nil
	}

	pairs := make([]ASCTerritoryValuePair, 0, len(parts))
	for start := 0; start < len(parts); {
		territoryParts := make([]string, 0, len(parts)-start)
		matched := false

		for end := start; end < len(parts); end++ {
			before, after, found := strings.Cut(parts[end], ":")
			if !found {
				territoryParts = append(territoryParts, parts[end])
				continue
			}

			territoryParts = append(territoryParts, strings.TrimSpace(before))
			territoryID, err := ascterritory.Normalize(joinCSVParts(territoryParts))
			if err != nil {
				return nil, TerritoryFlagError("--prices", err)
			}

			valuePart := strings.TrimSpace(after)
			if territoryID == "" || valuePart == "" {
				return nil, fmt.Errorf("--prices must use TERRITORY:PRICE_POINT_ID entries")
			}

			pairs = append(pairs, ASCTerritoryValuePair{
				TerritoryID: territoryID,
				Value:       valuePart,
			})
			start = end + 1
			matched = true
			break
		}

		if matched {
			continue
		}

		return nil, fmt.Errorf("--prices must use TERRITORY:PRICE_POINT_ID entries")
	}

	return pairs, nil
}

func validateNextURL(next string) error {
	next = strings.TrimSpace(next)
	if next == "" {
		return nil
	}
	parsed, err := url.Parse(next)
	if err != nil {
		return fmt.Errorf("--next must be a valid URL: %w", err)
	}
	if strings.Contains(next, "#") {
		return fmt.Errorf("--next must not contain a fragment")
	}
	if parsed.User != nil {
		return fmt.Errorf("--next must not contain userinfo")
	}
	if parsed.Scheme != "https" || !asc.IsAPIHost(parsed.Host) {
		return fmt.Errorf("--next must be an App Store Connect URL")
	}
	return nil
}

func validateSort(value string, allowed ...string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if slices.Contains(allowed, value) {
		return nil
	}
	return &InvalidFlagValueError{Flag: "--sort", Allowed: allowed}
}

// ValidateInclude validates a comma-separated --include value against the set
// of allowed relationship names and rewrites it to their exact spelling. An
// empty value is valid (no includes).
func ValidateInclude(value *string, allowed ...string) error {
	values, err := SplitSelectionCSV(*value, InvalidFlagValueError{Flag: "--include", Allowed: allowed, List: true})
	if err != nil {
		return err
	}
	for i, item := range values {
		name, ok := allowedInclude(item, allowed)
		if !ok {
			return explainInclude(&InvalidFlagValueError{
				Flag:    "--include",
				Allowed: allowed,
				List:    true,
				Message: fmt.Sprintf("--include must be a comma-separated list of: %s (unknown value %q)", strings.Join(allowed, ", "), item),
			}, item)
		}
		values[i] = name
	}
	*value = strings.Join(values, ",")
	return nil
}

// Exported wrappers for shared helpers.
func GetASCClient() (*asc.Client, error) {
	// Auth resolution can block on macOS keychain prompts. Show a subtle spinner on stderr
	// (interactive runs only) so the CLI doesn’t look “stuck”.
	const authSpinnerDelay = 200 * time.Millisecond
	var client *asc.Client
	err := WithSpinnerDelayed("", authSpinnerDelay, func() error {
		var innerErr error
		ascClientFactoryMu.RLock()
		factory := ascClientFactory
		ascClientFactoryMu.RUnlock()
		client, innerErr = factory()
		return innerErr
	})
	return client, err
}

func GetASCClientWithTimeout(timeout time.Duration) (*asc.Client, error) {
	const authSpinnerDelay = 200 * time.Millisecond
	var client *asc.Client
	err := WithSpinnerDelayed("", authSpinnerDelay, func() error {
		var innerErr error
		client, innerErr = getASCClientWithTimeout(timeout)
		return innerErr
	})
	return client, err
}

// ResolveAuthCredentials resolves the signing credentials for a command.
// A non-empty profile override takes precedence over root-level profile selection.
func ResolveAuthCredentials(profile string) (ResolvedAuthCredentials, error) {
	const authSpinnerDelay = 200 * time.Millisecond
	var resolved resolvedCredentials
	err := WithSpinnerDelayed("", authSpinnerDelay, func() error {
		var innerErr error
		resolved, innerErr = resolveCredentialsForProfile(profile)
		return innerErr
	})
	if err != nil {
		return ResolvedAuthCredentials{}, err
	}
	return ResolvedAuthCredentials{
		KeyID:    resolved.keyID,
		IssuerID: resolved.issuerID,
		KeyPath:  resolved.keyPath,
		KeyPEM:   resolved.keyPEM,
		KeyType:  resolved.keyType,
		Profile:  resolved.profile,
	}, nil
}

// ResolveAuthCredentialsMetadata resolves the selected auth profile's key metadata
// without loading private key material from keychain or disk.
func ResolveAuthCredentialsMetadata(profile string) (ResolvedAuthCredentials, error) {
	return resolveCredentialsMetadataForProfile(profile)
}

func ResolveProfileName() string {
	return resolveProfileName()
}

func ValidateOutputFormat(format string, pretty bool) (string, error) {
	return validateOutputFormat(format, pretty)
}

func ValidateOutputFormatAllowed(format string, pretty bool, allowed ...string) (string, error) {
	return validateOutputFormatAllowed("output", format, pretty, allowed...)
}

func NormalizeDate(value, flagName string) (string, error) {
	return normalizeDate(value, flagName)
}

// ValidateEndNotBeforeStart reports an error when both normalized values are
// set and end is before start. Values are YYYY-MM-DD dates or RFC3339
// timestamps; a value that does not parse is left to the caller's format check.
func ValidateEndNotBeforeStart(startName, start, endName, end string) error {
	startTime, startOK := parseStartEndValue(start)
	endTime, endOK := parseStartEndValue(end)
	if !startOK || !endOK || !endTime.Before(startTime) {
		return nil
	}
	return fmt.Errorf("%s must not be before %s", endName, startName)
}

func parseStartEndValue(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	if parsed, err := time.Parse("2006-01-02", value); err == nil {
		return parsed, true
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	return parsed, err == nil
}

func IsAppAvailabilityMissing(err error) bool {
	return isAppAvailabilityMissing(err)
}

func ResolveAppID(appID string) string {
	return resolveAppID(appID)
}

func ContextWithTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return contextWithTimeout(ctx)
}

func ContextWithUploadTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return contextWithUploadTimeout(ctx)
}

func ContextWithoutTimeout(ctx context.Context) context.Context {
	return contextWithoutTimeout(ctx)
}

func SplitCSV(value string) []string {
	return splitCSV(value)
}

func SplitUniqueCSV(value string) []string {
	return splitUniqueCSV(value)
}

func SplitCSVUpper(value string) []string {
	return splitCSVUpper(value)
}

func NormalizeASCTerritoryCSV(value string) ([]string, error) {
	return normalizeASCTerritoryCSV(value)
}

// NormalizeASCTerritoryFlagCSV normalizes the territory list given to
// flagName. A blank value selects nothing; a value of only separators is
// invalid instead of silently selecting no territories.
func NormalizeASCTerritoryFlagCSV(flagName, value string) ([]string, error) {
	values := splitCSV(value)
	if len(values) == 0 && strings.TrimSpace(value) != "" {
		return nil, WithDiagnostic(fmt.Errorf("%s must not be empty", flagName), DiagnosticInvalidInput, flagName)
	}
	territoryIDs, err := normalizeASCTerritoryCSVParts(values)
	return territoryIDs, TerritoryFlagError(flagName, err)
}

func ParseASCTerritoryValueCSV(value string) ([]ASCTerritoryValuePair, error) {
	return parseASCTerritoryValueCSV(value)
}

func ValidateNextURL(next string) error {
	return validateNextURL(next)
}

func ValidateSort(value string, allowed ...string) error {
	return validateSort(value, allowed...)
}

// WarnLocalConfigShadowed explains that an explicit --local write is not the
// file later commands read while ASC_CONFIG_PATH is set.
func (d *Deps) WarnLocalConfigShadowed(localPath string) {
	overridePath, ok, err := config.OverridePath()
	if !ok {
		return
	}
	if err != nil {
		fmt.Fprintf(
			d.IO.ErrOut,
			"Warning: other commands cannot read %s while ASC_CONFIG_PATH is invalid (%s); unset ASC_CONFIG_PATH or point it at %s to use this file.\n",
			SanitizeTerminal(localPath),
			SanitizeTerminal(err.Error()),
			SanitizeTerminal(localPath),
		)
		return
	}
	if filepath.Clean(overridePath) == filepath.Clean(localPath) {
		return
	}
	fmt.Fprintf(
		d.IO.ErrOut,
		"Warning: ASC_CONFIG_PATH is set, so other commands read %s instead of %s; unset ASC_CONFIG_PATH or point it at %s to use this file.\n",
		SanitizeTerminal(overridePath),
		SanitizeTerminal(localPath),
		SanitizeTerminal(localPath),
	)
}
