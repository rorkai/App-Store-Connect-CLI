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
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// MigrationErrorKind classifies expected keychain-to-config migration failures
// so CLI callers can attach structured diagnostics without parsing text.
type MigrationErrorKind string

const (
	MigrationKeychainUnavailable    MigrationErrorKind = "keychain_unavailable"
	MigrationNoCredentials          MigrationErrorKind = "no_credentials"
	MigrationProfileConflict        MigrationErrorKind = "profile_conflict"
	MigrationExistingPrivateKeyFile MigrationErrorKind = "existing_private_key_file"
)

// MigrationError preserves a migration error message while carrying a bounded
// classification kind.
type MigrationError struct {
	Kind MigrationErrorKind
	err  error
}

func (e *MigrationError) Error() string {
	if e == nil || e.err == nil {
		return "migration error"
	}
	return e.err.Error()
}

func (e *MigrationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// MigrationErrorKindOf returns the structured kind carried by err.
func MigrationErrorKindOf(err error) (MigrationErrorKind, bool) {
	var migrationErr *MigrationError
	if !errors.As(err, &migrationErr) || migrationErr == nil {
		return "", false
	}
	return migrationErr.Kind, true
}

func newMigrationError(kind MigrationErrorKind, err error) error {
	return &MigrationError{Kind: kind, err: err}
}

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
		if isKeyringUnavailable(err) || isKeychainSessionUnavailableError(err) {
			return result, newMigrationError(MigrationKeychainUnavailable, fmt.Errorf("keychain unavailable: %w", err))
		}
		return result, WrapKeychainAccessError(err, keychainApprovalCommand, "")
	}
	if len(credentials) == 0 {
		return result, newMigrationError(MigrationNoCredentials, fmt.Errorf("no keychain credentials found"))
	}
	if err := config.CheckUpdatable(configPath); err != nil {
		return result, err
	}

	migrated := make([]MigratedCredential, 0, len(credentials))
	migratedConfigCreds := make([]config.Credential, 0, len(credentials))
	seenConfigNames := make(map[string]string, len(credentials))
	var exports []Credential
	for _, cred := range credentials {
		name := strings.TrimSpace(cred.Name)
		if name == "" {
			continue
		}
		if previousKeychainName, exists := seenConfigNames[name]; exists && previousKeychainName != cred.Name {
			return result, newMigrationError(MigrationProfileConflict, fmt.Errorf(
				"multiple keychain credentials normalize to config profile %q: %q and %q",
				name,
				previousKeychainName,
				cred.Name,
			))
		}
		seenConfigNames[name] = cred.Name
		privateKeyPath, export, err := migrationPrivateKeyPath(cred, privateKeyDir, name)
		if err != nil {
			return result, err
		}
		if export {
			exports = append(exports, cred)
		}
		configCred := config.Credential{
			Name:           name,
			KeyID:          strings.TrimSpace(cred.KeyID),
			IssuerID:       strings.TrimSpace(cred.IssuerID),
			PrivateKeyPath: privateKeyPath,
			KeyType:        normalizedStoredKeyType(cred.KeyType),
		}
		migratedConfigCreds = append(migratedConfigCreds, configCred)
		migrated = append(migrated, MigratedCredential{
			Name:               configCred.Name,
			KeyID:              configCred.KeyID,
			PrivateKeyPath:     configCred.PrivateKeyPath,
			ExportedPrivateKey: export,
			keychainName:       cred.Name,
		})
	}
	if len(migrated) == 0 {
		return result, newMigrationError(MigrationNoCredentials, fmt.Errorf("no named keychain credentials found"))
	}

	exportedKeyPaths := make([]string, 0, len(exports))
	keptExportedKeys := func(err error) error {
		if len(exportedKeyPaths) == 0 {
			return err
		}
		return fmt.Errorf("%w (exported private key files kept: %s)", err, strings.Join(exportedKeyPaths, ", "))
	}
	for _, cred := range exports {
		fileName := migrationPrivateKeyFilename(strings.TrimSpace(cred.Name), cred.KeyID)
		if _, err := writePrivateKeyPEMFile(privateKeyDir, fileName, cred.PrivateKeyPEM); err != nil {
			return result, keptExportedKeys(fmt.Errorf("profile %q failed to export private key: %w", cred.Name, err))
		}
		exportedKeyPaths = append(exportedKeyPaths, filepath.Join(privateKeyDir, fileName))
	}

	err = config.UpdateAt(context.Background(), configPath, func(cfg *config.Config, _ bool) error {
		for _, configCred := range migratedConfigCreds {
			upsertConfigCredential(cfg, configCred)
		}
		// UpdateAt may call this function again, so the warning is not appended.
		result.Warnings = nil
		if name := nameDisplacedCredential(cfg, migratedConfigCreds); name != "" {
			result.Warnings = []string{fmt.Sprintf(
				"the unnamed credential in the config file is now profile %q, because the keychain has another credential named \"default\"", name)}
		}
		applyMigratedDefault(cfg, credentials, migratedConfigCreds)
		return nil
	})
	if err != nil {
		return result, keptExportedKeys(err)
	}
	result.Migrated = migrated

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
			return "", false, newPrivateKeyError(PrivateKeyInvalidFormat, fmt.Errorf("profile %q private key path is a directory: %s", cred.Name, currentPath))
		}
		file, err := rootfs.OpenFile(currentPath)
		if err == nil {
			if closeErr := file.Close(); closeErr != nil {
				return "", false, fmt.Errorf("profile %q private key file could not be closed: %w", cred.Name, closeErr)
			}
			// The file may have been replaced since login. The keychain's key is
			// the one that belongs to this key ID.
			fingerprint, err := publicKeySHA256(cred.PrivateKeyPEM)
			if err != nil || keyFileHolds(currentPath, fingerprint) {
				return currentPath, false, nil
			}
		} else if !os.IsNotExist(err) {
			return "", false, fmt.Errorf("profile %q private key file could not be read: %w", cred.Name, err)
		}
	}

	privateKeyPEM := cred.PrivateKeyPEM
	if strings.TrimSpace(privateKeyPEM) == "" {
		return "", false, newPrivateKeyError(PrivateKeyNotFound, fmt.Errorf("profile %q private key file is missing and keychain entry does not contain embedded private key PEM", cred.Name))
	}
	if _, err := LoadPrivateKeyFromPEM([]byte(privateKeyPEM)); err != nil {
		return "", false, fmt.Errorf("profile %q keychain private key PEM is invalid: %w", cred.Name, err)
	}

	return filepath.Join(privateKeyDir, migrationPrivateKeyFilename(configName, cred.KeyID)), true, nil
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
// must not resolve through a symlink. It reports created only when this call
// exclusively created the file; an existing file with identical content is
// reused and belongs to whoever created it.
func writePrivateKeyPEMFile(keyDir, name, privateKeyPEM string) (bool, error) {
	if strings.TrimSpace(name) == "" {
		return false, fmt.Errorf("empty private key path")
	}
	root, err := rootfs.New(keyDir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	resolved, err := root.Resolve(name)
	if err != nil {
		return false, err
	}
	if err := root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return false, err
	}

	createErr := root.CreateNewFile(name, []byte(privateKeyPEM), 0o600)
	if !errors.Is(createErr, os.ErrExist) {
		return createErr == nil, createErr
	}
	existing, found, err := root.ReadFileOptional(name)
	if err != nil {
		return false, err
	}
	if !found {
		return false, createErr
	}
	if strings.TrimSpace(string(existing)) != strings.TrimSpace(privateKeyPEM) {
		return false, newMigrationError(MigrationExistingPrivateKeyFile, fmt.Errorf("refusing to overwrite existing private key file: %s", resolved))
	}
	// Tighten permissions through a no-follow descriptor so an entry swapped
	// for a symlink after the read can never chmod a file outside keyDir.
	file, err := root.OpenFile(name)
	if err != nil {
		return false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if filePermissionsTooPermissive(info.Mode()) {
		if err := file.Chmod(0o600); err != nil {
			return false, err
		}
	}
	return false, nil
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

// nameDisplacedCredential gives the complete credential that cfg holds only in
// its top-level key fields a name of its own, its key ID, when migrated took
// the name it is listed by, "default". It returns that name, or "" when no
// credential would be lost. The migrated credentials must be in cfg already.
func nameDisplacedCredential(cfg *config.Config, migrated []config.Credential) string {
	if strings.TrimSpace(cfg.DefaultKeyName) != "" || !hasLegacyCredentials(cfg) ||
		!slices.ContainsFunc(migrated, func(cred config.Credential) bool { return cred.Name == "default" }) {
		return ""
	}
	unnamed := config.Credential{
		KeyID:          strings.TrimSpace(cfg.KeyID),
		IssuerID:       cfg.IssuerID,
		PrivateKeyPath: cfg.PrivateKeyPath,
		KeyType:        normalizedStoredKeyType(cfg.KeyType),
	}
	if slices.ContainsFunc(migrated, func(cred config.Credential) bool {
		return cred.KeyID == unnamed.KeyID && isCompleteConfigCredential(cred)
	}) ||
		slices.ContainsFunc(cfg.Keys, func(cred config.Credential) bool {
			named := strings.TrimSpace(cred.Name) != ""
			cred.Name, cred.KeyType = "", normalizedStoredKeyType(cred.KeyType)
			return named && cred == unnamed
		}) {
		return ""
	}
	unnamed.Name = unnamed.KeyID
	for n := 2; slices.ContainsFunc(cfg.Keys, func(cred config.Credential) bool { return strings.TrimSpace(cred.Name) == unnamed.Name }); n++ {
		unnamed.Name = fmt.Sprintf("%s-%d", unnamed.KeyID, n)
	}
	cfg.Keys = append(cfg.Keys, unnamed)
	return unnamed.Name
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
	keepUnnamedCredential(cfg, migratedCreds)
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
