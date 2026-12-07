// Package boundedio provides size-bounded output capture and cancellable copying.
package boundedio

import (
	"bytes"
	"context"
	"errors"
	"io"
)

// Buffer retains at most limit bytes and always reports the full input length
// as written, so a child process writing to it is never blocked.
type Buffer struct {
	data     bytes.Buffer
	limit    int
	overflow bool
}

// NewBuffer returns a Buffer that retains at most limit bytes.
func NewBuffer(limit int) *Buffer {
	return &Buffer{limit: limit}
}

func (b *Buffer) Write(data []byte) (int, error) {
	original := len(data)
	remaining := b.limit - b.data.Len()
	if remaining <= 0 {
		b.overflow = true
		return original, nil
	}
	if len(data) > remaining {
		data = data[:remaining]
		b.overflow = true
	}
	_, _ = b.data.Write(data)
	return original, nil
}

// Bytes returns a copy of the retained bytes.
func (b *Buffer) Bytes() []byte {
	return append([]byte(nil), b.data.Bytes()...)
}

func (b *Buffer) String() string {
	return b.data.String()
}

// Truncated reports whether any write arrived at or past the limit.
func (b *Buffer) Truncated() bool {
	return b.overflow
}

// CopyContext copies source to destination until EOF, checking ctx before each
// read and before each write. A non-nil hook runs before every read.
func CopyContext(ctx context.Context, destination io.Writer, source io.Reader, hook func()) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	buffer := make([]byte, 64<<10)
	var written int64
	for {
		if hook != nil {
			hook()
		}
		if err := ctx.Err(); err != nil {
			return written, err
		}
		read, readErr := source.Read(buffer)
		if read > 0 {
			if err := ctx.Err(); err != nil {
				return written, err
			}
			count, writeErr := destination.Write(buffer[:read])
			written += int64(count)
			if writeErr != nil {
				return written, writeErr
			}
			if count != read {
				return written, io.ErrShortWrite
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return written, nil
			}
			return written, readErr
		}
	}
}
