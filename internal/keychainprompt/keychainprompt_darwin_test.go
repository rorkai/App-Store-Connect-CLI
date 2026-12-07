//go:build darwin && cgo

package keychainprompt

import (
	"errors"
	"testing"

	gokeychain "github.com/99designs/go-keychain"
	"github.com/99designs/keyring"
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
