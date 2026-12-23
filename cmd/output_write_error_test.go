package cmd

import (
	"bytes"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type fullDiskWriter struct{}

func (fullDiskWriter) Write([]byte) (int, error) { return 0, syscall.ENOSPC }

func TestRunFailsWhenHumanOutputCannotBeWritten(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	for _, format := range []string{"table", "markdown"} {
		t.Run(format, func(t *testing.T) {
			d := shared.DefaultDeps()
			var stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = fullDiskWriter{}, &stderr

			code := RunWithDeps([]string{"localizations", "supported-locales", "--output", format}, "test-version", d)

			if code != ExitError || !strings.Contains(stderr.String(), syscall.ENOSPC.Error()) {
				t.Fatalf("exit = %d, stderr = %q; want exit %d naming the write error", code, stderr.String(), ExitError)
			}
		})
	}
}
