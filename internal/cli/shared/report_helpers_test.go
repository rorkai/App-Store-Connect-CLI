package shared

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteStreamToFileRejectsSymlinkedParent(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	output := filepath.Join(root, "output")
	if err := os.Mkdir(output, 0o755); err != nil {
		t.Fatalf("Mkdir() error = %v", err)
	}
	link := filepath.Join(output, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	destination := filepath.Join(link, "artifact.bin")
	if _, err := WriteStreamToFile(destination, bytes.NewBufferString("payload")); err == nil {
		t.Fatal("WriteStreamToFile() succeeded through a symlinked parent")
	}
	if _, err := os.Stat(filepath.Join(outside, "artifact.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("outside destination stat error = %v, want os.ErrNotExist", err)
	}
}

func TestReportFilesUnderDarwinTmpAlias(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("/tmp is a system symlink on Darwin")
	}
	dir, err := os.MkdirTemp("/tmp", "asc-report-output-")
	if err != nil {
		t.Fatalf("MkdirTemp(/tmp) error = %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte("payload")); err != nil {
		t.Fatalf("gzip.Write() error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip.Close() error = %v", err)
	}

	source, destination := filepath.Join(dir, "reports", "sales.tsv.gz"), filepath.Join(dir, "reports", "sales.tsv")
	if _, err := DefaultDeps().WriteStreamToFile(source, &compressed); err != nil {
		t.Fatalf("WriteStreamToFile() error = %v", err)
	}
	if _, err := DefaultDeps().DecompressGzipFile(context.Background(), source, destination); err != nil {
		t.Fatalf("DecompressGzipFile() error = %v", err)
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "payload" {
		t.Fatalf("report = %q, %v; want payload", got, err)
	}
}

func TestDecompressGzipFileRejectsSymlinkedOutputParent(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source.gz")
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte("payload")); err != nil {
		t.Fatalf("gzip.Write() error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip.Close() error = %v", err)
	}
	if err := os.WriteFile(source, compressed.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	outside := t.TempDir()
	output := filepath.Join(root, "output")
	if err := os.Mkdir(output, 0o755); err != nil {
		t.Fatalf("Mkdir() error = %v", err)
	}
	link := filepath.Join(output, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	destination := filepath.Join(link, "artifact.txt")
	if _, err := DefaultDeps().DecompressGzipFile(context.Background(), source, destination); err == nil {
		t.Fatal("DecompressGzipFile() succeeded through a symlinked output parent")
	}
	if _, err := os.Stat(filepath.Join(outside, "artifact.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("outside destination stat error = %v, want os.ErrNotExist", err)
	}
}

func TestDecompressGzipFileRejectsSymlinkedSourceParent(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	source := filepath.Join(outside, "source.gz")
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte("payload")); err != nil {
		t.Fatalf("gzip.Write() error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip.Close() error = %v", err)
	}
	if err := os.WriteFile(source, compressed.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	link := filepath.Join(root, "source-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	destination := filepath.Join(root, "artifact.txt")
	if _, err := DefaultDeps().DecompressGzipFile(context.Background(), filepath.Join(link, "source.gz"), destination); err == nil {
		t.Fatal("DecompressGzipFile() read through a symlinked source parent")
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination stat error = %v, want os.ErrNotExist", err)
	}
}

func TestDecompressGzipFileClassifiesDamagedDownloads(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte("payload")); err != nil {
		t.Fatalf("gzip.Write() error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip.Close() error = %v", err)
	}
	badChecksum := bytes.Clone(compressed.Bytes())
	badChecksum[len(badChecksum)-8] ^= 0xff

	for _, test := range []struct {
		name     string
		payload  []byte
		wantHint string
	}{
		// Valid 10-byte gzip header followed by an invalid deflate block type (0b11).
		{name: "corrupt deflate", payload: []byte{0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xff, 0x06, 0x00}, wantHint: "Download a fresh copy"},
		{name: "bad checksum", payload: badChecksum, wantHint: "Download a fresh copy"},
		{name: "truncated", payload: compressed.Bytes()[:compressed.Len()-10], wantHint: "Download a fresh copy"},
		{name: "damaged second member", payload: append(bytes.Clone(compressed.Bytes()), "damaged header"...), wantHint: "Download a fresh copy"},
		{name: "short text", payload: []byte("No sales"), wantHint: "report.tsv.gz"},
		{name: "not gzip", payload: []byte("Provider\tSKU\nAPPLE\tcom.example.app\n"), wantHint: "report.tsv.gz"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "report.tsv.gz")
			if err := os.WriteFile(source, test.payload, 0o600); err != nil {
				t.Fatalf("WriteFile() error = %v", err)
			}
			_, err := DefaultDeps().DecompressGzipFile(context.Background(), source, strings.TrimSuffix(source, ".gz"))
			if !IsValidationError(err) {
				t.Fatalf("IsValidationError(%v) = false, want true", err)
			}
			diagnostic, ok := DiagnosticFromError(err)
			if !ok || diagnostic.Code != DiagnosticFileInvalidFormat || diagnostic.Parameter != "--decompress" {
				t.Fatalf("DiagnosticFromError() = %+v, %v; want %s on --decompress", diagnostic, ok, DiagnosticFileInvalidFormat)
			}
			hinted, ok := errors.AsType[*HintedError](err)
			if !ok || !strings.Contains(hinted.Hint, test.wantHint) {
				t.Fatalf("hint = %+v (ok=%v), want it to contain %q", hinted, ok, test.wantHint)
			}
		})
	}
}

// cancelingContext is canceled from the cancelAt-th read of its Err on.
type cancelingContext struct {
	context.Context
	reads, cancelAt int
}

func (c *cancelingContext) Err() error {
	c.reads++
	if c.cancelAt > 0 && c.reads >= c.cancelAt {
		return context.Canceled
	}
	return nil
}

func TestDecompressGzipFileStopsWhenCanceled(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(bytes.Repeat([]byte{0}, 16<<20)); err != nil {
		t.Fatalf("gzip.Write() error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip.Close() error = %v", err)
	}
	dir := t.TempDir()
	source, destination := filepath.Join(dir, "report.tsv.gz"), filepath.Join(dir, "report.tsv")
	if err := os.WriteFile(source, compressed.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	complete := &cancelingContext{Context: context.Background()}
	if _, err := DefaultDeps().DecompressGzipFile(complete, source, destination); err != nil {
		t.Fatalf("DecompressGzipFile() error = %v", err)
	}
	if err := os.Remove(destination); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}

	for name, cancelAt := range map[string]int{"during the copy": 2, "before the file is published": complete.reads} {
		t.Run(name, func(t *testing.T) {
			_, err := DefaultDeps().DecompressGzipFile(&cancelingContext{Context: context.Background(), cancelAt: cancelAt}, source, destination)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("DecompressGzipFile() error = %v, want context.Canceled", err)
			}
			entries, readErr := os.ReadDir(dir)
			if readErr != nil || len(entries) != 1 {
				t.Fatalf("files after cancellation = %v, %v; want only the compressed report", entries, readErr)
			}
		})
	}
}
