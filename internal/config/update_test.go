package config

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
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
	err = UpdateAt(ctx, path, func(*Config, bool) error {
		t.Fatal("update ran while another holder had the lock")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("UpdateAt() error = %v, want context.Canceled", err)
	}
	if _, err := LoadAt(path); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LoadAt() error = %v, want ErrNotFound", err)
	}
}
