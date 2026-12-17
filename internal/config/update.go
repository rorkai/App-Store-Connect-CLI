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

// UpdateAllAt is UpdateAt for several distinct config files: it locks them
// all, applies update to all of them at once, and writes each one update
// changed. When a write fails, it restores the files it already wrote.
func UpdateAllAt(ctx context.Context, paths []string, update func(cfgs []*Config, exists []bool) error) error {
	for _, path := range paths {
		if err := checkWritablePath(path); err != nil {
			return err
		}
	}
	unlock, err := lockConfigs(ctx, paths)
	if err != nil {
		return err
	}
	defer unlock()

	cfgs := make([]*Config, len(paths))
	exists := make([]bool, len(paths))
	originals := make([][]byte, len(paths))
	for i, path := range paths {
		cfg, err := LoadAt(path)
		switch {
		case errors.Is(err, ErrNotFound):
			cfg = &Config{}
		case err != nil:
			return err
		default:
			exists[i] = true
		}
		data, err := marshalConfig(cfg)
		if err != nil {
			return err
		}
		cfgs[i], originals[i] = cfg, data
	}
	afterUpdateLoadHook()

	if err := update(cfgs, exists); err != nil {
		return err
	}

	written := make([]int, 0, len(paths))
	for i, path := range paths {
		data, err := marshalConfig(cfgs[i])
		if err != nil {
			return err
		}
		if bytes.Equal(data, originals[i]) {
			continue
		}
		if err := writeConfigFile(path, data); err != nil {
			err = fmt.Errorf("failed to write config: %w", err)
			return errors.Join(err, restoreConfigs(paths, originals, exists, written))
		}
		written = append(written, i)
	}
	return nil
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
			restoreErrors = append(restoreErrors, fmt.Errorf("restore config %q: %w", paths[i], err))
		}
	}
	return errors.Join(restoreErrors...)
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
		ordered[i] = filepath.Clean(path)
	}
	slices.Sort(ordered)
	if len(slices.Compact(slices.Clone(ordered))) != len(ordered) {
		return nil, fmt.Errorf("failed to lock config: duplicate path in %q", paths)
	}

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

// lockConfig takes an exclusive lock on the 0600 file beside path, waiting
// until ctx ends while another process holds it.
func lockConfig(ctx context.Context, path string) (func(), error) {
	dir := filepath.Dir(path)
	lockName := filepath.Base(path) + ".lock"
	if err := ensureConfigDirPath(dir); err != nil {
		return nil, fmt.Errorf("failed to lock config: %w", err)
	}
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
			return func() {
				_ = unlockFile(file)
				_ = file.Close()
			}, nil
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
