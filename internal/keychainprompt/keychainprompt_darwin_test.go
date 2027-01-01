//go:build darwin && cgo

package keychainprompt

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
		serialized bool
		probe      error
		want       error
	}{
		{name: "missing item", suppressed: true, probe: gokeychain.ErrorItemNotFound, want: keyring.ErrKeyNotFound},
		{name: "interaction not allowed", suppressed: true, probe: gokeychain.ErrorInteractionNotAllowed, want: ErrInteractionNotAllowed},
		{name: "auth failed", suppressed: true, probe: gokeychain.ErrorAuthFailed, want: ErrInteractionNotAllowed},
		{name: "no keychain available", suppressed: true, probe: gokeychain.ErrorNotAvailable, want: keyring.ErrKeyNotFound},
		{name: "prompts on", suppressed: false, probe: gokeychain.ErrorInteractionNotAllowed, want: keyring.ErrKeyNotFound},
		{name: "auth failed while reads are serialized", suppressed: true, serialized: true, probe: gokeychain.ErrorAuthFailed, want: ErrInteractionNotAllowed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			suppressed.Store(test.suppressed)
			t.Cleanup(func() { suppressed.Store(false) })
			if test.serialized {
				dir, bind := newPromptLockTestDir(t)
				t.Cleanup(serializeInDir(t, bind, dir, func(time.Duration) <-chan time.Time { return nil }))
			}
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

func newPromptLockTestDir(t *testing.T) (string, func(*serialConfig)) {
	t.Helper()
	dir := t.TempDir()
	var cfg *serialConfig
	t.Cleanup(func() {
		if cfg != nil {
			cfg.lockWaiters.Wait()
		}
	})
	return dir, func(c *serialConfig) { cfg = c }
}

func serializeInDir(t *testing.T, bind func(*serialConfig), dir string, after func(time.Duration) <-chan time.Time) func() {
	t.Helper()
	restore := serialize(dir, time.Minute, after)
	bind(serialized.Load())
	return restore
}

// holdPromptLock takes the prompt lock in dir as another asc process would,
// until release is called or the test ends.
func holdPromptLock(t *testing.T, dir string) (release func()) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(dir, lockFileName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release = func() { once.Do(func() { _ = file.Close() }) }
	t.Cleanup(release)
	return release
}

// promptLockFree reports whether no one, this process included, holds the
// prompt lock in dir.
func promptLockFree(t *testing.T, dir string) bool {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(dir, lockFileName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Error(err)
		return false
	}
	defer file.Close()
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return false
	}
	_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
	return true
}

// waitForPromptLockWaiter returns once a goroutine is blocked in the system
// call that takes the prompt lock, or once queried is closed. It fails the
// test if neither happens within a minute.
func waitForPromptLockWaiter(t *testing.T, queried <-chan struct{}) {
	t.Helper()
	buf := make([]byte, 1<<20)
	for deadline := time.Now().Add(time.Minute); ; {
		if time.Now().After(deadline) {
			t.Fatal("no goroutine blocked on the prompt lock within a minute")
		}
		select {
		case <-queried:
			return
		default:
		}
		stacks := string(buf[:runtime.Stack(buf, true)])
		for _, stack := range strings.Split(stacks, "\n\n") {
			if strings.Contains(stack, "[syscall") && strings.Contains(stack, "unix.Flock(") && strings.Contains(stack, "(*serialConfig).lock(") {
				return
			}
		}
		runtime.Gosched()
	}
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
		released    bool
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
		{name: "waits for another run to release the lock", held: true, released: true, wantQueries: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fakeSuppress(t)
			dir, bind := newPromptLockTestDir(t)
			release := func() {}
			if test.held {
				release = holdPromptLock(t, dir)
			}
			restore := serializeInDir(t, bind, dir, func(time.Duration) <-chan time.Time { return test.timer })
			t.Cleanup(restore)

			// releaseMu orders the other run's release before any read that
			// waited for it.
			var (
				queries    atomic.Int32
				releaseMu  sync.Mutex
				otherHolds = test.held
				queried    = make(chan struct{})
				queryOnce  sync.Once
			)
			g := guard{Keyring: missingKeyring{}, query: func(string) ([]gokeychain.QueryResult, error) {
				queries.Add(1)
				queryOnce.Do(func() { close(queried) })
				releaseMu.Lock()
				held := otherHolds
				releaseMu.Unlock()
				if held {
					t.Error("keychain queried while another run holds the lock")
				}
				if promptLockFree(t, dir) {
					t.Error("keychain queried without holding the prompt lock")
				}
				if test.queryErr != nil {
					return nil, test.queryErr
				}
				return []gokeychain.QueryResult{{Data: []byte("secret")}}, nil
			}}
			type result struct {
				item keyring.Item
				err  error
			}
			got := make(chan result, 1)
			go func() {
				item, err := g.Get("asc:credential:test")
				got <- result{item, err}
			}()
			if test.released {
				waitForPromptLockWaiter(t, queried)
				releaseMu.Lock()
				release()
				otherHolds = false
				releaseMu.Unlock()
			}
			r := <-got
			item, err := r.item, r.err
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
	dir, bind := newPromptLockTestDir(t)
	holdPromptLock(t, dir)
	expired := make(chan time.Time)
	close(expired)
	restore := serializeInDir(t, bind, dir, func(time.Duration) <-chan time.Time { return expired })

	g := guard{Keyring: itemKeyring{}, query: func(string) ([]gokeychain.QueryResult, error) {
		t.Error("keychain queried while another run holds the lock")
		return nil, nil
	}}
	const want = "keychain interaction not allowed: the keychain approval dialog got no answer within 1m0s"
	if _, err := g.Get("asc:credential:first"); !errors.Is(err, ErrInteractionNotAllowed) || err.Error() != want {
		t.Fatalf("first Get() error = %v, want %q", err, want)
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

func TestRunsSkipTheDialogAfterOneWentUnanswered(t *testing.T) {
	calls, _ := fakeSuppress(t)
	expired := make(chan time.Time)
	close(expired)

	waited, bindWaited := newPromptLockTestDir(t)
	holdPromptLock(t, waited)
	restore := serializeInDir(t, bindWaited, waited, func(time.Duration) <-chan time.Time { return expired })
	if got := ApprovalWait(); got != time.Minute {
		t.Fatalf("ApprovalWait() = %s, want 1m0s for a run that waits on a dialog", got)
	}
	if _, err := (guard{Keyring: itemKeyring{}}).Get("asc:credential:waited"); !errors.Is(err, ErrInteractionNotAllowed) {
		t.Fatalf("Get() behind another run's dialog: error = %v, want %v", err, ErrInteractionNotAllowed)
	}
	restore()
	if _, held := unansweredAt(waited, time.Now(), time.Minute); held {
		t.Fatal("a run that only waited on another run's dialog must not hold later runs off")
	}

	dir, bindDir := newPromptLockTestDir(t)
	asked, answer, timer := make(chan struct{}), make(chan struct{}), make(chan time.Time)
	t.Cleanup(func() { close(answer) })
	go func() {
		<-asked
		close(timer)
	}()
	restore = serializeInDir(t, bindDir, dir, func(time.Duration) <-chan time.Time { return timer })
	g := guard{Keyring: itemKeyring{}, query: func(string) ([]gokeychain.QueryResult, error) {
		close(asked)
		<-answer
		return nil, nil
	}}
	if _, err := g.Get("asc:credential:asked"); !errors.Is(err, ErrInteractionNotAllowed) {
		t.Fatalf("Get() with its own dialog unanswered: error = %v, want %v", err, ErrInteractionNotAllowed)
	}
	restore()
	before := *calls

	nextRun := Serialize(dir, time.Minute)
	t.Cleanup(nextRun)
	if got := ApprovalWait(); got != 0 {
		t.Fatalf("next run: ApprovalWait() = %s, want 0 while prompts are off", got)
	}
	if *calls != before+1 || serialized.Load() != nil {
		t.Fatalf("next run: Suppress calls = %d, want %d; serialized = %v, want prompts off and no wait", *calls, before+1, serialized.Load() != nil)
	}
	suppressed.Store(true)
	t.Cleanup(func() { suppressed.Store(false) })
	needsApproval := guard{Keyring: missingKeyring{}, query: func(string) ([]gokeychain.QueryResult, error) {
		return nil, gokeychain.ErrorInteractionNotAllowed
	}}
	if _, err := needsApproval.Get("asc:credential:held"); !errors.Is(err, ErrInteractionNotAllowed) || !strings.Contains(err.Error(), "got no answer at") {
		t.Fatalf("held Get() error = %v, want %v saying a dialog got no answer", err, ErrInteractionNotAllowed)
	}

	now := time.Now()
	if _, held := unansweredAt(dir, now.Add(unansweredHold-time.Minute), time.Minute); !held {
		t.Fatalf("an unanswered dialog must hold later runs off for %s", unansweredHold)
	}
	if _, held := unansweredAt(dir, now.Add(unansweredHold+time.Minute), time.Minute); held {
		t.Fatalf("an unanswered dialog must not hold later runs off past %s", unansweredHold)
	}
	if _, held := unansweredAt(dir, now, 2*time.Minute); held {
		t.Fatal("a dialog that waited 1m must not hold off a run that would wait 2m")
	}
	ClearUnanswered(dir)
	if _, held := unansweredAt(dir, now, time.Minute); held {
		t.Fatal("a run with a terminal must end the hold")
	}
	nextRun()
	if reason := heldReason(); reason != "" {
		t.Fatalf("after the held run ended, heldReason() = %q, want none", reason)
	}
}

func TestSerializedWritesDoNotPromptOrWaitForTheLock(t *testing.T) {
	calls, restores := fakeSuppress(t)
	dir, bind := newPromptLockTestDir(t)
	holdPromptLock(t, dir)
	restore := serializeInDir(t, bind, dir, func(time.Duration) <-chan time.Time { return nil })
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

	dir, bind := newPromptLockTestDir(t)
	holdPromptLock(t, dir)
	timer := make(chan time.Time)
	restore := serializeInDir(t, bind, dir, func(time.Duration) <-chan time.Time { return timer })

	kr := blockingSetKeyring{entered: make(chan struct{}), release: make(chan struct{})}
	g := guard{Keyring: kr, query: func(string) ([]gokeychain.QueryResult, error) {
		t.Error("keychain queried while another run holds the lock")
		return nil, nil
	}}
	read := make(chan error, 1)
	go func() {
		_, err := g.Get("asc:credential:test")
		read <- err
	}()
	waitForPromptLockWaiter(t, nil)
	written := make(chan error, 1)
	go func() { written <- g.Set(keyring.Item{Key: "asc:credential:test"}) }()
	<-kr.entered
	close(timer)
	if err := <-read; !errors.Is(err, ErrInteractionNotAllowed) {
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

func TestSuppressReportsActiveWhenPromptsWereAlreadyOff(t *testing.T) {
	previousGet, previousSet := interactionAllowed, setInteractionAllowed
	setCalls := 0
	interactionAllowed = func() (bool, bool) { return false, true }
	setInteractionAllowed = func(bool) bool {
		setCalls++
		return true
	}
	t.Cleanup(func() {
		interactionAllowed, setInteractionAllowed = previousGet, previousSet
		suppressed.Store(false)
	})

	restore := Suppress()
	if !suppressed.Load() {
		t.Fatal("suppressed = false when prompts were already off, want true")
	}
	restore()
	if suppressed.Load() {
		t.Fatal("suppressed = true after restore, want false")
	}
	if setCalls != 0 {
		t.Fatalf("setInteractionAllowed called %d times, want 0 when prompts were already off", setCalls)
	}
}
