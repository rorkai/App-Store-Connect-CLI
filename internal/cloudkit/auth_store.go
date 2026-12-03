package cloudkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/99designs/keyring"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/testguard"
)

const (
	// CredentialTypeManagement identifies a CloudKit Console management token.
	CredentialTypeManagement = "management"

	cloudKitKeyringService    = "asc"
	cloudKitKeyringItemPrefix = "asc:cloudkit-credential:"

	bypassKeychainEnv         = "ASC_BYPASS_KEYCHAIN"
	cloudKitBypassKeychainEnv = "ASC_CLOUDKIT_BYPASS_KEYCHAIN"

	envManagementToken  = "ASC_CLOUDKIT_MANAGEMENT_TOKEN"
	envCKToolManagement = "CLOUDKIT_MANAGEMENT_TOKEN"
)

// StoreResult reports where a CloudKit credential was stored.
type StoreResult struct {
	Target           string
	Path             string
	KeychainFallback bool
}

// StoredCredential describes a CloudKit credential without exposing secret material.
type StoredCredential struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	HasToken   bool   `json:"hasToken,omitempty"`
	Source     string `json:"source"`
	SourcePath string `json:"sourcePath,omitempty"`
}

type storedRecord struct {
	Name       string
	Type       string
	Token      string
	Source     string
	SourcePath string
}

type credentialPayload struct {
	Type  string `json:"type"`
	Token string `json:"token,omitempty"`
}

type credentialsNotFoundError struct {
	credType string
	profile  string
}

func (e credentialsNotFoundError) Error() string {
	switch {
	case strings.TrimSpace(e.profile) != "" && strings.TrimSpace(e.credType) != "":
		return fmt.Sprintf("%s: %s credentials not found for profile %q", ErrMissingCredentials.Error(), e.credType, e.profile)
	case strings.TrimSpace(e.profile) != "":
		return fmt.Sprintf("%s: credentials not found for profile %q", ErrMissingCredentials.Error(), e.profile)
	case strings.TrimSpace(e.credType) != "":
		return fmt.Sprintf("%s: no %s credentials configured", ErrMissingCredentials.Error(), e.credType)
	default:
		return ErrMissingCredentials.Error()
	}
}

func (e credentialsNotFoundError) Is(target error) bool {
	return target == ErrMissingCredentials || target == ErrCredentialsNotFound
}

var keyringOpener = defaultOpenKeyring

func defaultOpenKeyring() (keyring.Keyring, error) {
	return testguard.OpenKeyring(keyring.Config{
		ServiceName:              cloudKitKeyringService,
		KeychainTrustApplication: true,
	})
}

// SetKeyringOpenerForTesting replaces the keyring opener in tests.
func SetKeyringOpenerForTesting(fn func() (keyring.Keyring, error)) func() {
	previous := keyringOpener
	if fn == nil {
		keyringOpener = defaultOpenKeyring
	} else {
		keyringOpener = fn
	}
	return func() { keyringOpener = previous }
}

// NormalizeCredentialType canonicalizes a CloudKit credential type.
func NormalizeCredentialType(credType string) string {
	return strings.ToLower(strings.TrimSpace(credType))
}

// IsValidCredentialType reports whether credType is supported.
func IsValidCredentialType(credType string) bool {
	return NormalizeCredentialType(credType) == CredentialTypeManagement
}

// ShouldBypassKeychain reports whether keychain storage is disabled via
// ASC_BYPASS_KEYCHAIN or ASC_CLOUDKIT_BYPASS_KEYCHAIN.
func ShouldBypassKeychain() bool {
	for _, envVar := range []string{bypassKeychainEnv, cloudKitBypassKeychainEnv} {
		switch strings.ToLower(strings.TrimSpace(os.Getenv(envVar))) {
		case "1", "true", "yes", "y", "on":
			return true
		}
	}
	return false
}

// StoreManagementToken stores a CloudKit management token in the keychain, or
// in the user's global config.json when keychain is bypassed or unavailable.
func StoreManagementToken(name, token string, bypassKeychain bool) (StoreResult, error) {
	name = defaultNameIfEmpty(CredentialTypeManagement, name)
	token = strings.TrimSpace(token)
	if token == "" {
		return StoreResult{}, fmt.Errorf("token is required")
	}
	payload := credentialPayload{
		Type:  CredentialTypeManagement,
		Token: token,
	}
	if bypassKeychain || ShouldBypassKeychain() {
		path, err := config.Path()
		if err != nil {
			return StoreResult{}, err
		}
		if err := storeInConfigAt(name, payload, path); err != nil {
			return StoreResult{}, err
		}
		return StoreResult{Target: "config", Path: path}, nil
	}
	if err := storeInKeychain(name, payload); err == nil {
		_, _ = removeFromConfigIfPresent(CredentialTypeManagement, name)
		return StoreResult{Target: "keychain"}, nil
	} else if !errors.Is(err, keyring.ErrNoAvailImpl) {
		return StoreResult{}, err
	}
	path, err := config.Path()
	if err != nil {
		return StoreResult{}, err
	}
	if err := storeInConfigAt(name, payload, path); err != nil {
		return StoreResult{}, err
	}
	return StoreResult{Target: "config", Path: path, KeychainFallback: true}, nil
}

// GetManagementToken resolves the active management token and its source.
func GetManagementToken(profile string) (string, string, error) {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		if val := strings.TrimSpace(os.Getenv(envManagementToken)); val != "" {
			return val, envManagementToken, nil
		}
		if val := strings.TrimSpace(os.Getenv(envCKToolManagement)); val != "" {
			return val, envCKToolManagement, nil
		}
	}
	records, err := loadStoredRecords()
	if err != nil {
		return "", "", err
	}
	selected, ok := selectManagementRecord(profile, records)
	if !ok || strings.TrimSpace(selected.Token) == "" {
		return "", "", credentialsNotFoundError{credType: CredentialTypeManagement, profile: profile}
	}
	return selected.Token, selected.Source, nil
}

// ListCredentials returns stored CloudKit credentials without exposing tokens.
func ListCredentials() ([]StoredCredential, error) {
	records, err := loadStoredRecords()
	if err != nil {
		return nil, err
	}
	out := make([]StoredCredential, 0, len(records))
	for _, r := range records {
		out = append(out, StoredCredential{
			Name:       r.Name,
			Type:       r.Type,
			HasToken:   strings.TrimSpace(r.Token) != "",
			Source:     r.Source,
			SourcePath: r.SourcePath,
		})
	}
	return out, nil
}

// ActiveEnvStatusEntries returns non-secret status entries for active CloudKit env vars.
func ActiveEnvStatusEntries() []StoredCredential {
	var out []StoredCredential
	for _, envVar := range []string{envManagementToken, envCKToolManagement} {
		if strings.TrimSpace(os.Getenv(envVar)) != "" {
			out = append(out, StoredCredential{
				Name:     "env",
				Type:     CredentialTypeManagement,
				HasToken: true,
				Source:   "env:" + envVar,
			})
		}
	}
	return out
}

// RemoveCredential removes a single named CloudKit credential from keychain and config.
func RemoveCredential(credType, name string) error {
	credType = NormalizeCredentialType(credType)
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("credential name is required")
	}
	if credType != "" && !IsValidCredentialType(credType) {
		return fmt.Errorf("unsupported credential type %q", credType)
	}
	targetType := credType
	if targetType == "" {
		targetType = CredentialTypeManagement
	}
	removedKeychain, err := removeFromKeychain(targetType, name)
	if err != nil {
		return err
	}
	removedConfig, err := removeFromConfigIfPresent(targetType, name)
	if err != nil {
		return err
	}
	if !removedKeychain && !removedConfig {
		return credentialsNotFoundError{credType: credType, profile: name}
	}
	return nil
}

// RemoveCredentialsByType removes every stored CloudKit credential matching credType.
func RemoveCredentialsByType(credType string) (int, error) {
	credType = NormalizeCredentialType(credType)
	if !IsValidCredentialType(credType) {
		return 0, fmt.Errorf("unsupported credential type %q", credType)
	}
	removed := map[string]struct{}{}
	if !ShouldBypassKeychain() {
		kr, err := keyringOpener()
		if err == nil {
			keys, keyErr := kr.Keys()
			if keyErr != nil {
				return 0, keyErr
			}
			prefix := cloudKitKeyringItemPrefix + credType + ":"
			for _, k := range keys {
				if !strings.HasPrefix(k, prefix) {
					continue
				}
				if err := kr.Remove(k); err != nil && !errors.Is(err, keyring.ErrKeyNotFound) {
					return 0, err
				}
				removed[strings.TrimPrefix(k, prefix)] = struct{}{}
			}
		} else if !errors.Is(err, keyring.ErrNoAvailImpl) {
			return 0, err
		}
	}
	configNames, err := removeTypeFromConfig(credType)
	if err != nil {
		return 0, err
	}
	for _, n := range configNames {
		removed[n] = struct{}{}
	}
	if len(removed) == 0 {
		return 0, credentialsNotFoundError{credType: credType}
	}
	return len(removed), nil
}

// RemoveAllCredentials removes all stored CloudKit credentials from keychain and config.
func RemoveAllCredentials() error {
	if !ShouldBypassKeychain() {
		kr, err := keyringOpener()
		if err == nil {
			keys, keyErr := kr.Keys()
			if keyErr != nil {
				return keyErr
			}
			for _, k := range keys {
				if !strings.HasPrefix(k, cloudKitKeyringItemPrefix) {
					continue
				}
				if err := kr.Remove(k); err != nil && !errors.Is(err, keyring.ErrKeyNotFound) {
					return err
				}
			}
		} else if !errors.Is(err, keyring.ErrNoAvailImpl) {
			return err
		}
	}
	path, err := config.Path()
	if err != nil {
		return err
	}
	cfg, err := config.LoadAt(path)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return nil
		}
		return err
	}
	if len(cfg.CloudKit.Keys) == 0 {
		return nil
	}
	cfg.CloudKit.Keys = nil
	return config.SaveAt(path, cfg)
}

func defaultNameIfEmpty(credType, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return credType
	}
	return name
}

func keyringKey(credType, name string) string {
	return cloudKitKeyringItemPrefix + credType + ":" + name
}

func storeInKeychain(name string, payload credentialPayload) error {
	kr, err := keyringOpener()
	if err != nil {
		return err
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return kr.Set(keyring.Item{
		Key:   keyringKey(payload.Type, name),
		Data:  data,
		Label: fmt.Sprintf("ASC CloudKit %s (%s)", payload.Type, name),
	})
}

func removeFromKeychain(credType, name string) (bool, error) {
	if ShouldBypassKeychain() {
		return false, nil
	}
	kr, err := keyringOpener()
	if err != nil {
		if errors.Is(err, keyring.ErrNoAvailImpl) {
			return false, nil
		}
		return false, err
	}
	err = kr.Remove(keyringKey(credType, name))
	if errors.Is(err, keyring.ErrKeyNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func storeInConfigAt(name string, payload credentialPayload, path string) error {
	cfg, err := config.LoadAt(path)
	if err != nil {
		if !errors.Is(err, config.ErrNotFound) {
			return err
		}
		cfg = &config.Config{}
	}
	entry := config.CloudKitCredential{
		Name:  name,
		Type:  payload.Type,
		Token: payload.Token,
	}
	replaced := false
	for i, existing := range cfg.CloudKit.Keys {
		if strings.TrimSpace(existing.Name) == name && NormalizeCredentialType(existing.Type) == payload.Type {
			cfg.CloudKit.Keys[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		cfg.CloudKit.Keys = append(cfg.CloudKit.Keys, entry)
	}
	return config.SaveAt(path, cfg)
}

func removeFromConfigIfPresent(credType, name string) (bool, error) {
	path, err := config.Path()
	if err != nil {
		return false, err
	}
	cfg, err := config.LoadAt(path)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	kept := make([]config.CloudKitCredential, 0, len(cfg.CloudKit.Keys))
	removed := false
	for _, k := range cfg.CloudKit.Keys {
		if strings.TrimSpace(k.Name) == name && NormalizeCredentialType(k.Type) == credType {
			removed = true
			continue
		}
		kept = append(kept, k)
	}
	if !removed {
		return false, nil
	}
	cfg.CloudKit.Keys = kept
	return true, config.SaveAt(path, cfg)
}

func removeTypeFromConfig(credType string) ([]string, error) {
	path, err := config.Path()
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
	kept := make([]config.CloudKitCredential, 0, len(cfg.CloudKit.Keys))
	var removedNames []string
	for _, k := range cfg.CloudKit.Keys {
		if NormalizeCredentialType(k.Type) == credType {
			removedNames = append(removedNames, strings.TrimSpace(k.Name))
			continue
		}
		kept = append(kept, k)
	}
	if len(removedNames) == 0 {
		return nil, nil
	}
	cfg.CloudKit.Keys = kept
	return removedNames, config.SaveAt(path, cfg)
}

func loadStoredRecords() ([]storedRecord, error) {
	byKey := make(map[string]storedRecord)

	path, err := config.Path()
	if err == nil {
		cfg, cfgErr := config.LoadAt(path)
		if cfgErr != nil && !errors.Is(cfgErr, config.ErrNotFound) {
			return nil, cfgErr
		}
		if cfg != nil {
			for _, k := range cfg.CloudKit.Keys {
				name := strings.TrimSpace(k.Name)
				credType := NormalizeCredentialType(k.Type)
				if name == "" || !IsValidCredentialType(credType) {
					continue
				}
				byKey[credType+":"+name] = storedRecord{
					Name:       name,
					Type:       credType,
					Token:      strings.TrimSpace(k.Token),
					Source:     "config",
					SourcePath: path,
				}
			}
		}
	}

	if !ShouldBypassKeychain() {
		kr, krErr := keyringOpener()
		if krErr == nil {
			keys, keyErr := kr.Keys()
			if keyErr != nil {
				return nil, keyErr
			}
			for _, k := range keys {
				if !strings.HasPrefix(k, cloudKitKeyringItemPrefix) {
					continue
				}
				rest := strings.TrimPrefix(k, cloudKitKeyringItemPrefix)
				credType, name, ok := strings.Cut(rest, ":")
				if !ok || strings.TrimSpace(name) == "" || !IsValidCredentialType(credType) {
					continue
				}
				item, getErr := kr.Get(k)
				if getErr != nil {
					if errors.Is(getErr, keyring.ErrKeyNotFound) {
						continue
					}
					return nil, getErr
				}
				var payload credentialPayload
				if err := json.Unmarshal(item.Data, &payload); err != nil {
					continue
				}
				byKey[credType+":"+name] = storedRecord{
					Name:   name,
					Type:   credType,
					Token:  strings.TrimSpace(payload.Token),
					Source: "keychain",
				}
			}
		} else if !errors.Is(krErr, keyring.ErrNoAvailImpl) {
			return nil, krErr
		}
	}

	records := make([]storedRecord, 0, len(byKey))
	for _, r := range byKey {
		records = append(records, r)
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Type != records[j].Type {
			return records[i].Type < records[j].Type
		}
		return records[i].Name < records[j].Name
	})
	return records, nil
}

func selectManagementRecord(profile string, records []storedRecord) (storedRecord, bool) {
	var matching []storedRecord
	for _, r := range records {
		if r.Type == CredentialTypeManagement {
			matching = append(matching, r)
		}
	}
	if len(matching) == 0 {
		return storedRecord{}, false
	}
	if profile != "" {
		for _, r := range matching {
			if r.Name == profile {
				return r, true
			}
		}
		return storedRecord{}, false
	}
	for _, r := range matching {
		if r.Name == CredentialTypeManagement {
			return r, true
		}
	}
	if len(matching) == 1 {
		return matching[0], true
	}
	return storedRecord{}, false
}
