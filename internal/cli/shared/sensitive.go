package shared

import (
	"bytes"
	"flag"
	"fmt"
	"io"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const (
	// IncludeSensitiveFlagName is the per-invocation opt-in for printing secrets.
	IncludeSensitiveFlagName = "include-sensitive"

	// IncludeSensitiveFlagUsage documents the opt-in. It has no environment
	// variable default: a secret must never become visible because of ambient
	// configuration.
	IncludeSensitiveFlagUsage = "Print secret values such as demo account passwords instead of \"" +
		"(redacted)\"; applies only to this invocation"

	// IncludeSensitiveWarning is written to stderr whenever the opt-in is used.
	IncludeSensitiveWarning = "Warning: --include-sensitive prints secrets in plain text; " +
		"they can persist in shell history, CI logs, and terminal scrollback."

	// hiddenDemoPasswordNote is written to stderr when printed JSON holds the
	// placeholder where a demo account password would be.
	hiddenDemoPasswordNote = "Note: demoAccountPassword is hidden; \"" + asc.RedactedValuePlaceholder + "\" is not the password. " +
		"Commands with --include-sensitive print it, for example asc review details-get and asc testflight review view."
)

// hiddenDemoPasswordWriter passes JSON on and remembers whether it held the
// placeholder of a demo account password.
type hiddenDemoPasswordWriter struct {
	io.Writer
	found bool
}

func (w *hiddenDemoPasswordWriter) Write(p []byte) (int, error) {
	const key, value = `"demoAccountPassword":`, `"` + asc.RedactedValuePlaceholder + `"`
	w.found = w.found || bytes.Contains(p, []byte(key+value)) || bytes.Contains(p, []byte(key+" "+value))
	return w.Writer.Write(p)
}

// printJSONWithHiddenPasswordNote prints data as JSON and says on errOut when a
// demo account password in it was withheld.
func printJSONWithHiddenPasswordNote(out, errOut io.Writer, data any, pretty bool) error {
	writer := &hiddenDemoPasswordWriter{Writer: out}
	if err := printJSONOutput(writer, data, pretty); err != nil {
		return err
	}
	if writer.found && errOut != nil {
		fmt.Fprintln(errOut, hiddenDemoPasswordNote)
	}
	return nil
}

// BindIncludeSensitiveFlag registers --include-sensitive on the flag set.
func BindIncludeSensitiveFlag(fs *flag.FlagSet) *bool {
	return fs.Bool(IncludeSensitiveFlagName, false, IncludeSensitiveFlagUsage)
}

// WarnIncludeSensitive writes the plaintext-secret warning when the opt-in is
// enabled. It is a no-op otherwise so default output stays quiet.
func WarnIncludeSensitive(w io.Writer, includeSensitive bool) {
	if !includeSensitive || w == nil {
		return
	}
	fmt.Fprintln(w, IncludeSensitiveWarning)
}
