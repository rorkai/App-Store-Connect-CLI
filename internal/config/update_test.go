package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
)

func setUpdateTestHook(t *testing.T, hook *func(), fn func()) {
	t.Helper()
	previous := *hook
	*hook = fn
	t.Cleanup(func() { *hook = previous })
}

func TestUpdateAtKeepsChangesFromConcurrentUpdaters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := SaveAt(path, &Config{}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	firstLoaded := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondLoaded := make(chan struct{})
	secondBlocked := make(chan struct{})
	var loads atomic.Int32
	setUpdateTestHook(t, &afterUpdateLoadHook, func() {
		switch loads.Add(1) {
		case 1:
			close(firstLoaded)
			<-releaseFirst
		case 2:
			close(secondLoaded)
		}
	})
	var blockedOnce sync.Once
	setUpdateTestHook(t, &lockBusyHook, func() { blockedOnce.Do(func() { close(secondBlocked) }) })

	first := make(chan error, 1)
	go func() {
		first <- UpdateAt(context.Background(), path, func(cfg *Config, _ bool) error {
			cfg.DefaultKeyName = "first"
			return nil
		})
	}()
	<-firstLoaded

	second := make(chan error, 1)
	go func() {
		second <- UpdateAt(context.Background(), path, func(cfg *Config, _ bool) error {
			cfg.AppID = "second"
			return nil
		})
	}()
	// The second updater either waits for the lock or, without one, loads the
	// config the first updater is about to replace.
	select {
	case <-secondBlocked:
	case <-secondLoaded:
	}
	close(releaseFirst)

	if err := <-first; err != nil {
		t.Fatalf("first UpdateAt() error: %v", err)
	}
	if err := <-second; err != nil {
		t.Fatalf("second UpdateAt() error: %v", err)
	}
	cfg, err := LoadAt(path)
	if err != nil {
		t.Fatalf("LoadAt() error: %v", err)
	}
	if cfg.DefaultKeyName != "first" || cfg.AppID != "second" {
		t.Fatalf("config = default_key_name %q, app_id %q; want both updates", cfg.DefaultKeyName, cfg.AppID)
	}
}

func TestUpdateAtStopsWaitingForLockWhenContextEnds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	unlock, err := lockConfigs(context.Background(), []string{path})
	if err != nil {
		t.Fatalf("lockConfigs() error: %v", err)
	}
	defer unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = UpdateAt(ctx, path, func(cfg *Config, _ bool) error {
		cfg.AppID = "changed"
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("UpdateAt() error = %v, want context.Canceled", err)
	}
	if _, err := LoadAt(path); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LoadAt() error = %v, want ErrNotFound", err)
	}
}

func TestUpdateAllAtRejectsPathsReachingOneConfig(t *testing.T) {
	dir := t.TempDir()
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks() error: %v", err)
	}
	tests := []struct {
		name  string
		other string
	}{
		{name: "relative path", other: "config.json"},
		{name: "symlinked directory", other: filepath.Join(resolvedDir, "config.json")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.other == filepath.Join(dir, "config.json") {
				t.Skip("the temporary directory has no symlink to cross")
			}
			t.Chdir(dir)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			err := UpdateAllAt(ctx, []string{filepath.Join(dir, "config.json"), test.other}, func(cfgs []*Config, _ []bool) error {
				for _, cfg := range cfgs {
					cfg.AppID = "changed"
				}
				return nil
			})
			if err == nil || errors.Is(err, context.Canceled) {
				t.Fatalf("UpdateAllAt() error = %v; want a duplicate path error, not a wait on its own lock", err)
			}
		})
	}
}

func TestSamePathMatchesPathsReachingOneConfig(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("Symlink() error: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".asc"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SaveAt(filepath.Join(dir, ".asc", "config.json"), &Config{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, ".asc", "config.json"), filepath.Join(dir, "linked.json")); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	_, caseErr := os.Stat(filepath.Join(dir, ".asc", "CONFIG.json"))
	if caseErr != nil {
		if err := os.Link(filepath.Join(dir, "linked.json"), filepath.Join(dir, "LINKED.json")); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name            string
		a, b            string
		want            bool
		caseInsensitive bool
		caseSensitive   bool
	}{
		{name: "symlinked directory", a: filepath.Join(dir, ".asc", "config.json"), b: filepath.Join(link, ".asc", "config.json"), want: true},
		{name: "symlinked ancestor of a missing directory", a: filepath.Join(dir, "missing", "config.json"), b: filepath.Join(link, "missing", "config.json"), want: true},
		{name: "case-different spelling", a: filepath.Join(dir, ".asc", "config.json"), b: filepath.Join(link, ".asc", "CONFIG.json"), want: true, caseInsensitive: true},
		{name: "hard link", a: filepath.Join(dir, ".asc", "config.json"), b: filepath.Join(link, "linked.json"), want: false},
		{name: "hard links named in different case", a: filepath.Join(dir, "linked.json"), b: filepath.Join(link, "LINKED.json"), want: false, caseSensitive: true},
		{name: "different directories", a: filepath.Join(dir, ".asc", "config.json"), b: filepath.Join(link, "config.json"), want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.caseInsensitive && caseErr != nil {
				t.Skip("the filesystem is case-sensitive")
			}
			if test.caseSensitive && caseErr == nil {
				t.Skip("the filesystem is case-insensitive")
			}
			if got := SamePath(test.a, test.b); got != test.want {
				t.Fatalf("SamePath(%q, %q) = %v, want %v", test.a, test.b, got, test.want)
			}
		})
	}
}

func TestUpdateAllAtLeavesUnchangedConfigInReadOnlyDirectoryUnlocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not enforce POSIX directory permissions")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory write permission")
	}
	readOnlyDir := t.TempDir()
	readOnly := filepath.Join(readOnlyDir, "config.json")
	if err := SaveAt(readOnly, &Config{AppID: "123"}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}
	if err := os.Remove(readOnly + ".lock"); err != nil {
		t.Fatalf("Remove() error: %v", err)
	}
	if err := os.Chmod(readOnlyDir, 0o500); err != nil {
		t.Fatalf("Chmod() error: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(readOnlyDir, 0o700) })
	writable := filepath.Join(t.TempDir(), "config.json")
	if err := SaveAt(writable, &Config{DefaultKeyName: "work"}); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	err := UpdateAllAt(context.Background(), []string{readOnly, writable}, func(cfgs []*Config, _ []bool) error {
		cfgs[1].DefaultKeyName = ""
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateAllAt() error: %v", err)
	}
	cfg, err := LoadAt(writable)
	if err != nil {
		t.Fatalf("LoadAt() error: %v", err)
	}
	if cfg.DefaultKeyName != "" {
		t.Fatalf("default_key_name = %q, want removed", cfg.DefaultKeyName)
	}
	if _, err := os.Lstat(readOnly + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Lstat(read-only lock) error = %v, want not exist", err)
	}
}

func TestUpdateAllAtRestoresConfigReplacedBeforeSyncFailed(t *testing.T) {
	tests := []struct {
		name  string
		count int
	}{
		{name: "only config", count: 1},
		{name: "second of two configs", count: 2},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			paths := make([]string, test.count)
			for i := range paths {
				paths[i] = filepath.Join(t.TempDir(), "config.json")
				if err := SaveAt(paths[i], &Config{AppID: "original"}); err != nil {
					t.Fatalf("SaveAt() error: %v", err)
				}
			}
			last := paths[len(paths)-1]
			syncErr := errors.New("sync failure")
			failed := false
			previousSyncDirFn := syncDirFn
			syncDirFn = func(dir string) error {
				if failed || dir != filepath.Dir(last) {
					return nil
				}
				if cfg, err := LoadAt(last); err == nil && cfg.AppID == "changed" {
					failed = true
					return syncErr
				}
				return nil
			}
			t.Cleanup(func() { syncDirFn = previousSyncDirFn })

			err := UpdateAllAt(context.Background(), paths, func(cfgs []*Config, _ []bool) error {
				for _, cfg := range cfgs {
					cfg.AppID = "changed"
				}
				return nil
			})
			if !errors.Is(err, syncErr) {
				t.Fatalf("UpdateAllAt() error = %v, want sync failure", err)
			}
			for _, path := range paths {
				cfg, err := LoadAt(path)
				if err != nil {
					t.Fatalf("LoadAt() error: %v", err)
				}
				if cfg.AppID != "original" {
					t.Fatalf("%s app_id = %q, want restored to original", path, cfg.AppID)
				}
			}
		})
	}
}

func TestUpdateAllAtRollbackErrorDoesNotHijackPrimaryEIO(t *testing.T) {
	firstDir := t.TempDir()
	secondDir := t.TempDir()
	firstPath := filepath.Join(firstDir, "config.json")
	secondPath := filepath.Join(secondDir, "config.json")
	if err := SaveAt(secondPath, &Config{AppID: "second"}); err != nil {
		t.Fatalf("SaveAt(second) error: %v", err)
	}

	previousSyncDirFn := syncDirFn
	failed := false
	syncDirFn = func(dir string) error {
		if !failed && dir == secondDir {
			if cfg, err := LoadAt(secondPath); err == nil && cfg.AppID == "changed" {
				failed = true
				// firstPath did not exist initially, so restoreConfigs will call
				// os.Remove(firstPath); removing it here forces os.ErrNotExist.
				if err := os.Remove(firstPath); err != nil {
					t.Errorf("remove firstPath to force rollback error: %v", err)
				}
				return syscall.EIO
			}
		}
		return nil
	}
	t.Cleanup(func() { syncDirFn = previousSyncDirFn })

	err := UpdateAllAt(context.Background(), []string{firstPath, secondPath}, func(cfgs []*Config, _ []bool) error {
		for _, cfg := range cfgs {
			cfg.AppID = "changed"
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "restore config") {
		t.Fatalf("UpdateAllAt() error = %v, want rollback failure recorded in message", err)
	}
	if !errors.Is(err, syscall.EIO) {
		t.Fatalf("UpdateAllAt() error = %v, want primary syscall.EIO", err)
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("UpdateAllAt() error = %v, rollback os.ErrNotExist must not hijack primary error classification", err)
	}
}

func TestCreateAtKeepsAConfigSavedWhileWaitingForTheLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	unlock, err := lockConfigs(context.Background(), []string{path})
	if err != nil {
		t.Fatal(err)
	}
	waiting := make(chan struct{})
	var once sync.Once
	setUpdateTestHook(t, &lockBusyHook, func() { once.Do(func() { close(waiting) }) })
	created := make(chan error, 1)
	go func() { created <- CreateAt(context.Background(), path, &Config{}) }()
	select {
	case <-waiting:
	case err := <-created:
		t.Fatalf("CreateAt() = %v before the lock was free", err)
	}
	login := []byte(`{"key_id":"KEY"}`)
	if err := writeConfigFile(path, login); err != nil {
		t.Fatal(err)
	}
	unlock()

	if err := <-created; !errors.Is(err, os.ErrExist) {
		t.Fatalf("CreateAt() error = %v, want os.ErrExist", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(login) {
		t.Fatalf("config = %q, %v; want the saved login", got, err)
	}
}
