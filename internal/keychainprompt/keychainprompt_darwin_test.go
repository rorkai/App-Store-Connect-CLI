//go:build darwin && cgo

package keychainprompt

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	gokeychain "github.com/99designs/go-keychain"
	"github.com/99designs/keyring"
	"golang.org/x/sys/unix"
)

type missingKeyring struct{ keyring.Keyring }

func (missingKeyring) Get(string) (keyring.Item, error) {
	return keyring.Item{}, keyring.ErrKeyNotFound
}

func TestGuardReportsItemsNeedingApprovalWhilePromptsAreOff(t *testing.T) {
	tests := []struct {
		name       string
		suppressed bool
		probe      error
		want       error
	}{
		{name: "missing item", suppressed: true, probe: gokeychain.ErrorItemNotFound, want: keyring.ErrKeyNotFound},
		{name: "interaction not allowed", suppressed: true, probe: gokeychain.ErrorInteractionNotAllowed, want: ErrInteractionNotAllowed},
		{name: "auth failed", suppressed: true, probe: gokeychain.ErrorAuthFailed, want: ErrInteractionNotAllowed},
		{name: "no keychain available", suppressed: true, probe: gokeychain.ErrorNotAvailable, want: keyring.ErrKeyNotFound},
		{name: "prompts on", suppressed: false, probe: gokeychain.ErrorInteractionNotAllowed, want: keyring.ErrKeyNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			suppressed.Store(test.suppressed)
			t.Cleanup(func() { suppressed.Store(false) })
			g := guard{Keyring: missingKeyring{}, probe: func(string) error { return test.probe }}
			if _, err := g.Get("asc:credential:test"); !errors.Is(err, test.want) {
				t.Fatalf("Get() error = %v, want %v", err, test.want)
			}
		})
	}
}

type countingKeyring struct {
	keyring.Keyring
	calls *atomic.Int32
}

func (k countingKeyring) Get(string) (keyring.Item, error) {
	k.calls.Add(1)
	return keyring.Item{Data: []byte("secret")}, nil
}

func TestSerializedGetWaitsForAnotherRunsKeychainPrompt(t *testing.T) {
	expired := make(chan time.Time)
	close(expired)
	tests := []struct {
		name      string
		held      bool
		timer     <-chan time.Time
		wantErr   error
		wantCalls int32
	}{
		{name: "lock free reads the item", wantCalls: 1},
		{name: "lock held past the wait fails without prompting", held: true, timer: expired, wantErr: ErrInteractionNotAllowed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			if test.held {
				file, err := os.OpenFile(filepath.Join(dir, lockFileName), os.O_CREATE|os.O_RDWR, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				if err := unix.Flock(int(file.Fd()), unix.LOCK_EX); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = file.Close() })
			}
			restore := serialize(dir, time.Minute, func(time.Duration) <-chan time.Time { return test.timer })
			t.Cleanup(restore)

			var calls atomic.Int32
			g := guard{Keyring: countingKeyring{calls: &calls}}
			_, err := g.Get("asc:credential:test")
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("Get() error = %v, want %v", err, test.wantErr)
			}
			if got := calls.Load(); got != test.wantCalls {
				t.Fatalf("keychain reads = %d, want %d", got, test.wantCalls)
			}
		})
	}
}
