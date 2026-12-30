package auth

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/99designs/keyring"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

func isKeyringUnavailable(err error) bool {
	return errors.Is(err, keyring.ErrNoAvailImpl)
}

func isKeychainSessionUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	// errSecNotAvailable (-25291): no keychain is available in this session.
	code, ok := parseTrailingOSStatus(err.Error())
	return ok && code == -25291
}

func keyringKey(name string) string {
	return keyringItemPrefix + name
}

func keyringLabel(name string) string {
	return fmt.Sprintf("ASC API Key (%s)", name)
}

func credentialMetadataDescription(payload credentialPayload) string {
	data, err := json.Marshal(credentialMetadata{
		KeyID:    strings.TrimSpace(payload.KeyID),
		IssuerID: strings.TrimSpace(payload.IssuerID),
		KeyType:  normalizedStoredKeyType(payload.KeyType),
	})
	if err != nil {
		return ""
	}
	return keyringMetadataID + string(data)
}

func parseCredentialMetadataDescription(description string) credentialMetadata {
	description = strings.TrimSpace(description)
	if description == "" || !strings.HasPrefix(description, keyringMetadataID) {
		return credentialMetadata{}
	}
	raw := strings.TrimPrefix(description, keyringMetadataID)
	var metadata credentialMetadata
	if err := json.Unmarshal([]byte(raw), &metadata); err != nil {
		return credentialMetadata{}
	}
	return metadata
}

func hasCredentialMetadata(metadata credentialMetadata) bool {
	return strings.TrimSpace(metadata.KeyID) != "" ||
		strings.TrimSpace(metadata.IssuerID) != "" ||
		strings.TrimSpace(metadata.KeyType) != ""
}

func metadataModifiedAtString(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func credentialMetadataMatchesPayload(metadata credentialMetadata, payload credentialPayload) bool {
	return strings.TrimSpace(metadata.KeyID) == strings.TrimSpace(payload.KeyID) &&
		strings.TrimSpace(metadata.IssuerID) == strings.TrimSpace(payload.IssuerID) &&
		config.NormalizeCredentialKeyType(metadata.KeyType) == config.NormalizeCredentialKeyType(payload.KeyType)
}

func storedKeychainMetadataSummary(entry config.KeychainMetadata) credentialMetadata {
	return credentialMetadata{
		KeyID:    strings.TrimSpace(entry.KeyID),
		IssuerID: strings.TrimSpace(entry.IssuerID),
		KeyType:  normalizedStoredKeyType(entry.KeyType),
	}
}

func storedKeychainMetadataMatches(entry config.KeychainMetadata, modifiedAt time.Time) bool {
	if strings.TrimSpace(entry.ModifiedAt) == "" || modifiedAt.IsZero() {
		return false
	}
	return strings.TrimSpace(entry.ModifiedAt) == metadataModifiedAtString(modifiedAt)
}

func loadStoredKeychainMetadata() map[string]config.KeychainMetadata {
	stored := map[string]config.KeychainMetadata{}
	// persistKeychainMetadata writes DefaultWritePath, so its entries are read
	// last and replace stale ones left in the active config.
	paths := make([]string, 0, 2)
	if activePath, err := config.Path(); err == nil && strings.TrimSpace(activePath) != "" {
		paths = append(paths, activePath)
	}
	if defaultPath, err := config.DefaultWritePath(); err == nil && strings.TrimSpace(defaultPath) != "" && (len(paths) == 0 || defaultPath != paths[0]) {
		paths = append(paths, defaultPath)
	}
	for _, path := range paths {
		cfg, err := config.LoadAt(path)
		if err != nil {
			continue
		}
		for _, entry := range cfg.KeychainMetadata {
			name := strings.TrimSpace(entry.Name)
			if name == "" {
				continue
			}
			entry.Name = name
			entry.KeyID = strings.TrimSpace(entry.KeyID)
			entry.IssuerID = strings.TrimSpace(entry.IssuerID)
			entry.KeyType = normalizedStoredKeyType(entry.KeyType)
			entry.ModifiedAt = strings.TrimSpace(entry.ModifiedAt)
			stored[name] = entry
		}
	}
	return stored
}

func persistKeychainMetadata(cred Credential) {
	name := strings.TrimSpace(cred.Name)
	if name == "" {
		return
	}
	path, err := config.DefaultWritePath()
	if err != nil {
		return
	}
	metadata := config.KeychainMetadata{
		Name:       name,
		KeyID:      strings.TrimSpace(cred.KeyID),
		IssuerID:   strings.TrimSpace(cred.IssuerID),
		KeyType:    normalizedStoredKeyType(cred.KeyType),
		ModifiedAt: metadataModifiedAtString(cred.MetadataModifiedAt),
	}
	if (metadata.KeyID == "" && metadata.IssuerID == "" && metadata.KeyType == "") || metadata.ModifiedAt == "" {
		return
	}
	_ = config.UpdateAt(context.Background(), path, func(cfg *config.Config, _ bool) error {
		for i := range cfg.KeychainMetadata {
			if strings.TrimSpace(cfg.KeychainMetadata[i].Name) == name {
				entry := metadata
				entry.PrivateKeyPath = cfg.KeychainMetadata[i].PrivateKeyPath
				entry.PublicKeySHA256 = cfg.KeychainMetadata[i].PublicKeySHA256
				cfg.KeychainMetadata[i] = entry
				return nil
			}
		}
		cfg.KeychainMetadata = append(cfg.KeychainMetadata, metadata)
		return nil
	})
}

func publicKeySHA256(privateKeyPEM string) (string, error) {
	key, err := LoadPrivateKeyFromPEM([]byte(privateKeyPEM))
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:]), nil
}

// recordKeychainKeyFile records in the keychain metadata the key file a
// keychain credential came from, while that file holds the stored key, and
// clears a recorded file that no longer does. Without createConfig, it only
// updates an existing config file.
func recordKeychainKeyFile(cred Credential, createConfig bool) {
	name := strings.TrimSpace(cred.Name)
	if name == "" {
		return
	}
	keyPath := strings.TrimSpace(cred.PrivateKeyPath)
	if keyPath != "" && !filepath.IsAbs(keyPath) {
		// A path stored relative to the login directory names a different
		// file from any other directory, so it neither records nor clears.
		return
	}
	fingerprint, err := publicKeySHA256(cred.PrivateKeyPEM)
	if err != nil {
		return
	}
	path, err := config.DefaultWritePath()
	if err != nil {
		return
	}
	_ = config.UpdateAt(context.Background(), path, func(cfg *config.Config, exists bool) error {
		if !exists && !createConfig {
			return config.ErrNotFound
		}
		index := -1
		for i := range cfg.KeychainMetadata {
			if strings.TrimSpace(cfg.KeychainMetadata[i].Name) == name {
				index = i
				break
			}
		}
		entry := config.KeychainMetadata{
			Name:            name,
			KeyID:           strings.TrimSpace(cred.KeyID),
			IssuerID:        strings.TrimSpace(cred.IssuerID),
			KeyType:         normalizedStoredKeyType(cred.KeyType),
			PrivateKeyPath:  keyPath,
			PublicKeySHA256: fingerprint,
		}
		if index >= 0 {
			entry.ModifiedAt = cfg.KeychainMetadata[index].ModifiedAt
			if cfg.KeychainMetadata[index] == entry {
				return nil
			}
		}
		if !keyFileHolds(keyPath, fingerprint) {
			if index >= 0 {
				cfg.KeychainMetadata[index].PrivateKeyPath = ""
				cfg.KeychainMetadata[index].PublicKeySHA256 = ""
			}
		} else if index < 0 {
			cfg.KeychainMetadata = append(cfg.KeychainMetadata, entry)
		} else {
			cfg.KeychainMetadata[index] = entry
		}
		return nil
	})
}

// keyFileHolds reports whether the key file at keyPath holds the private key
// whose public key has the given SHA-256.
func keyFileHolds(keyPath, fingerprint string) bool {
	if keyPath == "" {
		return false
	}
	privateKeyPEM, err := ReadValidatedKeyFile(keyPath)
	if err != nil {
		return false
	}
	got, err := publicKeySHA256(string(privateKeyPEM))
	return err == nil && got == fingerprint
}

// credentialsFromRecordedKeyFile returns the named keychain credential from
// the key file its metadata records, if that file still holds the same key.
func credentialsFromRecordedKeyFile(name string) (*config.Config, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, false
	}
	entry, ok := loadStoredKeychainMetadata()[name]
	if !ok || entry.PrivateKeyPath == "" || entry.PublicKeySHA256 == "" || entry.KeyID == "" {
		return nil, false
	}
	if entry.IssuerID == "" && !config.IsIndividualCredentialKeyType(entry.KeyType) {
		return nil, false
	}
	if keychainHoldsAnotherKey(entry) || keychainLacksCredential(name) {
		return nil, false
	}
	privateKeyPEMBytes, err := ReadValidatedKeyFile(entry.PrivateKeyPath)
	if err != nil {
		return nil, false
	}
	privateKeyPEM := string(privateKeyPEMBytes)
	if fingerprint, err := publicKeySHA256(privateKeyPEM); err != nil || fingerprint != entry.PublicKeySHA256 {
		return nil, false
	}
	return &config.Config{
		KeyID:          entry.KeyID,
		IssuerID:       entry.IssuerID,
		PrivateKeyPath: entry.PrivateKeyPath,
		PrivateKeyPEM:  privateKeyPEM,
		KeyType:        normalizedStoredKeyType(entry.KeyType),
		DefaultKeyName: name,
	}, true
}

// keychainHoldsAnotherKey reports whether the keychain credential was replaced
// since entry was recorded. A login with another ASC_CONFIG_PATH does that and
// leaves entry as it was. It compares details the keychain shows without
// approval; a credential that shows none counts as the same.
func keychainHoldsAnotherKey(entry config.KeychainMetadata) bool {
	kr, err := keyringOpener()
	if err != nil {
		return false
	}
	metadata, err := kr.GetMetadata(keyringKey(entry.Name))
	if err != nil || metadata.Item == nil {
		return false
	}
	current := parseCredentialMetadataDescription(metadata.Description)
	return hasCredentialMetadata(current) &&
		!credentialMetadataMatchesPayload(current, credentialPayload{KeyID: entry.KeyID, IssuerID: entry.IssuerID, KeyType: entry.KeyType})
}

// keychainLacksCredential reports whether every keychain could be listed and
// none holds the named credential, so the profile was removed since its key
// file was recorded. A failed listing says nothing about the profile. It lists
// because keyring reports any failed metadata query as a missing item.
func keychainLacksCredential(name string) bool {
	for _, opener := range []func() (keyring.Keyring, error){keyringOpener, legacyKeyringOpener} {
		kr, err := opener()
		if isKeyringUnavailable(err) {
			continue
		}
		if err != nil {
			return false
		}
		names, err := keychainCredentialNames(kr)
		if err != nil || slices.Contains(names, name) {
			return false
		}
	}
	return true
}

func metadataRequiresSecretRead(err error) bool {
	return errors.Is(err, keyring.ErrMetadataNeedsCredentials) ||
		errors.Is(err, keyring.ErrMetadataNotSupported)
}

func keyringItemForCredential(name string, payload credentialPayload) (keyring.Item, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return keyring.Item{}, fmt.Errorf("failed to encode credentials: %w", err)
	}
	return keyring.Item{
		Key:         keyringKey(name),
		Data:        data,
		Label:       keyringLabel(name),
		Description: credentialMetadataDescription(payload),
	}, nil
}

func storeInKeychain(name string, payload credentialPayload) error {
	kr, err := keyringOpener()
	if err != nil {
		return err
	}
	return storeInKeyring(kr, name, payload)
}

func storeInKeyring(kr keyring.Keyring, name string, payload credentialPayload) error {
	item, err := keyringItemForCredential(name, payload)
	if err != nil {
		return err
	}
	return WrapKeychainAccessError(kr.Set(item), keychainApprovalCommand, bypassKeychainEnv)
}

func listFromKeychain() ([]Credential, error) {
	kr, err := keyringOpener()
	if err != nil {
		return nil, err
	}
	credentials, err := listFromKeyring(kr)
	if err != nil {
		return nil, err
	}

	legacy, err := listFromLegacyKeychain()
	if errors.Is(err, ErrKeychainInteractionNotAllowed) {
		return nil, err
	}
	if err == nil && len(legacy) > 0 {
		existing := make(map[string]struct{}, len(credentials))
		for _, cred := range credentials {
			existing[cred.Name] = struct{}{}
		}

		var toMigrate []Credential
		for _, cred := range legacy {
			if _, ok := existing[cred.Name]; ok {
				_ = removeFromLegacyKeychain(cred.Name)
				continue
			}
			credentials = append(credentials, cred)
			toMigrate = append(toMigrate, cred)
		}

		if len(toMigrate) > 0 {
			migrateLegacyCredentials(toMigrate)
		}
	}
	defaultName, _ := defaultName()
	if strings.TrimSpace(defaultName) == "" && len(credentials) == 1 {
		credentials[0].IsDefault = true
	}
	return credentials, nil
}

func listCredentialSummariesFromKeychain() ([]Credential, error) {
	kr, err := keyringOpener()
	if err != nil {
		return nil, err
	}
	credentials, err := listCredentialSummariesFromKeyring(kr)
	if err != nil {
		return nil, err
	}

	if !legacyKeychainMarkedEmpty() {
		legacy, err := listCredentialSummariesFromLegacyKeychain()
		if err == nil {
			if len(legacy) == 0 {
				markLegacyKeychainEmpty()
			} else {
				existing := make(map[string]struct{}, len(credentials))
				for _, cred := range credentials {
					existing[cred.Name] = struct{}{}
				}
				for _, cred := range legacy {
					if _, ok := existing[cred.Name]; ok {
						continue
					}
					credentials = append(credentials, cred)
				}
			}
		}
	}

	defaultName, _ := defaultName()
	if strings.TrimSpace(defaultName) == "" && len(credentials) == 1 {
		credentials[0].IsDefault = true
	}
	return credentials, nil
}

func listFromLegacyKeychain() ([]Credential, error) {
	kr, err := legacyKeyringOpener()
	if err != nil {
		return nil, err
	}
	return listFromKeyring(kr)
}

func listCredentialSummariesFromLegacyKeychain() ([]Credential, error) {
	kr, err := legacyKeyringOpener()
	if err != nil {
		return nil, err
	}
	return listCredentialSummariesFromKeyring(kr)
}

func listCredentialSummariesFromKeyring(kr keyring.Keyring) ([]Credential, error) {
	keys, err := kr.Keys()
	if err != nil {
		return nil, err
	}

	defaultName, _ := defaultName()
	storedMetadata := loadStoredKeychainMetadata()
	credentials := []Credential{}
	for _, key := range keys {
		if !strings.HasPrefix(key, keyringItemPrefix) {
			continue
		}
		metadata, err := kr.GetMetadata(key)
		if err != nil {
			if errors.Is(err, keyring.ErrKeyNotFound) {
				continue
			}
			if metadataRequiresSecretRead(err) {
				return listFromKeyring(kr)
			}
			return nil, err
		}
		if metadata.Item == nil {
			return listFromKeyring(kr)
		}
		name := strings.TrimPrefix(key, keyringItemPrefix)
		summary := parseCredentialMetadataDescription(metadata.Description)
		if !hasCredentialMetadata(summary) {
			if stored, ok := storedMetadata[name]; ok && storedKeychainMetadataMatches(stored, metadata.ModificationTime) {
				summary = storedKeychainMetadataSummary(stored)
			}
		}
		credentials = append(credentials, Credential{
			Name:      name,
			KeyID:     summary.KeyID,
			IssuerID:  summary.IssuerID,
			KeyType:   normalizedStoredKeyType(summary.KeyType),
			IsDefault: name == defaultName,
			Source:    "keychain",
		})
	}

	return credentials, nil
}

func listFromKeyring(kr keyring.Keyring) ([]Credential, error) {
	keys, err := kr.Keys()
	if err != nil {
		return nil, err
	}

	defaultName, _ := defaultName()
	storedMetadata := loadStoredKeychainMetadata()
	credentials := []Credential{}
	for _, key := range keys {
		if !strings.HasPrefix(key, keyringItemPrefix) {
			continue
		}
		cred, found, err := credentialFromKeyringKey(kr, key, defaultName, storedMetadata)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		credentials = append(credentials, cred)
	}

	return credentials, nil
}

// credentialFromKeyringKey reads one stored credential, including its secret.
// It reports found=false when the item disappeared between listing and read.
func credentialFromKeyringKey(
	kr keyring.Keyring,
	key string,
	defaultName string,
	storedMetadata map[string]config.KeychainMetadata,
) (Credential, bool, error) {
	item, err := kr.Get(key)
	if err != nil {
		if errors.Is(err, keyring.ErrKeyNotFound) {
			return Credential{}, false, nil
		}
		return Credential{}, false, err
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		return Credential{}, false, &InvalidKeychainEntryError{Key: key, Name: strings.TrimPrefix(key, keyringItemPrefix), Err: err}
	}
	name := strings.TrimPrefix(key, keyringItemPrefix)
	descriptionMetadata := parseCredentialMetadataDescription(item.Description)
	metadataNeedsBackfill := !hasCredentialMetadata(descriptionMetadata)
	metadataModifiedAt := time.Time{}
	if metadataNeedsBackfill {
		if metadataInfo, metadataErr := kr.GetMetadata(key); metadataErr == nil {
			metadataModifiedAt = metadataInfo.ModificationTime
		}
		if storedMetadata == nil {
			storedMetadata = loadStoredKeychainMetadata()
		}
		if stored, ok := storedMetadata[name]; ok &&
			storedKeychainMetadataMatches(stored, metadataModifiedAt) &&
			credentialMetadataMatchesPayload(storedKeychainMetadataSummary(stored), payload) {
			metadataNeedsBackfill = false
		}
	}
	needsRewrite := false
	if strings.TrimSpace(payload.PrivateKeyPEM) == "" {
		if privateKeyPEM, err := loadPrivateKeyPEMForStorage(payload.PrivateKeyPath); err == nil && strings.TrimSpace(privateKeyPEM) != "" {
			payload.PrivateKeyPEM = privateKeyPEM
			needsRewrite = true
			metadataNeedsBackfill = false
		}
	}
	if needsRewrite {
		updatedItem, marshalErr := keyringItemForCredential(name, payload)
		if marshalErr == nil {
			_ = kr.Set(updatedItem)
		}
	}
	return Credential{
		Name:                  name,
		KeyID:                 payload.KeyID,
		IssuerID:              payload.IssuerID,
		PrivateKeyPath:        payload.PrivateKeyPath,
		PrivateKeyPEM:         payload.PrivateKeyPEM,
		KeyType:               normalizedStoredKeyType(payload.KeyType),
		IsDefault:             name == defaultName,
		Source:                "keychain",
		MetadataNeedsBackfill: metadataNeedsBackfill,
		MetadataModifiedAt:    metadataModifiedAt,
	}, true, nil
}

func migrateLegacyCredentials(credentials []Credential) {
	for _, cred := range credentials {
		payload := credentialPayload{
			KeyID:          cred.KeyID,
			IssuerID:       cred.IssuerID,
			PrivateKeyPath: cred.PrivateKeyPath,
			PrivateKeyPEM:  cred.PrivateKeyPEM,
			KeyType:        normalizedStoredKeyType(cred.KeyType),
		}
		if err := storeInKeychain(cred.Name, payload); err != nil {
			continue
		}
		_ = removeFromLegacyKeychain(cred.Name)
	}
}

func removeFromKeyring(opener func() (keyring.Keyring, error), name string) error {
	kr, err := opener()
	if err != nil {
		return err
	}
	return kr.Remove(keyringKey(name))
}

func removeFromKeychain(name string) error {
	return removeFromKeyring(keyringOpener, name)
}

func removeFromLegacyKeychain(name string) error {
	return removeFromKeyring(legacyKeyringOpener, name)
}

func removeAllFromKeyring(opener func() (keyring.Keyring, error)) error {
	kr, err := opener()
	if err != nil {
		return err
	}
	keys, err := kr.Keys()
	if err != nil {
		return err
	}
	for _, key := range keys {
		if strings.HasPrefix(key, keyringItemPrefix) {
			if err := kr.Remove(key); err != nil {
				return err
			}
		}
	}
	return nil
}

func removeAllFromKeychain() error {
	return removeAllFromKeyring(keyringOpener)
}

func removeAllFromLegacyKeychain() error {
	return removeAllFromKeyring(legacyKeyringOpener)
}
