package web

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/99designs/keyring"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/testguard"
)

const (
	webPasswordKeyringService = "asc-web-password"
	webPasswordKeyPrefix      = "asc:web-password:"
)

// ErrPasswordStoreUnavailable indicates that native credential storage is
// unavailable or intentionally bypassed. Web login can continue without it.
var ErrPasswordStoreUnavailable = errors.New("native password store unavailable")

var (
	errPasswordStoreLockUnavailable = errors.New("shared password-store lock unavailable")
	errPasswordStoreLockTimedOut    = errors.New("another asc process is still waiting on a Keychain prompt for the saved Apple Account password; answer that prompt (choose Always Allow), then retry")
)

// passwordStoreLockWaitTimeout covers a person answering a Keychain dialog in
// another process, which takes far longer than the session-file lock wait.
var passwordStoreLockWaitTimeout = 90 * time.Second

// withLockedPasswordKeyring serializes native password-store operations across
// concurrent processes using a shared per-user advisory lock file before
// opening the keyring. Writes fail closed when the lock cannot be created;
// reads fall back to an unlocked read, as before the lock existed.
func withLockedPasswordKeyring(write bool, fn func(keyring.Keyring) error) error {
	release, err := acquirePasswordStoreLock()
	switch {
	case err == nil:
		defer release()
	case errors.Is(err, errLockFileTimedOut):
		return errPasswordStoreLockTimedOut
	case write:
		return errPasswordStoreLockUnavailable
	}

	kr, err := passwordKeyringOpen()
	if err != nil {
		return fmt.Errorf("open native password store: %w", err)
	}
	return fn(kr)
}

func acquirePasswordStoreLock() (func(), error) {
	dir := strings.TrimSpace(sessionSharedLockRoot())
	if dir == "" {
		return nil, errLockFileUnusable
	}
	path := filepath.Join(dir, sessionSharedLockDirName(), "password-store.lock")
	return acquireSharedLockFileWithin(path, passwordStoreLockWaitTimeout)
}

var passwordKeyringOpen = func() (keyring.Keyring, error) {
	return testguard.OpenKeyring(keyring.Config{
		ServiceName:                    webPasswordKeyringService,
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
	})
}

func passwordStoreError(err error) error {
	return auth.WrapKeychainAccessError(err, "asc web auth login", "ASC_BYPASS_KEYCHAIN")
}

// PasswordStoreBypassed reports whether native credential-store access is
// intentionally disabled for this process.
func PasswordStoreBypassed() bool {
	return auth.ShouldBypassKeychain()
}

func normalizedPasswordAppleID(appleID string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(appleID))
	if normalized == "" {
		return "", fmt.Errorf("apple id is required")
	}
	return normalized, nil
}

func passwordItemKey(appleID string) (string, error) {
	normalized, err := normalizedPasswordAppleID(appleID)
	if err != nil {
		return "", err
	}
	return webPasswordKeyPrefix + normalized, nil
}

// LoadPassword loads a password for one Apple Account from the native
// credential store. It never falls back to a file-backed store.
func LoadPassword(appleID string) (string, bool, error) {
	if PasswordStoreBypassed() {
		return "", false, nil
	}
	key, err := passwordItemKey(appleID)
	if err != nil {
		return "", false, err
	}
	var (
		password string
		ok       bool
	)
	err = withLockedPasswordKeyring(false, func(kr keyring.Keyring) error {
		item, err := kr.Get(key)
		if errors.Is(err, keyring.ErrKeyNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read native password store: %w", passwordStoreError(err))
		}
		if len(item.Data) == 0 {
			return nil
		}
		password = string(item.Data)
		ok = true
		return nil
	})
	if err != nil {
		return "", false, err
	}
	return password, ok, nil
}

// PasswordStored reports whether a password exists for one Apple Account.
func PasswordStored(appleID string) (bool, error) {
	if PasswordStoreBypassed() {
		return false, nil
	}
	key, err := passwordItemKey(appleID)
	if err != nil {
		return false, err
	}
	var stored bool
	err = withLockedPasswordKeyring(false, func(kr keyring.Keyring) error {
		if _, err := kr.GetMetadata(key); errors.Is(err, keyring.ErrKeyNotFound) {
			return nil
		} else if errors.Is(err, keyring.ErrMetadataNeedsCredentials) || errors.Is(err, keyring.ErrMetadataNotSupported) {
			// Some native backends cannot query existence without retrieving the
			// credential. Preserve status behavior there while keeping macOS
			// Keychain's metadata-only path secret-free.
			if _, err := kr.Get(key); errors.Is(err, keyring.ErrKeyNotFound) {
				return nil
			} else if err != nil {
				return fmt.Errorf("check native password store: %w", passwordStoreError(err))
			}
			stored = true
			return nil
		} else if err != nil {
			return fmt.Errorf("check native password store: %w", passwordStoreError(err))
		}
		stored = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return stored, nil
}

// StorePassword saves a password for one Apple Account in the native
// credential store. The caller is responsible for only storing passwords that
// have already authenticated successfully.
func StorePassword(appleID, password string) error {
	if PasswordStoreBypassed() {
		return ErrPasswordStoreUnavailable
	}
	normalized, err := normalizedPasswordAppleID(appleID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(password) == "" {
		return fmt.Errorf("password is required")
	}
	key, err := passwordItemKey(normalized)
	if err != nil {
		return err
	}
	return withLockedPasswordKeyring(true, func(kr keyring.Keyring) error {
		if err := kr.Set(keyring.Item{
			Key:         key,
			Data:        []byte(password),
			Label:       "ASC Apple Account Password (" + normalized + ")",
			Description: "Password saved by asc web auth",
		}); err != nil {
			return fmt.Errorf("store native password: %w", passwordStoreError(err))
		}
		return nil
	})
}

// DeletePassword removes the password for one Apple Account.
func DeletePassword(appleID string) error {
	if PasswordStoreBypassed() {
		return ErrPasswordStoreUnavailable
	}
	key, err := passwordItemKey(appleID)
	if err != nil {
		return err
	}
	return withLockedPasswordKeyring(true, func(kr keyring.Keyring) error {
		if err := kr.Remove(key); err != nil && !errors.Is(err, keyring.ErrKeyNotFound) {
			return fmt.Errorf("delete native password: %w", passwordStoreError(err))
		}
		return nil
	})
}

// DeleteAllPasswords removes every password saved by asc web auth.
func DeleteAllPasswords() error {
	if PasswordStoreBypassed() {
		return ErrPasswordStoreUnavailable
	}
	return withLockedPasswordKeyring(true, func(kr keyring.Keyring) error {
		keys, err := kr.Keys()
		if err != nil {
			return fmt.Errorf("list native passwords: %w", passwordStoreError(err))
		}
		for _, key := range keys {
			if !strings.HasPrefix(key, webPasswordKeyPrefix) {
				continue
			}
			if err := kr.Remove(key); err != nil && !errors.Is(err, keyring.ErrKeyNotFound) {
				return fmt.Errorf("delete native password: %w", passwordStoreError(err))
			}
		}
		return nil
	})
}
