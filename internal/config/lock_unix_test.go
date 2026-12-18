//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package config

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestUpdateAtWritesUnlockedOnlyWhenFilesystemCannotLock(t *testing.T) {
	tests := []struct {
		name      string
		lockErr   error
		wantWrite bool
	}{
		{name: "ENOTSUP", lockErr: unix.ENOTSUP, wantWrite: true},
		{name: "EOPNOTSUPP", lockErr: unix.EOPNOTSUPP, wantWrite: true},
		{name: "ENOLCK", lockErr: unix.ENOLCK, wantWrite: true},
		{name: "ENOSYS", lockErr: unix.ENOSYS, wantWrite: true},
		{name: "EIO", lockErr: unix.EIO},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			previous := flock
			flock = func(fd int, how int) error {
				if how&unix.LOCK_EX != 0 {
					return test.lockErr
				}
				return previous(fd, how)
			}
			t.Cleanup(func() { flock = previous })

			path := filepath.Join(t.TempDir(), "config.json")
			err := UpdateAt(context.Background(), path, func(cfg *Config, _ bool) error {
				cfg.AppID = "changed"
				return nil
			})
			cfg, loadErr := LoadAt(path)
			if test.wantWrite {
				if err != nil {
					t.Fatalf("UpdateAt() error: %v", err)
				}
				if loadErr != nil || cfg.AppID != "changed" {
					t.Fatalf("LoadAt() = %+v, %v; want AppID changed", cfg, loadErr)
				}
				return
			}
			if err == nil || !errors.Is(err, test.lockErr) || !strings.Contains(err.Error(), "failed to lock config") {
				t.Fatalf("UpdateAt() error = %v, want failed to lock config wrapping %v", err, test.lockErr)
			}
			if !errors.Is(loadErr, ErrNotFound) {
				t.Fatalf("LoadAt() error = %v, want ErrNotFound", loadErr)
			}
		})
	}
}
