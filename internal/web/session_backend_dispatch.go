package web

import (
	"errors"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
)

func shouldFallbackDefaultKeychainWrite(wrappedErr error) bool {
	if wrappedErr == nil {
		return false
	}
	if errors.Is(wrappedErr, auth.ErrKeychainInteractionNotAllowed) {
		return true
	}
	msg := wrappedErr.Error()
	return strings.Contains(msg, "(-25291)") || strings.Contains(msg, "(-25294)") || strings.Contains(msg, "(-34018)")
}

func hasExistingKeychainEntry(state *keychainSessionState) bool {
	if state == nil || !state.captured {
		return false
	}
	for _, item := range state.items {
		if item.exists {
			return true
		}
	}
	return false
}

func persistSessionToFileWithMerge(key string, sess persistedSession, mergeFile func(stored persistedSession) persistedSession) (CachedSessionSource, error) {
	if mergeFile != nil {
		if current, ok, err := readSessionFromFile(key); err == nil && ok {
			sess = mergeFile(current)
		}
	}
	if err := writeSessionToFile(key, sess); err != nil {
		return CachedSessionSourceUnknown, err
	}
	return CachedSessionSourceFile, nil
}

func persistSessionBySelectionLocked(
	selection backendSelection,
	key string,
	sess persistedSession,
	mergeKeychain func(stored persistedSession) persistedSession,
	mergeFile func(stored persistedSession) persistedSession,
) (CachedSessionSource, error) {
	switch selection.backend {
	case sessionBackendOff:
		return CachedSessionSourceUnknown, nil
	case sessionBackendKeychain:
		err := withSessionStoreLock(func() error {
			return writeSessionToKeychainUnlocked(key, sess, keychainSessionWrite{merge: mergeKeychain})
		})
		if err != nil {
			wrapped := auth.WrapKeychainAccessError(err, "asc web auth login", "ASC_BYPASS_KEYCHAIN")
			if selection.fallbackFile && (isKeyringUnavailable(err) || (selection.defaultMode && shouldFallbackDefaultKeychainWrite(wrapped))) {
				return persistSessionToFileWithMerge(key, sess, mergeFile)
			}
			return CachedSessionSourceUnknown, wrapped
		}
		if selection.fallbackFile {
			if selection.defaultMode {
				_ = clearLastKeyInFile()
			}
			return CachedSessionSourceKeychain, deleteMirroredSessionFromFile(key)
		}
		return CachedSessionSourceKeychain, nil
	case sessionBackendFile:
		return persistSessionToFileWithMerge(key, sess, mergeFile)
	default:
		return CachedSessionSourceUnknown, nil
	}
}

type importedSessionState struct {
	file     *sessionFileState
	keychain *keychainSessionState
}

func captureImportedSessionState(selection backendSelection, key string) (importedSessionState, error) {
	state := importedSessionState{}
	if selection.backend == sessionBackendFile || selection.fallbackFile {
		fileState, err := captureFileSessionState(key)
		if err != nil {
			return importedSessionState{}, err
		}
		state.file = &fileState
	}
	if selection.backend == sessionBackendKeychain {
		keychainState, err := captureKeychainSessionState(key)
		if err != nil {
			return importedSessionState{}, err
		}
		state.keychain = &keychainState
	}
	return state, nil
}

func (state importedSessionState) restore() error {
	var restoreErr error
	if state.file != nil {
		restoreErr = errors.Join(restoreErr, state.file.restore())
	}
	if state.keychain != nil {
		restoreErr = errors.Join(restoreErr, state.keychain.restore())
	}
	return restoreErr
}

// persistImportedSessionBySelection stores an imported session at the final
// persistence boundary. Explicit overwrite imports snapshot both backends
// before cleanup so a failure after one backend changes restores the previous
// session, mirror, and last-session pointer exactly.
func persistImportedSessionBySelection(selection backendSelection, key string, sess persistedSession, overwrite bool) error {
	if selection.backend == sessionBackendOff {
		return nil
	}
	return withSessionEntryLock(key, func() error {
		// Any selection that can inspect or mutate the aggregate keychain must
		// hold the fail-closed shared lock. This also serializes a keychain
		// collision check with the file O_EXCL create in fallback mode.
		if selection.backend == sessionBackendKeychain {
			return withSessionStoreLock(func() error {
				return persistImportedSessionBySelectionLocked(selection, key, sess, overwrite)
			})
		}
		return persistImportedSessionBySelectionLocked(selection, key, sess, overwrite)
	})
}

func persistImportedSessionBySelectionLocked(selection backendSelection, key string, sess persistedSession, overwrite bool) error {
	switch selection.backend {
	case sessionBackendOff:
		return nil
	case sessionBackendKeychain:
		if !overwrite {
			if selection.fallbackFile {
				if err := fileSessionEntryCollision(key); err != nil {
					return err
				}
			}
			if err := writeSessionToKeychainUnlocked(key, sess, keychainSessionWrite{ifAbsent: true}); err != nil {
				wrapped := auth.WrapKeychainAccessError(err, "asc web auth import", "ASC_BYPASS_KEYCHAIN")
				if selection.fallbackFile && (isKeyringUnavailable(err) || (selection.defaultMode && shouldFallbackDefaultKeychainWrite(wrapped))) {
					return writeSessionToFileIfAbsent(key, sess)
				}
				return err
			}
			return nil
		}

		state, err := captureImportedSessionState(selection, key)
		if err != nil {
			wrapped := auth.WrapKeychainAccessError(err, "asc web auth import", "ASC_BYPASS_KEYCHAIN")
			if selection.fallbackFile && selection.defaultMode && (isKeyringUnavailable(err) || shouldFallbackDefaultKeychainWrite(wrapped)) {
				fileState, fileErr := captureFileSessionState(key)
				if fileErr != nil {
					return fileErr
				}
				if writeErr := writeSessionToFile(key, sess); writeErr != nil {
					return errors.Join(writeErr, fileState.restore())
				}
				return nil
			}
			return err
		}
		if selection.fallbackFile {
			if err := deleteMirroredSessionFromFile(key); err != nil {
				return errors.Join(err, state.restore())
			}
		}
		if err := writeSessionToKeychainUnlocked(key, sess, keychainSessionWrite{recoverMalformed: true}); err != nil {
			wrapped := auth.WrapKeychainAccessError(err, "asc web auth import", "ASC_BYPASS_KEYCHAIN")
			if selection.fallbackFile && selection.defaultMode && !hasExistingKeychainEntry(state.keychain) && (isKeyringUnavailable(err) || shouldFallbackDefaultKeychainWrite(wrapped)) {
				if writeErr := writeSessionToFile(key, sess); writeErr != nil {
					return errors.Join(writeErr, state.restore())
				}
				return nil
			}
			// Fail closed: a stale keychain entry must not remain ahead of a
			// replacement written only to the file fallback.
			return errors.Join(err, state.restore())
		}
		return nil

	case sessionBackendFile:
		if !overwrite {
			return writeSessionToFileIfAbsent(key, sess)
		}

		state, err := captureImportedSessionState(selection, key)
		if err != nil {
			return err
		}
		if err := writeSessionToFile(key, sess); err != nil {
			return errors.Join(err, state.restore())
		}
		return nil
	default:
		return nil
	}
}

func readSessionFromFileWithKeychainFallbackOrigin(key string, fallbackKeychain bool) (persistedSession, sessionEntryOrigin, bool, error) {
	sess, ok, err := readSessionFromFile(key)
	if err == nil && (ok || !fallbackKeychain) {
		return sess, sessionEntryOriginWhenFound(sessionEntryOriginFile, ok), ok, nil
	}
	if err != nil && !fallbackKeychain {
		return persistedSession{}, sessionEntryOriginNone, false, err
	}

	sess, ok, keychainErr := readSessionFromKeychain(key)
	if keychainErr != nil {
		if err != nil {
			return persistedSession{}, sessionEntryOriginNone, false, err
		}
		return persistedSession{}, sessionEntryOriginNone, false, nil
	}
	if err != nil && !ok {
		return persistedSession{}, sessionEntryOriginNone, false, err
	}
	return sess, sessionEntryOriginWhenFound(sessionEntryOriginKeychain, ok), ok, nil
}

func sessionEntryOriginWhenFound(origin sessionEntryOrigin, found bool) sessionEntryOrigin {
	if !found {
		return sessionEntryOriginNone
	}
	return origin
}

func readSessionFromFileIgnoringErrors(key string) (persistedSession, sessionEntryOrigin, bool) {
	sess, ok, err := readSessionFromFile(key)
	if err != nil {
		return persistedSession{}, sessionEntryOriginNone, false
	}
	return sess, sessionEntryOriginWhenFound(sessionEntryOriginFile, ok), ok
}

func readLastSessionFromFileIgnoringErrorsWithKey() (persistedSession, sessionEntryOrigin, string, bool) {
	key, ok, err := readLastKeyFromFile()
	if err != nil || !ok {
		return persistedSession{}, sessionEntryOriginNone, "", false
	}
	sess, origin, ok := readSessionFromFileIgnoringErrors(key)
	return sess, origin, key, ok
}

func cachedSessionSourceForOrigin(origin sessionEntryOrigin) CachedSessionSource {
	switch origin {
	case sessionEntryOriginFile:
		return CachedSessionSourceFile
	case sessionEntryOriginKeychain:
		return CachedSessionSourceKeychain
	default:
		return CachedSessionSourceUnknown
	}
}

func selectionForCachedSessionSource(source CachedSessionSource) (backendSelection, bool) {
	switch source {
	case CachedSessionSourceFile:
		return backendSelection{backend: sessionBackendFile}, true
	case CachedSessionSourceKeychain:
		return backendSelection{backend: sessionBackendKeychain}, true
	default:
		return backendSelection{}, false
	}
}

func readSessionBySelection(selection backendSelection, key string) (persistedSession, sessionEntryOrigin, bool, error) {
	switch selection.backend {
	case sessionBackendOff:
		return persistedSession{}, sessionEntryOriginNone, false, nil
	case sessionBackendKeychain:
		sess, ok, err := readSessionFromKeychain(key)
		if err != nil {
			if selection.fallbackFile && isKeyringUnavailable(err) {
				fallback, origin, fallbackOK := readSessionFromFileIgnoringErrors(key)
				return fallback, origin, fallbackOK, nil
			}
			return persistedSession{}, sessionEntryOriginNone, false, err
		}
		if !ok && selection.fallbackFile {
			fallback, origin, fallbackOK := readSessionFromFileIgnoringErrors(key)
			return fallback, origin, fallbackOK, nil
		}
		return sess, sessionEntryOriginWhenFound(sessionEntryOriginKeychain, ok), ok, nil
	case sessionBackendFile:
		return readSessionFromFileWithKeychainFallbackOrigin(key, selection.fallbackKeychain)
	default:
		return persistedSession{}, sessionEntryOriginNone, false, nil
	}
}

func readLastSessionBySelection(selection backendSelection) (persistedSession, sessionEntryOrigin, string, bool, error) {
	switch selection.backend {
	case sessionBackendOff:
		return persistedSession{}, sessionEntryOriginNone, "", false, nil
	case sessionBackendKeychain:
		sess, key, ok, err := readLastSessionFromKeychainWithKey()
		if err != nil {
			if selection.fallbackFile && isKeyringUnavailable(err) {
				fallback, origin, fallbackKey, fallbackOK := readLastSessionFromFileIgnoringErrorsWithKey()
				return fallback, origin, fallbackKey, fallbackOK, nil
			}
			return persistedSession{}, sessionEntryOriginNone, "", false, err
		}
		if !ok && selection.fallbackFile {
			fallback, origin, fallbackKey, fallbackOK := readLastSessionFromFileIgnoringErrorsWithKey()
			return fallback, origin, fallbackKey, fallbackOK, nil
		}
		return sess, sessionEntryOriginWhenFound(sessionEntryOriginKeychain, ok), key, ok, nil
	case sessionBackendFile:
		key, ok, err := readLastKeyFromFile()
		if err == nil && ok {
			sess, origin, found, readErr := readSessionFromFileWithKeychainFallbackOrigin(key, selection.fallbackKeychain)
			return sess, origin, key, found, readErr
		}
		if err != nil {
			if !selection.fallbackKeychain {
				return persistedSession{}, sessionEntryOriginNone, "", false, err
			}
			sess, key, ok, keychainErr := readLastSessionFromKeychainWithKey()
			if keychainErr == nil && ok {
				return sess, sessionEntryOriginKeychain, key, true, nil
			}
			return persistedSession{}, sessionEntryOriginNone, "", false, err
		}
		if !selection.fallbackKeychain {
			return persistedSession{}, sessionEntryOriginNone, "", false, nil
		}
		sess, key, ok, err := readLastSessionFromKeychainWithKey()
		if err != nil {
			return persistedSession{}, sessionEntryOriginNone, "", false, nil
		}
		return sess, sessionEntryOriginWhenFound(sessionEntryOriginKeychain, ok), key, ok, nil
	default:
		return persistedSession{}, sessionEntryOriginNone, "", false, nil
	}
}
