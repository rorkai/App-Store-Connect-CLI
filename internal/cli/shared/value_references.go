package shared

import (
	"fmt"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// RejectValueReference refuses a text from a local file that is nothing but an
// @env: or @file: reference. Only flags and the demo account password read
// references, so App Store Connect would get the reference itself.
func RejectValueReference(field, value string) error {
	if !validation.IsValueReference(value) {
		return nil
	}
	return fmt.Errorf("%s holds only an @env: or @file: reference, which asc does not read there; write the text itself", field)
}
