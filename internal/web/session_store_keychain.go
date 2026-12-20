package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/99designs/keyring"
)

func keyringSessionItem(key string) string {
	return webSessionKeyPrefix + key
}

func isKeyringUnavailable(err error) bool {
	return errors.Is(err, keyring.ErrNoAvailImpl)
}

func newPersistedSessionStore() persistedSessionStore {
	return persistedSessionStore{
		Version:  webSessionCacheVersion,
		Sessions: map[string]persistedSession{},
	}
}

func normalizePersistedSessionStore(store persistedSessionStore) persistedSessionStore {
	if store.Version == 0 {
		store.Version = webSessionCacheVersion
	}
	if store.Sessions == nil {
		store.Sessions = map[string]persistedSession{}
	}
	return store
}

func resolvePersistedSessionStoreLastKey(store persistedSessionStore) (string, bool) {
	store = normalizePersistedSessionStore(store)
	if key := strings.TrimSpace(store.LastKey); key != "" {
		if _, ok := store.Sessions[key]; ok {
			return key, true
		}
	}
	if len(store.Sessions) == 0 {
		return "", false
	}
	keys := make([]string, 0, len(store.Sessions))
	for key := range store.Sessions {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return "", false
	}
	sort.Slice(keys, func(i, j int) bool {
		left := store.Sessions[keys[i]].UpdatedAt
		right := store.Sessions[keys[j]].UpdatedAt
		if left.Equal(right) {
			return keys[i] < keys[j]
		}
		return left.After(right)
	})
	return keys[0], true
}

func readLegacySessionFromKeyring(kr keyring.Keyring, key string) (persistedSession, bool, error) {
	item, err := kr.Get(keyringSessionItem(key))
	if err != nil {
		if errors.Is(err, keyring.ErrKeyNotFound) {
			return persistedSession{}, false, nil
		}
		return persistedSession{}, false, err
	}
	var sess persistedSession
	if err := json.Unmarshal(item.Data, &sess); err != nil {
		return persistedSession{}, false, fmt.Errorf("failed to decode keychain session: %w", err)
	}
	if sess.Version != webSessionCacheVersion {
		return persistedSession{}, false, nil
	}
	return sess, true, nil
}

func readLegacyLastKeyFromKeyring(kr keyring.Keyring) (string, bool, error) {
	item, err := kr.Get(webSessionLastKeyItem)
	if err != nil {
		if errors.Is(err, keyring.ErrKeyNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	var last persistedLastSession
	if err := json.Unmarshal(item.Data, &last); err != nil {
		return "", false, err
	}
	if last.Version != webSessionCacheVersion || strings.TrimSpace(last.Key) == "" {
		return "", false, nil
	}
	return strings.TrimSpace(last.Key), true, nil
}

func readLegacySessionStoreFromKeyring(kr keyring.Keyring) (persistedSessionStore, bool, error) {
	keys, err := kr.Keys()
	if err != nil {
		return persistedSessionStore{}, false, err
	}
	store := newPersistedSessionStore()
	for _, itemKey := range keys {
		if !strings.HasPrefix(itemKey, webSessionKeyPrefix) || itemKey == webSessionLastKeyItem || itemKey == webSessionStoreItem {
			continue
		}
		key := strings.TrimPrefix(itemKey, webSessionKeyPrefix)
		sess, ok, err := readLegacySessionFromKeyring(kr, key)
		if err != nil {
			return persistedSessionStore{}, false, err
		}
		if ok {
			store.Sessions[key] = sess
		}
	}
	if len(store.Sessions) == 0 {
		return persistedSessionStore{}, false, nil
	}
	if lastKey, ok, err := readLegacyLastKeyFromKeyring(kr); err != nil {
		return persistedSessionStore{}, false, err
	} else if ok {
		store.LastKey = lastKey
	}
	if resolved, ok := resolvePersistedSessionStoreLastKey(store); ok {
		store.LastKey = resolved
	}
	return store, true, nil
}

func readSessionStoreFromKeyring(kr keyring.Keyring) (persistedSessionStore, bool, error) {
	store, ok, _, _, err := readSessionStoreSnapshotFromKeyring(kr)
	return store, ok, err
}

func readSessionStoreSnapshotFromKeyring(kr keyring.Keyring) (persistedSessionStore, bool, keyring.Item, bool, error) {
	item, err := kr.Get(webSessionStoreItem)
	if err != nil {
		if errors.Is(err, keyring.ErrKeyNotFound) {
			store, ok, legacyErr := readLegacySessionStoreFromKeyring(kr)
			return store, ok, keyring.Item{}, false, legacyErr
		}
		return persistedSessionStore{}, false, keyring.Item{}, false, err
	}
	var store persistedSessionStore
	if err := json.Unmarshal(item.Data, &store); err != nil {
		return persistedSessionStore{}, false, item, true, fmt.Errorf("%w: failed to decode keychain session store: %w", errMalformedSessionStore, err)
	}
	if store.Version != webSessionCacheVersion {
		return persistedSessionStore{}, false, item, true, nil
	}
	store = normalizePersistedSessionStore(store)
	if resolved, ok := resolvePersistedSessionStoreLastKey(store); ok {
		store.LastKey = resolved
	}
	return store, true, item, true, nil
}

func writeSessionStoreToKeyring(kr keyring.Keyring, store persistedSessionStore) error {
	store = normalizePersistedSessionStore(store)
	raw, err := json.Marshal(store)
	if err != nil {
		return fmt.Errorf("failed to marshal session store: %w", err)
	}
	return kr.Set(keyring.Item{
		Key:   webSessionStoreItem,
		Data:  raw,
		Label: "ASC Web Session Store",
	})
}

func removeSessionStoreFromKeyring(kr keyring.Keyring) error {
	err := kr.Remove(webSessionStoreItem)
	if err != nil && !errors.Is(err, keyring.ErrKeyNotFound) {
		return err
	}
	return nil
}

func removeLegacySessionFromKeyring(kr keyring.Keyring, key string) error {
	err := kr.Remove(keyringSessionItem(key))
	if err != nil && !errors.Is(err, keyring.ErrKeyNotFound) {
		return err
	}
	return nil
}

func removeLegacyLastKeyFromKeyring(kr keyring.Keyring) error {
	err := kr.Remove(webSessionLastKeyItem)
	if err != nil && !errors.Is(err, keyring.ErrKeyNotFound) {
		return err
	}
	return nil
}

type keychainSessionWrite struct {
	merge            func(stored persistedSession) persistedSession
	ifAbsent         bool
	recoverMalformed bool
	afterCommit      func() error
}

type keychainWriteAfterAbsenceCheckError struct {
	err error
}

func (e *keychainWriteAfterAbsenceCheckError) Error() string { return e.err.Error() }
func (e *keychainWriteAfterAbsenceCheckError) Unwrap() error { return e.err }

type keychainAfterCommitRestoredError struct {
	err error
}

func (e *keychainAfterCommitRestoredError) Error() string { return e.err.Error() }
func (e *keychainAfterCommitRestoredError) Unwrap() error { return e.err }

func writeSessionToKeychainUnlocked(key string, sess persistedSession, write keychainSessionWrite) error {
	kr, err := openSessionKeyring()
	if err != nil {
		return err
	}
	store, ok, priorAggregate, hadPriorAggregate, err := readSessionStoreSnapshotFromKeyring(kr)
	if err != nil {
		// Never treat malformed or unreadable state as absent for a create-only
		// import. Doing so could destroy another account's credentials.
		if !write.recoverMalformed || !errors.Is(err, errMalformedSessionStore) {
			return err
		}
		ok = false
	}
	if !ok {
		store = newPersistedSessionStore()
	}
	store = normalizePersistedSessionStore(store)
	if stored, exists := store.Sessions[key]; exists {
		if write.ifAbsent {
			return cachedSessionAlreadyExistsError(key)
		}
		if write.merge != nil {
			sess = write.merge(stored)
		}
	}
	store.Sessions[key] = sess
	store.LastKey = key
	if err := writeSessionStoreToKeyring(kr, store); err != nil {
		if write.ifAbsent {
			return &keychainWriteAfterAbsenceCheckError{err: err}
		}
		return err
	}
	if write.afterCommit != nil {
		if err := write.afterCommit(); err != nil {
			var restoreErr error
			if hadPriorAggregate {
				restoreErr = kr.Set(priorAggregate)
			} else if removeErr := kr.Remove(webSessionStoreItem); removeErr != nil && !errors.Is(removeErr, keyring.ErrKeyNotFound) {
				restoreErr = removeErr
			}
			if restoreErr == nil {
				return &keychainAfterCommitRestoredError{err: err}
			}
			return errors.Join(err, restoreErr)
		}
	}
	return nil
}

func readSessionFromKeychain(key string) (persistedSession, bool, error) {
	kr, err := openSessionKeyring()
	if err != nil {
		return persistedSession{}, false, err
	}
	store, ok, err := readSessionStoreFromKeyring(kr)
	if err != nil || !ok {
		return persistedSession{}, false, err
	}
	sess, ok := store.Sessions[key]
	if !ok {
		return persistedSession{}, false, nil
	}
	return sess, true, nil
}

type keychainItemState struct {
	key    string
	item   keyring.Item
	exists bool
}

type keychainSessionState struct {
	items    []keychainItemState
	captured bool
}

// captureKeychainSessionState snapshots the aggregate and legacy items that
// can change while replacing one account. Raw item bytes preserve the prior
// last-session choice and malformed-store bytes when a later write fails.
// Callers hold the shared store lock when the keychain is part of a mutation.
func captureKeychainSessionState(key string) (keychainSessionState, error) {
	kr, err := openSessionKeyring()
	if err != nil {
		if isKeyringUnavailable(err) {
			return keychainSessionState{}, nil
		}
		return keychainSessionState{}, fmt.Errorf("failed to back up keychain session: %w", err)
	}
	keys := []string{webSessionStoreItem, keyringSessionItem(key), webSessionLastKeyItem}
	state := keychainSessionState{items: make([]keychainItemState, 0, len(keys)), captured: true}
	for _, itemKey := range keys {
		item, err := kr.Get(itemKey)
		if err != nil {
			if errors.Is(err, keyring.ErrKeyNotFound) {
				state.items = append(state.items, keychainItemState{key: itemKey})
				continue
			}
			return keychainSessionState{}, fmt.Errorf("failed to back up keychain item: %w", err)
		}
		state.items = append(state.items, keychainItemState{key: itemKey, item: item, exists: true})
	}
	return state, nil
}

func (state keychainSessionState) restore() error {
	if !state.captured {
		return nil
	}
	kr, err := openSessionKeyring()
	if err != nil {
		return fmt.Errorf("failed to restore keychain session: %w", err)
	}
	var restoreErr error
	for _, itemState := range state.items {
		if itemState.exists {
			restoreErr = errors.Join(restoreErr, kr.Set(itemState.item))
			continue
		}
		removeErr := kr.Remove(itemState.key)
		if errors.Is(removeErr, keyring.ErrKeyNotFound) {
			removeErr = nil
		}
		restoreErr = errors.Join(restoreErr, removeErr)
	}
	return restoreErr
}

func readLastSessionFromKeychainWithKey() (persistedSession, string, bool, error) {
	kr, err := openSessionKeyring()
	if err != nil {
		return persistedSession{}, "", false, err
	}
	store, ok, err := readSessionStoreFromKeyring(kr)
	if err != nil || !ok {
		return persistedSession{}, "", false, err
	}
	lastKey, ok := resolvePersistedSessionStoreLastKey(store)
	if !ok {
		return persistedSession{}, "", false, nil
	}
	sess, ok := store.Sessions[lastKey]
	if !ok {
		return persistedSession{}, "", false, nil
	}
	return sess, lastKey, true, nil
}

func deleteSessionFromKeychain(key string) error {
	return withSessionStoreLock(func() error { return deleteSessionFromKeychainUnlocked(key, false) })
}

func deleteSessionFromKeychainUnlocked(key string, recoverMalformed bool) error {
	kr, err := openSessionKeyring()
	if err != nil {
		return err
	}
	store, ok, err := readSessionStoreFromKeyring(kr)
	if err != nil {
		if recoverMalformed && errors.Is(err, errMalformedSessionStore) {
			if err := removeSessionStoreFromKeyring(kr); err != nil {
				return err
			}
			if err := removeLegacySessionFromKeyring(kr, key); err != nil {
				return err
			}
			return removeLegacyLastKeyFromKeyring(kr)
		}
		return err
	}
	if ok {
		delete(store.Sessions, key)
		if len(store.Sessions) == 0 {
			if err := removeSessionStoreFromKeyring(kr); err != nil {
				return err
			}
		} else {
			if resolved, ok := resolvePersistedSessionStoreLastKey(store); ok {
				store.LastKey = resolved
			} else {
				store.LastKey = ""
			}
			if err := writeSessionStoreToKeyring(kr, store); err != nil {
				return err
			}
		}
	}
	if err := removeLegacySessionFromKeyring(kr, key); err != nil {
		return err
	}
	return removeLegacyLastKeyFromKeyring(kr)
}

func clearLastKeyInKeychainUnlocked() error {
	kr, err := openSessionKeyring()
	if err != nil {
		return err
	}
	store, ok, err := readSessionStoreFromKeyring(kr)
	if err != nil {
		return err
	}
	if ok {
		store.LastKey = ""
		if len(store.Sessions) == 0 {
			if err := removeSessionStoreFromKeyring(kr); err != nil {
				return err
			}
		} else if err := writeSessionStoreToKeyring(kr, store); err != nil {
			return err
		}
	}
	return removeLegacyLastKeyFromKeyring(kr)
}

func deleteAllFromKeychainUnlocked() error {
	kr, err := openSessionKeyring()
	if err != nil {
		return err
	}
	if err := removeSessionStoreFromKeyring(kr); err != nil {
		return err
	}
	keys, err := kr.Keys()
	if err != nil {
		return err
	}
	for _, key := range keys {
		if key == webSessionStoreItem || key == webSessionLastKeyItem || strings.HasPrefix(key, webSessionKeyPrefix) {
			if err := kr.Remove(key); err != nil && !errors.Is(err, keyring.ErrKeyNotFound) {
				return err
			}
		}
	}
	return nil
}
