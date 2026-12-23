package cmd

import (
	"io"
	"sync"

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
	return w.err
}

// withOutputErrorRecord returns a copy of d whose stdout records failed writes.
func withOutputErrorRecord(d *shared.Deps) (*shared.Deps, *outputErrorWriter) {
	deps, streams := *d, *d.IO
	out := &outputErrorWriter{Writer: d.IO.Out}
	streams.Out = out
	deps.IO = &streams
	return &deps, out
}
