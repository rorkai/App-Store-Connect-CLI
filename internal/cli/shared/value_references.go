package shared

import (
	"flag"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// ReviewDetailTextFlags are the text flags of the App Review and beta review
// detail commands.
var ReviewDetailTextFlags = []string{
	"contact-first-name", "contact-last-name", "contact-email", "contact-phone",
	"demo-account-name", "demo-account-password", "notes",
}

// RejectValueReferences refuses a flag whose value is itself an @env: or @file:
// reference. The flag's own reference is resolved before a command runs, so
// such text comes from the file or variable that it named.
func (d *Deps) RejectValueReferences(fs *flag.FlagSet, names ...string) error {
	for _, name := range names {
		f := fs.Lookup(name)
		// @@ marks text that the caller wants sent as it is.
		if !validation.IsValueReference(f.Value.String()) || strings.HasPrefix(d.TypedFlagValue(f), "@@") {
			continue
		}
		message := "--" + name + " resolves to the text of an @env: or @file: reference, not to the value it stands for; pass that reference to the flag directly"
		fmt.Fprintf(d.IO.ErrOut, "Error: %s\n", message)
		return WithDiagnostic(NewReportedUsageError(UsageErrorInvalidValue, message), DiagnosticInvalidInput, "--"+name)
	}
	return nil
}
