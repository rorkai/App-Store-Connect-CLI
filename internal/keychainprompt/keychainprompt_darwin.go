//go:build darwin && cgo

package keychainprompt

/*
#cgo CFLAGS: -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Security
#include <Security/Security.h>
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"slices"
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
)

const lockFileName = "keychain-prompt.lock"

type serialConfig struct {
	dir     string
	timeout time.Duration
	after   func(time.Duration) <-chan time.Time
}

// Serialize makes keychain reads in this process wait for reads in other asc
// processes, through a lock file in dir, so runs started together show one
// approval dialog instead of one each. A read that has not finished within
// timeout fails with ErrInteractionNotAllowed. Prompts stay on.
func Serialize(dir string, timeout time.Duration) (restore func()) {
	return serialize(dir, timeout, time.After)
}

func serialize(dir string, timeout time.Duration, after func(time.Duration) <-chan time.Time) func() {
	serialized.Store(&serialConfig{dir: dir, timeout: timeout, after: after})
	return func() { serialized.Store(nil) }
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
	var abandoned atomic.Bool
	go func() {
		unlock := c.lock()
		defer unlock()
		if abandoned.Load() {
			return
		}
		item, err := g.Keyring.Get(key)
		done <- result{item, err}
	}()
	select {
	case r := <-done:
		return r.item, r.err
	case <-c.after(c.timeout):
		abandoned.Store(true)
		return keyring.Item{}, fmt.Errorf("%w: no approval within %s", ErrInteractionNotAllowed, c.timeout)
	}
}

// Suppress turns off keychain prompts for this process until the returned
// function is called.
func Suppress() (restore func()) {
	var allowed C.Boolean
	if C.SecKeychainGetUserInteractionAllowed(&allowed) != C.errSecSuccess || allowed == 0 ||
		C.SecKeychainSetUserInteractionAllowed(0) != C.errSecSuccess {
		return func() {}
	}
	suppressed.Store(true)
	return func() {
		suppressed.Store(false)
		C.SecKeychainSetUserInteractionAllowed(1)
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
	return guard{Keyring: kr, probe: func(account string) error {
		query := gokeychain.NewItem()
		query.SetSecClass(gokeychain.SecClassGenericPassword)
		query.SetService(cfg.ServiceName)
		query.SetAccount(account)
		query.SetMatchLimit(gokeychain.MatchLimitOne)
		query.SetReturnData(true)
		if path != "" {
			query.SetMatchSearchList(gokeychain.NewWithPath(path))
		}
		_, err := gokeychain.QueryItem(query)
		return err
	}}
}

type guard struct {
	keyring.Keyring
	probe func(account string) error
}

func (g guard) Get(key string) (keyring.Item, error) {
	if c := serialized.Load(); c != nil {
		return g.serializedGet(c, key)
	}
	item, err := g.Keyring.Get(key)
	if !errors.Is(err, keyring.ErrKeyNotFound) || !suppressed.Load() {
		return item, err
	}
	var status gokeychain.Error
	if errors.As(g.probe(key), &status) && (status == gokeychain.ErrorInteractionNotAllowed || status == gokeychain.ErrorAuthFailed) {
		return keyring.Item{}, fmt.Errorf("%w (%d)", ErrInteractionNotAllowed, status)
	}
	return item, err
}
