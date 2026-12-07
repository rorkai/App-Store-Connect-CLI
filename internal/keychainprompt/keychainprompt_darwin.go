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
	"slices"
	"sync/atomic"

	gokeychain "github.com/99designs/go-keychain"
	"github.com/99designs/keyring"
)

var suppressed atomic.Bool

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
