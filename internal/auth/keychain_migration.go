package auth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/99designs/keyring"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// MigrateKeychainToConfigOptions controls keychain-to-config migration.
type MigrateKeychainToConfigOptions struct {
	ConfigPath     string
	PrivateKeyDir  string
	RemoveKeychain bool
}

// MigratedCredential reports one profile copied into config.json.
type MigratedCredential struct {
	Name               string `json:"name"`
	KeyID              string `json:"keyId"`
	PrivateKeyPath     string `json:"privateKeyPath"`
	ExportedPrivateKey bool   `json:"exportedPrivateKey,omitempty"`
	keychainName       string
}

// MigrateKeychainToConfigResult summarizes a keychain-to-config migration.
type MigrateKeychainToConfigResult struct {
	ConfigPath          string               `json:"configPath"`
	PrivateKeyDir       string               `json:"privateKeyDir,omitempty"`
	Migrated            []MigratedCredential `json:"migrated"`
	RemovedFromKeychain bool                 `json:"removedFromKeychain"`
	Warnings            []string             `json:"warnings,omitempty"`
}

// MigrateKeychainToConfig copies keychain-backed credentials into config.json.
//
// If a keychain entry contains embedded PEM data and its original private key
// path is missing, the PEM is exported to a secure .p8 file and config.json is
// updated to reference that file.
func MigrateKeychainToConfig(opts MigrateKeychainToConfigOptions) (MigrateKeychainToConfigResult, error) {
	configPath, err := resolveMigrationConfigPath(opts.ConfigPath)
	if err != nil {
		return MigrateKeychainToConfigResult{}, err
	}
	privateKeyDir, err := resolveMigrationPrivateKeyDir(opts.PrivateKeyDir, configPath)
	if err != nil {
		return MigrateKeychainToConfigResult{}, err
	}
	result := MigrateKeychainToConfigResult{
		ConfigPath:    configPath,
		PrivateKeyDir: privateKeyDir,
	}

	credentials, err := listFromKeychain()
	if err != nil {
		if isKeyringUnavailable(err) {
			return result, fmt.Errorf("keychain unavailable: %w", err)
		}
		return result, err
	}
	if len(credentials) == 0 {
		return result, fmt.Errorf("no keychain credentials found")
	}

	cfg, err := config.LoadAt(configPath)
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return result, err
	}
	if cfg == nil {
		cfg = &config.Config{}
	}

	migratedConfigCreds := make([]config.Credential, 0, len(credentials))
	seenConfigNames := make(map[string]string, len(credentials))
	for _, cred := range credentials {
		name := strings.TrimSpace(cred.Name)
		if name == "" {
			continue
		}
		if previousKeychainName, exists := seenConfigNames[name]; exists && previousKeychainName != cred.Name {
			return result, fmt.Errorf(
				"multiple keychain credentials normalize to config profile %q: %q and %q",
				name,
				previousKeychainName,
				cred.Name,
			)
		}
		seenConfigNames[name] = cred.Name
		privateKeyPath, exported, err := migrationPrivateKeyPath(cred, privateKeyDir, name)
		if err != nil {
			return result, err
		}
		configCred := config.Credential{
			Name:           name,
			KeyID:          strings.TrimSpace(cred.KeyID),
			IssuerID:       strings.TrimSpace(cred.IssuerID),
			PrivateKeyPath: privateKeyPath,
			KeyType:        normalizedStoredKeyType(cred.KeyType),
		}
		upsertConfigCredential(cfg, configCred)
		migratedConfigCreds = append(migratedConfigCreds, configCred)
		result.Migrated = append(result.Migrated, MigratedCredential{
			Name:               configCred.Name,
			KeyID:              configCred.KeyID,
			PrivateKeyPath:     configCred.PrivateKeyPath,
			ExportedPrivateKey: exported,
			keychainName:       cred.Name,
		})
	}
	if len(result.Migrated) == 0 {
		return result, fmt.Errorf("no named keychain credentials found")
	}

	applyMigratedDefault(cfg, credentials, migratedConfigCreds)
	if err := config.SaveAt(configPath, cfg); err != nil {
		return result, err
	}

	if opts.RemoveKeychain {
		removedAll := true
		for _, cred := range result.Migrated {
			if err := removeMigratedKeychainCredential(cred.keychainName); err != nil {
				removedAll = false
				result.Warnings = append(result.Warnings, fmt.Sprintf("failed to remove keychain credential %q: %v", cred.Name, err))
			}
		}
		result.RemovedFromKeychain = removedAll
	}

	return result, nil
}

func resolveMigrationConfigPath(raw string) (string, error) {
	if raw == "" {
		return config.DefaultWritePath()
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("invalid config path: %w", err)
	}
	return filepath.Clean(abs), nil
}

func resolveMigrationPrivateKeyDir(raw, configPath string) (string, error) {
	if raw == "" {
		raw = filepath.Join(filepath.Dir(configPath), "keys")
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("invalid private key directory: %w", err)
	}
	return filepath.Clean(abs), nil
}

func migrationPrivateKeyPath(cred Credential, privateKeyDir string, configName string) (string, bool, error) {
	currentPath := cred.PrivateKeyPath
	if currentPath != "" {
		if info, err := os.Lstat(currentPath); err == nil && info.IsDir() {
			return "", false, fmt.Errorf("profile %q private key path is a directory: %s", cred.Name, currentPath)
		}
		file, err := rootfs.OpenFile(currentPath)
		if err == nil {
			if closeErr := file.Close(); closeErr != nil {
				return "", false, fmt.Errorf("profile %q private key file could not be closed: %w", cred.Name, closeErr)
			}
			return currentPath, false, nil
		}
		if !os.IsNotExist(err) {
			return "", false, fmt.Errorf("profile %q private key file could not be read: %w", cred.Name, err)
		}
	}

	privateKeyPEM := cred.PrivateKeyPEM
	if strings.TrimSpace(privateKeyPEM) == "" {
		return "", false, fmt.Errorf("profile %q private key file is missing and keychain entry does not contain embedded private key PEM", cred.Name)
	}
	if _, err := LoadPrivateKeyFromPEM([]byte(privateKeyPEM)); err != nil {
		return "", false, fmt.Errorf("profile %q keychain private key PEM is invalid: %w", cred.Name, err)
	}

	fileName := migrationPrivateKeyFilename(configName, cred.KeyID)
	if err := writePrivateKeyPEMFile(privateKeyDir, fileName, privateKeyPEM); err != nil {
		return "", false, fmt.Errorf("profile %q failed to export private key: %w", cred.Name, err)
	}
	return filepath.Join(privateKeyDir, fileName), true, nil
}

func migrationPrivateKeyFilename(name, keyID string) string {
	safe := sanitizePrivateKeyFilenamePart(name)
	if safeKeyID := sanitizePrivateKeyFilenamePart(strings.TrimSpace(keyID)); strings.TrimSpace(keyID) != "" {
		return "AuthKey_" + safe + "_" + safeKeyID + ".p8"
	}
	return "AuthKey_" + safe + ".p8"
}

// sanitizePrivateKeyFilenamePart reduces an untrusted profile name or key ID to
// a single safe filename component so it cannot carry path separators or
// traversal segments into the key output directory.
func sanitizePrivateKeyFilenamePart(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "default"
	}
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	safe := strings.Trim(b.String(), "._-")
	if safe == "" || safe == ".." {
		return "default"
	}
	return safe
}

// writePrivateKeyPEMFile exports private key material to name beneath keyDir.
// keyDir is the operator-selected key output root; name must stay beneath it and
// must not resolve through a symlink.
func writePrivateKeyPEMFile(keyDir, name, privateKeyPEM string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("empty private key path")
	}
	root, err := rootfs.New(keyDir)
	if err != nil {
		return err
	}
	defer root.Close()
	resolved, err := root.Resolve(name)
	if err != nil {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}

	existing, found, err := root.ReadFileOptional(name)
	if err != nil {
		return err
	}
	if found {
		if strings.TrimSpace(string(existing)) != strings.TrimSpace(privateKeyPEM) {
			return fmt.Errorf("refusing to overwrite existing private key file: %s", resolved)
		}
		// Tighten permissions through a no-follow descriptor so an entry swapped
		// for a symlink after the read can never chmod a file outside keyDir.
		file, err := root.OpenFile(name)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		if filePermissionsTooPermissive(info.Mode()) {
			if err := file.Chmod(0o600); err != nil {
				return err
			}
		}
		return nil
	}

	return root.CreateNewFile(name, []byte(privateKeyPEM), 0o600)
}

func upsertConfigCredential(cfg *config.Config, cred config.Credential) {
	for i := range cfg.Keys {
		if strings.TrimSpace(cfg.Keys[i].Name) == cred.Name {
			cfg.Keys[i] = cred
			return
		}
	}
	cfg.Keys = append(cfg.Keys, cred)
}

func applyMigratedDefault(cfg *config.Config, sourceCreds []Credential, migratedCreds []config.Credential) {
	destinationDefaultName := strings.TrimSpace(cfg.DefaultKeyName)
	if destinationDefaultName != "" {
		if alignDefaultCredentialFields(cfg, destinationDefaultName) {
			return
		}
	}

	defaultName := destinationDefaultName
	for _, cred := range sourceCreds {
		if cred.IsDefault {
			defaultName = strings.TrimSpace(cred.Name)
			break
		}
	}
	if defaultName == "" && len(migratedCreds) == 1 {
		defaultName = migratedCreds[0].Name
	}
	if defaultName == "" {
		return
	}
	cfg.DefaultKeyName = defaultName
	if alignDefaultCredentialFields(cfg, defaultName) {
		return
	}
	for _, cred := range migratedCreds {
		if cred.Name == defaultName {
			cfg.KeyID = cred.KeyID
			cfg.IssuerID = cred.IssuerID
			cfg.PrivateKeyPath = cred.PrivateKeyPath
			cfg.KeyType = normalizedStoredKeyType(cred.KeyType)
			return
		}
	}
}

func alignDefaultCredentialFields(cfg *config.Config, defaultName string) bool {
	cred, found, complete := findConfigCredential(cfg, defaultName)
	if !found || !complete {
		return false
	}
	cfg.DefaultKeyName = strings.TrimSpace(cred.Name)
	cfg.KeyID = cred.KeyID
	cfg.IssuerID = cred.IssuerID
	cfg.PrivateKeyPath = cred.PrivateKeyPath
	cfg.KeyType = normalizedStoredKeyType(cred.KeyType)
	return true
}

func removeMigratedKeychainCredential(name string) error {
	if err := removeFromKeychain(name); err != nil &&
		!errors.Is(err, keyring.ErrKeyNotFound) {
		return err
	}
	if err := removeFromLegacyKeychain(name); err != nil &&
		!errors.Is(err, keyring.ErrKeyNotFound) &&
		!isKeyringUnavailable(err) {
		return err
	}
	return nil
}
