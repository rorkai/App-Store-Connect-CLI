package appleads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/99designs/keyring"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/testguard"
)

const (
	adsKeyringService       = "asc"
	adsKeyringItemPrefix    = "asc:ads-credential:"
	adsKeyringMetadataID    = "asc:ads-metadata:"
	adsBypassKeychainEnvVar = "ASC_ADS_BYPASS_KEYCHAIN"
)

// ErrDefaultCredentialsNotFound reports that no default Apple Ads credential
// is stored in the keychain or configuration.
var ErrDefaultCredentialsNotFound = errors.New("default credentials not found")

// ErrProfileNotFound reports that a named Apple Ads credential profile is not
// stored in the keychain or configuration.
var ErrProfileNotFound = errors.New("apple ads profile not found")

// ErrMissingCredentials marks a command that has no usable Apple Ads
// credential source. The CLI maps it to the authentication exit code.
var ErrMissingCredentials = errors.New("missing apple ads credentials")

// unusableCredentialsError reports credentials the client cannot sign requests
// with as missing credentials, keeping err's message and cause.
type unusableCredentialsError struct{ err error }

func (e unusableCredentialsError) Error() string   { return e.err.Error() }
func (e unusableCredentialsError) Unwrap() []error { return []error{e.err, ErrMissingCredentials} }

type profileNotFoundError struct {
	profile string
}

func (e profileNotFoundError) Error() string {
	return fmt.Sprintf("credentials not found for profile %q", e.profile)
}

func (e profileNotFoundError) Is(target error) bool {
	return target == ErrProfileNotFound
}

// StoredCredential is an Apple Ads credential with storage metadata.
type StoredCredential struct {
	Credentials
	Name       string
	IsDefault  bool
	Source     string
	SourcePath string
}

type credentialPayload struct {
	ClientID       string `json:"client_id"`
	TeamID         string `json:"team_id"`
	KeyID          string `json:"key_id"`
	PrivateKeyPath string `json:"private_key_path"`
	PrivateKeyPEM  string `json:"private_key_pem,omitempty"`
	OrgID          string `json:"org_id,omitempty"`
	AdAccountID    string `json:"ad_account_id,omitempty"`
}

// ShouldBypassKeychain reports whether Apple Ads keychain usage is disabled.
func ShouldBypassKeychain() bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(adsBypassKeychainEnvVar)))
	switch value {
	case "1", "true", "yes", "y", "on":
		return true
	default:
		return false
	}
}

// StoreCredentials stores Apple Ads credentials in keychain when available.
func StoreCredentials(name string, credentials Credentials) error {
	name = strings.TrimSpace(name)
	payload, err := payloadFromCredentials(credentials, true)
	if err != nil {
		return err
	}
	if !ShouldBypassKeychain() {
		if err := storeInKeychain(name, payload); err == nil {
			// Removing the last local profile would make adsConfigPath select
			// the global config, so both changes use the path found first.
			path, err := adsConfigPath()
			if err == nil {
				// A config copy that stays would be used instead of the new key.
				err = removeFromConfigIfPresent(path, name)
				if err == nil || errors.Is(err, config.ErrNotFound) || errors.Is(err, keyring.ErrKeyNotFound) {
					err = saveDefaultName(path, name, payload.OrgID, payload.AdAccountID)
				}
			}
			if err != nil {
				_, kept, _ := findCredentialInConfig(name)
				return &auth.DefaultProfileSaveError{Name: name, Err: err, ConfigEntryKept: kept}
			}
			return nil
		} else if !isKeyringUnavailable(err) {
			return err
		}
	}
	return StoreCredentialsConfig(name, credentials)
}

// StoreCredentialsConfig stores Apple Ads credentials in the active config file.
func StoreCredentialsConfig(name string, credentials Credentials) error {
	path, err := adsConfigPath()
	if err != nil {
		return err
	}
	return StoreCredentialsConfigAt(name, credentials, path)
}

// StoreCredentialsConfigAt stores Apple Ads credentials in a specific config file.
func StoreCredentialsConfigAt(name string, credentials Credentials, path string) error {
	payload, err := payloadFromCredentials(credentials, false)
	if err != nil {
		return err
	}
	return storeInConfigAt(name, payload, path)
}

func payloadFromCredentials(credentials Credentials, includePEM bool) (credentialPayload, error) {
	if err := ValidateOrgID(credentials.OrgID); err != nil {
		return credentialPayload{}, err
	}
	if err := ValidateAdAccountID(credentials.AdAccountID); err != nil {
		return credentialPayload{}, err
	}
	payload := credentialPayload{
		ClientID:       strings.TrimSpace(credentials.ClientID),
		TeamID:         strings.TrimSpace(credentials.TeamID),
		KeyID:          strings.TrimSpace(credentials.KeyID),
		PrivateKeyPath: strings.TrimSpace(credentials.PrivateKeyPath),
		OrgID:          strings.TrimSpace(credentials.OrgID),
		AdAccountID:    strings.TrimSpace(credentials.AdAccountID),
	}
	if payload.PrivateKeyPath != "" && !filepath.IsAbs(payload.PrivateKeyPath) {
		absPath, err := filepath.Abs(payload.PrivateKeyPath)
		if err != nil {
			return payload, fmt.Errorf("resolve private key path: %w", err)
		}
		payload.PrivateKeyPath = absPath
	}
	if includePEM && strings.TrimSpace(credentials.PrivateKeyPEM) != "" {
		payload.PrivateKeyPEM = strings.TrimSpace(credentials.PrivateKeyPEM)
	} else if includePEM && payload.PrivateKeyPath != "" {
		if data, err := os.ReadFile(payload.PrivateKeyPath); err == nil {
			payload.PrivateKeyPEM = string(data)
		}
	}
	if payload.ClientID == "" {
		return payload, fmt.Errorf("client ID is required")
	}
	if payload.TeamID == "" {
		return payload, fmt.Errorf("team ID is required")
	}
	if payload.KeyID == "" {
		return payload, fmt.Errorf("key ID is required")
	}
	if payload.PrivateKeyPath == "" && payload.PrivateKeyPEM == "" {
		return payload, fmt.Errorf("private key is required")
	}
	return payload, nil
}

// GetCredentialsWithSource resolves Apple Ads credentials by profile.
func GetCredentialsWithSource(profile string) (Credentials, string, error) {
	if strings.TrimSpace(profile) != "" {
		if selected, ok, err := findCredentialInConfig(profile); err != nil {
			return Credentials{}, "", err
		} else if ok {
			return selected.Credentials, "config", nil
		}
	} else if selected, ok, err := findDefaultCredentialInConfig(); err != nil {
		return Credentials{}, "", err
	} else if ok {
		return selected.Credentials, "config", nil
	}
	if strings.TrimSpace(profile) == "" {
		// Commands use the profile that auth status marks as the default.
		stored, err := ListCredentials()
		if err != nil {
			return Credentials{}, "", err
		}
		if selected, ok := selectCredential("", stored); ok {
			return selected.Credentials, selected.Source, nil
		}
		if len(stored) > 0 {
			return Credentials{}, "", noDefaultAmongError(stored)
		}
	} else if !ShouldBypassKeychain() {
		credentials, err := listFromKeychain()
		if err == nil {
			if selected, ok := selectCredential(profile, credentials); ok {
				return selected.Credentials, "keychain", nil
			}
			return Credentials{}, "", profileNotFoundError{profile: profile}
		} else if !isKeyringUnavailable(err) {
			return Credentials{}, "", err
		}
	}
	selected, err := getCredentialFromConfig(profile)
	if err != nil {
		return Credentials{}, "", err
	}
	return selected.Credentials, "config", nil
}

// noDefaultAmongError reports stored profiles of which none is the default.
func noDefaultAmongError(stored []StoredCredential) error {
	names := make([]string, 0, len(stored))
	for _, cred := range stored {
		names = append(names, strconv.Quote(cred.Name))
	}
	slices.Sort(names)
	return fmt.Errorf("%w; choose a stored profile (%s) with 'asc ads auth switch --name NAME'", ErrDefaultCredentialsNotFound, strings.Join(names, ", "))
}

// ListCredentials lists Apple Ads credentials. A profile stored in both places
// is listed from the config, which is the one GetCredentialsWithSource returns.
func ListCredentials() ([]StoredCredential, error) {
	var keychainCreds []StoredCredential
	var keychainErr error
	if !ShouldBypassKeychain() {
		keychainCreds, keychainErr = listFromKeychain()
		if keychainErr != nil && !isKeyringUnavailable(keychainErr) {
			return nil, keychainErr
		}
	}
	// Commands read the config before the keychain, so a config that cannot be
	// read stops them even when the keychain holds a profile.
	configCreds, configErr := listFromConfig()
	if configErr != nil && !errors.Is(configErr, config.ErrNotFound) {
		return nil, configErr
	}
	if keychainErr != nil || ShouldBypassKeychain() {
		return normalizeDefaults(configCreds), nil
	}
	return normalizeDefaults(mergeCredentials(configCreds, keychainCreds)), nil
}

// RemoveCredentials removes one Apple Ads credential.
func RemoveCredentials(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("credential name is required")
	}
	removed := false
	var keychainErr error
	if !ShouldBypassKeychain() {
		keychainErr = removeFromKeychain(name)
		if keychainErr == nil {
			removed = true
		}
	}
	path, configErr := adsConfigPath()
	if configErr == nil {
		configErr = removeFromConfigIfPresent(path, name)
	}
	if configErr == nil {
		removed = true
	}
	if keychainErr != nil && !isKeyringUnavailable(keychainErr) && !errors.Is(keychainErr, keyring.ErrKeyNotFound) {
		return keychainErr
	}
	if configErr != nil && !errors.Is(configErr, config.ErrNotFound) && !errors.Is(configErr, keyring.ErrKeyNotFound) {
		return configErr
	}
	if !removed {
		return keyring.ErrKeyNotFound
	}
	return clearDefaultNameIf(path, name)
}

// SetDefaultCredentials switches the default Apple Ads profile.
func SetDefaultCredentials(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("credential name is required")
	}
	credentials, err := ListCredentials()
	if err != nil {
		return err
	}
	for _, cred := range credentials {
		if cred.Name == name {
			path, err := adsConfigPath()
			if err != nil {
				return err
			}
			return saveDefaultName(path, name, cred.OrgID, cred.AdAccountID)
		}
	}
	return fmt.Errorf("credentials not found for profile %q", name)
}

// RemoveAllCredentials removes all Apple Ads credentials.
func RemoveAllCredentials(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	configErr := clearConfigCredentials(ctx)
	if ShouldBypassKeychain() || (configErr != nil && ctx.Err() != nil) {
		return configErr
	}
	keychainErr := removeAllFromKeychain()
	if keychainErr != nil && !isKeyringUnavailable(keychainErr) {
		return keychainErr
	}
	return configErr
}

func keyringConfig() keyring.Config {
	return keyring.Config{
		ServiceName:                    adsKeyringService,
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
}

var openKeyring = func() (keyring.Keyring, error) {
	return testguard.OpenKeyring(keyringConfig())
}

func storeInKeychain(name string, payload credentialPayload) error {
	kr, err := openKeyring()
	if err != nil {
		return err
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return auth.WrapKeychainInteractionError(kr.Set(keyring.Item{
		Key:         keyringKey(name),
		Data:        data,
		Label:       "ASC Apple Ads API Key (" + name + ")",
		Description: metadataDescription(payload),
	}), "asc ads auth status", adsBypassKeychainEnvVar)
}

func listFromKeychain() ([]StoredCredential, error) {
	kr, err := openKeyring()
	if err != nil {
		if isKeyringUnavailable(err) {
			return nil, err
		}
		return nil, keychainReadError(err)
	}
	keys, err := kr.Keys()
	if err != nil {
		return nil, keychainReadError(err)
	}
	credentials := []StoredCredential{}
	for _, key := range keys {
		if !strings.HasPrefix(key, adsKeyringItemPrefix) {
			continue
		}
		item, err := kr.Get(key)
		if err != nil {
			return nil, keychainReadError(err)
		}
		var payload credentialPayload
		if err := json.Unmarshal(item.Data, &payload); err != nil {
			return nil, fmt.Errorf("invalid keychain entry %q: %w", key, err)
		}
		name := strings.TrimPrefix(key, adsKeyringItemPrefix)
		credentials = append(credentials, storedFromPayload(name, payload, "keychain", "system keychain"))
	}
	return credentials, nil
}

type keychainReadFailure struct{ err error }

func (e keychainReadFailure) Error() string { return e.err.Error() }

func (e keychainReadFailure) Unwrap() error { return e.err }

func (e keychainReadFailure) Is(target error) bool { return target == auth.ErrKeychainReadFailed }

// keychainReadError marks a failed keychain read with auth.ErrKeychainReadFailed
// and names the approval command, or the bypass when approval cannot help.
func keychainReadError(err error) error {
	wrapped := auth.WrapKeychainAccessError(err, "asc ads auth status", adsBypassKeychainEnvVar)
	if !errors.Is(wrapped, auth.ErrKeychainAccessDenied) && !errors.Is(wrapped, auth.ErrKeychainInteractionNotAllowed) {
		wrapped = fmt.Errorf("cannot read Apple Ads credentials from the system keychain; set %s=1 to use config-file or ASC_ADS_* environment credentials: %w", adsBypassKeychainEnvVar, err)
	}
	return keychainReadFailure{wrapped}
}

func removeFromKeychain(name string) error {
	kr, err := openKeyring()
	if err != nil {
		return err
	}
	return kr.Remove(keyringKey(name))
}

func removeAllFromKeychain() error {
	kr, err := openKeyring()
	if err != nil {
		return err
	}
	keys, err := kr.Keys()
	if err != nil {
		return err
	}
	for _, key := range keys {
		if strings.HasPrefix(key, adsKeyringItemPrefix) {
			if err := kr.Remove(key); err != nil && !errors.Is(err, keyring.ErrKeyNotFound) {
				return err
			}
		}
	}
	return nil
}

func keyringKey(name string) string {
	return adsKeyringItemPrefix + strings.TrimSpace(name)
}

func metadataDescription(payload credentialPayload) string {
	data, err := json.Marshal(config.AdsKeychainMetadata{
		ClientID:    strings.TrimSpace(payload.ClientID),
		TeamID:      strings.TrimSpace(payload.TeamID),
		KeyID:       strings.TrimSpace(payload.KeyID),
		OrgID:       strings.TrimSpace(payload.OrgID),
		AdAccountID: strings.TrimSpace(payload.AdAccountID),
		ModifiedAt:  time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return ""
	}
	return adsKeyringMetadataID + string(data)
}

func isKeyringUnavailable(err error) bool {
	return errors.Is(err, keyring.ErrNoAvailImpl)
}

func storeInConfigAt(name string, payload credentialPayload, path string) error {
	name = strings.TrimSpace(name)
	replacement := config.AdsCredential{
		Name:           name,
		ClientID:       payload.ClientID,
		TeamID:         payload.TeamID,
		KeyID:          payload.KeyID,
		PrivateKeyPath: payload.PrivateKeyPath,
		OrgID:          payload.OrgID,
		AdAccountID:    payload.AdAccountID,
	}
	return config.UpdateAt(context.Background(), path, func(cfg *config.Config, _ bool) error {
		replaced := false
		for i := range cfg.Ads.Keys {
			if cfg.Ads.Keys[i].Name == name {
				cfg.Ads.Keys[i] = replacement
				replaced = true
				break
			}
		}
		if !replaced {
			cfg.Ads.Keys = append(cfg.Ads.Keys, replacement)
		}
		cfg.Ads.DefaultKeyName = name
		cfg.Ads.OrgID = payload.OrgID
		cfg.Ads.AdAccountID = payload.AdAccountID
		return nil
	})
}

func removeFromConfigIfPresent(path, name string) error {
	return config.UpdateAt(context.Background(), path, func(cfg *config.Config, exists bool) error {
		if !exists {
			return config.ErrNotFound
		}
		filtered := cfg.Ads.Keys[:0]
		removed := false
		for _, cred := range cfg.Ads.Keys {
			if cred.Name == name {
				removed = true
				continue
			}
			filtered = append(filtered, cred)
		}
		if !removed {
			return keyring.ErrKeyNotFound
		}
		cfg.Ads.Keys = filtered
		if cfg.Ads.DefaultKeyName == name {
			cfg.Ads.DefaultKeyName = ""
			cfg.Ads.OrgID = ""
			cfg.Ads.AdAccountID = ""
		}
		return nil
	})
}

func clearConfigCredentials(ctx context.Context) error {
	path, err := adsConfigPath()
	if err != nil {
		return err
	}
	return config.UpdateAt(ctx, path, func(cfg *config.Config, _ bool) error {
		cfg.Ads.DefaultKeyName = ""
		cfg.Ads.Keys = nil
		cfg.Ads.KeychainMetadata = nil
		cfg.Ads.OrgID = ""
		cfg.Ads.AdAccountID = ""
		return nil
	})
}

func saveDefaultName(path, name, orgID, adAccountID string) error {
	return config.UpdateAt(context.Background(), path, func(cfg *config.Config, _ bool) error {
		cfg.Ads.DefaultKeyName = strings.TrimSpace(name)
		cfg.Ads.OrgID = strings.TrimSpace(orgID)
		cfg.Ads.AdAccountID = strings.TrimSpace(adAccountID)
		return nil
	})
}

func clearDefaultNameIf(path, name string) error {
	return config.UpdateAt(context.Background(), path, func(cfg *config.Config, _ bool) error {
		if cfg.Ads.DefaultKeyName == name {
			cfg.Ads.DefaultKeyName = ""
			cfg.Ads.OrgID = ""
			cfg.Ads.AdAccountID = ""
		}
		return nil
	})
}

func listFromConfig() ([]StoredCredential, error) {
	cfg, path, err := loadConfigWithPath()
	if err != nil {
		return nil, err
	}
	return storedCredentialsFromConfig(cfg, path), nil
}

func findCredentialInConfig(profile string) (StoredCredential, bool, error) {
	credentials, err := listFromConfig()
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			err = nil
		}
		return StoredCredential{}, false, err
	}
	selected, ok := selectCredential(profile, credentials)
	return selected, ok, nil
}

func findDefaultCredentialInConfig() (StoredCredential, bool, error) {
	cfg, path, err := loadConfigWithPath()
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			err = nil
		}
		return StoredCredential{}, false, err
	}
	defaultName := strings.TrimSpace(cfg.Ads.DefaultKeyName)
	if defaultName == "" {
		return StoredCredential{}, false, nil
	}
	selected, ok := selectCredential(defaultName, storedCredentialsFromConfig(cfg, path))
	return selected, ok, nil
}

func storedCredentialsFromConfig(cfg *config.Config, path string) []StoredCredential {
	credentials := make([]StoredCredential, 0, len(cfg.Ads.Keys))
	for _, cred := range cfg.Ads.Keys {
		payload := credentialPayload{
			ClientID:       cred.ClientID,
			TeamID:         cred.TeamID,
			KeyID:          cred.KeyID,
			PrivateKeyPath: cred.PrivateKeyPath,
			// A named profile owns its context. Root Ads context is only a
			// standalone fallback for profile-less authentication.
			OrgID:       cred.OrgID,
			AdAccountID: cred.AdAccountID,
		}
		credentials = append(credentials, storedFromPayload(cred.Name, payload, "config", path))
	}
	return credentials
}

func getCredentialFromConfig(profile string) (StoredCredential, error) {
	credentials, err := listFromConfig()
	if err != nil {
		return StoredCredential{}, err
	}
	if selected, ok := selectCredential(profile, credentials); ok {
		return selected, nil
	}
	if strings.TrimSpace(profile) != "" {
		return StoredCredential{}, profileNotFoundError{profile: profile}
	}
	return StoredCredential{}, ErrDefaultCredentialsNotFound
}

func loadConfigWithPath() (*config.Config, string, error) {
	path, err := adsConfigPath()
	if err != nil {
		return nil, "", err
	}
	cfg, err := config.LoadAt(path)
	if err != nil {
		return nil, "", err
	}
	return cfg, path, nil
}

// ConfigStorePath returns the config file that storing Apple Ads credentials
// without an explicit path updates.
func ConfigStorePath() (string, error) {
	return adsConfigPath()
}

// adsConfigPath returns the config that holds Apple Ads credentials: the active
// config when it selects Apple Ads credentials, otherwise the config
// DefaultWritePath chooses, so a repo config without them neither hides nor
// receives the global ones.
func adsConfigPath() (string, error) {
	path, err := config.Path()
	if err != nil {
		return "", err
	}
	cfg, err := config.LoadAt(path)
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return "", err
	}
	if cfg != nil && (strings.TrimSpace(cfg.Ads.DefaultKeyName) != "" || len(cfg.Ads.Keys) > 0) {
		return path, nil
	}
	return config.DefaultWritePath()
}

func selectCredential(profile string, credentials []StoredCredential) (StoredCredential, bool) {
	profile = strings.TrimSpace(profile)
	if profile != "" {
		for _, cred := range credentials {
			if cred.Name == profile {
				return cred, true
			}
		}
		return StoredCredential{}, false
	}
	for _, cred := range normalizeDefaults(credentials) {
		if cred.IsDefault {
			return cred, true
		}
	}
	return StoredCredential{}, false
}

func storedFromPayload(name string, payload credentialPayload, source, sourcePath string) StoredCredential {
	credentials := Credentials{
		ClientID:       payload.ClientID,
		TeamID:         payload.TeamID,
		KeyID:          payload.KeyID,
		PrivateKeyPath: payload.PrivateKeyPath,
		PrivateKeyPEM:  payload.PrivateKeyPEM,
		OrgID:          payload.OrgID,
		AdAccountID:    payload.AdAccountID,
		Profile:        name,
	}
	return StoredCredential{
		Credentials: credentials,
		Name:        name,
		Source:      source,
		SourcePath:  sourcePath,
	}
}

func normalizeDefaults(credentials []StoredCredential) []StoredCredential {
	if len(credentials) == 0 {
		return credentials
	}
	cfg, _, err := loadConfigWithPath()
	defaultName := ""
	if err == nil {
		defaultName = strings.TrimSpace(cfg.Ads.DefaultKeyName)
	}
	for i := range credentials {
		credentials[i].IsDefault = false
	}
	if defaultName != "" {
		for i := range credentials {
			if credentials[i].Name == defaultName {
				credentials[i].IsDefault = true
				return credentials
			}
		}
		// The chosen default is missing. Another profile may belong to another
		// ad account, so none takes its place.
		return credentials
	}
	if len(credentials) == 1 {
		credentials[0].IsDefault = true
	}
	return credentials
}

func mergeCredentials(primary, secondary []StoredCredential) []StoredCredential {
	seen := map[string]struct{}{}
	merged := make([]StoredCredential, 0, len(primary)+len(secondary))
	for _, cred := range primary {
		seen[cred.Name] = struct{}{}
		merged = append(merged, cred)
	}
	for _, cred := range secondary {
		if _, ok := seen[cred.Name]; !ok {
			merged = append(merged, cred)
		}
	}
	return merged
}
