package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/99designs/keyring"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/diagnosticoutput"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/keychainprompt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/testguard"
)

// ErrKeychainAccessDenied is returned when a keychain backend is available but
// access is explicitly denied (e.g. user clicked "Deny" on the prompt).
//
// This is distinct from keychain being unavailable (`keyring.ErrNoAvailImpl`).
var ErrKeychainAccessDenied = keychainprompt.ErrAccessDenied

// ErrKeychainInteractionNotAllowed is returned when a keychain item needs the
// user's approval while keychain prompts are off for a run without a terminal.
var ErrKeychainInteractionNotAllowed = keychainprompt.ErrInteractionNotAllowed

// ErrKeychainReadFailed is returned when a keychain backend is available but
// reading stored credentials from it fails for any other reason.
var ErrKeychainReadFailed = errors.New("keychain read failed")

// ErrKeychainWriteFailed is returned when a keychain backend is available but
// storing credentials in it fails.
var ErrKeychainWriteFailed = errors.New("keychain write failed")

// ErrKeychainUnreachable is returned when this process cannot reach the
// system keychain and the config file has no copy of the selected key, so
// bypassing the keychain cannot recover.
var ErrKeychainUnreachable = errors.New("keychain unreachable")

type keychainUnreachableError struct{ err error }

func (e keychainUnreachableError) Error() string { return e.err.Error() }

func (e keychainUnreachableError) Unwrap() error { return e.err }

func (e keychainUnreachableError) Is(target error) bool { return target == ErrKeychainUnreachable }

// keychainReadError marks err as a keychain read failure without changing its
// text, which the access-denied check reads an OSStatus code from.
type keychainReadError struct{ err error }

func (e keychainReadError) Error() string { return e.err.Error() }

func (e keychainReadError) Unwrap() error { return e.err }

func (e keychainReadError) Is(target error) bool { return target == ErrKeychainReadFailed }

// keychainWriteError marks err as a keychain write failure without changing its
// text.
type keychainWriteError struct{ err error }

func (e keychainWriteError) Error() string { return e.err.Error() }

func (e keychainWriteError) Unwrap() error { return e.err }

func (e keychainWriteError) Is(target error) bool { return target == ErrKeychainWriteFailed }

// InvalidKeychainEntryError reports a stored credential whose keychain item
// the process could read but not decode. It is a corrupt entry, not a keychain
// the process cannot read, so it is not marked ErrKeychainReadFailed by the
// listings.
type InvalidKeychainEntryError struct {
	// Key is the keychain item key; Name is the profile it stores.
	Key  string
	Name string
	Err  error
}

func (e *InvalidKeychainEntryError) Error() string {
	return fmt.Sprintf("invalid keychain entry %q: %v", e.Key, e.Err)
}

func (e *InvalidKeychainEntryError) Unwrap() error { return e.Err }

// ProfileNameConflictError reports a profile name that differs only in
// surrounding whitespace from a stored profile with other credentials.
type ProfileNameConflictError struct {
	Name     string
	Existing string
}

func (e *ProfileNameConflictError) Error() string {
	return fmt.Sprintf("credential profile name %q conflicts with existing normalized profile %q", e.Name, e.Existing)
}

// ErrDefaultCredentialsNotFound indicates that stored credentials exist, but no
// default selection resolves for the current no-profile lookup.
var ErrDefaultCredentialsNotFound = errors.New("default credentials not found")

// ErrProfileNotFound indicates that no stored credentials match the selected
// profile name.
var ErrProfileNotFound = errors.New("credentials not found")

// ErrIncompleteCredentials indicates that the selected config credential lacks
// a field it needs, such as its private key path.
var ErrIncompleteCredentials = errors.New("incomplete credentials")

var (
	invalidBypassKeychainWarningsMu sync.Mutex
	invalidBypassKeychainWarnings   = map[string]struct{}{}
)

const (
	keyringService    = "asc"
	keyringItemPrefix = "asc:credential:"
	keyringMetadataID = "asc:metadata:"
	legacyKeychain    = "asc"
	bypassKeychainEnv = "ASC_BYPASS_KEYCHAIN"
)

// Credential represents stored API credentials
type Credential struct {
	Name                  string    `json:"name"`
	KeyID                 string    `json:"key_id"`
	IssuerID              string    `json:"issuer_id"`
	PrivateKeyPath        string    `json:"private_key_path"`
	PrivateKeyPEM         string    `json:"-"`
	KeyType               string    `json:"key_type,omitempty"`
	IsDefault             bool      `json:"is_default"`
	Source                string    `json:"source,omitempty"`
	SourcePath            string    `json:"source_path,omitempty"`
	MetadataNeedsBackfill bool      `json:"-"`
	MetadataModifiedAt    time.Time `json:"-"`
}

// CredentialsWarning indicates that some credential sources could not be read.
// Credentials returned alongside the warning are still usable.
type CredentialsWarning struct {
	err error
}

// NewCredentialsWarning wraps err as a non-fatal credential listing warning.
func NewCredentialsWarning(err error) *CredentialsWarning {
	return &CredentialsWarning{err: err}
}

func (w *CredentialsWarning) Error() string {
	return w.err.Error()
}

func (w *CredentialsWarning) Unwrap() error {
	return w.err
}

// Credentials stores multiple credentials
type Credentials struct {
	DefaultKey string       `json:"default_key"`
	Keys       []Credential `json:"keys"`
}

type credentialPayload struct {
	KeyID          string `json:"key_id"`
	IssuerID       string `json:"issuer_id"`
	PrivateKeyPath string `json:"private_key_path"`
	PrivateKeyPEM  string `json:"private_key_pem,omitempty"`
	KeyType        string `json:"key_type,omitempty"`
}

type credentialMetadata struct {
	KeyID    string `json:"key_id,omitempty"`
	IssuerID string `json:"issuer_id,omitempty"`
	KeyType  string `json:"key_type,omitempty"`
}

func keyringConfig(keychainName string) keyring.Config {
	cfg := keyring.Config{
		ServiceName:                    keyringService,
		KeychainTrustApplication:       true,
		KeychainSynchronizable:         false,
		KeychainAccessibleWhenUnlocked: true,
		AllowedBackends: []keyring.BackendType{
			keyring.KeychainBackend,
			keyring.WinCredBackend,
			keyring.SecretServiceBackend,
			keyring.KWalletBackend,
			keyring.KeyCtlBackend,
		},
	}
	if keychainName != "" {
		cfg.KeychainName = keychainName
	}
	return cfg
}

func shouldBypassKeychain() bool {
	value, ok := os.LookupEnv(bypassKeychainEnv)
	if !ok {
		return false
	}
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == "" {
		return false
	}
	switch trimmed {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		warnInvalidBypassKeychainValueOnce(trimmed)
		return false
	}
}

func warnInvalidBypassKeychainValueOnce(value string) {
	if value == "" {
		return
	}

	invalidBypassKeychainWarningsMu.Lock()
	if _, ok := invalidBypassKeychainWarnings[value]; ok {
		invalidBypassKeychainWarningsMu.Unlock()
		return
	}
	invalidBypassKeychainWarnings[value] = struct{}{}
	invalidBypassKeychainWarningsMu.Unlock()

	fmt.Fprintf(
		diagnosticoutput.Writer(os.Stderr),
		"Warning: invalid %s value %q (expected true/false, 1/0, yes/no, or on/off); %s\n",
		bypassKeychainEnv,
		value,
		"keychain bypass disabled",
	)
}

func resetInvalidBypassKeychainWarnings() {
	invalidBypassKeychainWarningsMu.Lock()
	defer invalidBypassKeychainWarningsMu.Unlock()
	invalidBypassKeychainWarnings = map[string]struct{}{}
}

// ShouldBypassKeychain reports whether keychain usage is disabled via env.
func ShouldBypassKeychain() bool {
	return shouldBypassKeychain()
}

// WorkflowKeyIDEnv holds the ASC_KEY_ID that a workflow step or hook brings
// itself. asc workflow run sets it for the commands of that step.
const WorkflowKeyIDEnv = "ASC_WORKFLOW_KEY_ID"

// EnvironmentKeyFirst reports whether a complete API key in the environment is
// used before stored credentials when no profile is selected. With the
// keychain bypassed the config file comes first, except for the key a workflow
// step brings itself.
func EnvironmentKeyFirst() bool {
	return !shouldBypassKeychain() || WorkflowStepHasOwnKey()
}

// WorkflowStepHasOwnKey reports whether the API key in the environment is the
// one that the running workflow step or hook brings itself.
func WorkflowStepHasOwnKey() bool {
	stepKeyID := strings.TrimSpace(os.Getenv(WorkflowKeyIDEnv))
	return stepKeyID != "" && stepKeyID == strings.TrimSpace(os.Getenv("ASC_KEY_ID"))
}

// KeychainAvailable reports whether a system keychain backend is available.
func KeychainAvailable() (bool, error) {
	if shouldBypassKeychain() {
		return false, nil
	}
	_, err := keyringOpener()
	if err == nil {
		return true, nil
	}
	if isKeyringUnavailable(err) {
		return false, nil
	}
	return false, err
}

var keyringOpener = func() (keyring.Keyring, error) {
	return testguard.OpenKeyring(keyringConfig(""))
}

var legacyKeyringOpener = func() (keyring.Keyring, error) {
	return openLegacyKeyringForOS(runtime.GOOS, testguard.OpenKeyring)
}

func openLegacyKeyringForOS(goos string, open func(keyring.Config) (keyring.Keyring, error)) (keyring.Keyring, error) {
	// Only macOS has a distinct legacy named keychain. Other native
	// backends ignore KeychainName and would alias the current store.
	if goos != "darwin" {
		return nil, keyring.ErrNoAvailImpl
	}
	return open(keyringConfig(legacyKeychain))
}

// ListCredentials lists all stored credentials from all sources.
// Credentials are merged from keychain and config, with keychain taking
// precedence when the same name exists in both sources.
func ListCredentials() ([]Credential, error) {
	return listCredentials(listFromKeychain)
}

// ListCredentialSummaries lists stored credentials without reading key material
// when the active keyring backend exposes non-secret metadata.
func ListCredentialSummaries() ([]Credential, error) {
	return listCredentials(listCredentialSummariesFromKeychain)
}

func listCredentials(keychainList func() ([]Credential, error)) ([]Credential, error) {
	if shouldBypassKeychain() {
		credentials, err := listFromConfig()
		if err != nil {
			return nil, err
		}
		normalizeCredentialDefaults(credentials)
		return credentials, nil
	}

	return listCredentialsFromSources(keychainList)
}

func listCredentialsFromSources(keychainList func() ([]Credential, error)) ([]Credential, error) {
	keychainCreds, keychainErr := keychainList()
	if keychainErr != nil && !isKeyringUnavailable(keychainErr) {
		if _, corrupt := errors.AsType[*InvalidKeychainEntryError](keychainErr); corrupt {
			return nil, keychainErr
		}
		return nil, keychainReadError{WrapKeychainInteractionError(keychainErr, keychainApprovalCommand, bypassKeychainEnv)}
	}

	configCreds, configErr := listFromConfig()
	if configErr != nil {
		// If keychain worked, return those even if config failed
		if keychainErr == nil {
			normalizeCredentialDefaults(keychainCreds)
			return keychainCreds, &CredentialsWarning{
				err: fmt.Errorf("config credentials could not be read: %w", configErr),
			}
		}
		return nil, configErr
	}

	// If keychain is unavailable, return only config credentials
	if keychainErr != nil {
		normalizeCredentialDefaults(configCreds)
		return configCreds, nil
	}

	// Merge: keychain credentials take precedence for same names
	merged := mergeCredentials(keychainCreds, configCreds)
	normalizeCredentialDefaults(merged)
	return merged, nil
}

// mergeCredentials combines credentials from two sources, with the first
// source taking precedence when the same name exists in both.
func mergeCredentials(primary, secondary []Credential) []Credential {
	if len(primary) == 0 {
		return secondary
	}
	if len(secondary) == 0 {
		return primary
	}

	seen := make(map[string]struct{}, len(primary))
	for _, cred := range primary {
		seen[cred.Name] = struct{}{}
	}

	merged := make([]Credential, len(primary), len(primary)+len(secondary))
	copy(merged, primary)

	for _, cred := range secondary {
		if _, exists := seen[cred.Name]; !exists {
			merged = append(merged, cred)
		}
	}

	return merged
}

func normalizeCredentialDefaults(credentials []Credential) {
	if len(credentials) == 0 {
		return
	}
	defaultName, err := defaultName()
	if err != nil {
		defaultName = ""
	}
	defaultName = strings.TrimSpace(defaultName)
	for i := range credentials {
		credentials[i].IsDefault = false
	}
	if defaultName != "" {
		for i := range credentials {
			if credentials[i].Name == defaultName {
				credentials[i].IsDefault = true
				return
			}
		}
		return
	}
	if len(credentials) == 1 {
		credentials[0].IsDefault = true
	}
}

// RemoveOptions controls which config files credential removal edits.
type RemoveOptions struct {
	// IncludeGlobalConfig also removes matching credentials from the global
	// config (~/.asc/config.json) when ASC_CONFIG_PATH selects another file.
	// Without ASC_CONFIG_PATH the global config is always included.
	IncludeGlobalConfig bool
	// Context, when set, stops the removal while it waits for another process
	// to release a config file.
	Context context.Context
}

func (opts RemoveOptions) context() context.Context {
	if opts.Context == nil {
		return context.Background()
	}
	return opts.Context
}

// RemoveCredentialsWithOptions removes a named credential from the keychain
// and the config files that opts selects.
func RemoveCredentialsWithOptions(name string, opts RemoveOptions) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("credential name is required")
	}
	removed := make([]keychainItemSnapshot, 0)
	if !shouldBypassKeychain() {
		current, currentErr := normalizedKeychainItems(keyringOpener, name, true, "keychain")
		if currentErr != nil && !isKeyringUnavailable(currentErr) {
			return WrapKeychainAccessError(currentErr, keychainApprovalCommand, "")
		}
		legacy, err := normalizedKeychainItems(legacyKeyringOpener, name, true, "legacy keychain")
		if err != nil && !isKeyringUnavailable(err) {
			return WrapKeychainAccessError(err, keychainApprovalCommand, "")
		}
		// A machine without a keychain has neither. If only the current one is
		// missing, it may still hold the credential.
		if currentErr != nil && err == nil {
			return WrapKeychainAccessError(currentErr, keychainApprovalCommand, "")
		}
		// Reading the keychain can wait for the user's approval.
		if err := opts.context().Err(); err != nil {
			return err
		}
		removed, err = removeKeychainItems(append(current, legacy...))
		if err != nil {
			return WrapKeychainAccessError(err, keychainApprovalCommand, "")
		}
	}

	configErr := removeFromConfigIfPresent(opts.context(), name, opts.IncludeGlobalConfig, false)
	if configErr != nil &&
		!errors.Is(configErr, config.ErrNotFound) &&
		!errors.Is(configErr, keyring.ErrKeyNotFound) {
		if rollbackErr := restoreKeychainItems(removed); rollbackErr != nil {
			return fmt.Errorf("%w; restore removed credentials: %s", configErr, rollbackErr.Error())
		}
		return configErr
	}
	if len(removed) > 0 || configErr == nil {
		return clearDefaultNameIf(name)
	}
	return configErr
}

// RemoveAllCredentialsWithOptions removes all stored credentials from the
// keychain and the config files that opts selects. ASC_BYPASS_KEYCHAIN leaves
// the keychain untouched.
func RemoveAllCredentialsWithOptions(opts RemoveOptions) error {
	ctx := opts.context()
	if err := ctx.Err(); err != nil {
		return err
	}
	configErr := clearConfigCredentials(ctx, opts.IncludeGlobalConfig)
	if shouldBypassKeychain() || (configErr != nil && ctx.Err() != nil) {
		return configErr
	}

	keychainErr := removeAllFromKeychain()
	if keychainErr == nil {
		keychainErr = removeAllFromLegacyKeychain()
	}
	if keychainErr == nil || isKeyringUnavailable(keychainErr) {
		return configErr
	}
	// Bypassing the keychain would leave its entries in place, so offer only approval.
	return errors.Join(configErr, WrapKeychainAccessError(keychainErr, keychainApprovalCommand, ""))
}

// RetainedGlobalConfigCredentials reports whether the global config
// (~/.asc/config.json) holds credentials that removal with the default
// RemoveOptions leaves in place because ASC_CONFIG_PATH selects another file.
// An empty name matches any stored credential. It returns the global config
// path when such credentials exist.
func RetainedGlobalConfigCredentials(name string) (string, bool, error) {
	overridePath, overridden, err := config.OverridePath()
	if err != nil || !overridden {
		return "", false, err
	}
	globalPath, err := config.GlobalPath()
	if err != nil {
		return "", false, err
	}
	if config.SamePath(overridePath, globalPath) {
		return "", false, nil
	}
	cfg, err := config.LoadAt(globalPath)
	if errors.Is(err, config.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	name = strings.TrimSpace(name)
	retained := false
	if name == "" {
		// Match what --include-global would clear, including keychain metadata.
		retained = hasAnyCredentials(cfg) || len(cfg.KeychainMetadata) > 0
	} else {
		retained = removeCredentialFromConfig(cloneConfigForCredentialRemoval(cfg), name)
	}
	if !retained {
		return "", false, nil
	}
	return globalPath, true, nil
}

// GetDefaultCredentials returns the default credentials.
func GetDefaultCredentials() (*config.Config, error) {
	return GetCredentials("")
}

// GetCredentialsWithSource returns credentials for a named profile along with the source.
func GetCredentialsWithSource(profile string) (*config.Config, string, error) {
	profile = strings.TrimSpace(profile)
	if shouldBypassKeychain() {
		configCfg, err := getCredentialsFromConfig(profile)
		if err != nil {
			return nil, "", err
		}
		return configCfg, "config", nil
	}

	lookup, keyFile, err := lookupKeychainCredentialForRun(profile)
	if keyFile != nil {
		return keyFile, "config", nil
	}
	if err == nil {
		if lookup.found {
			maybeBackfillCredentialMetadata(lookup.credential)
			return configFromCredential(lookup.credential), "keychain", nil
		}
		if profile != "" {
			cfg, configErr := getCredentialsFromConfig(profile)
			if configErr == nil {
				return cfg, "config", nil
			}
			if !errors.Is(configErr, config.ErrNotFound) {
				return nil, "", configErr
			}
			return nil, "", fmt.Errorf("%w for profile %q", ErrProfileNotFound, profile)
		}
		if lookup.defaultKey != "" {
			configCfg, configErr := getCredentialsFromConfig(lookup.defaultKey)
			if configErr != nil {
				return nil, "", configErr
			}
			return configCfg, "config", nil
		}
		if lookup.stored > 0 {
			return nil, "", ErrDefaultCredentialsNotFound
		}
		configCfg, err := getCredentialsFromConfig(profile)
		if err != nil {
			return nil, "", err
		}
		return configCfg, "config", nil
	}
	if !isKeyringUnavailable(err) {
		if allowsConfigFallbackForKeychainError(err) {
			if selected, _, nameErr := selectedCredentialName(profile); nameErr == nil {
				if cfg, configErr := getCredentialsFromConfig(selected); configErr == nil {
					return cfg, "config", nil
				}
				if cfg, ok := credentialsFromRecordedKeyFile(selected); ok {
					return cfg, "config", nil
				}
				if !isKeychainInteractionNotAllowedError(err) {
					return nil, "", keychainUnreachableError{err}
				}
			}
			if isKeychainInteractionNotAllowedError(err) {
				// The config file has no copy of this key, so bypassing the
				// keychain cannot recover.
				return nil, "", WrapKeychainAccessError(err, keychainApprovalCommand, "")
			}
		}
		return nil, "", WrapKeychainAccessError(err, keychainApprovalCommand, bypassKeychainEnv)
	}
	cfg, err := getCredentialsFromConfig(profile)
	if err != nil {
		return nil, "", err
	}
	return cfg, "config", nil
}

// keychainApprovalCommand reads every stored API key, so running it once in
// Terminal lets the user approve each item for this binary.
const keychainApprovalCommand = "asc auth status --validate"

// WrapKeychainAccessError marks a macOS Keychain ACL failure with
// ErrKeychainAccessDenied and names grantCommand to approve the item. A read that needed approval while prompts were off
// gets ErrKeychainInteractionNotAllowed and names the way out: run
// grantCommand once in Terminal, or set bypassEnv. An empty bypassEnv leaves
// the bypass out, for a caller it cannot help.
func WrapKeychainAccessError(err error, grantCommand, bypassEnv string) error {
	switch {
	case errors.Is(err, ErrKeychainAccessDenied):
		return fmt.Errorf("%w; run `%s` once in Terminal and choose \"Always Allow\"", err, grantCommand)
	case isKeychainInteractionNotAllowedError(err):
		if !errors.Is(err, ErrKeychainInteractionNotAllowed) {
			err = fmt.Errorf("%w: %w", ErrKeychainInteractionNotAllowed, err)
		}
		if bypassEnv == "" {
			return fmt.Errorf("%w; run `%s` once in Terminal and choose \"Always Allow\"", err, grantCommand)
		}
		return fmt.Errorf("%w; run `%s` once in Terminal and choose \"Always Allow\", or set %s=1 to bypass the keychain", err, grantCommand, bypassEnv)
	case isKeychainAccessDeniedError(err):
		return fmt.Errorf("%w: %w; run `%s` once in Terminal and choose \"Always Allow\"", ErrKeychainAccessDenied, err, grantCommand)
	}
	return err
}

// WrapKeychainInteractionError adds the approval guidance to a keychain
// operation that needed a prompt while prompts were off, and returns any other
// error unchanged.
func WrapKeychainInteractionError(err error, grantCommand, bypassEnv string) error {
	if !isKeychainInteractionNotAllowedError(err) {
		return err
	}
	return WrapKeychainAccessError(err, grantCommand, bypassEnv)
}

// allowsConfigFallbackForKeychainError reports keychain errors caused by a
// non-interactive, locked, or unreachable keychain session rather than an
// explicit user denial or cancellation.
func allowsConfigFallbackForKeychainError(err error) bool {
	if isKeychainInteractionNotAllowedError(err) {
		return true
	}
	if err == nil {
		return false
	}
	// Non-interactive / headless / sandboxed macOS Security framework statuses:
	// - errSecNotAvailable (-25291): no keychain available
	// - errSecNoSuchKeychain (-25294): keychain does not exist
	// - errSecMissingEntitlement (-34018): sandboxed process lacks keychain access
	// - errSecParam (-50): a sandbox blocks the security server, so no query is valid
	if code, ok := parseTrailingOSStatus(err.Error()); ok {
		switch code {
		case -25291, -25294, -34018, -50:
			return true
		}
	}
	return false
}

// isKeychainInteractionNotAllowedError reports a keychain operation that
// needed a prompt while prompts were off (errSecInteractionNotAllowed, -25308).
func isKeychainInteractionNotAllowedError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrKeychainInteractionNotAllowed) {
		return true
	}
	if code, ok := parseTrailingOSStatus(err.Error()); ok && code == -25308 {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "interaction is not allowed")
}

func isKeychainAccessDeniedError(err error) bool {
	if err == nil {
		return false
	}

	// keyring's keychain backend doesn't wrap go-keychain errors with %w; it
	// typically stringifies them. Use the trailing OSStatus code as the stable signal.
	//
	// Common denial/cancel style codes:
	// - errSecAuthFailed (-25293): user denied / auth failed
	if code, ok := parseTrailingOSStatus(err.Error()); ok {
		if code == -25293 {
			return true
		}
	}

	// Fallback: match message fragments in case the OSStatus code is lost.
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "passphrase you entered is not correct") ||
		strings.Contains(msg, "no access")
}

func parseTrailingOSStatus(message string) (int, bool) {
	// Expected format from go-keychain: "... (-25293)"
	message = strings.TrimSpace(message)
	end := strings.LastIndex(message, ")")
	start := strings.LastIndex(message, "(")
	if start < 0 || end < 0 || end <= start+1 || end != len(message)-1 {
		return 0, false
	}
	raw := strings.TrimSpace(message[start+1 : end])
	if raw == "" {
		return 0, false
	}
	code, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return code, true
}

// GetCredentials returns credentials for a named profile.
func GetCredentials(profile string) (*config.Config, error) {
	cfg, _, err := GetCredentialsWithSource(profile)
	return cfg, err
}

// keychainLookup is the outcome of resolving one stored keychain credential.
type keychainLookup struct {
	credential Credential
	found      bool
	// defaultKey is the configured default credential name; it is only
	// resolved when no profile was requested.
	defaultKey string
	// stored counts the credentials in the keychain, whether or not one was
	// selected.
	stored int
	// unreadable names the selected credential when reading it failed.
	unreadable string
}

var (
	keychainApprovalWait    = keychainprompt.ApprovalWait
	suppressKeychainPrompts = keychainprompt.Suppress
	// approvalLookupMu keeps the prompts one lookup turns off from failing
	// another lookup that needs its dialog.
	approvalLookupMu sync.Mutex
)

// lookupKeychainCredentialForRun is lookupKeychainCredential for a run that may
// have nobody there to answer an approval dialog. It reads without a dialog
// first. If that needs approval and the key file recorded for the credential
// still holds the same key, it returns the credentials from that file; without
// such a file it says so on stderr, reads again, and opens the dialog.
func lookupKeychainCredentialForRun(profile string) (keychainLookup, *config.Config, error) {
	approvalLookupMu.Lock()
	defer approvalLookupMu.Unlock()
	wait := keychainApprovalWait()
	if wait == 0 {
		lookup, err := lookupKeychainCredential(profile)
		return lookup, nil, err
	}
	promptsOn := suppressKeychainPrompts()
	lookup, err := lookupKeychainCredential(profile)
	promptsOn()
	if !isKeychainInteractionNotAllowedError(err) {
		return lookup, nil, err
	}
	if cfg, ok := credentialsFromRecordedKeyFile(lookup.unreadable); ok {
		return keychainLookup{}, cfg, nil
	}
	fmt.Fprintf(
		diagnosticoutput.Writer(os.Stderr),
		"macOS asks in a dialog whether asc may read its API key: enter the login keychain password and choose \"Always Allow\". asc waits up to %d seconds.\n",
		int(wait.Seconds()),
	)
	lookup, err = lookupKeychainCredential(profile)
	return lookup, nil, err
}

// lookupKeychainCredential resolves the credential selected by profile, by the
// configured default name, or by being the only stored credential.
//
// It reads at most one keychain secret. On macOS every secret read is a
// separate authorization prompt until the running binary is trusted for that
// item, so enumerating every stored credential to select one multiplies the
// prompts by the number of stored profiles.
func lookupKeychainCredential(profile string) (keychainLookup, error) {
	kr, err := keyringOpener()
	if err != nil {
		return keychainLookup{}, keychainReadError{err}
	}
	names, err := keychainCredentialNames(kr)
	if err != nil {
		return keychainLookup{}, keychainReadError{err}
	}
	if !legacyKeychainMarkedEmpty() && legacyKeychainHasCredentials() {
		// The full listing migrates legacy entries into the current keychain.
		return lookupKeychainCredentialFromListing(profile)
	}

	lookup := keychainLookup{stored: len(names)}
	selected, defaultKey, err := selectedCredentialName(profile)
	if err != nil {
		return keychainLookup{}, err
	}
	lookup.defaultKey = defaultKey
	if selected == "" {
		if len(names) != 1 {
			return lookup, nil
		}
		selected = names[0]
	}
	if !slices.Contains(names, selected) {
		return lookup, nil
	}
	cred, found, err := credentialFromKeyringKey(kr, keyringKey(selected), defaultKey, nil)
	if err != nil {
		return keychainLookup{unreadable: selected}, keychainReadError{err}
	}
	if !found {
		// The item disappeared after Keys returned it. Do not let a stale
		// listing suppress the normal config fallback for an empty keychain.
		lookup.stored--
		return lookup, nil
	}
	if strings.TrimSpace(defaultKey) == "" && len(names) == 1 {
		cred.IsDefault = true
	}
	lookup.credential = cred
	lookup.found = true
	return lookup, nil
}

func lookupKeychainCredentialFromListing(profile string) (keychainLookup, error) {
	credentials, err := listFromKeychain()
	if err != nil {
		selected, _, _ := selectedCredentialName(profile)
		return keychainLookup{unreadable: selected}, keychainReadError{err}
	}
	lookup := keychainLookup{stored: len(credentials)}
	selected, defaultKey, err := selectedCredentialName(profile)
	if err != nil {
		return keychainLookup{}, err
	}
	lookup.defaultKey = defaultKey
	lookup.credential, lookup.found = selectCredential(selected, credentials)
	return lookup, nil
}

// selectedCredentialName returns the credential name to resolve and, when no
// profile was requested, the configured default name.
func selectedCredentialName(profile string) (string, string, error) {
	if profile != "" {
		return profile, "", nil
	}
	defaultKey, err := defaultName()
	if err != nil {
		return "", "", err
	}
	defaultKey = strings.TrimSpace(defaultKey)
	return defaultKey, defaultKey, nil
}

func keychainCredentialNames(kr keyring.Keyring) ([]string, error) {
	keys, err := kr.Keys()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(keys))
	for _, key := range keys {
		if strings.HasPrefix(key, keyringItemPrefix) {
			names = append(names, strings.TrimPrefix(key, keyringItemPrefix))
		}
	}
	sort.Strings(names)
	return names, nil
}

// legacyKeychainEmptyMarkerPath names a file recording that the legacy "asc"
// keychain held no credentials. Only releases before 0.9.0 wrote that keychain,
// so lookups and summary listings stop probing it once confirmed empty.
var legacyKeychainEmptyMarkerPath = func() (string, error) {
	path, err := config.GlobalPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "legacy-keychain-empty"), nil
}

func legacyKeychainMarkedEmpty() bool {
	marker, _ := legacyKeychainEmptyMarkerPath()
	if marker == "" {
		return false
	}
	info, err := os.Lstat(marker)
	return err == nil && info.Mode().IsRegular()
}

func markLegacyKeychainEmpty() {
	marker, _ := legacyKeychainEmptyMarkerPath()
	if marker == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err == nil {
		if file, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
			_ = file.Close()
		}
	}
}

func legacyKeychainHasCredentials() bool {
	kr, err := legacyKeyringOpener()
	if err != nil {
		return false
	}
	names, err := keychainCredentialNames(kr)
	if err != nil {
		return false
	}
	if len(names) == 0 {
		markLegacyKeychainEmpty()
	}
	return len(names) > 0
}

func selectCredential(profile string, credentials []Credential) (Credential, bool) {
	name := strings.TrimSpace(profile)
	if name != "" {
		for _, cred := range credentials {
			if cred.Name == name {
				return cred, true
			}
		}
		return Credential{}, false
	}
	if len(credentials) == 1 {
		return credentials[0], true
	}
	return Credential{}, false
}

func maybeBackfillCredentialMetadata(cred Credential) {
	recordKeychainKeyFile(cred, false)
	if !cred.MetadataNeedsBackfill {
		return
	}
	if strings.TrimSpace(cred.PrivateKeyPEM) == "" {
		return
	}
	persistKeychainMetadata(cred)
}

func configFromCredential(cred Credential) *config.Config {
	return &config.Config{
		KeyID:          cred.KeyID,
		IssuerID:       cred.IssuerID,
		PrivateKeyPath: cred.PrivateKeyPath,
		PrivateKeyPEM:  cred.PrivateKeyPEM,
		KeyType:        normalizedStoredKeyType(cred.KeyType),
		DefaultKeyName: cred.Name,
	}
}

func getCredentialsFromConfig(profile string) (*config.Config, error) {
	cfg, err := config.Load()
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return nil, err
	}
	if cfg != nil {
		selected, selectErr := selectConfigCredential(cfg, profile)
		if selectErr == nil {
			return selected, nil
		}
		if hasAnyCredentials(cfg) {
			return nil, selectErr
		}
	}

	globalCfg, _, globalErr := loadGlobalConfigForCredentials()
	if globalErr != nil {
		if errors.Is(globalErr, config.ErrNotFound) {
			if errors.Is(err, config.ErrNotFound) {
				return nil, err
			}
			if profile != "" {
				return nil, fmt.Errorf("%w for profile %q", ErrProfileNotFound, profile)
			}
			return nil, ErrDefaultCredentialsNotFound
		}
		return nil, globalErr
	}
	// A default named by the active config also selects among global profiles.
	selection := profile
	if selection == "" && cfg != nil {
		selection = strings.TrimSpace(cfg.DefaultKeyName)
	}
	selected, selectErr := selectConfigCredential(globalCfg, selection)
	if selectErr != nil {
		if profile == "" && errors.Is(selectErr, ErrProfileNotFound) {
			return nil, ErrDefaultCredentialsNotFound
		}
		return nil, selectErr
	}
	return selected, nil
}
