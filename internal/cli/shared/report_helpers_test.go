package shared

import (
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
	if _, err := DefaultDeps().DecompressGzipFile(source, destination); err != nil {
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
	if _, err := DefaultDeps().DecompressGzipFile(source, destination); err == nil {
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
	if _, err := DefaultDeps().DecompressGzipFile(filepath.Join(link, "source.gz"), destination); err == nil {
		t.Fatal("DecompressGzipFile() read through a symlinked source parent")
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination stat error = %v, want os.ErrNotExist", err)
	}
}

func TestDecompressGzipFileClassifiesCorruptDeflatePayload(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "corrupt.gz")
	// Valid 10-byte gzip header followed by an invalid deflate block type (0b11).
	payload := []byte{0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xff, 0x06, 0x00}
	if err := os.WriteFile(source, payload, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	destination := filepath.Join(root, "artifact.tsv")
	_, err := DefaultDeps().DecompressGzipFile(source, destination)
	if err == nil {
		t.Fatal("DecompressGzipFile() error = nil, want corrupt deflate error")
	}
	if !IsValidationError(err) {
		t.Fatalf("IsValidationError(%v) = false, want true", err)
	}
	diagnostic, ok := DiagnosticFromError(err)
	if !ok || diagnostic.Code != DiagnosticFileInvalidFormat || diagnostic.Parameter != "--decompress" {
		t.Fatalf("DiagnosticFromError() = %+v, %v; want %s on --decompress", diagnostic, ok, DiagnosticFileInvalidFormat)
	}
	hinted, ok := errors.AsType[*HintedError](err)
	if !ok || !bytes.Contains([]byte(hinted.Hint), []byte("Download a fresh copy")) {
		t.Fatalf("hint = %+v (ok=%v), want guidance to download a fresh copy", hinted, ok)
	}
}
