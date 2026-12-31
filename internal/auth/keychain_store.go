package auth

import (
	"context"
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
	created, err := writePrivateKeyPEMFile(keyDir, fileName, payload.PrivateKeyPEM)
	if err != nil {
		return "", err
	}
	payload.PrivateKeyPath = keyPath
	if err := storeInConfigAt(name, payload, configPath); err != nil {
		if created {
			err = errors.Join(err, removeCreatedPrivateKeyFile(keyDir, fileName))
		}
		return "", err
	}
	return keyPath, nil
}

// DefaultProfileSaveError reports credentials that are stored in the system
// keychain under Name but could not be made the default profile.
//
// The keychain write is kept: the stored credentials work when the profile is
// selected by name, while undoing the write needs further keychain writes
// that can fail and would not bring back a config entry already removed.
type DefaultProfileSaveError struct {
	Name string
	Err  error
	// ConfigEntryKept means an older config entry named Name could not be
	// removed, in a store that reads its config entries before the keychain.
	ConfigEntryKept bool
}

func (e *DefaultProfileSaveError) Error() string {
	message := fmt.Sprintf("credentials are stored in the system keychain as profile %q, but making it the default profile failed", e.Name)
	if e.ConfigEntryKept {
		message += " and the older entry of that name in the config file could not be removed"
	}
	return message + ": " + e.Err.Error()
}

func (e *DefaultProfileSaveError) Unwrap() error { return e.Err }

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
	preflight, err := preflightKeychainStore(originalName, name)
	if err != nil {
		return WrapKeychainAccessError(err, keychainApprovalCommand, bypassKeychainEnv)
	}
	if !preflight.currentAvailable {
		return storeConfig(name, payload)
	}
	if len(preflight.preNormalizedItems) > 0 && !preflight.previousCanonicalFound {
		item, err := preflight.current.Get(keyringKey(name))
		if err == nil {
			preflight.previousCanonical = item
			preflight.previousCanonicalFound = true
		} else if !errors.Is(err, keyring.ErrKeyNotFound) {
			if isKeyringUnavailable(err) {
				return storeConfig(name, payload)
			}
			return keychainWriteError{WrapKeychainAccessError(err, keychainApprovalCommand, bypassKeychainEnv)}
		}
	}

	if err := storeInKeyring(preflight.current, name, payload); err == nil {
		if len(preflight.preNormalizedItems) > 0 {
			if _, err := removeKeychainItems(preflight.preNormalizedItems); err != nil {
				err = keychainWriteError{WrapKeychainAccessError(err, keychainApprovalCommand, bypassKeychainEnv)}
				if rollbackErr := restoreKeychainItem(preflight.current, name, preflight.previousCanonical, preflight.previousCanonicalFound); rollbackErr != nil {
					return fmt.Errorf("%w; restore canonical credential: %s", err, rollbackErr.Error())
				}
				return err
			}
		}
		// Removing the only profile of a repo config would make ConfigStorePath
		// select the global config, so the path is found first.
		defaultPath, defaultErr := ConfigStorePath()
		// Successfully stored in keychain - remove matching config entry for security
		if err := removeFromConfigIfPresent(context.Background(), name, false, true); err != nil && !errors.Is(err, config.ErrNotFound) {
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
		if defaultErr == nil {
			defaultErr = saveDefaultNameAt(name, defaultPath)
		}
		if defaultErr != nil {
			return &DefaultProfileSaveError{Name: name, Err: defaultErr}
		}
		return nil
	} else if !isKeyringUnavailable(err) {
		return keychainWriteError{err}
	}

	return storeConfig(name, payload)
}

func restoreKeychainItem(kr keyring.Keyring, name string, previous keyring.Item, found bool) error {
	if kr == nil {
		var err error
		kr, err = keyringOpener()
		if err != nil {
			return err
		}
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

type keychainStorePreflight struct {
	current                keyring.Keyring
	currentAvailable       bool
	previousCanonical      keyring.Item
	previousCanonicalFound bool
	preNormalizedItems     []keychainItemSnapshot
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

func preflightKeychainStore(originalName, normalizedName string) (keychainStorePreflight, error) {
	payloads := make(map[string]credentialPayload)
	seen := make(map[string]struct{})
	var preflight keychainStorePreflight

	current, err := keyringOpener()
	if err != nil {
		if isKeyringUnavailable(err) {
			return preflight, nil
		}
		return keychainStorePreflight{}, keychainWriteError{err}
	}
	preflight.current = current
	preflight.currentAvailable = true

	currentItems, previousCanonical, previousCanonicalFound, err := collectNormalizedStoreItems(current, normalizedName, "keychain", true, payloads, seen)
	if err != nil {
		if isKeyringUnavailable(err) {
			return keychainStorePreflight{}, nil
		}
		return keychainStorePreflight{}, keychainWriteError{err}
	}
	preflight.previousCanonical = previousCanonical
	preflight.previousCanonicalFound = previousCanonicalFound
	preflight.preNormalizedItems = append(preflight.preNormalizedItems, currentItems...)

	legacy, err := legacyKeyringOpener()
	if err != nil {
		if !isKeyringUnavailable(err) {
			return keychainStorePreflight{}, keychainWriteError{err}
		}
	} else {
		legacyItems, _, _, err := collectNormalizedStoreItems(legacy, normalizedName, "legacy keychain", false, payloads, seen)
		if err != nil {
			if !isKeyringUnavailable(err) {
				return keychainStorePreflight{}, keychainWriteError{err}
			}
		} else {
			preflight.preNormalizedItems = append(preflight.preNormalizedItems, legacyItems...)
		}
	}

	if err := checkNormalizedCredentialCollision(originalName, normalizedName, payloads); err != nil {
		return preflight, err
	}
	return preflight, nil
}

func checkNormalizedCredentialCollision(originalName, normalizedName string, payloads map[string]credentialPayload) error {
	names := make([]string, 0, len(payloads))
	for name := range payloads {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) < 2 {
		return nil
	}

	first := payloads[names[0]]
	for _, name := range names[1:] {
		if credentialPayloadsMatch(first, payloads[name]) {
			continue
		}
		return &ProfileNameConflictError{Name: originalName, Existing: normalizedName}
	}
	return nil
}

func collectNormalizedStoreItems(
	kr keyring.Keyring,
	normalizedName string,
	source string,
	captureCanonical bool,
	payloads map[string]credentialPayload,
	seen map[string]struct{},
) ([]keychainItemSnapshot, keyring.Item, bool, error) {
	keys, err := kr.Keys()
	if err != nil {
		return nil, keyring.Item{}, false, err
	}
	sort.Strings(keys)

	var (
		preNormalized  []keychainItemSnapshot
		canonical      keyring.Item
		canonicalFound bool
	)
	for _, key := range keys {
		if !strings.HasPrefix(key, keyringItemPrefix) {
			continue
		}
		name := strings.TrimPrefix(key, keyringItemPrefix)
		if strings.TrimSpace(name) != normalizedName {
			continue
		}
		if !captureCanonical && name == normalizedName {
			if _, exists := seen[name]; exists {
				continue
			}
		}
		item, err := kr.Get(key)
		if errors.Is(err, keyring.ErrKeyNotFound) {
			continue
		}
		if err != nil {
			return nil, keyring.Item{}, false, err
		}
		if name == normalizedName {
			if captureCanonical {
				canonical = item
				canonicalFound = true
			}
		} else {
			preNormalized = append(preNormalized, keychainItemSnapshot{store: kr, item: item, source: source})
		}
		if _, exists := seen[name]; exists {
			continue
		}
		if payload, ok := parseCompleteCredentialPayload(item.Data); ok {
			seen[name] = struct{}{}
			payloads[name] = payload
		}
	}
	return preNormalized, canonical, canonicalFound, nil
}

func parseCompleteCredentialPayload(data []byte) (credentialPayload, bool) {
	var payload credentialPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return credentialPayload{}, false
	}
	if !completeCredentialPayload(payload) {
		return credentialPayload{}, false
	}
	return payload, true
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
