package boundedio

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestBufferReportsTruncation(t *testing.T) {
	buffer := NewBuffer(4)
	if _, err := buffer.Write([]byte("12345")); err != nil {
		t.Fatal(err)
	}
	if got := string(buffer.Bytes()); got != "1234" {
		t.Fatalf("buffer.Bytes() = %q, want capped capture", got)
	}
	if !buffer.Truncated() {
		t.Fatal("buffer.Truncated() = false, want overflow reported")
	}
}

func TestCopyContextStopsAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	source := &cancelingReader{
		reader: bytes.NewReader(bytes.Repeat([]byte("snapshot"), 16<<10)),
		cancel: cancel,
	}
	var destination bytes.Buffer

	written, err := CopyContext(ctx, &destination, source, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("CopyContext() error = %v, want context.Canceled", err)
	}
	if written != 0 || destination.Len() != 0 {
		t.Fatalf("CopyContext() wrote %d bytes after cancellation during read", written)
	}
	if source.reads != 1 {
		t.Fatalf("CopyContext() reads = %d, want 1", source.reads)
	}
}

type cancelingReader struct {
	reader *bytes.Reader
	cancel context.CancelFunc
	reads  int
}

func (r *cancelingReader) Read(buffer []byte) (int, error) {
	r.reads++
	count, err := r.reader.Read(buffer)
	r.cancel()
	return count, err
}
