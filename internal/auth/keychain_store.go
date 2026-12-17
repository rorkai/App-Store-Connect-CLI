package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/99designs/keyring"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// StoreCredentialsWithKeyType stores credentials with an explicit App Store Connect key type.
func StoreCredentialsWithKeyType(name, keyID, issuerID, keyPath, keyType string) error {
	if keyPath != "" && !filepath.IsAbs(keyPath) {
		absPath, err := filepath.Abs(keyPath)
		if err != nil {
			return fmt.Errorf("resolve private key path: %w", err)
		}
		keyPath = absPath
	}
	payload := credentialPayload{
		KeyID:          keyID,
		IssuerID:       issuerID,
		PrivateKeyPath: keyPath,
		KeyType:        normalizedStoredKeyType(keyType),
	}
	if privateKeyPEM, err := loadPrivateKeyPEMForStorage(keyPath); err == nil && strings.TrimSpace(privateKeyPEM) != "" {
		payload.PrivateKeyPEM = privateKeyPEM
	}
	return storeCredentialPayload(name, payload, storeInConfig)
}

// StoreCredentialsPEMWithKeyType stores credentials whose private key is PEM
// text rather than a file. The keychain keeps the PEM itself. When the
// credentials go to a config file instead, the PEM is written to the keys
// directory beside it and its path is returned; otherwise the path is empty.
func StoreCredentialsPEMWithKeyType(name, keyID, issuerID, privateKeyPEM, keyType string) (string, error) {
	payload := credentialPayload{
		KeyID:         keyID,
		IssuerID:      issuerID,
		PrivateKeyPEM: privateKeyPEM,
		KeyType:       normalizedStoredKeyType(keyType),
	}
	writtenPath := ""
	err := storeCredentialPayload(name, payload, func(name string, payload credentialPayload) error {
		_, configPath, err := loadDefaultNameConfig()
		if err != nil && !errors.Is(err, config.ErrNotFound) {
			return err
		}
		writtenPath, err = storePEMInConfigAt(name, payload, configPath)
		return err
	})
	return writtenPath, err
}

// StoreCredentialsPEMConfigAtWithKeyType stores credentials whose private key
// is PEM text in the specified config file, writing the PEM to the keys
// directory beside it, and returns the path of that key file.
func StoreCredentialsPEMConfigAtWithKeyType(name, keyID, issuerID, privateKeyPEM, configPath, keyType string) (string, error) {
	return storePEMInConfigAt(name, credentialPayload{
		KeyID:         keyID,
		IssuerID:      issuerID,
		PrivateKeyPEM: privateKeyPEM,
		KeyType:       normalizedStoredKeyType(keyType),
	}, configPath)
}

// storePEMInConfigAt writes the payload's PEM to the directory auth
// export-to-config uses by default and stores that path in configPath. A key
// file this call created is removed again when the config cannot be saved.
func storePEMInConfigAt(name string, payload credentialPayload, configPath string) (string, error) {
	keyDir, err := resolveMigrationPrivateKeyDir("", configPath)
	if err != nil {
		return "", err
	}
	fileName := migrationPrivateKeyFilename(strings.TrimSpace(name), payload.KeyID)
	keyPath := filepath.Join(keyDir, fileName)
	existed := false
	if file, err := rootfs.OpenFile(keyPath); err == nil {
		existed = true
		_ = file.Close()
	}
	if err := writePrivateKeyPEMFile(keyDir, fileName, payload.PrivateKeyPEM); err != nil {
		return "", err
	}
	payload.PrivateKeyPath = keyPath
	if err := storeInConfigAt(name, payload, configPath); err != nil {
		if !existed {
			err = errors.Join(err, removeCreatedPrivateKeyFile(keyDir, fileName))
		}
		return "", err
	}
	return keyPath, nil
}

func removeCreatedPrivateKeyFile(keyDir, fileName string) error {
	root, err := rootfs.New(keyDir)
	if err != nil {
		return err
	}
	defer root.Close()
	identity, err := root.CaptureFile(fileName)
	if err != nil {
		return err
	}
	return root.RemoveFileIfSameIdentity(fileName, identity)
}

func storeCredentialPayload(name string, payload credentialPayload, storeConfig func(string, credentialPayload) error) error {
	originalName := name
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("credential name is required")
	}
	currentAvailable, legacyAvailable, err := rejectNormalizedCredentialCollision(originalName, name)
	if err != nil {
		return WrapKeychainInteractionError(err, keychainApprovalCommand, bypassKeychainEnv)
	}
	if !currentAvailable {
		return storeConfig(name, payload)
	}
	previousCanonical, previousCanonicalFound, err := currentKeychainItem(name)
	if err != nil {
		if isKeyringUnavailable(err) {
			return storeConfig(name, payload)
		}
		return err
	}

	if err := storeInKeychain(name, payload); err == nil {
		if err := removePreNormalizedKeychainEntries(name, legacyAvailable); err != nil {
			if rollbackErr := restoreCurrentKeychainItem(name, previousCanonical, previousCanonicalFound); rollbackErr != nil {
				return fmt.Errorf("%w; restore canonical credential: %s", err, rollbackErr.Error())
			}
			return err
		}
		// Successfully stored in keychain - remove matching config entry for security
		if err := removeFromConfigIfPresent(name, false); err != nil && !errors.Is(err, config.ErrNotFound) {
			// Log but don't fail - keychain is the authoritative storage
			_ = err
		}
		recordKeychainKeyFile(Credential{
			Name:           name,
			KeyID:          payload.KeyID,
			IssuerID:       payload.IssuerID,
			PrivateKeyPath: payload.PrivateKeyPath,
			PrivateKeyPEM:  payload.PrivateKeyPEM,
			KeyType:        payload.KeyType,
		}, true)
		return saveDefaultName(name)
	} else if !isKeyringUnavailable(err) {
		return err
	}

	return storeConfig(name, payload)
}

func currentKeychainItem(name string) (keyring.Item, bool, error) {
	kr, err := keyringOpener()
	if err != nil {
		return keyring.Item{}, false, err
	}
	item, err := kr.Get(keyringKey(name))
	if errors.Is(err, keyring.ErrKeyNotFound) {
		return keyring.Item{}, false, nil
	}
	if err != nil {
		return keyring.Item{}, false, WrapKeychainAccessError(err, keychainApprovalCommand, bypassKeychainEnv)
	}
	return item, true, nil
}

func restoreCurrentKeychainItem(name string, previous keyring.Item, found bool) error {
	kr, err := keyringOpener()
	if err != nil {
		return err
	}
	if found {
		return kr.Set(previous)
	}
	if err := kr.Remove(keyringKey(name)); err != nil && !errors.Is(err, keyring.ErrKeyNotFound) {
		return err
	}
	return nil
}

type keychainItemSnapshot struct {
	store  keyring.Keyring
	item   keyring.Item
	source string
}

// removePreNormalizedKeychainEntries removes every non-canonical spelling from
// the current and legacy keychains.
// Collision preflight has already established that no distinct usable
// credential will be discarded. If any removal fails, already-removed entries
// are restored so callers can safely retry the normalization.
func removePreNormalizedKeychainEntries(normalizedName string, includeLegacy bool) error {
	current, err := preNormalizedKeychainItems(keyringOpener, normalizedName, "keychain")
	if err != nil {
		return err
	}
	items := current
	if includeLegacy {
		legacy, err := preNormalizedKeychainItems(legacyKeyringOpener, normalizedName, "legacy keychain")
		if err != nil {
			return err
		}
		items = append(items, legacy...)
	}

	_, err = removeKeychainItems(items)
	return err
}

func removeKeychainItems(items []keychainItemSnapshot) ([]keychainItemSnapshot, error) {
	removed := make([]keychainItemSnapshot, 0, len(items))
	for _, snapshot := range items {
		if err := snapshot.store.Remove(snapshot.item.Key); err != nil {
			if errors.Is(err, keyring.ErrKeyNotFound) {
				continue
			}
			removeErr := fmt.Errorf("remove %s credential %q: %w", snapshot.source, snapshot.item.Key, err)
			if rollbackErr := restoreKeychainItems(removed); rollbackErr != nil {
				return removed, fmt.Errorf("%w; restore removed credentials: %s", removeErr, rollbackErr.Error())
			}
			return nil, removeErr
		}
		removed = append(removed, snapshot)
	}
	return removed, nil
}

func preNormalizedKeychainItems(
	opener func() (keyring.Keyring, error),
	normalizedName string,
	source string,
) ([]keychainItemSnapshot, error) {
	return normalizedKeychainItems(opener, normalizedName, false, source)
}

func normalizedKeychainItems(
	opener func() (keyring.Keyring, error),
	normalizedName string,
	includeCanonical bool,
	source string,
) ([]keychainItemSnapshot, error) {
	kr, err := opener()
	if err != nil {
		return nil, fmt.Errorf("list %s credentials: %w", source, err)
	}
	keys, err := kr.Keys()
	if err != nil {
		return nil, fmt.Errorf("list %s credentials: %w", source, err)
	}
	sort.Strings(keys)

	items := make([]keychainItemSnapshot, 0)
	for _, key := range keys {
		if !strings.HasPrefix(key, keyringItemPrefix) {
			continue
		}
		name := strings.TrimPrefix(key, keyringItemPrefix)
		if strings.TrimSpace(name) != normalizedName || (!includeCanonical && name == normalizedName) {
			continue
		}
		item, err := kr.Get(key)
		if errors.Is(err, keyring.ErrKeyNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s credential %q: %w", source, name, err)
		}
		items = append(items, keychainItemSnapshot{store: kr, item: item, source: source})
	}
	return items, nil
}

func restoreKeychainItems(items []keychainItemSnapshot) error {
	errs := make([]error, 0)
	for index := len(items) - 1; index >= 0; index-- {
		snapshot := items[index]
		if err := snapshot.store.Set(snapshot.item); err != nil {
			errs = append(errs, fmt.Errorf("%s credential %q: %w", snapshot.source, snapshot.item.Key, err))
		}
	}
	return errors.Join(errs...)
}

func rejectNormalizedCredentialCollision(originalName, normalizedName string) (bool, bool, error) {
	payloads, currentAvailable, legacyAvailable, err := normalizedCredentialPayloads(normalizedName)
	if err != nil {
		return false, false, err
	}
	names := make([]string, 0, len(payloads))
	for name := range payloads {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) < 2 {
		return currentAvailable, legacyAvailable, nil
	}

	first := payloads[names[0]]
	for _, name := range names[1:] {
		if credentialPayloadsMatch(first, payloads[name]) {
			continue
		}
		return currentAvailable, legacyAvailable, fmt.Errorf(
			"credential profile name %q conflicts with existing normalized profile %q; "+
				"remove the existing profile with 'asc auth logout --name %q --confirm' and retry",
			originalName,
			normalizedName,
			normalizedName,
		)
	}
	return currentAvailable, legacyAvailable, nil
}

func normalizedCredentialPayloads(normalizedName string) (map[string]credentialPayload, bool, bool, error) {
	payloads := make(map[string]credentialPayload)
	seen := make(map[string]struct{})

	current, err := keyringOpener()
	if err != nil {
		if isKeyringUnavailable(err) {
			return payloads, false, false, nil
		}
		return nil, false, false, err
	}
	if err := collectNormalizedCredentialPayloads(current, normalizedName, payloads, seen); err != nil {
		if isKeyringUnavailable(err) {
			return payloads, false, false, nil
		}
		return nil, false, false, err
	}

	legacy, err := legacyKeyringOpener()
	if err != nil {
		if isKeyringUnavailable(err) {
			return payloads, true, false, nil
		}
		return nil, false, false, err
	}
	if err := collectNormalizedCredentialPayloads(legacy, normalizedName, payloads, seen); err != nil {
		if isKeyringUnavailable(err) {
			return payloads, true, false, nil
		}
		return nil, false, false, err
	}
	return payloads, true, true, nil
}

func collectNormalizedCredentialPayloads(
	kr keyring.Keyring,
	normalizedName string,
	payloads map[string]credentialPayload,
	seen map[string]struct{},
) error {
	keys, err := kr.Keys()
	if err != nil {
		return err
	}
	for _, key := range keys {
		if !strings.HasPrefix(key, keyringItemPrefix) {
			continue
		}
		name := strings.TrimPrefix(key, keyringItemPrefix)
		if strings.TrimSpace(name) != normalizedName {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		payload, found, err := credentialPayloadForCollision(kr, name)
		if err != nil {
			return err
		}
		if found {
			seen[name] = struct{}{}
			payloads[name] = payload
		}
	}
	return nil
}

func credentialPayloadForCollision(kr keyring.Keyring, name string) (credentialPayload, bool, error) {
	item, err := kr.Get(keyringKey(name))
	if errors.Is(err, keyring.ErrKeyNotFound) {
		return credentialPayload{}, false, nil
	}
	if err != nil {
		return credentialPayload{}, false, err
	}
	var payload credentialPayload
	if err := json.Unmarshal(item.Data, &payload); err != nil {
		return credentialPayload{}, false, nil
	}
	if !completeCredentialPayload(payload) {
		return credentialPayload{}, false, nil
	}
	return payload, true, nil
}

func completeCredentialPayload(payload credentialPayload) bool {
	if strings.TrimSpace(payload.KeyID) == "" || !config.IsValidCredentialKeyType(payload.KeyType) {
		return false
	}
	if !config.IsIndividualCredentialKeyType(payload.KeyType) && strings.TrimSpace(payload.IssuerID) == "" {
		return false
	}
	// Credential resolution prefers embedded key material over the key path,
	// so a present-but-invalid PEM makes the entry unusable at auth time even
	// when a key path is also stored.
	if strings.TrimSpace(payload.PrivateKeyPEM) != "" {
		_, err := LoadPrivateKeyFromPEM([]byte(payload.PrivateKeyPEM))
		return err == nil
	}
	if strings.TrimSpace(payload.PrivateKeyPath) == "" {
		return false
	}
	// Path-only entries must satisfy the same parsing and permission checks as
	// production client creation before they can block normalization repair.
	return ValidateKeyFile(payload.PrivateKeyPath) == nil
}

func credentialPayloadsMatch(first, second credentialPayload) bool {
	firstKeyType := config.NormalizeCredentialKeyType(first.KeyType)
	secondKeyType := config.NormalizeCredentialKeyType(second.KeyType)
	if first.KeyID != second.KeyID || firstKeyType != secondKeyType {
		return false
	}
	if firstKeyType != config.CredentialKeyTypeIndividual && first.IssuerID != second.IssuerID {
		return false
	}

	firstPEM := credentialPrivateKeyForComparison(first)
	secondPEM := credentialPrivateKeyForComparison(second)
	if firstPEM != "" && secondPEM != "" {
		firstKey, firstErr := LoadPrivateKeyFromPEM([]byte(firstPEM))
		secondKey, secondErr := LoadPrivateKeyFromPEM([]byte(secondPEM))
		if firstErr == nil && secondErr == nil {
			return firstKey.Equal(secondKey)
		}
		return firstPEM == secondPEM
	}
	return first.PrivateKeyPath == second.PrivateKeyPath
}

func credentialPrivateKeyForComparison(payload credentialPayload) string {
	if strings.TrimSpace(payload.PrivateKeyPEM) != "" {
		return payload.PrivateKeyPEM
	}
	privateKeyPEM, err := loadPrivateKeyPEMForStorage(payload.PrivateKeyPath)
	if err != nil || strings.TrimSpace(privateKeyPEM) == "" {
		return ""
	}
	return privateKeyPEM
}

// StoreCredentialsConfigWithKeyType stores credentials in the config file only
// with an explicit key type. It writes to ASC_CONFIG_PATH when set, matching
// where reads look, and otherwise to the global config.
func StoreCredentialsConfigWithKeyType(name, keyID, issuerID, keyPath, keyType string) error {
	path, err := config.DefaultWritePath()
	if err != nil {
		return err
	}
	return StoreCredentialsConfigAtWithKeyType(name, keyID, issuerID, keyPath, path, keyType)
}

// StoreCredentialsConfigAt stores credentials in the specified config file.
func StoreCredentialsConfigAt(name, keyID, issuerID, keyPath, configPath string) error {
	return StoreCredentialsConfigAtWithKeyType(name, keyID, issuerID, keyPath, configPath, config.CredentialKeyTypeTeam)
}

// StoreCredentialsConfigAtWithKeyType stores credentials in the specified config file with an explicit key type.
func StoreCredentialsConfigAtWithKeyType(name, keyID, issuerID, keyPath, configPath, keyType string) error {
	payload := credentialPayload{
		KeyID:          keyID,
		IssuerID:       issuerID,
		PrivateKeyPath: keyPath,
		KeyType:        normalizedStoredKeyType(keyType),
	}
	return storeInConfigAt(name, payload, configPath)
}

func normalizedStoredKeyType(keyType string) string {
	normalized := config.NormalizeCredentialKeyType(keyType)
	if normalized == config.CredentialKeyTypeTeam {
		return ""
	}
	return normalized
}
