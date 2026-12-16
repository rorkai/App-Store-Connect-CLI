//go:build darwin && cgo

package keychainprompt

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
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
			g := guard{Keyring: missingKeyring{}, query: func(string) ([]gokeychain.QueryResult, error) { return nil, test.probe }}
			if _, err := g.Get("asc:credential:test"); !errors.Is(err, test.want) {
				t.Fatalf("Get() error = %v, want %v", err, test.want)
			}
		})
	}
}

type itemKeyring struct{ keyring.Keyring }

func (itemKeyring) Get(string) (keyring.Item, error) {
	return keyring.Item{Data: []byte("secret")}, nil
}

func (itemKeyring) Set(keyring.Item) error { return nil }

func (itemKeyring) Remove(string) error { return nil }

// holdPromptLock takes the prompt lock in dir as another asc process would.
func holdPromptLock(t *testing.T, dir string) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(dir, lockFileName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
}

// fakeSuppress replaces Suppress and counts calls and restores.
func fakeSuppress(t *testing.T) (calls, restores *int) {
	t.Helper()
	calls, restores = new(int), new(int)
	previous := suppressFn
	suppressFn = func() func() {
		*calls++
		return func() { *restores++ }
	}
	t.Cleanup(func() { suppressFn = previous })
	return calls, restores
}

func TestSerializedGetReportsApprovalAndWaitsForAnotherRunsPrompt(t *testing.T) {
	expired := make(chan time.Time)
	close(expired)
	tests := []struct {
		name        string
		held        bool
		timer       <-chan time.Time
		queryErr    error
		wantErr     error
		wantQueries int32
	}{
		{name: "lock free reads the item", wantQueries: 1},
		{name: "missing item", queryErr: gokeychain.ErrorItemNotFound, wantErr: keyring.ErrKeyNotFound, wantQueries: 1},
		{name: "interaction not allowed", queryErr: gokeychain.ErrorInteractionNotAllowed, wantErr: ErrInteractionNotAllowed, wantQueries: 1},
		{name: "approval denied", queryErr: gokeychain.ErrorAuthFailed, wantErr: ErrAccessDenied, wantQueries: 1},
		{name: "dialog cancelled", queryErr: gokeychain.Error(-128), wantErr: ErrAccessDenied, wantQueries: 1},
		{name: "no keychain available", queryErr: gokeychain.ErrorNotAvailable, wantErr: keyring.ErrKeyNotFound, wantQueries: 1},
		{name: "lock held past the wait fails without prompting", held: true, timer: expired, wantErr: ErrInteractionNotAllowed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fakeSuppress(t)
			dir := t.TempDir()
			if test.held {
				holdPromptLock(t, dir)
			}
			restore := serialize(dir, time.Minute, func(time.Duration) <-chan time.Time { return test.timer })
			t.Cleanup(restore)

			var queries atomic.Int32
			g := guard{Keyring: missingKeyring{}, query: func(string) ([]gokeychain.QueryResult, error) {
				queries.Add(1)
				if test.queryErr != nil {
					return nil, test.queryErr
				}
				return []gokeychain.QueryResult{{Data: []byte("secret")}}, nil
			}}
			item, err := g.Get("asc:credential:test")
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("Get() error = %v, want %v", err, test.wantErr)
			}
			if test.wantErr == nil && string(item.Data) != "secret" {
				t.Fatalf("Get() data = %q, want secret", item.Data)
			}
			if got := queries.Load(); got != test.wantQueries {
				t.Fatalf("keychain queries = %d, want %d", got, test.wantQueries)
			}
		})
	}
}

func TestSerializedGetStopsWaitingOnTheLockAfterATimeout(t *testing.T) {
	calls, restores := fakeSuppress(t)
	dir := t.TempDir()
	holdPromptLock(t, dir)
	expired := make(chan time.Time)
	close(expired)
	restore := serialize(dir, time.Minute, func(time.Duration) <-chan time.Time { return expired })

	g := guard{Keyring: itemKeyring{}, query: func(string) ([]gokeychain.QueryResult, error) {
		t.Error("keychain queried while another run holds the lock")
		return nil, nil
	}}
	if _, err := g.Get("asc:credential:first"); !errors.Is(err, ErrInteractionNotAllowed) {
		t.Fatalf("first Get() error = %v, want %v", err, ErrInteractionNotAllowed)
	}
	if item, err := g.Get("asc:credential:second"); err != nil || string(item.Data) != "secret" {
		t.Fatalf("second Get() = %q, %v; want a read without the lock", item.Data, err)
	}
	if *calls != 1 {
		t.Fatalf("Suppress calls = %d, want 1", *calls)
	}
	restore()
	if *restores != 1 {
		t.Fatalf("Suppress restores = %d, want 1", *restores)
	}
}

func TestSerializedWritesDoNotPromptOrWaitForTheLock(t *testing.T) {
	calls, restores := fakeSuppress(t)
	dir := t.TempDir()
	holdPromptLock(t, dir)
	restore := serialize(dir, time.Minute, func(time.Duration) <-chan time.Time { return nil })
	t.Cleanup(restore)

	g := guard{Keyring: itemKeyring{}}
	if err := g.Set(keyring.Item{Key: "asc:credential:test"}); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if err := g.Remove("asc:credential:test"); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if *calls != 2 || *restores != 2 {
		t.Fatalf("Suppress calls/restores = %d/%d, want 2/2", *calls, *restores)
	}
}

type blockingSetKeyring struct {
	keyring.Keyring
	entered, release chan struct{}
}

func (k blockingSetKeyring) Set(keyring.Item) error {
	close(k.entered)
	<-k.release
	return nil
}

func TestTimedOutReadKeepsPromptsOffWhenAnOverlappingWriteFinishes(t *testing.T) {
	var stateMu sync.Mutex
	allowed := true
	previousGet, previousSet := interactionAllowed, setInteractionAllowed
	interactionAllowed = func() (bool, bool) {
		stateMu.Lock()
		defer stateMu.Unlock()
		return allowed, true
	}
	setInteractionAllowed = func(value bool) bool {
		stateMu.Lock()
		defer stateMu.Unlock()
		allowed = value
		return true
	}
	t.Cleanup(func() { interactionAllowed, setInteractionAllowed = previousGet, previousSet })
	promptsAllowed := func() bool {
		stateMu.Lock()
		defer stateMu.Unlock()
		return allowed
	}

	dir := t.TempDir()
	holdPromptLock(t, dir)
	expired := make(chan time.Time)
	close(expired)
	restore := serialize(dir, time.Minute, func(time.Duration) <-chan time.Time { return expired })

	kr := blockingSetKeyring{entered: make(chan struct{}), release: make(chan struct{})}
	g := guard{Keyring: kr, query: func(string) ([]gokeychain.QueryResult, error) {
		t.Error("keychain queried while another run holds the lock")
		return nil, nil
	}}
	written := make(chan error, 1)
	go func() { written <- g.Set(keyring.Item{Key: "asc:credential:test"}) }()
	<-kr.entered
	if _, err := g.Get("asc:credential:test"); !errors.Is(err, ErrInteractionNotAllowed) {
		t.Fatalf("Get() error = %v, want %v", err, ErrInteractionNotAllowed)
	}
	close(kr.release)
	if err := <-written; err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if promptsAllowed() || !suppressed.Load() {
		t.Fatal("prompts back on after the write while the timed-out read still turns them off")
	}
	restore()
	if !promptsAllowed() || suppressed.Load() {
		t.Fatal("prompts still off after the run restored them")
	}
}
