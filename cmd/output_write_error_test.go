package cmd

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type fullDiskWriter struct{}

func (fullDiskWriter) Write([]byte) (int, error) { return 0, syscall.ENOSPC }

func runWithStdout(t *testing.T, args []string, stdout io.Writer) (code int, stderr string) {
	t.Helper()
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	d := shared.DefaultDeps()
	var errOut bytes.Buffer
	d.IO.Out, d.IO.ErrOut = stdout, &errOut
	code = RunWithDeps(args, "test-version", d)
	return code, errOut.String()
}

func TestRunFailsWhenOutputCannotBeWritten(t *testing.T) {
	for _, args := range [][]string{
		{"localizations", "supported-locales", "--output", "table"},
		{"localizations", "supported-locales", "--output", "markdown"},
		{"version"},
		{"commands"},
		{"search", "builds", "--output", "json"},
		{"--version"},
		{"--read-only", "--version"},
		{},
		{"help"},
		{"--help"},
		{"builds"},
		{"builds", "list", "--help"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, stderr := runWithStdout(t, args, fullDiskWriter{})

			if code != ExitError || strings.Count(stderr, syscall.ENOSPC.Error()) != 1 {
				t.Fatalf("exit = %d, stderr = %q; want exit %d naming the write error once", code, stderr, ExitError)
			}
		})
	}
}

func TestRunReportsUnwrittenHelpAsJSONError(t *testing.T) {
	code, stderr := runWithStdout(t, []string{"--error-format", "json", "builds", "--help"}, fullDiskWriter{})

	if code != ExitError || !strings.Contains(stderr, `"exit_code":1`) {
		t.Fatalf("exit = %d, stderr = %q; want exit %d and a JSON error", code, stderr, ExitError)
	}
}

func TestRunStaysQuietWhenHelpReaderClosesPipe(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--version"}, {}, {"--help"}, {"builds"}, {"builds", "list", "--help"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if code, stderr := runWithStdout(t, args, writer); code != ExitSuccess || stderr != "" {
				t.Fatalf("exit = %d, stderr = %q; want a quiet exit %d", code, stderr, ExitSuccess)
			}
		})
	}
}
