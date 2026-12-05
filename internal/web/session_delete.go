package web

import (
	"errors"
	"strings"
	"time"
)

// DeleteSession removes the cached session for a specific Apple ID.
func DeleteSession(username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil
	}
	key := webSessionCacheKey(username)
	selection := resolveBackendSelection()
	if selection.backend == sessionBackendOff {
		return deleteSessionEntryLocked(selection, key)
	}
	return withSessionEntryLock(key, func() error {
		return deleteSessionEntryLocked(selection, key)
	})
}

// deleteSessionEntryLocked removes every cached entry for key. Callers already
// holding the entry lock use it directly so a nested acquisition cannot stall
// behind the lock they hold.
func deleteSessionEntryLocked(selection backendSelection, key string) error {
	var err error
	switch selection.backend {
	case sessionBackendOff:
		err = nil
	case sessionBackendKeychain:
		if deleteErr := deleteSessionFromKeychain(key); deleteErr != nil {
			if selection.fallbackFile && isKeyringUnavailable(deleteErr) {
				err = deleteMirroredSessionFromFile(key)
			} else {
				err = deleteErr
			}
		} else if selection.fallbackFile {
			err = deleteMirroredSessionFromFile(key)
		}
	case sessionBackendFile:
		if deleteErr := deleteSessionFromFile(key); deleteErr != nil {
			err = deleteErr
		} else {
			err = clearLastKeyInFileIfMatches(key)
		}
		if selection.fallbackKeychain {
			err = joinDeleteErrors(err, ignoreUnavailableKeyringError(deleteSessionFromKeychain(key)))
		}
	default:
		err = nil
	}
	return err
}

// DeleteSessionIfMatches removes the cached web session for username only while
// the stored entry is still the one loaded carries. A caller that proves its
// loaded cookie jar unusable would otherwise delete by Apple ID alone and take
// out a valid replacement that a concurrent process persisted while it was
// working through 2FA, leaving no cached session at all. Reporting whether the
// delete happened lets the caller stay quiet when a newer entry was preserved.
//
// The comparison and the delete it authorizes run under the entry lock that
// persistence also takes, so a replacement written between them is no longer
// deleted by a decision made before it existed. Only the entry whose stamp
// matched is removed: the other backend can hold a newer session persisted by
// a process configured with a different ASC_WEB_SESSION_CACHE_BACKEND, and it
// is removed only when it carries the same stamp.
//
// When the current entry cannot be read, or the caller has no stamp to
// compare, the unconditional delete stands: a proven-stale jar left on disk is
// reloaded by the next invocation and burns another 2FA code against the same
// failure.
func DeleteSessionIfMatches(username string, loaded *AuthSession) (bool, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return false, nil
	}
	if loaded != nil {
		loaded.persistMu.Lock()
		defer loaded.persistMu.Unlock()
	}
	if loaded == nil || (loaded.cachedUpdatedAt.IsZero() && loaded.cachedGeneration == "") {
		return true, DeleteSession(username)
	}

	selection := resolveBackendSelection()
	if selection.backend == sessionBackendOff {
		return false, nil
	}
	key := webSessionCacheKey(username)
	deleted := false
	err := withSessionEntryLock(key, func() error {
		readSelection := selection
		if selected, selectedOK := selectionForCachedSessionSource(loaded.cachedSource); selectedOK {
			readSelection = selected
		}
		current, origin, ok, err := readSessionBySelection(readSelection, key)
		if err != nil {
			deleted = true
			return deleteSessionEntryLocked(readSelection, key)
		}
		if !ok {
			return nil
		}
		if !samePersistedSessionIdentity(current, loaded) {
			return nil
		}
		if sessionCompareDeleteBarrier != nil {
			sessionCompareDeleteBarrier()
		}
		deleted = true
		return deleteMatchedSessionEntryLocked(selection, key, origin, current.UpdatedAt, current.Generation)
	})
	return deleted, err
}

func samePersistedSessionIdentity(current persistedSession, loaded *AuthSession) bool {
	if loaded.cachedGeneration != "" || current.Generation != "" {
		return loaded.cachedGeneration != "" && current.Generation != "" && current.Generation == loaded.cachedGeneration
	}
	return !loaded.cachedUpdatedAt.IsZero() && current.UpdatedAt.Equal(loaded.cachedUpdatedAt)
}

// deleteMatchedSessionEntryLocked removes the cache entry whose stamp matched
// the loaded session, plus the mirrored entry in the other backend only when
// that one carries the same stamp and is therefore the same proven-stale
// session. Legacy artifacts are always cleared: nothing writes them any more,
// so they can only hold a session at least as stale as the matched one.
func deleteMatchedSessionEntryLocked(selection backendSelection, key string, origin sessionEntryOrigin, stamp time.Time, generation string) error {
	var err error
	switch origin {
	case sessionEntryOriginFile:
		if deleteErr := deleteSessionFromFile(key); deleteErr != nil {
			err = deleteErr
		} else {
			err = clearLastKeyInFileIfMatches(key)
		}
		if sessionMirrorEnabled(selection) && keychainSessionCarriesIdentity(key, stamp, generation) {
			err = joinDeleteErrors(err, ignoreUnavailableKeyringError(deleteSessionFromKeychain(key)))
		}
	case sessionEntryOriginKeychain:
		if deleteErr := deleteSessionFromKeychain(key); deleteErr != nil && (!selection.fallbackFile || !isKeyringUnavailable(deleteErr)) {
			err = deleteErr
		}
		if sessionMirrorEnabled(selection) && fileSessionCarriesIdentity(key, stamp, generation) {
			err = joinDeleteErrors(err, deleteMirroredSessionFromFile(key))
		}
	default:
		return nil
	}
	return err
}

// sessionMirrorEnabled reports whether the selection keeps entries in both
// backends, which is what makes a mirrored entry possible at all.
func sessionMirrorEnabled(selection backendSelection) bool {
	switch selection.backend {
	case sessionBackendFile:
		return selection.fallbackKeychain
	case sessionBackendKeychain:
		return selection.fallbackFile
	default:
		return false
	}
}

// fileSessionCarriesIdentity reports whether the file entry is the same session as
// the matched one. An unreadable entry counts: it cannot be the valid
// replacement this guard exists to protect, and leaving a corrupt file behind
// only makes the next invocation fall back to a staler backend.
func fileSessionCarriesIdentity(key string, stamp time.Time, generation string) bool {
	sess, ok, err := readSessionFromFile(key)
	if err != nil {
		// A keychain entry already proven stale may safely clean up a corrupt
		// mirrored file; leaving it causes repeated fallback failures.
		return errors.Is(err, errMalformedSessionFile)
	}
	return ok && persistedSessionIdentityMatches(sess, stamp, generation)
}

// keychainSessionCarriesIdentity reports whether the keychain entry is the same
// session as the matched one. A keychain that cannot be read is left alone
// rather than cleared blindly: unavailability says nothing about the entry.
func keychainSessionCarriesIdentity(key string, stamp time.Time, generation string) bool {
	sess, ok, err := readSessionFromKeychain(key)
	if err != nil {
		return false
	}
	return ok && persistedSessionIdentityMatches(sess, stamp, generation)
}

func persistedSessionIdentityMatches(sess persistedSession, stamp time.Time, generation string) bool {
	if generation != "" || sess.Generation != "" {
		return generation != "" && sess.Generation != "" && generation == sess.Generation
	}
	return sess.UpdatedAt.Equal(stamp)
}

// DeleteAllSessions removes all cached web sessions.
func DeleteAllSessions() error {
	selection := resolveBackendSelection()
	if selection.backend == sessionBackendOff {
		return errors.Join(deleteAllSessionsLocked(selection), deleteAllCloudKitConsoleSessions())
	}
	return withSessionDeleteAllLock(selection, func() error {
		return errors.Join(deleteAllSessionsLocked(selection), deleteAllCloudKitConsoleSessions())
	})
}

// deleteAllSessionsLocked removes all cached web sessions while its caller
// holds the cache-global lock and, when a keychain backend is selected, the
// stable aggregate-store lock. Keep keychain calls on their unlocked helpers:
// the outer transaction already owns that lock.
func deleteAllSessionsLocked(selection backendSelection) error {
	var err error
	switch selection.backend {
	case sessionBackendOff:
		err = nil
	case sessionBackendKeychain:
		if deleteErr := deleteAllFromKeychainUnlocked(); deleteErr != nil {
			if selection.fallbackFile && isKeyringUnavailable(deleteErr) {
				err = deleteAllFromFile()
			} else {
				err = deleteErr
			}
		} else if selection.fallbackFile {
			err = deleteAllFromFile()
		}
	case sessionBackendFile:
		if deleteErr := deleteAllFromFile(); deleteErr != nil {
			err = deleteErr
		} else {
			err = clearLastSessionMarkerUnlocked()
		}
		if selection.fallbackKeychain {
			err = joinDeleteErrors(err, ignoreUnavailableKeyringError(deleteAllFromKeychainUnlocked()))
		}
	default:
		err = nil
	}
	return err
}

func joinDeleteErrors(primaryErr, secondaryErr error) error {
	if primaryErr == nil {
		return secondaryErr
	}
	if secondaryErr == nil {
		return primaryErr
	}
	return errors.Join(primaryErr, secondaryErr)
}

func ignoreUnavailableKeyringError(err error) error {
	if isKeyringUnavailable(err) {
		return nil
	}
	return err
}

func deleteMirroredSessionFromFile(key string) error {
	return joinDeleteErrors(deleteSessionFromFile(key), clearLastKeyInFileIfMatches(key))
}

// clearLastSessionMarker clears the "last used session" pointer.
func clearLastSessionMarker() error {
	selection := resolveBackendSelection()
	if selection.backend == sessionBackendKeychain || selection.fallbackKeychain {
		return withSessionStoreLock(clearLastSessionMarkerUnlocked)
	}
	return clearLastSessionMarkerUnlocked()
}

func clearLastSessionMarkerUnlocked() error {
	selection := resolveBackendSelection()
	switch selection.backend {
	case sessionBackendOff:
		return nil
	case sessionBackendKeychain:
		if err := clearLastKeyInKeychainUnlocked(); err != nil {
			if selection.fallbackFile && isKeyringUnavailable(err) {
				return clearLastKeyInFile()
			}
			return err
		}
		return nil
	case sessionBackendFile:
		err := clearLastKeyInFile()
		if selection.fallbackKeychain {
			err = joinDeleteErrors(err, ignoreUnavailableKeyringError(clearLastKeyInKeychainUnlocked()))
		}
		return err
	default:
		return nil
	}
}
