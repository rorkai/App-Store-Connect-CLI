package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/testguard"
)

const (
	configLockWait = 30 * time.Second
	configLockPoll = 10 * time.Millisecond
)

var errConfigLockTimeout = fmt.Errorf("timed out after %s", configLockWait)

// Test hooks: afterUpdateLoadHook runs once UpdateAllAt has loaded its
// configs, and lockBusyHook each time another holder blocks the lock.
var (
	afterUpdateLoadHook = func() {}
	lockBusyHook        = func() {}
)

// UpdateAt applies update to the config at path while holding a cross-process
// lock on it, so concurrent asc processes do not lose each other's changes.
// A missing config reaches update as an empty Config with exists false. The
// file is written only when update returns nil and changed the config.
func UpdateAt(ctx context.Context, path string, update func(cfg *Config, exists bool) error) error {
	return UpdateAllAt(ctx, []string{path}, func(cfgs []*Config, exists []bool) error {
		return update(cfgs[0], exists[0])
	})
}

// UpdateAllAt is UpdateAt for several distinct config files: it applies
// update to all of them at once and writes each one update changed, holding
// the locks of the changed files only. When a write fails, it restores the
// files it already wrote. It first applies update without locks and returns
// without locking or writing anything when no file would change, so update may
// run more than once.
func UpdateAllAt(ctx context.Context, paths []string, update func(cfgs []*Config, exists []bool) error) error {
	for _, path := range paths {
		if err := checkWritablePath(path); err != nil {
			return err
		}
	}
	_, _, changes, err := applyUpdate(paths, update, func() {})
	if err != nil {
		return err
	}
	locked := make([]bool, len(paths))
	for {
		grew := false
		for i, data := range changes {
			if data != nil && !locked[i] {
				locked[i], grew = true, true
			}
		}
		if !grew {
			return nil
		}
		if changes, err = updateLocked(ctx, paths, locked, update); err != nil || changes == nil {
			return err
		}
	}
}

// updateLocked applies update while holding the locks of the locked paths and
// writes the changes when update changed no other path. Otherwise it writes
// nothing and returns the changes, so the caller can retry holding more locks.
func updateLocked(ctx context.Context, paths []string, locked []bool, update func(cfgs []*Config, exists []bool) error) ([][]byte, error) {
	lockPaths := make([]string, 0, len(paths))
	for i, path := range paths {
		if locked[i] {
			lockPaths = append(lockPaths, path)
		}
	}
	unlock, err := lockConfigs(ctx, lockPaths)
	if err != nil {
		return nil, err
	}
	defer unlock()

	exists, originals, changes, err := applyUpdate(paths, update, afterUpdateLoadHook)
	if err != nil {
		return nil, err
	}
	for i, data := range changes {
		if data != nil && !locked[i] {
			return changes, nil
		}
	}
	written := make([]int, 0, len(paths))
	for i, data := range changes {
		if data == nil {
			continue
		}
		if err := writeConfigFile(paths[i], data); err != nil {
			if _, ok := errors.AsType[replacedError](err); ok {
				written = append(written, i)
			}
			err = fmt.Errorf("failed to write config: %w", err)
			return nil, errors.Join(err, restoreConfigs(paths, originals, exists, written))
		}
		written = append(written, i)
	}
	return nil, nil
}

// applyUpdate loads the configs at paths, applies update to them, and returns
// the marshalled config for each one update changed, nil for the others.
func applyUpdate(paths []string, update func(cfgs []*Config, exists []bool) error, afterLoad func()) ([]bool, [][]byte, [][]byte, error) {
	cfgs := make([]*Config, len(paths))
	exists := make([]bool, len(paths))
	originals := make([][]byte, len(paths))
	for i, path := range paths {
		cfg, err := LoadAt(path)
		switch {
		case errors.Is(err, ErrNotFound):
			cfg = &Config{}
		case err != nil:
			return nil, nil, nil, err
		default:
			exists[i] = true
		}
		data, err := marshalConfig(cfg)
		if err != nil {
			return nil, nil, nil, err
		}
		cfgs[i], originals[i] = cfg, data
	}
	afterLoad()

	if err := update(cfgs, exists); err != nil {
		return nil, nil, nil, err
	}
	changes := make([][]byte, len(paths))
	for i, cfg := range cfgs {
		data, err := marshalConfig(cfg)
		if err != nil {
			return nil, nil, nil, err
		}
		if !bytes.Equal(data, originals[i]) {
			changes[i] = data
		}
	}
	return exists, originals, changes, nil
}

func restoreConfigs(paths []string, originals [][]byte, exists []bool, written []int) error {
	var restoreErrors []error
	for _, i := range slices.Backward(written) {
		var err error
		if exists[i] {
			err = writeConfigFile(paths[i], originals[i])
		} else {
			err = os.Remove(paths[i])
		}
		if err != nil {
			restoreErrors = append(restoreErrors, fmt.Errorf("restore config %q: %s", paths[i], err.Error()))
		}
	}
	return errors.Join(restoreErrors...)
}

// CheckUpdatable returns the error UpdateAt would return before applying an
// update to path: a path that may not be written or a config that cannot be
// loaded. A missing config is updatable.
func CheckUpdatable(path string) error {
	if err := checkWritablePath(path); err != nil {
		return err
	}
	if _, err := LoadAt(path); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

func checkWritablePath(path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("failed to write config: empty path")
	}
	if testguard.Hides(path) {
		return fmt.Errorf("failed to write config: %s belongs to the developer running the tests; set %s or HOME in the test", path, configPathEnvVar)
	}
	return nil
}

func marshalConfig(cfg *Config) ([]byte, error) {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}
	return data, nil
}

// lockConfigs takes the lock of every path in a fixed order, so two processes
// locking the same files cannot deadlock.
func lockConfigs(ctx context.Context, paths []string) (func(), error) {
	ordered := make([]string, len(paths))
	for i, path := range paths {
		if err := ensureConfigDirPath(filepath.Dir(path)); err != nil {
			return nil, fmt.Errorf("failed to lock config: %w", err)
		}
		ordered[i] = resolveConfigPath(path)
	}
	for i := range paths {
		for _, other := range paths[i+1:] {
			if SamePath(paths[i], other) {
				return nil, fmt.Errorf("failed to lock config: duplicate path in %q", paths)
			}
		}
	}
	slices.Sort(ordered)

	ctx, cancel := context.WithTimeoutCause(ctx, configLockWait, errConfigLockTimeout)
	defer cancel()
	unlocks := make([]func(), 0, len(ordered))
	unlockAll := func() {
		for _, unlock := range slices.Backward(unlocks) {
			unlock()
		}
	}
	for _, path := range ordered {
		unlock, err := lockConfig(ctx, path)
		if err != nil {
			unlockAll()
			return nil, err
		}
		unlocks = append(unlocks, unlock)
	}
	return unlockAll, nil
}

// SamePath reports whether a and b name one directory entry, so replacing one
// replaces the other. When both exist, that holds when their directories are
// the same, they are the same file, and their names are byte-equal or differ
// only in case with the directory listing at most one of the two spellings, as
// a case-insensitive filesystem does. Hard links under other names, including
// case variants a case-sensitive directory lists separately, stay distinct.
// When either is missing, they are the same once symlinks in their existing
// directories are resolved, as the config lock resolves them.
func SamePath(a, b string) bool {
	infoA, errA := os.Lstat(a)
	infoB, errB := os.Lstat(b)
	if errA != nil || errB != nil {
		return resolveConfigPath(a) == resolveConfigPath(b)
	}
	dirA, errA := os.Stat(filepath.Dir(a))
	dirB, errB := os.Stat(filepath.Dir(b))
	nameA, nameB := filepath.Base(a), filepath.Base(b)
	if errA != nil || errB != nil || !os.SameFile(dirA, dirB) || !os.SameFile(infoA, infoB) || !strings.EqualFold(nameA, nameB) {
		return false
	}
	if nameA == nameB {
		return true
	}
	dir, err := os.Open(filepath.Dir(a))
	if err != nil {
		return false
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	return err == nil && (!slices.Contains(names, nameA) || !slices.Contains(names, nameB))
}

func resolveConfigPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	dir, rest := filepath.Dir(abs), filepath.Base(abs)
	for {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs
		}
		dir, rest = parent, filepath.Join(filepath.Base(dir), rest)
	}
}

// lockConfig takes an exclusive lock on the 0600 file beside path, waiting
// until ctx ends while another process holds it.
func lockConfig(ctx context.Context, path string) (func(), error) {
	dir := filepath.Dir(path)
	lockName := filepath.Base(path) + ".lock"
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to lock config: %w", err)
	}
	file, err := secureopen.OpenLockFileNoFollowInRoot(root, lockName, 0o600)
	_ = root.Close()
	if err != nil {
		return nil, fmt.Errorf("failed to lock config: %w", err)
	}

	for {
		locked, err := tryLockFile(file)
		if err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("failed to lock config: %w", err)
		}
		if locked {
			unlock := func() {
				_ = unlockFile(file)
				_ = file.Close()
			}
			// The other process may release the lock just as ctx ends.
			if ctx.Err() != nil {
				unlock()
				return nil, fmt.Errorf("failed to lock config: %w", context.Cause(ctx))
			}
			return unlock, nil
		}
		lockBusyHook()
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, fmt.Errorf("another asc process is updating config %s; %w", path, context.Cause(ctx))
		case <-time.After(configLockPoll):
		}
	}
}
