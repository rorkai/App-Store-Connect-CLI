//go:build darwin && cgo

package testguard

import (
	"errors"
	"strings"
	"testing"

	"github.com/99designs/keyring"
)

type missingKeyring struct{ keyring.Keyring }

func (missingKeyring) Get(string) (keyring.Item, error) {
	return keyring.Item{}, keyring.ErrKeyNotFound
}

func TestKeychainAccessGuardSurfacesSuppressedACLStatus(t *testing.T) {
	tests := []struct {
		name       string
		status     int32
		wantErr    bool
		wantSubstr string
	}{
		{name: "not found stays ErrKeyNotFound", status: -25300, wantErr: false},
		{name: "success stays ErrKeyNotFound", status: 0, wantErr: false},
		{name: "auth failed becomes interaction error", status: -25293, wantErr: true, wantSubstr: "interaction is not allowed (-25293)"},
		{name: "interaction not allowed becomes interaction error", status: -25308, wantErr: true, wantSubstr: "interaction is not allowed (-25308)"},
		{name: "no access becomes interaction error", status: -25291, wantErr: true, wantSubstr: "interaction is not allowed (-25291)"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			guard := keychainAccessGuard{
				Keyring:      missingKeyring{},
				service:      "asc",
				keychainName: "",
				probe:        func(string, string, string) int32 { return tc.status },
			}
			_, err := guard.Get("asc:credential:test")
			if !tc.wantErr {
				if !errors.Is(err, keyring.ErrKeyNotFound) {
					t.Fatalf("Get() error = %v, want ErrKeyNotFound", err)
				}
				return
			}
			if errors.Is(err, keyring.ErrKeyNotFound) || !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("Get() error = %v, want substring %q", err, tc.wantSubstr)
			}
		})
	}
}
