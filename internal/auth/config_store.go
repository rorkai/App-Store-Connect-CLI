package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/99designs/keyring"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

// clearConfigCredentials clears credentials from the config files that
// configCleanupPaths selects.
func clearConfigCredentials(ctx context.Context, includeGlobal bool) error {
	paths, err := configCleanupPaths(includeGlobal)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := clearConfigCredentialsAt(ctx, path); err != nil && !errors.Is(err, config.ErrNotFound) {
			return err
		}
	}
	return nil
}

func clearConfigCredentialsAt(ctx context.Context, path string) error {
	return config.UpdateAt(ctx, path, func(cfg *config.Config, exists bool) error {
		if !exists {
			return config.ErrNotFound
		}
		removeCredentialFromConfig(cfg, "")
		return nil
	})
}

// removeFromConfigIfPresent removes a credential from the config files that
// configCleanupPaths returns. keepDefault is for a credential that moved to the
// keychain: each file it was the default of still names it as the default.
func removeFromConfigIfPresent(ctx context.Context, name string, includeGlobal, keepDefault bool) error {
	paths, err := configCleanupPaths(includeGlobal)
	if err != nil {
		return err
	}

	var removed, missingCredential bool
	err = config.UpdateAllAt(ctx, paths, func(cfgs []*config.Config, exists []bool) error {
		removed, missingCredential = false, false
		for i, cfg := range cfgs {
			isDefault := strings.TrimSpace(cfg.DefaultKeyName) == name
			// A missing config file holds no matching credential.
			if exists[i] && removeCredentialFromConfig(cfg, name) {
				removed = true
				if keepDefault && isDefault {
					cfg.DefaultKeyName = name
				}
			} else {
				missingCredential = true
			}
		}
		return nil
	})
	if err != nil || removed {
		return err
	}
	if missingCredential {
		return keyring.ErrKeyNotFound
	}
	return nil
}

func cloneConfigForCredentialRemoval(cfg *config.Config) *config.Config {
	cloned := *cfg
	cloned.Keys = append([]config.Credential(nil), cfg.Keys...)
	cloned.KeychainMetadata = append([]config.KeychainMetadata(nil), cfg.KeychainMetadata...)
	return &cloned
}

func removeCredentialFromConfig(cfg *config.Config, name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		cfg.KeyID = ""
		cfg.IssuerID = ""
		cfg.PrivateKeyPath = ""
		cfg.KeyType = ""
		cfg.DefaultKeyName = ""
		cfg.Keys = nil
		cfg.KeychainMetadata = nil
		return true
	}

	removed := false
	if len(cfg.Keys) > 0 {
		filtered := cfg.Keys[:0]
		for _, cred := range cfg.Keys {
			if strings.TrimSpace(cred.Name) == name {
				removed = true
				continue
			}
			filtered = append(filtered, cred)
		}
		cfg.Keys = filtered
	}
	if len(cfg.KeychainMetadata) > 0 {
		filteredMetadata := cfg.KeychainMetadata[:0]
		for _, entry := range cfg.KeychainMetadata {
			if strings.TrimSpace(entry.Name) == name {
				removed = true
				continue
			}
			filteredMetadata = append(filteredMetadata, entry)
		}
		cfg.KeychainMetadata = filteredMetadata
	}

	hasLegacyTopLevel := strings.TrimSpace(cfg.KeyID) != "" ||
		strings.TrimSpace(cfg.IssuerID) != "" ||
		strings.TrimSpace(cfg.PrivateKeyPath) != "" ||
		strings.TrimSpace(cfg.KeyType) != ""
	if strings.TrimSpace(cfg.DefaultKeyName) == name ||
		(strings.TrimSpace(cfg.DefaultKeyName) == "" && name == "default" && hasLegacyTopLevel) {
		cfg.KeyID = ""
		cfg.IssuerID = ""
		cfg.PrivateKeyPath = ""
		cfg.KeyType = ""
		cfg.DefaultKeyName = ""
		removed = true
	}
	return removed
}

// ConfigStorePath returns the config file credential storage writes when the
// keychain is unavailable.
func ConfigStorePath() (string, error) {
	_, path, err := loadDefaultNameConfig()
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return "", err
	}
	return path, nil
}

func storeInConfig(name string, payload credentialPayload) error {
	_, path, err := loadDefaultNameConfig()
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return err
	}
	return storeInConfigAt(name, payload, path)
}

func storeInConfigAt(name string, payload credentialPayload, configPath string) error {
	if payload.PrivateKeyPath != "" && !filepath.IsAbs(payload.PrivateKeyPath) {
		absPath, err := filepath.Abs(payload.PrivateKeyPath)
		if err != nil {
			return fmt.Errorf("resolve private key path: %w", err)
		}
		payload.PrivateKeyPath = absPath
	}

	name = strings.TrimSpace(name)
	keyType := normalizedStoredKeyType(payload.KeyType)
	return config.UpdateAt(context.Background(), configPath, func(cfg *config.Config, _ bool) error {
		stored := config.Credential{
			Name:           name,
			KeyID:          payload.KeyID,
			IssuerID:       payload.IssuerID,
			PrivateKeyPath: payload.PrivateKeyPath,
			KeyType:        keyType,
		}
		keepUnnamedCredential(cfg, []config.Credential{stored})
		upsertConfigCredential(cfg, stored)

		cfg.KeyID = payload.KeyID
		cfg.IssuerID = payload.IssuerID
		cfg.PrivateKeyPath = payload.PrivateKeyPath
		cfg.KeyType = keyType
		cfg.DefaultKeyName = name
		return nil
	})
}

// keepUnnamedCredential copies a complete credential held only in the top-level
// key fields into cfg.Keys, under the name it is listed by, so that a new
// default can replace those fields without losing it. A credential
// that never had a name is not copied when stored gives the same one a name.
func keepUnnamedCredential(cfg *config.Config, stored []config.Credential) {
	name := strings.TrimSpace(cfg.DefaultKeyName)
	unnamed := name == ""
	if unnamed {
		name = "default"
	}
	cred, _, complete := findConfigCredential(cfg, name)
	if !complete || unnamed && slices.ContainsFunc(stored, func(renamed config.Credential) bool {
		renamed.Name = cred.Name
		return renamed == cred
	}) {
		return
	}
	upsertConfigCredential(cfg, cred)
}

func hasCompleteCredentials(cfg *config.Config) bool {
	return len(configCredentialList(cfg)) > 0
}

func hasAnyCredentials(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	if strings.TrimSpace(cfg.KeyID) != "" ||
		strings.TrimSpace(cfg.IssuerID) != "" ||
		cfg.PrivateKeyPath != "" ||
		strings.TrimSpace(cfg.KeyType) != "" {
		return true
	}
	for _, cred := range cfg.Keys {
		if strings.TrimSpace(cred.Name) != "" ||
			strings.TrimSpace(cred.KeyID) != "" ||
			strings.TrimSpace(cred.IssuerID) != "" ||
			cred.PrivateKeyPath != "" ||
			strings.TrimSpace(cred.KeyType) != "" {
			return true
		}
	}
	return false
}

func isCompleteConfigCredential(cred config.Credential) bool {
	hasIssuer := strings.TrimSpace(cred.IssuerID) != "" ||
		config.IsIndividualCredentialKeyType(cred.KeyType)
	return strings.TrimSpace(cred.KeyID) != "" &&
		hasIssuer &&
		cred.PrivateKeyPath != ""
}

func hasLegacyCredentials(cfg *config.Config) bool {
	return cfg != nil &&
		strings.TrimSpace(cfg.KeyID) != "" &&
		(strings.TrimSpace(cfg.IssuerID) != "" || config.IsIndividualCredentialKeyType(cfg.KeyType)) &&
		cfg.PrivateKeyPath != ""
}

func configCredentialList(cfg *config.Config) []config.Credential {
	if cfg == nil {
		return nil
	}
	credentials := make([]config.Credential, 0, len(cfg.Keys)+1)
	seen := make(map[string]struct{})
	for _, cred := range cfg.Keys {
		name := strings.TrimSpace(cred.Name)
		if name == "" || !isCompleteConfigCredential(cred) {
			continue
		}
		cred.Name = name
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		credentials = append(credentials, cred)
	}

	if hasLegacyCredentials(cfg) {
		name := strings.TrimSpace(cfg.DefaultKeyName)
		if name == "" {
			name = "default"
		}
		if _, ok := seen[name]; !ok {
			credentials = append(credentials, config.Credential{
				Name:           name,
				KeyID:          cfg.KeyID,
				IssuerID:       cfg.IssuerID,
				PrivateKeyPath: cfg.PrivateKeyPath,
				KeyType:        normalizedStoredKeyType(cfg.KeyType),
			})
		}
	}

	return credentials
}

func findConfigCredential(cfg *config.Config, name string) (config.Credential, bool, bool) {
	if cfg == nil {
		return config.Credential{}, false, false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return config.Credential{}, false, false
	}
	for _, cred := range cfg.Keys {
		if strings.TrimSpace(cred.Name) != name {
			continue
		}
		cred.Name = name
		return cred, true, isCompleteConfigCredential(cred)
	}
	legacyName := strings.TrimSpace(cfg.DefaultKeyName)
	if legacyName == "" {
		legacyName = "default"
	}
	if name == legacyName && (strings.TrimSpace(cfg.KeyID) != "" ||
		strings.TrimSpace(cfg.IssuerID) != "" ||
		cfg.PrivateKeyPath != "" ||
		strings.TrimSpace(cfg.KeyType) != "") {
		cred := config.Credential{
			Name:           legacyName,
			KeyID:          cfg.KeyID,
			IssuerID:       cfg.IssuerID,
			PrivateKeyPath: cfg.PrivateKeyPath,
			KeyType:        normalizedStoredKeyType(cfg.KeyType),
		}
		return cred, true, isCompleteConfigCredential(cred)
	}
	return config.Credential{}, false, false
}

func applyConfigCredential(cfg *config.Config, cred config.Credential) *config.Config {
	if cfg == nil {
		return &config.Config{
			KeyID:          cred.KeyID,
			IssuerID:       cred.IssuerID,
			PrivateKeyPath: cred.PrivateKeyPath,
			KeyType:        normalizedStoredKeyType(cred.KeyType),
			DefaultKeyName: strings.TrimSpace(cred.Name),
		}
	}
	copied := *cfg
	copied.KeyID = cred.KeyID
	copied.IssuerID = cred.IssuerID
	copied.PrivateKeyPath = cred.PrivateKeyPath
	copied.KeyType = normalizedStoredKeyType(cred.KeyType)
	if strings.TrimSpace(cred.Name) != "" {
		copied.DefaultKeyName = strings.TrimSpace(cred.Name)
	}
	return &copied
}

func selectConfigCredential(cfg *config.Config, profile string) (*config.Config, error) {
	if cfg == nil {
		return nil, config.ErrNotFound
	}

	profile = strings.TrimSpace(profile)
	if profile != "" {
		cred, found, complete := findConfigCredential(cfg, profile)
		if !found {
			return nil, fmt.Errorf("%w for profile %q", ErrProfileNotFound, profile)
		}
		if !complete {
			return nil, fmt.Errorf("%w for profile %q", ErrIncompleteCredentials, profile)
		}
		return applyConfigCredential(cfg, cred), nil
	}

	defaultName := strings.TrimSpace(cfg.DefaultKeyName)
	if defaultName != "" {
		cred, found, complete := findConfigCredential(cfg, defaultName)
		if !found {
			return nil, ErrDefaultCredentialsNotFound
		}
		if !complete {
			return nil, fmt.Errorf("%w for profile %q", ErrIncompleteCredentials, defaultName)
		}
		return applyConfigCredential(cfg, cred), nil
	}

	credentials := configCredentialList(cfg)
	if len(credentials) == 1 {
		return applyConfigCredential(cfg, credentials[0]), nil
	}
	if hasAnyCredentials(cfg) {
		return nil, ErrDefaultCredentialsNotFound
	}
	return nil, config.ErrNotFound
}

// SameDefaultCredential reports whether lookups without a profile select the
// same credential, under the same name, from both config files.
func SameDefaultCredential(first, second *config.Config) bool {
	a, err := selectConfigCredential(first, "")
	if err != nil {
		return false
	}
	b, err := selectConfigCredential(second, "")
	return err == nil &&
		a.DefaultKeyName == b.DefaultKeyName &&
		a.KeyID == b.KeyID &&
		a.IssuerID == b.IssuerID &&
		a.PrivateKeyPath == b.PrivateKeyPath &&
		a.KeyType == b.KeyType
}

func loadGlobalConfigForCredentials() (*config.Config, string, error) {
	if strings.TrimSpace(os.Getenv("ASC_CONFIG_PATH")) != "" {
		return nil, "", config.ErrNotFound
	}
	path, err := config.GlobalPath()
	if err != nil {
		return nil, "", err
	}
	cfg, err := config.LoadAt(path)
	if err != nil {
		return nil, path, err
	}
	return cfg, path, nil
}

// CredentialConfig returns the config file credential resolution reads keys
// from: the active config, or the global config when the active one holds no
// key fields and ASC_CONFIG_PATH is unset. The error is config.ErrNotFound,
// with the path set, when that file does not exist.
func CredentialConfig() (string, *config.Config, error) {
	path, err := config.Path()
	if err != nil {
		return "", nil, err
	}
	cfg, err := config.LoadAt(path)
	if hasAnyCredentials(cfg) || (err != nil && !errors.Is(err, config.ErrNotFound)) {
		return path, cfg, err
	}
	globalCfg, globalPath, globalErr := loadGlobalConfigForCredentials()
	if globalPath == "" || globalPath == path {
		return path, cfg, err
	}
	return globalPath, globalCfg, globalErr
}

func listFromConfig() ([]Credential, error) {
	path, err := config.Path()
	if err != nil {
		return nil, err
	}
	cfg, err := config.LoadAt(path)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return []Credential{}, nil
		}
		return nil, err
	}
	if !hasCompleteCredentials(cfg) {
		if hasAnyCredentials(cfg) {
			return []Credential{}, nil
		}
		globalCfg, globalPath, err := loadGlobalConfigForCredentials()
		if err != nil {
			if errors.Is(err, config.ErrNotFound) {
				return []Credential{}, nil
			}
			return nil, err
		}
		if !hasCompleteCredentials(globalCfg) {
			return []Credential{}, nil
		}
		cfg = globalCfg
		path = globalPath
	}
	configCreds := configCredentialList(cfg)
	if len(configCreds) == 0 {
		return []Credential{}, nil
	}
	defaultName := strings.TrimSpace(cfg.DefaultKeyName)
	if defaultName == "" && len(configCreds) == 1 {
		defaultName = configCreds[0].Name
	}
	credentials := make([]Credential, 0, len(configCreds))
	for _, cred := range configCreds {
		credentials = append(credentials, Credential{
			Name:           cred.Name,
			KeyID:          cred.KeyID,
			IssuerID:       cred.IssuerID,
			PrivateKeyPath: cred.PrivateKeyPath,
			KeyType:        normalizedStoredKeyType(cred.KeyType),
			IsDefault:      cred.Name == defaultName,
			Source:         "config",
			SourcePath:     path,
		})
	}
	return credentials, nil
}

// SetDefaultCredentials sets the default profile name for credential resolution.
func SetDefaultCredentials(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("default profile name is required")
	}
	return saveDefaultName(name)
}

func saveDefaultName(name string) error {
	path, err := ConfigStorePath()
	if err != nil {
		return err
	}
	return saveDefaultNameAt(name, path)
}

func saveDefaultNameAt(name, path string) error {
	return config.UpdateAt(context.Background(), path, func(cfg *config.Config, _ bool) error {
		setDefaultName(cfg, name)
		return nil
	})
}

func setDefaultName(cfg *config.Config, name string) {
	legacyName := strings.TrimSpace(cfg.DefaultKeyName)
	if legacyName == "" {
		legacyName = "default"
	}
	if legacy, found, _ := findConfigCredential(cfg, legacyName); found {
		upsertConfigCredential(cfg, legacy)
	}
	trimmedName := strings.TrimSpace(name)
	cfg.DefaultKeyName = trimmedName
	cfg.KeyID, cfg.IssuerID, cfg.PrivateKeyPath, cfg.KeyType = "", "", "", ""
	if trimmedName != "" {
		for _, cred := range cfg.Keys {
			if strings.TrimSpace(cred.Name) == trimmedName {
				cfg.KeyID = cred.KeyID
				cfg.IssuerID = cred.IssuerID
				cfg.PrivateKeyPath = cred.PrivateKeyPath
				cfg.KeyType = normalizedStoredKeyType(cred.KeyType)
				break
			}
		}
	}
}

func defaultName() (string, error) {
	cfg, _, err := loadDefaultNameConfig()
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(cfg.DefaultKeyName), nil
}

func clearDefaultNameIf(name string) error {
	_, path, err := loadDefaultNameConfig()
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			return nil
		}
		return err
	}
	return config.UpdateAt(context.Background(), path, func(cfg *config.Config, _ bool) error {
		if strings.TrimSpace(cfg.DefaultKeyName) == strings.TrimSpace(name) {
			cfg.DefaultKeyName = ""
		}
		return nil
	})
}

// loadDefaultNameConfig returns the config that holds the default profile
// name: the active config when it selects credentials, otherwise the config
// DefaultWritePath chooses, so a repo config without credentials neither hides
// nor receives the global default.
func loadDefaultNameConfig() (*config.Config, string, error) {
	path, err := config.Path()
	if err != nil {
		return nil, "", err
	}
	cfg, err := config.LoadAt(path)
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return nil, path, err
	}
	if cfg != nil && (strings.TrimSpace(cfg.DefaultKeyName) != "" || hasAnyCredentials(cfg)) {
		return cfg, path, nil
	}
	writePath, err := config.DefaultWritePath()
	if err != nil {
		return nil, "", err
	}
	if writePath != path {
		cfg, err = config.LoadAt(writePath)
		return cfg, writePath, err
	}
	if cfg == nil {
		return nil, path, config.ErrNotFound
	}
	return cfg, path, nil
}

// configCleanupPaths returns the config files credential cleanup edits: the
// active config, plus the global config when ASC_CONFIG_PATH is unset or
// includeGlobal is true. While ASC_CONFIG_PATH is set, reads never consult the
// global config, so default cleanup leaves it alone.
func configCleanupPaths(includeGlobal bool) ([]string, error) {
	activePath, err := config.Path()
	if err != nil {
		return nil, err
	}
	if _, overridden, _ := config.OverridePath(); overridden && !includeGlobal {
		return []string{activePath}, nil
	}
	globalPath, err := config.GlobalPath()
	if err != nil {
		return nil, err
	}
	paths := []string{activePath}
	if !config.SamePath(activePath, globalPath) {
		paths = append(paths, globalPath)
	}
	return paths, nil
}

// ConfigHoldsUsableCredentials reports whether the config file selects
// credentials for profile whose private key file can be read, so a run that
// skips the keychain would find a key.
func ConfigHoldsUsableCredentials(profile string) bool {
	cfg, err := getCredentialsFromConfig(strings.TrimSpace(profile))
	if err != nil {
		return false
	}
	_, err = ReadValidatedKeyFile(cfg.PrivateKeyPath)
	return err == nil
}
