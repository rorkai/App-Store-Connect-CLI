//go:build darwin && cgo

package keychainprompt

/*
#cgo CFLAGS: -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Security
#include <Security/Security.h>
#include <Security/AuthSession.h>
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	gokeychain "github.com/99designs/go-keychain"
	"github.com/99designs/keyring"
	"golang.org/x/sys/unix"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

var (
	suppressed atomic.Bool
	serialized atomic.Pointer[serialConfig]
	// timedOutRestore undoes the Suppress a timed-out serialized read
	// switched to.
	timedOutRestore atomic.Pointer[func()]
	// heldSince is when the dialog went unanswered that keeps this run's
	// prompts off.
	heldSince  atomic.Pointer[time.Time]
	suppressFn = Suppress

	// suppressMu guards suppressCount, suppressOwned, and suppressActive:
	// prompts stay off until every Suppress has been restored.
	suppressMu     sync.Mutex
	suppressCount  int
	suppressOwned  bool
	suppressActive bool

	interactionAllowed = func() (allowed, ok bool) {
		var value C.Boolean
		if C.SecKeychainGetUserInteractionAllowed(&value) != C.errSecSuccess {
			return false, false
		}
		return value != 0, true
	}
	setInteractionAllowed = func(allowed bool) bool {
		var value C.Boolean
		if allowed {
			value = 1
		}
		return C.SecKeychainSetUserInteractionAllowed(value) == C.errSecSuccess
	}
)

const (
	lockFileName       = "keychain-prompt.lock"
	unansweredFileName = "keychain-prompt.unanswered"
)

// unansweredHold is how long runs skip the dialog after one went unanswered:
// whoever was not there to answer it is unlikely to answer the next one, and
// each one costs the run its whole timeout. A run is kept off only by a
// dialog that waited at least as long as the run itself would, and any run
// with a terminal ends the hold through ClearUnanswered.
const unansweredHold = time.Hour

type serialConfig struct {
	dir         string
	timeout     time.Duration
	after       func(time.Duration) <-chan time.Time
	lockWaiters sync.WaitGroup
}

// Serialize makes keychain reads in this process wait for reads in other asc
// processes, through a lock file in dir, so runs started together show one
// approval dialog instead of one each. A read that has not finished within
// timeout fails with ErrInteractionNotAllowed. Prompts stay on, unless a
// dialog shown from dir went unanswered for at least timeout within
// unansweredHold: then they are off, as Suppress.
func Serialize(dir string, timeout time.Duration) (restore func()) {
	at, held := unansweredAt(dir, time.Now(), timeout)
	if !held {
		return serialize(dir, timeout, time.After)
	}
	promptsOn := suppressFn()
	heldSince.Store(&at)
	return func() {
		heldSince.Store(nil)
		promptsOn()
	}
}

// ClearUnanswered ends the hold an unanswered dialog left in dir. A run with
// a terminal calls it: someone is at this Mac again.
func ClearUnanswered(dir string) {
	root, err := rootfs.New(dir)
	if err != nil {
		return
	}
	defer root.Close()
	if data, _, err := root.ReadFileOptional(unansweredFileName); err != nil || len(data) == 0 {
		return
	}
	_ = root.WriteFile(unansweredFileName, nil, 0o600)
}

// unansweredAt reports when a dialog shown from dir went unanswered, if that
// was less than unansweredHold before now and it had waited at least timeout.
func unansweredAt(dir string, now time.Time, timeout time.Duration) (at time.Time, held bool) {
	root, err := rootfs.New(dir)
	if err != nil {
		return time.Time{}, false
	}
	defer root.Close()
	data, _, err := root.ReadFileOptional(unansweredFileName)
	if err != nil {
		return time.Time{}, false
	}
	note := strings.Fields(string(data))
	if len(note) != 2 {
		return time.Time{}, false
	}
	at, err = time.Parse(time.RFC3339, note[0])
	if err != nil {
		return time.Time{}, false
	}
	waited, err := time.ParseDuration(note[1])
	if err != nil {
		return time.Time{}, false
	}
	age := now.Sub(at)
	return at, age >= 0 && age < unansweredHold && waited >= timeout
}

// heldReason says why a run kept off by an unanswered dialog did not ask.
func heldReason() string {
	at := heldSince.Load()
	if at == nil {
		return ""
	}
	const clock = "15:04"
	return fmt.Sprintf(": an approval dialog got no answer at %s, so this run did not show another; runs without a terminal show one again after %s, or after any asc run in Terminal",
		at.Local().Format(clock), at.Add(unansweredHold).Local().Format(clock))
}

func noteUnanswered(dir string, now time.Time, waited time.Duration) {
	root, err := rootfs.New(dir)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.WriteFile(unansweredFileName, []byte(now.UTC().Format(time.RFC3339)+" "+waited.String()), 0o600)
}

func serialize(dir string, timeout time.Duration, after func(time.Duration) <-chan time.Time) func() {
	serialized.Store(&serialConfig{dir: dir, timeout: timeout, after: after})
	return func() {
		serialized.Store(nil)
		if restore := timedOutRestore.Swap(nil); restore != nil {
			(*restore)()
		}
	}
}

// ApprovalWait returns the time Serialize set for a read that opens an
// approval dialog. It is 0 when this run opens none or waits on it without a
// limit.
func ApprovalWait() time.Duration {
	c := serialized.Load()
	if c == nil || suppressed.Load() {
		return 0
	}
	return c.timeout
}

// CanPrompt reports whether this process's security session can show a
// keychain dialog: it has graphics access and is not a remote login.
func CanPrompt() bool {
	var id C.SecuritySessionId
	var attrs C.SessionAttributeBits
	if C.SessionGetInfo(C.callerSecuritySession, &id, &attrs) != C.errSessionSuccess {
		return false
	}
	return attrs&C.sessionHasGraphicAccess != 0 && attrs&C.sessionIsRemote == 0
}

// lock takes the cross-process prompt lock. Without a usable lock file the
// read goes ahead unserialized.
func (c *serialConfig) lock() (unlock func()) {
	root, err := rootfs.New(c.dir)
	if err != nil {
		return func() {}
	}
	defer root.Close()
	if root.MkdirAll(".", 0o700) != nil {
		return func() {}
	}
	osRoot, err := root.OpenRoot()
	if err != nil {
		return func() {}
	}
	defer osRoot.Close()
	file, err := osRoot.OpenFile(lockFileName, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return func() {}
	}
	for {
		err = unix.Flock(int(file.Fd()), unix.LOCK_EX)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = file.Close()
		return func() {}
	}
	return func() {
		_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
		_ = file.Close()
	}
}

func (g guard) serializedGet(c *serialConfig, key string) (keyring.Item, error) {
	type result struct {
		item keyring.Item
		err  error
	}
	done := make(chan result, 1)
	var abandoned, asked atomic.Bool
	c.lockWaiters.Add(1)
	go func() {
		waited := false
		defer func() {
			if !waited {
				c.lockWaiters.Done()
			}
		}()
		if abandoned.Load() {
			return
		}
		unlock := c.lock()
		defer unlock()
		if abandoned.Load() {
			return
		}
		waited = true
		c.lockWaiters.Done()
		asked.Store(true)
		item, err := g.read(key)
		done <- result{item, err}
	}()
	select {
	case r := <-done:
		return r.item, r.err
	case <-c.after(c.timeout):
		abandoned.Store(true)
		if asked.Load() {
			noteUnanswered(c.dir, time.Now(), c.timeout)
		}
		// The abandoned read may still hold the lock and its dialog; later
		// reads in this process fail fast instead of waiting on it again.
		// Prompts go off before reads stop being serialized, so no read in
		// between can prompt without a time limit.
		restore := suppressFn()
		if serialized.CompareAndSwap(c, nil) {
			timedOutRestore.Store(&restore)
		} else {
			restore()
		}
		return keyring.Item{}, fmt.Errorf("%w: the keychain approval dialog got no answer within %s", ErrInteractionNotAllowed, c.timeout)
	}
}

// read is keyring's Get with the keychain's status kept for an item that
// needs approval, whose approval dialog was denied or cancelled; any other
// failure is keyring.ErrKeyNotFound, as keyring reports it.
func (g guard) read(key string) (keyring.Item, error) {
	results, err := g.query(key)
	var status gokeychain.Error
	if errors.As(err, &status) {
		switch status {
		case gokeychain.ErrorInteractionNotAllowed:
			return keyring.Item{}, fmt.Errorf("%w (%d)", ErrInteractionNotAllowed, status)
		case gokeychain.ErrorAuthFailed, errUserCanceled:
			return keyring.Item{}, fmt.Errorf("%w (%d)", ErrAccessDenied, status)
		}
	}
	if err != nil || len(results) == 0 {
		return keyring.Item{}, keyring.ErrKeyNotFound
	}
	return keyring.Item{
		Key:         key,
		Data:        results[0].Data,
		Label:       results[0].Label,
		Description: results[0].Description,
	}, nil
}

// errUserCanceled is errSecUserCanceled: the approval dialog was cancelled.
const errUserCanceled = gokeychain.Error(-128)

// Suppress turns off keychain prompts for this process until the returned
// function is called. Prompts come back on only after every Suppress still in
// effect has been restored, and only if this package turned them off.
func Suppress() (restore func()) {
	suppressMu.Lock()
	defer suppressMu.Unlock()
	if suppressCount == 0 {
		allowed, ok := interactionAllowed()
		if !ok {
			return func() {}
		}
		suppressOwned = allowed && setInteractionAllowed(false)
		suppressActive = !allowed || suppressOwned
	}
	suppressCount++
	suppressed.Store(suppressActive)
	var once sync.Once
	return func() {
		once.Do(func() {
			suppressMu.Lock()
			defer suppressMu.Unlock()
			suppressCount--
			if suppressCount > 0 {
				return
			}
			if suppressOwned {
				setInteractionAllowed(true)
			}
			suppressOwned = false
			suppressActive = false
			suppressed.Store(false)
		})
	}
}

// Wrap makes Get on a macOS keychain report ErrInteractionNotAllowed instead
// of keyring.ErrKeyNotFound, which keyring returns for any failed query, when
// prompts are off and the item exists but needs approval.
func Wrap(kr keyring.Keyring, cfg keyring.Config) keyring.Keyring {
	if kr == nil || len(cfg.AllowedBackends) > 0 && !slices.Contains(cfg.AllowedBackends, keyring.KeychainBackend) {
		return kr
	}
	var path string
	if cfg.KeychainName != "" {
		path = cfg.KeychainName + ".keychain"
	}
	return guard{Keyring: kr, query: func(account string) ([]gokeychain.QueryResult, error) {
		query := gokeychain.NewItem()
		query.SetSecClass(gokeychain.SecClassGenericPassword)
		query.SetService(cfg.ServiceName)
		query.SetAccount(account)
		query.SetMatchLimit(gokeychain.MatchLimitOne)
		query.SetReturnAttributes(true)
		query.SetReturnData(true)
		if path != "" {
			query.SetMatchSearchList(gokeychain.NewWithPath(path))
		}
		return gokeychain.QueryItem(query)
	}}
}

type guard struct {
	keyring.Keyring
	query func(account string) ([]gokeychain.QueryResult, error)
}

// Set never prompts while reads are serialized: a write that needs approval
// fails instead of opening a dialog nothing waits on.
func (g guard) Set(item keyring.Item) error {
	if serialized.Load() != nil {
		defer suppressFn()()
	}
	return g.Keyring.Set(item)
}

// Remove never prompts while reads are serialized, as Set.
func (g guard) Remove(key string) error {
	if serialized.Load() != nil {
		defer suppressFn()()
	}
	return g.Keyring.Remove(key)
}

// Get waits for other runs' prompts only while prompts are on: a read with
// prompts off cannot show a dialog.
func (g guard) Get(key string) (keyring.Item, error) {
	if c := serialized.Load(); c != nil && !suppressed.Load() {
		return g.serializedGet(c, key)
	}
	item, err := g.Keyring.Get(key)
	if !errors.Is(err, keyring.ErrKeyNotFound) || !suppressed.Load() {
		return item, err
	}
	var status gokeychain.Error
	if _, probeErr := g.query(key); errors.As(probeErr, &status) && (status == gokeychain.ErrorInteractionNotAllowed || status == gokeychain.ErrorAuthFailed) {
		return keyring.Item{}, fmt.Errorf("%w (%d)%s", ErrInteractionNotAllowed, status, heldReason())
	}
	return item, err
}
