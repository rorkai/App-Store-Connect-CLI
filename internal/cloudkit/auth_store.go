package cloudkit

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/99designs/keyring"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/testguard"
)

const (
	// CredentialTypeManagement identifies a CloudKit Console management token.
	CredentialTypeManagement = "management"
	// CredentialTypeUser identifies a CloudKit Console user token.
	CredentialTypeUser = "user"
	// CredentialTypeServerKey identifies a CloudKit Server-to-Server ECDSA key.
	CredentialTypeServerKey = "server-key"

	cloudKitKeyringService    = "asc"
	cloudKitKeyringItemPrefix = "asc:cloudkit-credential:"

	bypassKeychainEnv         = "ASC_BYPASS_KEYCHAIN"
	cloudKitBypassKeychainEnv = "ASC_CLOUDKIT_BYPASS_KEYCHAIN"

	envManagementToken    = "ASC_CLOUDKIT_MANAGEMENT_TOKEN"
	envCKToolManagement   = "CLOUDKIT_MANAGEMENT_TOKEN"
	envUserToken          = "ASC_CLOUDKIT_USER_TOKEN"
	envCKToolUser         = "CLOUDKIT_USER_TOKEN"
	envServerKeyID        = "ASC_CLOUDKIT_KEY_ID"
	envServerPrivateKey   = "ASC_CLOUDKIT_PRIVATE_KEY"
	envServerPrivateKeyB6 = "ASC_CLOUDKIT_PRIVATE_KEY_B64"
	envServerKeyPath      = "ASC_CLOUDKIT_PRIVATE_KEY_PATH"
)

// StoredCredential describes a CloudKit credential without exposing secret material.
type StoredCredential struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	KeyID          string `json:"keyId,omitempty"`
	PrivateKeyPath string `json:"privateKeyPath,omitempty"`
	HasToken       bool   `json:"hasToken,omitempty"`
	HasPrivateKey  bool   `json:"hasPrivateKey,omitempty"`
	IsDefault      bool   `json:"default"`
	Source         string `json:"source"`
	SourcePath     string `json:"sourcePath,omitempty"`
}

type storedRecord struct {
	Name           string
	Type           string
	KeyID          string
	PrivateKeyPath string
	PrivateKeyPEM  string
	Token          string
	Source         string
	SourcePath     string
	IsDefault      bool
}

type credentialPayload struct {
	Type           string `json:"type"`
	KeyID          string `json:"key_id,omitempty"`
	PrivateKeyPath string `json:"private_key_path,omitempty"`
	PrivateKeyPEM  string `json:"private_key_pem,omitempty"`
	Token          string `json:"token,omitempty"`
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

// IsValidCredentialType reports whether credType is a supported CloudKit auth type.
func IsValidCredentialType(credType string) bool {
	switch NormalizeCredentialType(credType) {
	case CredentialTypeManagement, CredentialTypeUser, CredentialTypeServerKey:
		return true
	default:
		return false
	}
}

// NormalizeCredentialType canonicalizes a CloudKit credential type.
func NormalizeCredentialType(credType string) string {
	return strings.ToLower(strings.TrimSpace(credType))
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

// StoreToken stores a CloudKit management or user token in the keychain, or
// falls back to config.json when keychain is bypassed or unavailable.
func StoreToken(credType, name, token string, bypassKeychain, local bool) error {
	credType = NormalizeCredentialType(credType)
	if credType != CredentialTypeManagement && credType != CredentialTypeUser {
		return fmt.Errorf("token storage requires --type management or user")
	}
	name = defaultNameIfEmpty(credType, name)
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("token is required")
	}
	payload := credentialPayload{
		Type:  credType,
		Token: token,
	}
	if bypassKeychain || ShouldBypassKeychain() {
		path, err := writeTargetPath(local)
		if err != nil {
			return err
		}
		return storeInConfigAt(name, payload, path, false)
	}
	if err := storeInKeychain(name, payload); err == nil {
		_, _ = removeFromConfigIfPresent(credType, name)
		return nil
	} else if !isKeyringUnavailable(err) {
		return err
	}
	path, err := writeTargetPath(local)
	if err != nil {
		return err
	}
	return storeInConfigAt(name, payload, path, false)
}

// StoreServerKey stores a CloudKit Server-to-Server ECDSA key in the keychain
// (including PEM bytes) or config.json when bypassed.
func StoreServerKey(name string, creds ServerKeyCredentials, bypassKeychain, local bool) error {
	name = defaultNameIfEmpty(CredentialTypeServerKey, name)
	creds = normalizeServerKeyCredentials(creds)
	if creds.KeyID == "" {
		return fmt.Errorf("key ID is required")
	}
	if creds.PrivateKeyPath == "" && creds.PrivateKeyPEM == "" {
		return fmt.Errorf("private key is required")
	}
	payload := credentialPayload{
		Type:           CredentialTypeServerKey,
		KeyID:          creds.KeyID,
		PrivateKeyPath: creds.PrivateKeyPath,
		PrivateKeyPEM:  creds.PrivateKeyPEM,
	}
	if !bypassKeychain && !ShouldBypassKeychain() {
		if payload.PrivateKeyPEM == "" && payload.PrivateKeyPath != "" {
			data, err := auth.ReadValidatedKeyFile(payload.PrivateKeyPath)
			if err != nil {
				return fmt.Errorf("read private key for keychain storage: %w", err)
			}
			payload.PrivateKeyPEM = string(data)
		}
		if err := storeInKeychain(name, payload); err == nil {
			_, _ = removeFromConfigIfPresent(CredentialTypeServerKey, name)
			return saveDefaultServerKeyName(name)
		} else if !isKeyringUnavailable(err) {
			return err
		}
	}
	payload.PrivateKeyPEM = ""
	path, err := writeTargetPath(local)
	if err != nil {
		return err
	}
	return storeInConfigAt(name, payload, path, true)
}

func writeTargetPath(local bool) (string, error) {
	if local {
		return config.LocalPath()
	}
	return cloudKitConfigPath()
}

// GetManagementToken resolves the active management token and its source.
func GetManagementToken(profile string) (string, string, error) {
	return resolveToken(CredentialTypeManagement, profile, envManagementToken, envCKToolManagement)
}

// GetUserToken resolves the active user token and its source.
func GetUserToken(profile string) (string, string, error) {
	return resolveToken(CredentialTypeUser, profile, envUserToken, envCKToolUser)
}

func resolveTokenFromEnv(primaryEnv, secondaryEnv string) (string, string, bool) {
	if val := strings.TrimSpace(os.Getenv(primaryEnv)); val != "" {
		return val, primaryEnv, true
	}
	if val := strings.TrimSpace(os.Getenv(secondaryEnv)); val != "" {
		return val, secondaryEnv, true
	}
	return "", "", false
}

func resolveToken(credType, profile, primaryEnv, secondaryEnv string) (string, string, error) {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		if val, src, ok := resolveTokenFromEnv(primaryEnv, secondaryEnv); ok {
			return val, src, nil
		}
	}
	records, err := loadStoredRecords()
	if err != nil {
		return "", "", err
	}
	selected, ok := selectRecordByType(credType, profile, records)
	if !ok {
		return "", "", credentialsNotFoundError{credType: credType, profile: profile}
	}
	if strings.TrimSpace(selected.Token) == "" {
		return "", "", credentialsNotFoundError{credType: credType, profile: profile}
	}
	return selected.Token, selected.Source, nil
}

// GetServerKeyCredentials resolves the active Server-to-Server key credentials and source.
func GetServerKeyCredentials(profile string) (ServerKeyCredentials, string, error) {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		if creds, source, ok, err := serverKeyFromEnv(); err != nil {
			return ServerKeyCredentials{}, "", err
		} else if ok {
			return creds, source, nil
		}
	}
	records, err := loadStoredRecords()
	if err != nil {
		return ServerKeyCredentials{}, "", err
	}
	selected, ok := selectRecordByType(CredentialTypeServerKey, profile, records)
	if !ok {
		return ServerKeyCredentials{}, "", credentialsNotFoundError{credType: CredentialTypeServerKey, profile: profile}
	}
	return ServerKeyCredentials{
		KeyID:          selected.KeyID,
		PrivateKeyPath: selected.PrivateKeyPath,
		PrivateKeyPEM:  selected.PrivateKeyPEM,
		Profile:        selected.Name,
	}, selected.Source, nil
}

func serverKeyFromEnv() (ServerKeyCredentials, string, bool, error) {
	keyID := strings.TrimSpace(os.Getenv(envServerKeyID))
	rawPEM := strings.TrimSpace(os.Getenv(envServerPrivateKey))
	b64PEM := strings.TrimSpace(os.Getenv(envServerPrivateKeyB6))
	keyPath := strings.TrimSpace(os.Getenv(envServerKeyPath))
	if keyID == "" && rawPEM == "" && b64PEM == "" && keyPath == "" {
		return ServerKeyCredentials{}, "", false, nil
	}
	if keyID == "" {
		return ServerKeyCredentials{}, "", false, fmt.Errorf("%w: %s is required when CloudKit private key env is set", ErrMissingCredentials, envServerKeyID)
	}
	var pemText string
	switch {
	case rawPEM != "":
		pemText = strings.ReplaceAll(rawPEM, `\n`, "\n")
	case b64PEM != "":
		decoded, err := base64.StdEncoding.DecodeString(b64PEM)
		if err != nil {
			return ServerKeyCredentials{}, "", false, fmt.Errorf("%w: invalid %s: %w", ErrMissingCredentials, envServerPrivateKeyB6, err)
		}
		pemText = string(decoded)
	case keyPath == "":
		return ServerKeyCredentials{}, "", false, fmt.Errorf("%w: set %s, %s, or %s when %s is set", ErrMissingCredentials, envServerKeyPath, envServerPrivateKey, envServerPrivateKeyB6, envServerKeyID)
	}
	return ServerKeyCredentials{
		KeyID:          keyID,
		PrivateKeyPath: keyPath,
		PrivateKeyPEM:  pemText,
		Profile:        "environment",
	}, "ASC_CLOUDKIT_* environment credentials", true, nil
}

// ListCredentials lists all stored CloudKit credentials (without secrets).
func ListCredentials() ([]StoredCredential, error) {
	records, err := loadStoredRecords()
	if err != nil {
		return nil, err
	}
	out := make([]StoredCredential, 0, len(records))
	for _, r := range records {
		out = append(out, StoredCredential{
			Name:           r.Name,
			Type:           r.Type,
			KeyID:          r.KeyID,
			PrivateKeyPath: r.PrivateKeyPath,
			HasToken:       strings.TrimSpace(r.Token) != "",
			HasPrivateKey:  strings.TrimSpace(r.PrivateKeyPEM) != "" || strings.TrimSpace(r.PrivateKeyPath) != "",
			IsDefault:      r.IsDefault,
			Source:         r.Source,
			SourcePath:     r.SourcePath,
		})
	}
	return out, nil
}

// ActiveEnvStatusEntries returns redacted summaries of active CloudKit env credentials.
func ActiveEnvStatusEntries() []StoredCredential {
	var out []StoredCredential
	if _, src, ok := resolveTokenFromEnv(envManagementToken, envCKToolManagement); ok {
		out = append(out, StoredCredential{
			Name:      "environment",
			Type:      CredentialTypeManagement,
			HasToken:  true,
			IsDefault: true,
			Source:    src,
		})
	}
	if _, src, ok := resolveTokenFromEnv(envUserToken, envCKToolUser); ok {
		out = append(out, StoredCredential{
			Name:      "environment",
			Type:      CredentialTypeUser,
			HasToken:  true,
			IsDefault: true,
			Source:    src,
		})
	}
	if creds, src, ok, err := serverKeyFromEnv(); err == nil && ok {
		out = append(out, StoredCredential{
			Name:           "environment",
			Type:           CredentialTypeServerKey,
			KeyID:          creds.KeyID,
			PrivateKeyPath: creds.PrivateKeyPath,
			HasPrivateKey:  true,
			IsDefault:      true,
			Source:         src,
		})
	}
	return out
}

// SetDefaultServerKey sets the default Server-to-Server credential profile name.
func SetDefaultServerKey(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("credential name is required")
	}
	records, err := loadStoredRecords()
	if err != nil {
		return err
	}
	for _, r := range records {
		if r.Type == CredentialTypeServerKey && r.Name == name {
			if r.Source == "config" && strings.TrimSpace(r.SourcePath) != "" {
				return saveDefaultServerKeyNameAt(name, r.SourcePath)
			}
			return saveDefaultServerKeyName(name)
		}
	}
	return fmt.Errorf("CloudKit server-key credentials not found for profile %q", name)
}

// RemoveCredential deletes matching CloudKit credentials from keychain and config.
// When credType is empty, all credentials with name across types are removed.
func RemoveCredential(credType, name string) error {
	credType = NormalizeCredentialType(credType)
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("credential name is required")
	}
	removed := false
	types := []string{credType}
	if credType == "" {
		types = []string{CredentialTypeManagement, CredentialTypeUser, CredentialTypeServerKey}
	}
	for _, t := range types {
		if !ShouldBypassKeychain() {
			err := removeFromKeychain(t, name)
			if err == nil {
				removed = true
			} else if !isKeyringUnavailable(err) && !errors.Is(err, keyring.ErrKeyNotFound) {
				return err
			}
		}
		configRemoved, err := removeFromConfigIfPresent(t, name)
		if err != nil {
			return err
		}
		if configRemoved {
			removed = true
		}
		if t == CredentialTypeServerKey {
			if clearErr := clearDefaultServerKeyNameIf(name); clearErr != nil {
				return clearErr
			}
		}
	}
	if !removed {
		return ErrCredentialsNotFound
	}
	return nil
}

// RemoveAllCredentials removes all CloudKit credentials from keychain and config.
func RemoveAllCredentials() error {
	configErr := clearConfigCredentials()
	if ShouldBypassKeychain() {
		return configErr
	}
	keychainErr := removeAllFromKeychain()
	if keychainErr != nil && !isKeyringUnavailable(keychainErr) {
		return keychainErr
	}
	return configErr
}

func defaultNameIfEmpty(credType, name string) string {
	name = strings.TrimSpace(name)
	if name != "" {
		return name
	}
	switch credType {
	case CredentialTypeManagement:
		return CredentialTypeManagement
	case CredentialTypeUser:
		return CredentialTypeUser
	default:
		return "default"
	}
}

func keyringItemKey(credType, name string) string {
	return cloudKitKeyringItemPrefix + NormalizeCredentialType(credType) + ":" + strings.TrimSpace(name)
}

func keyringConfig() keyring.Config {
	return keyring.Config{
		ServiceName:                    cloudKitKeyringService,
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

func storeInKeychain(name string, payload credentialPayload) error {
	kr, err := testguard.OpenKeyring(keyringConfig())
	if err != nil {
		return err
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return kr.Set(keyring.Item{
		Key:         keyringItemKey(payload.Type, name),
		Data:        data,
		Label:       fmt.Sprintf("ASC CloudKit %s (%s)", payload.Type, name),
		Description: "CloudKit credentials for asc cloudkit",
	})
}

func listFromKeychain() ([]storedRecord, error) {
	kr, err := testguard.OpenKeyring(keyringConfig())
	if err != nil {
		return nil, err
	}
	keys, err := kr.Keys()
	if err != nil {
		return nil, err
	}
	var records []storedRecord
	for _, key := range keys {
		if !strings.HasPrefix(key, cloudKitKeyringItemPrefix) {
			continue
		}
		item, err := kr.Get(key)
		if err != nil {
			return nil, err
		}
		var payload credentialPayload
		if err := json.Unmarshal(item.Data, &payload); err != nil {
			return nil, fmt.Errorf("invalid CloudKit keychain entry %q: %w", key, err)
		}
		rest := strings.TrimPrefix(key, cloudKitKeyringItemPrefix)
		credType := NormalizeCredentialType(payload.Type)
		name := strings.TrimPrefix(rest, credType+":")
		records = append(records, storedRecord{
			Name:           name,
			Type:           credType,
			KeyID:          payload.KeyID,
			PrivateKeyPath: payload.PrivateKeyPath,
			PrivateKeyPEM:  payload.PrivateKeyPEM,
			Token:          payload.Token,
			Source:         "keychain",
			SourcePath:     "system keychain",
		})
	}
	return records, nil
}

func removeFromKeychain(credType, name string) error {
	kr, err := testguard.OpenKeyring(keyringConfig())
	if err != nil {
		return err
	}
	return kr.Remove(keyringItemKey(credType, name))
}

func removeAllFromKeychain() error {
	kr, err := testguard.OpenKeyring(keyringConfig())
	if err != nil {
		return err
	}
	keys, err := kr.Keys()
	if err != nil {
		return err
	}
	for _, key := range keys {
		if strings.HasPrefix(key, cloudKitKeyringItemPrefix) {
			if err := kr.Remove(key); err != nil && !errors.Is(err, keyring.ErrKeyNotFound) {
				return err
			}
		}
	}
	return nil
}

func isKeyringUnavailable(err error) bool {
	return errors.Is(err, keyring.ErrNoAvailImpl)
}

func loadStoredRecords() ([]storedRecord, error) {
	var keychainRecords []storedRecord
	var keychainErr error
	if !ShouldBypassKeychain() {
		keychainRecords, keychainErr = listFromKeychain()
		if keychainErr != nil && !isKeyringUnavailable(keychainErr) {
			return nil, keychainErr
		}
	}
	configRecords, defaultServerKey, configErr := listFromConfig()
	if configErr != nil && !errors.Is(configErr, config.ErrNotFound) {
		if len(keychainRecords) == 0 {
			return nil, configErr
		}
		configRecords = nil
	}
	if keychainErr != nil || ShouldBypassKeychain() {
		return normalizeRecordDefaults(configRecords, defaultServerKey), nil
	}
	return normalizeRecordDefaults(mergeStoredRecords(configRecords, keychainRecords), defaultServerKey), nil
}

func selectRecordByType(credType, profile string, records []storedRecord) (storedRecord, bool) {
	var matching []storedRecord
	for _, r := range records {
		if r.Type == credType {
			matching = append(matching, r)
		}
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
		if r.IsDefault {
			return r, true
		}
	}
	if len(matching) == 1 {
		return matching[0], true
	}
	return storedRecord{}, false
}

func normalizeRecordDefaults(records []storedRecord, defaultServerKey string) []storedRecord {
	if len(records) == 0 {
		return records
	}
	defaultServerKey = strings.TrimSpace(defaultServerKey)
	countsByType := map[string]int{}
	for _, r := range records {
		countsByType[r.Type]++
	}
	for i := range records {
		switch records[i].Type {
		case CredentialTypeServerKey:
			records[i].IsDefault = (defaultServerKey != "" && records[i].Name == defaultServerKey) ||
				(defaultServerKey == "" && countsByType[CredentialTypeServerKey] == 1)
		default:
			if countsByType[records[i].Type] == 1 || records[i].Name == records[i].Type {
				records[i].IsDefault = true
			}
		}
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Type != records[j].Type {
			return records[i].Type < records[j].Type
		}
		return records[i].Name < records[j].Name
	})
	return records
}

func mergeStoredRecords(primary, secondary []storedRecord) []storedRecord {
	seen := map[string]struct{}{}
	merged := make([]storedRecord, 0, len(primary)+len(secondary))
	for _, r := range primary {
		seen[r.Type+":"+r.Name] = struct{}{}
		merged = append(merged, r)
	}
	for _, r := range secondary {
		if _, ok := seen[r.Type+":"+r.Name]; !ok {
			merged = append(merged, r)
		}
	}
	return merged
}

func cloudKitConfigPath() (string, error) {
	path, err := config.Path()
	if err != nil {
		return "", err
	}
	cfg, err := config.LoadAt(path)
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return "", err
	}
	if hasCloudKitConfig(cfg) {
		return path, nil
	}
	return config.DefaultWritePath()
}

func hasCloudKitConfig(cfg *config.Config) bool {
	return cfg != nil && (strings.TrimSpace(cfg.CloudKit.DefaultKeyName) != "" || len(cfg.CloudKit.Keys) > 0)
}

func loadConfigWithPath() (*config.Config, string, error) {
	path, err := config.Path()
	if err != nil {
		return nil, "", err
	}
	cfg, err := config.LoadAt(path)
	if err == nil {
		if strings.TrimSpace(os.Getenv("ASC_CONFIG_PATH")) != "" || hasCloudKitConfig(cfg) {
			return cfg, path, nil
		}
		globalPath, globalErr := config.GlobalPath()
		if globalErr != nil || globalPath == path {
			return cfg, path, nil
		}
		globalConfig, globalErr := config.LoadAt(globalPath)
		if globalErr == nil {
			return globalConfig, globalPath, nil
		}
		if !errors.Is(globalErr, config.ErrNotFound) {
			return nil, "", globalErr
		}
		return cfg, path, nil
	}
	if !errors.Is(err, config.ErrNotFound) || strings.TrimSpace(os.Getenv("ASC_CONFIG_PATH")) != "" {
		return nil, "", err
	}
	globalPath, globalErr := config.GlobalPath()
	if globalErr != nil || globalPath == path {
		return nil, "", err
	}
	cfg, err = config.LoadAt(globalPath)
	if err != nil {
		return nil, "", err
	}
	return cfg, globalPath, nil
}

func listFromConfig() ([]storedRecord, string, error) {
	cfg, path, err := loadConfigWithPath()
	if err != nil {
		return nil, "", err
	}
	records := make([]storedRecord, 0, len(cfg.CloudKit.Keys))
	for _, k := range cfg.CloudKit.Keys {
		records = append(records, storedRecord{
			Name:           k.Name,
			Type:           NormalizeCredentialType(k.Type),
			KeyID:          k.KeyID,
			PrivateKeyPath: k.PrivateKeyPath,
			Token:          k.Token,
			Source:         "config",
			SourcePath:     path,
		})
	}
	return records, cfg.CloudKit.DefaultKeyName, nil
}

func storeInConfigAt(name string, payload credentialPayload, path string, setDefault bool) error {
	cfg, err := config.LoadAt(path)
	if err != nil {
		if !errors.Is(err, config.ErrNotFound) {
			return err
		}
		cfg = &config.Config{}
	}
	replacement := config.CloudKitCredential{
		Name:           name,
		Type:           payload.Type,
		KeyID:          payload.KeyID,
		PrivateKeyPath: payload.PrivateKeyPath,
		Token:          payload.Token,
	}
	replaced := false
	for i := range cfg.CloudKit.Keys {
		if NormalizeCredentialType(cfg.CloudKit.Keys[i].Type) == payload.Type && cfg.CloudKit.Keys[i].Name == name {
			cfg.CloudKit.Keys[i] = replacement
			replaced = true
			break
		}
	}
	if !replaced {
		cfg.CloudKit.Keys = append(cfg.CloudKit.Keys, replacement)
	}
	if setDefault {
		cfg.CloudKit.DefaultKeyName = name
	}
	return config.SaveAt(path, cfg)
}

func removeFromConfigIfPresent(credType, name string) (bool, error) {
	paths, err := configStoragePaths()
	if err != nil {
		return false, err
	}
	removed := false
	var mutationErrors []error
	for _, path := range paths {
		didRemove, err := removeFromConfigAtIfPresent(credType, name, path)
		if err != nil {
			if errors.Is(err, config.ErrNotFound) {
				continue
			}
			mutationErrors = append(mutationErrors, fmt.Errorf("update CloudKit config %q: %w", path, err))
			continue
		}
		if didRemove {
			removed = true
		}
	}
	if len(mutationErrors) > 0 {
		return removed, errors.Join(mutationErrors...)
	}
	return removed, nil
}

func removeFromConfigAtIfPresent(credType, name, path string) (bool, error) {
	cfg, err := config.LoadAt(path)
	if err != nil {
		return false, err
	}
	filtered := cfg.CloudKit.Keys[:0]
	removed := false
	for _, k := range cfg.CloudKit.Keys {
		if NormalizeCredentialType(k.Type) == credType && k.Name == name {
			removed = true
			continue
		}
		filtered = append(filtered, k)
	}
	if !removed {
		return false, nil
	}
	cfg.CloudKit.Keys = filtered
	if credType == CredentialTypeServerKey && cfg.CloudKit.DefaultKeyName == name {
		cfg.CloudKit.DefaultKeyName = ""
	}
	return true, config.SaveAt(path, cfg)
}

func clearConfigCredentials() error {
	paths, err := configStoragePaths()
	if err != nil {
		return err
	}
	var mutationErrors []error
	for _, path := range paths {
		cfg, err := config.LoadAt(path)
		if err != nil {
			if errors.Is(err, config.ErrNotFound) {
				continue
			}
			mutationErrors = append(mutationErrors, fmt.Errorf("load CloudKit config %q: %w", path, err))
			continue
		}
		if !hasCloudKitConfig(cfg) {
			continue
		}
		cfg.CloudKit = config.CloudKitConfig{}
		if err := config.SaveAt(path, cfg); err != nil {
			mutationErrors = append(mutationErrors, fmt.Errorf("clear CloudKit config %q: %w", path, err))
		}
	}
	return errors.Join(mutationErrors...)
}

func saveDefaultServerKeyName(name string) error {
	path, err := cloudKitConfigPath()
	if err != nil {
		return err
	}
	return saveDefaultServerKeyNameAt(name, path)
}

func saveDefaultServerKeyNameAt(name, path string) error {
	cfg, err := config.LoadAt(path)
	if err != nil {
		if !errors.Is(err, config.ErrNotFound) {
			return err
		}
		cfg = &config.Config{}
	}
	cfg.CloudKit.DefaultKeyName = strings.TrimSpace(name)
	return config.SaveAt(path, cfg)
}

func clearDefaultServerKeyNameIf(name string) error {
	paths, err := configStoragePaths()
	if err != nil {
		return err
	}
	var mutationErrors []error
	for _, path := range paths {
		cfg, err := config.LoadAt(path)
		if err != nil {
			if errors.Is(err, config.ErrNotFound) {
				continue
			}
			mutationErrors = append(mutationErrors, fmt.Errorf("load CloudKit config %q: %w", path, err))
			continue
		}
		if cfg.CloudKit.DefaultKeyName == name {
			cfg.CloudKit.DefaultKeyName = ""
			if err := config.SaveAt(path, cfg); err != nil {
				mutationErrors = append(mutationErrors, fmt.Errorf("update CloudKit config %q: %w", path, err))
			}
		}
	}
	return errors.Join(mutationErrors...)
}

func configStoragePaths() ([]string, error) {
	activePath, err := config.Path()
	if err != nil {
		return nil, err
	}
	paths := []string{activePath}
	if strings.TrimSpace(os.Getenv("ASC_CONFIG_PATH")) != "" {
		return paths, nil
	}
	globalPath, err := config.GlobalPath()
	if err != nil {
		return nil, err
	}
	if globalPath != activePath {
		paths = append(paths, globalPath)
	}
	return paths, nil
}
