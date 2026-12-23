package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

type sessionFileBackup struct {
	exists bool
	data   []byte
	mode   os.FileMode
}

type sessionFileState struct {
	sessionPath string
	lastPath    string
	session     sessionFileBackup
	last        sessionFileBackup
}

// writeSessionFileNoFollow writes through the already-open staging descriptor.
// The descriptor is created exclusively by createSessionTempFile, so this
// helper never reopens or mutates a caller-controlled pathname.
func writeSessionFileNoFollow(_ string, file *os.File, data []byte, perm os.FileMode) error {
	if file == nil {
		return errors.New("web session cache temporary file is nil")
	}
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("failed to stat web session cache temporary file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: temporary path is not a regular file", errUnsafeSessionCacheFile)
	}
	if err := file.Chmod(perm); err != nil {
		return fmt.Errorf("failed to set web session cache temporary file permissions: %w", err)
	}
	if err := file.Truncate(0); err != nil {
		return err
	}

	n, err := file.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}

type sessionTempFile struct {
	root *os.Root
	file *os.File
	name string
	path string
	mode os.FileMode
}

// createSessionTempFile creates a fresh staging inode beneath the destination
// directory. The rooted helper provides exclusive creation and no-follow
// semantics; callers own the returned root until cleanup.
func createSessionTempFile(destination string, perm os.FileMode) (*sessionTempFile, error) {
	parent, err := os.OpenRoot(filepath.Dir(destination))
	if err != nil {
		return nil, err
	}
	privatePerm := perm.Perm() & 0o700
	if privatePerm == 0 {
		privatePerm = 0o600
	}
	pattern := fmt.Sprintf(".asc-web-session-%s-*.tmp", filepath.Base(destination))
	file, name, err := secureopen.CreateTempNoFollowInRootWithCreator(
		parent,
		".",
		pattern,
		privatePerm,
		secureopen.OpenNewPrivateFileNoFollowInRoot,
	)
	if err != nil {
		_ = parent.Close()
		return nil, err
	}
	if err := secureopen.PreparePrivateFile(file, privatePerm); err != nil {
		_ = file.Close()
		_ = parent.Remove(name)
		_ = parent.Close()
		return nil, fmt.Errorf("failed to secure web session cache temporary file: %w", err)
	}
	return &sessionTempFile{
		root: parent,
		file: file,
		name: name,
		path: filepath.Join(filepath.Dir(destination), name),
		mode: privatePerm,
	}, nil
}

func (temp *sessionTempFile) close() error {
	if temp == nil || temp.file == nil {
		return nil
	}
	err := temp.file.Close()
	temp.file = nil
	return err
}

func (temp *sessionTempFile) cleanup() {
	if temp == nil {
		return
	}
	_ = temp.close()
	if temp.root != nil {
		if temp.name != "" {
			_ = temp.root.Remove(temp.name)
		}
		_ = temp.root.Close()
		temp.root = nil
	}
}

// createAndWriteSessionTempFile stages data in a private (0600) temporary file
// beside destination.
func createAndWriteSessionTempFile(destination string, data []byte) (*sessionTempFile, error) {
	temp, err := createSessionTempFile(destination, 0o600)
	if err != nil {
		return nil, err
	}
	if err := sessionFileWrite(temp.path, temp.file, data, temp.mode); err != nil {
		temp.cleanup()
		return nil, err
	}
	if err := temp.close(); err != nil {
		temp.cleanup()
		return nil, err
	}
	return temp, nil
}

func publishSessionTempFile(temp *sessionTempFile, destination string) error {
	if temp == nil || temp.root == nil {
		return errors.New("web session cache temporary file is unavailable")
	}
	if err := temp.root.Rename(temp.name, filepath.Base(destination)); err != nil {
		return err
	}
	temp.name = ""
	return nil
}

func writeNewPrivateSessionFile(path string, data []byte) error {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer parent.Close()

	name := filepath.Base(path)
	file, err := secureopen.OpenNewPrivateFileNoFollowInRoot(parent, name, 0o600)
	if err != nil {
		return err
	}
	cleanup := func() {
		_ = file.Close()
		_ = parent.Remove(name)
	}
	if err := secureopen.PreparePrivateFile(file, 0o600); err != nil {
		cleanup()
		return fmt.Errorf("failed to secure web session cache file: %w", err)
	}
	if n, writeErr := file.Write(data); writeErr != nil {
		cleanup()
		return writeErr
	} else if n != len(data) {
		cleanup()
		return io.ErrShortWrite
	}
	if err := file.Close(); err != nil {
		_ = parent.Remove(name)
		return err
	}
	return nil
}

func classifySessionCachePathError(path string, err error) error {
	info, statErr := os.Lstat(path)
	if statErr != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: refusing symlink %q", errUnsafeSessionCacheFile, path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: path is not a regular file: %q", errUnsafeSessionCacheFile, path)
	}
	return err
}

func readBoundedSessionCacheFile(file *os.File, path string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(file, webSessionCacheMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > webSessionCacheMaxBytes {
		return nil, fmt.Errorf("%w: %q exceeds the %d-byte size limit", errUnsafeSessionCacheFile, path, webSessionCacheMaxBytes)
	}
	return data, nil
}

func backupSessionFile(path string) (sessionFileBackup, error) {
	file, err := secureopen.OpenExistingNoFollow(path)
	if err != nil {
		err = classifySessionCachePathError(path, err)
		if os.IsNotExist(err) {
			return sessionFileBackup{}, nil
		}
		return sessionFileBackup{}, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return sessionFileBackup{}, fmt.Errorf("failed to stat web session cache backup: %w", err)
	}
	if !info.Mode().IsRegular() {
		return sessionFileBackup{}, fmt.Errorf("%w: path is not a regular file: %q", errUnsafeSessionCacheFile, path)
	}

	if info.Size() > webSessionCacheMaxBytes {
		return sessionFileBackup{}, fmt.Errorf("%w: %q exceeds the %d-byte size limit", errUnsafeSessionCacheFile, path, webSessionCacheMaxBytes)
	}
	data, err := readBoundedSessionCacheFile(file, path)
	if err != nil {
		return sessionFileBackup{}, err
	}
	return sessionFileBackup{exists: true, data: data, mode: info.Mode().Perm()}, nil
}

func restoreSessionFile(path string, backup sessionFileBackup) error {
	if !backup.exists {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}

	tmp, err := createSessionTempFile(path, backup.mode)
	if err != nil {
		return err
	}
	// Rollback must not reuse the injectable persistence writer: the writer may
	// be the failure being recovered from. The private staging descriptor still
	// preserves the same exclusive no-follow write boundary.
	if err := writeSessionFileNoFollow(tmp.path, tmp.file, backup.data, tmp.mode); err != nil {
		tmp.cleanup()
		return err
	}
	// The staging inode stays private while secret bytes are written. Restore
	// the captured mode only after the write so rollback remains an exact state
	// restoration without exposing a broader temporary file.
	if err := tmp.file.Chmod(backup.mode.Perm()); err != nil {
		tmp.cleanup()
		return err
	}
	if err := tmp.close(); err != nil {
		tmp.cleanup()
		return err
	}
	if err := publishSessionTempFile(tmp, path); err != nil {
		tmp.cleanup()
		return err
	}
	tmp.cleanup()
	return nil
}

// captureFileSessionState snapshots both files that make up a file-backed
// session. The last-session pointer is part of the cache state: restoring only
// the account file can leave a failed overwrite selecting a different session.
func captureFileSessionState(key string) (sessionFileState, error) {
	sessionPath, err := webSessionFilePath(key)
	if err != nil {
		return sessionFileState{}, err
	}
	lastPath, err := webSessionLastFilePath()
	if err != nil {
		return sessionFileState{}, err
	}
	sessionBackup, err := backupSessionFile(sessionPath)
	if err != nil {
		return sessionFileState{}, fmt.Errorf("failed to back up session cache: %w", err)
	}
	lastBackup, err := backupSessionFile(lastPath)
	if err != nil {
		return sessionFileState{}, fmt.Errorf("failed to back up last session pointer: %w", err)
	}
	return sessionFileState{
		sessionPath: sessionPath,
		lastPath:    lastPath,
		session:     sessionBackup,
		last:        lastBackup,
	}, nil
}

func (state sessionFileState) restore() error {
	return errors.Join(
		restoreSessionFile(state.sessionPath, state.session),
		restoreSessionFile(state.lastPath, state.last),
	)
}

func writeSessionFileTransaction(
	key string,
	sess persistedSession,
	writePrimary func(state sessionFileState, raw []byte, rollback func(error) error) error,
) error {
	dir, err := webSessionCacheDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("failed to create session cache dir: %w", err)
	}

	raw, err := json.Marshal(sess)
	if err != nil {
		return fmt.Errorf("failed to marshal session: %w", err)
	}
	state, err := captureFileSessionState(key)
	if err != nil {
		return err
	}
	rollback := func(cause error) error {
		if rollbackErr := state.restore(); rollbackErr != nil {
			return errors.Join(cause, fmt.Errorf("failed to roll back session cache: %w", rollbackErr))
		}
		return cause
	}

	if err := writePrimary(state, raw, rollback); err != nil {
		return err
	}

	lastRaw, err := json.Marshal(persistedLastSession{Version: webSessionCacheVersion, Key: key})
	if err != nil {
		return rollback(fmt.Errorf("failed to marshal last session pointer: %w", err))
	}
	tmpLast, err := createAndWriteSessionTempFile(state.lastPath, lastRaw)
	if err != nil {
		return rollback(fmt.Errorf("failed to write last session pointer: %w", err))
	}
	if err := publishSessionTempFile(tmpLast, state.lastPath); err != nil {
		tmpLast.cleanup()
		return rollback(fmt.Errorf("failed to finalize last session pointer: %w", err))
	}
	tmpLast.cleanup()
	return nil
}

func writeSessionToFile(key string, sess persistedSession) error {
	return writeSessionFileTransaction(key, sess, func(state sessionFileState, raw []byte, _ func(error) error) error {
		tmpSession, err := createAndWriteSessionTempFile(state.sessionPath, raw)
		if err != nil {
			return fmt.Errorf("failed to write session cache: %w", err)
		}
		if err := publishSessionTempFile(tmpSession, state.sessionPath); err != nil {
			tmpSession.cleanup()
			return fmt.Errorf("failed to finalize session cache: %w", err)
		}
		tmpSession.cleanup()
		return nil
	})
}

// writeSessionToFileIfAbsent creates a file-backed session without replacing
// an entry that appeared after import validation. O_EXCL is the persistence
// boundary: a preceding existence check alone would leave a TOCTOU window.
func writeSessionToFileIfAbsent(key string, sess persistedSession) error {
	return writeSessionFileTransaction(key, sess, func(state sessionFileState, raw []byte, rollback func(error) error) error {
		if err := writeNewPrivateSessionFile(state.sessionPath, raw); err != nil {
			if os.IsExist(err) {
				return cachedSessionAlreadyExistsError(key)
			}
			return rollback(fmt.Errorf("failed to create session cache: %w", err))
		}
		return nil
	})
}

var ErrCachedSessionAlreadyExists = errors.New("cached web session already exists")

func cachedSessionAlreadyExistsError(key string) error {
	return fmt.Errorf("%w for %s: %w", ErrCachedSessionAlreadyExists, key, os.ErrExist)
}

// fileSessionEntryCollision reports whether any file artifact already
// occupies the target path. Lstat intentionally counts a malformed file or a
// symlink as occupied: no-overwrite must not guess that either is absent.
func fileSessionEntryCollision(key string) error {
	path, err := webSessionFilePath(key)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to inspect session cache: %w", err)
	}
	return cachedSessionAlreadyExistsError(key)
}

func readSessionFromFile(key string) (persistedSession, bool, error) {
	path, err := webSessionFilePath(key)
	if err != nil {
		return persistedSession{}, false, err
	}
	raw, err := readSessionCacheFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return persistedSession{}, false, nil
		}
		return persistedSession{}, false, err
	}
	var sess persistedSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		return persistedSession{}, false, fmt.Errorf("%w: %w", errMalformedSessionFile, err)
	}
	if sess.Version != webSessionCacheVersion {
		return persistedSession{}, false, nil
	}
	return sess, true, nil
}

func readLastKeyFromFile() (string, bool, error) {
	path, err := webSessionLastFilePath()
	if err != nil {
		return "", false, err
	}
	raw, err := readSessionCacheFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	var last persistedLastSession
	if err := json.Unmarshal(raw, &last); err != nil {
		return "", false, fmt.Errorf("%w: %w", errMalformedSessionFile, err)
	}
	if last.Version != webSessionCacheVersion || strings.TrimSpace(last.Key) == "" {
		return "", false, nil
	}
	return strings.TrimSpace(last.Key), true, nil
}

// readSessionCacheFile reads one cache entry without following a symlink in
// the cache pathname. Empty regular files are still returned to the JSON
// decoder so they retain the existing malformed-entry behavior.
func readSessionCacheFile(path string) ([]byte, error) {
	file, err := secureopen.OpenExistingNoFollow(path)
	if err != nil {
		if info, statErr := os.Lstat(path); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: refusing symlink %q", errUnsafeSessionCacheFile, path)
		}
		return nil, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("failed to stat web session cache file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: path is not a regular file: %q", errUnsafeSessionCacheFile, path)
	}
	if info.Size() > webSessionCacheMaxBytes {
		return nil, fmt.Errorf("%w: %q exceeds the %d-byte size limit", errUnsafeSessionCacheFile, path, webSessionCacheMaxBytes)
	}

	return readBoundedSessionCacheFile(file, path)
}

func deleteSessionFromFile(key string) error {
	path, err := webSessionFilePath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func clearLastKeyInFile() error {
	path, err := webSessionLastFilePath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func deleteAllFromFile() error {
	dir, err := webSessionCacheDir()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if (strings.HasPrefix(name, "session-") && strings.HasSuffix(name, ".json")) || name == "last.json" {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

func clearLastKeyInFileIfMatches(key string) error {
	lastKey, ok, err := readLastKeyFromFile()
	if err != nil {
		// Session deletion already succeeded. If the marker is malformed/unreadable,
		// clear it best-effort instead of turning logout into a false-negative.
		_ = clearLastKeyInFile()
		return nil
	}
	if !ok || lastKey != key {
		return nil
	}
	return clearLastKeyInFile()
}
