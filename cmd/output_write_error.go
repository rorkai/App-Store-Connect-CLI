package cmd

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"syscall"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// outputErrorWriter records the first failed write to a command's stdout.
// Table and Markdown renderers and plain prints do not return write errors, so
// without the record a truncated result would exit 0.
type outputErrorWriter struct {
	io.Writer

	mu  sync.Mutex
	err error
}

func (w *outputErrorWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err != nil {
		w.mu.Lock()
		if w.err == nil {
			w.err = err
		}
		w.mu.Unlock()
	}
	return n, err
}

func (w *outputErrorWriter) firstError() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err == nil {
		return nil
	}
	return fmt.Errorf("write output: %w", w.err)
}

// helpError is firstError for help and version text, where a reader that
// closes the pipe early, as `asc --help | head -1` does, is not a failure.
func (w *outputErrorWriter) helpError() error {
	err := w.firstError()
	if isClosedPipe(err) {
		return nil
	}
	return err
}

// isClosedPipe reports a write to a pipe whose reader is gone. Windows reports
// it as ERROR_BROKEN_PIPE or ERROR_NO_DATA, never as EPIPE.
func isClosedPipe(err error) bool {
	if runtime.GOOS == "windows" {
		return errors.Is(err, syscall.Errno(109)) || errors.Is(err, syscall.Errno(232))
	}
	return errors.Is(err, syscall.EPIPE)
}

// withOutputErrorRecord returns a copy of d whose stdout records failed writes.
func withOutputErrorRecord(d *shared.Deps) (*shared.Deps, *outputErrorWriter) {
	deps, streams := *d, *d.IO
	out := &outputErrorWriter{Writer: d.IO.Out}
	streams.Out = out
	deps.IO = &streams
	return &deps, out
}
