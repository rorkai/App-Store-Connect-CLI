//go:build !darwin || !cgo

package signing

import (
	"fmt"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func defaultKeychainLockState(string) (bool, bool, error) {
	return false, false, shared.NewValidationError(fmt.Errorf("reading keychain lock state requires a cgo-enabled macOS build"))
}
